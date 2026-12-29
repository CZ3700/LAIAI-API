package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/task"
)

// Local protocol fixtures only. A fixture version identifies the tested
// dialect, not a declaration of live provider support.
type nativeCase struct {
	provider, action, version string
	create, query, endpoint   string
	native, compatible, want  string
	result, cancelled         string
	kinds                     []string
}

func nativeCases() []nativeCase {
	const dash = "/api/v1/services/aigc/video-generation/video-synthesis"
	const kit = "/api/v1/tools/"
	const kling = `"settings":{"resolution":"720p","duration":8,"audio":"native","aspect_ratio":"16:9","seed":71}`
	const klingFlat = `"prompt":"wind","duration":8,"generate_audio":true,"ratio":"16:9","seed":71`
	const omni = `"contents":[{"type":"prompt","text":"wind"}],` + kling
	const pair = `"contents":[{"type":"prompt","text":"wind"},{"type":"first_frame","url":"https://a.invalid/1"},{"type":"last_frame","url":"https://a.invalid/2"}],` + kling
	const klingResult = `"status":"succeeded","outputs":[{"url":"$cdn/1","duration":"8"},{"url":"$cdn/2","duration":"8.5"}]`
	const klingCancelled = `"status":"canceled"`
	const kitResult = `"status":"succeeded","result":{"video_url":"$cdn/out","duration_ms":15500}`
	const vidu = `"prompt":"wind","images":["https://a.invalid/1","https://a.invalid/2","https://a.invalid/3"],"audio":true,"aspect_ratio":"16:9","duration":8,"seed":71,"n":2`
	const ark = `"content":[{"type":"text","text":"wind"}],"draft":true,"return_last_frame":true,"generate_audio":false,"ratio":"16:9","duration":8,"seed":71`
	const mini = `"content":[{"type":"text","text":"wind"}],"duration":8,"ratio":"16:9","seed":71,"generate_audio":false`
	const ds = `"input":{"prompt":"wind"},"parameters":{"resolution":"720P","duration":8,"seed":71,"audio":true,"ratio":"16:9"}`
	const enhance = `"video_url":"https://a.invalid/v","resolution":"1080p","fps":30,"mode":"standard","scene":"aigc"`
	const erase = `"video_url":"https://a.invalid/v","area":[0.1,0.9,0.5,1]`
	return []nativeCase{
		{"volcengine", "draft", "ark-v3", mediaArkPath, mediaArkPath + "/%s", "/contents/generations/tasks", ark, ark, ark, `"status":"succeeded","duration":8.5,"content":{"video_url":"$cdn/1","last_frame_url":"$cdn/2"}`, `"status":"cancelled"`, []string{"video", "last_frame"}},
		{"vidu", "reference", "vidu-v2", "/ent/v2/reference2video", "/ent/v2/tasks/%s/creations", "/ent/v2/reference2video", vidu, vidu, vidu, `"state":"success","creations":[{"url":"$cdn/1","cover_url":"$cdn/3","duration":8},{"url":"$cdn/2","last_frame_url":"$cdn/4","duration":8.5}]`, `"state":"cancelled"`, []string{"video", "video", "cover", "last_frame"}},
		{"minimax_video", "generation", "minimax-v2", "/v2/video_generation", "/v2/query/video_generation/%s", "/v2/video_generation", mini, mini, mini, `"status":"Success","file_id":"file-id"`, `"status":"Canceled"`, []string{"video"}},
		{"kling_video", "pair", "kling-v3", "/image-to-video/seedance-test", "/tasks?task_ids=%s", "/image-to-video/seedance-test", pair, klingFlat + `,"images":["https://a.invalid/1","https://a.invalid/2"]`, pair, klingResult, klingCancelled, []string{"video", "video"}},
		{"kling_video", "omni", "kling-v3", "/omni-video/seedance-test", "/tasks?task_ids=%s", "/omni-video/seedance-test", omni, klingFlat + `,"action":"omni-video"`, omni, klingResult, klingCancelled, []string{"video", "video"}},
		{"dashscope", "synthesis", "dashscope-v1", dash, "/api/v1/tasks/%s", dash, ds, klingFlat, ds, `"output":{"task_status":"SUCCEEDED","video_url":"$cdn/1"},"usage":{"video_duration":8.5}`, `"output":{"task_status":"CANCELED"}`, []string{"video"}},
		{"volcengine_media_enhance", "enhance", "mediakit-v1", kit + "enhance-video", "/api/v1/tasks/%s", kit + "enhance-video", enhance, enhance, enhance, kitResult, `"status":"canceled"`, []string{"video"}},
		{"volcengine_media_enhance", "erase", "mediakit-v1", kit + "erase-video-subtitle", "/api/v1/tasks/%s", kit + "erase-video-subtitle", erase, erase + `,"action":"erase-video-subtitle"`, erase, kitResult, `"status":"canceled"`, []string{"video"}},
	}
}

