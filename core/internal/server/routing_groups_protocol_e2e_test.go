package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/task"
	"github.com/shopspring/decimal"
)

func allowPrivateForE2ETest(t *testing.T, f *gin999) {
	t.Helper()
	prev := relay.ByokAllowPrivateForTest
	relay.ByokAllowPrivateForTest = true
	t.Cleanup(func() { relay.ByokAllowPrivateForTest = prev })
	f.srv.upstreamHTTP = &http.Client{Timeout: 5 * time.Second}
}

func createTestGroup(t *testing.T, f *gin999, body map[string]any) {
	t.Helper()
	w := adminDo(t, f, http.MethodPost, "/api/v1/groups", body, true)
	if w.Code != http.StatusOK && w.Code != http.StatusCreated {
		t.Fatalf("create group %v failed: %d %s", body["name"], w.Code, w.Body.String())
	}
}

func createTestBillingRule(t *testing.T, f *gin999, name string, promptRate, completionRate float64) uint64 {
	t.Helper()
	w := adminDo(t, f, http.MethodPost, "/api/v1/billing-rules", map[string]any{
		"name":            name,
		"billing_type":    "tokens",
		"billing_rule":    "standard",
		"pricing_type":    "standard",
		"prompt_rate":     promptRate,
		"completion_rate": completionRate,
		"is_active":       1,
	}, true)
	if w.Code != http.StatusCreated {
		t.Fatalf("create billing rule %s failed: %d %s", name, w.Code, w.Body.String())
	}
	var out struct {
		Rule struct {
			ID uint64 `json:"id"`
		} `json:"rule"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Rule.ID == 0 {
		t.Fatalf("decode billing rule response: err=%v body=%s", err, w.Body.String())
	}
	return out.Rule.ID
}

func createTestForwardRule(t *testing.T, f *gin999, name, ruleType, category string, cfg map[string]any) (uint64, string) {
	t.Helper()
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal forward config: %v", err)
	}
	w := adminDo(t, f, http.MethodPost, "/api/v1/forward-rules", map[string]any{
		"name":        name,
		"rule_type":   ruleType,
		"category":    category,
		"config_json": string(cfgBytes),
	}, true)
	if w.Code != http.StatusCreated {
		t.Fatalf("create forward rule %s failed: %d %s", name, w.Code, w.Body.String())
	}
	var out struct {
		Rule struct {
			ID  uint64 `json:"id"`
			EID string `json:"eid"`
		} `json:"rule"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Rule.ID == 0 || out.Rule.EID == "" {
		t.Fatalf("decode forward rule response: err=%v body=%s", err, w.Body.String())
	}
	return out.Rule.ID, out.Rule.EID
}

func upsertTestV1Model(t *testing.T, f *gin999, body map[string]any) {
	t.Helper()
	w := adminDo(t, f, http.MethodPost, "/api/v1/models", body, true)
	if w.Code != http.StatusOK {
		t.Fatalf("upsert v1 model %v failed: %d %s", body["model_id"], w.Code, w.Body.String())
	}
}

func createTestV1Channel(t *testing.T, f *gin999, body map[string]any) uint64 {
	t.Helper()
	w := adminDo(t, f, http.MethodPost, "/api/v1/channels", body, true)
	if w.Code != http.StatusCreated {
		t.Fatalf("create v1 channel %v failed: %d %s", body["name"], w.Code, w.Body.String())
	}
	var out struct {
		Data struct {
			ID uint64 `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Data.ID == 0 {
		t.Fatalf("decode channel response: err=%v body=%s", err, w.Body.String())
	}
	return out.Data.ID
}

func issueTestV1Token(t *testing.T, f *gin999, sessionToken, name, groupName string) (uint64, string) {
	t.Helper()
	w, out := f.do(t, http.MethodPost, "/api/v1/tokens", sessionToken, map[string]any{
		"name":       name,
		"group_name": groupName,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("issue v1 token %s failed: %d %v", name, w.Code, out)
	}
	idF, _ := out["id"].(float64)
	keyStr, _ := out["key"].(string)
	if idF == 0 || keyStr == "" {
		t.Fatalf("unexpected token create response: %v", out)
	}
	return uint64(idF), keyStr
}

func TestRoutingGroupsSameModelMultiProtocolAndStrictIsolation(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	allowPrivateForE2ETest(t, f)

	createTestGroup(t, f, map[string]any{
		"name": "volc-cn", "display_name": "火山国内", "ratio": "1", "sort_order": 20, "is_public": 1, "status": 1,
	})
	createTestGroup(t, f, map[string]any{
		"name": "volc-intl", "display_name": "火山国际", "ratio": "1.5", "sort_order": 10, "is_public": 1, "status": 1,
	})

	brID := createTestBillingRule(t, f, "doubao-std-chat", 2.0, 6.0)
	chatCNRuleID, _ := createTestForwardRule(t, f, "Volc CN Chat Rule", "openai", "聊天", map[string]any{
		"target_type":  "openai",
		"auth_type":    "bearer",
		"path_accept":  []string{"/v1/chat/completions"},
		"path_rewrite": map[string]string{"old": "/v1/chat/completions", "new": "/cn/v3/chat/completions"},
	})
	chatIntlRuleID, _ := createTestForwardRule(t, f, "BytePlus Intl Chat Rule", "openai", "聊天", map[string]any{
		"target_type":  "openai",
		"auth_type":    "bearer",
		"path_accept":  []string{"/v1/chat/completions"},
		"path_rewrite": map[string]string{"old": "/v1/chat/completions", "new": "/intl/v3/chat/completions"},
	})

	const modelID = "doubao-seed-2.0"
	upsertTestV1Model(t, f, map[string]any{
		"model_id":         modelID,
		"name":             "Doubao Seed 2.0",
		"billing_rule_id":  brID,
		"forward_rule_ids": []uint64{chatCNRuleID},
		"input_usd_per_1m": "2", "output_usd_per_1m": "6",
		"is_listed": 1, "is_active": 1,
	})

	var cnHits, intlHits atomic.Int64
	var cnPaths, intlPaths []string
	var mu sync.Mutex

	cnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-cn-secret" {
			t.Errorf("cnSrv got wrong auth header: %q", r.Header.Get("Authorization"))
		}
		mu.Lock()
		cnPaths = append(cnPaths, r.URL.Path)
		mu.Unlock()
		cnHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-cn","object":"chat.completion","model":"doubao-seed-2.0","choices":[{"index":0,"message":{"role":"assistant","content":"from-cn"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500}}`))
	}))
	t.Cleanup(cnSrv.Close)

	intlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-intl-secret" {
			t.Errorf("intlSrv got wrong auth header: %q", r.Header.Get("Authorization"))
		}
		mu.Lock()
		intlPaths = append(intlPaths, r.URL.Path)
		mu.Unlock()
		intlHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-intl","object":"chat.completion","model":"doubao-seed-2.0","choices":[{"index":0,"message":{"role":"assistant","content":"from-intl"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500}}`))
	}))
	t.Cleanup(intlSrv.Close)

	cnChID := createTestV1Channel(t, f, map[string]any{
		"name":                    "volc-cn-ch",
		"provider_type":           "openai",
		"base_url":                cnSrv.URL,
		"api_key":                 "sk-cn-secret",
		"models":                  []string{modelID},
		"groups":                  []string{"volc-cn"},
		"default_forward_rule_id": chatCNRuleID,
		"priority":                20,
		"status":                  1,
	})
	createTestV1Channel(t, f, map[string]any{
		"name":                "volc-intl-ch",
		"provider_type":       "openai",
		"base_url":            intlSrv.URL,
		"api_key":             "sk-intl-secret",
		"models":              []string{modelID},
		"groups":              []string{"volc-intl"},
		"model_forward_rules": map[string]uint64{modelID: chatIntlRuleID},
		"priority":            10,
		"status":              1,
	})

	sessionToken, orgID := seedUserSession(t, f, "group-isolation@example.com")
	grantCredit(t, f, orgID, "100", "grant-group-isolation")

	keyCNID, keyCN := issueTestV1Token(t, f, sessionToken, "cn-key", "volc-cn")
	keyIntlID, keyIntl := issueTestV1Token(t, f, sessionToken, "intl-key", "volc-intl")

	chatBody := map[string]any{
		"model":    modelID,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}

	// CN token must hit cnSrv at /cn/v3/chat/completions and bill at 1.0x ($0.005).
	wCN, outCN := f.do(t, http.MethodPost, "/v1/chat/completions", keyCN, chatBody)
	if wCN.Code != http.StatusOK {
		t.Fatalf("cn chat = %d %v", wCN.Code, outCN)
	}
	if cnHits.Load() != 1 || intlHits.Load() != 0 {
		t.Fatalf("unexpected hit counts after CN request: cn=%d intl=%d", cnHits.Load(), intlHits.Load())
	}
	invCN := waitInvocation(t, db, "api_key_id = ? AND status = ?", keyCNID, invocation.StatusSuccess)
	if invCN.GroupName != "volc-cn" {
		t.Fatalf("invCN.GroupName = %q, want volc-cn", invCN.GroupName)
	}
	if !invCN.CostUSD.Equal(decimal.RequireFromString("0.005")) {
		t.Fatalf("invCN.CostUSD = %s, want 0.005", invCN.CostUSD)
	}

	// Intl token must hit intlSrv at /intl/v3/chat/completions and bill at 1.5x ($0.0075).
	wIntl, outIntl := f.do(t, http.MethodPost, "/v1/chat/completions", keyIntl, chatBody)
	if wIntl.Code != http.StatusOK {
		t.Fatalf("intl chat = %d %v", wIntl.Code, outIntl)
	}
	if intlHits.Load() != 1 {
		t.Fatalf("intlHits = %d, want 1", intlHits.Load())
	}
	invIntl := waitInvocation(t, db, "api_key_id = ? AND status = ?", keyIntlID, invocation.StatusSuccess)
	if invIntl.GroupName != "volc-intl" {
		t.Fatalf("invIntl.GroupName = %q, want volc-intl", invIntl.GroupName)
	}
	if !invIntl.CostUSD.Equal(decimal.RequireFromString("0.0075")) {
		t.Fatalf("invIntl.CostUSD = %s, want 0.0075", invIntl.CostUSD)
	}

	mu.Lock()
	if !slices.Equal(cnPaths, []string{"/cn/v3/chat/completions"}) {
		mu.Unlock()
		t.Fatalf("cnPaths = %v, want [/cn/v3/chat/completions]", cnPaths)
	}
	if !slices.Equal(intlPaths, []string{"/intl/v3/chat/completions"}) {
		mu.Unlock()
		t.Fatalf("intlPaths = %v, want [/intl/v3/chat/completions]", intlPaths)
	}
	mu.Unlock()

	// Disable CN channel -> CN token fails closed with zero cross-group spillover to intlSrv.
	wDis := adminDo(t, f, http.MethodPut, fmt.Sprintf("/api/v1/channels/%d", cnChID), map[string]any{"status": 0}, true)
	if wDis.Code != http.StatusOK {
		t.Fatalf("disable cn channel = %d %s", wDis.Code, wDis.Body.String())
	}
	beforeIntlHits := intlHits.Load()
	wCNFail, outCNFail := f.do(t, http.MethodPost, "/v1/chat/completions", keyCN, chatBody)
	if wCNFail.Code == http.StatusOK {
		t.Fatalf("expected CN request to fail closed after disabling CN channel, got 200 %v", outCNFail)
	}
	if intlHits.Load() != beforeIntlHits {
		t.Fatalf("strict group isolation violated: intlSrv received spillover request")
	}

	// /v1/models visibility reflects group isolation immediately.
	wModCN, outModCN := f.do(t, http.MethodGet, "/v1/models", keyCN, nil)
	if wModCN.Code != http.StatusOK {
		t.Fatalf("GET /v1/models (CN) = %d %v", wModCN.Code, outModCN)
	}
	if strings.Contains(wModCN.Body.String(), modelID) {
		t.Fatalf("CN /v1/models must not list %q when CN channel is disabled: %s", modelID, wModCN.Body.String())
	}
	wModIntl, outModIntl := f.do(t, http.MethodGet, "/v1/models", keyIntl, nil)
	if wModIntl.Code != http.StatusOK {
		t.Fatalf("GET /v1/models (Intl) = %d %v", wModIntl.Code, outModIntl)
	}
	if !strings.Contains(wModIntl.Body.String(), modelID) {
		t.Fatalf("Intl /v1/models must still list %q: %s", modelID, wModIntl.Body.String())
	}
}

