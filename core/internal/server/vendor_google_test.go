package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// Four Google routes and four Vertex routes. On every Vertex path the
// final method segment, not an action in the JSON, selects create or read.
type googleRoute struct {
	family, prefix, version, model, project, location string
}

func googleRoutes(family string) []googleRoute {
	var routes []googleRoute
	switch family {
	case "google":
		for _, prefix := range []string{"", "/google"} {
			routes = append(routes, googleRoute{family, prefix, "v1beta", "seedance-test", "", ""})
		}
	case "vertex-ai":
		for _, prefix := range []string{"", "/vertex-ai"} {
			for _, version := range []string{"v1", "v1beta1"} {
				routes = append(routes, googleRoute{family, prefix, version, "seedance-test", "-", "global"})
			}
		}
	}
	return routes
}

func (r googleRoute) resource() string {
	if r.family == "google" {
		return "models/" + r.model
	}
	return fmt.Sprintf("projects/%s/locations/%s/publishers/google/models/%s", r.project, r.location, r.model)
}
func (r googleRoute) submit() string {
	return r.prefix + "/" + r.version + "/" + r.resource() + ":predictLongRunning"
}
func (r googleRoute) read(id string) (method, path, body string) {
	name := r.resource() + "/operations/" + id
	if r.family == "google" {
		return http.MethodGet, r.prefix + "/" + r.version + "/" + name, ""
	}
	return http.MethodPost, r.prefix + "/" + r.version + "/" + r.resource() + ":fetchPredictOperation",
		fmt.Sprintf(`{"operationName":%q}`, name)
}

const googleText = `{"instances":[{"prompt":"blue sky"}],"parameters":{"durationSeconds":6,"resolution":"1080p","aspectRatio":"9:16","negativePrompt":"rain","sampleCount":1}}`

