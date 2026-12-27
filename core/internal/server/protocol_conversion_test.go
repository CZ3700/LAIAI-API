package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestP07LosslessChatConversion(t *testing.T) {
	s, _ := setupRelayServer(t)
	up, last := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, s, up.URL)
	key, _ := seedUserWithCredit(t, s, "lossless-chat@example.com", "10")
	msg := wireMap{"role": "user", "content": "go"}
	for _, tc := range []struct {
		param string
		body  wireMap
	}{
		{"tools[0].type", wireMap{"tools": []any{wireMap{"type": "web_search_preview"}}}},
		{"tools[0].type", wireMap{"tools": []any{wireMap{"type": "custom", "custom": wireMap{"name": "f"}}}}},
		{"tool_choice.type", wireMap{"tool_choice": wireMap{"type": "mcp", "server_label": "s"}}},
		{"messages[0].tool_call_id", wireMap{"messages": []any{wireMap{"role": "tool", "content": "missing"}}}},
		{"messages[0].tool_calls[0].id", wireMap{"messages": []any{wireMap{"role": "assistant", "tool_calls": []any{wireMap{"type": "function", "function": wireMap{"name": "f", "arguments": "{}"}}}}}}},
		{"messages[0].tool_calls[0].function.arguments", wireMap{"messages": []any{wireMap{"role": "assistant", "tool_calls": []any{wireMap{"type": "function", "id": "c1", "function": wireMap{"name": "f", "arguments": "{"}}}}}}},
		{"messages[0].content[1].type", wireMap{"messages": []any{wireMap{"role": "user", "content": []any{wireMap{"type": "text", "text": "ok"}, wireMap{"type": "unmapped"}}}}}},
		{"messages[0].content[0].type", wireMap{"messages": []any{wireMap{"role": "user", "content": []any{wireMap{"type": "file", "file": wireMap{"file_id": "file_x"}}}}}}},
		{"messages[0].content[0].type", wireMap{"messages": []any{wireMap{"role": "user", "content": []any{wireMap{"type": "input_audio", "input_audio": wireMap{"data": "YQ=="}}}}}}},
		{"messages[0].content[0].image_url.url", wireMap{"messages": []any{wireMap{"role": "user", "content": []any{wireMap{"type": "image_url", "image_url": wireMap{"detail": "high"}}}}}}},
		{"n", wireMap{"n": 2}},
	} {
		last.Store(wireMap{})
		tc.body["model"] = "test-model"
		if tc.body["messages"] == nil {
			tc.body["messages"] = []any{msg}
		}
		w, out := s.do(t, "POST", "/v1/chat/completions", key, tc.body)
		e, _ := out["error"].(wireMap)
		if w.Code != 400 || len(last.Load().(wireMap)) != 0 || e["param"] != tc.param {
			t.Errorf("unsupported %s status=%d error=%v sent=%v", tc.param, w.Code, e, last.Load())
		}
	}
	text := func(value string) wireMap { return wireMap{"type": "text", "text": value} }
	image := wireMap{"type": "image_url", "image_url": wireMap{"url": "data:image/png;base64,YQ==", "detail": "high"}}
	call := func(id string) wireMap {
		return wireMap{"id": id, "type": "function", "function": wireMap{"name": "lookup", "arguments": fmt.Sprintf(`{"q":%q}`, id)}}
	}
	result := func(id string) wireMap { return wireMap{"role": "tool", "tool_call_id": id, "content": "return-" + id} }
	format := wireMap{"type": "object", "additionalProperties": false, "properties": wireMap{"q": wireMap{"type": "string"}}, "required": []any{"q"}}
	req := wireMap{"model": "test-model", "parallel_tool_calls": false, "tools": []any{wireMap{"type": "function", "function": wireMap{"name": "lookup", "strict": false, "parameters": format}}}, "tool_choice": wireMap{"type": "function", "function": wireMap{"name": "lookup"}}, "messages": []any{msg, wireMap{"role": "assistant", "content": []any{text("left"), image, text("right")}, "tool_calls": []any{call("c1"), call("c2")}}, result("c2"), result("c1")}}
	w, _ := s.do(t, "POST", "/v1/chat/completions", key, req)
	body := last.Load().(wireMap)
	want := []any{wireMap{"role": "user", "content": []any{wireMap{"type": "input_text", "text": "go"}}}, wireMap{"role": "assistant", "content": []any{wireMap{"type": "output_text", "text": "left"}, wireMap{"type": "input_image", "detail": "high", "image_url": "data:image/png;base64,YQ=="}, wireMap{"type": "output_text", "text": "right"}}}}
	for _, id := range []string{"c1", "c2"} {
		want = append(want, wireMap{"type": "function_call", "call_id": id, "name": "lookup", "arguments": fmt.Sprintf(`{"q":%q}`, id)})
	}
	for _, id := range []string{"c2", "c1"} {
		want = append(want, wireMap{"type": "function_call_output", "call_id": id, "output": "return-" + id})
	}
	if w.Code != 200 || !reflect.DeepEqual(body["input"], want) || body["parallel_tool_calls"] != false || !reflect.DeepEqual(body["tools"], []any{wireMap{"type": "function", "name": "lookup", "parameters": format, "strict": false}}) || !reflect.DeepEqual(body["tool_choice"], wireMap{"type": "function", "name": "lookup"}) {
		t.Fatalf("ordered blocks or controls changed: %d %v", w.Code, body)
	}
}

