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

type videoAliasCase struct {
	family string
	nativeCase
}

func videoAliasCases() []videoAliasCase {
	var rows []videoAliasCase
	for _, native := range nativeCases() {
		switch native.provider {
		case "volcengine":
			rows = append(rows, videoAliasCase{"doubao", native})
		case "minimax_video":
			rows = append(rows, videoAliasCase{"hailuo", native})
		case "vidu":
			rows = append(rows, videoAliasCase{"vidu", native})
			for _, variant := range []struct{ op, extra string }{
				{"text2video", ""},
				{"img2video", `,"images":["https://a.invalid/1"]`},
				{"start-end2video", `,"images":["https://a.invalid/1","https://a.invalid/2"]`},
			} {
				tc := native
				tc.action = variant.op
				tc.create = "/ent/v2/" + variant.op
				tc.endpoint = tc.create
				tc.native = `"prompt":"wind","duration":4` + variant.extra
				rows = append(rows, videoAliasCase{"vidu", tc})
			}
		case "kling_video":
			rows = append(rows, videoAliasCase{"kling", native})
			if native.action == "omni" {
				tc := native
				tc.create = "/text-to-video/seedance-test"
				tc.action = "text"
				tc.endpoint = tc.create
				rows = append(rows, videoAliasCase{"kling", tc})
			}
		}
	}
	return rows
}

func TestE05VendorVideoMatrix(t *testing.T) {
	cases := videoAliasCases()
	if len(cases) != 9 {
		t.Fatalf("unexpected native action inventory %d", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.family+"/"+tc.action, func(t *testing.T) {
			var creates, queries atomic.Int32
			var reject atomic.Bool
			var up *httptest.Server
			up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == "POST":
					n := creates.Add(1)
					var body map[string]any
					dec := json.NewDecoder(req.Body)
					dec.UseNumber()
					if req.URL.Path != tc.endpoint || dec.Decode(&body) != nil || body["fixture_extension"] != "keep" || body["fixture_id"] != json.Number("9007199254740993") {
						t.Errorf("unexpected delivery %q, field=%v", req.URL.Path, body["fixture_extension"])
					}
					if reject.Load() {
						w.WriteHeader(400)
						io.WriteString(w, `{"error":{"message":"private-provider-diagnostic"}}`)
						return
					}
					id := fmt.Sprintf("private-wire-%d", n)
					fmt.Fprintf(w, `{"task_id":%q,"id":%q,"output":{"task_id":%q}}`, id, id, id)
				case strings.Contains(req.URL.Path, "retrieve"):
					fmt.Fprintf(w, `{"file":{"download_url":"%s/file.mp4"}}`, up.URL)
				default:
					queries.Add(1)
					id := fmt.Sprintf("private-wire-%d", creates.Load())
					if req.Method != "GET" || !strings.Contains(req.URL.String(), id) {
						t.Errorf("wrong poll %s %s", req.Method, req.URL)
					}
					fmt.Fprintf(w, `{"task_id":%q,%s}`, id, strings.ReplaceAll(tc.result, "$cdn", up.URL))
				}
			}))
			defer up.Close()
			r := newMediaRig(t, up.URL, 200)
			gates := VendorIngress{tc.family: true}
			path := "/" + tc.family + tc.create
			body := fmt.Sprintf(`{"model":"seedance-test",%s,"fixture_extension":"keep","fixture_id":9007199254740993}`, tc.native)
			w, _ := mediaReq(r.app, "POST", path, r.key, body, nil)
			if w.Code != 404 {
				t.Fatalf("disabled alias was registered %d", w.Code)
			}
			// Same valid model and credentials, but no channel of the requested family.
			setupMediaProvider(t, r, "sora")
			unavailable := vendorServer(t, r.peer, "gateway", gates)
			exerciseVendorIngress(t, unavailable, func(t *testing.T, base string) {
				vendorHTTP(t, base, "POST", path, r.key, body, 400)
				if creates.Load() != 0 || queries.Load() != 0 {
					t.Fatal("wrong-family dispatch")
				}
			})
			setupMediaProvider(t, r, tc.provider)
			app := vendorServer(t, r.peer, "gateway", gates)
			var refusals int
			otherKey := issueControlledKey(t, r.app, r.token, nil)
			exerciseVendorIngress(t, app, func(t *testing.T, base string) {
				for _, prefix := range []string{"/" + tc.family, ""} {
					before, polls := creates.Load(), queries.Load()
					route := prefix + tc.create
					vendorHTTP(t, base, "POST", route, "", body, 401)
					vendorHTTP(t, base, "GET", fmt.Sprintf(prefix+tc.query, "missing"), "", "", 401)
					if creates.Load() != before || queries.Load() != polls {
						t.Fatal("unauthorized dispatch")
					}
					receipt := string(vendorHTTP(t, base, "POST", route, r.key, body, 200))
					id := nativePlatformID.FindString(receipt)
					if id == "" || strings.Contains(receipt, "private-") || creates.Load() != before+1 {
						t.Fatalf("invalid receipt %q count=%d", receipt, creates.Load()-before)
					}
					r.other.srv.taskService.PollOnce(t.Context())
					assertTerminal(t, r, id, "succeeded")
					paths := mediaArtifacts(t, r, id, tc.kinds...)
					for _, alias := range []string{"/" + tc.family, ""} {
						q := fmt.Sprintf(alias+tc.query, id)
						private := string(vendorHTTP(t, base, "GET", q, otherKey, "", 404))
						if strings.Contains(private, id) || strings.Contains(private, "/artifacts") {
							t.Fatal("cross-key delivery")
						}
						result := string(vendorHTTP(t, base, "GET", q, r.key, "", 200))
						if !strings.Contains(result, id) || strings.Contains(result, "private-") || strings.Contains(result, up.URL) {
							t.Fatalf("incorrect query result %s", result)
						}
						for _, p := range paths {
							if !strings.Contains(result, p) {
								t.Fatalf("missing artifact %s in %.350s", p, result)
							}
						}
					}
					if queries.Load() != polls+1 || creates.Load() != before+1 {
						t.Fatal("query retried already delivered task")
					}
					reject.Store(true)
					failed := string(vendorHTTP(t, base, "POST", route, r.key, body, 400))
					reject.Store(false)
					refusals++
					var released int
					if err := r.db.Raw(`SELECT count(*) FROM tasks t JOIN task_runs r USING(task_id)
                      JOIN ledger_holds h ON h.id=t.hold_id
                      WHERE t.status='failed' AND r.reason_code='submit_rejected' AND r.phase='terminal'
                      AND h.status=2 AND t.fail_reason NOT LIKE '%private-%'
                      AND (SELECT count(*) FROM task_events e WHERE e.task_id=t.task_id AND e.kind='terminal')=1`).Scan(&released).Error; err != nil || released != refusals {
						t.Fatalf("refusal count=%d clean refunds=%d err=%v", refusals, released, err)
					}
					if strings.Contains(failed, "private-") || creates.Load() != before+2 {
						t.Fatalf("bad rejection %q sent=%d", failed, creates.Load()-before)
					}
				}
			})
		})
	}
}

