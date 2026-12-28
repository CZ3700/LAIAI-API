package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

func newPGAdapterRig(t *testing.T, base string) (*mediaRig, *extensionFixture) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := json.Marshal(map[string]ed25519.PublicKey{"release": pub})
	t.Setenv("LAIAI_ADAPTER_PUBLIC_KEYS", string(keys))
	t.Setenv("LAIAI_ADAPTER_WORKER", "")
	t.Setenv("LAIAI_ADAPTER_WORKER_SHA256", "")
	rig := newMediaRig(t, base, 12)
	rig.policy["models"] = map[string]any{"fx-model": map[string]any{"create_rpm": 12}}
	rig.configure(t)
	mediaSQL(t, rig.db, "INSERT INTO ext_settings(name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value")
	w, obj := rig.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "fx", "provider": "fixture", "base_url": base, "api_key": "upstream-key-1", "models": []string{"fx-model"}})
	if w.Code != 201 {
		t.Fatalf("channel HTTP %d", w.Code)
	}
	f := &extensionFixture{srv: rig.app, apiKey: rig.key, private: priv, db: rig.db, org: rig.org, channel: uint64(obj["id"].(float64))}
	w, _ = rig.app.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{"model": "fx-model", "input_usd_per_1m": "1", "output_usd_per_1m": "1"})
	if w.Code != 200 {
		t.Fatalf("price HTTP %d", w.Code)
	}
	return rig, f
}

func (f *extensionFixture) activateSigned(t *testing.T, p relay.SignedAdapter, categories map[string]string) string {
	t.Helper()
	if categories != nil {
		var m map[string]any
		if err := json.Unmarshal(p.Manifest, &m); err != nil {
			t.Fatal(err)
		}
		m["errors"] = categories
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		p.Manifest = raw
		p = f.sign(t, p)
	}
	digest := f.publish(t, p, "")
	f.switchVersion(t, digest, "activate", 0, 200)
	return digest
}

func TestPGAdapterRouteOwnership(t *testing.T) {
	var signed, native atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":{"text":"signed","stop":"stop"}}`)
	}))
	defer up.Close()
	alt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		native.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, protocolChatOK)
	}))
	defer alt.Close()
	rig, f := newPGAdapterRig(t, up.URL)
	digest := f.activateSigned(t, f.pkg(t, "1.0.0", "mapping", "", false), nil)
	other := *f
	other.apiKey, _ = seedUserWithCredit(t, rig.app, "unbound@example.com", "10")
	w, obj := rig.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "native", "provider": "openai", "base_url": alt.URL, "models": []string{"fx-model"}, "api_key": "synthetic"})
	if w.Code != 201 {
		t.Fatalf("create native channel: %d", w.Code)
	}
	setPriority := func(visible bool) {
		priority := 10
		if visible {
			priority = 300
		}
		mediaSQL(t, rig.db, "UPDATE channels SET priority=CASE WHEN id=? THEN ? ELSE 150 END WHERE id IN (?,?)", f.channel, priority, f.channel, uint64(obj["id"].(float64)))
		rig.app.srv.relay.InvalidateCache(relay.KindAll, "")
	}
	setPriority(true)
	if w := f.chat(t, "same", textInput()); w.Code != 200 || signed.Load() != 1 || native.Load() != 0 {
		t.Fatal("failed to pin signed session")
	}
	if w := other.chat(t, "same", textInput()); w.Code != 200 || signed.Load() != 1 || native.Load() != 1 {
		t.Errorf("unbound tenant lost its native route (HTTP %d)", w.Code)
	}
	// Removing trust must make a new request eligible for the native route,
	// while rejecting a continuation even if the previous snapshot is cached.
	saved := rig.app.srv.relay.Extensions
	t.Setenv("LAIAI_ADAPTER_PUBLIC_KEYS", "")
	rig.app.srv.relay.Extensions = relay.NewExtensionStore(rig.db)
	if w := f.chat(t, "without-key", textInput()); w.Code != 200 || signed.Load() != 1 || native.Load() != 2 {
		t.Errorf("untrusted version masked native route (HTTP %d)", w.Code)
	}
	if w := f.chat(t, "same", textInput()); w.Code == 200 || signed.Load() != 1 || native.Load() != 2 {
		t.Errorf("untrusted pin dispatched (HTTP %d)", w.Code)
	}
	rig.app.srv.relay.Extensions = saved
	setPriority(true)
	if w := f.chat(t, "restored", textInput()); w.Code != 200 || signed.Load() != 2 || native.Load() != 2 {
		t.Errorf("restored trust did not recover signed route (HTTP %d)", w.Code)
	}
	// A channel edit incompatible with signed routing must not keep
	// competing on stale activation metadata.
	mediaSQL(t, rig.db, "UPDATE channels SET upstream_path='/unrelated' WHERE id=?", f.channel)
	rig.app.srv.relay.InvalidateCache(relay.KindAll, "")
	if w := f.chat(t, "misconfigured", textInput()); w.Code != 200 || signed.Load() != 2 || native.Load() != 3 {
		t.Errorf("invalid signed channel hid eligible route, HTTP %d", w.Code)
	}
	if w := f.chat(t, "same", textInput()); w.Code == 200 || signed.Load() != 2 || native.Load() != 3 {
		t.Errorf("invalid signed pin dispatched, HTTP %d", w.Code)
	}
	mediaSQL(t, rig.db, "UPDATE channels SET upstream_path='' WHERE id=?", f.channel)
	setPriority(false)
	if w := f.chat(t, "new", textInput()); w.Code != 200 || signed.Load() != 2 {
		t.Fatal("new session did not take native preference")
	}
	f.switchVersion(t, digest, "deactivate", 1, 200)
	before := native.Load()
	if w := f.chat(t, "same", textInput()); w.Code != 200 || signed.Load() != 3 || native.Load() != before {
		t.Errorf("pinned session lost priority (HTTP %d, %s)", w.Code, w.Body.String())
	}
	mediaSQL(t, rig.db, "UPDATE channels SET status=0 WHERE id=?", f.channel)
	rig.app.srv.relay.InvalidateCache(relay.KindAll, "")
	count := signed.Load()
	if w := f.chat(t, "same", textInput()); w.Code == 200 || signed.Load() != count || native.Load() != before {
		t.Errorf("disabled pin changed route (HTTP %d)", w.Code)
	}
}

