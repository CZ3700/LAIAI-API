package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
)

func TestProbeModelsSucceedsWithAmbientHTTPProxyAndMaskedSecret(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)

	// Enable private IP dials for the local httptest upstream while keeping s.upstreamHTTP == nil
	// so the full guarded ProbeChannel production path executes.
	db.Exec("INSERT INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')")

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "probeadmin@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "probeadmin@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "probeadmin@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)
	if adminTok == "" {
		t.Fatal("missing admin token")
	}

	var gotAccept, gotUA string
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		gotAccept = r.Header.Get("Accept")
		gotUA = r.Header.Get("User-Agent")
		if r.Header.Get("Authorization") != "Bearer sk-real-probe-key" {
			http.Error(w, `{"error":{"message":"invalid api key"}}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o"},{"id":"doubao-seed-2-0-pro"}]}`))
	}))
	defer mockUpstream.Close()

	// Simulate Windows local dev proxy env var (127.0.0.1:1 unreachable / blocked by SSRF guard).
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")

	wCfg, cfgOut := f.do(t, http.MethodPost, "/api/v1/channel-configs", adminTok, map[string]any{
		"name":          "ProxyEnv Preset",
		"provider_type": "火山引擎",
		"base_url":      mockUpstream.URL,
		"api_key":       "sk-real-probe-key",
	})
	if wCfg.Code != http.StatusCreated {
		t.Fatalf("create channel-config = %d body=%s", wCfg.Code, wCfg.Body.String())
	}
	cfgID := uint64(cfgOut["data"].(map[string]any)["id"].(float64))

	// Mask placeholder + dead HTTP_PROXY in env must still decrypt stored key and probe directly.
	wProbe, probeOut := f.do(t, http.MethodPost, "/api/v1/channels/probe-models", adminTok, map[string]any{
		"preset_id":     cfgID,
		"base_url":      mockUpstream.URL,
		"api_key":       "••••••••",
		"provider_type": "火山引擎",
	})
	if wProbe.Code != http.StatusOK || probeOut["success"] != true {
		t.Fatalf("probe-models = %d body=%s", wProbe.Code, wProbe.Body.String())
	}
	if int(probeOut["total"].(float64)) != 2 {
		t.Fatalf("expected 2 models, got %v", probeOut["total"])
	}
	if gotAccept != "application/json" || !strings.HasPrefix(gotUA, "LAIAI-Gateway/") {
		t.Fatalf("expected JSON Accept and gateway User-Agent, got Accept=%q User-Agent=%q", gotAccept, gotUA)
	}

	// Wrong custom key should surface actionable HTTP 401 message.
	wBad, badOut := f.do(t, http.MethodPost, "/api/v1/channels/probe-models", adminTok, map[string]any{
		"preset_id": cfgID,
		"base_url":  mockUpstream.URL,
		"api_key":   "sk-wrong-key",
	})
	if wBad.Code != http.StatusOK || badOut["success"] != false {
		t.Fatalf("expected 200 success=false for wrong key, got %d body=%s", wBad.Code, wBad.Body.String())
	}
	msg, _ := badOut["message"].(string)
	if !strings.Contains(msg, "HTTP 401") {
		t.Fatalf("expected actionable HTTP 401 message, got %q", msg)
	}
}

func TestIsMaskedSecretCoversMiddleMasks(t *testing.T) {
	for _, masked := range []string{"••••••••", "****", "••••1234", "sk-ab****cd"} {
		if !isMaskedSecret(masked) {
			t.Fatalf("expected %q to be treated as masked", masked)
		}
	}
	for _, plain := range []string{"", "sk-real-secret-value"} {
		if isMaskedSecret(plain) {
			t.Fatalf("expected %q not to be treated as masked", plain)
		}
	}
}

func TestChannelConfigBaseURLUpdatePropagatesToBoundChannelAndTest(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "cfgurl@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "cfgurl@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "cfgurl@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	var oldHits atomic.Int32
	mockOld := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldHits.Add(1)
		http.Error(w, "old endpoint", http.StatusBadGateway)
	}))
	defer mockOld.Close()

	var newHits atomic.Int32
	mockNew := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-new","choices":[{"message":{"role":"assistant","content":"pong"}}]}`))
	}))
	defer mockNew.Close()
	f.srv.upstreamHTTP = mockNew.Client()

	// 1. Create preset with old URL and bind channel via preset_id.
	wCfg, cfgOut := f.do(t, http.MethodPost, "/api/v1/channel-configs", adminTok, map[string]any{
		"name":          "cfg-url-sync",
		"provider_type": "openai",
		"base_url":      mockOld.URL + "/v1",
		"api_key":       "sk-cfg-sync-key",
	})
	if wCfg.Code != http.StatusCreated {
		t.Fatalf("create channel-config = %d body=%s", wCfg.Code, wCfg.Body.String())
	}
	cfgID := uint64(cfgOut["data"].(map[string]any)["id"].(float64))

	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "bound-channel",
		"provider_type": "openai",
		"preset_id":     cfgID,
		"models":        []string{"gpt-4o"},
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create channel = %d body=%s", wCh.Code, chOut)
	}
	chID := uint64(chOut["data"].(map[string]any)["id"].(float64))

	// 2. Update BaseURL on channel-config -> bound channel must sync immediately.
	wantNewURL := mockNew.URL + "/v1"
	wUpdCfg, updCfgOut := f.do(t, http.MethodPut, "/api/v1/channel-configs/"+strconv.FormatUint(cfgID, 10), adminTok, map[string]any{
		"base_url": wantNewURL,
	})
	if wUpdCfg.Code != http.StatusOK {
		t.Fatalf("update channel-config = %d body=%v", wUpdCfg.Code, updCfgOut)
	}

	_, listOut := f.do(t, http.MethodGet, "/api/v1/channels", adminTok, nil)
	channelsList, _ := listOut["data"].([]any)
	found := false
	for _, item := range channelsList {
		m := item.(map[string]any)
		if uint64(m["id"].(float64)) == chID {
			found = true
			if m["base_url"] != wantNewURL {
				t.Fatalf("channel base_url = %v, want %q", m["base_url"], wantNewURL)
			}
		}
	}
	if !found {
		t.Fatalf("bound channel %d missing from GET /api/v1/channels", chID)
	}

	// 3. Even if editing the channel submits a stale hidden base_url alongside preset_id, preset wins.
	wUpdCh, updChOut := f.do(t, http.MethodPut, "/api/v1/channels/"+strconv.FormatUint(chID, 10), adminTok, map[string]any{
		"preset_id": cfgID,
		"base_url":  mockOld.URL + "/v1",
	})
	if wUpdCh.Code != http.StatusOK {
		t.Fatalf("update channel = %d body=%v", wUpdCh.Code, updChOut)
	}
	if updChOut["data"].(map[string]any)["base_url"] != wantNewURL {
		t.Fatalf("updated channel base_url = %v, want %q", updChOut["data"].(map[string]any)["base_url"], wantNewURL)
	}

	// 4. Channel model test must hit mockNew, never mockOld.
	wTest, testOut := f.do(t, http.MethodPost, "/api/v1/channels/"+strconv.FormatUint(chID, 10)+"/test", adminTok, map[string]any{
		"model": "gpt-4o",
	})
	if wTest.Code != http.StatusOK || testOut["success"] != true {
		t.Fatalf("channel test = %d body=%v", wTest.Code, testOut)
	}
	if oldHits.Load() != 0 || newHits.Load() == 0 {
		t.Fatalf("expected oldHits=0 and newHits>0, got old=%d new=%d", oldHits.Load(), newHits.Load())
	}
}
