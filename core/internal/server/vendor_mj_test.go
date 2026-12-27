package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// All fields, downloads and upstream IDs are markers. This fixture never
// generates images or fetches a real asset.
const mjMarker = "dGVzdC1tYXJrZXI="
const mjInput = `{"prompt":"test-marker"}`

var mjModePaths = []string{"", "/fast", "/relax", "/turbo"}

type mjOperation struct {
	path, model, payload string
}

var mjOperations = []mjOperation{
	{"submit/imagine", "mj_imagine", mjInput},
	{"submit/describe", "mj_describe", `{"base64":"` + mjMarker + `"}`},
	{"submit/shorten", "mj_shorten", mjInput},
	{"submit/blend", "mj_blend", `{"base64Array":["` + mjMarker + `","` + mjMarker + `"],"dimensions":"SQUARE"}`},
	{"submit/change", "mj_change", `{"taskId":"PARENT","action":"UPSCALE","index":1}`},
	{"submit/modal", "mj_modal", `{"taskId":"PARENT","prompt":"test-marker"}`},
	{"submit/action", "mj_upscale", `{"taskId":"PARENT","customId":"MJ::JOB::upsample::2::PARENT"}`},
	{"submit/simple-change", "mj_variation", `{"content":"PARENT v3"}`},
	{"submit/edits", "mj_edits", `{"prompt":"test-marker","base64":"` + mjMarker + `","maskBase64":"` + mjMarker + `"}`},
	{"submit/video", "mj_video", `{"taskId":"PARENT","motion":"low"}`},
	{"insight-face/swap", "swap_face", `{"sourceBase64":"` + mjMarker + `","targetBase64":"` + mjMarker + `"}`},
}

func mjModels() []string {
	models := []string{"mj_upload"}
	for _, op := range mjOperations {
		models = append(models, op.model)
	}
	return models
}

func TestE05MJAccess(t *testing.T) {
	var sends atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sends.Add(1)
		w.WriteHeader(502)
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	enableCreative(t, r, up.URL, "suno", "mj_imagine", "mj_edits")
	app := creativeApp(t, r, "midjourney")
	admin := vendorServer(t, r.db, "admin", VendorIngress{"midjourney": true})
	for _, check := range []struct {
		app  *gin999
		path string
	}{
		{r.app, "/fast/mj/submit/imagine"}, {r.app, "/mj/insight-face/swap"}, {admin, "/mj/submit/imagine"},
		{admin, "/fast/mj/submit/imagine"}, {app, "/other/mj/submit/imagine"}, {app, "/fast/mj/submit/unknown"},
	} {
		if w, _ := mediaReq(check.app, "POST", check.path, r.key, mjInput, nil); w.Code != 404 {
			t.Fatalf("inactive %s = %d", check.path, w.Code)
		}
	}
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		for _, prefix := range mjModePaths {
			root := prefix + "/mj/"
			for _, op := range mjOperations {
				vendorHTTP(t, base, "POST", root+op.path, "", op.payload, 401)
			}
			vendorHTTP(t, base, "POST", root+"submit/upload-discord-images", "", `{}`, 401)
			vendorHTTP(t, base, "POST", root+"task/list-by-condition", "", `{}`, 401)
			for _, resource := range []string{"image/not-found", "task/not-found/fetch", "task/not-found/image-seed"} {
				vendorHTTP(t, base, "GET", root+resource, "", "", 401)
				vendorHTTP(t, base, "GET", root+resource, r.key, "", 404)
			}
			// A live channel carrying the requested price/model but another
			// provider must never be tried, including by the old MJ route.
			for _, op := range []mjOperation{mjOperations[0], mjOperations[8]} {
				res := creativeJSON(t, vendorHTTP(t, base, "POST", root+op.path, r.key, op.payload, 200))
				if res["code"] != float64(4) || res["result"] != "" {
					t.Fatalf("wrong provider %s %v", root+op.path, res)
				}
			}
		}
	})
	if sends.Load() != 0 {
		t.Fatalf("inactive/unauthorized traffic sent %d requests", sends.Load())
	}
}

type mjWire struct {
	path   string
	params map[string]any
}
type mjFixture struct {
	created, polls, downloads, seeds atomic.Int32
	byID                             sync.Map
	up                               *httptest.Server
}

