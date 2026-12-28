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

func enableCreative(t *testing.T, rig *mediaRig, upstream, provider string, models ...string) {
	t.Helper()
	w, _ := rig.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": provider, "provider": provider, "base_url": upstream, "api_key": "synthetic-auth", "models": models,
	})
	if w.Code != 201 {
		t.Fatalf("create channel %d", w.Code)
	}
	catalog := rig.policy["models"].(map[string]any)
	for _, name := range models {
		w, _ := rig.app.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{
			"model": name, "input_usd_per_1m": "0", "output_usd_per_1m": "0", "per_call_usd": "0.03123456",
		})
		if w.Code != 200 {
			t.Fatalf("price %s = %d", name, w.Code)
		}
		catalog[name] = map[string]any{}
	}
	rig.configure(t)
}

func creativeApp(t *testing.T, rig *mediaRig, family string) *gin999 {
	t.Helper()
	active, err := ParseVendorIngress(family)
	if err != nil {
		t.Fatal(err)
	}
	return vendorServer(t, rig.peer, "gateway", active)
}

func creativeCharge(t *testing.T, rig *mediaRig, id, version string) {
	t.Helper()
	assertTerminal(t, rig, id, "succeeded")
	var n int
	if err := rig.peer.Raw(`SELECT count(*) FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id
		JOIN task_steps s USING(task_id) JOIN task_runs r USING(task_id)
		WHERE t.task_id=? AND t.org_id=? AND t.workflow_version=2 AND h.status=1 AND left(r.initial_request_id,4)='tsk_'
		AND h.captured_amount=0.03123456 AND t.cost_usd=h.captured_amount AND t.hold_amount_usd=t.cost_usd
		AND s.trace_adapter_version=? AND s.confirmation='accepted' AND s.trace_status_code=200`, id, rig.org, version).Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("missing exact charge or dispatch trace %s count=%d err=%v", id, n, err)
	}
}

func creativeJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || out == nil || strings.Contains(string(raw), "private-") {
		t.Fatalf("unsafe result %.300s", raw)
	}
	return out
}