func TestPGAdapterSessionIdentity(t *testing.T) {
	var n atomic.Int32
	var target atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Model string `json:"model_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		n.Add(1)
		target.Store(payload.Model)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":{"text":"ok","stop":"stop"}}`)
	}))
	defer up.Close()
	_, f := newPGAdapterRig(t, up.URL)
	f.activateSigned(t, f.pkg(t, "1.0.0", "mapping", "", false), nil)
	alias := func(name string) {
		mediaSQL(t, f.db, "INSERT INTO model_rule_bindings(model,model_alias,is_listed,is_active) VALUES('fx-model',?,1,1) ON CONFLICT(model) DO UPDATE SET model_alias=excluded.model_alias", name)
		f.srv.srv.relay.InvalidateCache(relay.KindAll, "")
	}
	check := func(s, model string) {
		t.Helper()
		if w := f.chat(t, s, textInput()); w.Code != 200 || target.Load() != model {
			t.Fatalf("session %s HTTP %d, actual=%v want=%s", s, w.Code, target.Load(), model)
		}
	}
	alias("deployment-a")
	check("pinned", "deployment-a")
	alias("deployment-b")
	if w := f.chat(t, "pinned", textInput()); w.Code == 200 || n.Load() != 1 {
		t.Error("same session silently changed model alias")
	}
	check("fresh", "deployment-b")
	mediaSQL(t, f.db, `UPDATE channels SET model_mapping='{"fx-model":"fx-model"}' WHERE id=?`, f.channel)
	alias("deployment-c")
	check("explicit", "fx-model")
	alias("deployment-d")
	check("explicit", "fx-model")
}

func shareAdapterPool(t *testing.T, rig *mediaRig) {
	t.Helper()
	client := testredis.Start(t)
	for _, g := range []*gin999{rig.app, rig.other} {
		g.srv.relay.SubscribeInvalidations(client)
		t.Cleanup(g.srv.relay.StopInvalidations)
	}
}

