package server

import (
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
	"sync/atomic"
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
	registration := &enrollmentFixture{auth: "synthetic-upstream", downstream: stub}
	upstream := httptest.NewServer(registration)
	defer upstream.Close()
	gw, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, gw, "fixture@example.com", "500")
	clientChannel(t, gw, "openai-responses", "gpt-4o-mini", upstream.URL+"/v1")
	clientChannel(t, gw, "openai", "gpt-4o", upstream.URL+"/chat/v1")
	clientChannel(t, gw, "anthropic", "claude-sonnet-4-5-20250929", upstream.URL+"/anthropic/v1")
	clientChannel(t, gw, "gemini", "gemini-2.5-flash", upstream.URL+"/v1beta")
	registration.business.Store(true)
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: fixtureGateway(t, gw, stub, key)}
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
	ledgerRows := 0
	for {
		select {
		case err := <-stopped:
			t.Fatal(err)
		case <-ticker.C:
			if stub.gatewaySockets.Load() > 0 {
				ledgerRows, err = publishClientLedger(dir, gw, ledgerRows)
				if err != nil {
					t.Fatal(err)
				}
			}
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
	upstreamSockets, gatewaySockets atomic.Uint64
	mu                              sync.Mutex
	trace                           io.Writer
	project                         string
}

func (s *protocolStub) record(meta wireMap) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = json.NewEncoder(s.trace).Encode(meta)
}
func (s *protocolStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer synthetic-upstream" && r.Header.Get("x-api-key") != "synthetic-upstream" && r.Header.Get("x-goog-api-key") != "synthetic-upstream" && r.URL.Query().Get("key") != "synthetic-upstream" {
		w.Header().Set("Content-Type", "application/json")
		s.record(wireMap{"side": "upstream", "op": "denied", "terminal": "unauthorized"})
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
		socket := s.upstreamSockets.Add(1)
		for {
			var m wireMap
			_ = c.SetReadDeadline(time.Now().Add(60 * time.Second))
			if err := c.ReadJSON(&m); err != nil {
				return
			}
			if m["type"] != "response.create" {
				return
			}
			events := s.responseOnSocket(m, "ws", socket)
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
		s.record(wireMap{"side": "upstream", "op": "compact", "terminal": "compacted", "fields": fixtureFields(m), "result": result})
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
		proof := inspectAnthropicWire(m, s.project)
		s.record(wireMap{"side": "upstream", "op": "count_tokens", "terminal": "counted", "image": proof.image, "declared": proof.declared})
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
		if kind == "function_call_output" && item["call_id"] == "call_sample" && fixedSample(item["output"]) {
			result = true
		}
		if kind == "compaction" && item["encrypted_content"] == "opaque_fixture_314159" {
			compact = true
		}
	}
	return kinds, result, compact
}

func (s *protocolStub) response(m wireMap, transport string) []wireMap {
	return s.responseOnSocket(m, transport, 0)
}