func TestE05Suno(t *testing.T) {
	var sends, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var b map[string]any
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer synthetic-auth" || r.URL.RawQuery != "" || json.NewDecoder(r.Body).Decode(&b) != nil {
			t.Error("unexpected credentials, operation or JSON")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/suno/submit/MUSIC", "/suno/submit/LYRICS":
			n := sends.Add(1)
			if b["model"] != nil || b["make_instrumental"] != false || b["callback_url"] != nil {
				t.Errorf("unexpected submit fields %v", b)
			}
			if b["prompt"] == "invalid" {
				fmt.Fprint(w, `{"code":"invalid_action","message":"private-error"}`)
				return
			}
			if b["prompt"] == "unconfirmed" {
				w.WriteHeader(502)
				fmt.Fprint(w, `{"message":"private-error"}`)
				return
			}
			if strings.HasSuffix(r.URL.Path, "MUSIC") {
				if b["gpt_description_prompt"] != "test-marker" || b["mv"] != "chirp-v3-0" {
					t.Errorf("wrong MUSIC fields %v", b)
				}
			} else if b["prompt"] != "test-marker" || b["mv"] != nil {
				t.Errorf("wrong LYRICS fields %v", b)
			}
			fmt.Fprintf(w, `{"code":"success","message":"ok","data":"private-%d-%s"}`, n, strings.TrimPrefix(r.URL.Path, "/suno/submit/"))
		case "/suno/fetch":
			polls.Add(1)
			ids, ok := b["ids"].([]any)
			if !ok || len(ids) != 1 || !strings.HasPrefix(fmt.Sprint(ids[0]), "private-") {
				t.Errorf("bad query %v", b)
				return
			}
			data := `[{"id":"private-one","audio_url":"https://example.invalid/private-file","image_url":"https://example.invalid/private-cover"},{"id":"private-two","audio_url":"https://example.invalid/private-two"}]`
			if strings.HasSuffix(fmt.Sprint(ids[0]), "LYRICS") {
				data = `{"text":"test-marker","title":"synthetic"}`
			}
			fmt.Fprintf(w, `{"code":"success","data":[{"task_id":"private-unrelated","status":"FAILURE"},{"task_id":%q,"status":"SUCCESS","data":%s}]}`, ids[0], data)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	const create = "/suno/submit/music"
	const body = `{"gpt_description_prompt":"test-marker"}`
	for _, app := range []*gin999{r.app, vendorServer(t, r.db, "admin", VendorIngress{"sunoapi": true})} {
		if w, _ := mediaReq(app, "POST", create, r.key, body, nil); w.Code != 404 {
			t.Fatal("open without gate or on control plane", w.Code)
		}
	}
	empty := creativeApp(t, r, "sunoapi")
	if w, _ := mediaReq(empty, "POST", create, r.key, body, nil); w.Code != 400 || sends.Load() != 0 {
		t.Fatalf("unavailable: %d %s", w.Code, w.Body)
	}
	enableCreative(t, r, up.URL, "suno", "suno_music", "suno_lyrics")
	app := creativeApp(t, r, "sunoapi")
	other := issueControlledKey(t, r.app, r.token, nil)
	foreign, _ := seedUserWithCredit(t, r.app, "suno-isolation@example.com", "5")
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		before := sends.Load()
		for _, path := range []string{create, "/suno/submit/LYRICS", "/suno/fetch"} {
			vendorHTTP(t, base, "POST", path, "", "{}", 401)
		}
		vendorHTTP(t, base, "GET", "/suno/fetch/someid", "", "", 401)
		vendorHTTP(t, base, "POST", "/suno/submit/foreign", r.key, body, 400)
		vendorHTTP(t, base, "POST", "/suno/submit/lyrics", r.key, `{}`, 400)
		vendorHTTP(t, base, "POST", create, r.key, `{"model":"suno_lyrics","prompt":"test-marker"}`, 400)
		vendorHTTP(t, base, "POST", create, r.key, `{"prompt":"test-marker","prompt":"extra"}`, 400)
		if sends.Load() != before {
			t.Fatal("unauthorized requests dispatched")
		}
		for _, tc := range []struct{ action, body string }{{"music", body}, {"LYRICS", `{"prompt":"test-marker"}`}} {
			out := creativeJSON(t, vendorHTTP(t, base, "POST", "/suno/submit/"+tc.action, r.key, tc.body, 200))
			id, _ := out["data"].(string)
			if id == "" || out["code"] != "success" || out["message"] != "ok" {
				t.Fatalf("invalid submit %v", out)
			}
			path := "/suno/fetch/" + id
			for _, key := range []string{foreign, other} {
				vendorHTTP(t, base, "GET", path, key, "", 404)
			}
			queued := creativeJSON(t, vendorHTTP(t, base, "GET", path, r.key, "", 200))
			if q := queued["data"].(map[string]any); q["task_id"] != id || q["status"] != "SUBMITTED" || q["platform"] != "sunoapi" {
				t.Fatalf("queued %v", q)
			}
			r.other.srv.taskService.PollOnce(t.Context())
			creativeCharge(t, r, id, "sunoapi-v1")
			result := creativeJSON(t, vendorHTTP(t, base, "GET", path, r.key, "", 200))["data"].(map[string]any)
			if result["status"] != "SUCCESS" || result["task_id"] != id || result["progress"] != "100%" || result["finish_time"] == float64(0) {
				t.Fatalf("terminal %v", result)
			}
			clips := result["data"].([]any)
			first := clips[0].(map[string]any)
			if tc.action == "music" {
				if len(clips) != 2 || first["audio_url"] != "/v1/tasks/"+id+"/artifacts/1/content" || first["image_url"] != "/v1/tasks/"+id+"/artifacts/3/content" {
					t.Fatalf("clip order %v", clips)
				}
			} else if len(clips) != 1 || first["text"] != "test-marker" || first["title"] != "synthetic" {
				t.Fatalf("text metadata %v", clips)
			}
			batch := fmt.Sprintf(`{"ids":["other",%q]}`, id)
			for key, n := range map[string]int{r.key: 1, other: 0, foreign: 0} {
				items := creativeJSON(t, vendorHTTP(t, base, "POST", "/suno/fetch", key, batch, 200))["data"].([]any)
				if len(items) != n || n == 1 && items[0].(map[string]any)["task_id"] != id {
					t.Fatalf("batch scope %v", items)
				}
			}
		}
		rejected := creativeJSON(t, vendorHTTP(t, base, "POST", create, r.key, `{"prompt":"invalid"}`, 400))
		if rejected["code"] == "success" || rejected["data"] != nil || rejected["message"] == nil {
			t.Fatalf("rejection %v", rejected)
		}
		if sends.Load() != before+3 {
			t.Fatal("unexpected submit count", sends.Load())
		}
	})
	if sends.Load() != polls.Load()/2*3 {
		t.Fatalf("unexpected query amplification sends=%d polls=%d", sends.Load(), polls.Load())
	}
	var rejected int
	if err := r.peer.Raw(`SELECT COUNT(*) FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id
		WHERE t.status='failed' AND h.status=2 AND coalesce(t.cost_usd,0)=0`).Scan(&rejected).Error; err != nil || int32(rejected) != sends.Load()/3 {
		t.Fatalf("release count=%d %v", rejected, err)
	}
	before := sends.Load()
	var prev string
	for i := 0; i < 2; i++ {
		w, out := mediaReq(app, "POST", create, r.key, `{"prompt":"unconfirmed"}`, map[string]string{"Idempotency-Key": "test-receipt"})
		id, _ := out["data"].(string)
		if w.Code != 202 || out["phase"] != "confirming" || out["code"] == "success" || id == "" || i > 0 && id != prev {
			t.Fatalf("ambiguous %d %v", w.Code, out)
		}
		prev = id
	}
	creativeBalance(t, r, int(polls.Load()), 1)
	if sends.Load() != before+1 {
		t.Fatal("unconfirmed receipt replayed")
	}
}