var nativePlatformID = regexp.MustCompile(`tsk_[a-zA-Z0-9_-]+`)

func (tc nativeCase) execute(t *testing.T) {
	var creates, queries, files, cancels atomic.Int32
	type wire struct {
		path string
		body map[string]any
	}
	sent := make(chan wire, 8)
	var up *httptest.Server
	resultBody := func(id, fields string) string {
		return fmt.Sprintf(`{"task_id":%q,%s}`, id, strings.ReplaceAll(fields, "$cdn", up.URL))
	}
	up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == "POST":
			num := creates.Add(1)
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			sent <- wire{req.URL.Path, body}
			id := fmt.Sprintf("remote-%d", num)
			fmt.Fprintf(w, `{"task_id":%q,"id":%q,"output":{"task_id":%q}}`, id, id, id)
		case req.Method == "DELETE":
			cancels.Add(1)
			w.WriteHeader(202)
		case strings.Contains(req.URL.Path, "retrieve"):
			files.Add(1)
			fmt.Fprintf(w, `{"file":{"download_url":"%s/file.mp4"}}`, up.URL)
		default:
			if !strings.Contains(req.URL.String(), "remote-1") {
				t.Errorf("wrong query path %s", req.URL.Path)
			}
			n := queries.Add(1)
			if n == 1 && tc.provider == "vidu" {
				io.WriteString(w, `{"state":"queueing"}`)
				return
			}
			io.WriteString(w, resultBody("remote-1", tc.result))
		}
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 12)
	setupMediaProvider(t, r, tc.provider)
	expected := map[string]any{}
	if err := json.Unmarshal([]byte("{"+tc.want+"}"), &expected); err != nil {
		t.Fatal(err)
	}
	submit := func(native bool) (string, string) {
		t.Helper()
		path, fields := mediaPath, tc.compatible
		if native {
			path = tc.create
			fields = tc.native + `,"fixture_extension":"preserve"`
		}
		cb := fmt.Sprintf(`"callback_url":%q`, up.URL+"/customer")
		if native && tc.provider == "kling_video" {
			cb = `"options":{` + cb + `}`
		}
		body := fmt.Sprintf(`{"model":"seedance-test",%s,%s}`, fields, cb)
		w, _ := mediaReq(r.app, "POST", path, r.key, body, nil)
		id := nativePlatformID.FindString(w.Body.String())
		if (w.Code != 200 && w.Code != 202) || id == "" {
			t.Fatalf("submit %s: %d %s", path, w.Code, w.Body.String())
		}
		var out wire
		select {
		case out = <-sent:
		default:
			t.Fatal("no dispatch")
		}
		if out.path != tc.endpoint {
			t.Errorf("endpoint %q want %q", out.path, tc.endpoint)
		}
		if native && out.body["fixture_extension"] != "preserve" {
			t.Error("native field discarded")
		}
		if !native && out.body["action"] != nil {
			t.Error("compatibility action leaked onto wire")
		}
		for key, v := range expected {
			if !reflect.DeepEqual(out.body[key], v) {
				t.Errorf("native=%v %s=%v want %v", native, key, out.body[key], v)
			}
		}
		if tc.provider == "dashscope" && out.body["duration"] != nil {
			t.Error("flattened parameters leaked into top-level")
		}
		if tc.provider == "kling_video" && (out.body["prompt"] != nil || out.body["content"] != nil) {
			t.Error("wrong Kling body dialect")
		}
		eventPath, _ := signedMediaEvent(t, r, id)
		if !strings.HasSuffix(task.ExtractClientCallbackURL(out.body), eventPath) {
			t.Errorf("lost or unbound callback for %s", path)
		}
		return id, eventPath
	}
	for _, native := range []bool{true, false} {
		id, eventPath := submit(native)
		if native {
			r.other.srv.taskService.PollOnce(t.Context())
			if tc.provider == "vidu" {
				w, obj := mediaReq(r.app, "GET", fmt.Sprintf(tc.query, id), r.key, "", nil)
				if w.Code != 200 || obj["state"] != "queueing" {
					t.Fatalf("queueing lost %d %v", w.Code, obj["state"])
				}
				mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
				r.other.srv.taskService.PollOnce(t.Context())
			}
		} else {
			w, _ := mediaReq(r.other, "POST", eventPath, "", resultBody("remote-2", tc.result), nil)
			if w.Code != 200 {
				t.Fatalf("callback %d %s", w.Code, w.Body.String())
			}
		}
		assertTerminal(t, r, id, "succeeded")
		paths := mediaArtifacts(t, r, id, tc.kinds...)
		for _, query := range []string{fmt.Sprintf(tc.query, id), mediaPath + "/" + id} {
			w, obj := mediaReq(r.app, "GET", query, r.key, "", nil)
			if w.Code != 200 || strings.Contains(w.Body.String(), up.URL) {
				t.Fatalf("query %d %s", w.Code, w.Body.String())
			}
			for _, p := range paths {
				if !strings.Contains(w.Body.String(), p) {
					t.Errorf("query %s missing %s", query, p)
				}
			}
			if tc.provider == "vidu" && obj["creations"] != nil {
				rows := obj["creations"].([]any)
				if len(rows) != 2 || rows[0].(map[string]any)["cover_url"] != paths[2] || rows[0].(map[string]any)["last_frame_url"] != nil || rows[1].(map[string]any)["last_frame_url"] != paths[3] {
					t.Error("Vidu result association lost")
				}
			}
			if tc.provider == "volcengine_media_enhance" {
				if result, ok := obj["result"].(map[string]any); ok {
					obj = result
				}
				if obj["duration"] != 15.5 || obj["duration_ms"] != float64(15500) || obj["duration_source"] != "provider" {
					t.Errorf("wrong duration %v/%v/%v", obj["duration"], obj["duration_ms"], obj["duration_source"])
				}
			}
		}
		if tc.provider == "volcengine_media_enhance" {
			// Terminal duration wins over a contradictory late callback, either order.
			w, _ := mediaReq(r.other, "POST", eventPath, "", resultBody(fmt.Sprintf("remote-%d", creates.Load()), strings.ReplaceAll(tc.result, "15500", "20000")), nil)
			var ms int64
			if err := r.db.Raw("SELECT duration_ms FROM task_artifacts WHERE task_id=? AND ordinal=1", id).Scan(&ms).Error; err != nil || w.Code != 200 || ms != 15500 {
				t.Fatalf("late duration %v %d %d", err, w.Code, ms)
			}
		}
	}
	id, cb := submit(true)
	path := mediaPath + "/" + id
	if tc.provider == "volcengine" {
		path = mediaArkPath + "/" + id
	}
	w, _ := mediaReq(r.app, "DELETE", path, r.key, "", nil)
	if w.Code < 200 || w.Code >= 300 || readRun(t, r.db, id).Phase != "cancel_pending" {
		t.Fatalf("cancel %d %s", w.Code, w.Body.String())
	}
	w, _ = mediaReq(r.other, "POST", cb, "", resultBody("remote-3", tc.cancelled), nil)
	if w.Code != 200 {
		t.Fatalf("cancel confirmation %d %s", w.Code, w.Body.String())
	}
	assertTerminal(t, r, id, "cancelled")
	if tc.provider == "minimax_video" && files.Load() != 2 {
		t.Fatalf("expected two file exchanges, got %d", files.Load())
	}
	if creates.Load() != 3 {
		t.Fatalf("unexpected creations %d", creates.Load())
	}
	t.Logf("fixture=%s/%s/%s seed=71 submits=%d queries=%d cancel_requests=%d files=%d outcomes=poll+callback+cancel artifacts=%v", tc.provider, tc.action, tc.version, creates.Load(), queries.Load(), cancels.Load(), files.Load(), tc.kinds)
}