func TestE05VendorGoogleConfig(t *testing.T) {
	enabled, err := ParseVendorIngress("google, vertex-ai")
	if err != nil || !enabled["google"] || !enabled["vertex-ai"] || len(enabled) != 2 {
		t.Fatalf("gate: %v %v", enabled, err)
	}
	for _, bad := range []string{"Google", "vertex", "veo", "gemini", "vertex-ai,*"} {
		if _, err := ParseVendorIngress(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestE05VendorGoogleRoutes(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/v1beta/models/g-public:generateContent" {
			t.Errorf("wrong operation reached upstream: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, gemOne)
	}))
	defer up.Close()
	rig := newMediaRig(t, up.URL, 300)
	vendorChannel(t, rig.app, "gemini", "g-public", up.URL+"/v1beta")
	gates := VendorIngress{"google": true, "vertex-ai": true}
	control := vendorServer(t, rig.peer, "admin", gates)
	app := vendorServer(t, rig.peer, "gateway", gates)
	routes := append(googleRoutes("google"), googleRoutes("vertex-ai")...)
	for _, rt := range routes {
		path := rt.submit()
		want := 404
		if rt.family == "google" && rt.prefix == "" {
			want = 400 // the existing Gemini wildcard rejects unsupported actions
		}
		if w, _ := mediaReq(rig.app, "POST", path, rig.key, googleText, nil); w.Code != want {
			t.Errorf("disabled POST %s=%d want=%d", path, w.Code, want)
		}
		if w, _ := mediaReq(control, "POST", path, rig.key, googleText, nil); w.Code != 404 {
			t.Errorf("admin accepted POST %s", path)
		}
		method, path, body := rt.read("tsk_none")
		for _, closed := range []*gin999{rig.app, control} {
			if w, _ := mediaReq(closed, method, path, rig.key, body, nil); w.Code != 404 {
				t.Errorf("disabled read %s=%d", path, w.Code)
			}
		}
	}
	exerciseVendorIngress(t, app, func(t *testing.T, target string) {
		before := hits.Load()
		for _, rt := range routes {
			t.Run(rt.submit(), func(t *testing.T) {
				method, path, body := rt.read("tsk_none")
				vendorHTTP(t, target, "POST", rt.submit(), "", googleText, 401)
				vendorHTTP(t, target, method, path, "", body, 401)
				// A priced, authorized model on a different vendor is insufficient.
				vendorHTTP(t, target, "POST", rt.submit(), rig.key, googleText, 400)
				vendorHTTP(t, target, method, path, rig.key, body, 404)
			})
		}
		b := vendorHTTP(t, target, "POST", "/v1beta/models/g-public:generateContent", rig.key, gemPlain, 200)
		if !json.Valid(b) || !strings.Contains(string(b), `"ok"`) || hits.Load() != before+1 {
			t.Fatalf("Gemini dispatch: hits=%d", hits.Load()-before)
		}
	})
	var empty bool
	if err := rig.peer.Raw("SELECT NOT EXISTS (SELECT 1 FROM tasks) AND NOT EXISTS (SELECT 1 FROM ledger_holds WHERE ref_type='task')").Scan(&empty).Error; err != nil || !empty {
		t.Fatalf("unauthorized requests reserved funds: %v", err)
	}
}

const (
	googleWireModel    = "veo-3.1-generate-001"
	vertexWireResource = "projects/lab-vertex/locations/us-east5/publishers/google/models/" + googleWireModel
	googleWireResource = "models/" + googleWireModel
	googleVideo        = "synthetic-video"
)

type googleFixture struct {
	*mediaRig
	app, worker                                  *gin999
	issuer, submits, polls, downloads, redirects atomic.Int32
	step, expected                               atomic.Value
}

func newGoogleFixture(t *testing.T, family string) *googleFixture {
	t.Helper()
	f := new(googleFixture)
	f.step.Store("pending")
	f.expected.Store(googleText)
	resource := googleWireResource
	base := "/v1beta/"
	provider := "veo"
	if family == "vertex-ai" {
		resource, base, provider = vertexWireResource, "/v1/", "vertex"
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Path == "/token" {
			f.issuer.Add(1)
			if req.Method != "POST" || req.FormValue("assertion") == "" || req.Header.Get("Authorization") != "" {
				t.Error("invalid service-account exchange")
			}
			fmt.Fprint(w, `{"access_token":"synthetic-channel-token","expires_in":3600}`)
			return
		}
		if req.Header.Get("Cookie") != "" || req.Header.Get("X-Api-Key") != "" || req.Header.Get("Idempotency-Key") != "" || req.URL.Query().Has("key") {
			t.Error("client identity was forwarded")
		}
		gotKey, auth, project := req.Header.Get("X-Goog-Api-Key"), req.Header.Get("Authorization"), req.Header.Get("X-Goog-User-Project")
		if provider == "veo" && (gotKey != "sk-upstream-secret" || auth != "" || project != "") ||
			provider == "vertex" && (gotKey != "" || auth != "Bearer synthetic-channel-token" || project != "lab-vertex") {
			t.Error("incorrect outbound identity")
		}
		if req.URL.Path == "/other-operation" {
			f.redirects.Add(1)
			w.WriteHeader(404)
			return
		}
		step := f.step.Load().(string)
		if req.URL.Path == base+resource+":predictLongRunning" && req.Method == "POST" {
			n := f.submits.Add(1)
			var got, want map[string]any
			if json.NewDecoder(req.Body).Decode(&got) != nil || json.Unmarshal([]byte(f.expected.Load().(string)), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Error("lost native fields or forwarded a client override")
			}
			switch step {
			case "reject", "conflict":
				if step == "conflict" {
					w.Header().Set("X-Task-Accepted", "true")
				}
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":{"code":400,"message":"sk-upstream-secret private-operation lab-vertex"}}`)
			case "ambiguous":
				w.WriteHeader(503)
				fmt.Fprint(w, `{"error":{"code":503,"message":"sk-upstream-secret"}}`)
			case "wrong":
				fmt.Fprint(w, `{"name":"models/foreign/operations/private-operation"}`)
			default:
				fmt.Fprintf(w, `{"name":"%s/operations/private-operation-%d"}`, resource, n)
			}
			return
		}
		if provider == "veo" && req.Method == "GET" && req.URL.Path == "/v1beta/files/one:download" {
			f.downloads.Add(1)
			if req.URL.Query().Get("alt") != "media" {
				t.Error("missing media query")
			}
			if step == "bad-delivery" {
				fmt.Fprint(w, `{"error":"sk-upstream-secret"}`)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, googleVideo)
			return
		}
		op := fmt.Sprintf("%s/operations/private-operation-%d", resource, f.submits.Load())
		if provider == "vertex" {
			var payload map[string]any
			if req.Method != "POST" || req.URL.Path != base+resource+":fetchPredictOperation" ||
				json.NewDecoder(req.Body).Decode(&payload) != nil || len(payload) != 1 || payload["operationName"] != op {
				t.Error("Vertex did not poll the bound physical operation")
				w.WriteHeader(404)
				return
			}
		} else if req.Method != "GET" || req.URL.Path != base+op {
			t.Error("Google did not poll the bound physical operation")
			w.WriteHeader(404)
			return
		}
		f.polls.Add(1)
		switch step {
		case "redirect":
			w.Header().Set("Location", "/other-operation")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "pending":
			fmt.Fprintf(w, `{"name":%q,"metadata":{"internal":"private-operation"}}`, op)
		case "failed":
			fmt.Fprintf(w, `{"name":%q,"done":true,"error":{"code":13,"message":"private-operation sk-upstream-secret lab-vertex"}}`, op)
		case "empty":
			fmt.Fprintf(w, `{"name":%q,"done":true,"response":{"videos":[{"mimeType":"video/mp4"}]}}`, op)
		case "mismatch":
			fmt.Fprintf(w, `{"name":%q,"done":true,"error":{"code":13,"message":"wrong task"}}`, op+"-different")
		case "webm", "changed", "changed-type":
			mime, data := "video/webm", "c3ludGhldGljLXZpZGVv"
			if step == "changed" {
				data = "bm90LXRoZS1zYW1lLXZpZGVv"
			}
			if step == "changed-type" {
				mime = "video/mp4"
			}
			fmt.Fprintf(w, `{"name":%q,"done":true,"response":{"videos":[{"mimeType":%q,"bytesBase64Encoded":%q}]}}`, op, mime, data)
		case "delivery-failed":
			w.WriteHeader(502)
			fmt.Fprint(w, `{"error":{"message":"sk-upstream-secret"}}`)
		default:
			if provider == "vertex" {
				fmt.Fprintf(w, `{"name":%q,"done":true,"response":{"@type":"type.googleapis.com/cloud.ai.large_models.vision.GenerateVideoResponse","raiMediaFilteredCount":0,"videos":[{"mimeType":"video/mp4","bytesBase64Encoded":"c3ludGhldGljLXZpZGVv"}]}}`, op)
			} else {
				fmt.Fprintf(w, `{"name":%q,"done":true,"response":{"generateVideoResponse":{"generatedSamples":[{"video":{"uri":"http://%s/v1beta/files/one:download?alt=media&key=sk-upstream-secret"}}]}}}`, op, req.Host)
			}
		}
	}))
	t.Cleanup(up.Close)
	f.mediaRig = newMediaRig(t, up.URL+strings.TrimSuffix(base, "/"), 500)
	setupMediaProvider(t, f.mediaRig, provider)
	mediaSQL(t, f.db, `UPDATE channels SET model_mapping='{"seedance-test":"veo-3.1-generate-001"}' WHERE name='ark'`)
	if provider == "vertex" {
		replaceMediaAccount(t, f.mediaRig, "ark", cloudServiceAccount(t, up.URL+"/token"))
	}
	f.app = vendorServer(t, f.db, "gateway", VendorIngress{"google": true, "vertex-ai": true})
	// The worker must be able to finish tasks after both ingress gates close.
	f.worker = mediaServer(t, f.peer, "worker")
	return f
}

