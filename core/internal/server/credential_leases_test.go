package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/ark"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

func TestCredentialAdminDispatch(t *testing.T) {
	var calls atomic.Int32
	var auth atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		calls.Add(1)
		w.Header().Set("X-RateLimit-Remaining", "14")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"result":{"text":"ok","stop":"stop"}}`)
	}))
	defer upstream.Close()
	f := startExtensionFixture(t, upstream.URL, false)
	id := f.publish(t, f.pkg(t, "1.0.0", "mapping", "", false), "")
	f.switchVersion(t, id, "activate", 0, 200)
	var key relay.ChannelCredential
	if err := f.db.Where("channel_id=?", f.channel).Take(&key).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/admin/channels/%d/credential-leases", f.channel)
	w, _ := f.srv.do(t, "GET", path, f.apiKey, nil)
	if w.Code != 401 {
		t.Errorf("credential management authenticated with API key: %d", w.Code)
	}
	change := func(action string, version int, data map[string]any, want int) map[string]any {
		t.Helper()
		data["credential_id"] = key.ID
		if version != 0 {
			data["version"] = version
		}
		w, out := f.srv.doAdmin(t, "POST", path+action, data)
		if w.Code != want || strings.Contains(w.Body.String(), "enc:v1:") || strings.Contains(w.Body.String(), "upstream-key") {
			t.Fatalf("credential %s status %d wanted %d", action, w.Code, want)
		}
		return out
	}
	change("", 0, map[string]any{"kind": "cookie", "project": "demo", "account": "demo"}, 400)
	state := change("", 0, map[string]any{"kind": "api_key", "project": "demo", "account": "demo"}, 201)
	if state["usage_source"] != "unknown" || state["quota_remaining"] != nil {
		t.Fatal("missing capacity converted into quota")
	}
	change("/test", 1, map[string]any{}, 200)
	if calls.Load() != 0 {
		t.Fatal("local validation made an upstream call")
	}
	check := func(expected string) {
		t.Helper()
		w := f.chat(t, "one", textInput())
		if w.Code != 200 || auth.Load() != "Bearer "+expected {
			t.Fatalf("wrong credential after change, HTTP %d", w.Code)
		}
	}
	check("upstream-key-1")
	state = change("/rotate", 1, map[string]any{"api_key": "upstream-key-2", "overlap_seconds": 60}, 200)
	if state["quota_remaining"] != float64(14) || state["usage_source"] != "response_headers" {
		t.Fatal("missing authoritative capacity")
	}
	check("upstream-key-2")
	change("/rollback", 2, map[string]any{}, 200)
	check("upstream-key-1")
	change("/revoke", 3, map[string]any{}, 200)
	var retained int64
	if err := f.db.Table("channel_credentials").Where("channel_id=? AND credential_enc<>''", f.channel).Count(&retained).Error; err != nil || retained != 0 {
		t.Error("revocation retained source key")
	}
	if err := f.db.Table("channels").Where("id=? AND credential_enc<>''", f.channel).Count(&retained).Error; err != nil || retained != 0 {
		t.Error("revocation retained channel mirror")
	}
	change("/resume", 4, map[string]any{}, 409)
	if w := f.chat(t, "one", textInput()); w.Code == 200 || calls.Load() != 3 {
		t.Fatal("revoked key dispatched from a warm channel")
	}
	if w, _ := f.srv.doAdmin(t, "GET", path, nil); w.Code != 200 || strings.Contains(w.Body.String(), "enc:v1:") || strings.Contains(w.Body.String(), "upstream-key") {
		t.Fatal("state exposure")
	}
}

func TestStoredCredentialProbeBoundary(t *testing.T) {
	f := startExtensionFixture(t, "https://fixture.invalid", false)
	if err := f.db.Exec("UPDATE channels SET provider='openai' WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	var req struct {
		ChannelID     uint64   `json:"channel_id"`
		PresetID      *uint64  `json:"preset_id"`
		SubChannelIDs []uint64 `json:"sub_channel_ids"`
		BaseURL       string   `json:"base_url"`
		APIKey        string   `json:"api_key"`
		ProviderType  string   `json:"provider_type"`
	}
	req.ChannelID = f.channel
	resolve := func() []probeTargetSpec { return f.srv.srv.resolveProbeTargets(t.Context(), req) }
	if rows := resolve(); len(rows) != 1 || rows[0].APIKey != "upstream-key-1" {
		t.Fatal("stored probe fixture not active")
	}
	req.BaseURL = "https://another.invalid"
	if rows := resolve(); len(rows) != 0 {
		t.Error("stored credential retargeted by probe input")
	}
	req.BaseURL = ""
	var credential relay.ChannelCredential
	if err := f.db.Where("channel_id=?", f.channel).Take(&credential).Error; err != nil {
		t.Fatal(err)
	}
	manager := f.srv.srv.credentialLeases
	target := relay.CredentialTarget{ChannelID: f.channel, CredentialID: credential.ID}
	if err := manager.Enroll(t.Context(), target, "api_key", "demo", "demo", 0); err != nil {
		t.Fatal(err)
	}
	if err := manager.ChangeState(t.Context(), target, 1, "revoked"); err != nil {
		t.Fatal(err)
	}
	if rows := resolve(); len(rows) != 0 {
		t.Error("revoked channel mirror used for model discovery")
	}
	if err := f.db.Exec("UPDATE channels SET owner_org_id=77 WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	if rows := resolve(); len(rows) != 0 {
		t.Error("customer credential exposed to a platform probe")
	}
}

func TestBYOKCredentialManagement(t *testing.T) {
	f := startExtensionFixture(t, "https://fixture.invalid", false)
	owner := func(email string) string {
		t.Helper()
		account := map[string]string{"email": email, "password": "longenough1"}
		f.srv.do(t, "POST", "/api/auth/register", "", account)
		w, out := f.srv.do(t, "POST", "/api/auth/login", "", account)
		if w.Code != 200 {
			t.Fatal("synthetic owner login failed")
		}
		return out["token"].(string)
	}
	first, second := owner("first@example.com"), owner("second@example.com")
	w, out := f.srv.do(t, "POST", "/api/org/byok-channels", first, map[string]any{"provider": "openai", "base_url": "https://customer.invalid", "api_key": "synthetic-first", "models": []string{"m"}})
	if w.Code != 201 {
		t.Fatalf("BYOK channel creation failed: %d", w.Code)
	}
	channel := uint64(out["id"].(float64))
	path := fmt.Sprintf("/api/org/byok-channels/%d", channel)
	call := func(token, action string, body map[string]any, want int) {
		t.Helper()
		w, _ := f.srv.do(t, "POST", path+"/credential-leases"+action, token, body)
		if w.Code != want || strings.Contains(w.Body.String(), "synthetic-") || strings.Contains(w.Body.String(), "enc:v1") {
			t.Fatalf("BYOK action %s returned %d, expected %d", action, w.Code, want)
		}
	}
	grant := map[string]any{"kind": "api_key", "account": "owner", "project": "fixture"}
	call(second, "", grant, 404)
	call(first, "", grant, 201)
	call(second, "/rotate", map[string]any{"version": 1, "api_key": "synthetic-other"}, 404)
	call(first, "/refresh", map[string]any{"version": 1}, 403)
	call(first, "/rotate", map[string]any{"version": 1, "api_key": "synthetic-rotated", "overlap_seconds": 60}, 200)
	call(first, "/pause", map[string]any{"version": 2}, 200)
	call(first, "/resume", map[string]any{"version": 3}, 200)
	if w, _ = f.srv.doAdmin(t, "GET", fmt.Sprintf("/api/admin/channels/%d/credential-leases", channel), nil); w.Code != 404 {
		t.Fatal("BYOK secret under platform management")
	}
	if w, _ = f.srv.doAdmin(t, "DELETE", fmt.Sprintf("/api/admin/channels/%d", channel), nil); w.Code != 404 {
		t.Fatal("admin deleted another organization's BYOK channel")
	}
	if w, _ = f.srv.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%d/credentials", channel), map[string]any{"api_key": "wrong-owner"}); w.Code != 404 {
		t.Fatal("admin injected a platform key into BYOK")
	}
	if w, _ = f.srv.do(t, "DELETE", path, first, nil); w.Code != 200 {
		t.Fatal("BYOK deletion failed")
	}
	var retained int64
	if err := f.db.Table("credential_leases").Where("channel_id=? AND (credential_enc <> '' OR previous_enc <> '' OR token_enc <> '')", channel).Count(&retained).Error; err != nil || retained != 0 {
		t.Fatal("deleting a BYOK channel retained secret versions")
	}
}

func TestManagedCredentialSourceRemoval(t *testing.T) {
	for _, api := range []string{"admin", "v1"} {
		t.Run(api, func(t *testing.T) {
			f := startExtensionFixture(t, "https://fixture.invalid", false)
			token, _, _ := registerAdminWithOrg(t, f.srv, f.db, "admin@example.com", "Synthetic")
			var key relay.ChannelCredential
			if err := f.db.Where("channel_id=?", f.channel).Take(&key).Error; err != nil {
				t.Fatal(err)
			}
			manager := f.srv.srv.credentialLeases
			target := relay.CredentialTarget{ChannelID: f.channel, CredentialID: key.ID}
			if err := manager.Enroll(t.Context(), target, "api_key", "fixture", "demo", 0); err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("/api/%s/channels/%d", api, f.channel)
			do := func(method string, data any) *httptest.ResponseRecorder {
				var w *httptest.ResponseRecorder
				if api == "v1" {
					w, _ = f.srv.do(t, method, path, token, data)
				} else {
					w, _ = f.srv.doAdmin(t, method, path, data)
				}
				return w
			}
			if w := do("PUT", map[string]any{"api_key": "alternate-key"}); w.Code != 409 {
				t.Errorf("managed credential replaced outside rotation: %d", w.Code)
			}
			keys := fmt.Sprintf("/api/admin/channels/%d/credentials", f.channel)
			w, out := f.srv.doAdmin(t, "POST", keys, map[string]any{"api_key": "new-slot"})
			if w.Code != 201 {
				t.Fatalf("adding separate credential: %d", w.Code)
			}
			if w, _ = f.srv.doAdmin(t, "DELETE", fmt.Sprintf("%s/%d", keys, key.ID), nil); w.Code != 200 {
				t.Fatalf("slot deletion: %d", w.Code)
			}
			assertSlotErased(t, f.db, target)
			var ch relay.Channel
			if err := f.db.Where("id=?", f.channel).Take(&ch).Error; err != nil || ch.CredentialEnc == key.CredentialEnc {
				t.Error("deleted key still in legacy mirror")
			}
			target.CredentialID = uint64(out["id"].(float64))
			if err := manager.Enroll(t.Context(), target, "api_key", "fixture", "next", 0); err != nil {
				t.Fatal(err)
			}
			if w = do("DELETE", nil); w.Code != 200 {
				t.Fatalf("deleting channel: %d", w.Code)
			}
			for _, table := range []string{"credential_leases", "channel_credentials"} {
				var n int64
				if err := f.db.Table(table).Where("channel_id=?", f.channel).Count(&n).Error; err != nil || n != 0 {
					t.Errorf("orphaned rows after channel removal: %s", table)
				}
			}
		})
	}
	t.Run("config", func(t *testing.T) {
		f := startExtensionFixture(t, "https://fixture.invalid", false)
		token, _, _ := registerAdminWithOrg(t, f.srv, f.db, "admin@example.com", "Synthetic")
		if err := f.db.Exec("INSERT INTO channel_configs (id,name,provider_type,base_url,api_key_enc) SELECT 5,'target',provider,base_url,credential_enc FROM channels WHERE id=?", f.channel).Error; err != nil {
			t.Fatal(err)
		}
		if err := f.db.Exec("INSERT INTO channel_sub_targets(channel_id, config_id, status) VALUES(?,5,1)", f.channel).Error; err != nil {
			t.Fatal(err)
		}
		target := relay.CredentialTarget{ChannelID: f.channel, ConfigID: 5}
		if err := f.srv.srv.credentialLeases.Enroll(t.Context(), target, "api_key", "fixture", "demo", 0); err != nil {
			t.Fatal(err)
		}
		if err := f.srv.srv.credentialLeases.Rotate(t.Context(), target, 1, "replacement", 0, 0); err != nil {
			t.Fatal(err)
		}
		var duplicate int64
		if err := f.db.Raw("SELECT COUNT(*) FROM channels h JOIN channel_configs c ON h.credential_enc=c.api_key_enc WHERE h.id=? AND c.id=5", f.channel).Scan(&duplicate).Error; err != nil || duplicate != 1 {
			t.Error("rotating config left a stale channel mirror")
		}
		path := "/api/v1/channel-configs/5"
		if w, _ := f.srv.do(t, "PUT", path, token, map[string]any{"api_key": "alternate-key"}); w.Code != 409 {
			t.Errorf("managed config replaced outside rotation: %d", w.Code)
		}
		if w, _ := f.srv.do(t, "DELETE", path, token, nil); w.Code != 200 {
			t.Fatalf("config removal: %d", w.Code)
		}
		assertSlotErased(t, f.db, target)
		var original relay.Channel
		if err := f.db.Where("id=?", f.channel).Take(&original).Error; err != nil || original.CredentialEnc != "" {
			t.Error("config mirror retained on channel")
		}
		if _, _, ok := relay.CredentialForDispatch(t.Context(), f.db, &original, f.org, 0, "fx-model"); ok {
			t.Error("config deletion fell back to parent")
		}
	})
}

func assertSlotErased(t *testing.T, db *gorm.DB, target relay.CredentialTarget) {
	t.Helper()
	var n int64
	err := db.Table("credential_leases").Where("channel_id=? AND credential_id=? AND config_id=? AND state='revoked' AND token_enc='' AND credential_enc='' AND previous_enc=''", target.ChannelID, target.CredentialID, target.ConfigID).Count(&n).Error
	if err != nil || n != 1 {
		t.Error("slot removal must leave a secret-free tombstone")
	}
}

func TestManagedFailureDoesNotDisableSource(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") == "Bearer upstream-key-1" {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"error":{"code":"invalid_api_key"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()
	f := startExtensionFixture(t, upstream.URL, false)
	if err := f.db.Exec("UPDATE channels SET provider='openai' WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("INSERT INTO ext_settings(name,value) VALUES('channel_auto_disable','true')").Error; err != nil {
		t.Fatal(err)
	}
	var key relay.ChannelCredential
	if err := f.db.Where("channel_id=?", f.channel).Take(&key).Error; err != nil {
		t.Fatal(err)
	}
	target := relay.CredentialTarget{ChannelID: f.channel, CredentialID: key.ID}
	manager := f.srv.srv.credentialLeases
	if err := manager.Enroll(t.Context(), target, "api_key", "fixture", "account", 0); err != nil {
		t.Fatal(err)
	}
	if w := f.chat(t, "", textInput()); w.Code == 200 {
		t.Fatal("invalid credential succeeded")
	}
	state, err := manager.State(t.Context(), target)
	if err != nil || state.State != "paused" {
		t.Fatal("401 did not pause managed slot")
	}
	// Drive a real recovery through the public API. A second legacy disable
	// would leave a valid replacement unusable or turn off the whole channel.
	path := fmt.Sprintf("/api/admin/channels/%d/credential-leases/rotate", f.channel)
	w, _ := f.srv.doAdmin(t, "POST", path, map[string]any{"credential_id": key.ID, "version": state.Version, "api_key": "recovered"})
	if w.Code != 200 {
		t.Fatalf("managed rotation blocked by duplicate disable: %d", w.Code)
	}
	if w = f.chat(t, "", textInput()); w.Code != 200 {
		t.Fatalf("replacement blocked: %d", w.Code)
	}
}

func TestLegacyCredentialDisabledDiagnostic(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	if err := f.db.Exec("UPDATE channels SET provider='openai',status=0 WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	var ch relay.Channel
	if err := f.db.Take(&ch, f.channel).Error; err != nil {
		t.Fatal(err)
	}
	id, enc, ok := relay.CredentialForDispatch(t.Context(), f.db, &ch, 1, 0, "m")
	if !ok || relay.ValidateDispatchCredential(t.Context(), f.db, &ch, 1, id, "m", enc) == nil {
		t.Fatal("ordinary dispatch was not blocked on disabled channel")
	}
	path := fmt.Sprintf("/api/admin/channels/%d/test", f.channel)
	if w, out := f.srv.doAdmin(t, "POST", path, nil); w.Code != 200 || out["ok"] != true || calls.Load() != 1 {
		t.Fatal("disabled unmanaged channel no longer accepts explicit diagnostics")
	}
	if err := f.db.Exec("UPDATE channels SET status=1 WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	target := relay.CredentialTarget{ChannelID: f.channel, CredentialID: id}
	if err := f.srv.srv.credentialLeases.Enroll(t.Context(), target, "api_key", "demo", "demo", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("UPDATE channels SET status=0 WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	if w, out := f.srv.doAdmin(t, "POST", path, nil); w.Code != 200 || out["ok"] != false || calls.Load() != 1 {
		t.Fatal("managed credential used after channel disabled")
	}
}

func TestManagedPresetBoundary(t *testing.T) {
	var calls atomic.Int32
	var auth atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"group_ratio":{"test":1}}`)
	}))
	defer up.Close()
	f := startExtensionFixture(t, up.URL, false)
	token, _, _ := registerAdminWithOrg(t, f.srv, f.db, "operator@example.com", "Synthetic")
	s := f.srv.srv
	s.upstreamHTTP = up.Client()
	if err := f.db.Exec("INSERT INTO channel_configs (id,name,provider_type,base_url,api_key_enc,upstream_system,upstream_group) SELECT 5,'target',provider,base_url,credential_enc,'newapi','test' FROM channels WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("INSERT INTO channel_sub_targets(channel_id,config_id,status) VALUES(?,5,1)", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	assetAllowed := func() bool {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/", nil)
		_, _, ok := s.buildUpstreamAssetInvoker(c, ark.UpstreamAssetBinding{ChannelConfigID: 5}, "GetAsset", "", nil)
		return ok
	}
	groups := func() int {
		w, _ := f.srv.do(t, "POST", "/api/v1/channel-configs/upstream-groups", token, map[string]any{"config_id": 5})
		return w.Code
	}
	if !assetAllowed() || groups() != 200 || calls.Load() != 1 {
		t.Fatal("unmanaged preset lost its existing consumers")
	}
	target := relay.CredentialTarget{ChannelID: f.channel, ConfigID: 5}
	if err := s.credentialLeases.Enroll(t.Context(), target, "api_key", "fixture", "demo", 0); err != nil {
		t.Fatal(err)
	}
	if assetAllowed() {
		t.Error("asset proxy obtained a raw managed key")
	}
	if got := groups(); got != 409 || calls.Load() != 1 {
		t.Errorf("group discovery bypassed the managed account: %d", got)
	}
	if _, _, err := s.syncSingleChannelConfigRate(t.Context(), 5, "test"); err == nil || calls.Load() != 1 {
		t.Error("scheduled sync used managed channel credentials")
	}
	if w, _ := f.srv.do(t, "POST", "/api/v1/channel-configs/upstream-groups", token, map[string]any{"config_id": 5, "upstream_user_id": "demo", "upstream_access_token": "operator-token"}); w.Code != 200 || calls.Load() != 2 || auth.Load() != "Bearer operator-token" {
		t.Fatal("independent administrative token lost access")
	}
	w, _ := f.srv.do(t, "POST", "/api/v1/channels", token, map[string]any{"name": "copy", "preset_id": 5, "models": []string{"fx-model"}})
	if w.Code != 409 {
		t.Errorf("managed preset copied to a second channel (%d)", w.Code)
	}
}

