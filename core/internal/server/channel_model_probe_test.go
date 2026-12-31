package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/laiai/laiai-next/core/internal/task"
	"github.com/shopspring/decimal"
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
	if steps, _ := sseOut["trace_steps"].([]any); len(steps) != 6 || steps[5].(map[string]any)["stage"] != "billing_log" {
		t.Fatalf("expected 6 trace_steps ending with billing_log, got %v", steps)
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
	if len(vidSteps) != 7 {
		t.Fatalf("expected 7 trace_steps including task_poll and billing_log, got %d: %v", len(vidSteps), vidSteps)
	}
	pollStep := vidSteps[5].(map[string]any)
	if pollStep["stage"] != "task_poll" || pollStep["status"] != "pass" || !strings.Contains(pollStep["detail"].(string), "cgt-20261211-abc") {
		t.Fatalf("unexpected task_poll step: %v", pollStep)
	}
	if vidSteps[6].(map[string]any)["stage"] != "billing_log" {
		t.Fatalf("expected billing_log final step, got %v", vidSteps[6])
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

func TestChannelProbeAsyncAudioImageAndUsageLogBilling(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)

	// Verify unbounded probe client constructor does not inherit the 20s discovery cap.
	if cl := f.srv.upstreamHTTPClientWithTimeout(0); cl.Timeout != 0 {
		t.Fatalf("upstreamHTTPClientWithTimeout(0).Timeout = %v, want 0", cl.Timeout)
	}

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "probebill@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "probebill@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "probebill@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	prevInit, prevRetry := probePollInitialDelay, probePollRetryDelay
	probePollInitialDelay, probePollRetryDelay = 1*time.Millisecond, 1*time.Millisecond
	t.Cleanup(func() {
		probePollInitialDelay, probePollRetryDelay = prevInit, prevRetry
	})

	audioRule := pricing.BillingRule{
		PID:          "probe-audio-dur",
		Name:         "probe-audio-dur",
		BillingType:  pricing.BillingTypeDuration,
		BillingRule:  pricing.BillingTypeDuration,
		DurationRate: decimal.NewFromFloat(0.05),
		IsActive:     1,
	}
	imageRule := pricing.BillingRule{
		PID:         "probe-image-req",
		Name:        "probe-image-req",
		BillingType: pricing.BillingTypeRequests,
		BillingRule: pricing.BillingTypeRequests,
		FixedRate:   decimal.NewFromFloat(0.08),
		IsActive:    1,
	}
	chatRule := pricing.BillingRule{
		PID:            "probe-chat-tok",
		Name:           "probe-chat-tok",
		BillingType:    pricing.BillingTypeTokens,
		BillingRule:    pricing.BillingTypeTokens,
		PromptRate:     decimal.NewFromFloat(2.0),
		CompletionRate: decimal.NewFromFloat(6.0),
		IsActive:       1,
	}
	for _, r := range []*pricing.BillingRule{&audioRule, &imageRule, &chatRule} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("create billing rule %s: %v", r.PID, err)
		}
	}

	audioFwd := forward.ForwardRule{
		EID:        "probe-audio-async",
		Name:       "Async Audio Service",
		RuleType:   "aliyun",
		Category:   "音频",
		ConfigJSON: `{"target_type":"dashscope","path_rewrite":{"old":"/v1/audio/speech","new":"/api/v1/services/aigc/audio-generation/generation"},"poll_path":"/api/v1/tasks/${task_id}","auth_type":"bearer"}`,
		IsActive:   1,
	}
	imgFwd := forward.ForwardRule{
		EID:        "probe-img-async",
		Name:       "Async Image Service",
		RuleType:   "aliyun",
		Category:   "图片",
		ConfigJSON: `{"target_type":"dashscope_image","path_rewrite":{"old":"/v1/images/generations","new":"/api/v1/services/aigc/multimodal-generation/generation"},"poll_path":"/api/v1/tasks/${task_id}","auth_type":"bearer"}`,
		IsActive:   1,
	}
	for _, fr := range []*forward.ForwardRule{&audioFwd, &imgFwd} {
		if err := db.Create(fr).Error; err != nil {
			t.Fatalf("create forward rule %s: %v", fr.EID, err)
		}
	}

	bindings := []pricing.ModelRuleBinding{
		{Model: "probe-audio-m", DisplayName: "probe-audio-m", TypeID: 4, BillingRuleID: audioRule.ID, ForwardRuleIDs: `[` + strconv.FormatUint(audioFwd.ID, 10) + `]`, IsListed: 1, IsActive: 1},
		{Model: "probe-img-m", DisplayName: "probe-img-m", TypeID: 3, BillingRuleID: imageRule.ID, ForwardRuleIDs: `[` + strconv.FormatUint(imgFwd.ID, 10) + `]`, IsListed: 1, IsActive: 1},
		{Model: "probe-chat-m", DisplayName: "probe-chat-m", TypeID: 1, BillingRuleID: chatRule.ID, IsListed: 1, IsActive: 1},
	}
	for _, b := range bindings {
		if err := db.Create(&b).Error; err != nil {
			t.Fatalf("create binding %s: %v", b.Model, err)
		}
	}

	var audioPollHits, imgPollHits atomic.Int32
	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/services/aigc/audio-generation/generation":
			if r.Header.Get("X-DashScope-Async") != "enable" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"missing X-DashScope-Async"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output":{"task_id":"aud-task-101","task_status":"PENDING"}}`))
		case "/api/v1/tasks/aud-task-101":
			if r.Header.Get("X-DashScope-Async") != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unexpected X-DashScope-Async on GET poll"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if audioPollHits.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"output":{"task_id":"aud-task-101","task_status":"RUNNING"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"output":{"task_id":"aud-task-101","task_status":"SUCCEEDED","audio_url":"https://example.com/out.mp3","duration":12}}`))
		case "/api/v1/services/aigc/multimodal-generation/generation":
			if r.Header.Get("X-DashScope-Async") != "enable" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"output":{"task_id":"img-task-202","task_status":"PENDING"}}`))
		case "/api/v1/tasks/img-task-202":
			if r.Header.Get("X-DashScope-Async") != "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if imgPollHits.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"output":{"task_id":"img-task-202","task_status":"PROCESSING"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"output":{"task_id":"img-task-202","task_status":"SUCCEEDED","results":[{"url":"https://example.com/out.png"}]}}`))
		case "/v1/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["trigger_401"] == true {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"message":"invalid key"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-probe-1","choices":[{"message":{"role":"assistant","content":"pong"}}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockUp.Close()
	f.srv.upstreamHTTP = mockUp.Client()

	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "probe-billing-ch",
		"provider_type": "openai",
		"base_url":      mockUp.URL,
		"api_key":       "sk-probe-bill",
		"models":        []string{"probe-audio-m", "probe-img-m", "probe-chat-m"},
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create channel = %d body=%v", wCh.Code, chOut)
	}
	chID := strconv.FormatUint(uint64(chOut["data"].(map[string]any)["id"].(float64)), 10)

	// 1. Async audio probe waits for SUCCEEDED, charges duration (12 * 0.05 = 0.60), and logs invocation.
	wAud, audOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":           "probe-audio-m",
		"forward_rule_id": audioFwd.ID,
	})
	if wAud.Code != http.StatusOK || audOut["success"] != true {
		t.Fatalf("async audio probe = %d body=%v", wAud.Code, audOut)
	}
	if audOut["cost_usd"] != "0.600000" {
		t.Fatalf("audio probe cost_usd = %v, want 0.600000", audOut["cost_usd"])
	}
	audLogID, _ := audOut["log_id"].(string)
	if !strings.HasPrefix(audLogID, "tsk_probe_") {
		t.Fatalf("audio log_id = %q, want tsk_probe_*", audLogID)
	}

	// 2. Async image probe waits for SUCCEEDED, charges per-request (0.08), and logs invocation.
	wImg, imgOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":           "probe-img-m",
		"forward_rule_id": imgFwd.ID,
	})
	if wImg.Code != http.StatusOK || imgOut["success"] != true {
		t.Fatalf("async image probe = %d body=%v", wImg.Code, imgOut)
	}
	if imgOut["cost_usd"] != "0.080000" {
		t.Fatalf("image probe cost_usd = %v, want 0.080000", imgOut["cost_usd"])
	}
	imgLogID, _ := imgOut["log_id"].(string)

	// 3. Chat probe with token usage charges 0.005000 and writes invocation log.
	wChat, chatOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model": "probe-chat-m",
	})
	if wChat.Code != http.StatusOK || chatOut["success"] != true {
		t.Fatalf("chat probe = %d body=%v", wChat.Code, chatOut)
	}
	if chatOut["cost_usd"] != "0.005000" {
		t.Fatalf("chat probe cost_usd = %v, want 0.005000", chatOut["cost_usd"])
	}
	chatLogID, _ := chatOut["log_id"].(string)

	// 4. Failed 401 probe records upstream_error invocation with 0 cost.
	wErr, errOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":       "probe-chat-m",
		"custom_body": map[string]any{"trigger_401": true},
	})
	if wErr.Code != http.StatusOK || errOut["success"] != false {
		t.Fatalf("401 probe = %d body=%v", wErr.Code, errOut)
	}
	errLogID, _ := errOut["log_id"].(string)
	if errOut["cost_usd"] != "0.000000" {
		t.Fatalf("failed probe cost_usd = %v, want 0.000000", errOut["cost_usd"])
	}

	var invs []invocation.Invocation
	if err := db.Where("request_id IN ?", []string{audLogID, imgLogID, chatLogID, errLogID}).Find(&invs).Error; err != nil {
		t.Fatalf("query probe invocations: %v", err)
	}
	if len(invs) != 4 {
		t.Fatalf("expected 4 invocation rows, got %d", len(invs))
	}
	byReq := make(map[string]invocation.Invocation, len(invs))
	for _, inv := range invs {
		byReq[inv.RequestID] = inv
	}
	if byReq[audLogID].Modality != invocation.ModalityAudioSpeech || byReq[audLogID].UpstreamRequestID != "aud-task-101" || !byReq[audLogID].CostUSD.Equal(decimal.NewFromFloat(0.6)) {
		t.Fatalf("unexpected audio invocation: %+v", byReq[audLogID])
	}
	if byReq[imgLogID].Modality != invocation.ModalityImage || byReq[imgLogID].UpstreamRequestID != "img-task-202" || !byReq[imgLogID].CostUSD.Equal(decimal.NewFromFloat(0.08)) {
		t.Fatalf("unexpected image invocation: %+v", byReq[imgLogID])
	}
	if byReq[chatLogID].PromptTokens != 1000 || byReq[chatLogID].CompletionTokens != 500 || !byReq[chatLogID].CostUSD.Equal(decimal.NewFromFloat(0.005)) {
		t.Fatalf("unexpected chat invocation: %+v", byReq[chatLogID])
	}
	if byReq[errLogID].Status != invocation.StatusUpstreamError || byReq[errLogID].StatusCode != 401 || !byReq[errLogID].CostUSD.IsZero() {
		t.Fatalf("unexpected failed invocation: %+v", byReq[errLogID])
	}

	// Verify /api/v1/logs exposes probe invocations with token_name="模型拨测".
	wLogs, logsOut := f.do(t, http.MethodGet, "/api/v1/logs?log_id="+chatLogID, adminTok, nil)
	if wLogs.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/logs = %d body=%v", wLogs.Code, logsOut)
	}
	rows, _ := logsOut["data"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["token_name"] != "模型拨测" {
		t.Fatalf("unexpected /api/v1/logs row: %v", rows)
	}
}