func (f *googleFixture) legacy(t *testing.T, family string) {
	t.Helper()
	delete(f.policy, "org_ids")
	f.configure(t)
	f.app = vendorServer(t, f.db, "gateway", VendorIngress{family: true})
}

func (f *googleFixture) next(t *testing.T, id, step string) {
	t.Helper()
	f.step.Store(step)
	mediaSQL(t, f.db, `UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?`, id)
	f.worker.srv.taskService.PollOnce(t.Context())
}

func checkGooglePublic(t *testing.T, raw []byte) {
	t.Helper()
	for _, forbidden := range []string{"private-operation", "lab-vertex", "synthetic-channel-token", "sk-upstream-secret", googleWireModel, "c3ludGhldGljLXZpZGVv"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatal("provider identity, bytes or credential in client metadata")
		}
	}
}

func googleStatus(t *testing.T, rt googleRoute, raw []byte, state string) string {
	t.Helper()
	checkGooglePublic(t, raw)
	var lro struct {
		Name  string `json:"name"`
		Done  bool   `json:"done"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Response *struct {
			Videos []struct {
				MimeType string `json:"mimeType"`
			} `json:"videos"`
			Generate struct {
				Samples []struct {
					Video struct {
						URI string `json:"uri"`
					} `json:"video"`
				} `json:"generatedSamples"`
			} `json:"generateVideoResponse"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &lro) != nil || !strings.HasPrefix(lro.Name, rt.resource()+"/operations/tsk_") {
		t.Fatalf("invalid public operation %.256s", raw)
	}
	id := strings.TrimPrefix(lro.Name, rt.resource()+"/operations/")
	switch state {
	case "failed":
		if !lro.Done || lro.Error == nil || lro.Error.Message == "" || lro.Response != nil {
			t.Fatal("missing terminal error")
		}
	case "success":
		if !lro.Done || lro.Error != nil || lro.Response == nil {
			t.Fatalf("missing terminal result %.256s", raw)
		}
		if rt.family == "google" {
			samples := lro.Response.Generate.Samples
			if len(samples) != 1 || samples[0].Video.URI != "/v1/video/generations/"+id+"/content" {
				t.Fatal("missing local video URI")
			}
		} else if len(lro.Response.Videos) != 1 || lro.Response.Videos[0].MimeType != "video/mp4" {
			t.Fatal("missing video descriptor")
		}
	default:
		if lro.Done || lro.Error != nil || lro.Response != nil {
			t.Fatal("premature terminal")
		}
	}
	return id
}