func TestM10Native(t *testing.T) {
	t.Run("conversion shape", func(t *testing.T) {
		var sends atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			fmt.Fprintf(w, `{"task_id":"vidu-%d"}`, sends.Add(1))
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 20)
		setupMediaProvider(t, r, "vidu")
		for _, c := range []struct{ fields, field string }{
			{`"prompt":"wind","action":{"opaque":"private-input"}`, "action"},
			{`"content":[{"type":"text","text":"wind","extra_option":"private-input"}]`, "content.0.extra_option"},
			{`"content":[{"type":"text","text":"wind"},{"type":"image_url","image_url":{"url":"https://sample.invalid/a","placeholder":"private-input"}}]`, "content.1.image_url.placeholder"},
			{`"content":[{"type":"text","text":"wind"},{"type":"video_url","video_url":{"url":"https://sample.invalid/private-input"}}]`, "content.1.type"},
		} {
			w, _ := mediaReq(r.app, "POST", mediaPath, r.key, `{"model":"seedance-test",`+c.fields+"}", nil)
			if w.Code != 422 || !strings.Contains(w.Body.String(), c.field) || strings.Contains(w.Body.String(), "private-input") || sends.Load() != 0 {
				t.Errorf("unmapped %s code=%d calls=%d", c.field, w.Code, sends.Load())
			}
		}
	})
	t.Run("duration provenance and rollback", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 10)
		ids := make([]string, 0, 2)
		for _, d := range []string{"", `,"duration":8.5`} {
			w, out := mediaReq(r.app, "POST", mediaPath, r.key, strings.TrimSuffix(mediaBody, "}")+d+"}", nil)
			if w.Code != 202 {
				t.Fatalf("duration creation %d", w.Code)
			}
			ids = append(ids, out["id"].(string))
		}
		r.policy["disabled_adapters"] = []string{"volcengine/generate/ark-v3"}
		r.configure(t)
		w, _ := mediaReq(r.app, "POST", mediaPath, r.key, mediaBody, nil)
		if w.Code != 422 || ark.submits.Load() != 2 {
			t.Errorf("adapter rollback %d creates=%d", w.Code, ark.submits.Load())
		}
		for i, id := range ids {
			postMediaEvent(t, r, id, fmt.Sprintf("cgt-%d", i+1), "succeeded")
			assertTerminal(t, r, id, "succeeded")
			w, out := mediaReq(r.app, "GET", mediaPath+"/"+id, r.key, "", nil)
			if w.Code != 200 || out["actual_duration_ms"] != nil {
				t.Fatalf("fictional duration: %d actual=%v", w.Code, out["actual_duration_ms"])
			}
			switch i {
			case 0:
				if out["duration_source"] != "unknown" || out["duration"] != nil || out["duration_ms"] != nil {
					t.Errorf("missing duration mislabeled %v %v %v", out["duration_source"], out["duration"], out["duration_ms"])
				}
			case 1:
				if out["duration_source"] != "request" || out["duration"] != 8.5 || out["duration_ms"] != float64(8500) {
					t.Errorf("declared duration lost %v %v %v", out["duration_source"], out["duration"], out["duration_ms"])
				}
			}
		}
	})

	for _, tc := range nativeCases() {
		t.Run(tc.provider+"-"+tc.action, tc.execute)
	}
	t.Run("unmapped field rejected before dispatch", func(t *testing.T) {
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			calls.Add(1)
			io.WriteString(w, `{"task_id":"not-sent"}`)
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 10)
		setupMediaProvider(t, r, "vidu")
		w, _ := mediaReq(r.app, "POST", mediaPath, r.key, `{"model":"seedance-test","prompt":"wind","lens_profile":"sensitive-test-value"}`, nil)
		if w.Code != 422 || !strings.Contains(w.Body.String(), "lens_profile") || strings.Contains(w.Body.String(), "sensitive-test-value") || calls.Load() != 0 {
			t.Fatalf("unmapped field %d %s calls=%d", w.Code, w.Body.String(), calls.Load())
		}
	})
	t.Run("unrecognized statuses capped", func(t *testing.T) {
		var reads atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == "POST" {
				io.WriteString(w, `{"task_id":"pending"}`)
				return
			}
			reads.Add(1)
			io.WriteString(w, `{"state":"future-provider-state"}`)
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 10)
		setupMediaProvider(t, r, "vidu")
		id := submitVideoTask(t, r.app, r.key)
		for range 5 {
			mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
			r.other.srv.taskService.PollOnce(t.Context())
		}
		run := readRun(t, r.db, id)
		if reads.Load() != 3 || run.Phase == "terminal" || run.ReasonCode != "unknown_status" {
			t.Fatalf("unbounded or misclassified: reads=%d run=%+v", reads.Load(), run)
		}
		var hash string
		if err := r.db.Raw("SELECT unknown_status_hash FROM task_runs WHERE task_id=?", id).Scan(&hash).Error; err != nil || len(hash) != 64 {
			t.Fatalf("unknown status fingerprint missing %v", err)
		}
		cb, _ := signedMediaEvent(t, r, id)
		w, _ := mediaReq(r.other, "POST", cb, "", fmt.Sprintf(`{"task_id":"pending","state":"success","creations":[{"url":"%s/out"}]}`, up.URL), nil)
		if w.Code != 200 {
			t.Fatalf("callback after retries %d", w.Code)
		}
		assertTerminal(t, r, id, "succeeded")
	})
}
