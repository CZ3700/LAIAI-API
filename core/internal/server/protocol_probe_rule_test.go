package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestP01RejectRewrittenForward(t *testing.T) {
	s, _ := setupRulesAdminTest(t)
	allowPrivateForE2ETest(t, s)
	key, _ := seedUserWithCredit(t, s, "recheck-rule@example.com", "20")
	f := &enrollmentFixture{auth: "sk-upstream-secret"}
	var base, moved atomic.Int32
	f.downstream = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/responses":
			base.Add(1)
		case "/other/responses":
			moved.Add(1)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, protocolResponseOK)
	})
	up := httptest.NewServer(f)
	defer up.Close()
	setupResponsesChannel(t, s, up.URL)
	s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	p := responsesProfile("responses", "tools", "tools.custom")
	enrollClientModel(t, s, 1, p)
	f.business.Store(true)
	post := func() int {
		w, b := s.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": "hi", "tools": []any{wireMap{"type": "custom", "name": "lookup"}}})
		if w.Code != 200 {
			t.Logf("customer %d %v", w.Code, b)
		}
		return w.Code
	}
	dir := func() bool {
		w, d := s.do(t, "GET", "/v1/capabilities?model=test-model&operation=responses&requires=tools.custom", key, nil)
		if w.Code != 200 {
			t.Fatalf("directory %d", w.Code)
		}
		return w.Code == 200 && d["verified"] == true && d["support"] == "native"
	}
	if !dir() || post() != 200 || base.Load() != 1 || moved.Load() != 0 {
		t.Fatal("baseline")
	}
	br := createTestBillingRule(t, s, "integ", 2.0, 6.0)
	rid, _ := createTestForwardRule(t, s, "shift", "openai", "聊天", wireMap{"target_type": "openai", "auth_type": "bearer", "path_accept": []string{"/v1/responses"}, "path_rewrite": map[string]string{"old": "/v1/responses", "new": "/other/responses"}})
	upsertTestV1Model(t, s, wireMap{"model_id": "test-model", "name": "test", "billing_rule_id": br, "forward_rule_ids": []uint64{rid}, "input_usd_per_1m": "2", "output_usd_per_1m": "6", "is_listed": 1, "is_active": 1})
	s.srv.relay.InvalidateCache(relay.KindAll, "")
	verified := dir()
	f.business.Store(false)
	before := f.turn.Load()
	w, r := s.doAdmin(t, "POST", "/api/admin/channels/1/protocols/probe", wireMap{"model": "test-model", "profile": p})
	if w.Code != 400 || f.turn.Load() != before {
		t.Fatalf("expected probe to reject changed target without dispatch, got %d %v", w.Code, r)
	}
	f.business.Store(true)
	code := post()
	t.Logf("customer=%d base=%d moved=%d", code, base.Load(), moved.Load())
	if verified || (code != 400 && code != 503) || moved.Load() != 0 || base.Load() != 1 {
		t.Error("prior verification survived forward path change")
	}
}

func TestP04ForwardRewriteInvalidatesParent(t *testing.T) {
	a, b, _ := protocolNodes(t)
	if err := a.srv.db.Exec(rulesAdminTestSchema).Error; err != nil {
		t.Fatal(err)
	}
	key, org := seedUserWithCredit(t, a, "recheck-rule-parent@example.com", "20")
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch i {
		case 1:
			fmt.Fprint(w, protocolResponseOK)
		default:
			fmt.Fprint(w, strings.Replace(protocolResponseOK, "resp_a", "resp_b", 1))
		}
	}))
	defer up.Close()
	setupResponsesChannel(t, a, up.URL)
	testProfile(t, a, up.URL, storedProfile(org))
	id := makeStoredResponse(t, a, key)
	if code, _ := continueResponse(t, b, key, id); code != 200 || hits.Load() != 2 {
		t.Fatalf("baseline code=%d hits=%d", code, hits.Load())
	}
	br := createTestBillingRule(t, a, "integ", 2.0, 6.0)
	rid, _ := createTestForwardRule(t, a, "shift", "openai", "聊天", wireMap{"target_type": "openai", "auth_type": "bearer", "path_accept": []string{"/v1/responses"}, "path_rewrite": map[string]string{"old": "/v1/responses", "new": "/other/responses"}})
	upsertTestV1Model(t, a, wireMap{"model_id": "test-model", "name": "test", "billing_rule_id": br, "forward_rule_ids": []uint64{rid}, "input_usd_per_1m": "2", "output_usd_per_1m": "6", "is_listed": 1, "is_active": 1})
	b.srv.relay.InvalidateCache(relay.KindAll, "")
	code, errCode := continueResponse(t, b, key, id)
	missing, missingError := continueResponse(t, b, key, "resp_missing")
	t.Logf("rule changed code=%d err=%v missing code=%d err=%v total calls=%d", code, errCode, missing, missingError, hits.Load())
	if code != missing || errCode != missingError || hits.Load() != 2 || missing != 404 {
		t.Error("inconsistent binding rejection")
	}
}