func TestE05VendorGoogleLifecycle(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			sameOrg := issueControlledKey(t, f.mediaRig.app, f.token, nil)
			otherOrg, _ := seedUserWithCredit(t, f.mediaRig.app, "other-google@example.invalid", "100")
			exerciseVendorIngress(t, f.app, func(t *testing.T, target string) {
				for _, rt := range googleRoutes(family) {
					t.Run(rt.submit(), func(t *testing.T) {
						f.step.Store("pending")
						start, reads := f.submits.Load(), f.polls.Load()
						raw := vendorHTTP(t, target, "POST", rt.submit(), f.key, googleText, 200)
						id := googleStatus(t, rt, raw, "pending")
						var held bool
						if err := f.peer.Raw(`SELECT t.est_tokens=6000000 AND t.hold_amount_usd=60 AND h.status=0 AND h.amount=60 AND a.held_amount=60 AND t.upstream_model=? AND t.status='queued'
							FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id WHERE t.task_id=?`, googleWireModel, id).Scan(&held).Error; err != nil || !held || f.submits.Load() != start+1 {
							t.Fatalf("missing exact reservation or physical model: held=%v dispatches=%d err=%v", held, f.submits.Load()-start, err)
						}
						method, path, body := rt.read(id)
						for _, key := range []string{sameOrg, otherOrg} {
							vendorHTTP(t, target, method, path, key, body, 404)
						}
						wrong := rt
						wrong.model = "another"
						m, p, b := wrong.read(id)
						vendorHTTP(t, target, m, p, f.key, b, 404)
						if family == "vertex-ai" {
							wrong = rt
							wrong.project = "another"
							m, p, b = wrong.read(id)
							vendorHTTP(t, target, m, p, f.key, b, 404)
							vendorHTTP(t, target, m, p, f.key, body, 404)
							wrong = rt
							wrong.location = "us-east1"
							m, p, b = wrong.read(id)
							vendorHTTP(t, target, m, p, f.key, b, 404)
						}
						if got := googleStatus(t, rt, vendorHTTP(t, target, method, path, f.key, body, 200), "pending"); got != id || f.polls.Load() != reads {
							t.Fatal("client read bypassed worker or changed identity")
						}
						f.next(t, id, "pending")
						if readRun(t, f.db, id).Phase != "running" || f.polls.Load() != reads+1 {
							t.Fatal("missing done is running")
						}
						googleStatus(t, rt, vendorHTTP(t, target, method, path, f.key, body, 200), "pending")
						f.next(t, id, "success")
						googleStatus(t, rt, vendorHTTP(t, target, method, path, f.key, body, 200), "success")
						if f.polls.Load() != reads+2 {
							t.Fatal("poll on read")
						}
						assertMediaCharge(t, f.mediaRig, id, "60.00000000", 2)
						content := "/v1/video/generations/" + id + "/content"
						vendorHTTP(t, target, "GET", content, otherOrg, "", 404)
						vendorHTTP(t, target, "GET", content, sameOrg, "", 404)
						if data := vendorHTTP(t, target, "GET", content, f.key, "", 200); string(data) != googleVideo {
							t.Fatal("bad authenticated stream")
						}
						if family == "vertex-ai" {
							if f.issuer.Load() != 1 || f.polls.Load() != reads+3 {
								t.Fatal("download must use pinned OAuth account and re-read only once")
							}
							f.step.Store("delivery-failed")
							checkGooglePublic(t, vendorHTTP(t, target, "GET", content, f.key, "", 502))
						} else if f.downloads.Load() != start+1 || f.issuer.Load() != 0 {
							t.Fatal("unexpected fetch or OAuth")
						}
						f.worker.srv.taskService.PollOnce(t.Context())
						assertMediaCharge(t, f.mediaRig, id, "60.00000000", 2)
						var exact bool
						if err := f.peer.Raw(`SELECT k.used_amount=? AND a.held_amount=0 FROM tasks t JOIN api_keys k ON k.id=t.api_key_id JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id WHERE t.task_id=?`, 60*(start+1), id).Scan(&exact).Error; err != nil || !exact {
							t.Fatalf("key, account imbalance after download: %v", err)
						}
					})
				}
			})
		})
	}
}

func TestE05VendorGoogleRejections(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			limited := issueControlledKey(t, f.mediaRig.app, f.token, map[string]any{"model_limits": []string{"not-this-model"}})
			exerciseVendorIngress(t, f.app, func(t *testing.T, target string) {
				for _, rt := range googleRoutes(family) {
					t.Run(rt.submit(), func(t *testing.T) {
						start := f.submits.Load()
						vendorHTTP(t, target, "POST", rt.submit(), limited, googleText, 403)
						for _, bad := range []string{
							`{}`, `{"instances":[]}`, `{"instances":[{},{}]}`, `{"instances":[{"lastFrame":{},"prompt":"a"}]}`,
							`{"instances":[{"prompt":"x","image":{"gcsUri":"gs://not-authorized"}}]}`,
							`{"instances":[{"prompt":"x"}],"model":"other"}`,
							`{"instances":[{"prompt":"x"}],"parameters":{"storageUri":"gs://not-authorized"}}`,
							`{"instances":[{"prompt":"x"}],"parameters":{"durationSeconds":5}}`,
							`{"instances":[{"prompt":"x"}],"parameters":{"durationSeconds":6,"durationSeconds":8}}`,
							`{"instances":[{"prompt":"x"}],"parameters":{"resolution":"8k"}}`,
							`{"instances":[{"prompt":"x"}],"parameters":{"sampleCount":2}}`,
							`{"instances":[{"prompt":"x"}],"parameters":{"sample_count":2}}`,
							`{"instances":[{"prompt":"x"}],"parameters":{"n":2}}`,
							`{"instances":[{"prompt":"x"}],"parameters":null}`,
							googleText + `{}`,
						} {
							vendorHTTP(t, target, "POST", rt.submit(), f.key, bad, 400)
						}
						if f.submits.Load() != start {
							t.Fatal("invalid input dispatched")
						}
						f.step.Store("reject")
						checkGooglePublic(t, vendorHTTP(t, target, "POST", rt.submit(), f.key, googleText, 400))
						if f.submits.Load() != start+1 {
							t.Fatal("rejected submit retried")
						}
						f.step.Store("pending")
						id := googleStatus(t, rt, vendorHTTP(t, target, "POST", rt.submit(), f.key, googleText, 200), "pending")
						m, p, b := rt.read(id)
						for _, step := range []string{"mismatch", "empty"} {
							f.next(t, id, step)
							googleStatus(t, rt, vendorHTTP(t, target, m, p, f.key, b, 200), "pending")
						}
						f.next(t, id, "failed")
						googleStatus(t, rt, vendorHTTP(t, target, m, p, f.key, b, 200), "failed")
						assertTerminal(t, f.mediaRig, id, "failed")
						var ok bool
						if err := f.db.Raw(`SELECT count(*)=? AND bool_and(h.status=2 AND h.captured_amount=0 AND t.status='failed' AND t.cost_usd=0 AND a.held_amount=0 AND k.used_amount=0 AND t.fail_reason NOT LIKE '%private-operation%' AND t.fail_reason NOT LIKE '%sk-upstream-secret%')
						FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id JOIN ledger_accounts a ON a.id=h.account_id JOIN api_keys k ON k.id=t.api_key_id`, start+2).Scan(&ok).Error; err != nil || !ok {
							t.Fatalf("hold/key leak, retry or raw error persisted: %v", err)
						}
					})
				}
			})
		})
	}
}

