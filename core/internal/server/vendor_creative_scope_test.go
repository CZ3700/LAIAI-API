package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Generic task submission must not turn a caller-supplied provider ID into
// an authorized continuation on an existing shared account.
func TestE05CreativeGenericScope(t *testing.T) {
	var sends atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := sends.Add(1)
		fmt.Fprintf(w, `{"code":1,"result":"remote-%d"}`, n)
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	enableCreative(t, r, up.URL, "midjourney", "mj_imagine", "mj_change", "mj_modal")
	enableCreative(t, r, up.URL, "suno", "suno_music")
	app := creativeApp(t, r, "midjourney,sunoapi")
	for _, fields := range []string{
		`"model":"mj_change","taskId":"external","action":"UPSCALE","index":2`,
		`"model":"mj_modal","task_id":"external"`,
		`"model":"mj_imagine","customId":"external"`,
		`"model":"suno_music","continue_clip_id":"external"`,
		`"model":"suno_music","taskId":"external"`,
	} {
		w, _ := mediaReq(app, "POST", "/v1/video/generations", r.key, `{"content":[{"type":"text","text":"test-marker"}],`+fields+`}`, nil)
		if w.Code != 422 {
			t.Errorf("unbound continuation %s status=%d", fields, w.Code)
		}
	}
	var holds int
	if err := r.db.Raw(`SELECT count(*) FROM ledger_holds WHERE ref_type='task'`).Scan(&holds).Error; err != nil || holds != 0 || sends.Load() != 0 {
		t.Fatalf("unbound continuation caused %d sends %d holds: %v", sends.Load(), holds, err)
	}
}

func TestE05MJModeAndParentScope(t *testing.T) {
	m, r, app := newMJRig(t)
	w, out := mediaReq(app, "POST", "/mj/submit/imagine", r.key, mjInput, nil)
	id, _ := out["result"].(string)
	if w.Code != 200 || id == "" {
		t.Fatal("missing parent")
	}
	r.other.srv.taskService.PollOnce(t.Context())
	creativeCharge(t, r, id, "media-v2")
	change := strings.ReplaceAll(mjOperations[4].payload, "PARENT", id)
	for _, tc := range []struct{ path, body string }{
		{"/mj/submit/change", strings.TrimSuffix(change, "}") + `,"customId":"external"}`},
		{"/mj/submit/change", strings.TrimSuffix(change, "}") + `,"content":"external u2"}`},
		{"/mj/submit/change", strings.TrimSuffix(change, "}") + `,"accountFilter":{"modes":["TURBO"]}}`},
		{"/fast/mj/submit/imagine", `{"prompt":"test-marker --relax"}`},
		{"/turbo/mj/submit/imagine", `{"prompt":"test-marker --FAST --turbo"}`},
		{"/relax/mj/submit/shorten", `{"prompt":"test-marker --turbo"}`},
	} {
		if w, out := mediaReq(app, "POST", tc.path, r.key, tc.body, nil); w.Code != 200 || out["code"] != float64(4) {
			t.Errorf("conflicting mode or parent %s %d %v", tc.path, w.Code, out)
		}
	}
	if m.created.Load() != 1 {
		t.Fatalf("unexpected sends %d", m.created.Load())
	}

	mediaSQL(t, r.db, `UPDATE channels SET model_mapping='{"mj_imagine":"changed"}' WHERE provider='midjourney'`)
	app = creativeApp(t, r, "midjourney")
	if w, out := mediaReq(app, "POST", "/mj/submit/change", r.key, change, nil); w.Code != 200 || out["code"] != float64(4) {
		t.Errorf("continued remapped parent %d %v", w.Code, out)
	}
	if w, _ := mediaReq(app, "GET", "/mj/task/"+id+"/image-seed", r.key, "", nil); w.Code != 404 {
		t.Errorf("read remapped parent seed %d", w.Code)
	}
	if m.created.Load() != 1 || m.seeds.Load() != 0 {
		t.Fatalf("remapping triggered upstream %d/%d", m.created.Load(), m.seeds.Load())
	}
}