func TestRoutingGroupsAutoCrossProtocolFailoverSyncAndVideo(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	allowPrivateForE2ETest(t, f)

	createTestGroup(t, f, map[string]any{
		"name": "volc-cn", "display_name": "火山国内", "ratio": "1", "sort_order": 20, "is_public": 1, "status": 1,
	})
	createTestGroup(t, f, map[string]any{
		"name": "volc-intl", "display_name": "火山国际", "ratio": "1.2", "sort_order": 10, "is_public": 1, "status": 1,
	})

	brChatID := createTestBillingRule(t, f, "auto-failover-chat-rule", 2.0, 6.0)
	chatCNRuleID, _ := createTestForwardRule(t, f, "Auto Chat CN", "openai", "聊天", map[string]any{
		"target_type":  "openai",
		"auth_type":    "bearer",
		"path_accept":  []string{"/v1/chat/completions"},
		"path_rewrite": map[string]string{"old": "/v1/chat/completions", "new": "/cn/v3/chat/completions"},
	})
	chatIntlRuleID, chatIntlEID := createTestForwardRule(t, f, "Auto Chat Intl", "openai", "聊天", map[string]any{
		"target_type":  "openai",
		"auth_type":    "bearer",
		"path_accept":  []string{"/v1/chat/completions"},
		"path_rewrite": map[string]string{"old": "/v1/chat/completions", "new": "/intl/v3/chat/completions"},
	})

	const chatModel = "doubao-auto-chat"
	upsertTestV1Model(t, f, map[string]any{
		"model_id": chatModel, "name": "Doubao Auto Chat",
		"billing_rule_id": brChatID, "forward_rule_ids": []uint64{chatCNRuleID},
		"input_usd_per_1m": "2", "output_usd_per_1m": "6",
		"is_listed": 1, "is_active": 1,
	})

	var chatCNPaths, chatIntlPaths []string
	var mu sync.Mutex
	chatCNSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		chatCNPaths = append(chatCNPaths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"cn upstream overloaded"}}`))
	}))
	t.Cleanup(chatCNSrv.Close)

	chatIntlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		chatIntlPaths = append(chatIntlPaths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-auto-intl","object":"chat.completion","model":"doubao-auto-chat","choices":[{"index":0,"message":{"role":"assistant","content":"failover ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":50}}`))
	}))
	t.Cleanup(chatIntlSrv.Close)

	createTestV1Channel(t, f, map[string]any{
		"name": "auto-chat-cn", "provider_type": "openai", "base_url": chatCNSrv.URL,
		"api_key": "sk-cn", "models": []string{chatModel}, "groups": []string{"volc-cn"},
		"default_forward_rule_id": chatCNRuleID, "priority": 20, "status": 1,
	})
	createTestV1Channel(t, f, map[string]any{
		"name": "auto-chat-intl", "provider_type": "openai", "base_url": chatIntlSrv.URL,
		"api_key": "sk-intl", "models": []string{chatModel}, "groups": []string{"volc-intl"},
		"default_forward_rule_id": chatIntlRuleID, "priority": 10, "status": 1,
	})

	// Async video channels + dual forward rules.
	videoCNRuleID, _ := createTestForwardRule(t, f, "Auto Video CN", "volcengine", "视频", map[string]any{
		"target_type":  "volcengine",
		"auth_type":    "bearer",
		"path_accept":  []string{"/v1/video/generations"},
		"path_rewrite": map[string]string{"old": "/v1/video/generations", "new": "/cn/tasks"},
		"poll_path":    "/cn/tasks/${task_id}",
	})
	videoIntlRuleID, videoIntlEID := createTestForwardRule(t, f, "Auto Video Intl", "volcengine", "视频", map[string]any{
		"target_type":  "volcengine",
		"auth_type":    "bearer",
		"path_accept":  []string{"/v1/video/generations"},
		"path_rewrite": map[string]string{"old": "/v1/video/generations", "new": "/intl/tasks"},
		"poll_path":    "/intl/tasks/${task_id}",
	})

	const videoModel = "seedance-dual-proto"
	upsertTestV1Model(t, f, map[string]any{
		"model_id": videoModel, "name": "Seedance Dual Protocol",
		"forward_rule_ids": []uint64{videoCNRuleID},
		"input_usd_per_1m": "0", "output_usd_per_1m": "10",
		"is_listed": 1, "is_active": 1,
	})

	var videoCNPaths, videoIntlPaths []string
	videoCNSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		videoCNPaths = append(videoCNPaths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("X-Task-Accepted", "false") // Explicit refusal permits a second creation attempt.
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"cn video down"}}`))
	}))
	t.Cleanup(videoCNSrv.Close)

	videoIntlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		videoIntlPaths = append(videoIntlPaths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cgt-intl-99"}`))
	}))
	t.Cleanup(videoIntlSrv.Close)

	createTestV1Channel(t, f, map[string]any{
		"name": "auto-video-cn", "provider_type": "volcengine", "base_url": videoCNSrv.URL,
		"api_key": "sk-v-cn", "models": []string{videoModel}, "groups": []string{"volc-cn"},
		"default_forward_rule_id": videoCNRuleID, "priority": 20, "status": 1,
	})
	createTestV1Channel(t, f, map[string]any{
		"name": "auto-video-intl", "provider_type": "volcengine", "base_url": videoIntlSrv.URL,
		"api_key": "sk-v-intl", "models": []string{videoModel}, "groups": []string{"volc-intl"},
		"default_forward_rule_id": videoIntlRuleID, "priority": 10, "status": 1,
	})

	sessionToken, orgID := seedUserSession(t, f, "auto-failover@example.com")
	grantCredit(t, f, orgID, "100", "grant-auto-failover")
	keyAutoID, keyAuto := issueTestV1Token(t, f, sessionToken, "auto-key", "auto")

	// 1. Sync chat failover across groups + forward protocols.
	wChat, outChat := f.do(t, http.MethodPost, "/v1/chat/completions", keyAuto, map[string]any{
		"model":    chatModel,
		"messages": []map[string]string{{"role": "user", "content": "failover test"}},
	})
	if wChat.Code != http.StatusOK {
		t.Fatalf("auto chat failover = %d %v", wChat.Code, outChat)
	}
	invChat := waitInvocation(t, db, "api_key_id = ? AND model = ?", keyAutoID, chatModel)
	if invChat.ForwardRuleEID != chatIntlEID {
		t.Fatalf("invChat.ForwardRuleEID = %q, want %q", invChat.ForwardRuleEID, chatIntlEID)
	}
	if invChat.GroupName != "volc-intl" {
		t.Fatalf("invChat.GroupName = %q, want volc-intl", invChat.GroupName)
	}

	// 2. Async video failover across groups + forward protocols.
	wVid, outVid := f.do(t, http.MethodPost, "/v1/video/generations", keyAuto, map[string]any{
		"model":   videoModel,
		"content": []map[string]any{{"type": "text", "text": "calm ocean waves"}},
	})
	if wVid.Code != http.StatusAccepted {
		t.Fatalf("auto video failover = %d %v", wVid.Code, outVid)
	}
	taskID, _ := outVid["id"].(string)
	var persisted task.Task
	if err := db.Where("task_id = ?", taskID).First(&persisted).Error; err != nil {
		t.Fatalf("load persisted task %s: %v", taskID, err)
	}
	if persisted.ForwardRuleEID != videoIntlEID {
		t.Fatalf("task.ForwardRuleEID = %q, want %q", persisted.ForwardRuleEID, videoIntlEID)
	}
	if persisted.GroupName != "volc-intl" {
		t.Fatalf("task.GroupName = %q, want volc-intl", persisted.GroupName)
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(chatCNPaths, []string{"/cn/v3/chat/completions"}) || !slices.Equal(chatIntlPaths, []string{"/intl/v3/chat/completions"}) {
		t.Fatalf("unexpected sync failover paths: cn=%v intl=%v", chatCNPaths, chatIntlPaths)
	}
	if !slices.Equal(videoCNPaths, []string{"/cn/tasks"}) || !slices.Equal(videoIntlPaths, []string{"/intl/tasks"}) {
		t.Fatalf("unexpected video failover paths: cn=%v intl=%v", videoCNPaths, videoIntlPaths)
	}
}

