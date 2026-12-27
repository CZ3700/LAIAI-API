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

	"github.com/shopspring/decimal"

	"github.com/laiai/laiai-next/core/internal/relay"
)

const claudeRequest = `"model":"claude-test","max_tokens":32,"messages":[{"role":"user","content":"hi"}]`

func claudeTestUpstream(t *testing.T, provider string, handler http.HandlerFunc) (*gin999, string) {
	t.Helper()
	s, _ := setupRelayServer(t)
	up := httptest.NewServer(handler)
	t.Cleanup(up.Close)
	vendorChannel(t, s, provider, "claude-test", up.URL)
	key, _ := seedUserWithCredit(t, s, "claude-projection@example.test", "10")
	return s, key
}

// A successful upstream finish can still be unrepresentable in Messages.
// Exercise the real projection, invocation recorder, wallet and key quota together.
func TestP08ProjectionSettlement(t *testing.T) {
	const text = `"content":[{"type":"text","text":"a"},{"type":"text","text":"b"}],"reasoning_content":"private-plan","_thinking_start":true,"_thinking_signature":"private-forged-signature"`
	const unsupported = `"content":[{"type":"text","text":"a"},{"type":"audio","data":"private-audio"}]`
	const refusal = `"content":null,"refusal":"declined"`
	const tool = `"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"42"}}]`
	for _, tc := range []struct {
		name, provider, part, finish string
		stream, ok                   bool
	}{
		{"plain-array", "openai", text, "stop", false, true},
		{"array-stream", "openai", text, "stop", true, true},
		{"unrepresentable", "openai", unsupported, "stop", false, false},
		{"unrepresentable-stream", "openai", unsupported, "stop", true, false},
		{"reasoning-only", "openai", `"reasoning_content":"private-plan","_thinking_start":true,"_thinking_signature":"private-forged-signature"`, "stop", false, false},
		{"reasoning-only-stream", "openai", `"reasoning_content":"private-plan","_thinking_start":true,"_thinking_signature":"private-forged-signature"`, "stop", true, false},
		{"refusal", "openai", refusal, "stop", false, true},
		{"refusal-stream", "openai", refusal, "stop", true, true},
		{"invalid-tool", "openai", tool, "tool_calls", false, false},
		{"invalid-tool-stream", "openai", tool, "tool_calls", true, false},
		{"ping", "anthropic", `data: {"type":"ping"}` + "\n\n", "", true, false},
		{"ping-error", "anthropic", `data: {"type":"ping"}` + "\n\n" + `data: {"type":"error","error":{"message":"private-error"}}` + "\n\n", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			s, key := claudeTestUpstream(t, tc.provider, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				field := "message"
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					field = "delta"
				} else {
					w.Header().Set("Content-Type", "application/json")
				}
				if tc.provider == "anthropic" {
					io.WriteString(w, tc.part)
					return
				}
				response := fmt.Sprintf(`{"id":"m","model":"claude-test","choices":[{"index":0,"%s":{"role":"assistant",%s},"finish_reason":%q}],"usage":{"prompt_tokens":9,"completion_tokens":2}}`, field, tc.part, tc.finish)
				if tc.stream {
					response = "data: " + response + "\n\ndata: [DONE]\n\n"
				}
				io.WriteString(w, response)
			})
			db := s.srv.db
			if err := db.Exec("UPDATE channels SET thinking_to_content=1").Error; err != nil {
				t.Fatal(err)
			}
			s.srv.relay.InvalidateCache(relay.KindAll, "")
			w := vendorRequest(t, s, "/v1/messages", key, fmt.Sprintf(`{%s,"stream":%t}`, claudeRequest, tc.stream), nil)
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			body := w.Body.String()
			if calls.Load() != 1 || strings.Contains(body, "private-") {
				t.Fatalf("dispatch count %d or private material exposed", calls.Load())
			}
			if tc.ok {
				if w.Code != 200 || inv.Status != "success" || inv.StatusCode != 200 || tc.stream && strings.Count(body, "event: message_stop") != 1 {
					t.Errorf("HTTP=%d status=%s/%d", w.Code, inv.Status, inv.StatusCode)
				}
				if tc.part == text {
					var parts []string
					if tc.stream {
						for _, event := range decodeProtocolEvents(t, body) {
							if event["type"] == "content_block_delta" {
								delta, _ := event["delta"].(wireMap)
								if delta["type"] != "text_delta" {
									t.Errorf("unexpected non-text delta")
								}
								parts = append(parts, fmt.Sprint(delta["text"]))
							}
						}
					} else {
						var msg struct{ Content []struct{ Type, Text string } }
						if err := json.Unmarshal(w.Body.Bytes(), &msg); err != nil {
							t.Fatal(err)
						}
						for _, block := range msg.Content {
							if block.Type != "text" {
								t.Errorf("unexpected non-text block")
							}
							parts = append(parts, block.Text)
						}
					}
					if len(parts) != 2 || parts[0] != "a" || parts[1] != "b" {
						t.Errorf("ordered text parts lost")
					}
				}
				if tc.part == refusal && (!strings.Contains(body, `"stop_reason":"refusal"`) || inv.FinishReason != "content_filter") {
					t.Errorf("refusal reported as %q", inv.FinishReason)
				}
			} else {
				streamError := tc.stream && w.Code == 200 && strings.Count(body, "event: error") == 1
				completed := strings.Contains(body, "event: message_stop") || strings.Contains(body, "event: content_block_stop")
				if inv.Status != "upstream_error" || inv.StatusCode != 502 || completed || !streamError && w.Code != 502 {
					t.Errorf("invalid projection HTTP=%d status=%s/%d", w.Code, inv.Status, inv.StatusCode)
				}
			}
			var a struct{ Posted, Held, Captured, Quota, Delta decimal.Decimal }
			if err := db.Raw(`SELECT
    (SELECT SUM(posted_balance) FROM ledger_accounts WHERE org_id=?) AS posted,
    (SELECT SUM(held_amount) FROM ledger_accounts WHERE org_id=?) AS held,
    (SELECT COALESCE(SUM(captured_amount),0) FROM ledger_holds) AS captured,
    (SELECT COALESCE(SUM(used_amount),0) FROM api_keys) AS quota,
    (SELECT COALESCE(SUM(delta),0) FROM ledger_journal WHERE hold_id IS NOT NULL) AS delta`, inv.OrgID, inv.OrgID).Scan(&a).Error; err != nil {
				t.Fatal(err)
			}
			expected := decimal.Zero
			if tc.ok {
				expected = decimal.RequireFromString("0.000030")
			}
			if !a.Held.IsZero() || !a.Posted.Equal(decimal.NewFromInt(10).Sub(expected)) || !a.Captured.Equal(expected) || !a.Delta.Equal(expected.Neg()) || !a.Quota.Equal(expected) || !inv.CostUSD.Equal(expected) {
				t.Errorf("expected debit %s got cost=%s ledger=%+v", expected, inv.CostUSD, a)
			}
		})
	}
}

