package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const aliVideoSize = `{"model":"seedance-test","input":{"prompt":"run","media":[{"type":"reference_image","url":"https://cdn.invalid/1"},{"type":"reference_video","url":"https://cdn.invalid/2"}]},"parameters":{"duration":8,"size":"1280*720","audio":true}}`

func TestE05VendorAlibabaVideoPrice(t *testing.T) {
	var posts, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "POST" {
			raw, _ := io.ReadAll(req.Body)
			if req.URL.Path != "/bridge"+aliT2V || !strings.Contains(string(raw), `"size":"1280*720"`) || strings.Contains(string(raw), `"resolution":`) || !strings.Contains(string(raw), `"reference_video"`) {
				t.Error("derived pricing fields appeared on native wire")
			}
			fmt.Fprintf(w, `{"output":{"task_id":"private-video-%d","task_status":"PENDING"}}`, posts.Add(1))
			return
		}
		n := polls.Add(1)
		if req.URL.Path != fmt.Sprintf("/bridge%sprivate-video-%d", aliQuery, n) {
			t.Error("wrong polling route")
		}
		fmt.Fprintf(w, `{"output":{"task_id":"private-video-%d","task_status":"SUCCEEDED","video_url":"https://cdn.invalid/out?sig=private-video"},"usage":{"output_video_duration":6}}`, n)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL+"/bridge/compatible-mode/v1/", 50)
	setupMediaProvider(t, r, "dashscope")
	app := alibabaApp(t, r)
	for _, bad := range []string{`"size":"720*1280","resolution":"1080P"`, `"size":"invalid"`, `"size":123`, `"size":"-1*720"`, `"size":"1e999k"`, `"resolution":"720p","n":4`} {
		w, _ := mediaReq(app, "POST", "/ali"+aliT2V, r.key, strings.Replace(aliVideoSize, `"size":"1280*720"`, bad, 1), nil)
		if w.Code != 400 || posts.Load() != 0 {
			t.Errorf("invalid native price selector accepted %s status=%d", bad, w.Code)
		}
	}
	run := func(t *testing.T, app *gin999, hold, cost string) {
		w, _ := mediaReq(app, "POST", "/ali"+aliT2V, r.key, aliVideoSize, nil)
		if w.Code != 200 {
			t.Fatalf("video submit status=%d", w.Code)
		}
		id, _ := aliOutput(t, w.Body.Bytes(), "PENDING")
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, "succeeded")
		assertAliCost(t, r, id, "video", hold, cost, 0)
		assertAliAccount(t, r)
		var valid bool
		if err := r.db.Raw(`SELECT lower(features_json::jsonb->>'resolution')='720p' AND (features_json::jsonb->>'has_video')::boolean AND (features_json::jsonb->>'has_audio')::boolean AND (features_json::jsonb->>'image_ref_count')::integer=1 FROM tasks WHERE task_id=?`, id).Scan(&valid).Error; err != nil || !valid {
			t.Errorf("native media pricing facts missing %v", err)
		}
	}
	t.Run("static", func(t *testing.T) { run(t, app, "32", "32") })
	rule := mediaBillingRule(t, r)
	mediaSQL(t, r.db, `UPDATE billing_rules SET billing_type='duration',billing_rule='video_resolution',duration_rate=0.1,pricing_tiers='[{"resolution":"720p","rate":0.25},{"resolution":"1080p","rate":0.5}]' WHERE id=?`, rule)
	t.Run("duration", func(t *testing.T) { run(t, alibabaApp(t, r), "0.80", "0.60") })
}

func TestE05VendorAlibabaVideoPriceIsolation(t *testing.T) {
	var posts atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		posts.Add(1)
		w.WriteHeader(400)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 50)
	setupMediaProvider(t, r, "dashscope")
	mediaSQL(t, r.db, `UPDATE model_prices SET image_usd=0.035,output_usd_per_1m=0 WHERE model='seedance-test'`)
	for _, mode := range []string{"static", "image_rule"} {
		if mode == "image_rule" {
			rule := mediaBillingRule(t, r)
			mediaSQL(t, r.db, `UPDATE billing_rules SET billing_type='requests',billing_rule='per_image',fixed_rate=0.05 WHERE id=?`, rule)
		}
		app := alibabaApp(t, r)
		for _, path := range []string{aliT2V, aliI2V} {
			w, _ := mediaReq(app, "POST", "/ali"+path, r.key, aliVideoBody, nil)
			if w.Code != 400 || posts.Load() != 0 {
				t.Errorf("%s wrong video authorization status=%d hits=%d", mode, w.Code, posts.Load())
			}
		}
	}
	assertAliAccount(t, r)
}

func TestE05VendorAlibabaVideoLegacyReplay(t *testing.T) {
	var posts atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, `{"output":{"task_id":"private-video-%d","task_status":"PENDING"}}`, posts.Add(1))
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 50)
	setupMediaProvider(t, r, "dashscope")
	app := alibabaApp(t, r)
	for i, pair := range [][2]*gin999{{r.app, app}, {app, r.app}} {
		headers := map[string]string{"Idempotency-Key": fmt.Sprintf("switch-%d", i)}
		body := `{"model":"seedance-test","input":{"prompt":"run"},"parameters":{"duration":7,"resolution":"720P","audio":false}}`
		w, _ := mediaReq(pair[0], "POST", aliT2V, r.key, body, headers)
		if w.Code != 200 {
			t.Fatalf("initial status=%d", w.Code)
		}
		original, _ := aliOutput(t, w.Body.Bytes(), "PENDING")
		w, _ = mediaReq(pair[1], "POST", aliT2V, r.key, body, headers)
		if w.Code != 200 {
			t.Errorf("existing task conflicted after toggle status=%d", w.Code)
			continue
		}
		replay, _ := aliOutput(t, w.Body.Bytes(), "PENDING")
		if original != replay || posts.Load() != int32(i+1) {
			t.Error("task duplicated across rollout")
		}
	}
}

func TestE05VendorAlibabaVideoReceipts(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"code":"InvalidParameter","message":"private-request"}`)
			return
		}
		fmt.Fprint(w, `{"output":{"task_id":"private-key?sig=private-secret","task_status":"PENDING"}}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 50)
	setupMediaProvider(t, r, "ali")
	app := alibabaApp(t, r)
	for _, status := range []int{400, 202} {
		before := calls.Load()
		headers := map[string]string{"Idempotency-Key": fmt.Sprintf("receipt-%d", status)}
		for _, prefix := range []string{"/ali", "/alibaba"} {
			w, _ := mediaReq(app, "POST", prefix+aliI2V, r.key, aliVideoBody, headers)
			if w.Code != status || strings.Contains(w.Body.String(), "private-") {
				t.Errorf("receipt replay HTTP=%d want=%d", w.Code, status)
			}
			if status == 202 && (!strings.Contains(w.Body.String(), `"phase":"confirming"`) || w.Header().Get("Retry-After") != "5") {
				t.Error("missing unknown acceptance state or polling delay")
			}
		}
		if calls.Load() != before+1 {
			t.Error("idempotent receipt re-dispatched")
		}
	}
	var held bool
	if err := r.peer.Raw(`SELECT count(*)=1 AND bool_and(h.amount=32 AND h.status=0) FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id WHERE t.org_id=? AND t.status='queued'`, r.org).Scan(&held).Error; err != nil || !held {
		t.Error("unknown receipt was not retained")
	}
}
