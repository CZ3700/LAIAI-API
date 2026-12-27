package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	aliBase      = "/api/v1/services/aigc/"
	aliT2V       = aliBase + "video-generation/video-synthesis"
	aliI2V       = aliBase + "image2video/video-synthesis"
	aliQuery     = "/api/v1/tasks/"
	aliVideoBody = `{"model":"seedance-test","input":{"prompt":"run","img_url":"https://input.invalid/a","media":[{"type":"first_frame","url":"https://input.invalid/1"}]},"parameters":{"duration":8,"resolution":"720P","audio":false,"seed":71},"fixture":{"id":9007199254740993}}`
)

var aliPrefixes = []string{"", "/ali", "/alibaba"}

func alibabaApp(t *testing.T, r *mediaRig) *gin999 {
	t.Helper()
	return vendorServer(t, r.peer, "gateway", VendorIngress{"alibaba": true})
}

// Exercise actual HTTP headers through both listeners. Never print a provider
// body verbatim on failure, including the synthetic private locators in fixtures.
func aliHTTP(t *testing.T, base, method, path, key, body string, headers map[string]string, want int) []byte {
	t.Helper()
	req, err := http.NewRequest(method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s: status=%d want=%d err=%v", method, path, resp.StatusCode, want, err)
	}
	for _, private := range []string{"private-", "sig=", "sk-upstream-secret", key} {
		if private != "" && strings.Contains(string(b), private) {
			t.Fatalf("%s leaked private data", path)
		}
	}
	return b
}

func aliOutput(t *testing.T, b []byte, status string) (string, map[string]any) {
	t.Helper()
	var obj struct {
		Request string         `json:"request_id"`
		Output  map[string]any `json:"output"`
	}
	if json.Unmarshal(b, &obj) != nil || obj.Output["task_status"] != status || obj.Output["task_id"] != obj.Request || !nativePlatformID.MatchString(obj.Request) {
		t.Fatalf("invalid public DashScope receipt, got status=%v want=%s", obj.Output["task_status"], status)
	}
	return obj.Request, obj.Output
}

func assertAliCost(t *testing.T, r *mediaRig, id, modality, hold, cost string, outputs int) {
	t.Helper()
	var count int
	err := r.db.Raw(`SELECT count(*) FROM tasks t JOIN logs l ON t.task_id=l.request_id AND t.org_id=l.org_id AND t.api_key_id=l.api_key_id
		WHERE t.task_id=? AND t.modality=? AND t.modality=l.modality AND t.hold_amount_usd=? AND t.cost_usd=? AND l.cost_usd=t.cost_usd
		AND t.actual_tokens=? AND l.completion_tokens=t.actual_tokens`, id, modality, hold, cost, outputs).Scan(&count).Error
	if err != nil || count != 1 {
		t.Fatalf("expected a single %s charge, hold=%s actual=%s outputs=%d rows=%d err=%v", modality, hold, cost, outputs, count, err)
	}
}