func TestP07BridgeControlsAndNumbers(t *testing.T) {
	for _, chatInput := range []bool{true, false} {
		t.Run(fmt.Sprint("chat-input-", chatInput), func(t *testing.T) {
			s, _ := setupRelayServer(t)
			var sent atomic.Value
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				sent.Store(body)
				w.Header().Set("Content-Type", "application/json")
				if chatInput {
					fmt.Fprint(w, protocolResponseOK)
					return
				}
				var req wireMap
				_ = json.Unmarshal(body, &req)
				if req["stream"] == true {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"id\":\"chat_1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
					return
				}
				fmt.Fprint(w, protocolChatOK)
			}))
			defer up.Close()
			if chatInput {
				setupResponsesChannel(t, s, up.URL)
			} else {
				setupChannelAndPrice(t, s, up.URL)
			}
			key, _ := seedUserWithCredit(t, s, "exact-bounds@example.com", "10")
			for _, stream := range []bool{false, true} {
				if chatInput && stream {
					continue
				}
				const maxValue = int64(9007199254740993)
				schema := wireMap{"type": "object", "properties": wireMap{"n": wireMap{"type": "integer", "maximum": maxValue}}, "required": []any{"n"}, "additionalProperties": false}
				req := wireMap{"model": "test-model", "stream": stream, "metadata": wireMap{"k": "v"}, "tool_choice": "none", "parallel_tool_calls": false}
				path := "/v1/responses"
				if chatInput {
					path = "/v1/chat/completions"
					req["messages"] = []any{wireMap{"role": "user", "content": "go"}}
					req["tools"] = []any{wireMap{"type": "function", "function": wireMap{"name": "f", "parameters": schema, "strict": false}}}
					req["response_format"] = wireMap{"type": "json_schema", "json_schema": wireMap{"name": "s", "schema": schema, "strict": true}}
				} else {
					req["input"] = "go"
					req["tools"] = []any{wireMap{"type": "function", "name": "f", "parameters": schema, "strict": false}}
					req["text"] = wireMap{"format": wireMap{"type": "json_schema", "name": "s", "schema": schema, "strict": true}}
				}
				w, _ := s.do(t, "POST", path, key, req)
				wire, ok := sent.Load().([]byte)
				if w.Code != 200 || !ok || bytes.Count(wire, []byte("9007199254740993")) != 2 {
					t.Errorf("integer precision lost: status=%d sent=%s", w.Code, wire)
				}
				if chatInput {
					continue
				}
				raw := w.Body.Bytes()
				if stream {
					events := decodeProtocolEvents(t, w.Body.String())
					if len(events) == 0 || events[len(events)-1]["type"] != "response.completed" {
						t.Fatalf("terminal event absent: %s", raw)
					}
					for _, frame := range strings.Split(w.Body.String(), "\n\n") {
						if strings.HasPrefix(frame, "event: response.completed\n") {
							_, data, _ := strings.Cut(frame, "\ndata: ")
							raw = []byte(data)
						}
					}
				}
				var output wireMap
				dec := json.NewDecoder(bytes.NewReader(raw))
				dec.UseNumber()
				if err := dec.Decode(&output); err != nil {
					t.Fatal(err)
				}
				if stream {
					output = output["response"].(wireMap)
				}
				for _, field := range []string{"metadata", "tool_choice", "parallel_tool_calls", "tools"} {
					got, _ := json.Marshal(output[field])
					want, _ := json.Marshal(req[field])
					if !bytes.Equal(got, want) {
						t.Errorf("stream=%t lost %s got=%s expected=%s", stream, field, got, want)
					}
				}
			}
		})
	}
}

