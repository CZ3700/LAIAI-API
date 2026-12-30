package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func pluginFields(doc wireMap) []string { return slices.Sorted(maps.Keys(doc)) }

type pluginReply struct {
	MediaHashes    []string `json:"media_hashes"`
	RootFields     []string `json:"root_fields"`
	MetadataFields []string `json:"metadata_fields"`
	ItemFields     []string `json:"item_fields"`
	PartFields     []string `json:"part_fields"`
	Artifacts      int      `json:"artifacts"`
	Object         string   `json:"object"`
	Status         string   `json:"status"`
	Vendor         string   `json:"vendor"`
	ArtifactMode   string   `json:"artifact_mode"`
	Background     bool     `json:"background"`
	Output         string   `json:"output"`
	Events         []string `json:"events"`
}

var (
	pluginResponseID = regexp.MustCompile(`^resp_media_[0-7][0-9a-hjkmnp-tv-z]{25}$`)
	pluginVideoID    = regexp.MustCompile(`^tsk_[0-7][0-9a-hjkmnp-tv-z]{25}$`)
)

func pluginEvent(frame string, sequence int, want string) (wireMap, bool) {
	lines := strings.Split(frame, "\n")
	if len(lines) != 4 || lines[0] != "event: "+want || !strings.HasPrefix(lines[1], "data: ") || lines[2] != "" || lines[3] != "" {
		return nil, false
	}
	obj, ok := hostObject([]byte(strings.TrimPrefix(lines[1], "data: ")))
	return obj, ok && obj["type"] == want && obj["sequence_number"] == json.Number(strconv.Itoa(sequence))
}

// Wait for the gateway's committed dispatch through another pool. Never
// synthesize a task, write the result to the DB or query the vendor here.
func pollPluginTask(ctx context.Context, r *mediaRig, v pluginHostVector) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			var count int
			err := r.peer.WithContext(ctx).Raw(`SELECT count(*) FROM tasks t JOIN task_steps s USING(task_id)
				WHERE t.org_id=? AND t.model=? AND t.provider=? AND t.workflow_version=2
				AND t.status IN ('queued','running') AND s.confirmation='accepted' AND s.trace_status_code=200`,
				r.org, v.Model, v.Provider).Scan(&count).Error
			if err != nil || count > 1 {
				return
			}
			if count == 1 {
				r.other.srv.taskService.PollOnce(ctx)
				return
			}
		}
	}
}

func pluginExchange(t *testing.T, req *http.Request, worker *mediaRig, v pluginHostVector) (*http.Response, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(req.Context(), 15*time.Second)
	defer cancel()
	if worker != nil && v.Variant == "sync" {
		done := make(chan struct{})
		go func() {
			defer close(done)
			pollPluginTask(ctx, worker, v)
		}()
		defer func() { cancel(); <-done }()
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatalf("%s client request failed: %v", v.ID, err)
	}
	defer res.Body.Close()
	var reader io.Reader = io.LimitReader(res.Body, 2<<20)
	if worker != nil && v.Variant == "stream" && res.StatusCode == 200 {
		// A buffered transcript after completion cannot satisfy this control.
		input := bufio.NewReader(reader)
		var prefix bytes.Buffer
		for i, want := range []string{"response.created", "response.in_progress"} {
			start := prefix.Len()
			for j := 0; j < 3; j++ {
				line, err := input.ReadString('\n')
				if err != nil {
					t.Fatalf("%s missing pre-completion frame", v.ID)
				}
				prefix.WriteString(line)
			}
			if _, ok := pluginEvent(prefix.String()[start:], i, want); !ok {
				t.Fatalf("%s malformed opening frame %d", v.ID, i)
			}
		}
		pollPluginTask(ctx, worker, v)
		reader = io.MultiReader(&prefix, input)
	}
	data, err := io.ReadAll(reader)
	if err != nil || len(data) >= 2<<20 {
		t.Fatalf("%s truncated response", v.ID)
	}
	return res, data
}

func pluginTime(doc wireMap, key string) int64 {
	value, _ := doc[key].(json.Number)
	stamp, err := value.Int64()
	if err != nil {
		return 0
	}
	return stamp
}