func TestManagedCredentialRejectsSharedEnvelope(t *testing.T) {
	f := startExtensionFixture(t, "https://fixture.invalid", false)
	if err := f.db.Exec("INSERT INTO channels(name,provider,base_url,credential_enc,models) SELECT 'copy',provider,base_url,credential_enc,models FROM channels WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	var key relay.ChannelCredential
	if err := f.db.Where("channel_id=?", f.channel).Take(&key).Error; err != nil {
		t.Fatal(err)
	}
	target := relay.CredentialTarget{ChannelID: f.channel, CredentialID: key.ID}
	if err := f.srv.srv.credentialLeases.Enroll(t.Context(), target, "api_key", "fixture", "demo", 0); err == nil {
		t.Fatal("lease accepted with an unprotected raw mirror elsewhere")
	}
}

func TestCredentialGroupOrigin(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"group_ratio":{"test":1}}`)
	}))
	defer up.Close()
	f := startExtensionFixture(t, "https://fixture.invalid", false)
	token, _, _ := registerAdminWithOrg(t, f.srv, f.db, "operator@example.com", "Synthetic")
	f.srv.srv.upstreamHTTP = up.Client()
	if err := f.db.Exec("INSERT INTO channel_configs (id,name,provider_type,base_url,api_key_enc) SELECT 5,'target',provider,base_url,credential_enc FROM channels WHERE id=?", f.channel).Error; err != nil {
		t.Fatal(err)
	}
	req := map[string]any{"config_id": 5, "base_url": up.URL}
	if w, _ := f.srv.do(t, "POST", "/api/v1/channel-configs/upstream-groups", token, req); w.Code != 400 || calls.Load() != 0 {
		t.Fatal("stored preset credential retargeted to another origin")
	}
	req["api_key"] = "synthetic-user-key"
	if w, _ := f.srv.do(t, "POST", "/api/v1/channel-configs/upstream-groups", token, req); w.Code != 200 || calls.Load() != 1 {
		t.Fatal("manually supplied key was inadvertently blocked")
	}
}
