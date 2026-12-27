package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const xaModel = "grok-imagine-video"

func addXAIVideo(t *testing.T, r *mediaRig, base string) {
	t.Helper()
	w, out := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "xai-video", "provider": "xai_video", "base_url": base + "/v1", "api_key": "sk-fake-xai", "models": []string{xaModel}})
	if w.Code != 201 {
		t.Fatalf("channel=%d %.180v", w.Code, out)
	}
	w, out = r.app.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{"model": xaModel, "per_call_usd": "0.75", "input_usd_per_1m": "0", "output_usd_per_1m": "0"})
	if w.Code != 200 {
		t.Fatalf("quote %d %.150v", w.Code, out)
	}
	r.policy["models"].(map[string]any)[xaModel] = map[string]any{"create_rpm": 500}
	r.configure(t)
}

func allowXAIVideo(t *testing.T, r *mediaRig) {
	t.Helper()
	var id uint64
	if err := r.db.Raw("SELECT id FROM channels WHERE name='xai-video'").Scan(&id).Error; err != nil || id == 0 {
		t.Fatal(err)
	}
	var grants []map[string]any
	for _, v := range [][2]string{{"generate", "none"}, {"generate", "image"}, {"generate", "references"}, {"edit", "url"}, {"extend", "url"}} {
		grants = append(grants, map[string]any{"provider": "xai_video", "channel_id": id, "channel_config_id": 0, "model": xaModel, "action": v[0], "reference": v[1], "adapter_version": "xai-v1", "input": "json", "output": "json"})
	}
	r.policy["capabilities"] = grants
	r.configure(t)
}