func (s *protocolStub) responseOnSocket(m wireMap, transport string, socket uint64) []wireMap {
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
	trigger := slices.Contains(input, "compaction_trigger")
	codex := trigger || selected != "" || compact || result
	parallel := m["parallel_tool_calls"] == true && len(tools) > 0 && !codex && !slices.Contains(input, "function_call_output")
	format, _ := m["text"].(wireMap)
	schema, _ := format["format"].(wireMap)
	meta := wireMap{"side": "upstream", "op": "responses", "transport": transport, "model": m["model"], "fields": fixtureFields(m), "tools": names, "input_types": input, "strict": schema["type"] == "json_schema" && strictReceipt(schema), "declared": declaredRead(tools, false), "terminal": "completed", "result": result, "compact": compact, "store": m["store"] == true, "previous": m["previous_response_id"], "parallel": parallel}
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
		// Split both same-name calls and interleave their arguments. Close in
		// reverse order. The terminal array still follows output_index.
		for i := 0; i < 2; i++ {
			id := fmt.Sprintf("c%d", i+1)
			item := wireMap{"type": "function_call", "id": "fc_" + id, "call_id": id, "name": "read_sample", "arguments": "", "status": "in_progress"}
			emit("response.output_item.added", wireMap{"output_index": i, "item": item})
			output = append(output, wireMap{"type": "function_call", "id": "fc_" + id, "call_id": id, "name": "read_sample", "arguments": fmt.Sprintf(`{"slot":%d}`, i+1), "status": "completed"})
		}
		for k, i := range []int{0, 1, 0, 1} {
			delta := `{"slot":`
			if k >= 2 {
				delta = fmt.Sprintf("%d}", i+1)
			}
			emit("response.function_call_arguments.delta", wireMap{"output_index": i, "item_id": output[i]["id"], "delta": delta})
		}
		for _, i := range []int{1, 0} {
			emit("response.function_call_arguments.done", wireMap{"output_index": i, "item_id": output[i]["id"], "arguments": output[i]["arguments"], "name": "read_sample"})
			emit("response.output_item.done", wireMap{"output_index": i, "item": output[i]})
		}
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
	terminal := response("completed", output, tokens)
	emit("response.completed", wireMap{"response": terminal})
	meta["terminal"] = terminal["status"]
	meta["output_items"] = len(output)
	for _, name := range []string{"input_tokens", "output_tokens", "total_tokens"} {
		meta[name] = tokens[name]
	}
	if socket > 0 {
		meta["socket_id"] = socket
		meta["generate"] = m["generate"]
		meta["prewarm_supported"] = transport == "ws" && m["type"] == "response.create"
	}
	s.record(meta)
	return events
}