func mjTestOrigin(t *testing.T) *mjFixture {
	t.Helper()
	m := &mjFixture{}
	m.up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/synthetic-asset" {
			m.downloads.Add(1)
			if r.Header.Get("mj-api-secret") != "" || r.Header.Get("Authorization") != "" {
				t.Error("credential on artifact request")
			}
			w.Header().Set("Content-Type", "image/png")
			fmt.Fprint(w, "test-marker")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("mj-api-secret") != "synthetic-auth" || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Error("wrong upstream auth or query")
			w.WriteHeader(401)
			return
		}
		prefix, suffix, ok := strings.Cut(r.URL.Path, "/mj/")
		if !ok {
			t.Errorf("unexpected dispatch %s", r.URL.Path)
			return
		}
		if r.Method == "POST" {
			var b map[string]any
			if json.NewDecoder(r.Body).Decode(&b) != nil || b["notifyHook"] != nil || b["model"] != nil {
				t.Error("wrong payload")
			}
			n := m.created.Add(1)
			switch b["prompt"] {
			case "reject":
				fmt.Fprint(w, `{"code":4,"description":"private-error"}`)
				return
			case "unclear":
				w.WriteHeader(502)
				fmt.Fprint(w, `{"message":"private-error"}`)
				return
			case "contradiction":
				fmt.Fprint(w, `{"code":4,"result":"private-existing","description":"private-error"}`)
				return
			}
			id := fmt.Sprintf("private-%d", n)
			m.byID.Store(id, mjWire{r.URL.Path, b})
			fmt.Fprintf(w, `{"code":1,"description":"ok","result":%q}`, id)
			return
		}
		id, operation, ok := strings.Cut(strings.TrimPrefix(suffix, "task/"), "/")
		obj, found := m.byID.Load(id)
		if !ok || !found || !strings.HasPrefix(obj.(mjWire).path, prefix+"/mj/") {
			t.Errorf("wrong mode or identifier %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if operation == "image-seed" {
			m.seeds.Add(1)
			fmt.Fprint(w, `{"code":1,"description":"success","result":"4294967295"}`)
			return
		}
		if operation != "fetch" {
			t.Errorf("unexpected %s", r.URL.Path)
			return
		}
		m.polls.Add(1)
		rec := obj.(mjWire)
		out := map[string]any{"id": id, "status": "SUCCESS"}
		switch {
		case rec.params["prompt"] == "failed":
			out["status"] = "FAILURE"
			out["failReason"] = "private-error"
		case strings.HasSuffix(rec.path, "/describe") || strings.HasSuffix(rec.path, "/shorten"):
			out["properties"] = map[string]string{"finalPrompt": "test-marker"}
		case strings.HasSuffix(rec.path, "/video"):
			out["videoUrls"] = []any{map[string]string{"url": "https://example.invalid/private-video1"}, map[string]string{"url": "https://example.invalid/private-video2"}}
		default:
			out["imageUrl"] = "http://" + r.Host + "/synthetic-asset"
			out["buttons"] = []any{map[string]any{"customId": "MJ::JOB::upsample::2::" + id, "label": "U2", "type": 2, "style": 1}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(m.up.Close)
	return m
}

func newMJRig(t *testing.T) (*mjFixture, *mediaRig, *gin999) {
	t.Helper()
	m := mjTestOrigin(t)
	r := newMediaRig(t, m.up.URL, 300)
	enableCreative(t, r, m.up.URL, "midjourney", mjModels()...)
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	return m, r, creativeApp(t, r, "midjourney")
}

func TestE05MJTasks(t *testing.T) {
	m, r, app := newMJRig(t)
	other := issueControlledKey(t, r.app, r.token, nil)
	foreign, _ := seedUserWithCredit(t, r.app, "mj-isolation@example.com", "5")
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		for _, prefix := range mjModePaths {
			root := prefix + "/mj/"
			var parent, remote string
			for _, op := range mjOperations {
				body := strings.ReplaceAll(op.payload, "PARENT", parent)
				result := creativeJSON(t, vendorHTTP(t, base, "POST", root+op.path, r.key, body, 200))
				id, _ := result["result"].(string)
				if result["code"] != float64(1) || id == "" {
					t.Fatalf("submit %s %v", root+op.path, result)
				}
				wire, ok := m.byID.Load(fmt.Sprintf("private-%d", m.created.Load()))
				if !ok || wire.(mjWire).path != root+op.path {
					t.Fatalf("wrong outbound operation %s %v", root+op.path, wire)
				}
				expected := strings.ReplaceAll(op.payload, "PARENT", remote)
				var expectedParams map[string]any
				if err := json.Unmarshal([]byte(expected), &expectedParams); err != nil {
					t.Fatal(err)
				}
				expectedJSON, _ := json.Marshal(expectedParams)
				gotJSON, _ := json.Marshal(wire.(mjWire).params)
				if string(expectedJSON) != string(gotJSON) {
					t.Fatalf("unexpected wire fields %s got %.180s expected %.180s", op.path, gotJSON, expectedJSON)
				}
				pending := creativeJSON(t, vendorHTTP(t, base, "GET", root+"task/"+id+"/fetch", r.key, "", 200))
				if pending["id"] != id || pending["status"] != "SUBMITTED" {
					t.Fatalf("pending %v", pending)
				}
				r.other.srv.taskService.PollOnce(t.Context())
				version := "mjproxy-v1"
				switch op.path {
				case "submit/imagine", "submit/describe", "submit/shorten", "submit/blend", "submit/change", "submit/modal":
					if prefix == "" {
						version = "media-v2"
					}
				}
				creativeCharge(t, r, id, version)
				row, err := r.other.srv.taskService.Get(r.org, id)
				if err != nil || row.Model != op.model || row.Provider != "midjourney" {
					t.Fatalf("wrong model %s %v", op.model, err)
				}
				status := creativeJSON(t, vendorHTTP(t, base, "GET", root+"task/"+id+"/fetch", r.key, "", 200))
				if status["id"] != id || status["status"] != "SUCCESS" {
					t.Fatalf("status %s %v", op.path, status)
				}
				switch op.path {
				case "submit/describe", "submit/shorten":
					if status["properties"].(map[string]any)["finalPrompt"] != "test-marker" || status["imageUrl"] != nil {
						t.Fatalf("wrong text result %v", status)
					}
				case "submit/video":
					if status["videoUrl"] != "/v1/tasks/"+id+"/artifacts/1/content" || len(status["videoUrls"].([]any)) != 2 || status["imageUrl"] != nil || row.Modality != "video" {
						t.Fatalf("wrong video %v", status)
					}
				default:
					if status["imageUrl"] != "/v1/tasks/"+id+"/artifacts/1/content" {
						t.Fatalf("image %v", status)
					}
				}
				if op.path != "submit/imagine" {
					continue
				}
				parent, remote = id, row.UpstreamTaskID
				buttons, _ := status["buttons"].([]any)
				if len(buttons) != 1 || buttons[0].(map[string]any)["customId"] != "MJ::JOB::upsample::2::"+parent {
					t.Fatalf("buttons %v", status)
				}
				for _, key := range []string{foreign, other} {
					vendorHTTP(t, base, "GET", root+"image/"+id, key, "", 404)
					vendorHTTP(t, base, "GET", root+"task/"+id+"/fetch", key, "", 404)
					vendorHTTP(t, base, "GET", root+"task/"+id+"/image-seed", key, "", 404)
				}
				if marker := vendorHTTP(t, base, "GET", root+"image/"+id, r.key, "", 200); string(marker) != "test-marker" {
					t.Fatalf("image marker %.40s", marker)
				}
				seed := creativeJSON(t, vendorHTTP(t, base, "GET", root+"task/"+id+"/image-seed", r.key, "", 200))
				if seed["code"] != float64(1) || seed["result"] != "4294967295" {
					t.Fatalf("seed %v", seed)
				}
				batch := fmt.Sprintf(`{"ids":["not-found",%q]}`, id)
				for key, n := range map[string]int{r.key: 1, foreign: 0, other: 0} {
					raw := vendorHTTP(t, base, "POST", root+"task/list-by-condition", key, batch, 200)
					var list []map[string]any
					if json.Unmarshal(raw, &list) != nil || len(list) != n || n > 0 && list[0]["id"] != id || strings.Contains(string(raw), "private-") {
						t.Fatalf("list %.160s", raw)
					}
				}
			}
		}
	})
	creativeBalance(t, r, int(m.created.Load()), 0)
	if m.created.Load() != m.polls.Load() || m.downloads.Load() != m.seeds.Load() || m.created.Load() != int32(len(mjOperations))*m.seeds.Load() {
		t.Fatalf("counts %d/%d/%d/%d", m.created.Load(), m.polls.Load(), m.downloads.Load(), m.seeds.Load())
	}
}