// Check binary delivery policy with synthetic JSON and metadata-only HEADs.
// No media content is served or fetched by this test.
func TestE05CreativeDelivery(t *testing.T) {
	var headers atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/suno/submit/MUSIC":
			fmt.Fprint(w, `{"code":"success","data":"audio-job"}`)
		case "/suno/fetch":
			fmt.Fprintf(w, `{"code":"success","data":[{"task_id":"audio-job","status":"SUCCESS","data":[{"audio_url":"http://%s/audio","image_url":"http://%s/cover"}]}]}`, r.Host, r.Host)
		case "/mj/submit/imagine":
			fmt.Fprint(w, `{"code":1,"result":"parent"}`)
		case "/mj/task/parent/fetch":
			fmt.Fprintf(w, `{"id":"parent","status":"SUCCESS","imageUrl":"http://%s/parent"}`, r.Host)
		case "/mj/submit/video":
			fmt.Fprint(w, `{"code":1,"result":"clip-job"}`)
		case "/mj/task/clip-job/fetch":
			fmt.Fprintf(w, `{"id":"clip-job","status":"SUCCESS","videoUrl":"http://%s/clip"}`, r.Host)
		case "/audio", "/cover", "/clip":
			if r.Method != "HEAD" || r.Header.Get("mj-api-secret") != "" || r.Header.Get("Authorization") != "" {
				t.Errorf("bad metadata request %s", r.Method)
				w.WriteHeader(400)
				return
			}
			headers.Add(1)
			w.Header().Set("Content-Length", map[string]string{"/audio": "67108865", "/cover": "16777217", "/clip": "268435457"}[r.URL.Path])
			w.WriteHeader(200)
		default:
			t.Errorf("unknown operation %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	enableCreative(t, r, up.URL, "suno", "suno_music")
	enableCreative(t, r, up.URL, "midjourney", "mj_imagine", "mj_video")
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	app := creativeApp(t, r, "midjourney,sunoapi")
	other := issueControlledKey(t, r.app, r.token, nil)
	create := func(path, body, key, version string) string {
		t.Helper()
		w, res := mediaReq(app, "POST", path, r.key, body, nil)
		id, _ := res[key].(string)
		if w.Code != 200 || id == "" {
			t.Fatalf("missing task %s %d %v", path, w.Code, res)
		}
		r.other.srv.taskService.PollOnce(t.Context())
		creativeCharge(t, r, id, version)
		return id
	}
	parent := create("/mj/submit/imagine", mjInput, "result", "media-v2")
	video := create("/mj/submit/video", fmt.Sprintf(`{"taskId":%q}`, parent), "result", "mjproxy-v1")
	audio := create("/suno/submit/MUSIC", mjInput, "data", "sunoapi-v1")
	for _, entry := range []string{audio + "/artifacts/1/content", audio + "/artifacts/2/content", video + "/artifacts/1/content"} {
		for key, want := range map[string]int{other: 404, r.key: 502} {
			if w, _ := mediaReq(app, "HEAD", "/v1/tasks/"+entry, key, "", nil); w.Code != want {
				t.Errorf("oversized %s %d want %d", entry, w.Code, want)
			}
		}
	}
	if headers.Load() != 3 {
		t.Errorf("wrong metadata request count %d", headers.Load())
	}
	creativeBalance(t, r, 3, 0)
}

func creativeBalance(t *testing.T, r *mediaRig, paid, pending int) {
	t.Helper()
	var matched int
	if err := r.peer.Raw(`SELECT count(*) FROM ledger_accounts a JOIN api_keys k ON k.org_id=a.org_id
        WHERE a.org_id=? AND a.posted_balance=5000-0.03123456*? AND a.held_amount=0.03123456*?
        AND k.id IN (SELECT api_key_id FROM tasks WHERE org_id=?) AND k.used_amount=0.03123456*?`, r.org, paid, pending, r.org, paid+pending).Scan(&matched).Error; err != nil || matched != 1 {
		t.Fatalf("inconsistent ledger or key usage for %d paid, %d pending: rows=%d err=%v", paid, pending, matched, err)
	}
}

func TestE05MJPayloadLimit(t *testing.T) {
	m, r, app := newMJRig(t)
	over := strings.Repeat(" ", 10<<20)
	for _, path := range []string{"/fast/mj/submit/upload-discord-images", "/mj/task/list-by-condition", "/mj/submit/imagine", "/turbo/mj/task/list-by-condition"} {
		if w, _ := mediaReq(app, "POST", path, r.key, mjUpload+over, nil); w.Code != 413 {
			t.Errorf("oversized %s status %d", path, w.Code)
		}
	}
	for _, body := range []string{
		`{"base64Array":[` + strings.Repeat(`"`+mjMarker+`",`, 5) + `"` + mjMarker + `"]}`,
		`{"base64Array":["` + strings.Repeat("YWFh", (4<<20)/3+1) + `"]}`,
		`{"base64Array":["` + mjMarker + `"],"base64Array":[]}`,
		`{"base64Array":["` + mjMarker + `"]} {}`,
	} {
		if w, out := mediaReq(app, "POST", "/mj/submit/upload-discord-images", r.key, body, nil); w.Code != 400 && (w.Code != 200 || out["code"] != float64(4)) {
			t.Errorf("invalid upload %d %v", w.Code, out)
		}
	}
	if m.created.Load() != 0 {
		t.Error("oversized payload forwarded")
	}
}

func TestE05MJAdmission(t *testing.T) {
	m, r, app := newMJRig(t)
	check := func() {
		t.Helper()
		w, out := mediaReq(app, "POST", "/turbo/mj/submit/upload-discord-images", r.key, mjUpload, nil)
		if w.Code != 200 || out["code"] != float64(4) || out["result"] != "" || m.created.Load() != 0 {
			t.Fatalf("unsupported upload admitted %d %v sends=%d", w.Code, out, m.created.Load())
		}
	}
	r.policy["disabled_adapters"] = []string{"midjourney/upload-discord-images/mjproxy-v1"}
	r.configure(t)
	check()
	delete(r.policy, "disabled_adapters")
	r.policy["disable_artifact_api"] = true
	r.configure(t)
	check()
	delete(r.policy, "disable_artifact_api")
	delete(r.policy, "org_ids")
	r.configure(t)
	check()
	r.policy["org_ids"] = []uint64{r.org}
	r.configure(t)
	mediaSQL(t, r.db, `UPDATE model_prices SET per_call_usd=0,output_usd_per_1m=1 WHERE model='mj_upload'`)
	app = creativeApp(t, r, "midjourney")
	check()
	var holds int
	if err := r.peer.Raw(`SELECT count(*) FROM ledger_holds WHERE ref_type='task'`).Scan(&holds).Error; err != nil || holds != 0 {
		t.Fatalf("unsupported uploads created %d holds %v", holds, err)
	}
}

func TestE05MJLegacyTarget(t *testing.T) {
	m, r, app := newMJRig(t)
	delete(r.policy, "org_ids")
	r.configure(t)
	w, out := mediaReq(app, "POST", "/mj/submit/imagine", r.key, mjInput, nil)
	id, _ := out["result"].(string)
	if w.Code != 200 || id == "" {
		t.Fatal("missing legacy task")
	}
	r.other.srv.taskService.PollOnce(t.Context())
	row, err := r.other.srv.taskService.Get(r.org, id)
	if err != nil || row.WorkflowVersion != 1 || row.Status != "succeeded" {
		t.Fatalf("legacy setup failed %v", err)
	}
	read := func() {
		t.Helper()
		w, res := mediaReq(app, "GET", "/mj/task/"+id+"/fetch", r.key, "", nil)
		if w.Code != 200 || res["id"] != id || res["status"] != "SUCCESS" {
			t.Fatalf("legacy reader %d %v", w.Code, res)
		}
	}
	read()
	if m.polls.Load() != 2 {
		t.Fatal("legacy lookup did not use its authorized channel")
	}
	mediaSQL(t, r.db, `UPDATE channels SET model_mapping='{"mj_imagine":"changed"}' WHERE provider='midjourney'`)
	app = creativeApp(t, r, "midjourney")
	read()
	if m.polls.Load() != 2 {
		t.Fatal("remapped channel received a legacy fetch")
	}
}