func TestE05VendorGoogleIdentity(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			headers := map[string]string{"Idempotency-Key": "one", "X-Goog-Api-Key": f.key, "Cookie": "external=private", "X-Goog-User-Project": "foreign"}
			w, _ := mediaReq(f.app, "POST", rt.submit(), "", googleText, headers)
			if w.Code != 200 || w.Header().Get("X-Request-Id") == "" {
				t.Fatalf("native identity or trace lost: %d", w.Code)
			}
			id := googleStatus(t, rt, w.Body.Bytes(), "pending")
			wantVersion := map[string]string{"google": "google-v1beta", "vertex-ai": "vertex-v1"}[family]
			var traced string
			if err := f.peer.Raw("SELECT trace_adapter_version FROM task_steps WHERE task_id=? AND dispatch_id<>''", id).Scan(&traced).Error; err != nil || traced != wantVersion {
				t.Errorf("wrong dispatch version %q, want %q err=%v", traced, wantVersion, err)
			}
			again := rt
			again.prefix = "/" + family
			w, _ = mediaReq(f.app, "POST", again.submit(), "", googleText, headers)
			if got := googleStatus(t, again, w.Body.Bytes(), "pending"); w.Code != 200 || got != id || f.submits.Load() != 1 {
				t.Fatal("same-route replay resubmitted")
			}
			if family == "vertex-ai" {
				again.project = "another"
				w, _ = mediaReq(f.app, "POST", again.submit(), "", googleText, headers)
				if w.Code != 409 || strings.Contains(w.Body.String(), id) || f.submits.Load() != 1 {
					t.Fatal("cross-project replay accepted")
				}
			}
			cross := googleRoutes("vertex-ai")[0]
			if family == "vertex-ai" {
				cross = googleRoutes("google")[0]
			}
			for _, reader := range []googleRoute{cross, rt} {
				m, p, b := reader.read(id)
				if reader.family == family {
					mediaSQL(t, f.db, `UPDATE api_keys SET model_limits='other' WHERE org_id=?`, f.org)
				}
				if w, _ := mediaReq(f.app, m, p, f.key, b, nil); w.Code != 404 || strings.Contains(w.Body.String(), id) {
					t.Errorf("unscoped read: %d", w.Code)
				}
			}
			if f.polls.Load() != 0 {
				t.Error("client read caused provider poll")
			}
		})
	}
}

func TestE05VendorGoogleNoCapability(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			for _, stmt := range []string{
				`UPDATE channels SET config_json='{"cloud_capabilities":{"veo-3.1-generate-001":["text"]}}'`,
				`UPDATE channels SET config_json='{}',model_mapping='{"seedance-test":"gemini-2.5-pro"}'`,
				`UPDATE channels SET model_mapping='{"seedance-test":"veo-3.1-generate-001/other"}'`,
			} {
				mediaSQL(t, f.db, stmt)
				app := vendorServer(t, f.peer, "gateway", VendorIngress{family: true})
				if w, _ := mediaReq(app, "POST", rt.submit(), f.key, googleText, nil); w.Code != 400 || !strings.Contains(w.Body.String(), "model not available") {
					t.Fatalf("ineligible target returned %d", w.Code)
				}
			}
			var clean bool
			if err := f.peer.Raw(`SELECT NOT EXISTS(SELECT 1 FROM tasks) AND NOT EXISTS(SELECT 1 FROM ledger_holds WHERE ref_type='task')`).Scan(&clean).Error; err != nil || !clean || f.issuer.Load() != 0 || f.submits.Load() != 0 {
				t.Errorf("unsupported capability consumed funds or called OAuth/provider: %v", err)
			}
		})
	}
}

func TestE05VendorGoogleCandidate(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			var blocked atomic.Int32
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				blocked.Add(1)
				w.WriteHeader(500)
			}))
			defer other.Close()
			w, _ := f.mediaRig.app.doAdmin(t, "POST", "/api/admin/channels", wireMap{
				"name": "incompatible", "provider": "veo", "base_url": other.URL + "/v1beta",
				"api_key": "synthetic", "models": []string{rt.model},
			})
			if w.Code != 201 {
				t.Fatalf("fixture channel %d", w.Code)
			}
			mediaSQL(t, f.db, `UPDATE channels SET priority=10000,provider=(SELECT provider FROM channels WHERE name='ark'),model_mapping='{"seedance-test":"gemini-2.5-pro"}' WHERE name='incompatible'`)
			app := vendorServer(t, f.peer, "gateway", VendorIngress{family: true})
			w, _ = mediaReq(app, "POST", rt.submit(), f.key, googleText, nil)
			if w.Code != 200 || blocked.Load() != 0 || f.submits.Load() != 1 {
				t.Fatalf("an incompatible higher-priority target hid an eligible route: status=%d unsupported/hits=%d/%d", w.Code, blocked.Load(), f.submits.Load())
			}
			id := googleStatus(t, rt, w.Body.Bytes(), "pending")
			f.next(t, id, "success")
			assertMediaCharge(t, f.mediaRig, id, "60.00000000", 2)
		})
	}
}

