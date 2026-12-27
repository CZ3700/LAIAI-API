package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type wireMap = map[string]any

// This fixture runs only as a compiled test binary under clients.sh. A newly
// bound 127.0.0.1 listener proves we own the requested address. Never contact
// an existing server or import credentials/configuration from a user's HOME.
func TestLocalClientFixture(t *testing.T) {
	address := os.Getenv("LOCAL_PROTOCOL_GATEWAY")
	if address == "" {
		return
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		t.Fatal("loopback required")
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := os.Getenv("LOCAL_PROTOCOL_HOME")
	if !filepath.IsAbs(dir) {
		t.Fatal("absolute local directory required")
	}
	trace, err := os.OpenFile(filepath.Join(dir, "trace.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer trace.Close()
	stub := &protocolStub{trace: trace, project: filepath.Join(dir, "project", "sample.txt")}
	upstream := httptest.NewServer(stub)
	defer upstream.Close()
	gw, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, gw, "fixture@example.com", "500")
	clientChannel(t, gw, "openai-responses", "gpt-4o-mini", upstream.URL+"/v1")
	clientChannel(t, gw, "openai", "gpt-4o", upstream.URL+"/chat/v1")
	clientChannel(t, gw, "anthropic", "claude-sonnet-4-5-20250929", upstream.URL+"/anthropic/v1")
	clientChannel(t, gw, "gemini", "gemini-2.5-flash", upstream.URL+"/v1beta")
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stub.record(wireMap{"side": "gateway", "path": r.URL.Path, "ws": websocket.IsWebSocketUpgrade(r)})
		gw.engine.ServeHTTP(w, r)
	})}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	defer server.Close()
	ready := filepath.Join(dir, "ready")
	if err := os.WriteFile(ready, []byte("http://"+listener.Addr().String()+"\n"+key+"\n"+upstream.URL+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(ready)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-stopped:
			t.Fatal(err)
		case <-ticker.C:
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				if err := server.Close(); err != nil {
					t.Fatal(err)
				}
				if err := <-stopped; err != http.ErrServerClosed {
					t.Fatal(err)
				}
				return
			}
		}
	}
}

// The journal contains shape, transitions and synthetic IDs only. No headers,
// prompt, raw arguments, opaque content or document data are persisted.
type protocolStub struct {
	mu      sync.Mutex
	trace   io.Writer
	project string
}

