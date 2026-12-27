package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/task"
)

const hostMediaMap = `[{"model":"seedance-test","vendor":"doubao","operations":["responses","video"]}]`
const hostedBackgroundRequest = `{"model":"seedance-test","background":true,"input":"sunset"}`

func enableHostMedia(t *testing.T, a *gin999, rules string) {
	t.Helper()
	m, err := task.ParseMediaHosts(rules)
	if err != nil {
		t.Fatal(err)
	}
	a.srv.taskService.MediaHosts = m
}

func TestE05HostMediaBackground(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 8)
	for _, a := range []*gin999{r.app, r.other} {
		enableHostMedia(t, a, hostMediaMap)
	}
	const path = "/v1/responses"
	hdr := map[string]string{"Idempotency-Key": "media-same"}
	w, out := mediaReq(r.app, "POST", path, r.key, hostedBackgroundRequest, hdr)
	id, _ := out["id"].(string)
	if w.Code != 200 || out["object"] != "response" || !strings.HasPrefix(id, "resp_media_") || out["background"] != true || (out["status"] != "queued" && out["status"] != "in_progress") || ark.submits.Load() != 1 {
		t.Fatalf("accepted %d %#v calls=%d", w.Code, out, ark.submits.Load())
	}
	w, replay := mediaReq(r.other, "POST", path, r.key, hostedBackgroundRequest, hdr)
	if w.Code != 200 || replay["id"] != id || ark.submits.Load() != 1 {
		t.Fatalf("replay %d %#v", w.Code, replay)
	}
	for _, bad := range []string{strings.Replace(hostedBackgroundRequest, "true", "false", 1), strings.Replace(hostedBackgroundRequest, "sunset", "moon", 1)} {
		w, _ = mediaReq(r.app, "POST", path, r.key, bad, hdr)
		if w.Code != 409 {
			t.Fatalf("changed request %d", w.Code)
		}
	}
	w, _ = mediaReq(r.app, "POST", mediaPath, r.key, `{"model":"seedance-test","prompt":"sunset"}`, hdr)
	if w.Code != 409 {
		t.Fatalf("other operation %d", w.Code)
	}
	unrelated := issueControlledKey(t, r.app, r.token, nil)
	peerKey, err := identity.VerifyKey(r.db, unrelated, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r.policy["shared_readers"] = map[uint64][]uint64{r.org: {peerKey.ID}}
	r.configure(t)
	w, _ = mediaReq(r.other, "GET", path+"/"+id, unrelated, "", nil)
	if w.Code != 404 {
		t.Fatalf("other key read %d", w.Code)
	}
	w, _ = mediaReq(r.other, "GET", path+"/"+id, r.key, "", nil)
	if w.Code != 200 {
		t.Fatalf("owner read %d", w.Code)
	}
	taskID := "tsk_" + strings.TrimPrefix(id, "resp_media_")
	ark.queryState.Store(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://private.example/never"},"usage":{"completion_tokens":1234}}`)
	mediaSQL(t, r.peer, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", taskID)
	r.other.srv.taskService.PollOnce(t.Context())
	assertTerminal(t, r, taskID, task.StatusSucceeded)
	for _, alternate := range []string{mediaPath + "/" + taskID, mediaPath + "/" + taskID + "/content",
		"/v1/tasks/" + taskID + "/artifacts", "/v1/tasks/" + taskID + "/artifacts/1/content", mediaArkPath + "/" + taskID} {
		if other, _ := mediaReq(r.other, "GET", alternate, unrelated, "", nil); other.Code != 404 {
			t.Errorf("shared reader saw a private Response at %s (%d)", alternate, other.Code)
		}
	}
	if list, _ := mediaReq(r.other, "GET", mediaArkPath+"?page_size=1", unrelated, "", nil); list.Code != 200 || strings.Contains(list.Body.String(), taskID) {
		t.Errorf("shared list %d %s", list.Code, list.Body.String())
	}
	enableHostMedia(t, r.other, "")
	w, final := mediaReq(r.other, "GET", path+"/"+id, r.key, "", nil)
	data, _ := json.Marshal(final["output"])
	if w.Code != 200 || final["status"] != "completed" || final["id"] != id || !strings.Contains(string(data), taskID) || strings.Contains(w.Body.String(), "private.example") || strings.Contains(w.Body.String(), "cgt-") || ark.submits.Load() != 1 {
		t.Fatalf("retrieval %d %s", w.Code, w.Body.String())
	}
	w, _ = mediaReq(r.app, "POST", path+"/"+id+"/cancel", r.key, "{}", nil)
	if w.Code < 400 {
		t.Fatal("cannot claim unsupported remote cancellation")
	}
}

func TestE05HostMediaNoFallback(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 5)
	enableHostMedia(t, r.app, hostMediaMap)
	for _, bad := range []string{`"tools":[{}]`, `"previous_response_id":"resp_m"`, `"stream":true`, `"store":false`, `"client_prompt":"try"`, `"provider":"openai"`} {
		body := strings.TrimSuffix(hostedBackgroundRequest, "}") + "," + bad + "}"
		w, _ := mediaReq(r.app, "POST", "/v1/responses", r.key, body, nil)
		if w.Code != 400 && w.Code != 422 {
			t.Fatalf("field %s %d", bad, w.Code)
		}
	}
	delete(r.policy, "org_ids")
	r.configure(t)
	w, _ := mediaReq(r.app, "POST", "/v1/responses", r.key, hostedBackgroundRequest, nil)
	if w.Code < 400 || ark.submits.Load() != 0 {
		t.Fatalf("no grant %d calls=%d", w.Code, ark.submits.Load())
	}
}