func TestP08MessagesInputFidelity(t *testing.T) {
	const history = `{"model":"claude-test","max_tokens":32,"tools":[{"name":"get","strict":true,"input_schema":{"type":"object","properties":{"signature":{"type":"integer","maximum":9007199254740993}}}}],"tool_choice":{"type":"auto","disable_parallel_tool_use":true},"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"tool_use","name":"get","id":"c","input":{"signature":9007199254740993,"cache_control":false}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","content":"yes"}]}]}`
	var calls atomic.Int32
	s, key := claudeTestUpstream(t, "openai", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			Parallel *bool `json:"parallel_tool_calls"`
			Tools    []struct {
				Function struct {
					Strict     bool
					Parameters struct {
						Properties map[string]struct{ Maximum json.Number }
					}
				}
			}
			Messages []struct {
				Calls []struct{ Function struct{ Arguments string } } `json:"tool_calls"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Parallel == nil || *body.Parallel || len(body.Tools) != 1 || !body.Tools[0].Function.Strict || len(body.Messages) != 3 || len(body.Messages[1].Calls) != 1 {
			t.Error("tool constraints or history lost")
			return
		}
		var args struct {
			Signature json.Number
			Cache     *bool `json:"cache_control"`
		}
		if json.Unmarshal([]byte(body.Messages[1].Calls[0].Function.Arguments), &args) != nil || args.Signature != "9007199254740993" || args.Cache == nil || *args.Cache || body.Tools[0].Function.Parameters.Properties["signature"].Maximum != args.Signature {
			t.Error("schema or argument precision changed")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"c","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	})
	if w := vendorRequest(t, s, "/v1/messages", key, history, nil); w.Code != 200 || calls.Load() != 1 {
		t.Fatalf("schema property or argument mistaken for metadata HTTP=%d dispatch=%d", w.Code, calls.Load())
	}
	for field, raw := range map[string]string{
		"tools[0]":               `{` + claudeRequest + `,"tools":[{"type":"web_search_20250305","name":"web_search"}]}`,
		"messages[1].content[1]": strings.Replace(history, `false}}]`, `false}},{"type":"text","text":"after"}]`, 1),
		"messages[0].content[0]": `{"model":"claude-test","max_tokens":32,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","media_type":"text/plain","data":"sample"}}]}]}`,
	} {
		w := vendorRequest(t, s, "/v1/messages", key, raw, nil)
		if w.Code != 400 || calls.Load() != 1 || !strings.Contains(w.Body.String(), field) {
			t.Errorf("%s lossy conversion was not rejected precisely, HTTP=%d dispatch=%d", field, w.Code, calls.Load())
		}
	}
}