func pluginStream(t *testing.T, data []byte, id string, reply *pluginReply) wireMap {
	t.Helper()
	chunks := strings.Split(string(data), "\n\n")
	if len(chunks) < 10 || chunks[len(chunks)-1] != "" {
		t.Fatalf("unexpected SSE completion or framing (%d chunks)", len(chunks))
	}
	take := func(name string) wireMap {
		k := len(reply.Events)
		event, ok := pluginEvent(chunks[k]+"\n\n", k, name)
		if !ok {
			t.Fatalf("invalid media SSE event %d", k)
		}
		if k >= 2 && name != "response.completed" && event["output_index"] != json.Number("0") {
			t.Fatalf("wrong SSE output index %d", k)
		}
		if strings.HasPrefix(name, "response.content_part.") || strings.HasPrefix(name, "response.output_text.") {
			if event["item_id"] != "msg_"+id || event["content_index"] != json.Number("0") {
				t.Fatalf("wrong SSE item %d", k)
			}
		}
		if logs, ok := event["logprobs"]; ok && !reflect.DeepEqual(logs, []any{}) {
			t.Fatal("unexpected probabilities for media event")
		}
		reply.Events = append(reply.Events, event["type"].(string))
		return event
	}
	initial, _ := take("response.created")["response"].(wireMap)
	progress := take("response.in_progress")
	added, _ := take("response.output_item.added")["item"].(wireMap)
	part, _ := take("response.content_part.added")["part"].(wireMap)
	var deltas strings.Builder
	for len(reply.Events) < len(chunks)-5 {
		delta, ok := take("response.output_text.delta")["delta"].(string)
		if !ok || delta == "" {
			t.Fatal("missing text delta")
		}
		deltas.WriteString(delta)
	}
	full := take("response.output_text.done")
	text, _ := take("response.content_part.done")["part"].(wireMap)
	done, _ := take("response.output_item.done")["item"].(wireMap)
	final, _ := take("response.completed")["response"].(wireMap)
	if !reflect.DeepEqual(initial, progress["response"]) || initial["id"] != id ||
		initial["status"] != "in_progress" || !reflect.DeepEqual(initial["output"], []any{}) {
		t.Fatal("wrong initial response identity or premature output")
	}
	for _, key := range []string{"id", "object", "model", "background", "created_at", "metadata"} {
		if !reflect.DeepEqual(initial[key], final[key]) {
			t.Fatalf("media stream changed %s", key)
		}
	}
	if added["id"] != "msg_"+id || added["status"] != "in_progress" || added["type"] != "message" ||
		added["role"] != "assistant" || !reflect.DeepEqual(added["content"], []any{}) ||
		part["type"] != "output_text" || part["text"] != "" {
		t.Fatal("invalid SSE item or part start")
	}
	if deltas.String() != text["text"] || full["text"] != deltas.String() ||
		!reflect.DeepEqual(done["content"], []any{text}) || !reflect.DeepEqual(final["output"], []any{done}) {
		t.Fatal("SSE delta does not reconstruct final output")
	}
	return final
}