func TestPGAdapterClassifiedThrottle(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "42")
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":{"message":"private-vendor-detail"}}`)
	}))
	defer up.Close()
	rig, f := newPGAdapterRig(t, up.URL)
	f.activateSigned(t, f.pkg(t, "1.0.0", "mapping", "", false), map[string]string{"429": "rate_limit"})
	shareAdapterPool(t, rig)
	other := *f
	other.srv = rig.other
	for _, gateway := range []*extensionFixture{f, &other} {
		w := gateway.chat(t, "", textInput())
		if w.Code != 429 || w.Header().Get("Retry-After") == "" || strings.Contains(w.Body.String(), "private-vendor-detail") || calls.Load() != 1 {
			t.Errorf("expected safe shared cooldown: HTTP %d retry=%q calls=%d", w.Code, w.Header().Get("Retry-After"), calls.Load())
		}
	}
}

func TestPGAdapterModelCooldown(t *testing.T) {
	t.Run("managed", func(t *testing.T) { exerciseAdapterModelCooldown(t, true) })
	t.Run("shared retry pool", func(t *testing.T) { exerciseAdapterModelCooldown(t, false) })
}

func exerciseAdapterModelCooldown(t *testing.T, managed bool) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("X-RateLimit-Scope", "model")
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(429)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":{"text":"ok","stop":"stop"}}`)
	}))
	defer up.Close()
	rig, f := newPGAdapterRig(t, up.URL)
	mediaSQL(t, rig.db, `UPDATE channels SET models='fx-model,fx-twin,fx-free',model_mapping='{"fx-model":"deployment","fx-free":"elsewhere","deployment":"double-map"}' WHERE id=?`, f.channel)
	mediaSQL(t, rig.db, "INSERT INTO model_rule_bindings(model,model_alias,is_listed,is_active) VALUES('fx-twin','deployment',1,1)")
	for _, alias := range []string{"fx-twin", "fx-free"} {
		w, _ := rig.app.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{"model": alias, "input_usd_per_1m": "1", "output_usd_per_1m": "1"})
		if w.Code != 200 {
			t.Fatalf("price HTTP %d", w.Code)
		}
	}
	if managed {
		var credential relay.ChannelCredential
		if err := rig.db.Where("channel_id=?", f.channel).Take(&credential).Error; err != nil {
			t.Fatal(err)
		}
		if err := rig.app.srv.credentialLeases.Enroll(t.Context(), relay.CredentialTarget{ChannelID: f.channel, CredentialID: credential.ID}, relay.CredentialAPIKey, "demo", "account", 0); err != nil {
			t.Fatal(err)
		}
	}
	digest := f.activateSigned(t, f.pkg(t, "1.0.0", "mapping", "", false), map[string]string{"429": "rate_limit"})
	for _, alias := range []string{"fx-twin", "fx-free"} {
		f.post(t, digest, "activate", map[string]any{"org_id": f.org, "channel_id": f.channel, "model": alias, "expected_revision": 0, "rollout_bps": 10000}, 200)
	}
	if !managed {
		shareAdapterPool(t, rig)
	}
	if w := f.chat(t, "", textInput()); w.Code != 429 || w.Header().Get("Retry-After") != "45" || calls.Load() != 1 {
		t.Fatalf("expected upstream throttling, HTTP %d", w.Code)
	}
	if managed {
		var scopes []string
		if err := rig.peer.Table("credential_cooldowns").Pluck("model", &scopes).Error; err != nil || len(scopes) != 1 || scopes[0] != "deployment" {
			t.Errorf("model cooldown scope %v, err=%v", scopes, err)
		}
	}
	peer := *f
	peer.srv = rig.other
	attempt := func(model string, ok bool) {
		t.Helper()
		before := calls.Load()
		in := textInput()
		in["model"] = model
		w := peer.chat(t, "", in)
		if (w.Code == 200) != ok || (calls.Load() > before) != ok {
			t.Errorf("alias %q, HTTP %d sent=%t, %s", model, w.Code, calls.Load() > before, w.Body.String())
		}
	}
	attempt("fx-model", false)
	attempt("fx-twin", false)
	attempt("fx-free", true)
	if !managed {
		return
	}
	// Older deployments wrote public names. Their cooldown remains effective
	// until expiry without migrating or copying those records.
	mediaSQL(t, rig.db, "UPDATE credential_cooldowns SET model='fx-twin'")
	attempt("fx-twin", false)
}