func TestE05SunoAdmission(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		w.WriteHeader(400)
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	enableCreative(t, r, up.URL, "midjourney", "suno_music")
	enableCreative(t, r, up.URL, "suno", "suno_lyrics")
	app := creativeApp(t, r, "sunoapi")
	body := `{"prompt":"test-marker"}`
	for _, path := range []string{"/suno/submit/lyrics", "/suno/fetch"} {
		if w, _ := mediaReq(app, "POST", path, r.key, `{"ids":[]}`+strings.Repeat(" ", 10<<20), nil); w.Code != 413 {
			t.Errorf("oversize %s %d", path, w.Code)
		}
	}
	otherModel := issueControlledKey(t, r.app, r.token, map[string]any{"model_limits": []string{"other"}})
	wrongIP := issueControlledKey(t, r.app, r.token, map[string]any{"allow_ips": "192.0.2.55"})
	for _, p := range []struct {
		key, action string
		want        int
	}{
		{r.key, "music", 400}, {otherModel, "lyrics", 403}, {wrongIP, "lyrics", 403},
	} {
		w, _ := mediaReq(app, "POST", "/suno/submit/"+p.action, p.key, body, nil)
		if w.Code != p.want {
			t.Fatalf("wrong admission code=%d want=%d", w.Code, p.want)
		}
	}
	r.policy["disabled_adapters"] = []string{"suno/LYRICS/sunoapi-v1"}
	r.configure(t)
	if w, _ := mediaReq(app, "POST", "/suno/submit/LYRICS", r.key, body, nil); w.Code != 400 {
		t.Fatalf("disabled action %d", w.Code)
	}
	delete(r.policy, "disabled_adapters")
	r.policy["disable_artifact_api"] = true
	r.configure(t)
	if w, _ := mediaReq(app, "POST", "/suno/submit/LYRICS", r.key, body, nil); w.Code != 400 {
		t.Fatalf("output unavailable %d", w.Code)
	}
	delete(r.policy, "disable_artifact_api")
	delete(r.policy, "org_ids")
	r.configure(t)
	if w, _ := mediaReq(app, "POST", "/suno/submit/LYRICS", r.key, body, nil); w.Code != 400 {
		t.Fatalf("unsupported legacy action %d", w.Code)
	}
	var n int
	if err := r.peer.Raw("SELECT count(*) FROM ledger_holds WHERE ref_type='task'").Scan(&n).Error; err != nil || n != 0 || hits.Load() != 0 {
		t.Fatalf("refusals created %d holds, %d calls, err %v", n, hits.Load(), err)
	}
}

func TestM06CreativeTextProducts(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/fast/mj/submit/describe":
			fmt.Fprint(w, `{"code":1,"result":"describe-job"}`)
		case "/suno/submit/LYRICS":
			fmt.Fprint(w, `{"code":"success","data":"text-job"}`)
		case "/fast/mj/task/describe-job/fetch":
			fmt.Fprint(w, `{"id":"describe-job","status":"SUCCESS","imageUrl":"https://example.invalid/preview","properties":{"finalPrompt":"description-marker"}}`)
		case "/suno/fetch":
			fmt.Fprint(w, `{"status":"SUCCESS","task_id":"text-job","data":{"title":"marker","text":"object-marker"}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 30)
	enableCreative(t, r, up.URL, "suno", "suno_lyrics")
	enableCreative(t, r, up.URL, "midjourney", "mj_describe")
	app := creativeApp(t, r, strings.Join(vendorIngressNames, ","))
	for _, tc := range []struct{ path, body, key, version, text string }{
		{"/fast/mj/submit/describe", `{"base64":"TUFSS0VS"}`, "result", "mjproxy-v1", "description-marker"},
		{"/suno/submit/LYRICS", `{"prompt":"test-marker"}`, "data", "sunoapi-v1", "object-marker"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			w, resp := mediaReq(app, "POST", tc.path, r.key, tc.body, nil)
			id, _ := resp[tc.key].(string)
			if w.Code != 200 || id == "" {
				t.Fatalf("submission %d", w.Code)
			}
			r.other.srv.taskService.PollOnce(t.Context())
			creativeCharge(t, r, id, tc.version)
			path := mediaArtifacts(t, r, id, "text")[0]
			w, _ = mediaReq(app, "GET", path, r.key, "", nil)
			if w.Code != 200 || w.Body.String() != tc.text {
				t.Fatalf("text product status=%d", w.Code)
			}
		})
	}
}