func TestTranscriptionRuleSuggestion(t *testing.T) {
	bills := []pricing.BillingRule{
		{ID: 1, PID: "78511", BillingType: pricing.BillingTypeRequests, BillingRule: "characters", IsActive: 1},
		{ID: 2, PID: "79321", BillingType: pricing.BillingTypeRequests, BillingRule: "standard", FixedRate: decimal.New(1, -1), IsActive: 1},
	}
	routes := []forward.ForwardRule{{ID: 3, EID: "12887", IsActive: 1, Category: "音频"}}
	server := &Server{}
	for _, tc := range []struct {
		model string
		bill  uint64
	}{
		{"whisper-1", 2}, {"gpt-4o-mini-transcribe", 2}, {"qwen3-asr-flash", 2}, {"tts-1", 1},
	} {
		t.Run(tc.model, func(t *testing.T) {
			_, provider, _, category, _ := v1compat.InferModelProviderAndType("", "", tc.model)
			bID, fID := server.matchRulesForProviderAndType(provider, category, tc.model, "", "", bills, routes)
			if category != "音频" || bID != tc.bill || fID != 3 {
				t.Fatalf("category=%q billing=%d forward=%d", category, bID, fID)
			}
		})
	}
	bID, _ := server.matchRulesForProviderAndType("OpenAI", "音频", "whisper-1", "", "", bills[:1], routes)
	if bID != 0 {
		t.Fatal("a speech rule must not be substituted for a missing per-request price")
	}
	bills[1].FixedRate = decimal.Zero
	bID, _ = server.matchRulesForProviderAndType("OpenAI", "音频", "whisper-1", "", "", bills, routes)
	if bID != 0 {
		t.Fatal("a per-request preset without a price must not be suggested")
	}
}