func TestP07RejectLossyVendorBridge(t *testing.T) {
	for _, provider := range []string{"anthropic", "gemini"} {
		t.Run(provider, func(t *testing.T) {
			s, _ := setupRelayServer(t)
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(400) }))
			defer up.Close()
			vendorChannel(t, s, provider, "test-model", up.URL)
			key, _ := seedUserWithCredit(t, s, "vendor-bridge@example.com", "20")
			tool := wireMap{"type": "function", "name": "lookup", "strict": false, "parameters": wireMap{"type": "object"}}
			for _, body := range []wireMap{
				{"input": "go", "text": wireMap{"format": wireMap{"type": "json_schema", "name": "s", "strict": true, "schema": wireMap{"type": "object"}}}},
				{"input": "go", "tools": []any{tool}, "parallel_tool_calls": false},
				{"input": []any{wireMap{"role": "assistant", "content": []any{wireMap{"type": "output_text", "text": "keep"}, wireMap{"type": "input_image", "image_url": "data:image/png;base64,YQ==", "detail": "high"}}}, wireMap{"type": "function_call", "name": "lookup", "call_id": "c1", "arguments": "{}"}, wireMap{"type": "function_call_output", "call_id": "c1", "output": "ok"}}},
			} {
				body["model"] = "test-model"
				w, out := s.do(t, "POST", "/v1/responses", key, body)
				e, _ := out["error"].(wireMap)
				if w.Code != 400 || hits.Load() != 0 || e["param"] == nil {
					t.Errorf("lossy %s conversion dispatched status=%d hits=%d error=%v", provider, w.Code, hits.Load(), e)
				}
			}
		})
	}
}

func TestP07OrderedRoleConversion(t *testing.T) {
	s, _ := setupRelayServer(t)
	up, last := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, s, up.URL)
	key, _ := seedUserWithCredit(t, s, "bridge-ordered@example.com", "10")
	part := func(v string) wireMap { return wireMap{"type": "text", "text": v} }
	call := wireMap{"type": "function", "id": "c1", "function": wireMap{"name": "ask", "arguments": "{}"}}
	msgs := []any{
		wireMap{"role": "system", "content": "initial"},
		wireMap{"role": "user", "content": "go"},
		wireMap{"role": "developer", "content": []any{part("one"), part("two")}},
		wireMap{"role": "assistant", "tool_calls": []any{call}},
		wireMap{"role": "tool", "tool_call_id": "c1", "content": []any{part("A"), part("B")}},
	}
	w, _ := s.do(t, "POST", "/v1/chat/completions", key, wireMap{"model": "test-model", "messages": msgs})
	received, _ := last.Load().(wireMap)
	input := func(v string) wireMap { return wireMap{"type": "input_text", "text": v} }
	want := []any{
		wireMap{"role": "user", "content": []any{input("go")}},
		wireMap{"role": "developer", "content": []any{input("one"), input("two")}},
		wireMap{"type": "function_call", "call_id": "c1", "name": "ask", "arguments": "{}"},
		wireMap{"type": "function_call_output", "call_id": "c1", "output": []any{input("A"), input("B")}},
	}
	if w.Code != 200 || received["instructions"] != "initial" || !reflect.DeepEqual(received["input"], want) {
		t.Errorf("role/part ordering lost HTTP=%d body=%v", w.Code, received)
	}
	for _, msgs := range [][]any{
		{wireMap{"role": "tool", "tool_call_id": "orphan", "content": "A"}},
		{wireMap{"role": "assistant", "tool_calls": []any{call}}, wireMap{"role": "tool", "tool_call_id": "c1", "content": "A"}, wireMap{"role": "tool", "tool_call_id": "c1", "content": "B"}},
		{wireMap{"role": "user", "content": []any{wireMap{"type": "text", "text": "hi", "vendor": "extra"}}}},
	} {
		last.Store(wireMap{})
		w, out := s.do(t, "POST", "/v1/chat/completions", key, wireMap{"model": "test-model", "messages": msgs})
		e, _ := out["error"].(wireMap)
		if w.Code != 400 || e["param"] == nil || len(last.Load().(wireMap)) != 0 {
			t.Errorf("unrepresentable Chat dispatched status=%d body=%v", w.Code, last.Load())
		}
	}
}