func TestE05VendorGoogleUncertainCreate(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			for _, step := range []string{"wrong", "ambiguous", "conflict"} {
				f.step.Store(step)
				starts := f.submits.Load()
				headers := map[string]string{"Idempotency-Key": step}
				var id string
				for attempt := 0; attempt < 2; attempt++ {
					w, _ := mediaReq(f.app, "POST", rt.submit(), f.key, googleText, headers)
					if w.Code != 200 {
						t.Fatalf("%s attempt %d status=%d", step, attempt, w.Code)
					}
					got := googleStatus(t, rt, w.Body.Bytes(), "pending")
					if (id != "" && got != id) || readRun(t, f.db, got).Phase != "confirming" || f.submits.Load() != starts+1 {
						t.Fatalf("unconfirmed create replayed or changed identity: %s", step)
					}
					id = got
				}
				var held bool
				if err := f.db.Raw(`SELECT h.amount=60 AND h.status=0 AND t.upstream_task_id='' FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id WHERE t.task_id=?`, id).Scan(&held).Error; err != nil || !held {
					t.Fatalf("unexpected bind/hold on %s: %v", step, err)
				}
				mediaSQL(t, f.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '2 seconds',deadline=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
				f.worker.srv.taskService.PollOnce(t.Context())
				assertTerminal(t, f.mediaRig, id, "failed")
				method, path, body := rt.read(id)
				w, _ := mediaReq(f.app, method, path, f.key, body, nil)
				googleStatus(t, rt, w.Body.Bytes(), "failed")
				if f.polls.Load() != 0 || f.submits.Load() != starts+1 {
					t.Fatal("ambiguous operation dispatched again")
				}
			}
		})
	}
}

func TestE05VendorGoogleFrames(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			image := `{"inlineData":{"data":"cG5n","mimeType":"image/png"}}`
			if family == "vertex-ai" {
				rt.project, rt.location, rt.version = "client-project", "europe-west4", "v1beta1"
				image = `{"bytesBase64Encoded":"cG5n","mimeType":"image/png"}`
			}
			body := fmt.Sprintf(`{"instances":[{"prompt":"blue sky","image":%s}],"parameters":{"durationSeconds":8,"resolution":"4k","aspectRatio":"16:9","generateAudio":false,"seed":7,"sampleCount":1}}`, image)
			f.expected.Store(body)
			short := strings.Replace(body, `,"sampleCount":1`, "", 1)
			implicit := strings.Replace(short, `"durationSeconds":8,`, "", 1)
			for _, version := range []int{2, 1} {
				if version == 1 {
					f.legacy(t, family)
				}
				for _, payload := range []string{short, implicit} {
					w, _ := mediaReq(f.app, "POST", rt.submit()+"?key="+f.key, "", payload, nil)
					if w.Code != 200 {
						t.Fatalf("workflow %d: frame status=%d", version, w.Code)
					}
					id := googleStatus(t, rt, w.Body.Bytes(), "pending")
					f.next(t, id, "success")
					assertMediaCharge(t, f.mediaRig, id, "120.00000000", version)
					w, _ = mediaReq(f.app, "GET", "/v1/video/generations/"+id+"/content", f.key, "", nil)
					if w.Code != 200 || w.Body.String() != googleVideo {
						t.Errorf("workflow %d delivery status=%d", version, w.Code)
					}
					var clean bool
					if err := f.peer.Raw(`SELECT NOT EXISTS(SELECT 1 FROM tasks t WHERE t.task_id=? AND (to_jsonb(t)::text LIKE '%sk-upstream-secret%' OR to_jsonb(t)::text LIKE '%c3ludGhldGljLXZpZGVv%' OR to_jsonb(t)::text LIKE '%synthetic-channel-token%'))`, id).Scan(&clean).Error; err != nil || !clean {
						t.Fatalf("stored secret or media bytes: %v", err)
					}
				}
			}
		})
	}
}

func TestE05VendorGoogleDelivery(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			step, mime := "success", "video/mp4"
			bad := []string{"bad-delivery"}
			if family == "vertex-ai" {
				step, mime = "webm", "video/webm"
				bad = []string{"changed", "changed-type", "empty", "mismatch", "delivery-failed"}
			}
			for _, version := range []int{2, 1} {
				if version == 1 {
					f.legacy(t, family)
				}
				w, _ := mediaReq(f.app, "POST", rt.submit(), f.key, googleText, nil)
				id := googleStatus(t, rt, w.Body.Bytes(), "pending")
				f.next(t, id, step)
				assertMediaCharge(t, f.mediaRig, id, "60.00000000", version)
				m, p, b := rt.read(id)
				w, _ = mediaReq(f.app, m, p, f.key, b, nil)
				checkGooglePublic(t, w.Body.Bytes())
				content := "/v1/video/generations/" + id + "/content"
				if w.Code != 200 || !strings.Contains(w.Body.String(), content) || family == "vertex-ai" && !strings.Contains(w.Body.String(), mime) {
					t.Fatalf("workflow %d missing typed local result: %.256s", version, w.Body.String())
				}
				for _, badStep := range bad {
					f.step.Store(badStep)
					w, _ = mediaReq(f.app, "GET", content, f.key, "", nil)
					if w.Code != 502 {
						t.Errorf("workflow %d delivered %s as HTTP %d", version, badStep, w.Code)
					}
					checkGooglePublic(t, w.Body.Bytes())
				}
				f.step.Store(step)
				w, _ = mediaReq(f.app, "GET", content, "", "", map[string]string{"X-Goog-Api-Key": f.key})
				if w.Code != 200 || w.Header().Get("Content-Type") != mime || w.Body.String() != googleVideo {
					t.Fatalf("workflow %d typed stream failed: status=%d", version, w.Code)
				}
				assertMediaCharge(t, f.mediaRig, id, "60.00000000", version)
			}
		})
	}
}