// Both a native Ark base and a channel-selected image transform must honor
// the same family. A transform must not make a foreign channel eligible.
func TestE05VendorArkImage(t *testing.T) {
	const path = "/api/v3/images/generations"
	const body = `{"model":"img-test","prompt":"island","size":"1024x1024","n":1}`
	const response = `{"created":1700000000,"data":[{"url":"https://cdn.invalid/picture.jpg"}]}`
	for _, variant := range []struct {
		name, provider, target string
		allowed                bool
	}{
		{"native", "volcengine", "", true},
		{"transform", "volcengine", "volcengine_image", true},
		{"modelark", "modelark", "volcengine_image", true},
		{"wrong-path", "volcengine", "volcengine_image", false},
		{"wrong-auth", "volcengine", "volcengine_image", false},
		{"wrong-channel", "openai", "volcengine_image", false},
		{"wrong-target", "volcengine", "dashscope_image", false},
	} {
		t.Run(variant.name, func(t *testing.T) {
			var hits atomic.Int32
			var broken atomic.Bool
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				var data map[string]any
				if r.URL.Path != path || r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&data) != nil || data["model"] != "img-test" || data["prompt"] != "island" || r.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
					t.Errorf("unexpected image dispatch path=%s model=%v", r.URL.Path, data["model"])
				}
				w.Header().Set("Content-Type", "application/json")
				if broken.Load() {
					io.WriteString(w, `{"data":[]}`)
					return
				}
				io.WriteString(w, response)
			}))
			defer up.Close()
			r := newMediaRig(t, up.URL, 100)
			base := up.URL
			if variant.target == "" {
				base += "/api/v3"
			}
			setupImagesChannel(t, r.app, base)
			mediaSQL(t, r.db, `UPDATE channels SET provider=? WHERE name='img-mock'`, variant.provider)
			if variant.target != "" {
				cfg := fmt.Sprintf(`{"target_type":%q,"auth_type":"bearer","path_rewrite":{"old":"/v1/images/generations","new":"/api/v3/images/generations"},"path_passthrough":["/api/v3/images/generations"]}`, variant.target)
				if variant.name == "wrong-path" {
					cfg = `{"target_type":"volcengine_image","auth_type":"bearer","path_rewrite":{"old":"/api/v3/images/generations","new":"/v1/chat/completions"}}`
				}
				if variant.name == "wrong-auth" {
					cfg = strings.Replace(cfg, "bearer", "token", 1)
				}
				mediaSQL(t, r.db, `INSERT INTO forward_rules(eid,name,category,config_json) VALUES ('arkimg','ark-fixture','图片',?)`, cfg)
				mediaSQL(t, r.db, `UPDATE channels SET default_forward_rule_id=(SELECT id FROM forward_rules WHERE eid='arkimg') WHERE name='img-mock'`)
			}
			app := vendorServer(t, r.peer, "gateway", VendorIngress{"doubao": true})
			exerciseVendorIngress(t, app, func(t *testing.T, target string) {
				before := hits.Load()
				vendorHTTP(t, target, "POST", "/doubao"+path, "", body, 401)
				if hits.Load() != before {
					t.Fatal("unauthorized image dispatch")
				}
				if !variant.allowed {
					vendorHTTP(t, target, "POST", "/doubao"+path, r.key, body, 400)
					if hits.Load() != before {
						t.Fatal("wrong image driver reached upstream")
					}
					return
				}
				for _, alias := range []string{"", "/doubao"} {
					result := vendorHTTP(t, target, "POST", alias+path, r.key, body, 200)
					if !strings.Contains(string(result), "https://cdn.invalid/picture.jpg") {
						t.Fatalf("invalid image %.140s", result)
					}
					broken.Store(true)
					vendorHTTP(t, target, "POST", alias+path, r.key, body, 502)
					broken.Store(false)
				}
				if hits.Load() != before+4 {
					t.Fatalf("attempts=%d", hits.Load()-before)
				}
			})
		})
	}
}
