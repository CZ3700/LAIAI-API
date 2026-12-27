package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

const omniModel = "gemini-omni-1.2-flash"
const omniPath = "/edge/v1beta1/projects/lab-vertex/locations/global/interactions"
const omniRules = `[{"model":"gemini-omni-1.2-flash","vendor":"vertex-ai","operations":["responses","video"]}]`
const omniVideos = `{"model":"gemini-omni-1.2-flash","prompt":"blue sky","seconds":"15","size":"720x1280","seed":0}`
const omniResponses = `{"model":"gemini-omni-1.2-flash","input":"blue sky","duration":15,"aspect_ratio":"9:16","seed":0,"background":true}`
const omniExpected = `{"model":"gemini-omni-1.2-flash","input":[{"type":"text","text":"blue sky"}],"response_format":[{"type":"video","duration":"15s","delivery":"inline","aspect_ratio":"9:16","resolution":"720p"}],"background":true,"store":true,"generation_config":{"seed":0,"video_config":{"task":"text_to_video"}}}`

func omniVideoClip(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../task/testdata/omni.mp4")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestE05VertexOmni(t *testing.T) {
	video := omniVideoClip(t)
	first := base64.StdEncoding.EncodeToString(video)
	// Valid but different MP4. Integrity must be checked after validation.
	second := base64.StdEncoding.EncodeToString(append(video, "\x00\x00\x00\x08free"...))
	var posts, gets, tokens atomic.Int32
	var changed atomic.Bool
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/token" && req.Method == "POST" && req.FormValue("assertion") != "" {
			tokens.Add(1)
			fmt.Fprint(w, `{"access_token":"synthetic-omni","expires_in":3600}`)
			return
		}
		if req.Header.Get("X-Goog-User-Project") != "lab-vertex" || req.Header.Get("Authorization") != "Bearer synthetic-omni" || req.URL.RawQuery != "" || req.Header.Get("Idempotency-Key") != "" {
			t.Error("wrong Vertex identity")
		}
		if req.Method == "POST" && req.URL.Path == omniPath {
			n := posts.Add(1)
			var raw json.RawMessage
			if json.NewDecoder(req.Body).Decode(&raw) != nil || !hostJSONEqual(raw, omniExpected) {
				t.Errorf("unexpected request %s", raw)
			}
			fmt.Fprintf(w, `{"id":"int_%d","object":"interaction","model":"gemini-omni-1.2-flash","status":"in_progress"}`, n)
			return
		}
		id := fmt.Sprintf("int_%d", posts.Load())
		if req.Method != "GET" || req.URL.Path != omniPath+"/"+id {
			t.Errorf("unexpected hop %s %s", req.Method, req.URL.Path)
			w.WriteHeader(404)
			return
		}
		gets.Add(1)
		clip := first
		if changed.Load() {
			clip = second
		}
		fmt.Fprintf(w, `{"id":%q,"status":"completed","steps":[{"type":"model_thought","summary":"secret"},{"type":"model_output","content":[{"type":"video","mime_type":"video/mp4","data":%q}]}]}`, id, clip)
	}))
	defer origin.Close()
	r := newMediaRig(t, origin.URL, 300)
	setupMediaProvider(t, r, "volcengine")
	enableCreative(t, r, origin.URL+"/edge/v1", "vertex", omniModel)
	sa := cloudServiceAccount(t, origin.URL+"/token")
	replaceMediaAccount(t, r, "vertex", sa)
	gateway := mediaServer(t, r.db, "gateway")
	enableHostMedia(t, gateway, omniRules)
	w, _ := mediaReq(gateway, "POST", mediaPath, r.key, omniVideos, nil)
	if w.Code < 400 || tokens.Load() != 0 || posts.Load() != 0 {
		t.Fatalf("regional routed %d tokens=%d calls=%d", w.Code, tokens.Load(), posts.Load())
	}
	replaceMediaAccount(t, r, "vertex", strings.Replace(sa, "us-east5|", "global|", 1))
	gateway = mediaServer(t, r.db, "gateway")
	enableHostMedia(t, gateway, omniRules)
	for i, tc := range []struct{ path, body string }{{mediaPath, omniVideos}, {"/v1/responses", omniResponses}} {
		changed.Store(false)
		before := hostLedger(t, r)
		hdr := map[string]string{"Idempotency-Key": fmt.Sprintf("omni-%d", i)}
		w, out := mediaReq(gateway, "POST", tc.path, r.key, tc.body, hdr)
		id, _ := out["id"].(string)
		if w.Code != 200 || id == "" || int(posts.Load()) != i+1 {
			t.Fatalf("%s receipt=%d %s calls=%d", tc.path, w.Code, w.Body.String(), posts.Load())
		}
		w, out = mediaReq(gateway, "POST", tc.path, r.key, tc.body, hdr)
		if w.Code != 200 || out["id"] != id || int(posts.Load()) != i+1 {
			t.Fatal("duplicate dispatch")
		}
		taskID := id
		if i == 1 {
			taskID = "tsk_" + strings.TrimPrefix(id, "resp_media_")
		}
		if i == 1 {
			w, _ = mediaReq(gateway, "DELETE", "/v1/video/generations/"+taskID, r.key, "", nil)
			if w.Code != 200 || readRun(t, r.db, taskID).Phase != "cancel_pending" {
				t.Fatalf("pending cancellation=%d %s", w.Code, w.Body.String())
			}
		}
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, taskID, "succeeded")
		var trace struct {
			Version, RequestID, Confirmation string
			Code                             int
			Exact                            bool
		}
		if err := r.peer.Raw(`SELECT s.trace_adapter_version AS version, r.initial_request_id AS request_id,
		  s.confirmation, s.trace_status_code AS code, h.status=1 AND h.captured_amount=0.03123456
		  AND t.cost_usd=h.captured_amount AND t.hold_amount_usd=t.cost_usd AS exact
		  FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN task_steps s USING(task_id) JOIN task_runs r USING(task_id)
		  WHERE t.task_id=? AND t.workflow_version=2 AND t.org_id=?`, taskID, r.org).Scan(&trace).Error; err != nil || trace.Version != "vertex-omni-v1beta1" || trace.Confirmation != "accepted" || trace.Code != 200 || trace.RequestID == "" || !trace.Exact {
			t.Fatalf("settlement %s %+v err=%v", tc.path, trace, err)
		}
		w, out = mediaReq(r.other, "GET", tc.path+"/"+id, r.key, "", nil)
		if w.Code != 200 || out["status"] != "completed" || strings.Contains(w.Body.String(), "int_") {
			t.Fatalf("status=%d %s", w.Code, w.Body.String())
		}
		path := "/v1/tasks/" + taskID + "/artifacts/1/content"
		if i == 0 {
			path = mediaPath + "/" + id + "/content"
		}
		w, _ = mediaReq(r.other, "GET", path, r.key, "", nil)
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), video) || w.Header().Get("Content-Type") != "video/mp4" {
			t.Fatalf("content=%d %q", w.Code, w.Body.String())
		}
		changed.Store(true)
		w, _ = mediaReq(r.other, "GET", path, r.key, "", nil)
		if w.Code < 400 || strings.Contains(w.Body.String(), "bad") {
			t.Fatalf("changed=%d %s", w.Code, w.Body.String())
		}
		after := hostLedger(t, r)
		if after.Captures-before.Captures != 1 || after.Releases != before.Releases {
			t.Fatal("incorrect settlement")
		}
	}
	if posts.Load() != 2 || gets.Load() != 6 {
		t.Fatalf("post/get=%d/%d", posts.Load(), gets.Load())
	}
}