func TestSeedAudio15MigrationProbeGatewayAndBackfill(t *testing.T) {
	f, db, _, _, apiKey := setupStage2Server(t)
	db.Exec("INSERT OR REPLACE INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')")

	if err := v1compat.EnsurePresetRules(t.Context(), db); err != nil {
		t.Fatalf("EnsurePresetRules: %v", err)
	}
	var r10, r15, rVideo forward.ForwardRule
	if err := db.Where("eid = ?", "15884").First(&r10).Error; err != nil {
		t.Fatalf("find preset 15884: %v", err)
	}
	if err := db.Where("eid = ?", "15885").First(&r15).Error; err != nil {
		t.Fatalf("find preset 15885: %v", err)
	}
	if err := db.Where("eid = ?", "13712").First(&rVideo).Error; err != nil {
		t.Fatalf("find preset 13712: %v", err)
	}
	var br10, br15 pricing.BillingRule
	if err := db.Where("pid = ?", "77403").First(&br10).Error; err != nil {
		t.Fatalf("find preset billing 77403: %v", err)
	}
	if err := db.Where("pid = ?", "77404").First(&br15).Error; err != nil {
		t.Fatalf("find preset billing 77404: %v", err)
	}
	if br15.BillingRule != "volc_audio_gen" || !br15.DurationRate.Equal(decimal.NewFromInt(6)) {
		t.Fatalf("unexpected preset billing 77404: %+v", br15)
	}

	var fwdRules []forward.ForwardRule
	var billRules []pricing.BillingRule
	_ = db.Find(&fwdRules).Error
	_ = db.Find(&billRules).Error
	matched15B, matched15F := f.srv.matchRulesForProviderAndType("字节火山", "音频", "doubao-seed-audio-1-5-261128", "", "", billRules, fwdRules)
	matched10B, matched10F := f.srv.matchRulesForProviderAndType("字节火山", "音频", "seed-audio-1.0", "", "", billRules, fwdRules)
	if matched15B != br15.ID || matched15F != r15.ID {
		t.Fatalf("expected 1.5 match (%d,%d), got (%d,%d)", br15.ID, r15.ID, matched15B, matched15F)
	}
	if matched10B != br10.ID || matched10F != r10.ID {
		t.Fatalf("expected 1.0 match (%d,%d), got (%d,%d)", br10.ID, r10.ID, matched10B, matched10F)
	}

	volcAudioRule := pricing.BillingRule{
		PID:            "volc-audio-15-test",
		Name:           "volc-audio-15-test",
		BillingType:    pricing.BillingTypeDuration,
		BillingRule:    "volc_audio_gen",
		DurationRate:   decimal.NewFromFloat(1.0),
		ExtendedConfig: `{"duration_unit":"minute","price_table":{"text":1.0,"ref_no_video":1.0,"ref_video":6.0,"separate":0.35,"dubbing":4.0}}`,
		IsActive:       1,
	}
	if err := db.Create(&volcAudioRule).Error; err != nil {
		t.Fatalf("create billing rule: %v", err)
	}

	// Seed legacy 15884 and wrong-category 13712 + legacy billing 77403 bindings for 1.5, plus 15884/77403 for 1.0,
	// then verify backfill upgrades ONLY 1.5+ bindings.
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:          "doubao-seed-audio-1-5-261128",
		DisplayName:    "Doubao-Seed-Audio-1.5",
		TypeID:         4,
		BillingRuleID:  volcAudioRule.ID,
		ForwardRuleIDs: "[" + strconv.FormatUint(r10.ID, 10) + "]",
		IsListed:       1,
		IsActive:       1,
	}).Error; err != nil {
		t.Fatalf("seed 1.5 binding: %v", err)
	}
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:          "doubao-seed-audio-1-5-pro",
		DisplayName:    "Doubao-Seed-Audio-1.5-Pro",
		TypeID:         4,
		BillingRuleID:  br10.ID,
		ForwardRuleIDs: "[" + strconv.FormatUint(rVideo.ID, 10) + "]",
		IsListed:       1,
		IsActive:       1,
	}).Error; err != nil {
		t.Fatalf("seed wrong-category 1.5 binding: %v", err)
	}
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:          "seed-audio-1.0",
		DisplayName:    "Seed-Audio-1.0",
		TypeID:         4,
		BillingRuleID:  br10.ID,
		ForwardRuleIDs: "[" + strconv.FormatUint(r10.ID, 10) + "]",
		IsListed:       1,
		IsActive:       1,
	}).Error; err != nil {
		t.Fatalf("seed 1.0 binding: %v", err)
	}
	if err := f.srv.EnsureBillingRulesClassificationBackfill(t.Context()); err != nil {
		t.Fatalf("EnsureBillingRulesClassificationBackfill: %v", err)
	}

	var check15, check15WrongCat, check10 pricing.ModelRuleBinding
	_ = db.Where("model = ?", "doubao-seed-audio-1-5-261128").First(&check15).Error
	_ = db.Where("model = ?", "doubao-seed-audio-1-5-pro").First(&check15WrongCat).Error
	_ = db.Where("model = ?", "seed-audio-1.0").First(&check10).Error
	if ids15 := v1compat.ParseRuleIDList(check15.ForwardRuleIDs); len(ids15) != 1 || ids15[0] != r15.ID || check15.BillingRuleID != volcAudioRule.ID {
		t.Fatalf("expected 1.5 binding upgraded forward=%d & preserve volc_audio_gen billing=%d, got fwds=%v billing=%d", r15.ID, volcAudioRule.ID, ids15, check15.BillingRuleID)
	}
	if idsWrong := v1compat.ParseRuleIDList(check15WrongCat.ForwardRuleIDs); len(idsWrong) != 1 || idsWrong[0] != r15.ID || check15WrongCat.BillingRuleID != br15.ID {
		t.Fatalf("expected 1.5-pro binding upgraded forward=%d billing=%d, got fwds=%v billing=%d", r15.ID, br15.ID, idsWrong, check15WrongCat.BillingRuleID)
	}
	if ids10 := v1compat.ParseRuleIDList(check10.ForwardRuleIDs); len(ids10) != 1 || ids10[0] != r10.ID || check10.BillingRuleID != br10.ID {
		t.Fatalf("expected 1.0 binding to remain on 15884/77403 (%d/%d), got %v/%d", r10.ID, br10.ID, ids10, check10.BillingRuleID)
	}

	var genHits, pollHits atomic.Int32
	var lastGenBody map[string]any
	var lastGenAuth string
	var mockURL string
	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/contents/generations":
			genHits.Add(1)
			lastGenAuth = r.Header.Get("Authorization")
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastGenBody = body
			w.Header().Set("Content-Type", "application/json")
			// Inspect role / format to vary duration_ms deterministically for billing assertions.
			durMs := 30000 // 0.5 min default (text=1.0 -> $0.50)
			if dc, ok := body["dubbing_config"].(map[string]any); ok && dc != nil {
				durMs = 15000 // 0.25 min (dubbing=4.0 -> $1.00)
			} else if content, ok := body["content"].([]any); ok {
				for _, item := range content {
					if m, ok := item.(map[string]any); ok && m["role"] == "reference_video" {
						durMs = 20000 // 1/3 min (ref_video=6.0 -> $2.00)
						break
					}
				}
			}
			_, _ = w.Write([]byte(`{"id":"cg-20261214-001","model":"doubao-seed-audio-1-5-261128","content":{"audios":[{"url":"` + mockURL + `/dl/out.opus"}]},"output_format":"` + cmpStr(body["output_format"], "wav") + `","usage":{"duration_ms":` + strconv.Itoa(durMs) + `,"final_duration_ms":` + strconv.Itoa(durMs-100) + `}}`))
		case "/dl/out.opus":
			w.Header().Set("Content-Type", "audio/ogg")
			_, _ = w.Write(fixtureOpus())
		default:
			pollHits.Add(1)
			http.NotFound(w, r)
		}
	}))
	defer mockUp.Close()
	mockURL = mockUp.URL
	f.srv.upstreamHTTP = mockUp.Client()

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "audio15@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "audio15@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "audio15@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":                "ark-audio-15-ch",
		"provider_type":       "openai",
		"base_url":            mockUp.URL,
		"api_key":             "sk-ark-audio-15",
		"models":              []string{"doubao-seed-audio-1-5-261128"},
		"model_forward_rules": map[string]uint64{"doubao-seed-audio-1-5-261128": r15.ID},
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create channel = %d body=%v", wCh.Code, chOut)
	}
	chID := strconv.FormatUint(uint64(chOut["data"].(map[string]any)["id"].(float64)), 10)
	f.srv.relay.InvalidateCache(relay.KindChannel, "")

	// 1. Channel probe on 1.5 hits POST /api/v3/contents/generations synchronously (no GET poll) and bills text rate (0.5 min * 1.0 = $0.50).
	wProbe, probeOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model": "doubao-seed-audio-1-5-261128",
	})
	if wProbe.Code != http.StatusOK || probeOut["success"] != true {
		t.Fatalf("audio 1.5 probe = %d body=%v", wProbe.Code, probeOut)
	}
	if pollHits.Load() != 0 {
		t.Fatalf("expected 0 async poll requests for synchronous cg- response, got %d", pollHits.Load())
	}
	if lastGenAuth != "Bearer sk-ark-audio-15" {
		t.Fatalf("expected Bearer auth header for 1.5, got %q", lastGenAuth)
	}
	if lastGenBody["output_format"] != "wav" || lastGenBody["content"] == nil {
		t.Fatalf("expected 1.5 content[] + output_format=wav payload, got %v", lastGenBody)
	}
	if probeOut["cost_usd"] != "0.500000" {
		t.Fatalf("audio 1.5 text probe cost_usd = %v, want 0.500000", probeOut["cost_usd"])
	}
	var probeInv invocation.Invocation
	if err := db.Where("request_id = ?", probeOut["log_id"]).First(&probeInv).Error; err != nil {
		t.Fatalf("query probe invocation: %v", err)
	}
	if probeInv.UpstreamRequestID != "cg-20261214-001" {
		t.Fatalf("probe invocation upstream_request_id = %q, want cg-20261214-001", probeInv.UpstreamRequestID)
	}

	// 2. Dubbing probe uses custom_body & charges dubbing tier (15000ms = 0.25 min * 4.0 = $1.00).
	wDub, dubOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model": "doubao-seed-audio-1-5-261128",
		"custom_body": map[string]any{
			"content":        []map[string]any{{"type": "video_url", "role": "dubbing_video", "video_url": map[string]any{"url": "https://example.com/in.mp4"}}},
			"dubbing_config": map[string]any{"target_language": "fr"},
		},
	})
	if wDub.Code != http.StatusOK || dubOut["success"] != true {
		t.Fatalf("dubbing probe = %d body=%v", wDub.Code, dubOut)
	}
	if dubOut["cost_usd"] != "1.000000" {
		t.Fatalf("dubbing probe cost_usd = %v, want 1.000000", dubOut["cost_usd"])
	}

	// 3. Gateway native /api/v3/contents/generations relay (TAV2A: reference_video + reference_audio -> 20000ms = $2.00)
	wNat := doAPIKeyReq(t, f, http.MethodPost, "/api/v3/contents/generations", "Authorization", "Bearer "+apiKey, map[string]any{
		"model": "doubao-seed-audio-1-5-261128",
		"content": []map[string]any{
			{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "https://example.com/v.mp4"}},
			{"type": "audio_url", "role": "reference_audio", "audio_url": map[string]any{"url": "https://example.com/a.wav"}},
			{"type": "text", "text": "配音旁白"},
		},
		"output_format": "wav",
	})
	if wNat.Code != http.StatusOK || !strings.Contains(wNat.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("native /api/v3/contents/generations = %d ct=%q body=%s", wNat.Code, wNat.Header().Get("Content-Type"), wNat.Body.String())
	}
	var natResp map[string]any
	if err := json.Unmarshal(wNat.Body.Bytes(), &natResp); err != nil || natResp["id"] != "cg-20261214-001" {
		t.Fatalf("unexpected native JSON body: %s (err=%v)", wNat.Body.String(), err)
	}
	natReqID := wNat.Header().Get("X-Request-Id")

	// 4. Gateway OpenAI /v1/audio/speech relay translates opus->ogg_opus, sample_rate->48000, speed=1.0->speech_rate=0 and streams binary audio!
	wOAI := doAPIKeyReq(t, f, http.MethodPost, "/v1/audio/speech", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":           "doubao-seed-audio-1-5-261128",
		"input":           "你好，欢迎使用 1.5 模型",
		"response_format": "opus",
		"speed":           1.0,
	})
	if wOAI.Code != http.StatusOK || wOAI.Body.String() != string(fixtureOpus()) {
		t.Fatalf("OpenAI /v1/audio/speech = %d ct=%q body=%q", wOAI.Code, wOAI.Header().Get("Content-Type"), wOAI.Body.String())
	}
	if lastGenBody["output_format"] != "ogg_opus" {
		t.Fatalf("expected translated output_format=ogg_opus, got %v", lastGenBody["output_format"])
	}
	ac, _ := lastGenBody["audio_config"].(map[string]any)
	if int(ac["sample_rate"].(float64)) != 48000 || int(ac["speech_rate"].(float64)) != 0 {
		t.Fatalf("expected sample_rate=48000 speech_rate=0, got %v", ac)
	}
	oaiReqID := wOAI.Header().Get("X-Request-Id")

	// Flush async recorder and verify exact settled costs in invocations.
	f.srv.relay.Rec.Close()
	var natInv, oaiInv invocation.Invocation
	if err := db.Where("request_id = ?", natReqID).First(&natInv).Error; err != nil {
		t.Fatalf("query native invocation: %v", err)
	}
	if !natInv.CostUSD.Equal(decimal.NewFromFloat(2.0)) {
		t.Fatalf("native ref_video settled cost_usd = %s, want 2.0", natInv.CostUSD)
	}
	if err := db.Where("request_id = ?", oaiReqID).First(&oaiInv).Error; err != nil {
		t.Fatalf("query openai invocation: %v", err)
	}
	if !oaiInv.CostUSD.Equal(decimal.NewFromFloat(0.5)) {
		t.Fatalf("openai text settled cost_usd = %s, want 0.5", oaiInv.CostUSD)
	}

	// Verify whole-second ceiling rounding on usage.duration_ms (e.g. 15100ms -> 16s).
	durMsSample := decimal.Zero
	if _, _, _, durPtr, uErr := relay.ParseVolcArkAudio15Response([]byte(`{"id":"cg-round","usage":{"duration_ms":15100}}`)); uErr != "" || durPtr == nil {
		t.Fatalf("expected non-nil duration from duration_ms=15100, got dur=%v err=%q", durPtr, uErr)
	} else {
		durMsSample = *durPtr
	}
	if !durMsSample.Equal(decimal.NewFromInt(16)) {
		t.Fatalf("expected duration_ms=15100 rounded up to 16s, got %s", durMsSample)
	}
}