func TestE05XAIVideo(t *testing.T) {
	var posts, polls, legacy atomic.Int32
	var fail atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/contents/generations/tasks" {
			legacy.Add(1)
			fmt.Fprint(w, `{"id":"old-ark"}`)
			return
		}
		if req.Header.Get("Authorization") != "Bearer sk-fake-xai" || req.URL.RawQuery != "" {
			t.Errorf("wrong auth or query")
		}
		if req.Method == "POST" {
			n := posts.Add(1)
			var b map[string]any
			if json.NewDecoder(req.Body).Decode(&b) != nil || b["model"] != xaModel || b["prompt"] != "storm" || b["seconds"] != nil || b["content"] != nil {
				t.Errorf("POST %s wrong body %.220v", req.URL, b)
			}
			switch req.URL.Path {
			case "/v1/videos/generations":
				if b["resolution"] != "720p" || b["duration"] != float64(5) || b["image"] == nil {
					t.Errorf("generation fields %v", b)
				}
			case "/v1/videos/edits":
				if b["resolution"] != nil || b["duration"] != nil || b["video"] == nil {
					t.Errorf("edit fields %v", b)
				}
			case "/v1/videos/extensions":
				if b["resolution"] != nil || b["duration"] != float64(6) || b["video"] == nil {
					t.Errorf("extension fields %v", b)
				}
			default:
				t.Errorf("wrong operation %s", req.URL)
			}
			if fail.Load() {
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":{"code":"invalid_argument","message":"invalid input private-upstream-diagnostic"}}`)
				return
			}
			fmt.Fprintf(w, `{"request_id":"remote-%d"}`, n)
			return
		}
		if req.Method != "GET" || !strings.HasPrefix(req.URL.Path, "/v1/videos/remote-") {
			t.Errorf("unexpected query %s %s", req.Method, req.URL)
		}
		polls.Add(1)
		fmt.Fprintf(w, `{"status":"done","model":"grok-imagine-video","video":{"respect_moderation":true,"url":"https://example.org/xai-private.mp4?sig=private","duration":5.5},"usage":{"cost_in_usd_ticks":123}}`)
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 500)
	vendors, err := ParseVendorIngress("xai")
	if err != nil {
		t.Fatal(err)
	}
	addXAIVideo(t, r, up.URL)
	cases := map[string]string{
		"generations": `{"model":"grok-imagine-video","prompt":"storm","image":{"url":"https://example.org/img.jpg"},"seconds":"5","resolution":"720p"}`,
		"edits":       `{"model":"grok-imagine-video","prompt":"storm","video":{"url":"https://example.org/main.mp4"}}`,
		"extensions":  `{"model":"grok-imagine-video","prompt":"storm","video":{"url":"https://example.org/main.mp4"}}`,
	}
	disabled := vendorServer(t, r.db, "gateway", nil)
	app := vendorServer(t, r.peer, "gateway", vendors)
	for op, body := range cases {
		path := "/v1/videos/" + op
		w, _ := mediaReq(disabled, "POST", "/xai"+path, r.key, body, nil)
		if w.Code != 404 {
			t.Fatalf("available without gate %d", w.Code)
		}
		for _, prefix := range []string{"", "/xai"} {
			w, _ = mediaReq(app, "POST", prefix+path, r.key, body, nil)
			if w.Code != 422 || posts.Load() != 0 {
				t.Fatalf("ungranted %d %.180s sent=%d", w.Code, w.Body.String(), posts.Load())
			}
		}
	}
	allowXAIVideo(t, r)
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		for op, body := range cases {
			for _, prefix := range []string{"", "/xai"} {
				path := prefix + "/v1/videos/"
				before := posts.Load()
				vendorHTTP(t, base, "POST", path+op, "", body, 401)
				vendorHTTP(t, base, "GET", path+"unknown", "", "", 401)
				vendorHTTP(t, base, "GET", path+"unknown", r.key, "", 404)
				vendorHTTP(t, base, "POST", path+op, r.key, strings.TrimSuffix(body, "}")+`,"callback_url":"https://example.invalid"}`, 422)
				if before != posts.Load() {
					t.Error("unexpected dispatch")
				}
				raw := vendorHTTP(t, base, "POST", path+op, r.key, body, 200)
				var receipt struct {
					ID string `json:"request_id"`
				}
				if json.Unmarshal(raw, &receipt) != nil || !strings.HasPrefix(receipt.ID, "tsk_") || strings.Contains(string(raw), "remote-") {
					t.Fatalf("receipt %s", raw)
				}
				id := receipt.ID
				raw = vendorHTTP(t, base, "GET", path+id, r.key, "", 202)
				if !strings.Contains(string(raw), `"status":"pending"`) {
					t.Fatalf("pending %s", raw)
				}
				r.other.srv.taskService.PollOnce(t.Context())
				assertTerminal(t, r, id, "succeeded")
				raw = vendorHTTP(t, base, "GET", path+id, r.key, "", 200)
				if !strings.Contains(string(raw), `"done"`) || !strings.Contains(string(raw), "/v1/") || !strings.Contains(string(raw), id) || !strings.Contains(string(raw), `"duration":5.5`) || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "remote-") {
					t.Fatalf("done %s", raw)
				}
				var paid bool
				if err := r.db.Raw(`SELECT cost_usd=0.75 AND request_meta_json::jsonb->>'adapter_version'='xai-v1' AND request_meta_json::jsonb->>'vendor_cost_ticks'='123' FROM tasks WHERE task_id=?`, id).Scan(&paid).Error; err != nil || !paid {
					t.Fatalf("settlement %t %v", paid, err)
				}
				fail.Store(true)
				rejected := vendorHTTP(t, base, "POST", path+op, r.key, body, 400)
				fail.Store(false)
				if strings.Contains(string(rejected), "private") || posts.Load() != before+2 {
					t.Fatalf("rejection %.160s dispatches=%d", rejected, posts.Load())
				}
			}
		}
	})
	if polls.Load() == 0 || polls.Load()*2 != posts.Load() {
		t.Fatal("query/submit totals", polls.Load(), posts.Load())
	}
	w, out := mediaReq(app, "POST", "/v1/videos/generations", r.key, mediaBody, nil)
	if w.Code != 202 || legacy.Load() != 1 {
		t.Fatalf("changed legacy submission %d %.200s", w.Code, w.Body.String())
	}
	id := out["id"].(string)
	w, _ = mediaReq(app, "GET", "/xai/v1/videos/"+id, r.key, "", nil)
	if w.Code != 404 {
		t.Fatal("cross-provider access", w.Code)
	}
	w, out = mediaReq(app, "GET", "/v1/videos/"+id, r.key, "", nil)
	if w.Code != 200 || out["id"] != id {
		t.Fatalf("changed legacy view %d %.200s", w.Code, w.Body.String())
	}
}