func TestE05MJReferenceBoundary(t *testing.T) {
	m, r, app := newMJRig(t)
	other := issueControlledKey(t, r.app, r.token, nil)
	foreign, _ := seedUserWithCredit(t, r.app, "mj-parent@example.com", "5")
	root := "/fast/mj/"
	post := func(key, path, body string, h map[string]string, want int) map[string]any {
		t.Helper()
		w, _ := mediaReq(app, "POST", path, key, body, h)
		if w.Code != want {
			t.Fatalf("POST %s %d %s", path, w.Code, w.Body)
		}
		return creativeJSON(t, w.Body.Bytes())
	}
	decline := func(key, path, body string) {
		t.Helper()
		out := post(key, path, body, nil, 200)
		if out["code"] != float64(4) || out["result"] != "" {
			t.Fatalf("permitted unexpected task %s %+v", path, out)
		}
	}
	h := map[string]string{"Idempotency-Key": "mode-bound", "mj-api-secret": r.key}
	result := post("", root+"submit/imagine", mjInput, h, 200)
	id, _ := result["result"].(string)
	if id == "" {
		t.Fatalf("no task %v", result)
	}
	if post("", root+"submit/imagine", mjInput, h, 200)["result"] != id {
		t.Fatal("same-mode replay lost")
	}
	post("", "/turbo/mj/submit/imagine", mjInput, h, 409)
	post("", "/mj/submit/imagine", mjInput, h, 409)
	child := strings.ReplaceAll(mjOperations[4].payload, "PARENT", id)
	decline(r.key, root+"submit/change", child)
	r.other.srv.taskService.PollOnce(t.Context())
	creativeCharge(t, r, id, "mjproxy-v1")
	for _, prefix := range []string{"", "/turbo", "/relax"} {
		for _, path := range []string{"image/" + id, "task/" + id + "/fetch", "task/" + id + "/image-seed"} {
			if w, _ := mediaReq(app, "GET", prefix+"/mj/"+path, r.key, "", nil); w.Code != 404 {
				t.Fatalf("cross mode %s %d", prefix+path, w.Code)
			}
		}
		if w, _ := mediaReq(app, "POST", prefix+"/mj/task/list-by-condition", r.key, fmt.Sprintf(`{"ids":[%q]}`, id), nil); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("cross-mode list %s %s", prefix, w.Body)
		}
		decline(r.key, prefix+"/mj/submit/change", child)
	}
	for _, key := range []string{other, foreign} {
		decline(key, root+"submit/change", child)
	}
	decline(r.key, root+"submit/change", strings.Replace(child, id, "private-1", 1))
	decline(r.key, root+"submit/change", strings.Replace(child, "taskId", "task_id", 1))
	decline(r.key, root+"submit/change", strings.Replace(child, "UPSCALE", "UNKNOWN", 1))
	decline(r.key, root+"submit/action", strings.ReplaceAll(strings.Replace(mjOperations[6].payload, "::2::", "::3::", 1), "PARENT", id))
	decline(r.key, root+"submit/action", fmt.Sprintf(`{"taskId":%q,"customId":"no"}`, id))
	decline(r.key, root+"submit/simple-change", fmt.Sprintf(`{"content":"%s u1extra"}`, id))
	decline(r.key, root+"submit/simple-change", fmt.Sprintf(`{"content":"%s u1","taskId":"other"}`, id))
	decline(r.key, root+"submit/imagine", `{"prompt":"test-marker","notifyHook":"https://example.invalid/"}`)
	decline(r.key, root+"submit/imagine", `{"prompt":"test-marker","accountFilter":{"modes":["RELAX"]}}`)
	decline(r.key, root+"submit/video", `{"taskId":"private-1","motion":"low"}`)
	decline(r.key, root+"submit/edits", `{"taskId":"private-1","prompt":"test-marker"}`)
	decline(r.key, "/mj/submit/change", `{"taskId":123,"action":"UPSCALE","index":1}`)
	decline(r.key, "/mj/submit/modal", `{"task_id":"private-1","prompt":"test-marker"}`)
	if m.created.Load() != 1 || m.polls.Load() != 1 || m.downloads.Load() != 0 || m.seeds.Load() != 0 {
		t.Fatalf("unauthorized outbound calls %d/%d/%d/%d", m.created.Load(), m.polls.Load(), m.downloads.Load(), m.seeds.Load())
	}
	// Authorize the child model but revoke the parent on the very same Key.
	mediaSQL(t, r.db, `UPDATE api_keys SET model_limits='mj_change' WHERE id=(SELECT api_key_id FROM tasks WHERE task_id=?)`, id)
	decline(r.key, root+"submit/change", child)
	if w, _ := mediaReq(app, "GET", root+"task/"+id+"/fetch", r.key, "", nil); w.Code != 404 {
		t.Fatal("model-limited key got parent", w.Code)
	}
	mediaSQL(t, r.db, `UPDATE api_keys SET model_limits='' WHERE id=(SELECT api_key_id FROM tasks WHERE task_id=?)`, id)
	replaceMediaAccount(t, r, "midjourney", "rotated")
	app = creativeApp(t, r, "midjourney")
	decline(r.key, root+"submit/change", child)
	if w, _ := mediaReq(app, "GET", root+"task/"+id+"/image-seed", r.key, "", nil); w.Code < 400 {
		t.Fatal("unapproved account received seed query")
	}
	var n int
	if err := r.db.Raw(`SELECT count(*) FROM ledger_holds WHERE ref_type='task'`).Scan(&n).Error; err != nil || n != 1 || m.created.Load() != 1 || m.seeds.Load() != 0 {
		t.Fatalf("parent leaked %d requests %d holds: %v", m.created.Load(), n, err)
	}
	replaceMediaAccount(t, r, "midjourney", "synthetic-auth")
	app = creativeApp(t, r, "midjourney")
	res := post(r.key, root+"submit/change", child, nil, 200)
	if m.created.Load() != 2 || res["code"] != float64(1) {
		t.Fatalf("restored parent failed %d %v", m.created.Load(), res)
	}
	r.other.srv.taskService.PollOnce(t.Context())
	creativeCharge(t, r, res["result"].(string), "mjproxy-v1")
}