func TestE05VendorGoogleAdmission(t *testing.T) {
	f := newGoogleFixture(t, "google")
	vertexOnly := vendorServer(t, f.peer, "gateway", VendorIngress{"vertex-ai": true})
	googleOnly := vendorServer(t, f.peer, "gateway", VendorIngress{"google": true})
	signature := func(t *testing.T, app *gin999, method, path, body string, media bool) {
		t.Helper()
		w, _ := mediaReq(app, method, path, "", body, nil)
		prefix := "log_"
		if media {
			prefix = "tsk_"
		}
		if !strings.HasPrefix(w.Header().Get("X-Request-Id"), prefix) {
			t.Errorf("unexpected admission class for %s %s, expected %s", method, path, prefix)
		}
	}
	rt := googleRoutes("google")[0]
	signature(t, f.mediaRig.app, "POST", rt.submit(), googleText, false)
	signature(t, vertexOnly, "POST", rt.submit(), googleText, false)
	signature(t, googleOnly, "POST", rt.submit(), googleText, true)
	signature(t, googleOnly, "POST", "/v1beta/models/foo/bar:predictLongRunning", googleText, false)
	signature(t, googleOnly, "POST", "/v1beta/models/foo:generateContent", gemPlain, false)
	signature(t, googleOnly, "POST", "/v1/models/foo:predictLongRunning", googleText, false)
	signature(t, googleOnly, "POST", "/v1beta/models/foo:predictLongRunning:another", googleText, false)
	signature(t, googleOnly, "POST", "/v1beta/models/foo:fetchPredictOperation", googleText, false)
	if w, _ := mediaReq(vertexOnly, "POST", googleRoutes("google")[1].submit(), f.key, googleText, nil); w.Code != 404 {
		t.Errorf("Vertex switch enabled Google route: %d", w.Code)
	}
	if w, _ := mediaReq(googleOnly, "POST", googleRoutes("vertex-ai")[0].submit(), f.key, googleText, nil); w.Code != 404 {
		t.Errorf("Google switch enabled Vertex route: %d", w.Code)
	}
	oversized := strings.Repeat(" ", relay.MaxRequestBodySize) + googleText
	for _, next := range append(googleRoutes("google"), googleRoutes("vertex-ai")...) {
		signature(t, f.app, "POST", next.submit(), googleText, true)
		m, p, b := next.read("tsk_none")
		signature(t, f.app, m, p, b, false)
		if w, _ := mediaReq(f.app, "POST", next.submit(), f.key, oversized, nil); w.Code != 413 {
			t.Errorf("oversize %s=%d", next.submit(), w.Code)
		}
	}
	if f.submits.Load() != 0 || f.polls.Load() != 0 {
		t.Error("wrong ingress dispatched")
	}
}

func TestE05VendorGoogleSubtarget(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			config := func(name string) uint64 {
				t.Helper()
				var id uint64
				if err := f.db.Raw(`INSERT INTO channel_configs(name,provider_type,base_url,api_key_enc)
                    SELECT ?,provider,base_url,credential_enc FROM channels WHERE name='ark' RETURNING id`, name).Scan(&id).Error; err != nil || id == 0 {
					t.Fatalf("fixture config: %v", err)
				}
				return id
			}
			foreign, text, eligible := config("foreign"), config("text"), config("video")
			mediaSQL(t, f.db, `UPDATE channel_configs SET provider_type='openai' WHERE id=?`, foreign)
			parent := createTestV1Channel(t, f.mediaRig.app, wireMap{
				"name": "mixed", "provider_type": "high_availability_group", "models": []string{rt.model},
				"groups": []string{"default"}, "status": 1, "config": wireMap{"sub_channels": []uint64{foreign, text, eligible}},
			})
			mediaSQL(t, f.db, `UPDATE channels SET status=0 WHERE name='ark'`)
			mediaSQL(t, f.db, `UPDATE channel_sub_targets SET model_mapping_json=CASE WHEN config_id=? THEN '{"seedance-test":"gemini-2.5-pro"}'
                    ELSE '{"seedance-test":"veo-3.1-generate-001"}' END,
                priority_override=CASE WHEN config_id=? THEN 300 WHEN config_id=? THEN 200 ELSE 100 END
                WHERE channel_id=?`, text, foreign, text, parent)
			app := vendorServer(t, f.peer, "gateway", VendorIngress{family: true})
			w, _ := mediaReq(app, "POST", rt.submit(), f.key, googleText, nil)
			if w.Code != 200 || f.submits.Load() != 1 {
				t.Fatalf("no eligible child: HTTP %d submits=%d", w.Code, f.submits.Load())
			}
			id := googleStatus(t, rt, w.Body.Bytes(), "pending")
			var pinned bool
			if err := f.db.Raw(`SELECT channel_id=? AND channel_config_id=? AND upstream_model=? FROM tasks WHERE task_id=?`, parent, eligible, googleWireModel, id).Scan(&pinned).Error; err != nil || !pinned {
				t.Fatalf("wrong child persisted: %v", err)
			}
			// A disabled child must not be substituted by any of its siblings.
			mediaSQL(t, f.db, `UPDATE channel_configs SET status=0 WHERE id=?`, eligible)
			f.next(t, id, "success")
			if f.polls.Load() != 0 || readRun(t, f.db, id).Phase == "terminal" {
				t.Fatal("disabled child was polled or replaced")
			}
			mediaSQL(t, f.db, `UPDATE channel_configs SET status=1 WHERE id=?`, eligible)
			f.next(t, id, "success")
			assertMediaCharge(t, f.mediaRig, id, "60.00000000", 2)
		})
	}
}