func TestE05XAIFiltered(t *testing.T) {
	var polls, posts atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "POST" {
			fmt.Fprintf(w, `{"request_id":"remote-%d"}`, posts.Add(1))
			return
		}
		switch polls.Add(1) {
		case 1:
			fmt.Fprint(w, `{"status":"done","video":{"respect_moderation":false,"url":"https://example.org/private"},"usage":{"cost_in_usd_ticks":222}}`)
		case 2:
			fmt.Fprint(w, `{"status":"failed","error":{"message":"secret"},"usage":{"cost_in_usd_ticks":"124"}}`)
		default:
			fmt.Fprint(w, `{"status":"expired"}`)
		}
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 500)
	addXAIVideo(t, r, up.URL)
	allowXAIVideo(t, r)
	app := vendorServer(t, r.peer, "gateway", VendorIngress{"xai": true})
	for i, want := range []string{"222", "124", "0"} {
		w, out := mediaReq(app, "POST", "/xai/v1/videos/generations", r.key, `{"model":"grok-imagine-video","prompt":"still"}`, nil)
		id, _ := out["request_id"].(string)
		if w.Code != 200 || id == "" {
			t.Fatalf("create %d %.140s", w.Code, w.Body.String())
		}
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, "failed")
		w, out = mediaReq(app, "GET", "/xai/v1/videos/"+id, r.key, "", nil)
		if w.Code != 200 || out["video"] != nil || out["status"] != "failed" && !(i == 2 && out["status"] == "expired") || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("failed task %s", w.Body.String())
		}
		var clean bool
		if err := r.db.Raw(`SELECT h.status=2 AND k.used_amount=0 AND t.cost_usd=0 AND COALESCE(t.request_meta_json::jsonb->>'vendor_cost_ticks','0')=? AND NOT EXISTS (SELECT 1 FROM task_artifacts WHERE task_id=t.task_id) FROM tasks t JOIN api_keys k ON t.api_key_id=k.id JOIN ledger_holds h ON t.hold_id=h.id WHERE t.task_id=?`, want, id).Scan(&clean).Error; err != nil || !clean {
			t.Fatalf("outcome %d release=%t err=%v", i, clean, err)
		}
	}
}