// The SDK replays calls in their original order, then submits the matching
// results in reverse order. An ID in a tool result alone proves neither.
func fixtureToolResults(items any) []string {
	var ids []string
	calls := 0
	register := func(id any, fn wireMap) bool {
		calls++
		if calls > 2 || id != fmt.Sprintf("c%d", calls) || fn["name"] != "read_sample" || len(ids) > 0 {
			return false
		}
		var args map[string]int
		raw, _ := fn["arguments"].(string)
		return json.Unmarshal([]byte(raw), &args) == nil && len(args) == 1 && args["slot"] == calls
	}
	for _, v := range fixtureList(items) {
		item := fixtureMap(v)
		switch {
		case item["role"] == "assistant":
			for _, raw := range fixtureList(item["tool_calls"]) {
				call := fixtureMap(raw)
				if call["type"] != "function" || !register(call["id"], fixtureMap(call["function"])) {
					return nil
				}
			}
		case item["type"] == "function_call" && item["call_id"] != "call_sample":
			if !register(item["call_id"], item) {
				return nil
			}
		case item["type"] == "function_call_output" || item["role"] == "tool":
			key, field := "tool_call_id", "content"
			if item["type"] == "function_call_output" {
				key, field = "call_id", "output"
			}
			id, _ := item[key].(string)
			switch id {
			case "call_sample":
				if !fixedSample(item[field]) {
					return nil
				}
			case "c1", "c2":
				if calls != 2 || item[field] != id {
					return nil
				}
			default:
				return nil
			}
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *protocolStub) chat(w http.ResponseWriter, m wireMap) {
	schema, _ := m["response_format"].(wireMap)
	format, _ := schema["json_schema"].(wireMap)
	tools, _ := m["tools"].([]any)
	results := fixtureToolResults(m["messages"])
	parallel := len(tools) > 0 && m["parallel_tool_calls"] == true && len(results) == 0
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
	s.record(wireMap{"side": "upstream", "op": "chat", "model": m["model"], "results": results, "stream": m["stream"] == true, "strict": schema["type"] == "json_schema" && strictReceipt(format), "declared": declaredRead(tools, true), "parallel": parallel, "terminal": finish})
	tokens := wireMap{"prompt_tokens": 15, "completion_tokens": 5, "total_tokens": 20}
	if m["stream"] == true {
		chunk := func(choices []wireMap, usage any) wireMap {
			return wireMap{"id": "chatcmpl_fixture", "model": m["model"], "created": 1700000000, "object": "chat.completion.chunk", "choices": choices, "usage": usage}
		}
		var events []wireMap
		if calls, ok := message["tool_calls"].([]wireMap); ok {
			for k, i := range []int{0, 1, 0, 1} {
				call := wireMap{"index": i}
				if k < 2 {
					call["id"], call["type"] = calls[i]["id"], "function"
					call["function"] = wireMap{"name": "read_sample", "arguments": `{"slot":`}
				} else {
					call["function"] = wireMap{"arguments": fmt.Sprintf("%d}", i+1)}
				}
				delta := wireMap{"tool_calls": []wireMap{call}}
				if k == 0 {
					delta["role"] = "assistant"
				}
				events = append(events, chunk([]wireMap{{"index": 0, "delta": delta, "finish_reason": nil}}, nil))
			}
		} else {
			events = append(events, chunk([]wireMap{{"index": 0, "delta": message, "finish_reason": nil}}, nil))
		}
		events = append(events, chunk([]wireMap{{"index": 0, "delta": wireMap{}, "finish_reason": finish}}, nil), chunk([]wireMap{}, tokens))
		fixtureStream(w, events)
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	_ = json.NewEncoder(w).Encode(wireMap{"id": "chatcmpl_fixture", "model": m["model"], "object": "chat.completion", "created": 1700000000, "choices": []wireMap{{"index": 0, "message": message, "finish_reason": finish}}, "usage": tokens})
}

func (s *protocolStub) messages(w http.ResponseWriter, m wireMap) {
	raw, _ := json.Marshal(m["messages"])
	p := inspectAnthropicWire(m, s.project)
	phase, text, stop := "answer", "fixture-314159", "end_turn"
	switch {
	case p.result:
		phase = "finish"
	case p.read:
		phase, stop = "read", "tool_use"
	case p.second && p.history:
		phase, text = "second", "fixture-turn-2"
	case p.first:
		phase, text = "first", "fixture-turn-1"
	case p.long:
		phase, text = "long", "fixture-long"
	case p.blocked:
		phase, stop, text = "blocked", "refusal", "refused"
	}
	s.record(wireMap{"side": "upstream", "op": "messages", "model": m["model"], "stream": m["stream"] == true, "phase": phase, "result": p.result, "declared": p.declared, "tool": p.toolName, "image": p.image, "signature": p.signature, "length": len(raw), "terminal": stop})
	blocks := []wireMap{{"type": "text", "text": text}}
	if phase == "read" {
		blocks = []wireMap{{"type": "thinking", "thinking": "one read", "signature": "signature-A"}, {"type": "tool_use", "id": "tool_sample", "name": p.toolName, "input": p.toolArgs}}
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
	p := inspectGoogleWire(m)
	terminal := "STOP"
	if p.blocked {
		terminal = "SAFETY"
	}
	s.record(wireMap{"side": "upstream", "op": "gemini", "stream": stream, "image": p.image, "declared": p.declared, "result": p.result, "signature": p.signature, "tool": p.tool, "blocked": p.blocked, "terminal": terminal})
	part := wireMap{"text": "fixture-314159", "thoughtSignature": "c2lnbmF0dXJl"}
	if p.tool {
		part = wireMap{"functionCall": wireMap{"name": "read_sample", "args": wireMap{"slot": 1}}, "thoughtSignature": "c2lnbmF0dXJl"}
	}
	res := wireMap{"modelVersion": "gemini-2.5-flash", "responseId": "gemini_fixture", "usageMetadata": wireMap{"promptTokenCount": 21, "candidatesTokenCount": 5, "totalTokenCount": 26}}
	if p.blocked {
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