const signedVideoRequest = `{"model":"fx-model","content":[{"type":"text","text":"synthetic"}]}`

func TestPGAdapterTaskAcceptance(t *testing.T) {
	var n atomic.Int32
	var status atomic.Int32
	var receipt atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if h := receipt.Load().(string); h != "" {
			for _, value := range strings.Split(h, ",") {
				w.Header().Add("X-Task-Accepted", value)
			}
		}
		w.WriteHeader(int(status.Load()))
		fmt.Fprint(w, `{"error":{"code":"private-reason"}}`)
	}))
	defer up.Close()
	rig, f := newPGAdapterRig(t, up.URL)
	// Unknown creations intentionally occupy slots until confirmation.
	mediaSQL(t, rig.db, "UPDATE channels SET max_concurrent_tasks=12 WHERE id=?", f.channel)
	f.activateSigned(t, f.mappedTaskPackage(t, nil), map[string]string{"409": "upstream_error", "400": "invalid_request", "429": "rate_limit"})
	for _, tc := range []struct {
		name     string
		code     int
		accepted string
		first    int
		phase    string
	}{
		{"conflict", 409, "", 202, "confirming"},
		{"unknown", 423, "", 202, "confirming"},
		{"positive receipt", 400, "true", 202, "confirming"},
		{"conflicting receipts", 409, "false,true", 202, "confirming"},
		{"invalid", 400, "", 400, "terminal"},
		{"declined", 409, "false", 502, "terminal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status.Store(int32(tc.code))
			receipt.Store(tc.accepted)
			before := n.Load()
			headers := map[string]string{"Idempotency-Key": strings.ReplaceAll(tc.name, " ", "-")}
			w, a := mediaReq(rig.app, "POST", "/v1/video/generations", rig.key, signedVideoRequest, headers)
			v, b := mediaReq(rig.other, "POST", "/v1/video/generations", rig.key, signedVideoRequest, headers)
			if w.Code != tc.first || v.Code != 202 || b["phase"] != tc.phase || n.Load() != before+1 || strings.Contains(w.Body.String(), "private-reason") {
				t.Fatalf("got HTTP %d then %d, phase=%v, calls=%d", w.Code, v.Code, b["phase"], n.Load()-before)
			}
			if tc.phase == "confirming" && (a["id"] == nil || a["id"] != b["id"]) {
				t.Fatal("dispatch lost identity")
			}
			var count int64
			if err := rig.db.Table("task_steps").Where("task_id=? AND dispatch_id<>''", b["id"]).Count(&count).Error; err != nil || count != 1 {
				t.Fatalf("dispatch count %d, err=%v", count, err)
			}
		})
	}
}

