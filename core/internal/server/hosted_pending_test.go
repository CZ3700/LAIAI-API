package server

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestHostedVideoUnconfirmedDelivery(t *testing.T) {
	var sends atomic.Int32
	r := reviewRig(t, func(w http.ResponseWriter, _ *http.Request) {
		sends.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	for _, a := range []*gin999{r.app, r.other} {
		enableHostMedia(t, a, hostMediaMap)
	}
	const body = `{"model":"seedance-test","prompt":"a sunset"}`
	headers := map[string]string{"Idempotency-Key": "confirm-only"}
	post, initial := mediaReq(r.app, "POST", mediaPath, r.key, body, headers)
	id, _ := initial["id"].(string)
	if id == "" || readRun(t, r.db, id).Phase != "confirming" {
		t.Fatalf("expected pending local task, got %d %v", post.Code, initial)
	}
	replay, again := mediaReq(r.other, "POST", mediaPath, r.key, body, headers)
	read, current := mediaReq(r.other, "GET", mediaPath+"/"+id, r.key, "", nil)
	check := func(label string, w *httptest.ResponseRecorder, out map[string]any, code int) {
		t.Helper()
		if w.Code != code || w.Header().Get("Retry-After") != "5" || w.Header().Get("Cache-Control") != "private, no-store" || out["id"] != id || out["object"] != "video" || out["status"] != "queued" || out["phase"] != "confirming" || out["reason_code"] != "acceptance_unknown" || out["result_url"] != nil || out["task_id"] != nil || out["error"] != nil {
			t.Errorf("%s %d %v", label, w.Code, out)
		}
	}
	check("post", post, initial, http.StatusAccepted)
	check("replay", replay, again, http.StatusAccepted)
	check("read", read, current, http.StatusOK)
	if sends.Load() != 1 {
		t.Errorf("submitted %d times", sends.Load())
	}
}