func cmpStr(v any, fallback string) string {
	if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	return fallback
}

func TestEnableLogContentRecordsOnProbeAndRelayAndDetailPermissions(t *testing.T) {
	f, db, _, sessionToken, apiKey := setupStage2Server(t)
	db.Exec("INSERT OR REPLACE INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')")

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "logctx@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "logctx@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "logctx@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	bRule := pricing.BillingRule{
		PID:            "bill-logctx-chat",
		Name:           "Log Context Chat",
		BillingType:    pricing.BillingTypeTokens,
		BillingRule:    "standard",
		PromptRate:     decimal.NewFromInt(1),
		CompletionRate: decimal.NewFromInt(2),
		IsActive:       1,
	}
	if err := db.Create(&bRule).Error; err != nil {
		t.Fatalf("create billing rule: %v", err)
	}
	const modelID = "kimi-k3-ctx-test"
	binding := pricing.ModelRuleBinding{
		Model:            modelID,
		DisplayName:      modelID,
		Mid:              "m-ctx-1",
		UID:              9910,
		BillingRuleID:    bRule.ID,
		EnableLogContent: 0,
		IsListed:         1,
		IsActive:         1,
		SiteDiscount:     decimal.NewFromInt(1),
		GlobalDiscount:   decimal.NewFromInt(1),
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatalf("create binding: %v", err)
	}

	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"cmpl-s1\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"think\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"cmpl-s1\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"stream-hello\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":4,\"total_tokens\":14}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-1","object":"chat.completion","model":"` + modelID + `","choices":[{"index":0,"message":{"role":"assistant","content":"sync-hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":6,"total_tokens":18}}`))
	}))
	defer mockUp.Close()
	f.srv.upstreamHTTP = mockUp.Client()

	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "logctx-ch",
		"provider_type": "openai",
		"base_url":      mockUp.URL + "/v1",
		"api_key":       "sk-logctx",
		"models":        []string{modelID},
		"status":        1,
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create channel = %d body=%v", wCh.Code, chOut)
	}
	chID := strconv.FormatUint(uint64(chOut["data"].(map[string]any)["id"].(float64)), 10)
	f.srv.relay.InvalidateCache(relay.KindChannel, "")

	// 1. enable_log_content=0: probe and relay store NO content.
	wProbeOff, probeOffOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model": modelID,
	})
	if wProbeOff.Code != http.StatusOK || probeOffOut["success"] != true {
		t.Fatalf("probe(off) = %d body=%v", wProbeOff.Code, probeOffOut)
	}
	probeOffID := strconv.FormatUint(uint64(probeOffOut["invocation_id"].(float64)), 10)
	wDetOff, detOffOut := f.do(t, http.MethodGet, "/api/v1/logs/"+probeOffID+"/detail", adminTok, nil)
	if wDetOff.Code != http.StatusOK {
		t.Fatalf("detail(off) = %d body=%v", wDetOff.Code, detOffOut)
	}
	for _, k := range []string{"request_content", "upstream_req_content"} {
		if v, exists := detOffOut[k]; exists && v != "" {
			t.Fatalf("expected %s empty when enable_log_content=0, got %v", k, v)
		}
	}
	if respOff, _ := detOffOut["response_content"].(string); !strings.Contains(respOff, `"usage"`) || strings.Contains(respOff, "sync-hello") {
		t.Fatalf("expected usage-only response_content when enable_log_content=0, got %q", respOff)
	}
	if billOff, _ := detOffOut["billing_detail"].(string); !strings.Contains(billOff, "计算过程:") {
		t.Fatalf("expected billing_detail formula when enable_log_content=0, got %q", billOff)
	}

	// 2. Toggle enable_log_content=1 + global_discount=0.68 and invalidate relay billing rule cache.
	db.Exec("INSERT OR REPLACE INTO ext_settings (name, value) VALUES ('currency_display_enabled', 'true')")
	if err := db.Model(&pricing.ModelRuleBinding{}).Where("model = ?", modelID).Updates(map[string]any{
		"enable_log_content":      1,
		"global_discount_enabled": 1,
		"global_discount":         decimal.RequireFromString("0.68"),
	}).Error; err != nil {
		t.Fatalf("enable_log_content update: %v", err)
	}
	f.srv.relay.InvalidateCache(relay.KindBillingRule, modelID)

	b64 := strings.Repeat("A", 140)
	wProbeOn, probeOnOut := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model": modelID,
		"custom_body": map[string]any{
			"messages": []map[string]any{
				{"role": "user", "content": "data:image/png;base64," + b64},
			},
		},
	})
	if wProbeOn.Code != http.StatusOK || probeOnOut["success"] != true {
		t.Fatalf("probe(on) = %d body=%v", wProbeOn.Code, probeOnOut)
	}
	probeOnID := strconv.FormatUint(uint64(probeOnOut["invocation_id"].(float64)), 10)
	wDetOn, detOnOut := f.do(t, http.MethodGet, "/api/v1/logs/"+probeOnID+"/detail", adminTok, nil)
	if wDetOn.Code != http.StatusOK {
		t.Fatalf("detail(probe on) = %d body=%v", wDetOn.Code, detOnOut)
	}
	reqCtxStr, _ := detOnOut["request_content"].(string)
	if !strings.Contains(reqCtxStr, "base64数据") || strings.Contains(reqCtxStr, b64[:30]) {
		t.Fatalf("expected base64 masked in probe request_content, got %q", reqCtxStr)
	}
	if respCtxStr, _ := detOnOut["response_content"].(string); !strings.Contains(respCtxStr, "sync-hello") {
		t.Fatalf("expected sync-hello in probe response_content, got %q", respCtxStr)
	}
	if upCtxStr, _ := detOnOut["upstream_req_content"].(string); !strings.Contains(upCtxStr, modelID) {
		t.Fatalf("expected model in probe upstream_req_content, got %q", upCtxStr)
	}
	if billStr, _ := detOnOut["billing_detail"].(string); billStr == "" {
		t.Fatalf("expected non-empty billing_detail in probe detail, got %v", detOnOut)
	}

	// 3. Formal relay non-stream & stream calls (tenant owner + admin).
	wSync := doAPIKeyReq(t, f, http.MethodPost, "/v1/chat/completions", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":    modelID,
		"messages": []map[string]any{{"role": "user", "content": "relay-sync-msg"}},
	})
	if wSync.Code != http.StatusOK {
		t.Fatalf("relay sync = %d body=%s", wSync.Code, wSync.Body.String())
	}
	syncReqID := wSync.Header().Get("X-Request-Id")

	wStream := doAPIKeyReq(t, f, http.MethodPost, "/v1/chat/completions", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":    modelID,
		"stream":   true,
		"messages": []map[string]any{{"role": "user", "content": "relay-stream-msg"}},
	})
	if wStream.Code != http.StatusOK {
		t.Fatalf("relay stream = %d body=%s", wStream.Code, wStream.Body.String())
	}
	streamReqID := wStream.Header().Get("X-Request-Id")

	// Flush async recorder so invocations & invocation_contents are committed.
	f.srv.relay.Rec.Close()

	var syncInv, streamInv invocation.Invocation
	if err := db.Where("request_id = ?", syncReqID).First(&syncInv).Error; err != nil {
		t.Fatalf("query sync inv: %v", err)
	}
	if err := db.Where("request_id = ?", streamReqID).First(&streamInv).Error; err != nil {
		t.Fatalf("query stream inv: %v", err)
	}

	for _, inv := range []invocation.Invocation{syncInv, streamInv} {
		for _, field := range []string{inv.RequestContent, inv.ResponseContent, inv.UpstreamReqContent} {
			if !strings.HasPrefix(field, "enc:v1:") || strings.Contains(field, "relay-") || strings.Contains(field, "-hello") {
				t.Fatal("opt-in diagnostic content persisted without envelope encryption")
			}
		}
	}
	// List endpoint must stay slim (no content fields).
	wList, listOut := f.do(t, http.MethodGet, "/api/v1/logs?log_id="+syncReqID, adminTok, nil)
	if wList.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/logs = %d body=%v", wList.Code, listOut)
	}
	listRows, _ := listOut["data"].([]any)
	if len(listRows) != 1 {
		t.Fatalf("expected 1 list row, got %v", listRows)
	}
	for _, k := range []string{"request_content", "response_content", "upstream_req_content"} {
		if _, exists := listRows[0].(map[string]any)[k]; exists {
			t.Fatalf("list endpoint must not expose %s", k)
		}
	}

	// Admin detail sees request_content, response_content (aggregated SSE), upstream_req_content.
	_, admSyncDet := f.do(t, http.MethodGet, "/api/v1/logs/"+strconv.FormatUint(syncInv.ID, 10)+"/detail", adminTok, nil)
	if !strings.Contains(admSyncDet["request_content"].(string), "relay-sync-msg") ||
		!strings.Contains(admSyncDet["response_content"].(string), "sync-hello") ||
		!strings.Contains(admSyncDet["upstream_req_content"].(string), "relay-sync-msg") {
		t.Fatalf("unexpected admin sync detail: %+v", admSyncDet)
	}
	syncBill, _ := admSyncDet["billing_detail"].(string)
	if !strings.Contains(syncBill, "计算过程: Token 计费 ->") ||
		!strings.Contains(syncBill, "0.68倍率(全站折扣)") ||
		!strings.Contains(syncBill, "[预扣结算] 已预扣 ") ||
		!strings.Contains(syncBill, "实际消费 ") {
		t.Fatalf("unexpected formal relay billing_detail: %q", syncBill)
	}
	_, admStreamDet := f.do(t, http.MethodGet, "/api/v1/logs/"+strconv.FormatUint(streamInv.ID, 10)+"/detail", adminTok, nil)
	if !strings.Contains(admStreamDet["request_content"].(string), "relay-stream-msg") ||
		!strings.Contains(admStreamDet["response_content"].(string), "stream-hello") ||
		!strings.Contains(admStreamDet["response_content"].(string), "think") ||
		!strings.Contains(admStreamDet["upstream_req_content"].(string), "relay-stream-msg") {
		t.Fatalf("unexpected admin stream detail: %+v", admStreamDet)
	}

	// Tenant owner (non-superadmin) sees request_content and usage-only response_content, NOT raw upstream body or upstream_req_content.
	wTenantDet, tenantDet := f.do(t, http.MethodGet, "/api/v1/logs/"+strconv.FormatUint(syncInv.ID, 10)+"/detail", sessionToken, nil)
	if wTenantDet.Code != http.StatusOK {
		t.Fatalf("tenant detail = %d body=%v", wTenantDet.Code, tenantDet)
	}
	if !strings.Contains(tenantDet["request_content"].(string), "relay-sync-msg") ||
		!strings.Contains(tenantDet["response_content"].(string), `"usage"`) ||
		strings.Contains(tenantDet["response_content"].(string), "sync-hello") {
		t.Fatalf("expected tenant request_content and usage-only response_content, got %+v", tenantDet)
	}
	if _, hasUp := tenantDet["upstream_req_content"]; hasUp {
		t.Fatalf("tenant owner must NOT see upstream_req_content: %+v", tenantDet)
	}
	var reads int64
	if err := db.Model(&AuditLog{}).Where("action = ? AND target = ?", "invocation_content_read", strconv.FormatUint(syncInv.ID, 10)).Count(&reads).Error; err != nil || reads != 2 {
		t.Fatalf("expected two audited reads: %d %v", reads, err)
	}
	p := "/api/v1/logs/" + strconv.FormatUint(syncInv.ID, 10) + "/content"
	if w, _ := f.do(t, http.MethodDelete, p, sessionToken, nil); w.Code != http.StatusOK {
		t.Fatalf("content deletion returned %d", w.Code)
	}
	_, after := f.do(t, http.MethodGet, "/api/v1/logs/"+strconv.FormatUint(syncInv.ID, 10)+"/detail", adminTok, nil)
	if after["request_content"] != nil || after["upstream_req_content"] != nil || strings.Contains(fmt.Sprint(after), "sync-hello") || !strings.Contains(fmt.Sprint(after["usage_content"]), "prompt_tokens") {
		t.Fatalf("deletion missed content or removed usage: %v", after)
	}

}

func TestVideoProbe720pAndArkCustomBodyNormalization(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)
	db.Exec("INSERT OR REPLACE INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')")

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "vidprobe@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "vidprobe@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "vidprobe@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	if err := v1compat.EnsurePresetRules(t.Context(), db); err != nil {
		t.Fatalf("EnsurePresetRules: %v", err)
	}
	var videoRule forward.ForwardRule
	if err := db.Where("eid = ?", "13712").First(&videoRule).Error; err != nil {
		t.Fatalf("find preset 13712: %v", err)
	}

	const modelID = "doubao-seedance-2-6-261215"
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:          modelID,
		DisplayName:    modelID,
		Mid:            "m-vid-26",
		UID:            9926,
		TypeID:         2,
		ForwardRuleIDs: "[" + strconv.FormatUint(videoRule.ID, 10) + "]",
		IsListed:       1,
		IsActive:       1,
		SiteDiscount:   decimal.NewFromInt(1),
		GlobalDiscount: decimal.NewFromInt(1),
	}).Error; err != nil {
		t.Fatalf("seed seedance binding: %v", err)
	}

	var lastPath string
	var lastBody map[string]any
	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		lastBody = body
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cgt-test-26","status":"succeeded","content":{"video_url":"https://example.com/v.mp4"}}`))
	}))
	defer mockUp.Close()
	f.srv.upstreamHTTP = mockUp.Client()

	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":                "ark-vid-26-ch",
		"provider_type":       "volcengine",
		"base_url":            mockUp.URL,
		"api_key":             "sk-vid-26",
		"models":              []string{modelID},
		"model_forward_rules": map[string]uint64{modelID: videoRule.ID},
		"status":              1,
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create channel = %d body=%v", wCh.Code, chOut)
	}
	chID := strconv.FormatUint(uint64(chOut["data"].(map[string]any)["id"].(float64)), 10)

	// 1. video_720p without custom_body sends resolution=720p and Ark content[] to /api/v3/contents/generations/tasks.
	w720, out720 := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":    modelID,
		"scenario": "video_720p",
	})
	if w720.Code != http.StatusOK || out720["success"] != true {
		t.Fatalf("video_720p probe = %d body=%v", w720.Code, out720)
	}
	if lastPath != "/api/v3/contents/generations/tasks" {
		t.Fatalf("path = %q, want /api/v3/contents/generations/tasks", lastPath)
	}
	if lastBody["resolution"] != "720p" {
		t.Fatalf("video_720p resolution = %v, want 720p (body=%v)", lastBody["resolution"], lastBody)
	}
	if _, hasPrompt := lastBody["prompt"]; hasPrompt {
		t.Fatalf("Ark video payload must not leak top-level prompt: %v", lastBody)
	}
	if content, ok := lastBody["content"].([]any); !ok || len(content) == 0 {
		t.Fatalf("expected non-empty Ark content[], got %v", lastBody["content"])
	}

	// 2. video_720p with OpenAI-style custom_body maps prompt into content[0].text without leaking top-level prompt.
	wCustom, outCustom := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":    modelID,
		"scenario": "video_720p",
		"custom_body": map[string]any{
			"prompt":   "海浪拍打沙滩",
			"duration": 5,
		},
	})
	if wCustom.Code != http.StatusOK || outCustom["success"] != true {
		t.Fatalf("video_720p custom_body probe = %d body=%v", wCustom.Code, outCustom)
	}
	if lastBody["resolution"] != "720p" {
		t.Fatalf("custom_body video_720p resolution = %v, want 720p", lastBody["resolution"])
	}
	if _, hasPrompt := lastBody["prompt"]; hasPrompt {
		t.Fatalf("Ark video payload must not leak top-level prompt with custom_body: %v", lastBody)
	}
	contentArr, _ := lastBody["content"].([]any)
	if len(contentArr) == 0 {
		t.Fatalf("expected content[0] from custom prompt, got %v", lastBody)
	}
	firstPart, _ := contentArr[0].(map[string]any)
	if firstPart["type"] != "text" || firstPart["text"] != "海浪拍打沙滩" {
		t.Fatalf("expected content[0]={type:text,text:海浪拍打沙滩}, got %v", firstPart)
	}

	// 3. video_720p with blank resolution in custom_body keeps 720p.
	wBlank, outBlank := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":       modelID,
		"scenario":    "video_720p",
		"custom_body": map[string]any{"resolution": ""},
	})
	if wBlank.Code != http.StatusOK || outBlank["success"] != true {
		t.Fatalf("video_720p blank resolution probe = %d body=%v", wBlank.Code, outBlank)
	}
	if lastBody["resolution"] != "720p" {
		t.Fatalf("blank resolution override clobbered scenario: got %v, want 720p", lastBody["resolution"])
	}

	// 4. video_1080p sends resolution=1080p.
	w1080, out1080 := f.do(t, http.MethodPost, "/api/v1/channels/"+chID+"/test", adminTok, map[string]any{
		"model":    modelID,
		"scenario": "video_1080p",
	})
	if w1080.Code != http.StatusOK || out1080["success"] != true {
		t.Fatalf("video_1080p probe = %d body=%v", w1080.Code, out1080)
	}
	if lastBody["resolution"] != "1080p" {
		t.Fatalf("video_1080p resolution = %v, want 1080p", lastBody["resolution"])
	}
}