func TestPGAdapterHostCallback(t *testing.T) {
	var sends, posts, polls, gets atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		if r.Header.Get("X-Event-ID") == "" || r.Header.Get("X-Event") != "task.completed" {
			t.Error("missing completion event")
		}
		w.WriteHeader(204)
	}))
	defer hook.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/jobs":
			posts.Add(1)
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 2 || payload["parts"] == nil || payload["model_id"] != "task-deployment" {
				t.Error("host fields crossed the extension boundary")
			}
			fmt.Fprint(w, `{"id":"job-1"}`)
		case "GET /v1/jobs/job-1":
			polls.Add(1)
			fmt.Fprint(w, `{"id":"job-1","phase":"succeeded","artifact":"opaque-1","tokens":4}`)
		case "GET /v1/jobs/opaque-1/content":
			gets.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, "video-fixture")
		default:
			t.Error("unexpected dispatch")
			w.WriteHeader(404)
		}
	}))
	defer up.Close()
	rig, f := newPGAdapterRig(t, up.URL)
	mediaSQL(t, rig.db, "INSERT INTO model_rule_bindings(model,model_alias,is_listed,is_active) VALUES('fx-model','task-deployment',1,1) ON CONFLICT(model) DO UPDATE SET model_alias=excluded.model_alias")
	digest := f.activateSigned(t, f.mappedTaskPackage(t, nil), nil)
	req := strings.TrimSuffix(signedVideoRequest, "}") + fmt.Sprintf(`,"callback_url":%q}`, hook.URL+"/customer")
	id := ""
	for _, gateway := range []*gin999{rig.app, rig.other} {
		w, result := mediaReq(gateway, "POST", "/v1/video/generations", rig.key, req, map[string]string{"Idempotency-Key": "signed-callback"})
		if w.Code != 202 || result["id"] == nil || id != "" && id != result["id"] || posts.Load() != 1 {
			t.Fatalf("create HTTP %d dispatches=%d", w.Code, posts.Load())
		}
		id = result["id"].(string)
	}
	f.switchVersion(t, digest, "deactivate", 1, 200)
	mediaSQL(t, rig.db, "UPDATE model_rule_bindings SET model_alias='next-deployment' WHERE model='fx-model'")
	worker := mediaServer(t, rig.peer, "worker").srv.taskService
	worker.PollOnce(t.Context())
	assertTerminal(t, rig, id, "succeeded")
	mediaDeliveryStep(t, worker)
	mediaDeliveryStep(t, rig.app.srv.taskService)
	path := mediaArtifacts(t, rig, id, "video")[0]
	w, _ := mediaReq(rig.app, "GET", path, rig.key, "", nil)
	if w.Code != 200 || w.Body.String() != "video-fixture" || sends.Load() != 1 || gets.Load() != 1 || polls.Load() != 1 || posts.Load() != 1 {
		t.Fatalf("HTTP %d callback=%d poll=%d download=%d", w.Code, sends.Load(), polls.Load(), gets.Load())
	}
}

func TestPGAdapterTaskRouteOwnership(t *testing.T) {
	var signed atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"signed-task"}`)
	}))
	defer up.Close()
	rig, f := newPGAdapterRig(t, up.URL)
	ark := newMockArk(t)
	other, org := seedUserWithCredit(t, rig.app, "other-task-org@example.com", "20")
	rig.policy["org_ids"] = []uint64{rig.org, uint64(org)}
	rig.configure(t)
	mediaSQL(t, rig.db, `UPDATE channels SET priority=150, base_url=?, models='fx-model,seedance-test' WHERE provider='volcengine'`, ark.srv.URL)
	mediaSQL(t, rig.db, "UPDATE channels SET priority=300 WHERE id=?", f.channel)
	f.activateSigned(t, f.mappedTaskPackage(t, nil), nil)
	// Keep normal native video semantics for a tenant with no approved release.
	for _, tc := range []struct {
		key    string
		native int64
	}{{f.apiKey, 0}, {other, 1}} {
		w, _ := mediaReq(rig.app, "POST", "/v1/video/generations", tc.key, signedVideoRequest, map[string]string{"Idempotency-Key": "same-video-key"})
		if w.Code != 202 || signed.Load() != 1 || ark.submits.Load() != tc.native {
			t.Fatalf("route HTTP %d, signed=%d native=%d", w.Code, signed.Load(), ark.submits.Load())
		}
	}
}

func TestPGAdapterAccountPool(t *testing.T) {
	for _, scope := range []string{"model", "account", "unmanaged-account", "ambiguous"} {
		t.Run(scope, func(t *testing.T) {
			var calls atomic.Int32
			var first atomic.Value
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					first.Store(r.Header.Get("Authorization"))
					if scope == "model" {
						w.Header().Set("X-RateLimit-Scope", "model")
					} else {
						w.Header().Set("X-RateLimit-Scope", "account")
					}
					if scope == "ambiguous" {
						w.Header().Add("X-RateLimit-Scope", "model")
					}
					w.Header().Set("Retry-After", "90")
					w.WriteHeader(429)
					return
				}
				if r.Header.Get("Authorization") == first.Load() {
					t.Error("cooled account received another request")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"result":{"text":"ok","stop":"stop"}}`)
			}))
			defer up.Close()
			rig, f := newPGAdapterRig(t, up.URL)
			w, _ := rig.app.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%d/credentials", f.channel), map[string]any{"api_key": "synthetic-secondary"})
			if w.Code != 201 {
				t.Fatalf("second account HTTP %d", w.Code)
			}
			if scope == "account" || scope == "ambiguous" {
				var slots []relay.ChannelCredential
				if err := rig.db.Where("channel_id=?", f.channel).Find(&slots).Error; err != nil || len(slots) != 2 {
					t.Fatal("missing credential pair")
				}
				for i, slot := range slots {
					target := relay.CredentialTarget{ChannelID: f.channel, CredentialID: slot.ID}
					if err := rig.app.srv.credentialLeases.Enroll(t.Context(), target, relay.CredentialAPIKey, "demo", fmt.Sprintf("test-account-%d", i), 0); err != nil {
						t.Fatal(err)
					}
				}
			}
			mediaSQL(t, rig.db, "UPDATE channels SET credential_mode='polling' WHERE id=?", f.channel)
			f.activateSigned(t, f.pkg(t, "1.0.0", "mapping", "", false), map[string]string{"429": "rate_limit"})
			shareAdapterPool(t, rig)
			if w := f.chat(t, "pinned", textInput()); w.Code != 429 || calls.Load() != 1 {
				t.Fatalf("expected one throttle, got HTTP %d", w.Code)
			}
			other := *f
			other.srv = rig.other
			if w := other.chat(t, "pinned", textInput()); w.Code == 200 || calls.Load() != 1 {
				t.Error("pinned request switched account")
			}
			if scope == "unmanaged-account" || scope == "ambiguous" {
				if w := other.chat(t, "fresh", textInput()); w.Code != 429 || calls.Load() != 1 {
					t.Fatalf("ambiguous throttle narrowed, HTTP %d", w.Code)
				}
				return
			}
			for i := range 4 {
				if w := other.chat(t, "", textInput()); w.Code != 200 || calls.Load() != int32(i+2) {
					t.Fatalf("healthy sibling unavailable on request %d, HTTP %d", i, w.Code)
				}
			}
		})
	}
}

