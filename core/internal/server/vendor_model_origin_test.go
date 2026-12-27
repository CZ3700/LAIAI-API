package server

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// Fixed service contracts. Verify credentials and the entire JSON object
// before the loopback upstream can issue an acknowledgement.
type modelOrigin struct {
	t               *testing.T
	mu              sync.Mutex
	current         modelCase
	queue           []proofVideoExchange
	endpoint, value string
	submits, polls  int
}

func (o *modelOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if len(o.queue) == 0 {
		o.t.Errorf("unscheduled upstream send %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
		return
	}
	c := o.current
	if c.provider == "vertex" && r.URL.RequestURI() == "/token" {
		if r.Method != "POST" || r.FormValue("assertion") == "" || r.Header.Get("Authorization") != "" {
			o.t.Error("invalid synthetic Vertex exchange")
			w.WriteHeader(400)
			return
		}
		fmt.Fprint(w, `{"access_token":"synthetic-channel-token","expires_in":3600}`)
		return
	}
	x := o.queue[0]
	o.queue = o.queue[1:]
	auth, key, project, async := "Bearer synthetic-"+c.provider, "", "", ""
	switch c.provider {
	case "veo":
		auth, key = "", "synthetic-veo"
	case "vertex":
		auth, project = "Bearer synthetic-channel-token", "lab-vertex"
	case "vidu":
		auth = "Token synthetic-vidu"
	case "dashscope":
		if x.kind == "submit" && c.create != aliMulti {
			async = "enable"
		}
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil || r.Method != x.method || r.URL.RequestURI() != x.target ||
		r.Header.Get("Authorization") != auth || r.Header.Get("X-Goog-Api-Key") != key ||
		r.Header.Get("X-Goog-User-Project") != project || r.Header.Get("X-DashScope-Async") != async ||
		r.Header.Get("Cookie") != "" || r.Header.Get("X-API-Key") != "" {
		o.t.Errorf("%s %s unexpected method, path or authority on %s (want %s)", c.model, x.kind, r.URL.Path, x.target)
		w.WriteHeader(400)
		return
	}
	if x.body == "" && len(raw) > 0 || x.body != "" && !hostJSONEqual(raw, x.body) {
		o.t.Errorf("%s %s wrong native fields on %s", c.model, x.kind, x.target)
		w.WriteHeader(400)
		return
	}
	switch x.kind {
	case "submit":
		o.submits++
		o.endpoint = r.URL.Path
		body, _ := hostObject(raw)
		switch c.selector {
		case "path", "action":
			segments := strings.Split(r.URL.Path, "/")
			o.value, _, _ = strings.Cut(segments[len(segments)-1], ":")
		default:
			o.value, _ = body[c.selector].(string)
		}
	case "poll":
		o.polls++
	case "read": // Hailuo file resolution or verified inline Omni download.
	default:
		o.t.Error("unknown exchange")
	}
	fmt.Fprint(w, x.reply)
}

func (o *modelOrigin) expect(c modelCase, steps ...proofVideoExchange) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.queue) != 0 {
		o.t.Error("missing previous upstream exchange")
	}
	o.current = c
	o.queue = steps
	o.endpoint, o.value = "", ""
	o.submits, o.polls = 0, 0
}

func (o *modelOrigin) observe(t *testing.T, c modelCase) map[string]any {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	want := c.model
	if c.selector == "action" {
		want = strings.ToUpper(strings.TrimPrefix(want, "suno_"))
	}
	polls := 1
	if c.syncImage() {
		polls = 0
	}
	if len(o.queue) != 0 || o.submits != 1 || o.polls != polls || o.endpoint != c.endpoint || o.value != want {
		t.Fatalf("incomplete %s exchange, submits=%d polls=%d pending=%d", c.model, o.submits, o.polls, len(o.queue))
	}
	return map[string]any{"plugin": c.family, "model": c.model, "provider": c.provider, "ingress": c.publicPath(),
		"upstream": o.endpoint, "selector": c.selector, "value": o.value, "product": c.product,
		"submits": o.submits, "polls": o.polls}
}

func (c modelCase) syncImage() bool {
	return c.product == "image" && (c.provider == "volcengine" || c.create == aliMulti)
}