func TestP08MessagesNativeDocumentOnly(t *testing.T) {
	const raw = `{"model":"claude-test","max_tokens":32,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"text","media_type":"text/plain","data":"sample"}}]}]}`
	var hits atomic.Int32
	s, key := claudeTestUpstream(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var input struct {
			Messages []struct {
				Content []struct {
					Type   string
					Source struct{ Data string }
				}
			}
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Messages) != 1 || len(input.Messages[0].Content) != 1 || input.Messages[0].Content[0].Type != "document" || input.Messages[0].Content[0].Source.Data != "sample" {
			t.Error("native document missing")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, signedMessage)
	})
	w := vendorRequest(t, s, "/v1/messages", key, raw, nil)
	if w.Code != 200 || hits.Load() != 1 {
		t.Fatalf("document HTTP=%d dispatch=%d", w.Code, hits.Load())
	}
}

// Once ordinary text was delivered, keep its real metered usage on a late
// projection failure. The failed tool itself must never appear callable.
func TestP08MessagesLateProjectionFailure(t *testing.T) {
	s, key := claudeTestUpstream(t, "openai", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"id":"m","choices":[{"index":0,"delta":{"content":"visible"}}]}

data: {"id":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"42"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":9,"completion_tokens":2}}

data: [DONE]

`)
	})
	w := vendorRequest(t, s, "/v1/messages", key, `{`+claudeRequest+`,"stream":true}`, nil)
	inv := waitInvocation(t, s.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "visible") || strings.Count(body, "event: error") != 1 || strings.Contains(body, "message_stop") || strings.Contains(body, "tool_use") {
		t.Fatalf("incorrect partial delivery HTTP=%d", w.Code)
	}
	if inv.Status != "upstream_error" || inv.StatusCode != 502 || inv.FinishReason == "tool_calls" || !inv.CostUSD.Equal(decimal.RequireFromString("0.000030")) {
		t.Fatalf("status=%s/%d finish=%q cost=%s", inv.Status, inv.StatusCode, inv.FinishReason, inv.CostUSD)
	}
}

// A Messages request can pass through a Chat representation and then a
// second vendor encoder. The second step must also preserve each constraint.
func TestP08MessagesSecondHopLoss(t *testing.T) {
	var hits atomic.Int32
	s, key := claudeTestUpstream(t, "gemini", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	const base = `{` + claudeRequest + `,`
	for _, tc := range []struct{ name, body string }{
		{"parallel", base + `"tools":[{"name":"lookup","input_schema":{"type":"object"}}],"tool_choice":{"type":"auto","disable_parallel_tool_use":true}}`},
		{"strict", base + `"tools":[{"name":"lookup","strict":true,"input_schema":{"type":"object"}}]}`},
		{"image", `{"model":"claude-test","max_tokens":32,"messages":[{"role":"user","content":[{"type":"text","text":"hello"},{"type":"image","source":{"type":"url","url":"https://example.invalid/pic.png"}}]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := hits.Load()
			w := vendorRequest(t, s, "/v1/messages", key, tc.body, nil)
			if w.Code != 400 || hits.Load() != before {
				t.Fatalf("HTTP=%d dispatches=%d", w.Code, hits.Load()-before)
			}
		})
	}
}
