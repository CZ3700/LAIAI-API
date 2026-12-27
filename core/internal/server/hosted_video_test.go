package server

import (
	"bytes"
	"encoding/json"
	"github.com/laiai/laiai-next/core/internal/task"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestE05HostedVideo(t *testing.T) {
	for _, encoding := range []string{"json", "form", "legacy"} {
		t.Run(encoding, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 10)
			if encoding != "legacy" {
				enableHostMedia(t, r.app, hostMediaMap)
			}
			var w *httptest.ResponseRecorder
			var out map[string]any
			if encoding == "form" {
				var b bytes.Buffer
				form := multipart.NewWriter(&b)
				_ = form.WriteField("model", "seedance-test")
				_ = form.WriteField("prompt", "a sunset")
				if err := form.Close(); err != nil {
					t.Fatal(err)
				}
				w, out = mediaReq(r.app, "POST", mediaPath, r.key, b.String(), map[string]string{"Content-Type": form.FormDataContentType()})
			} else {
				w, out = mediaReq(r.app, "POST", mediaPath, r.key, `{"model":"seedance-test","prompt":"a sunset"}`, nil)
			}
			if w.Code != 200 && w.Code != 202 || ark.submits.Load() != 1 {
				t.Fatalf("submit %d %v", w.Code, out)
			}
			id, _ := out["id"].(string)
			if encoding == "legacy" {
				if out["object"] != "video.generation" || out["task_id"] != id || w.Code != 202 {
					t.Fatalf("legacy changed %d %v", w.Code, out)
				}
				return
			}
			if w.Code != 200 || out["phase"] != nil || out["reason_code"] != nil || out["object"] != "video" || out["status"] != "queued" || out["task_id"] != nil || out["created_at"] == nil || out["progress"] == nil || !strings.HasPrefix(id, "tsk_") {
				t.Fatalf("bad accepted object: %v", out)
			}
			ark.queryState.Store(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://private.example/never"},"usage":{"completion_tokens":72}}`)
			mediaSQL(t, r.peer, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
			r.other.srv.taskService.PollOnce(t.Context())
			assertTerminal(t, r, id, task.StatusSucceeded)
			w, out = mediaReq(r.other, "GET", mediaPath+"/"+id, r.key, "", nil)
			data, _ := json.Marshal(out)
			if w.Code != 200 || out["object"] != "video" || out["status"] != "completed" || out["task_id"] != nil || out["id"] != id || out["progress"] != float64(100) || out["completed_at"] == nil || bytes.Contains(data, []byte("private.example")) {
				t.Fatalf("retrieval %d %s", w.Code, w.Body.String())
			}
			w, _ = mediaReq(r.app, "GET", "/v1/responses/resp_media_"+strings.TrimPrefix(id, "tsk_"), r.key, "", nil)
			if w.Code != 404 {
				t.Fatalf("other endpoint %d", w.Code)
			}
			mediaSQL(t, r.db, `UPDATE task_artifacts SET reference_enc='unavailable' WHERE task_id=?`, id)
			if w, _ := mediaReq(r.other, "GET", mediaPath+"/"+id, r.key, "", nil); w.Code != 503 {
				t.Errorf("unreadable reference reported as %d", w.Code)
			}
		})
	}
}

func TestE05HostedVideoInputs(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 60)
	enableHostMedia(t, r.app, hostMediaMap)
	before := hostLedger(t, r)
	for _, extra := range []string{`"content":[]`, `"Content":null`, `"content":"lost"`, `"content":{"type":"image"}`, `"Model":"other"`} {
		w, _ := mediaReq(r.app, "POST", mediaPath, r.key, `{"model":"seedance-test","prompt":"test",`+extra+`}`, nil)
		if w.Code < 400 || w.Code >= 500 {
			t.Errorf("ignored %s, status %d", extra, w.Code)
		}
	}
	if ark.submits.Load() != 0 || hostLedger(t, r) != before {
		t.Error("conflict reached dispatch or ledger")
	}
	const body = `{"model":"seedance-test","prompt":"test","seed":17,"watermark":false,"generate_audio":true,"seconds":"5"}`
	hdr := map[string]string{"Idempotency-Key": "same-media-videos"}
	w, out := mediaReq(r.app, "POST", mediaPath, r.key, body, hdr)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	id := out["id"]
	send := func(seed string) (int, any) {
		var b bytes.Buffer
		form := multipart.NewWriter(&b)
		for k, v := range map[string]string{"model": "seedance-test", "prompt": "test", "seed": seed, "watermark": "false", "generate_audio": "true", "seconds": "5"} {
			if err := form.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		hdr["Content-Type"] = form.FormDataContentType()
		w, got := mediaReq(r.app, "POST", mediaPath, r.key, b.String(), hdr)
		return w.Code, got["id"]
	}
	if code, got := send("17"); code != 200 || got != id {
		t.Errorf("equivalent form %d %v", code, got)
	}
	if code, _ := send("18"); code != 409 {
		t.Errorf("changed input %d", code)
	}
	if code, _ := send("17.4"); code != 400 && code != 422 {
		t.Errorf("invalid input %d", code)
	}
	if ark.submits.Load() != 1 {
		t.Errorf("submits %d", ark.submits.Load())
	}
}