func TestP03ValidateBeforeBinding(t *testing.T) {
	for _, tc := range []struct {
		name, item, kind, suffix string
		valid, partial           bool
	}{
		{"valid", `{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"ok"}]}`, "completed", "", true, false},
		{"partial", `{"type":"message","id":"msg_1","status":"incomplete","role":"assistant","content":[{"type":"output_text","text":"ok"}]}`, "incomplete", "", true, true},
		{"trailing", `{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"ok"}]}`, "completed", "data: {\"type\":\"error\"}\n\n", false, false},
		{"failed_tool", `{"type":"web_search_call","id":"ws_1","status":"failed"}`, "completed", "", false, false},
		{"error_disguised", `{"type":"error","code":"server_error","message":"error"}`, "completed", "", false, false},
		{"error_nested", `{"type":"web_search_call","id":"ws_1","status":"completed","error":{"code":"invalid"}}`, "completed", "", false, false},
		{"error_status", `{"type":"web_search_call","id":"ws_1","status":"error"}`, "completed", "", false, false},
		{"unknown_only", `{"type":"future_extension","value":true}`, "completed", "", false, false},
		{"error_message", `{"type":"message","id":"msg_a","role":"assistant","content":[{"type":"error","message":"error"}]}`, "completed", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, _ := protocolNodes(t)
			key, org := seedUserWithCredit(t, a, "recheck-terminal@example.com", "20")
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) > 1 {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, strings.Replace(protocolResponseOK, "resp_a", "resp_b", 1))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				extra := ""
				if tc.partial {
					extra = `,"incomplete_details":{"reason":"max_output_tokens"}`
				}
				fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"object\":\"response\",\"id\":\"resp_a\",\"status\":\"in_progress\"}}\n\ndata: "+`{"type":"response.%s","response":{"id":"resp_a","object":"response","status":"%s","output":[%s],"usage":{"input_tokens":0,"output_tokens":0}%s}}`+"\n\n%s", tc.kind, tc.kind, tc.item, extra, tc.suffix)
			}))
			defer up.Close()
			setupResponsesChannel(t, a, up.URL)
			p := storedProfile(org)
			p["features"].(wireMap)["stream"] = wireMap{"level": "native"}
			testProfile(t, a, up.URL, p)
			w, _ := a.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": "go", "store": true, "stream": true})
			inv := waitInvocation(t, a.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
			status, id := continueResponse(t, b, key, "resp_a")
			t.Logf("HTTP=%d inv=%s finish=%s usage=%d/%d cost=%v child=%d id=%v hits=%d", w.Code, inv.Status, inv.FinishReason, inv.PromptTokens, inv.CompletionTokens, inv.CostUSD, status, id, hits.Load())
			if tc.valid {
				if !strings.Contains(w.Body.String(), "event: response."+tc.kind) || inv.PromptTokens != 0 || inv.CompletionTokens != 0 || !inv.CostUSD.IsZero() {
					t.Error("lost status or explicit zero")
				}
				if tc.partial {
					if inv.FinishReason != "max_output_tokens" || status != 404 || hits.Load() != 1 {
						t.Error("lost incomplete status")
					}
				} else if status != 200 || hits.Load() != 2 || inv.Status != "success" {
					t.Error("valid response not usable")
				}
			} else if status != 404 || inv.Status == "success" || hits.Load() != 1 || !inv.CostUSD.IsZero() || strings.Contains(w.Body.String(), "event: response.completed") {
				t.Error("invalid response usable")
			}
		})
	}
}

func TestP03JSONValidateBeforeBinding(t *testing.T) {
	for _, tc := range []struct {
		name, item string
		valid      bool
	}{
		{"valid", `{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"ok"}]}`, true},
		{"error_disguised", `{"type":"error","code":"server_error","message":"error"}`, false},
		{"tool_error", `{"type":"web_search_call","id":"ws_1","status":"completed","error":{"code":"server_error","message":"error"}}`, false},
		{"failed_tool", `{"type":"web_search_call","id":"ws_1","status":"failed"}`, false},
		{"tool_completed", `{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"search","query":"weather"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, _ := protocolNodes(t)
			key, org := seedUserWithCredit(t, a, "recheck-terminal@example.com", "20")
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if hits.Add(1) > 1 {
					fmt.Fprint(w, strings.Replace(protocolResponseOK, "resp_a", "resp_b", 1))
					return
				}
				fmt.Fprintf(w, `{"id":"resp_a","object":"response","status":"completed","output":[%s],"usage":{"input_tokens":20,"output_tokens":10}}`, tc.item)
			}))
			defer up.Close()
			setupResponsesChannel(t, a, up.URL)
			p := storedProfile(org)
			p["features"].(wireMap)["tools.web_search_preview"] = wireMap{"level": "native"}
			testProfile(t, a, up.URL, p)
			m := managedSearch()
			m["store"] = true
			w, _ := a.do(t, "POST", "/v1/responses", key, m)
			inv := waitInvocation(t, a.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
			status, id := continueResponse(t, b, key, "resp_a")
			t.Logf("HTTP=%d inv=%s finish=%s usage=%d/%d cost=%v child=%d id=%v hits=%d", w.Code, inv.Status, inv.FinishReason, inv.PromptTokens, inv.CompletionTokens, inv.CostUSD, status, id, hits.Load())
			if tc.valid {
				if status != 200 || hits.Load() != 2 || inv.Status != "success" {
					t.Error("valid response not usable")
				}
			} else if status != 404 || inv.Status == "success" || hits.Load() != 1 || !inv.CostUSD.IsZero() || w.Code != 502 {
				t.Error("invalid response usable")
			}
		})
	}
}