func pluginResponseReceipt(t *testing.T, r *mediaRig, v pluginHostVector, rec *pluginHostRecord, data []byte, id string) (string, string) {
	t.Helper()
	if v.Method == "POST" {
		id = rec.responseID
	}
	if !pluginResponseID.MatchString(id) {
		t.Fatalf("%s missing response identity", v.ID)
	}
	reply := &pluginReply{}
	rec.Reply = reply
	var doc wireMap
	if v.Variant == "stream" {
		doc = pluginStream(t, data, id, reply)
	} else {
		doc, _ = hostObject(data)
	}
	metadata, _ := doc["metadata"].(wireMap)
	reply.RootFields, reply.MetadataFields = pluginFields(doc), pluginFields(metadata)
	reply.Object, _ = doc["object"].(string)
	reply.Status, _ = doc["status"].(string)
	reply.Vendor, _ = metadata["vendor"].(string)
	reply.ArtifactMode, _ = metadata["artifact_mode"].(string)
	var hasBackground bool
	reply.Background, hasBackground = doc["background"].(bool)
	if doc["id"] != id || reply.Object != "response" || doc["model"] != v.Model || reply.Vendor == "" ||
		!hasBackground || reply.Background != (v.Variant == "background" || v.Method == "GET") ||
		pluginTime(doc, "created_at") <= 0 || doc["error"] != nil || doc["incomplete_details"] != nil {
		t.Fatalf("%s invalid response identity", v.ID)
	}
	taskID := "tsk_" + strings.TrimPrefix(id, "resp_media_")
	rec.Task, rec.Result = "succeeded", "media_response"
	items, ok := doc["output"].([]any)
	if v.Variant == "background" {
		if !ok || len(items) != 0 || (reply.Status != "queued" && reply.Status != "in_progress") {
			t.Fatal("background response did not return a pending receipt")
		}
		r.other.srv.taskService.PollOnce(t.Context())
		assertPluginTask(t, r, v, taskID)
		return id, ""
	}
	assertPluginTask(t, r, v, taskID)
	if reply.Status != "completed" || pluginTime(doc, "completed_at") < pluginTime(doc, "created_at") || len(items) != 1 {
		t.Fatalf("%s incorrect terminal response", v.ID)
	}
	item, _ := items[0].(wireMap)
	parts, _ := item["content"].([]any)
	if item["type"] != "message" || item["id"] != "msg_"+id || item["role"] != "assistant" ||
		item["status"] != "completed" || len(parts) != 1 {
		t.Fatal("invalid media response output")
	}
	part, _ := parts[0].(wireMap)
	reply.ItemFields, reply.PartFields = pluginFields(item), pluginFields(part)
	if logs, ok := part["logprobs"]; ok && !reflect.DeepEqual(logs, []any{}) {
		t.Fatal("unexpected probabilities for media output")
	}
	text, _ := part["text"].(string)
	if part["type"] != "output_text" || text == "" || !reflect.DeepEqual(part["annotations"], []any{}) {
		t.Fatal("missing media response text")
	}
	if v.Plugin == "sunoapi" {
		if text != "test-marker" {
			t.Fatal("unexpected text artifact")
		}
		rec.SHA, reply.Output = hostHash([]byte(text)), "text"
		return id, ""
	}
	paths := strings.Split(text, "\n")
	reply.Artifacts = len(paths)
	count := 1
	if v.Plugin == "vidu" {
		count = 2
	}
	if len(paths) != count {
		t.Fatalf("%s expected %d primary video paths, got %d", v.ID, count, len(paths))
	}
	for i, path := range paths {
		switch {
		case path == "/v1/tasks/"+taskID+"/artifacts/"+strconv.Itoa(i+1)+"/content":
			reply.Output = "artifact"
		case len(paths) == 1 && path == "/v1/videos/"+taskID+"/content":
			reply.Output = "native_videos"
		default:
			t.Fatalf("%s response did not deliver its own controlled URL", v.ID)
		}
	}
	return id, text
}

func (o *pluginHostOrigin) downloadResponse(t *testing.T, r *mediaRig, base string, v pluginHostVector, path string, rec *pluginHostRecord) {
	t.Helper()
	v.Method, v.Path = "GET", path
	denied, data := pluginRequest(t, base, v, "", "", nil)
	if denied.HTTP != 401 || !hostError(data) {
		t.Fatalf("%s media URL does not enforce a key", v.ID)
	}
	got, data := pluginRequest(t, base, v, r.key, "", nil)
	clip := o.clip
	if len(rec.Reply.MediaHashes) == 1 {
		clip = o.secondClip
	}
	if got.HTTP != 200 || got.MIME != "video/mp4" || !bytes.Equal(clip, data) {
		t.Fatalf("%s wrong response media http=%d mime=%q", v.ID, got.HTTP, got.MIME)
	}
	rec.Reply.MediaHashes = append(rec.Reply.MediaHashes, hostHash(data))
	rec.SHA = rec.Reply.MediaHashes[0]
}