func (c modelCase) exchanges(t *testing.T, remote, base string) []proofVideoExchange {
	create := proofVideoExchange{kind: "submit", method: "POST", target: c.endpoint, body: c.wire}
	poll := proofVideoExchange{kind: "poll", method: "GET"}
	switch {
	case c.syncImage():
		if c.provider == "dashscope" {
			create.reply = `{"request_id":"private-response","output":{"choices":[{"message":{"role":"assistant","content":[{"image":"https://cdn.invalid/output.png"}]}}]},"usage":{"image_count":1}}`
		} else {
			create.reply = `{"created":1700000000,"data":[{"url":"https://cdn.invalid/output.png"}]}`
		}
		return []proofVideoExchange{create}
	case c.provider == "dashscope":
		create.reply = fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"PENDING"}}`, remote)
		poll.target = aliQuery + remote
		result, usage := `"video_url":"https://cdn.invalid/private-video"`, `{"video_duration":5}`
		if c.product == "image" {
			result, usage = `"results":[{"url":"https://cdn.invalid/private-image"}]`, `{"image_count":1}`
		}
		poll.reply = fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"SUCCEEDED",%s},"usage":%s}`, remote, result, usage)
	case c.omni():
		create.reply = fmt.Sprintf(`{"id":%q,"model":%q,"status":"in_progress"}`, remote, c.model)
		poll.target = c.endpoint + "/" + remote
		poll.reply = fmt.Sprintf(`{"id":%q,"model":%q,"status":"completed","steps":[{"type":"model_output","content":[{"type":"video","mime_type":"video/mp4","data":%q}]}]}`, remote, c.model, base64.StdEncoding.EncodeToString(omniVideoClip(t)))
		download := poll
		download.kind = "read"
		return []proofVideoExchange{create, poll, download}
	case c.provider == "vertex" || c.provider == "veo":
		path := strings.TrimSuffix(c.endpoint, ":predictLongRunning")
		op := strings.TrimPrefix(path, "/"+c.google.version+"/") + "/operations/" + remote
		create.reply = fmt.Sprintf(`{"name":%q}`, op)
		if c.provider == "veo" {
			poll.target = "/v1beta/" + op
			poll.reply = fmt.Sprintf(`{"name":%q,"done":true,"response":{"generateVideoResponse":{"generatedSamples":[{"video":{"uri":"%s/v1beta/files/one:download?alt=media"}}]}}}`, op, base)
		} else {
			poll.method, poll.target, poll.body = "POST", path+":fetchPredictOperation", fmt.Sprintf(`{"operationName":%q}`, op)
			poll.reply = fmt.Sprintf(`{"name":%q,"done":true,"response":{"videos":[{"mimeType":"video/mp4","bytesBase64Encoded":"c3ludGhldGljLXZpZGVv"}]}}`, op)
		}
	case c.provider == "suno":
		create.reply = fmt.Sprintf(`{"code":"success","data":%q,"message":"ok"}`, remote)
		x := (&creativeMatrix{}).poll("/suno/", c.model, remote, false)
		poll.method, poll.target, poll.body, poll.reply = x.method, x.path, x.body, x.reply
	case c.provider == "sora":
		create.reply = fmt.Sprintf(`{"id":%q,"status":"queued"}`, remote)
		poll.target = mediaPath + "/" + remote
		poll.reply = fmt.Sprintf(`{"id":%q,"status":"completed","seconds":"4","size":"720x1280"}`, remote)
	case c.provider == "kling_video":
		create.reply = fmt.Sprintf(`{"code":0,"data":{"id":%q,"status":"submitted"}}`, remote)
		poll.target = "/tasks?task_ids=" + remote
		poll.reply = fmt.Sprintf(`{"code":0,"data":[{"id":%q,"status":"succeeded","outputs":[{"type":"video","url":"%s/%s/1","duration":"8"},{"type":"video","url":"%s/%s/2","duration":"8"}]}]}`, remote, base, remote, base, remote)
	case c.provider == "minimax_video":
		create.reply = fmt.Sprintf(`{"task_id":%q}`, remote)
		poll.target = "/v2/query/video_generation/" + remote
		poll.reply = fmt.Sprintf(`{"task":{"id":%q,"status":"succeeded","duration":8,"content":{"url":"%s/%s/1"}}}`, remote, base, remote)
	case c.provider == "vidu":
		input, _ := hostObject([]byte(c.input))
		create = c.submit(remote)
		poll.target = "/ent/v2/tasks/" + remote + "/creations"
		poll.reply = fmt.Sprintf(`{"id":%q,"state":"success","creations":[{"url":"%s/%s/1","duration":%v}]}`, remote, base, remote, input["duration"])
	case c.provider == "volcengine":
		create = c.submit(remote)
		poll.target = c.endpoint + "/" + remote
		poll.reply = fmt.Sprintf(`{"id":%q,"model":%q,"status":"succeeded","duration":5,"content":{"video_url":"%s/%s/1","last_frame_url":"%s/%s/2"}}`, remote, c.model, base, remote, base, remote)
	default:
		return append([]proofVideoExchange{c.submit(remote)}, c.poll(remote, base, false)...)
	}
	return []proofVideoExchange{create, poll}
}