func TestE05VendorGoogleRollback(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			w, _ := mediaReq(f.app, "POST", rt.submit(), f.key, googleText, nil)
			id := googleStatus(t, rt, w.Body.Bytes(), "pending")
			f.policy["disabled_adapters"] = []string{"veo/predictLongRunning/google-v1beta", "vertex/predictLongRunning/vertex-v1"}
			f.configure(t)
			app := vendorServer(t, f.peer, "gateway", VendorIngress{family: true})
			w, _ = mediaReq(app, "POST", rt.submit(), f.key, googleText, nil)
			if w.Code != 422 || f.submits.Load() != 1 {
				t.Fatalf("version rollback failed: status=%d submits=%d", w.Code, f.submits.Load())
			}
			f.next(t, id, "success")
			m, p, b := rt.read(id)
			w, _ = mediaReq(app, m, p, f.key, b, nil)
			googleStatus(t, rt, w.Body.Bytes(), "success")
			assertMediaCharge(t, f.mediaRig, id, "60.00000000", 2)
			var clean bool
			if err := f.db.Raw(`SELECT (SELECT count(*) FROM tasks)=1 AND (SELECT count(*) FROM ledger_holds WHERE ref_type='task')=1`).Scan(&clean).Error; err != nil || !clean {
				t.Fatalf("rollback created a second task or hold: %v", err)
			}
		})
	}
}

func TestE05VendorGoogleNativeContentType(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			for _, ct := range []string{"text/plain", "multipart/form-data", "application/x-www-form-urlencoded"} {
				w, _ := mediaReq(f.app, "POST", rt.submit(), f.key, googleText, map[string]string{"Content-Type": ct})
				if w.Code != 415 {
					t.Errorf("non-JSON content type %s: %d", ct, w.Code)
				}
			}
			if f.submits.Load() != 0 || f.issuer.Load() != 0 {
				t.Fatal("non-JSON media dispatched")
			}
			w, _ := mediaReq(f.app, "POST", rt.submit(), f.key, googleText, map[string]string{"Content-Type": "application/json; charset=utf-8"})
			if w.Code != 200 || f.submits.Load() != 1 {
				t.Fatalf("ordinary JSON refused: %d", w.Code)
			}
		})
	}
}

func TestE05VendorGooglePinnedPoll(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			w, _ := mediaReq(f.app, "POST", rt.submit(), f.key, googleText, nil)
			id := googleStatus(t, rt, w.Body.Bytes(), "pending")
			f.next(t, id, "redirect")
			if f.redirects.Load() != 0 || f.polls.Load() != 1 || readRun(t, f.db, id).Phase == "terminal" {
				t.Errorf("poll did not stay on the approved operation: redirect count=%d", f.redirects.Load())
			}
			f.next(t, id, "success")
			assertMediaCharge(t, f.mediaRig, id, "60.00000000", 2)
		})
	}
}

func TestE05VendorGoogleCancellation(t *testing.T) {
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			rt := googleRoutes(family)[0]
			for _, version := range []int{2, 1} {
				if version == 1 {
					f.legacy(t, family)
				}
				w, _ := mediaReq(f.app, "POST", rt.submit(), f.key, googleText, nil)
				id := googleStatus(t, rt, w.Body.Bytes(), "pending")
				w, _ = mediaReq(f.app, "DELETE", "/v1/video/generations/"+id, f.key, "", nil)
				checkGooglePublic(t, w.Body.Bytes())
				if version == 2 {
					if w.Code != 200 || readRun(t, f.db, id).Phase != "cancel_pending" {
						t.Fatalf("workflow 2 did not retain the pending cancellation: HTTP %d", w.Code)
					}
				} else if w.Code != 409 {
					t.Errorf("legacy cancellation without a provider receipt returned HTTP %d", w.Code)
				}
				var held bool
				if err := f.db.Raw(`SELECT h.amount=60 AND h.status=0 AND t.status='queued' FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id WHERE t.task_id=?`, id).Scan(&held).Error; err != nil || !held {
					t.Fatalf("workflow %d released before physical cancellation: %v", version, err)
				}
				f.next(t, id, "success")
				assertMediaCharge(t, f.mediaRig, id, "60.00000000", version)
			}
		})
	}
}