func TestUsageAlwaysVisibleInLogsAndTaskLogsWhenLogContentDisabled(t *testing.T) {
	f, db, _, sessionToken, apiKey := setupStage2Server(t)
	db.Exec("INSERT OR REPLACE INTO ext_settings (name, value) VALUES ('advanced_custom_allow_private', 'true')")

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "usageonly@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "usageonly@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "usageonly@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	bRule := pricing.BillingRule{
		PID:            "bill-usage-only",
		Name:           "Usage Only Chat",
		BillingType:    pricing.BillingTypeTokens,
		BillingRule:    "standard",
		PromptRate:     decimal.NewFromInt(1),
		CompletionRate: decimal.NewFromInt(2),
		IsActive:       1,
	}
	if err := db.Create(&bRule).Error; err != nil {
		t.Fatalf("create billing rule: %v", err)
	}
	const modelID = "usage-only-test-model"
	binding := pricing.ModelRuleBinding{
		Model:            modelID,
		DisplayName:      modelID,
		Mid:              "m-usage-only-1",
		UID:              9920,
		BillingRuleID:    bRule.ID,
		EnableLogContent: 0,
		IsListed:         1,
		IsActive:         1,
		SiteDiscount:     decimal.NewFromInt(1),
		GlobalDiscount:   decimal.NewFromInt(1),
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatalf("create binding: %v", err)
	}

	largePadding := strings.Repeat("p", 300*1024)
	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"cmpl-s-off\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"stream-secret-" + largePadding + "\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"cmpl-s-off\",\"model\":\"" + modelID + "\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":4,\"total_tokens\":14}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-off","object":"chat.completion","model":"` + modelID + `","choices":[{"index":0,"message":{"role":"assistant","content":"sync-secret"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":6,"total_tokens":18}}`))
	}))
	defer mockUp.Close()
	f.srv.upstreamHTTP = mockUp.Client()

	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "usageonly-ch",
		"provider_type": "openai",
		"base_url":      mockUp.URL + "/v1",
		"api_key":       "sk-usageonly",
		"models":        []string{modelID},
		"status":        1,
	})
	if wCh.Code != http.StatusCreated {
		t.Fatalf("create channel = %d body=%v", wCh.Code, chOut)
	}
	f.srv.relay.InvalidateCache(relay.KindChannel, "")

	wSync := doAPIKeyReq(t, f, http.MethodPost, "/v1/chat/completions", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":    modelID,
		"messages": []map[string]any{{"role": "user", "content": "hidden-sync-prompt"}},
	})
	if wSync.Code != http.StatusOK {
		t.Fatalf("relay sync = %d body=%s", wSync.Code, wSync.Body.String())
	}
	syncReqID := wSync.Header().Get("X-Request-Id")

	wStream := doAPIKeyReq(t, f, http.MethodPost, "/v1/chat/completions", "Authorization", "Bearer "+apiKey, map[string]any{
		"model":    modelID,
		"stream":   true,
		"messages": []map[string]any{{"role": "user", "content": "hidden-stream-prompt"}},
	})
	if wStream.Code != http.StatusOK {
		t.Fatalf("relay stream = %d body=%s", wStream.Code, wStream.Body.String())
	}
	streamReqID := wStream.Header().Get("X-Request-Id")

	f.srv.relay.Rec.Close()

	var syncInv, streamInv invocation.Invocation
	if err := db.Where("request_id = ?", syncReqID).First(&syncInv).Error; err != nil {
		t.Fatalf("query sync inv: %v", err)
	}
	if err := db.Where("request_id = ?", streamReqID).First(&streamInv).Error; err != nil {
		t.Fatalf("query stream inv: %v", err)
	}

	// List endpoint remains slim.
	wList, listOut := f.do(t, http.MethodGet, "/api/v1/logs?log_id="+syncReqID, adminTok, nil)
	if wList.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/logs = %d body=%v", wList.Code, listOut)
	}
	row0 := listOut["data"].([]any)[0].(map[string]any)
	for _, k := range []string{"request_content", "response_content", "upstream_req_content"} {
		if _, exists := row0[k]; exists {
			t.Fatalf("list endpoint must not expose %s", k)
		}
	}

	// Disabling content capture applies at persistence time, including to superadmins.
	for _, tc := range []struct {
		name            string
		inv             invocation.Invocation
		tok, want, deny string
	}{
		{"sync-admin", syncInv, adminTok, `"prompt_tokens":12`, "sync-secret"},
		{"sync-tenant", syncInv, sessionToken, `"completion_tokens":6`, "sync-secret"},
		{"stream-admin", streamInv, adminTok, `"prompt_tokens":10`, "stream-secret"},
		{"stream-tenant", streamInv, sessionToken, `"completion_tokens":4`, "stream-secret"},
	} {
		if tc.inv.RequestContent != "" || tc.inv.UpstreamReqContent != "" || strings.Contains(tc.inv.ResponseContent, tc.deny) || !strings.Contains(tc.inv.ResponseContent, tc.want) {
			t.Fatalf("%s content policy violated in logs", tc.name)
		}
		wDet, detOut := f.do(t, http.MethodGet, "/api/v1/logs/"+strconv.FormatUint(tc.inv.ID, 10)+"/detail", tc.tok, nil)
		if wDet.Code != http.StatusOK {
			t.Fatalf("%s detail = %d body=%v", tc.name, wDet.Code, detOut)
		}
		for _, k := range []string{"request_content", "upstream_req_content"} {
			if v, exists := detOut[k]; exists && v != "" {
				t.Fatalf("%s expected %s empty, got %v", tc.name, k, v)
			}
		}
		respStr, _ := detOut["response_content"].(string)
		if !strings.Contains(respStr, `"usage"`) || !strings.Contains(respStr, tc.want) || strings.Contains(respStr, tc.deny) {
			t.Fatalf("%s expected only usage in response_content", tc.name)
		}
		usageStr, _ := detOut["usage_content"].(string)
		if !strings.Contains(usageStr, `"usage"`) || !strings.Contains(usageStr, tc.want) || strings.Contains(usageStr, tc.deny) {
			t.Fatalf("%s unexpected usage_content: %q", tc.name, usageStr)
		}
	}

	// Historical invocation row with NO invocation_contents row still exposes fallback usage.
	histInv := invocation.Invocation{
		OrgID:            syncInv.OrgID,
		UserID:           syncInv.UserID,
		APIKeyID:         syncInv.APIKeyID,
		RequestID:        "hist-no-content-1",
		Model:            modelID,
		Modality:         invocation.ModalityChat,
		Status:           invocation.StatusSuccess,
		StatusCode:       http.StatusOK,
		PromptTokens:     100,
		CompletionTokens: 25,
		CachedTokens:     40,
		ReasoningTokens:  10,
	}
	if err := db.Create(&histInv).Error; err != nil {
		t.Fatalf("create hist inv: %v", err)
	}
	wHist, histOut := f.do(t, http.MethodGet, "/api/v1/logs/"+strconv.FormatUint(histInv.ID, 10)+"/detail", adminTok, nil)
	if wHist.Code != http.StatusOK {
		t.Fatalf("hist detail = %d body=%v", wHist.Code, histOut)
	}
	histResp, _ := histOut["response_content"].(string)
	for _, needle := range []string{`"usage"`, `"prompt_tokens":100`, `"completion_tokens":25`, `"total_tokens":125`, `"cached_tokens":40`, `"reasoning_tokens":10`} {
		if !strings.Contains(histResp, needle) {
			t.Fatalf("hist detail missing %s in response_content=%q", needle, histResp)
		}
	}

	// Async task rows expose usage in both list and detail (with or without invocation_contents).
	now := time.Now().UTC()
	taskNoContent := task.Task{
		TaskID:       "tsk-no-content-1",
		OrgID:        syncInv.OrgID,
		UserID:       syncInv.UserID,
		APIKeyID:     syncInv.APIKeyID,
		Model:        "seedance-test",
		Modality:     "video",
		Provider:     "volcengine",
		Status:       task.StatusSucceeded,
		ResultURL:    "https://example.com/v1.mp4",
		EstTokens:    500,
		ActualTokens: 320,
		SubmittedAt:  now,
		FinishedAt:   &now,
	}
	taskWithoutUsageContent := task.Task{
		TaskID:       "tsk-partial-content-1",
		OrgID:        syncInv.OrgID,
		UserID:       syncInv.UserID,
		APIKeyID:     syncInv.APIKeyID,
		Model:        "seedance-test",
		Modality:     "video",
		Provider:     "volcengine",
		Status:       task.StatusSucceeded,
		ResultURL:    "https://example.com/v2.mp4",
		EstTokens:    600,
		ActualTokens: 410,
		SubmittedAt:  now,
		FinishedAt:   &now,
	}
	if err := db.Create(&taskNoContent).Error; err != nil {
		t.Fatalf("create taskNoContent: %v", err)
	}
	if err := db.Create(&taskWithoutUsageContent).Error; err != nil {
		t.Fatalf("create taskWithoutUsageContent: %v", err)
	}
	if err := db.Create(&invocation.InvocationContent{
		InvocationID:    999001,
		RequestID:       taskWithoutUsageContent.TaskID,
		ResponseContent: `{"status":"succeeded","task_id":"tsk-partial-content-1","result_url":"https://example.com/v2.mp4"}`,
		CreatedAt:       now,
	}).Error; err != nil {
		t.Fatalf("create task content: %v", err)
	}

	wTaskList, taskListOut := f.do(t, http.MethodGet, "/api/v1/task_logs?task_id=tsk-no-content-1", adminTok, nil)
	if wTaskList.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/task_logs = %d body=%v", wTaskList.Code, taskListOut)
	}
	taskRows := taskListOut["data"].([]any)
	if len(taskRows) != 1 {
		t.Fatalf("expected 1 task row, got %v", taskRows)
	}
	taskListResp, _ := taskRows[0].(map[string]any)["response_content"].(string)
	if !strings.Contains(taskListResp, `"usage"`) || !strings.Contains(taskListResp, `"completion_tokens":320`) {
		t.Fatalf("task list response_content missing usage: %q", taskListResp)
	}

	for _, tc := range []struct {
		id   string
		want string
	}{
		{taskNoContent.TaskID, `"completion_tokens":320`},
		{taskWithoutUsageContent.TaskID, `"completion_tokens":410`},
	} {
		wTaskDet, taskDetOut := f.do(t, http.MethodGet, "/api/v1/task_logs/"+tc.id+"/detail", adminTok, nil)
		if wTaskDet.Code != http.StatusOK {
			t.Fatalf("task detail %s = %d body=%v", tc.id, wTaskDet.Code, taskDetOut)
		}
		detResp, _ := taskDetOut["response_content"].(string)
		if !strings.Contains(detResp, `"usage"`) || !strings.Contains(detResp, tc.want) {
			t.Fatalf("task detail %s missing %s in response_content=%q", tc.id, tc.want, detResp)
		}
	}

	// Non-superadmin task detail returns ONLY usage in response_content (no result_url/extra upstream fields),
	// while superadmin receives full response_content.
	wFullTask, fullTaskOut := f.do(t, http.MethodGet, "/api/v1/task_logs/"+taskWithoutUsageContent.TaskID+"/detail", adminTok, nil)
	if wFullTask.Code != http.StatusOK {
		t.Fatalf("superadmin task detail = %d body=%v", wFullTask.Code, fullTaskOut)
	}
	if s, _ := fullTaskOut["response_content"].(string); !strings.Contains(s, "result_url") || !strings.Contains(s, `"completion_tokens":410`) {
		t.Fatalf("superadmin task detail expected full response_content, got %q", s)
	}
	wUserTask, userTaskOut := f.do(t, http.MethodGet, "/api/v1/task_logs/"+taskWithoutUsageContent.TaskID+"/detail", sessionToken, nil)
	if wUserTask.Code != http.StatusOK {
		t.Fatalf("non-superadmin task detail = %d body=%v", wUserTask.Code, userTaskOut)
	}
	if s, _ := userTaskOut["response_content"].(string); !strings.Contains(s, `"usage"`) || !strings.Contains(s, `"completion_tokens":410`) || strings.Contains(s, "result_url") {
		t.Fatalf("non-superadmin task detail should expose usage only, got %q", s)
	}
}