func TestRoutingHASubChannelHydrationAndModelAliasPrecedence(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	allowPrivateForE2ETest(t, f)

	var mu sync.Mutex
	var sub1Models, sub2Models []string
	var sub1Fail atomic.Bool
	sub1Fail.Store(true)

	sub1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mStr, _ := body["model"].(string)
		mu.Lock()
		sub1Models = append(sub1Models, mStr)
		mu.Unlock()
		if sub1Fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"sub1 degraded"}}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-sub1" {
			t.Errorf("sub1 got wrong credential: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-sub1","object":"chat.completion","model":"` + mStr + `","choices":[{"index":0,"message":{"role":"assistant","content":"from-sub1"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":50}}`))
	}))
	t.Cleanup(sub1Srv.Close)

	sub2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-sub2" {
			t.Errorf("sub2 got wrong credential: %q", r.Header.Get("Authorization"))
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mStr, _ := body["model"].(string)
		mu.Lock()
		sub2Models = append(sub2Models, mStr)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-sub2","object":"chat.completion","model":"` + mStr + `","choices":[{"index":0,"message":{"role":"assistant","content":"from-sub2"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":50}}`))
	}))
	t.Cleanup(sub2Srv.Close)

	createCfg := func(name, baseURL, apiKey string, prio int) uint64 {
		w := adminDo(t, f, http.MethodPost, "/api/v1/channel-configs", map[string]any{
			"name":          name,
			"provider_type": "openai",
			"base_url":      baseURL,
			"api_key":       apiKey,
			"priority":      prio,
			"weight":        10,
			"rate":          1.0,
		}, true)
		if w.Code != http.StatusCreated {
			t.Fatalf("create channel_config %s = %d %s", name, w.Code, w.Body.String())
		}
		var out struct {
			Data struct {
				ID uint64 `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Data.ID == 0 {
			t.Fatalf("decode channel_config response: err=%v body=%s", err, w.Body.String())
		}
		return out.Data.ID
	}

	sub1ID := createCfg("ha-sub-1", sub1Srv.URL, "sk-sub1", 20)
	sub2ID := createCfg("ha-sub-2", sub2Srv.URL, "sk-sub2", 10)

	const modelID = "ha-alias-model"
	brID := createTestBillingRule(t, f, "ha-alias-bill", 2.0, 6.0)
	upsertTestV1Model(t, f, map[string]any{
		"model_id":         modelID,
		"name":             "HA Alias Model",
		"model_alias":      "global-upstream-v1",
		"billing_rule_id":  brID,
		"input_usd_per_1m": "2", "output_usd_per_1m": "6",
		"is_listed": 1, "is_active": 1,
	})

	haChID := createTestV1Channel(t, f, map[string]any{
		"name":          "ha-master-channel",
		"provider_type": "high_availability_group",
		"models":        []string{modelID},
		"groups":        []string{"default"},
		"status":        1,
		"config":        map[string]any{"sub_channels": []uint64{sub1ID, sub2ID}},
	})

	sessionToken, orgID := seedUserSession(t, f, "ha-subchannel@example.com")
	grantCredit(t, f, orgID, "100", "grant-ha-subchannel")
	keyID, apiKey := issueTestV1Token(t, f, sessionToken, "ha-key", "default")

	// 1. HA failover sub1(502) -> sub2(200) using global model_alias.
	w1, out1 := f.do(t, http.MethodPost, "/v1/chat/completions", apiKey, map[string]any{
		"model":    modelID,
		"messages": []map[string]string{{"role": "user", "content": "hello ha"}},
	})
	if w1.Code != http.StatusOK {
		t.Fatalf("HA chat = %d %v", w1.Code, out1)
	}
	inv1 := waitInvocation(t, db, "api_key_id = ? AND status = ?", keyID, invocation.StatusSuccess)
	if inv1.ChannelConfigID != sub2ID {
		t.Fatalf("inv1.ChannelConfigID = %d, want sub2ID=%d", inv1.ChannelConfigID, sub2ID)
	}

	// 2. Channel model_mapping overrides global model_alias.
	wUpd := adminDo(t, f, http.MethodPut, fmt.Sprintf("/api/v1/channels/%d", haChID), map[string]any{
		"model_mapping": map[string]string{modelID: "channel-specific-v2"},
	}, true)
	if wUpd.Code != http.StatusOK {
		t.Fatalf("update channel model_mapping = %d %s", wUpd.Code, wUpd.Body.String())
	}
	sub1Fail.Store(false)
	w2, out2 := f.do(t, http.MethodPost, "/v1/chat/completions", apiKey, map[string]any{
		"model":    modelID,
		"messages": []map[string]string{{"role": "user", "content": "hello override"}},
	})
	if w2.Code != http.StatusOK {
		t.Fatalf("HA override chat = %d %v", w2.Code, out2)
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(sub2Models, []string{"global-upstream-v1"}) {
		t.Fatalf("sub2Models = %v, want [global-upstream-v1]", sub2Models)
	}
	if len(sub1Models) != 2 || sub1Models[0] != "global-upstream-v1" || sub1Models[1] != "channel-specific-v2" {
		t.Fatalf("sub1Models = %v, want [global-upstream-v1 channel-specific-v2]", sub1Models)
	}
}