func TestE05VendorAlibabaVideo(t *testing.T) {
	var posts, polls atomic.Int32
	var up *httptest.Server
	wire := make(chan string, 2)
	up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Header.Get("Authorization") != "Bearer sk-upstream-secret" || req.URL.RawQuery != "" {
			t.Error("unexpected upstream authority or client query")
		}
		if req.Method == "POST" {
			n := posts.Add(1)
			raw, _ := io.ReadAll(req.Body)
			if req.Header.Get("X-DashScope-Async") != "enable" || req.Header.Get("X-DashScope-DataInspection") != "" || !strings.Contains(string(raw), `"id":9007199254740993`) || !strings.Contains(string(raw), `"audio":false`) || !strings.Contains(string(raw), `"type":"first_frame"`) {
				t.Error("native request lost a field or accepted a client header override")
			}
			wire <- req.URL.Path
			fmt.Fprintf(w, `{"request_id":"private-req","output":{"task_id":"private-video-%d","task_status":"PENDING"}}`, n)
			return
		}
		n := polls.Add(1)
		id := fmt.Sprintf("private-video-%d", n)
		if req.Method != "GET" || req.URL.Path != aliQuery+id || req.Header.Get("X-DashScope-Async") != "" {
			t.Error("wrong poll operation")
		}
		fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"SUCCEEDED","results":{"video_url":"%s/out?sig=private-download"}},"usage":{"duration":8,"SR":720}}`, id, up.URL)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 300)
	setupMediaProvider(t, r, "dashscope")
	alt := issueControlledKey(t, r.app, r.token, nil)
	foreign, _ := seedUserWithCredit(t, r.app, "outside@example.com", "100")
	app := alibabaApp(t, r)
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		for _, prefix := range aliPrefixes {
			aliHTTP(t, base, "GET", prefix+aliQuery+"missing", "", "", nil, 401)
			aliHTTP(t, base, "GET", prefix+aliQuery+"missing", r.key, "", nil, 404)
			for _, path := range []string{aliI2V, aliT2V} {
				t.Run(prefix+path, func(t *testing.T) {
					before := posts.Load()
					full := prefix + path
					aliHTTP(t, base, "POST", full, "", aliVideoBody, nil, 401)
					headers := map[string]string{"Idempotency-Key": fmt.Sprintf("ali-video-%d", before), "X-DashScope-DataInspection": "client"}
					created := aliHTTP(t, base, "POST", full+"?ignored=1", r.key, aliVideoBody, headers, 200)
					id, _ := aliOutput(t, created, "PENDING")
					if p := <-wire; p != path {
						t.Fatalf("wire path %q want %q", p, path)
					}
					aliHTTP(t, base, "GET", prefix+aliQuery+id, alt, "", nil, 404)
					aliHTTP(t, base, "GET", prefix+aliQuery+id, foreign, "", nil, 404)
					aliHTTP(t, base, "GET", prefix+aliQuery+fmt.Sprintf("private-video-%d", before+1), r.key, "", nil, 404)
					alias := aliI2V
					if path == aliI2V {
						alias = aliT2V
					}
					aliHTTP(t, base, "POST", "/ali"+alias, r.key, aliVideoBody, headers, 409)
					r.other.srv.taskService.PollOnce(t.Context())
					assertTerminal(t, r, id, "succeeded")
					assertAliCost(t, r, id, "video", "32", "32", 0)
					for _, raw := range [][]byte{
						aliHTTP(t, base, "GET", prefix+aliQuery+id, r.key, "", nil, 200),
						aliHTTP(t, base, "POST", "/alibaba"+path, r.key, aliVideoBody, headers, 200),
					} {
						same, out := aliOutput(t, raw, "SUCCEEDED")
						if same != id || out["video_url"] != "/v1/tasks/"+id+"/artifacts/1/content" || out["actual_duration_ms"] != float64(8000) {
							t.Fatal("incorrect video delivery or duration")
						}
					}
					if posts.Load() != before+1 || polls.Load() != before+1 {
						t.Fatal("unexpected duplicate generation or poll")
					}
				})
			}
		}
	})
}

func TestE05VendorAlibabaVideoGuards(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		w.WriteHeader(400)
		fmt.Fprint(w, `{"code":"InvalidParameter","request_id":"private-req","message":"private-video-error?sig=private"}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 300)
	if w, _ := mediaReq(r.app, "POST", aliI2V, r.key, aliVideoBody, nil); w.Code != 404 {
		t.Fatal("new route enabled by default")
	}
	exerciseVendorIngress(t, alibabaApp(t, r), func(t *testing.T, base string) {
		for _, prefix := range aliPrefixes {
			for _, path := range []string{aliI2V, aliT2V} {
				aliHTTP(t, base, "POST", prefix+path, r.key, aliVideoBody, nil, 400)
			}
		}
		if hits.Load() != 0 {
			t.Fatal("non-Alibaba target reached")
		}
	})
	setupMediaProvider(t, r, "wan")
	app := alibabaApp(t, r)
	exerciseVendorIngress(t, app, func(t *testing.T, base string) {
		for _, prefix := range aliPrefixes {
			for _, path := range []string{aliI2V, aliT2V} {
				before := hits.Load()
				for _, bad := range []string{
					`{"model":"seedance-test","input":"bad"}`, `{"model":"seedance-test","input":{},"parameters":[] }`,
					strings.Replace(aliVideoBody, `"duration":8`, `"duration":8,"duration":7`, 1),
					strings.Replace(aliVideoBody, `"duration":8`, `"duration":0`, 1),
					strings.Replace(aliVideoBody, `"model"`, `"Model":"different","model"`, 1),
				} {
					aliHTTP(t, base, "POST", prefix+path, r.key, bad, nil, 400)
				}
				if hits.Load() != before {
					t.Fatal("invalid input reached upstream")
				}
				aliHTTP(t, base, "POST", prefix+path, r.key, aliVideoBody, nil, 400)
				if hits.Load() != before+1 {
					t.Fatal("missing or repeated rejection")
				}
			}
		}
	})
	var count int
	if err := r.db.Raw(`SELECT count(*) FROM tasks WHERE status='failed' AND cost_usd=0 AND fail_reason NOT LIKE '%private-%'`).Scan(&count).Error; err != nil || int32(count) != hits.Load() {
		t.Fatalf("failed task receipts=%d calls=%d err=%v", count, hits.Load(), err)
	}
}

