package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

func TestChannelProbeMultiTypeAndTraceUnpacking(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "probetrace@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "probetrace@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "probetrace@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	var pollHits atomic.Int32
	prevInit, prevRetry := probePollInitialDelay, probePollRetryDelay
	probePollInitialDelay, probePollRetryDelay = 1*time.Millisecond, 1*time.Millisecond
	t.Cleanup(func() {
		probePollInitialDelay, probePollRetryDelay = prevInit, prevRetry
	})

	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["stream"] == true {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hello \"}}]}\n\n"))
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"World\"}}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n"))
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
				return
			}
			if body["trigger_401"] == true {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-1","choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
		case "/v1/messages":
			if r.Header.Get("x-api-key") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_1","content":[{"type":"text","text":"pong"}]}`))
		case "/api/v3/contents/generations/tasks":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cgt-20261211-abc","status":"queued"}`))
		case "/api/v3/contents/generations/tasks/cgt-20261211-abc":
			w.Header().Set("Content-Type", "application/json")
			if pollHits.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"id":"cgt-20261211-abc","status":"running"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"cgt-20261211-abc","status":"succeeded","content":{"video_url":"https://example.com/cat.mp4"},"duration":5}`))
		case "/v1/embeddings":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"embedding":[0.1,0.2]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockUp.Close()
	f.srv.upstreamHTTP = mockUp.Client()

	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "multi-type-probe-ch",
		"provider_type": "openai",
		"base_url":      mockUp.URL,
		"api_key":       "sk-multi-probe",
		"models":        []string{"gpt-4o", "claude-sonnet-4-5", "doubao-seedance-2-5-260628", "text-embedding-v4"},
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create channel = %d body=%v", wCh.Code, chOut)
	}
	chID := strconv.FormatUint(uint64(chOut["data"].(map[string]any)["id"].(float64)), 10)

	// 1. SSE stream unpacking
	wSSE, sseOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":    "gpt-4o",
		"scenario": "stream",
	})
	if wSSE.Code != http.StatusOK || sseOut["success"] != true {
		t.Fatalf("SSE probe = %d body=%v", wSSE.Code, sseOut)
	}
	sseResp := sseOut["response_data"].(map[string]any)
	if sseResp["stream"] != true || sseResp["text"] != "Hello World" {
		t.Fatalf("expected unpacked SSE text 'Hello World', got %v", sseResp)
	}
	if steps, _ := sseOut["trace_steps"].([]any); len(steps) != 5 {
		t.Fatalf("expected 5 trace_steps, got %d", len(steps))
	}

	// 2. Anthropic native protocol + auth header
	wAnt, antOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":    "claude-sonnet-4-5",
		"scenario": "anthropic_messages",
	})
	if wAnt.Code != http.StatusOK || antOut["success"] != true {
		t.Fatalf("Anthropic probe = %d body=%v", wAnt.Code, antOut)
	}
	if !strings.Contains(antOut["curl_command"].(string), "x-api-key") {
		t.Fatalf("expected x-api-key in curl_command, got %v", antOut["curl_command"])
	}

	// 3. Video Ark 720p async task submit + automatic poll until terminal video_url
	wVid, vidOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":    "doubao-seedance-2-5-260628",
		"scenario": "video_720p",
	})
	if wVid.Code != http.StatusOK || vidOut["success"] != true {
		t.Fatalf("Video probe = %d body=%v", wVid.Code, vidOut)
	}
	reqData := vidOut["request_data"].(map[string]any)
	if reqData["resolution"] != "720p" {
		t.Fatalf("expected video resolution 720p, got %v", reqData)
	}
	vidResp := vidOut["response_data"].(map[string]any)
	if vidResp["status"] != "succeeded" || vidResp["content"].(map[string]any)["video_url"] != "https://example.com/cat.mp4" {
		t.Fatalf("expected polled terminal video_url response, got %v", vidResp)
	}
	vidSteps := vidOut["trace_steps"].([]any)
	if len(vidSteps) != 6 {
		t.Fatalf("expected 6 trace_steps including task_poll, got %d: %v", len(vidSteps), vidSteps)
	}
	pollStep := vidSteps[5].(map[string]any)
	if pollStep["stage"] != "task_poll" || pollStep["status"] != "pass" || !strings.Contains(pollStep["detail"].(string), "cgt-20261211-abc") {
		t.Fatalf("unexpected task_poll step: %v", pollStep)
	}

	// 4. Deep-merge custom_body preserves default messages
	wMerge, mergeOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":       "gpt-4o",
		"custom_body": map[string]any{"temperature": 0.25},
	})
	if wMerge.Code != http.StatusOK || mergeOut["success"] != true {
		t.Fatalf("CustomBody merge probe = %d body=%v", wMerge.Code, mergeOut)
	}
	mergeReq := mergeOut["request_data"].(map[string]any)
	if mergeReq["messages"] == nil || mergeReq["temperature"] != 0.25 {
		t.Fatalf("expected deep-merged messages + temperature=0.25, got %v", mergeReq)
	}

	// 5. Upstream 401 returns _upstream_status for frontend diagnostics
	w401, out401 := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":       "gpt-4o",
		"custom_body": map[string]any{"trigger_401": true},
	})
	if w401.Code != http.StatusOK || out401["success"] != false {
		t.Fatalf("401 probe = %d body=%v", w401.Code, out401)
	}
	errResp := out401["response_data"].(map[string]any)
	if int(errResp["_upstream_status"].(float64)) != 401 {
		t.Fatalf("expected _upstream_status=401, got %v", errResp)
	}
}

func TestChannelBillingSimulatorMultiModelAndUserContext(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "simadmin@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "simadmin@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "simadmin@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	wR1, r1Out := f.do(t, http.MethodPost, "/api/v1/billing-rules", adminTok, map[string]any{
		"name":            "sim-chat-rule",
		"billing_type":    "tokens",
		"pricing_type":    "standard",
		"prompt_rate":     2.0,
		"completion_rate": 8.0,
		"is_active":       1,
	})
	if wR1.Code != http.StatusCreated && wR1.Code != http.StatusOK {
		t.Fatalf("create chat billing rule = %d body=%v", wR1.Code, r1Out)
	}
	chatRuleID := uint64(r1Out["id"].(float64))

	wR2, r2Out := f.do(t, http.MethodPost, "/api/v1/billing-rules", adminTok, map[string]any{
		"name":         "sim-video-rule",
		"billing_type": "requests",
		"pricing_type": "standard",
		"fixed_rate":   0.5,
		"is_active":    1,
	})
	if wR2.Code != http.StatusCreated && wR2.Code != http.StatusOK {
		t.Fatalf("create video billing rule = %d body=%v", wR2.Code, r2Out)
	}
	videoRuleID := uint64(r2Out["id"].(float64))

	f.do(t, http.MethodPost, "/api/v1/models", adminTok, map[string]any{
		"model_id":        "sim-chat-model",
		"name":            "Sim Chat",
		"billing_rule_id": chatRuleID,
		"pre_deduction":   0.01,
		"is_listed":       1,
		"is_active":       1,
	})
	f.do(t, http.MethodPost, "/api/v1/models", adminTok, map[string]any{
		"model_id":        "sim-video-model",
		"name":            "Sim Video",
		"billing_rule_id": videoRuleID,
		"pre_deduction":   0.2,
		"type_id":         4,
		"is_listed":       1,
		"is_active":       1,
	})

	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "sim-multi-model-ch",
		"provider_type": "openai",
		"base_url":      "https://api.openai.com/v1",
		"api_key":       "sk-sim-1",
		"models":        []string{"sim-chat-model", "sim-video-model"},
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create channel = %d body=%v", wCh.Code, chOut)
	}
	chID := strconv.FormatUint(uint64(chOut["data"].(map[string]any)["id"].(float64)), 10)

	// Simulate model A (chat)
	wSimA, simA := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/simulate-billing", adminTok, map[string]any{
		"model":             "sim-chat-model",
		"mock_user_balance": 10.0,
		"usage":             map[string]any{"prompt_tokens": 100000, "completion_tokens": 50000},
	})
	if wSimA.Code != http.StatusOK || simA["success"] != true {
		t.Fatalf("simulate model A = %d body=%v", wSimA.Code, simA)
	}
	if simA["routing"].(map[string]any)["requested_model"] != "sim-chat-model" {
		t.Fatalf("unexpected model A routing: %v", simA["routing"])
	}
	if simA["billing_rule"].(map[string]any)["rule_name"] != "sim-chat-rule" {
		t.Fatalf("unexpected model A rule: %v", simA["billing_rule"])
	}

	// Switch to model B (video) with 6s duration and loss-making upstream rate 1.5x
	wSimB, simB := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/simulate-billing", adminTok, map[string]any{
		"model":                "sim-video-model",
		"custom_upstream_rate": 1.5,
		"mock_user_balance":    0.5,
		"features":             map[string]any{"duration_seconds": 6.0, "has_video": true, "resolution": "720p"},
	})
	if wSimB.Code != http.StatusOK || simB["success"] != true {
		t.Fatalf("simulate model B = %d body=%v", wSimB.Code, simB)
	}
	if simB["routing"].(map[string]any)["requested_model"] != "sim-video-model" {
		t.Fatalf("unexpected model B routing: %v", simB["routing"])
	}
	if simB["billing_rule"].(map[string]any)["rule_name"] != "sim-video-rule" {
		t.Fatalf("unexpected model B rule: %v", simB["billing_rule"])
	}
	preB := simB["settlement"].(map[string]any)["pre_deducted"].(float64)
	if preB < 1.19 || preB > 1.21 {
		t.Fatalf("expected video 6s * 0.2 = 1.20 pre_deducted, got %v", preB)
	}
	marginB := simB["cost_and_margin"].(map[string]any)
	if marginB["is_loss_making"] != true || strings.TrimSpace(marginB["warning_message"].(string)) == "" {
		t.Fatalf("expected loss-making margin warning, got %v", marginB)
	}
	if strings.TrimSpace(simB["warning"].(string)) == "" {
		t.Fatalf("expected low-balance warning, got empty")
	}
}