func TestMarketplaceGroupsAggregationAndZeroLeakage(t *testing.T) {
	f, _ := setupRulesAdminTest(t)

	_, orgID := seedUserSession(t, f, "vip-grant@example.com")
	_, sessLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "vip-grant@example.com", "password": "longenough1"})
	userToken := sessLogin["token"].(string)

	createTestGroup(t, f, map[string]any{
		"name": "volc-cn", "display_name": "火山国内", "ratio": "1", "sort_order": 50, "is_public": 1, "status": 1,
	})
	createTestGroup(t, f, map[string]any{
		"name": "vip-internal", "display_name": "VIP 内部专享", "ratio": "0.8", "sort_order": 30, "is_public": 0, "status": 1,
		"grant_org_ids": []uint64{uint64(orgID)},
	})

	brID := createTestBillingRule(t, f, "marketplace-test-bill", 2.0, 6.0)
	upsertTestV1Model(t, f, map[string]any{
		"model_id":        "seedance-var-1",
		"original_id":     "seedance-family",
		"name":            "Seedance Variant 1",
		"type_id":         2,
		"billing_rule_id": brID,
		"is_listed":       1,
		"is_active":       1,
	})
	upsertTestV1Model(t, f, map[string]any{
		"model_id":        "seedance-var-2",
		"original_id":     "seedance-family",
		"name":            "Seedance Variant 2",
		"type_id":         2,
		"billing_rule_id": brID,
		"is_listed":       1,
		"is_active":       1,
	})

	createTestV1Channel(t, f, map[string]any{
		"name":          "secret-upstream-ch",
		"provider_type": "openai",
		"base_url":      "http://127.0.0.1:59999/secret-internal-path",
		"api_key":       "sk-secret-internal",
		"models":        []string{"seedance-var-1", "seedance-var-2"},
		"groups":        []string{"volc-cn", "vip-internal"},
		"rate":          0.42,
		"status":        1,
	})

	// 1. Public Marketplace exposes public groups + family grouped_models and leaks zero channel/cost secrets.
	wMP, _ := f.do(t, http.MethodGet, "/api/v1/marketplace/public", "", nil)
	if wMP.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/marketplace/public = %d %s", wMP.Code, wMP.Body.String())
	}
	rawMP := wMP.Body.String()
	for _, forbidden := range []string{`"channel_id"`, `"channel_name"`, `"base_url"`, `"upstream_cost_ratio"`, "secret-internal-path", "sk-secret-internal"} {
		if strings.Contains(rawMP, forbidden) {
			t.Fatalf("marketplace public leaked forbidden token %s in body: %s", forbidden, rawMP)
		}
	}
	var mpResp struct {
		Groups []struct {
			Name string `json:"name"`
		} `json:"groups"`
		GroupedModels []struct {
			OriginalID   string   `json:"original_id"`
			VariantCount int      `json:"variant_count"`
			Groups       []string `json:"groups"`
		} `json:"grouped_models"`
	}
	if err := json.Unmarshal(wMP.Body.Bytes(), &mpResp); err != nil {
		t.Fatalf("decode marketplace response: %v", err)
	}
	var mpGroupNames []string
	for _, g := range mpResp.Groups {
		mpGroupNames = append(mpGroupNames, g.Name)
	}
	if !slices.Contains(mpGroupNames, "volc-cn") || slices.Contains(mpGroupNames, "vip-internal") {
		t.Fatalf("marketplace groups = %v, want contains volc-cn and excludes private vip-internal", mpGroupNames)
	}
	foundFamily := false
	for _, gm := range mpResp.GroupedModels {
		if gm.OriginalID == "seedance-family" {
			foundFamily = true
			if gm.VariantCount < 2 {
				t.Fatalf("seedance-family VariantCount = %d, want >= 2", gm.VariantCount)
			}
			if !slices.Contains(gm.Groups, "volc-cn") || slices.Contains(gm.Groups, "vip-internal") {
				t.Fatalf("seedance-family Groups = %v, want [volc-cn] without vip-internal", gm.Groups)
			}
		}
	}
	if !foundFamily {
		t.Fatalf("seedance-family missing from grouped_models: %s", rawMP)
	}

	// 2. /api/v1/groups/public hides private group anonymously, shows it for granted org session.
	wAnon, _ := f.do(t, http.MethodGet, "/api/v1/groups/public", "", nil)
	if wAnon.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/groups/public (anon) = %d %s", wAnon.Code, wAnon.Body.String())
	}
	if strings.Contains(wAnon.Body.String(), `"vip-internal"`) {
		t.Fatalf("anonymous /api/v1/groups/public must exclude private vip-internal: %s", wAnon.Body.String())
	}

	wAuthed, _ := f.do(t, http.MethodGet, "/api/v1/groups/public", userToken, nil)
	if wAuthed.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/groups/public (authed) = %d %s", wAuthed.Code, wAuthed.Body.String())
	}
	if !strings.Contains(wAuthed.Body.String(), `"vip-internal"`) {
		t.Fatalf("granted org /api/v1/groups/public must include vip-internal: %s", wAuthed.Body.String())
	}
}