func (s *protocolStub) record(meta wireMap) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = json.NewEncoder(s.trace).Encode(meta)
}
func (s *protocolStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer synthetic-upstream" && r.Header.Get("x-api-key") != "synthetic-upstream" && r.Header.Get("x-goog-api-key") != "synthetic-upstream" && r.URL.Query().Get("key") != "synthetic-upstream" {
		w.Header().Set("Content-Type", "application/json")
		s.record(wireMap{"side": "upstream", "op": "denied"})
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"type":"authentication_error","message":"invalid test key","code":"invalid_api_key"}}`)
		return
	}
	if websocket.IsWebSocketUpgrade(r) {
		upgrader := websocket.Upgrader{}
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		c.SetReadLimit(8 << 20)
		for {
			var m wireMap
			_ = c.SetReadDeadline(time.Now().Add(60 * time.Second))
			if err := c.ReadJSON(&m); err != nil {
				return
			}
			if m["type"] != "response.create" {
				return
			}
			events := s.response(m, "ws")
			for _, event := range events {
				if stream, ok := m["stream_id"]; ok {
					event["stream_id"] = stream
				}
				_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if c.WriteJSON(event) != nil {
					return
				}
			}
		}
	}
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	var m wireMap
	if err != nil || json.Unmarshal(body, &m) != nil {
		http.Error(w, "invalid fixture payload", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	path := r.URL.Path
	switch {
	case strings.HasSuffix(path, "/responses/compact"):
		output := []any{wireMap{"type": "compaction", "id": "cmp_fixture", "encrypted_content": "opaque_fixture_314159"}}
		_, result, _ := scanFixtureInput(m)
		s.record(wireMap{"side": "upstream", "op": "compact", "fields": fixtureFields(m), "result": result})
		_ = json.NewEncoder(w).Encode(wireMap{"object": "response.compaction", "id": "cmp_fixture", "output": output, "created_at": 1700000000, "usage": responseTokens(300, 5)})
	case strings.HasSuffix(path, "/responses"):
		transport := "json"
		if m["stream"] == true {
			transport = "sse"
		}
		events := s.response(m, transport)
		if transport == "json" {
			_ = json.NewEncoder(w).Encode(events[len(events)-1]["response"])
			return
		}
		fixtureStream(w, events)
	case strings.HasSuffix(path, "/chat/completions"):
		s.chat(w, m)
	case strings.HasSuffix(path, "/messages/count_tokens"):
		s.record(wireMap{"side": "upstream", "op": "count_tokens"})
		fmt.Fprint(w, `{"input_tokens":42}`)
	case strings.HasSuffix(path, "/messages"):
		s.messages(w, m)
	case strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent"):
		s.gemini(w, m, strings.HasSuffix(path, ":streamGenerateContent"))
	default:
		s.record(wireMap{"side": "upstream", "op": "unknown", "path": path})
		http.NotFound(w, r)
	}
}

func fixtureFields(m wireMap) []string {
	fields := make([]string, 0, len(m))
	for k := range m {
		fields = append(fields, k)
	}
	sort.Strings(fields)
	return fields
}
func fixtureStream(w http.ResponseWriter, events []wireMap) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range events {
		raw, _ := json.Marshal(event)
		if kind, _ := event["type"].(string); kind != "" {
			fmt.Fprintf(w, "event: %s\n", kind)
		}
		fmt.Fprintf(w, "data: %s\n\n", raw)
		w.(http.Flusher).Flush()
	}
}
func responseTokens(in, out int) wireMap {
	return wireMap{
		"input_tokens": in, "output_tokens": out, "total_tokens": in + out,
		"input_tokens_details": wireMap{"cached_tokens": 0}, "output_tokens_details": wireMap{"reasoning_tokens": 0},
	}
}

func scanFixtureInput(m wireMap) ([]string, bool, bool) {
	var kinds []string
	var result, compact bool
	input, _ := m["input"].([]any)
	for _, v := range input {
		item, _ := v.(wireMap)
		kind, _ := item["type"].(string)
		kinds = append(kinds, kind)
		if kind == "function_call_output" && item["call_id"] == "call_sample" && strings.Contains(fmt.Sprint(item["output"]), "fixture-314159") {
			result = true
		}
		if kind == "compaction" && item["encrypted_content"] == "opaque_fixture_314159" {
			compact = true
		}
	}
	return kinds, result, compact
}

func (s *protocolStub) response(m wireMap, transport string) []wireMap {
	input, result, compact := scanFixtureInput(m)
	tools, _ := m["tools"].([]any)
	var names []string
	selected := ""
	for _, v := range tools {
		tool, _ := v.(wireMap)
		name, _ := tool["name"].(string)
		kind, _ := tool["type"].(string)
		names = append(names, kind+"."+name)
		if name == "mcp__fixture" || name == "mcp__fixture__read_sample" {
			selected = name
		}
	}
	body, _ := json.Marshal(m["input"])
	trigger := slices.Contains(input, "compaction_trigger")
	codex := trigger || selected != "" || bytes.Contains(body, []byte("LOCAL_CODEX")) || compact || result
	parallel := m["parallel_tool_calls"] == true && len(tools) > 0 && !codex && !bytes.Contains(body, []byte("function_call_output"))
	format, _ := m["text"].(wireMap)
	schema, _ := format["format"].(wireMap)
	meta := wireMap{"side": "upstream", "op": "responses", "transport": transport, "model": m["model"], "fields": fixtureFields(m), "tools": names, "input_types": input, "strict": schema["strict"] == true, "result": result, "compact": compact, "store": m["store"] == true, "previous": m["previous_response_id"], "parallel": parallel}
	if trigger {
		meta["phase"] = "compact"
	} else if m["generate"] == false {
		meta["phase"] = "prewarm"
	} else if result || compact {
		meta["phase"] = "finish"
	} else if codex {
		meta["phase"] = "read"
		meta["tool"] = selected
	}
	id := "resp_sdk"
	if codex {
		id = fmt.Sprint("resp_cli_", meta["phase"])
	}
	if parallel {
		id = "resp_tools"
	}
	if m["generate"] == false {
		id = "resp_prewarm"
	}
	meta["response_id"] = id
	meta["results"] = fixtureToolResults(m["input"])
	s.record(meta)
	var events []wireMap
	emit := func(kind string, data wireMap) {
		data["type"] = kind
		data["sequence_number"] = len(events)
		events = append(events, data)
	}
	response := func(status string, output []wireMap, tokens wireMap) wireMap {
		return wireMap{"id": id, "object": "response", "created_at": 1700000000, "model": m["model"], "status": status, "output": output, "usage": tokens,
			"error": nil, "incomplete_details": nil, "tools": []any{}, "tool_choice": "auto", "parallel_tool_calls": true, "instructions": nil, "metadata": wireMap{}, "temperature": 1, "top_p": 1}
	}
	emit("response.created", wireMap{"response": response("in_progress", []wireMap{}, nil)})
	output := []wireMap{}
	tokens := responseTokens(35, 5)
	tool := func(call, name, arguments string) {
		idx := len(output)
		itemID := "fc_" + call
		item := func(status, args string) wireMap {
			item := wireMap{"type": "function_call", "id": itemID, "call_id": call, "name": name, "arguments": args, "status": status}
			if name == "mcp__fixture" {
				item["name"] = "read_sample"
				item["namespace"] = name
			}
			return item
		}
		emit("response.output_item.added", wireMap{"output_index": idx, "item": item("in_progress", "")})
		emit("response.function_call_arguments.delta", wireMap{"output_index": idx, "item_id": itemID, "delta": arguments})
		completed := item("completed", arguments)
		emit("response.function_call_arguments.done", wireMap{"output_index": idx, "item_id": itemID, "arguments": arguments, "name": completed["name"]})
		emit("response.output_item.done", wireMap{"output_index": idx, "item": completed})
		output = append(output, completed)
	}
	switch {
	case m["generate"] == false:
		tokens = responseTokens(0, 0)
	case trigger:
		item := wireMap{"type": "compaction", "id": "cmp_fixture", "encrypted_content": "opaque_fixture_314159"}
		emit("response.output_item.added", wireMap{"output_index": 0, "item": item})
		emit("response.output_item.done", wireMap{"output_index": 0, "item": item})
		output = append(output, item)
	case codex && !result && !compact && selected != "" && !slices.Contains(input, "function_call_output"):
		tool("call_sample", selected, "{}")
		tokens = responseTokens(32000, 32)
	case parallel:
		tool("c1", "read_sample", `{"slot":1}`)
		tool("c2", "read_sample", `{"slot":2}`)
	default:
		text := `{"ok":true}`
		if result || compact {
			text = "fixture-314159"
		}
		part := func(text string) wireMap {
			return wireMap{"type": "output_text", "text": text, "annotations": []any{}, "logprobs": []any{}}
		}
		item := func(status string, content []any) wireMap {
			return wireMap{"type": "message", "id": "msg_result", "role": "assistant", "status": status, "content": content}
		}
		emit("response.output_item.added", wireMap{"output_index": 0, "item": item("in_progress", []any{})})
		emit("response.content_part.added", wireMap{"item_id": "msg_result", "output_index": 0, "content_index": 0, "part": part("")})
		emit("response.output_text.delta", wireMap{"item_id": "msg_result", "output_index": 0, "content_index": 0, "delta": text, "logprobs": []any{}})
		emit("response.output_text.done", wireMap{"item_id": "msg_result", "output_index": 0, "content_index": 0, "text": text, "logprobs": []any{}})
		emit("response.content_part.done", wireMap{"item_id": "msg_result", "output_index": 0, "content_index": 0, "part": part(text)})
		completed := item("completed", []any{part(text)})
		emit("response.output_item.done", wireMap{"output_index": 0, "item": completed})
		output = append(output, completed)
	}
	emit("response.completed", wireMap{"response": response("completed", output, tokens)})
	return events
}

func fixtureToolResults(items any) []string {
	list, _ := items.([]any)
	var ids []string
	for _, v := range list {
		item, _ := v.(wireMap)
		key := "tool_call_id"
		if item["type"] == "function_call_output" {
			key = "call_id"
		}
		id, _ := item[key].(string)
		if id == "c1" || id == "c2" || id == "call_sample" {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *protocolStub) chat(w http.ResponseWriter, m wireMap) {
	schema, _ := m["response_format"].(wireMap)
	format, _ := schema["json_schema"].(wireMap)
	tools, _ := m["tools"].([]any)
	messages, _ := json.Marshal(m["messages"])
	parallel := len(tools) > 0 && m["parallel_tool_calls"] == true && !bytes.Contains(messages, []byte("tool_call_id"))
	s.record(wireMap{"side": "upstream", "op": "chat", "model": m["model"], "results": fixtureToolResults(m["messages"]), "stream": m["stream"] == true, "strict": format["strict"] == true, "parallel": parallel})
	message := wireMap{"role": "assistant", "content": `{"ok":true}`}
	finish := "stop"
	if parallel {
		calls := []wireMap{}
		for i := 1; i <= 2; i++ {
			calls = append(calls, wireMap{"id": fmt.Sprintf("c%d", i), "type": "function", "function": wireMap{"name": "read_sample", "arguments": fmt.Sprintf(`{"slot":%d}`, i)}})
		}
		message = wireMap{"role": "assistant", "content": nil, "tool_calls": calls}
		finish = "tool_calls"
	}
	tokens := wireMap{"prompt_tokens": 15, "completion_tokens": 5, "total_tokens": 20}
	if m["stream"] == true {
		chunk := func(choices []wireMap, usage any) wireMap {
			return wireMap{"id": "chatcmpl_fixture", "model": m["model"], "created": 1700000000, "object": "chat.completion.chunk", "choices": choices, "usage": usage}
		}
		if calls, ok := message["tool_calls"].([]wireMap); ok {
			for i := range calls {
				calls[i]["index"] = i
			}
		}
		events := []wireMap{chunk([]wireMap{{"index": 0, "delta": message, "finish_reason": nil}}, nil), chunk([]wireMap{{"index": 0, "delta": wireMap{}, "finish_reason": finish}}, nil), chunk([]wireMap{}, tokens)}
		fixtureStream(w, events)
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	_ = json.NewEncoder(w).Encode(wireMap{"id": "chatcmpl_fixture", "model": m["model"], "object": "chat.completion", "created": 1700000000, "choices": []wireMap{{"index": 0, "message": message, "finish_reason": finish}}, "usage": tokens})
}

func (s *protocolStub) messages(w http.ResponseWriter, m wireMap) {
	raw, _ := json.Marshal(m["messages"])
	contains := func(s string) bool { return bytes.Contains(raw, []byte(s)) }
	result := contains("tool_result") && contains("tool_sample") && contains("fixture-314159")
	tool := (contains("LOCAL_CLAUDE_READ") || contains("LOCAL_ANTHROPIC_TOOL")) && !result
	signature := contains("signature-A")
	phase, text := "answer", "fixture-314159"
	stop := "end_turn"
	switch {
	case tool:
		phase, stop = "read", "tool_use"
	case result:
		phase = "finish"
	case contains("LOCAL_CLAUDE_MULTI_2") && contains("fixture-turn-1"):
		phase, text = "second", "fixture-turn-2"
	case contains("LOCAL_CLAUDE_MULTI_1"):
		phase, text = "first", "fixture-turn-1"
	case contains("LOCAL_CLAUDE_LONG") && len(raw) > 32000:
		phase, text = "long", "fixture-long"
	case contains("LOCAL_ANTHROPIC_BLOCK"):
		phase, stop, text = "blocked", "refusal", "refused"
	}
	s.record(wireMap{"side": "upstream", "op": "messages", "model": m["model"], "stream": m["stream"] == true, "phase": phase, "result": result, "image": contains("image/png"), "signature": signature, "length": len(raw)})
	blocks := []wireMap{{"type": "text", "text": text}}
	if tool {
		blocks = []wireMap{{"type": "thinking", "thinking": "one read", "signature": "signature-A"}, {"type": "tool_use", "id": "tool_sample", "name": "Read", "input": wireMap{"file_path": s.project}}}
	}
	msg := func(content []wireMap, finish any) wireMap {
		return wireMap{
			"id": "msg_fixture", "type": "message", "role": "assistant", "model": m["model"], "content": content, "stop_reason": finish, "stop_sequence": nil,
			"usage": wireMap{"input_tokens": 24, "output_tokens": 8, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0},
		}
	}
	if m["stream"] != true {
		_ = json.NewEncoder(w).Encode(msg(blocks, stop))
		return
	}
	events := []wireMap{{"type": "message_start", "message": msg([]wireMap{}, nil)}}
	for index, block := range blocks {
		start := wireMap{"type": block["type"]}
		var deltas []wireMap
		switch block["type"] {
		case "text":
			start["text"] = ""
			deltas = []wireMap{{"type": "text_delta", "text": text}}
		case "thinking":
			start["thinking"] = ""
			deltas = []wireMap{{"type": "thinking_delta", "thinking": block["thinking"]}, {"type": "signature_delta", "signature": block["signature"]}}
		case "tool_use":
			start["id"], start["name"], start["input"] = block["id"], block["name"], wireMap{}
			input, _ := json.Marshal(block["input"])
			deltas = []wireMap{{"type": "input_json_delta", "partial_json": string(input)}}
		}
		events = append(events, wireMap{"type": "content_block_start", "index": index, "content_block": start})
		for _, delta := range deltas {
			events = append(events, wireMap{"type": "content_block_delta", "index": index, "delta": delta})
		}
		events = append(events, wireMap{"type": "content_block_stop", "index": index})
	}
	events = append(events, wireMap{"type": "message_delta", "delta": wireMap{"stop_reason": stop, "stop_sequence": nil}, "usage": wireMap{"output_tokens": 8}}, wireMap{"type": "message_stop"})
	fixtureStream(w, events)
}

func (s *protocolStub) gemini(w http.ResponseWriter, m wireMap, stream bool) {
	raw, _ := json.Marshal(m["contents"])
	contains := func(s string) bool { return bytes.Contains(raw, []byte(s)) }
	result := contains("functionResponse") && contains("read_sample")
	tools := contains("LOCAL_GEMINI_TOOL") && !result
	block := contains("LOCAL_GEMINI_BLOCK")
	s.record(wireMap{"side": "upstream", "op": "gemini", "stream": stream, "image": contains("image/png"), "result": result, "signature": contains("c2lnbmF0dXJl"), "tool": tools, "blocked": block})
	part := wireMap{"text": "fixture-314159", "thoughtSignature": "c2lnbmF0dXJl"}
	if tools {
		part = wireMap{"functionCall": wireMap{"name": "read_sample", "args": wireMap{"slot": 1}}, "thoughtSignature": "c2lnbmF0dXJl"}
	}
	res := wireMap{"modelVersion": "gemini-2.5-flash", "responseId": "gemini_fixture", "usageMetadata": wireMap{"promptTokenCount": 21, "candidatesTokenCount": 5, "totalTokenCount": 26}}
	if block {
		res["promptFeedback"] = wireMap{"blockReason": "SAFETY"}
	} else {
		res["candidates"] = []wireMap{{"index": 0, "content": wireMap{"role": "model", "parts": []wireMap{part}}, "finishReason": "STOP"}}
	}
	if stream {
		fixtureStream(w, []wireMap{res})
		return
	}
	_ = json.NewEncoder(w).Encode(res)
}