func TestE05XAIScopeAndProgress(t *testing.T) {
	var sent, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "POST" {
			sent.Add(1)
			fmt.Fprint(w, `{"request_id":"physical-xai"}`)
			return
		}
		switch polls.Add(1) {
		case 1:
			w.WriteHeader(202)
			fmt.Fprint(w, `{"status":"pending","progress":42}`)
		case 2:
			fmt.Fprint(w, `{"status":"pending","progress":10}`)
		case 3:
			fmt.Fprint(w, `{"status":"done","request_id":"wrong-job","video":{"url":"https://example.org/bad.mp4","respect_moderation":true}}`)
		default:
			fmt.Fprint(w, `{"status":"done","request_id":"physical-xai","video":{"url":"https://example.org/good.mp4","respect_moderation":true}}`)
		}
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	addXAIVideo(t, r, up.URL)
	allowXAIVideo(t, r)
	gate := VendorIngress{"xai": true}
	const path = "/v1/videos/generations"
	const body = `{"model":"grok-imagine-video","prompt":"test"}`
	app := vendorServer(t, r.db, "gateway", nil)
	w, _ := mediaReq(app, "POST", path, r.key, body, nil)
	if w.Code < 400 || sent.Load() != 0 {
		t.Fatalf("shared route enabled by default %d", w.Code)
	}
	mediaSQL(t, r.db, `UPDATE model_prices SET per_call_usd=0, output_usd_per_1m=10 WHERE model=?`, xaModel)
	app = vendorServer(t, r.db, "gateway", gate)
	w, _ = mediaReq(app, "POST", path, r.key, body, nil)
	if w.Code != 422 || sent.Load() != 0 {
		t.Fatalf("unapproved metering %d %.120s", w.Code, w.Body.String())
	}
	mediaSQL(t, r.db, `UPDATE model_prices SET per_call_usd=0.75, output_usd_per_1m=0 WHERE model=?`, xaModel)
	app = vendorServer(t, r.peer, "gateway", gate)
	header := map[string]string{"Idempotency-Key": "xai-same-submit"}
	w, out := mediaReq(app, "POST", path, r.key, body, header)
	id, _ := out["request_id"].(string)
	if w.Code != 200 || id == "" {
		t.Fatalf("start %d %s", w.Code, w.Body.String())
	}
	w, out = mediaReq(app, "POST", "/xai"+path, r.key, body, header)
	if w.Code != 200 || out["request_id"] != id || sent.Load() != 1 {
		t.Fatalf("alias replay %d %.160s hits=%d", w.Code, w.Body.String(), sent.Load())
	}
	for i := 1; i <= 4; i++ {
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
		mediaServer(t, r.db, "worker").srv.taskService.PollOnce(t.Context())
		w, out = mediaReq(app, "GET", "/v1/videos/"+id, r.key, "", nil)
		if i < 4 && (w.Code != 202 || out["progress"] != float64(42)) {
			t.Fatalf("poll %d=%d %s", i, w.Code, w.Body.String())
		}
	}
	if w.Code != 200 || out["status"] != "done" || polls.Load() != 4 {
		t.Fatalf("poll=%d body=%s hits=%d", w.Code, w.Body.String(), polls.Load())
	}
	assertTerminal(t, r, id, "succeeded")
	other := issueControlledKey(t, r.app, r.token, nil)
	w, _ = mediaReq(app, "GET", "/v1/videos/"+id, other, "", nil)
	if w.Code != 404 {
		t.Fatalf("shared key scope %d", w.Code)
	}
	w, _ = mediaReq(app, "GET", "/xai/v1/videos/"+id, other, "", nil)
	if w.Code != 404 {
		t.Fatalf("alias key scope %d", w.Code)
	}
}

func TestE05XAIDispatchGrant(t *testing.T) {
	var sends atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := sends.Add(1)
		if r.Header.Get("Authorization") != "Bearer sk-fake-xai" || r.URL.Path != "/v1/videos/generations" {
			t.Errorf("dispatched to ungranted target path=%s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"request_id":"job-%d"}`, n)
	}))
	defer up.Close()
	rig := newMediaRig(t, up.URL, 100)
	addXAIVideo(t, rig, up.URL)
	allowXAIVideo(t, rig)
	w, obj := rig.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "xai-other", "provider": "xai_video", "base_url": up.URL + "/ungranted/v1", "api_key": "sk-fake-other", "models": []string{xaModel}, "priority": 100})
	if w.Code != 201 {
		t.Fatalf("ungranted channel setup %d %v", w.Code, obj)
	}
	mediaSQL(t, rig.db, `UPDATE channels SET priority=2000 WHERE name='xai-other'`)
	app := vendorServer(t, rig.peer, "gateway", VendorIngress{"xai": true})
	const path = "/v1/videos/generations"
	const body = `{"model":"grok-imagine-video","prompt":"a mountain"}`
	for _, prefix := range []string{"", "/xai"} {
		before := sends.Load()
		w, out := mediaReq(app, "POST", prefix+path, rig.key, body, nil)
		if w.Code != 200 || out["request_id"] == nil || sends.Load() != before+1 {
			t.Fatalf("eligible channel was hidden %d %v sent=%d", w.Code, out, sends.Load()-before)
		}
	}
	rig.policy["capabilities"] = []any{}
	rig.configure(t)
	app = vendorServer(t, rig.db, "gateway", VendorIngress{"xai": true})
	w, _ = mediaReq(app, "POST", "/xai"+path, rig.key, body, nil)
	if w.Code != 422 || sends.Load() != 2 {
		t.Fatalf("revoked grant %d sends=%d", w.Code, sends.Load())
	}
}