func TestE05MJErrors(t *testing.T) {
	m, r, app := newMJRig(t)
	const path = "/turbo/mj/submit/imagine"
	for i, tc := range []struct {
		prompt string
		want   int
	}{{"reject", 200}, {"unclear", 202}, {"contradiction", 202}, {"failed", 200}} {
		h := map[string]string{"Idempotency-Key": "mj-" + tc.prompt}
		var id string
		for attempt := 0; attempt < 2; attempt++ {
			w, _ := mediaReq(app, "POST", path, r.key, fmt.Sprintf(`{"prompt":%q}`, tc.prompt), h)
			res := creativeJSON(t, w.Body.Bytes())
			if w.Code != tc.want || int(m.created.Load()) != i+1 {
				t.Fatalf("wrong outcome %s %v %d", tc.prompt, res, w.Code)
			}
			current, _ := res["result"].(string)
			switch tc.prompt {
			case "reject":
				if res["code"] != float64(4) || current != "" {
					t.Fatalf("accepted rejection %v", res)
				}
			case "failed":
				if res["code"] != float64(1) || current == "" {
					t.Fatalf("missing local task %v", res)
				}
			default:
				if res["phase"] != "confirming" || res["code"] == float64(1) || current == "" {
					t.Fatalf("false acknowledgement %v", res)
				}
			}
			if attempt > 0 && id != current {
				t.Fatal("duplicate POST or changed identifier")
			}
			id = current
		}
		if tc.prompt == "failed" {
			r.other.srv.taskService.PollOnce(t.Context())
			assertTerminal(t, r, id, "failed")
			w, _ := mediaReq(app, "GET", "/turbo/mj/task/"+id+"/fetch", r.key, "", nil)
			if got := creativeJSON(t, w.Body.Bytes()); got["status"] != "FAILURE" {
				t.Fatalf("wrong failed task %v", got)
			}
			if _, out := mediaReq(app, "POST", "/turbo/mj/submit/change", r.key, strings.ReplaceAll(mjOperations[4].payload, "PARENT", id), nil); out["code"] != float64(4) {
				t.Fatalf("failed task accepted as parent %v", out)
			}
		}
	}
	creativeBalance(t, r, 0, 2)
	var totals struct{ Pending, Released int }
	if err := r.db.Raw(`SELECT count(*) FILTER(WHERE h.status=0 AND h.amount=0.03123456 AND r.phase='confirming') pending,
		count(*) FILTER(WHERE h.status=2 AND r.phase='terminal' AND t.status='failed' AND coalesce(t.cost_usd,0)=0) released
		FROM tasks t JOIN task_runs r USING(task_id) JOIN ledger_holds h ON h.id=t.hold_id`).Scan(&totals).Error; err != nil || totals.Pending != 2 || totals.Released != 2 || m.created.Load() != 4 {
		t.Fatalf("bad holds %+v calls=%d %v", totals, m.created.Load(), err)
	}
}