func TestPGAdapterChildSelection(t *testing.T) {
	var north, south atomic.Int32
	target := func(deployment string, count *atomic.Int32) *httptest.Server {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			var req map[string]any
			if json.NewDecoder(r.Body).Decode(&req) != nil || req["model_id"] != deployment {
				t.Error("child model mapping changed")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"result":{"text":"ok","stop":"stop"}}`)
		}))
		t.Cleanup(up.Close)
		return up
	}
	a, b := target("north", &north), target("south", &south)
	rig, f := newPGAdapterRig(t, a.URL)
	for _, child := range []struct {
		id        int
		name, url string
	}{{11, "north", a.URL}, {12, "south", b.URL}} {
		mediaSQL(t, rig.db, `INSERT INTO channel_configs(id,name,provider_type,base_url,api_key_enc,status) SELECT ?,?,provider,?,credential_enc,1 FROM channels WHERE id=?`, child.id, child.name, child.url, f.channel)
		mediaSQL(t, rig.db, `INSERT INTO channel_sub_targets(channel_id,config_id,status,priority_override,model_mapping_json) VALUES(?,?,1,?,?)`, f.channel, child.id, child.id, fmt.Sprintf(`{"fx-model":%q}`, child.name))
	}
	digest := f.publish(t, f.pkg(t, "1.0.0", "mapping", "", false), "")
	activate := func(id int) {
		f.post(t, digest, "activate", map[string]any{"org_id": f.org, "channel_id": f.channel, "config_id": id, "model": "fx-model", "expected_revision": 0, "rollout_bps": 10000}, 200)
	}
	activate(11)
	if w := f.chat(t, "pinned", textInput()); w.Code != 200 || north.Load() != 1 || south.Load() != 0 {
		t.Fatalf("higher unbound child masked north, HTTP %d", w.Code)
	}
	activate(12)
	if w := f.chat(t, "new", textInput()); w.Code != 200 || north.Load() != 1 || south.Load() != 1 {
		t.Fatalf("new release unavailable, HTTP %d", w.Code)
	}
	if w := f.chat(t, "pinned", textInput()); w.Code != 200 || north.Load() != 2 || south.Load() != 1 {
		t.Fatalf("pin did not retain config 11, HTTP %d", w.Code)
	}
	mediaSQL(t, rig.db, "UPDATE channel_configs SET status=0 WHERE id=11")
	rig.app.srv.relay.InvalidateCache(relay.KindAll, "")
	if w := f.chat(t, "pinned", textInput()); w.Code == 200 || north.Load() != 2 || south.Load() != 1 {
		t.Error("disabled child silently changed config")
	}
}

func TestAdapterWorkerEligibility(t *testing.T) {
	var signed, native, mapped atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/generate" || r.URL.Path == "/v2/generate" {
			if r.URL.Path == "/v1/generate" {
				mapped.Add(1)
			} else {
				signed.Add(1)
			}
			fmt.Fprint(w, `{"result":{"text":"ok","stop":"stop"}}`)
			return
		}
		native.Add(1)
		fmt.Fprint(w, protocolChatOK)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, true)
	w, _ := f.srv.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "alt", "provider": "openai", "base_url": up.URL, "models": []string{"fx-model"}, "api_key": "synthetic"})
	if w.Code != 201 {
		t.Fatalf("native channel HTTP %d", w.Code)
	}
	mediaSQL(t, f.db, "UPDATE channels SET priority=300 WHERE id=?", f.channel)
	first := f.activateSigned(t, f.pkg(t, "1.0.0", "mapping", "", false), nil)
	second := f.publish(t, f.pkg(t, "2.0.0", "js", extensionScript, false), first)
	// This fixture is outside the one-basis-point rollout. It must retain
	// the prior mapping even on a gateway without a usable JS worker.
	f.post(t, second, "activate", map[string]any{"org_id": f.org, "channel_id": f.channel, "model": "fx-model", "expected_revision": 1, "rollout_bps": 1}, 200)
	trusted := f.srv.srv.relay.Extensions
	t.Setenv("LAIAI_ADAPTER_WORKER_SHA256", strings.Repeat("0", 64))
	disabled := relay.NewExtensionStore(f.db)
	f.srv.srv.relay.Extensions = disabled
	f.srv.srv.relay.InvalidateCache(relay.KindAll, "")
	if w := f.chat(t, "rollout", textInput()); w.Code != 200 || mapped.Load() != 1 || signed.Load() != 0 || native.Load() != 0 {
		t.Errorf("unselected worker suppressed prior signed mapping, HTTP %d", w.Code)
	}
	f.srv.srv.relay.Extensions = trusted
	f.switchVersion(t, second, "activate", 2, 200)
	if w := f.chat(t, "bound", textInput()); w.Code != 200 || signed.Load() != 1 || native.Load() != 0 {
		t.Fatalf("approved worker unavailable, HTTP %d", w.Code)
	}
	// A release approved on one gateway is not evidence that the receiving
	// gateway has an attested worker on disk.
	f.srv.srv.relay.Extensions = disabled
	f.srv.srv.relay.InvalidateCache(relay.KindAll, "")
	if w := f.chat(t, "bound", textInput()); w.Code != http.StatusServiceUnavailable || signed.Load() != 1 || native.Load() != 0 {
		t.Fatalf("pinned worker must fail closed as unavailable, HTTP %d", w.Code)
	}
	if w := f.chat(t, "fresh", textInput()); w.Code != 200 || signed.Load() != 1 || native.Load() != 1 {
		t.Errorf("disabled worker masked native route, HTTP %d", w.Code)
	}
}

func TestAdapterRenewedDefault(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":{"text":"ok","stop":"stop"}}`)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	digest := f.activateSigned(t, f.pkg(t, "1.0.0", "mapping", "", false), nil)
	mediaSQL(t, f.db, "UPDATE adapter_versions SET approved_until=? WHERE digest=?", time.Now().Unix()-1, digest)
	f.srv.srv.relay.InvalidateCache(relay.KindAll, "")
	if w := f.chat(t, "before", textInput()); w.Code == 200 || calls.Load() != 0 {
		t.Fatal("expired default was dispatched")
	}
	f.post(t, digest, "approve", map[string]any{"until": time.Now().Add(time.Hour).Unix()}, 200)
	if w := f.chat(t, "after", textInput()); w.Code != 200 || calls.Load() != 1 {
		t.Fatalf("renewed release hidden by stale snapshot, HTTP %d", w.Code)
	}
}
