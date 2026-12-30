package server

import (
	"encoding/json"
	"fmt"
	"github.com/laiai/laiai-next/core/internal/relay"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Each negative parser vector must reach the synthetic upstream. An open
// breaker is covered independently and cannot count as parser rejection.
func isolateProtocolVector(t *testing.T, s *gin999, base string) {
	t.Helper()
	var ch relay.Channel
	if err := s.srv.db.Where("base_url=?", base).Take(&ch).Error; err != nil {
		t.Fatal(err)
	}
	status, err := s.srv.relay.ReadCircuit(t.Context(), &ch)
	if err != nil {
		t.Fatal(err)
	}
	if status.Failures > 0 || status.Melted {
		if _, _, err := s.srv.relay.ResetCircuit(t.Context(), &ch, status.Revision); err != nil {
			t.Fatal(err)
		}
	}
}
func TestP07BridgeIdentityAndTerminal(t *testing.T) {
	s, db := setupRelayServer(t)
	var wire atomic.Value
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		data := wire.Load().(string)
		if strings.HasPrefix(data, "data:") {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		fmt.Fprint(w, data)
	}))
	defer up.Close()
	setupChannelAndPrice(t, s, up.URL)
	key, _ := seedUserWithCredit(t, s, "bridge-identity@example.com", "100")
	for _, fault := range []string{"multiple-candidates", "second-candidate", "switched-id", "repeated-terminal", "bad-finish", "after-done", "second-done", "truncated", "invalid-json", "provider-error", "call-id", "call-name", "call-duplicate", "call-unindexed", "open-args", "wrong-tool-kind", "json-index", "json-error", "json-duplicate-call", "json-refusal"} {
		t.Run(fault, func(t *testing.T) {
			isolateProtocolVector(t, s, up.URL)
			before := hits.Load()
			stream := !strings.HasPrefix(fault, "json-")
			tool := func(idx int, id, name, args string) wireMap {
				return wireMap{"index": idx, "id": id, "type": "function", "function": wireMap{"name": name, "arguments": args}}
			}
			first := wireMap{"index": 0, "delta": wireMap{"content": "a"}}
			second := wireMap{"index": 0, "delta": wireMap{"content": "b"}, "finish_reason": "stop"}
			a := wireMap{"id": "chatcmpl-1", "choices": []any{first}}
			b := wireMap{"id": "chatcmpl-1", "choices": []any{second}, "usage": wireMap{"prompt_tokens": 5, "completion_tokens": 2}}
			start := tool(0, "c1", "lookup", "{")
			end := tool(0, "", "", "}")
			if strings.HasPrefix(fault, "call-") || fault == "open-args" || fault == "wrong-tool-kind" {
				first["delta"] = wireMap{"tool_calls": []any{start}}
				second["delta"] = wireMap{"tool_calls": []any{end}}
				second["finish_reason"] = "tool_calls"
			}
			message := wireMap{"role": "assistant", "content": "ok"}
			choice := wireMap{"index": 0, "message": message, "finish_reason": "stop"}
			raw := wireMap{"id": "chat_1", "choices": []any{choice}, "usage": wireMap{"prompt_tokens": 3, "completion_tokens": 2}}
			switch fault {
			case "multiple-candidates":
				b["choices"] = []any{second, wireMap{"index": 1, "delta": wireMap{"content": "z"}, "finish_reason": "stop"}}
			case "second-candidate":
				second["index"] = 1
			case "switched-id":
				b["id"] = "chatcmpl-2"
			case "repeated-terminal":
				first["finish_reason"] = "stop"
			case "bad-finish":
				second["finish_reason"] = "error"
			case "provider-error":
				b["error"] = wireMap{"message": "private-output"}
			case "call-id":
				end["id"] = "c2"
			case "call-name":
				end["function"].(wireMap)["name"] = "other"
			case "call-duplicate":
				second["delta"] = wireMap{"tool_calls": []any{end, tool(1, "c1", "lookup", "{}")}}
			case "call-unindexed":
				delete(start, "index")
			case "open-args":
				end["function"].(wireMap)["arguments"] = ""
			case "wrong-tool-kind":
				start["type"] = "custom"
			case "json-index":
				choice["index"] = 1
			case "json-error":
				choice["finish_reason"] = "error"
			case "json-duplicate-call":
				choice["finish_reason"] = "tool_calls"
				message["tool_calls"] = []any{tool(0, "c1", "f", "{}"), tool(1, "c1", "g", "{}")}
			case "json-refusal":
				message["content"] = nil
				message["refusal"] = "no"
			}
			data := func(v any) string { b, _ := json.Marshal(v); return "data: " + string(b) + "\n\n" }
			if stream {
				text := data(a) + data(b) + "data: [DONE]\n\n"
				switch fault {
				case "after-done":
					text += data(a)
				case "second-done":
					text += "data: [DONE]\n\n"
				case "truncated":
					text = data(a) + data(b)
				case "invalid-json":
					text = data(a) + "data: {bad\n\n" + data(b) + "data: [DONE]\n\n"
				}
				wire.Store(text)
			} else {
				body, _ := json.Marshal(raw)
				wire.Store(string(body))
			}
			w, out := s.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": "go", "stream": stream})
			if hits.Load() != before+1 {
				t.Fatalf("vector dispatched %d times, status %d", hits.Load()-before, w.Code)
			}
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			if fault == "json-refusal" {
				items, _ := out["output"].([]any)
				if w.Code != 200 || inv.Status != "success" || len(items) != 1 || items[0].(wireMap)["content"].([]any)[0].(wireMap)["type"] != "refusal" {
					t.Errorf("lost refusal: %d %v", w.Code, out)
				}
				return
			}
			if inv.Status == "success" || out["status"] == "completed" || strings.Contains(w.Body.String(), "response.completed") || strings.Contains(w.Body.String(), "private-output") {
				t.Fatalf("bad bridge success or leaked payload: HTTP=%d invocation=%s", w.Code, inv.Status)
			}
			if stream && w.Code == 200 {
				events := decodeProtocolEvents(t, w.Body.String())
				if len(events) == 0 || events[len(events)-1]["type"] != "response.failed" {
					t.Error("missing failure terminal")
				}
			}
		})
	}
}
