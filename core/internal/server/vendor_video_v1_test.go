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

func TestE05VideoV1(t *testing.T) {
	for _, tc := range []struct{ family, path, body, query string }{
		{"hailuo", "/v1/video_generation", `{"model":"seedance-test","prompt":"watch a sunset","duration":6,"resolution":"768P","prompt_optimizer":false}`, "/v1/query/video_generation?task_id="},
		{"kling", "/v1/videos/text2video", `{"model_name":"seedance-test","prompt":"watch a sunset","duration":"5","mode":"pro","negative_prompt":"noise"}`, "/v1/videos/text2video/"},
		{"kling", "/v1/videos/image2video", `{"model_name":"seedance-test","prompt":"watch a sunset","image":"https://example.invalid/i.jpg","duration":"10","mode":"std"}`, "/v1/videos/image2video/"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var hits, gets, files atomic.Int32
			var bad, uncertain atomic.Bool
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
					t.Error("upstream auth missing")
				}
				if r.Method == "POST" {
					n := hits.Add(1)
					raw, _ := io.ReadAll(r.Body)
					var b map[string]any
					if json.Unmarshal(raw, &b) != nil || r.URL.Path != tc.path || b["prompt"] != "watch a sunset" || b["callback_url"] != nil {
						t.Errorf("invalid request path=%s body=%.200s", r.URL.Path, raw)
					}
					if tc.family == "kling" && (b["model_name"] != "seedance-test" || b["model"] != nil || strings.Contains(tc.path, "image2video") != (b["image"] != nil)) {
						t.Errorf("Kling body=%s", raw)
					}
					if tc.family == "hailuo" && (b["model"] != "seedance-test" || b["duration"] != float64(6) || b["prompt_optimizer"] != false) {
						t.Errorf("Hailuo body=%s", raw)
					}
					if uncertain.Load() {
						w.WriteHeader(502)
						fmt.Fprint(w, `{"message":"receipt unavailable"}`)
						return
					}
					if bad.Load() {
						w.WriteHeader(400)
						fmt.Fprint(w, `{"error":{"message":"invalid request"}}`)
						return
					}
					if tc.family == "kling" {
						fmt.Fprintf(w, `{"code":0,"data":{"task_id":"private-%d","task_status":"submitted"}}`, n)
					} else {
						fmt.Fprintf(w, `{"task_id":"private-%d","base_resp":{"status_code":0}}`, n)
					}
					return
				}
				if r.URL.Path == "/v1/files/retrieve" {
					files.Add(1)
					if r.URL.Query().Get("file_id") != "secret-file" {
						t.Errorf("unexpected file id")
					}
					fmt.Fprint(w, `{"file":{"file_id":"secret-file","download_url":"https://example.org/private-video.mp4"},"base_resp":{"status_code":0}}`)
					return
				}
				gets.Add(1)
				if tc.family == "hailuo" {
					if r.URL.Path != "/v1/query/video_generation" || !strings.HasPrefix(r.URL.Query().Get("task_id"), "private-") {
						t.Errorf("unexpected query %s", r.URL)
					}
					fmt.Fprintf(w, `{"task_id":%q,"status":"Success","file_id":"secret-file","base_resp":{"status_code":0}}`, r.URL.Query().Get("task_id"))
				} else {
					if !strings.HasPrefix(r.URL.Path, tc.path+"/private-") {
						t.Errorf("unexpected query %s", r.URL)
					}
					fmt.Fprintf(w, `{"code":0,"data":{"task_id":%q,"task_status":"succeed","task_result":{"videos":[{"url":"https://example.org/private-video.mp4","duration":"5"}]}}}`, strings.TrimPrefix(r.URL.Path, tc.path+"/"))
				}
			}))
			defer up.Close()
			r := newMediaRig(t, up.URL, 300)
			gate, _ := ParseVendorIngress(tc.family)
			noVendor := vendorServer(t, r.db, "gateway", gate)
			path := "/" + tc.family + tc.path
			w, _ := mediaReq(r.app, "POST", path, r.key, tc.body, nil)
			if w.Code != 404 {
				t.Fatal("available by default", w.Code)
			}
			w, _ = mediaReq(noVendor, "POST", path, r.key, tc.body, nil)
			if w.Code != 400 || !strings.Contains(w.Body.String(), "model not available") || hits.Load() != 0 {
				t.Fatalf("unavailable %d %s hits=%d", w.Code, w.Body.String(), hits.Load())
			}
			setupMediaProvider(t, r, tc.family)
			app := vendorServer(t, r.peer, "gateway", gate)
			exerciseVendorIngress(t, app, func(t *testing.T, base string) {
				for _, prefix := range []string{"", "/" + tc.family} {
					before := hits.Load()
					vendorHTTP(t, base, "POST", prefix+tc.path, "", tc.body, 401)
					vendorHTTP(t, base, "GET", prefix+tc.query+"unknown", "", "", 401)
					vendorHTTP(t, base, "GET", prefix+tc.query+"unknown", r.key, "", 404)
					vendorHTTP(t, base, "POST", prefix+tc.path, r.key, strings.TrimSuffix(tc.body, "}")+`,"callback_url":"https://example.invalid/"}`, 422)
					if hits.Load() != before {
						t.Fatal("unauthorized or unsupported submission")
					}
					b := vendorHTTP(t, base, "POST", prefix+tc.path, r.key, tc.body, 200)
					var out struct {
						ID   string `json:"task_id"`
						Data struct {
							ID string `json:"task_id"`
						} `json:"data"`
					}
					if json.Unmarshal(b, &out) != nil || strings.Contains(string(b), "private-") {
						t.Fatalf("create reply %s", b)
					}
					id := out.ID
					if tc.family == "kling" {
						id = out.Data.ID
					}
					if id == "" || hits.Load() != before+1 {
						t.Fatalf("bad submission %s count=%d", b, hits.Load())
					}
					if tc.family == "kling" {
						wrong := "/v1/videos/text2video/"
						if strings.Contains(tc.path, "text2video") {
							wrong = "/v1/videos/image2video/"
						}
						vendorHTTP(t, base, "GET", prefix+wrong+id, r.key, "", 404)
					} else {
						vendorHTTP(t, base, "GET", prefix+"/v1/files/retrieve?file_id="+id, r.key, "", 404)
					}
					b = vendorHTTP(t, base, "GET", prefix+tc.query+id, r.key, "", 200)
					if !strings.Contains(string(b), id) || strings.Contains(string(b), "private-") {
						t.Fatalf("pending %s", b)
					}
					r.other.srv.taskService.PollOnce(t.Context())
					assertTerminal(t, r, id, "succeeded")
					var version string
					if err := r.db.Raw("SELECT trace_adapter_version FROM task_steps WHERE task_id=? AND trace_status_code=200", id).Scan(&version).Error; err != nil || version != tc.family+"-v1" {
						t.Fatalf("dispatch version %q, want %s-v1: %v", version, tc.family, err)
					}
					b = vendorHTTP(t, base, "GET", prefix+tc.query+id, r.key, "", 200)
					if tc.family == "hailuo" {
						if !strings.Contains(string(b), `"file_id":"`+id+`"`) || !strings.Contains(string(b), `"Success"`) {
							t.Fatalf("missing product %s", b)
						}
						vendorHTTP(t, base, "GET", "/hailuo/v1/query/video_generation/"+id, r.key, "", 200)
						b = vendorHTTP(t, base, "GET", prefix+"/v1/files/retrieve?file_id="+id, r.key, "", 200)
					} else if !strings.Contains(string(b), `"succeed"`) {
						t.Fatalf("missing terminal state %s", b)
					}
					if strings.Contains(string(b), "secret-file") || strings.Contains(string(b), "private-") || !strings.Contains(string(b), id) || !strings.Contains(string(b), "/v1/") {
						t.Fatalf("product leaks or missing %s", b)
					}
					bad.Store(true)
					vendorHTTP(t, base, "POST", prefix+tc.path, r.key, tc.body, 400)
					bad.Store(false)
					if hits.Load() != before+2 {
						t.Fatal("repeated submit")
					}
				}
			})
			before := hits.Load()
			var balances struct{ Paid, Refunded, Bad int }
			if err := r.peer.Raw(`SELECT count(*) FILTER (WHERE t.status='succeeded' AND h.status=1 AND t.cost_usd>0) AS paid,
   count(*) FILTER (WHERE t.status='failed' AND h.status=2 AND coalesce(t.cost_usd,0)=0 AND r.reason_code='submit_rejected') AS refunded,
   count(*) FILTER (WHERE h.status=0 OR r.phase!='terminal') AS bad
   FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN task_runs r ON r.task_id=t.task_id`).Scan(&balances).Error; err != nil || balances.Paid != int(before/2) || balances.Refunded != int(before/2) || balances.Bad != 0 {
				t.Fatalf("balances=%+v before=%d err=%v", balances, before, err)
			}
			bad.Store(true)
			for i := 0; i < 2; i++ {
				w, _ := mediaReq(app, "POST", path, r.key, tc.body, map[string]string{"Idempotency-Key": "v1-explicit-rejection"})
				if w.Code != 400 {
					t.Fatalf("rejected replay=%d %.180s", w.Code, w.Body.String())
				}
			}
			bad.Store(false)
			if hits.Load() != before+1 {
				t.Fatal("repeated declined task")
			}
			before++
			uncertain.Store(true)
			var pending string
			for i := 0; i < 2; i++ {
				w, out := mediaReq(app, "POST", path, r.key, tc.body, map[string]string{"Idempotency-Key": "v1-inconclusive"})
				if w.Code != 202 || out["phase"] != "confirming" || out["reason_code"] != "acceptance_unknown" {
					t.Fatalf("unknown receipt %d %.240s", w.Code, w.Body.String())
				}
				id, _ := out["task_id"].(string)
				if tc.family == "kling" {
					id, _ = out["data"].(map[string]any)["task_id"].(string)
				}
				if id == "" || i > 0 && pending != id {
					t.Fatalf("duplicate or invalid task id %q %q", id, pending)
				}
				pending = id
			}
			if hits.Load() != before+1 {
				t.Fatal("unknown receipt caused a repeat")
			}
			if gets.Load()*2 != before-1 || (tc.family == "hailuo" && files.Load() != gets.Load()) {
				t.Fatalf("dispatch totals %d/%d/%d", hits.Load(), gets.Load(), files.Load())
			}
		})
	}
}