func TestE05VendorAlibabaTaskPrivacy(t *testing.T) {
	var posts, queries atomic.Int32
	var up *httptest.Server
	up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "POST" {
			n := posts.Add(1)
			fmt.Fprintf(w, `{"output":{"task_id":"private-ref-%d","task_status":"PENDING"}}`, n)
			return
		}
		if req.URL.Path == "/file" {
			if req.Header.Get("Authorization") != "" || req.URL.Query().Get("sig") != "private-2" {
				t.Error("wrong content authority")
			}
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, "fixture-bytes")
			return
		}
		n := queries.Add(1)
		if n == 1 {
			fmt.Fprint(w, `{"output":{"task_id":"private-ref-1","task_status":"FAILED","message":"private-ref-1 https://cdn.invalid/file?sig=private-1"}}`)
			return
		}
		fmt.Fprintf(w, `{"output":{"task_id":"private-ref-2","task_status":"SUCCEEDED","video_url":"%s/file?sig=private-2"}}`, up.URL)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 20)
	setupMediaProvider(t, r, "ali")
	app := alibabaApp(t, r)
	w, _ := mediaReq(app, "POST", "/ali"+aliI2V, r.key, aliVideoBody, nil)
	if w.Code != 200 {
		t.Fatalf("create %d", w.Code)
	}
	id, _ := aliOutput(t, w.Body.Bytes(), "PENDING")
	r.other.srv.taskService.PollOnce(t.Context())
	assertTerminal(t, r, id, "failed")
	assertAliCost(t, r, id, "video", "32", "0", 0)
	for _, path := range []string{mediaPath + "/", aliQuery, "/ali" + aliQuery, "/alibaba" + aliQuery} {
		w, _ := mediaReq(app, "GET", path+id, r.key, "", nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), "private-") {
			t.Errorf("reflected provider failure on %s", path)
		}
	}
	delete(r.policy, "org_ids")
	r.configure(t)
	for _, path := range []string{"/ali" + aliT2V, aliI2V} {
		if w, _ := mediaReq(app, "POST", path, r.key, aliVideoBody, nil); w.Code != 422 || posts.Load() != 1 {
			t.Errorf("v2-only route dispatched, status=%d", w.Code)
		}
	}
	// The original unprefixed API remains available for a v1-only tenant.
	w, _ = mediaReq(app, "POST", aliT2V, r.key, aliVideoBody, nil)
	if w.Code != 200 || posts.Load() != 2 {
		t.Fatalf("legacy creation status=%d", w.Code)
	}
	legacy, _ := aliOutput(t, w.Body.Bytes(), "PENDING")
	r.other.srv.taskService.PollOnce(t.Context())
	w, _ = mediaReq(r.app, "GET", aliQuery+legacy, r.key, "", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-") || !strings.Contains(w.Body.String(), "/v1/videos/"+legacy+"/content") {
		t.Errorf("opt-in legacy receipt disclosed its origin, status=%d", w.Code)
	}
	for _, path := range []string{mediaPath + "/" + legacy, mediaArkPath + "/" + legacy, "/ent/v2/tasks/" + legacy + "/creations"} {
		response, _ := mediaReq(r.app, "GET", path, r.key, "", nil)
		if response.Code != 200 || strings.Contains(response.Body.String(), "private-") || strings.Contains(response.Body.String(), "sig=") {
			t.Errorf("private v1 locator exposed by %s status=%d", path, response.Code)
		}
	}
	w, _ = mediaReq(app, "GET", mediaPath+"/"+legacy+"/content", r.key, "", nil)
	if w.Code != 200 || w.Body.String() != "fixture-bytes" {
		t.Errorf("legacy content delivery status=%d", w.Code)
	}
	w, _ = mediaReq(app, "GET", "/ali"+aliQuery+legacy, r.key, "", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-") || !strings.Contains(w.Body.String(), "/v1/videos/"+legacy+"/content") {
		t.Error("v1 alias must expose only the authenticated content address")
	}
}