func TestP07OrderedItemConversion(t *testing.T) {
	s, _ := setupRelayServer(t)
	up, last := captureUpstream(t, protocolChatOK)
	setupChannelAndPrice(t, s, up.URL)
	key, _ := seedUserWithCredit(t, s, "bridge-ordered-items@example.com", "10")
	part := func(v string) wireMap { return wireMap{"type": "input_text", "text": v} }
	msg := wireMap{"role": "user", "content": []any{part("A"), part("B")}}
	w, _ := s.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": []any{msg}})
	received, _ := last.Load().(wireMap)
	if w.Code != 200 || !reflect.DeepEqual(received["messages"], []any{wireMap{"role": "user", "content": []any{wireMap{"type": "text", "text": "A"}, wireMap{"type": "text", "text": "B"}}}}) {
		t.Errorf("collapsed text parts HTTP=%d body=%v", w.Code, received)
	}
	call := wireMap{"type": "function_call", "call_id": "c1", "name": "ask", "arguments": "{}"}
	result := wireMap{"type": "function_call_output", "call_id": "c1", "output": "result"}
	for _, items := range [][]any{
		{result}, {call, call, result}, {call, result, result},
		{wireMap{"role": "user", "index": 1, "content": "candidate"}},
		{wireMap{"role": "user", "content": []any{wireMap{"type": "input_text", "text": "hi", "vendor": "extra"}}}},
	} {
		last.Store(wireMap{})
		w, out := s.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": items})
		e, _ := out["error"].(wireMap)
		if w.Code != 400 || e["param"] == nil || len(last.Load().(wireMap)) != 0 {
			t.Errorf("unrepresentable item dispatched status=%d body=%v", w.Code, last.Load())
		}
	}
}

func TestP02LegacyChatFunctions(t *testing.T) {
	for _, provider := range []string{"openai", "openai-responses", "anthropic", "gemini"} {
		t.Run(provider, func(t *testing.T) {
			s, _ := setupRelayServer(t)
			up, last := captureUpstream(t, `{"id":"chatcmpl-f","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
			switch provider {
			case "openai":
				setupChannelAndPrice(t, s, up.URL)
			case "openai-responses":
				setupResponsesChannel(t, s, up.URL)
			default:
				vendorChannel(t, s, provider, "test-model", up.URL)
			}
			key, _ := seedUserWithCredit(t, s, "legacy-function@example.com", "20")
			history := []any{
				wireMap{"role": "user", "content": "go"},
				wireMap{"role": "assistant", "content": nil, "function_call": wireMap{"name": "lookup", "arguments": `{"msg":"a"}`}},
				wireMap{"role": "function", "name": "lookup", "content": "done"},
			}
			for _, fields := range []wireMap{
				{"functions": []any{wireMap{"name": "lookup", "parameters": wireMap{"type": "object"}}}, "function_call": "auto", "messages": history},
				{"messages": history[0:1], "functions": []any{wireMap{"name": "lookup"}}},
				{"messages": history[0:1], "function_call": "none"},
				{"messages": history[1:2]},
				{"messages": history[2:]},
			} {
				last.Store(wireMap{})
				fields["model"] = "test-model"
				w, out := s.do(t, "POST", "/v1/chat/completions", key, fields)
				sent := last.Load().(wireMap)
				if provider == "openai" {
					if w.Code != 200 || !reflect.DeepEqual(fields, sent) {
						t.Errorf("native status=%d output=%v sent=%v want=%v", w.Code, out, sent, fields)
					}
					continue
				}
				e, _ := out["error"].(wireMap)
				if w.Code != 400 || len(sent) != 0 || e["param"] == nil {
					t.Errorf("lossy conversion status=%d error=%v sent=%v", w.Code, e, sent)
				}
			}
			last.Store(wireMap{})
			w, out := s.do(t, "POST", "/v1/chat/completions", key, wireMap{"model": "test-model", "messages": []any{wireMap{"role": "tool", "name": "lookup", "content": "done"}}})
			e, _ := out["error"].(wireMap)
			if w.Code != 400 || e["param"] != "messages[0].tool_call_id" || len(last.Load().(wireMap)) != 0 {
				t.Errorf("modern missing call ID status=%d output=%v", w.Code, out)
			}
		})
	}
}