func TestChannelProbeProtocolConflictAndScopedImport(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	allowPrivateForE2ETest(t, f)

	createTestGroup(t, f, map[string]any{
		"name": "volc-cn", "display_name": "火山国内", "ratio": "1", "sort_order": 20, "is_public": 1, "status": 1,
	})
	createTestGroup(t, f, map[string]any{
		"name": "volc-intl", "display_name": "火山国际", "ratio": "1.5", "sort_order": 10, "is_public": 1, "status": 1,
	})

	brID := createTestBillingRule(t, f, "probe-conflict-bill", 2.0, 6.0)
	cnRuleID, _ := createTestForwardRule(t, f, "Probe CN Rule", "openai", "聊天", map[string]any{
		"target_type":  "openai",
		"auth_type":    "bearer",
		"path_rewrite": map[string]string{"old": "/v1/chat/completions", "new": "/cn/v3/chat/completions"},
	})
	intlRuleID, _ := createTestForwardRule(t, f, "Probe Intl Rule", "openai", "聊天", map[string]any{
		"target_type":  "openai",
		"auth_type":    "bearer",
		"path_rewrite": map[string]string{"old": "/v1/chat/completions", "new": "/intl/v3/chat/completions"},
	})

	const modelID = "doubao-seed-2.0"
	upsertTestV1Model(t, f, map[string]any{
		"model_id":         modelID,
		"name":             "Doubao Seed 2.0",
		"billing_rule_id":  brID,
		"forward_rule_ids": []uint64{cnRuleID},
		"is_listed":        1,
		"is_active":        1,
	})

	probeUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" && r.URL.Path != "/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"doubao-seed-2.0","object":"model","owned_by":"byteplus"}]}`))
	}))
	t.Cleanup(probeUpstream.Close)

	intlChID := createTestV1Channel(t, f, map[string]any{
		"name":                    "probe-intl-ch",
		"provider_type":           "openai",
		"base_url":                probeUpstream.URL + "/v1",
		"api_key":                 "sk-intl-probe",
		"groups":                  []string{"volc-intl"},
		"default_forward_rule_id": intlRuleID,
		"status":                  1,
	})

	wProbe := adminDo(t, f, http.MethodPost, "/api/v1/channels/probe-models", map[string]any{
		"channel_id":    intlChID,
		"base_url":      probeUpstream.URL + "/v1",
		"api_key":       "sk-intl-probe",
		"provider_type": "openai",
	}, true)
	if wProbe.Code != http.StatusOK {
		t.Fatalf("probe-models = %d %s", wProbe.Code, wProbe.Body.String())
	}
	var probeResp struct {
		Success bool `json:"success"`
		Data    []struct {
			ModelID                string   `json:"model_id"`
			Exists                 bool     `json:"exists"`
			ProtocolConflict       bool     `json:"protocol_conflict"`
			SuggestedForwardRuleID uint64   `json:"suggested_forward_rule_id"`
			ExistingForwardRuleIDs []uint64 `json:"existing_forward_rule_ids"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wProbe.Body.Bytes(), &probeResp); err != nil || !probeResp.Success || len(probeResp.Data) != 1 {
		t.Fatalf("unexpected probe response: err=%v body=%s", err, wProbe.Body.String())
	}
	item := probeResp.Data[0]
	if item.ModelID != modelID || !item.Exists || !item.ProtocolConflict || item.SuggestedForwardRuleID != intlRuleID {
		t.Fatalf("unexpected probe conflict fields: %+v (want exists=true, protocol_conflict=true, suggested=%d)", item, intlRuleID)
	}

	wImp := adminDo(t, f, http.MethodPost, "/api/v1/channels/import-probed-models", map[string]any{
		"channel_id": intlChID,
		"models": []map[string]any{{
			"model_id":        modelID,
			"name":            "Doubao Intl",
			"forward_rule_id": intlRuleID,
		}},
	}, true)
	if wImp.Code != http.StatusOK {
		t.Fatalf("import-probed-models = %d %s", wImp.Code, wImp.Body.String())
	}

	var cm relay.ChannelModelMeta
	if err := db.Where("channel_id = ? AND model = ?", intlChID, modelID).First(&cm).Error; err != nil {
		var allCM []relay.ChannelModelMeta
		_ = db.Find(&allCM).Error
		var chCheck relay.Channel
		_ = db.First(&chCheck, intlChID).Error
		t.Fatalf("query channel_models failed: %v (wImp=%s, allCM=%+v, ch.Models=%q)", err, wImp.Body.String(), allCM, chCheck.Models)
	}
	if cm.ForwardRuleID != intlRuleID {
		t.Fatalf("channel_models.forward_rule_id = %d, want %d", cm.ForwardRuleID, intlRuleID)
	}

	var globalBinding pricing.ModelRuleBinding
	if err := db.Where("model = ?", modelID).First(&globalBinding).Error; err != nil {
		t.Fatalf("query model_rule_bindings failed: %v", err)
	}
	wantGlobalFwds := fmt.Sprintf("[%d]", cnRuleID)
	if globalBinding.ForwardRuleIDs != wantGlobalFwds {
		t.Fatalf("global model_rule_bindings.forward_rule_ids clobbered: got %q, want %q", globalBinding.ForwardRuleIDs, wantGlobalFwds)
	}
}

func createTestBillingRuleWithPID(t *testing.T, f *gin999, name string, promptRate, completionRate float64) (uint64, string) {
	t.Helper()
	w := adminDo(t, f, http.MethodPost, "/api/v1/billing-rules", map[string]any{
		"name":            name,
		"billing_type":    "tokens",
		"billing_rule":    "standard",
		"pricing_type":    "standard",
		"prompt_rate":     promptRate,
		"completion_rate": completionRate,
		"is_active":       1,
	}, true)
	if w.Code != http.StatusCreated {
		t.Fatalf("create billing rule %s failed: %d %s", name, w.Code, w.Body.String())
	}
	var out struct {
		Rule struct {
			ID  uint64 `json:"id"`
			PID string `json:"pid"`
		} `json:"rule"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Rule.ID == 0 || out.Rule.PID == "" {
		t.Fatalf("decode billing rule response: err=%v body=%s", err, w.Body.String())
	}
	return out.Rule.ID, out.Rule.PID
}

func TestChannelModelBillingRuleOverrideSyncAndAsync(t *testing.T) {
	f, db, ts, sessionToken, _ := setupStage2Server(t)
	allowPrivateForE2ETest(t, f)

	createTestGroup(t, f, map[string]any{
		"name": "volc-cn", "display_name": "火山国内", "ratio": "1", "sort_order": 20, "is_public": 1, "status": 1,
	})
	createTestGroup(t, f, map[string]any{
		"name": "volc-intl", "display_name": "火山国际", "ratio": "1", "sort_order": 10, "is_public": 1, "status": 1,
	})

	cnRuleID, cnRulePID := createTestBillingRuleWithPID(t, f, "volc-cn-rule", 10.0, 10.0)
	intlRuleID, intlRulePID := createTestBillingRuleWithPID(t, f, "volc-intl-rule", 25.0, 25.0)

	chatFwdID, _ := createTestForwardRule(t, f, "Shared Chat Rule", "openai", "聊天", map[string]any{
		"target_type":  "openai",
		"auth_type":    "bearer",
		"path_accept":  []string{"/v1/chat/completions"},
		"path_rewrite": map[string]string{"old": "/v1/chat/completions", "new": "/api/v3/chat/completions"},
	})
	videoFwdID, _ := createTestForwardRule(t, f, "Shared Video Rule", "volcengine", "视频", map[string]any{
		"target_type":  "volcengine",
		"auth_type":    "bearer",
		"path_rewrite": map[string]string{"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"},
		"poll_path":    "/api/v3/contents/generations/tasks/${task_id}",
	})

	const (
		chatModel  = "doubao-chat-override"
		videoModel = "doubao-video-override"
	)
	upsertTestV1Model(t, f, map[string]any{
		"model_id":         chatModel,
		"name":             "Doubao Chat Override",
		"billing_rule_id":  cnRuleID,
		"forward_rule_ids": []uint64{chatFwdID},
		"is_listed":        1, "is_active": 1,
	})
	upsertTestV1Model(t, f, map[string]any{
		"model_id":         videoModel,
		"name":             "Doubao Video Override",
		"billing_rule_id":  cnRuleID,
		"forward_rule_ids": []uint64{videoFwdID},
		"is_listed":        1, "is_active": 1,
	})

	newRegionSrv := func(tag string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/api/v3/chat/completions"):
				_, _ = w.Write([]byte(`{"id":"cmpl-` + tag + `","object":"chat.completion","model":"doubao-chat-override","choices":[{"index":0,"message":{"role":"assistant","content":"ok-` + tag + `"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100000,"completion_tokens":100000}}`))
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/api/v3/contents/generations/tasks"):
				_, _ = w.Write([]byte(`{"id":"up-` + tag + `-1"}`))
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/api/v3/contents/generations/tasks/"):
				_, _ = w.Write([]byte(`{"status":"succeeded","content":{"video_url":"https://cdn.example.com/` + tag + `.mp4"},"usage":{"completion_tokens":100000}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	cnSrv := newRegionSrv("cn")
	intlSrv := newRegionSrv("intl")

	createTestV1Channel(t, f, map[string]any{
		"name":          "override-cn-ch",
		"provider_type": "openai",
		"base_url":      cnSrv.URL,
		"api_key":       "sk-cn",
		"models":        []string{chatModel, videoModel},
		"groups":        []string{"volc-cn"},
		"status":        1,
	})
	intlChID := createTestV1Channel(t, f, map[string]any{
		"name":          "override-intl-ch",
		"provider_type": "openai",
		"base_url":      intlSrv.URL,
		"api_key":       "sk-intl",
		"models":        []string{chatModel, videoModel},
		"groups":        []string{"volc-intl"},
		"model_billing_rules": map[string]uint64{
			chatModel:  intlRuleID,
			videoModel: intlRuleID,
		},
		"status": 1,
	})

	// 1. Verify GET /api/v1/channels returns model_billing_rules round-trip.
	wListCh := adminDo(t, f, http.MethodGet, "/api/v1/channels", nil, true)
	if wListCh.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/channels = %d %s", wListCh.Code, wListCh.Body.String())
	}
	var listChResp struct {
		Data []struct {
			ID                uint64            `json:"id"`
			ModelBillingRules map[string]uint64 `json:"model_billing_rules"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wListCh.Body.Bytes(), &listChResp); err != nil {
		t.Fatalf("decode channels: %v", err)
	}
	var foundIntl bool
	for _, ch := range listChResp.Data {
		if ch.ID == intlChID {
			foundIntl = true
			if ch.ModelBillingRules[chatModel] != intlRuleID || ch.ModelBillingRules[videoModel] != intlRuleID {
				t.Fatalf("unexpected model_billing_rules on channel %d: %+v", intlChID, ch.ModelBillingRules)
			}
		}
	}
	if !foundIntl {
		t.Fatalf("channel %d not found in GET /api/v1/channels", intlChID)
	}

	// 2. Active channel_models.billing_rule_id override protects rule deletion with 409 Conflict.
	wDelRule := adminDo(t, f, http.MethodDelete, fmt.Sprintf("/api/v1/billing-rules/%d", intlRuleID), nil, true)
	if wDelRule.Code != http.StatusConflict {
		t.Fatalf("delete in-use channel override billing rule = %d %s, want 409", wDelRule.Code, wDelRule.Body.String())
	}

	keyCNID, keyCN := issueTestV1Token(t, f, sessionToken, "bill-cn", "volc-cn")
	keyIntlID, keyIntl := issueTestV1Token(t, f, sessionToken, "bill-intl", "volc-intl")

	// 3. Synchronous /v1/chat/completions: 100k in + 100k out -> CN=$2.0, Intl=$5.0.
	wChatCN, outChatCN := f.do(t, http.MethodPost, "/v1/chat/completions", keyCN, map[string]any{
		"model":    chatModel,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if wChatCN.Code != http.StatusOK {
		t.Fatalf("cn chat = %d %v", wChatCN.Code, outChatCN)
	}
	invChatCN := waitInvocation(t, db, "api_key_id = ? AND model = ? AND status = ?", keyCNID, chatModel, invocation.StatusSuccess)
	if invChatCN.BillingRulePID != cnRulePID || !invChatCN.CostUSD.Equal(decimal.RequireFromString("2")) {
		t.Fatalf("CN chat billing = (pid=%q cost=%s), want (pid=%q cost=2)", invChatCN.BillingRulePID, invChatCN.CostUSD, cnRulePID)
	}

	wChatIntl, outChatIntl := f.do(t, http.MethodPost, "/v1/chat/completions", keyIntl, map[string]any{
		"model":    chatModel,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if wChatIntl.Code != http.StatusOK {
		t.Fatalf("intl chat = %d %v", wChatIntl.Code, outChatIntl)
	}
	invChatIntl := waitInvocation(t, db, "api_key_id = ? AND model = ? AND status = ?", keyIntlID, chatModel, invocation.StatusSuccess)
	if invChatIntl.BillingRulePID != intlRulePID || !invChatIntl.CostUSD.Equal(decimal.RequireFromString("5")) {
		t.Fatalf("Intl chat billing = (pid=%q cost=%s), want (pid=%q cost=5)", invChatIntl.BillingRulePID, invChatIntl.CostUSD, intlRulePID)
	}

	// 4. Asynchronous /v1/video/generations: 100k completion_tokens -> CN=$1.0, Intl=$2.5.
	wVidCN, outVidCN := f.do(t, http.MethodPost, "/v1/video/generations", keyCN, map[string]any{
		"model": videoModel,
		"content": []map[string]any{
			{"type": "text", "text": "cn video"},
		},
	})
	if wVidCN.Code != http.StatusOK && wVidCN.Code != http.StatusCreated && wVidCN.Code != http.StatusAccepted {
		t.Fatalf("cn video submit = %d %v", wVidCN.Code, outVidCN)
	}
	vidCNID, _ := outVidCN["id"].(string)

	wVidIntl, outVidIntl := f.do(t, http.MethodPost, "/v1/video/generations", keyIntl, map[string]any{
		"model": videoModel,
		"content": []map[string]any{
			{"type": "text", "text": "intl video"},
		},
	})
	if wVidIntl.Code != http.StatusOK && wVidIntl.Code != http.StatusCreated && wVidIntl.Code != http.StatusAccepted {
		t.Fatalf("intl video submit = %d %v", wVidIntl.Code, outVidIntl)
	}
	vidIntlID, _ := outVidIntl["id"].(string)

	ts.PollOnce(context.Background())

	var taskCN, taskIntl task.Task
	if err := db.Where("task_id = ?", vidCNID).First(&taskCN).Error; err != nil {
		t.Fatalf("load taskCN: %v", err)
	}
	if err := db.Where("task_id = ?", vidIntlID).First(&taskIntl).Error; err != nil {
		t.Fatalf("load taskIntl: %v", err)
	}
	if taskCN.Status != task.StatusSucceeded || taskCN.BillingRulePID != cnRulePID || !taskCN.CostUSD.Equal(decimal.RequireFromString("1")) {
		t.Fatalf("CN video settle = (status=%q pid=%q cost=%s), want (succeeded, %q, 1)", taskCN.Status, taskCN.BillingRulePID, taskCN.CostUSD, cnRulePID)
	}
	if taskIntl.Status != task.StatusSucceeded || taskIntl.BillingRulePID != intlRulePID || !taskIntl.CostUSD.Equal(decimal.RequireFromString("2.5")) {
		t.Fatalf("Intl video settle = (status=%q pid=%q cost=%s), want (succeeded, %q, 2.5)", taskIntl.Status, taskIntl.BillingRulePID, taskIntl.CostUSD, intlRulePID)
	}
}

func TestR03AccessMatrix(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	allowPrivateForE2ETest(t, f)
	type tenant struct {
		org, key uint64
		token    string
	}
	makeTenant := func(name string) tenant {
		session, org := seedUserSession(t, f, "access-"+name+"@example.org")
		grantCredit(t, f, org, "100", "access-"+name)
		id, k := issueTestV1Token(t, f, session, "access-"+name, "default")
		return tenant{uint64(org), id, k}
	}
	a, b := makeTenant("a"), makeTenant("b")
	createTestGroup(t, f, map[string]any{"name": "g-private", "display_name": "restricted", "is_public": 0, "grant_org_ids": []uint64{a.org}, "status": 1, "ratio": "1"})
	createTestGroup(t, f, map[string]any{"name": "g-empty", "display_name": "empty", "is_public": 1, "status": 1, "ratio": "1"})
	var calls atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer synthetic-only" {
			t.Error("unexpected target credential")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer up.Close()
	newRoute := func(model, group string) uint64 {
		addPrice(t, f, model)
		return createTestV1Channel(t, f, map[string]any{"name": "route-" + model, "provider_type": "openai", "base_url": up.URL, "api_key": "synthetic-only", "groups": []string{group}, "models": []string{model}, "status": 1})
	}
	owner := newRoute("m-owner", "default")
	restricted := newRoute("m-private", "g-private")
	regular := newRoute("m-regular", "default")
	exec := func(query string, params ...any) {
		t.Helper()
		if err := db.Exec(query, params...).Error; err != nil {
			t.Fatal(err)
		}
		f.srv.relay.InvalidateCache(relay.KindAll, "")
	}
	exec("UPDATE channels SET owner_org_id=? WHERE id=?", a.org, owner)
	check := func(user tenant, group, model string, want bool) {
		t.Helper()
		exec("UPDATE api_keys SET group_name=? WHERE id=?", group, user.key)
		w, _ := f.do(t, "GET", "/v1/models", user.token, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), `"id":"`+model+`"`) != want {
			t.Errorf("catalog org=%d group=%q model=%s want=%v got %d %s", user.org, group, model, want, w.Code, w.Body)
		}
		before := calls.Load()
		w, _ = f.do(t, http.MethodPost, "/v1/chat/completions", user.token, map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": "hello"}}})
		diff := calls.Load() - before
		if (w.Code == 200) != want || (!want && diff != 0) || (want && diff != 1) {
			t.Errorf("org=%d group=%q model=%s want=%v status=%d actual sends=%d", user.org, group, model, want, w.Code, diff)
		}
	}
	for _, u := range []tenant{a, b} {
		check(u, "g-private", "m-private", u == a)
		check(u, "auto", "m-private", u == a)
		check(u, "", "m-private", false)
		check(u, "g-empty", "m-regular", false)
		check(u, "", "m-regular", true)
		check(u, "default", "m-owner", u == a)
	}
	exec("UPDATE channel_models SET enabled=0 WHERE channel_id=?", restricted)
	check(a, "g-private", "m-private", false)
	check(a, "auto", "m-private", false)
	exec("UPDATE channel_groups SET status=0 WHERE channel_id=?", regular)
	check(a, "default", "m-regular", false)
	check(a, "auto", "m-regular", false)
	exec("UPDATE channel_models SET enabled=0 WHERE channel_id=?", owner)
	check(a, "default", "m-owner", false)
}
