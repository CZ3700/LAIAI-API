package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestP07ToolInterleave(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(fmt.Sprint("broken-", broken), func(t *testing.T) {
			srv, db := setupRelayServer(t)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for i, tc := range []struct {
					idx      int
					id, args string
				}{
					{0, "c1", `{"a":`}, {1, "c2", `{"b":`}, {1, "", `2}`}, {0, "", `1}`},
				} {
					if i == 3 && broken {
						continue
					}
					fn := map[string]any{"arguments": tc.args}
					if tc.id != "" {
						fn["name"] = "lookup"
					}
					b, _ := json.Marshal(map[string]any{"id": "chatcmpl-1", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": tc.idx, "id": tc.id, "type": "function", "function": fn}}}}}})
					fmt.Fprintf(w, "data: %s\n\n", b)
				}
				fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"why\",\"content\":\"ok\"},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":3}}\n\ndata: [DONE]\n\n")
			}))
			defer up.Close()
			setupChannelAndPrice(t, srv, up.URL)
			key, _ := seedUserWithCredit(t, srv, "interleave@example.com", "10")
			w, _ := srv.do(t, "POST", "/v1/responses", key, map[string]any{"model": "test-model", "stream": true, "input": "go"})
			events := decodeProtocolEvents(t, w.Body.String())
			if w.Code != 200 || len(events) == 0 {
				t.Fatalf("stream %d events=%d", w.Code, len(events))
			}
			last := events[len(events)-1]
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			if broken {
				if last["type"] != "response.failed" || inv.Status == "success" || strings.Contains(w.Body.String(), "response.completed") {
					t.Fatalf("broken calls marked complete %v %v", last, inv.Status)
				}
				return
			}
			if last["type"] != "response.completed" || inv.Status != "success" {
				t.Fatalf("missing completion %v %s", last, inv.Status)
			}
			out := last["response"].(map[string]any)["output"].([]any)
			if len(out) != 4 {
				t.Fatalf("expected 2 calls, reasoning and text: %v", out)
			}
			for i, expect := range []string{`{"a":1}`, `{"b":2}`} {
				item := out[i].(map[string]any)
				if item["type"] != "function_call" || item["name"] != "lookup" || item["call_id"] != fmt.Sprint("c", i+1) || item["arguments"] != expect {
					t.Errorf("out[%d]=%v", i, item)
				}
			}
			if out[2].(map[string]any)["type"] != "reasoning" || out[3].(map[string]any)["content"].([]any)[0].(map[string]any)["text"] != "ok" {
				t.Fatalf("reasoning mixed into text: %v", out)
			}
		})
	}
}

func TestP07StrictSchema(t *testing.T) {
	srv, _ := setupRelayServer(t)
	up, last := captureUpstream(t, protocolChatOK)
	setupChannelAndPrice(t, srv, up.URL)
	key, _ := seedUserWithCredit(t, srv, "schema@example.com", "10")
	schema := map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "integer"}}, "required": []any{"x"}, "additionalProperties": false}
	for _, strict := range []bool{true, false} {
		m := map[string]any{"model": "test-model", "input": "go", "tools": []any{map[string]any{"type": "function", "name": "lookup", "strict": strict, "parameters": schema}}, "tool_choice": map[string]any{"type": "function", "name": "lookup"}, "parallel_tool_calls": false, "text": map[string]any{"format": map[string]any{"type": "json_schema", "name": "sample", "schema": schema, "strict": strict}}}
		w, _ := srv.do(t, "POST", "/v1/responses", key, m)
		got := last.Load().(map[string]any)
		if w.Code != 200 || got["parallel_tool_calls"] != false || got["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)["strict"] != strict || !reflect.DeepEqual(got["tool_choice"], map[string]any{"type": "function", "function": map[string]any{"name": "lookup"}}) || !reflect.DeepEqual(got["response_format"], map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "sample", "strict": strict, "schema": schema}}) {
			t.Errorf("schema/choice changed %d %v", w.Code, got)
		}
	}
}

func TestP07MultimodalBlocks(t *testing.T) {
	srv, _ := setupRelayServer(t)
	up, last := captureUpstream(t, protocolChatOK)
	setupChannelAndPrice(t, srv, up.URL)
	key, _ := seedUserWithCredit(t, srv, "blocks@example.com", "10")
	image := map[string]any{"type": "input_image", "image_url": "https://example.invalid/image", "detail": "high"}
	parts := []any{map[string]any{"type": "output_text", "text": "left"}, image, map[string]any{"type": "output_text", "text": "right"}}
	input := []any{
		map[string]any{"role": "assistant", "content": parts},
		map[string]any{"type": "function_call", "call_id": "c1", "name": "lookup", "arguments": "{}"},
		map[string]any{"type": "function_call", "call_id": "c2", "name": "lookup", "arguments": "{}"},
		map[string]any{"type": "function_call_output", "call_id": "c2", "output": "two"},
		map[string]any{"type": "function_call_output", "call_id": "c1", "output": "one"},
	}
	w, _ := srv.do(t, "POST", "/v1/responses", key, map[string]any{"model": "test-model", "input": input})
	if w.Code != 200 {
		t.Fatalf("blocks status %d", w.Code)
	}
	msgs := last.Load().(map[string]any)["messages"].([]any)
	want := []any{map[string]any{"type": "text", "text": "left"}, map[string]any{"type": "image_url", "image_url": map[string]any{"url": image["image_url"], "detail": "high"}}, map[string]any{"type": "text", "text": "right"}}
	if len(msgs) != 3 || !reflect.DeepEqual(msgs[0].(map[string]any)["content"], want) || len(msgs[0].(map[string]any)["tool_calls"].([]any)) != 2 || msgs[1].(map[string]any)["tool_call_id"] != "c2" || msgs[2].(map[string]any)["tool_call_id"] != "c1" {
		t.Fatalf("changed blocks %v", msgs)
	}
	for _, tc := range []struct {
		item  any
		param string
	}{
		{map[string]any{"type": "function_call_output", "output": "missing"}, "input[1].call_id"},
		{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_audio", "data": "sample"}}}, "input[1].content[0].type"},
		{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_file", "file_id": "file_1"}}}, "input[1].content[0].type"},
		{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_image", "file_id": "file_1"}}}, "input[1].content[0].file_id"},
	} {
		last.Store(map[string]any{})
		w, out := srv.do(t, "POST", "/v1/responses", key, map[string]any{"model": "test-model", "input": []any{map[string]any{"role": "user", "content": "hi"}, tc.item}})
		e, _ := out["error"].(map[string]any)
		if w.Code != 400 || e["param"] != tc.param || len(last.Load().(map[string]any)) != 0 {
			t.Errorf("%s got %d %v sent=%v", tc.param, w.Code, e, last.Load())
		}
	}
}

func TestP07NativeToolConsistency(t *testing.T) {
	type object = map[string]any
	for _, issue := range []string{"complete", "switched-index", "changed-call", "changed-done", "changed-terminal", "repeated-done", "dangling", "truncated", "reused-call", "missing-index", "late-delta"} {
		t.Run(issue, func(t *testing.T) {
			build := func(i int, args string) object {
				return object{"type": "function_call", "id": fmt.Sprint("item_", i), "name": "lookup", "call_id": fmt.Sprint("c", i), "arguments": args}
			}
			delta := func(i int, text string) object {
				return object{"type": "response.function_call_arguments.delta", "output_index": i, "item_id": fmt.Sprint("item_", i), "delta": text}
			}
			done := func(i int, text string) object {
				return object{"type": "response.function_call_arguments.done", "output_index": i, "item_id": fmt.Sprint("item_", i), "arguments": text}
			}
			arg0, arg1 := "{\"n\":1}", "{\"n\":2}"
			items := []object{build(0, arg0), build(1, arg1)}
			events := []object{
				{"type": "response.created", "response": object{"id": "resp_tools", "object": "response", "status": "in_progress"}},
				{"type": "response.output_item.added", "output_index": 0, "item": build(0, "")},
				{"type": "response.output_item.added", "output_index": 1, "item": build(1, "")},
				delta(0, "{\"n\":"), delta(1, "{\"n\":"), delta(1, "2}"), done(1, arg1), delta(0, "1}"), done(0, arg0),
				{"type": "response.output_item.done", "output_index": 1, "item": build(1, arg1)},
				{"type": "response.output_item.done", "output_index": 0, "item": build(0, arg0)},
			}
			switch issue {
			case "switched-index":
				events[3]["output_index"] = 1
			case "changed-call":
				events[9]["item"].(object)["call_id"] = "other"
			case "changed-done":
				events[9]["item"].(object)["arguments"] = arg0
			case "changed-terminal":
				items[0]["arguments"] = arg1
			case "repeated-done":
				events = append(events, done(1, arg1))
			case "dangling":
				items = items[:1]
			case "truncated":
				events[7]["delta"] = "1"
			case "reused-call":
				items[1]["call_id"] = "c0"
			case "missing-index":
				delete(events[3], "output_index")
			case "late-delta":
				events = append(events, delta(0, arg0))
			}
			events = append(events, object{"type": "response.completed", "response": object{"id": "resp_tools", "object": "response", "status": "completed", "output": items, "usage": object{"input_tokens": 8, "output_tokens": 5}}})
			var body strings.Builder
			for seq, ev := range events {
				ev["sequence_number"] = seq
				payload, err := json.Marshal(ev)
				if err != nil {
					t.Fatal(err)
				}
				fmt.Fprintf(&body, "data: %s\n\n", payload)
			}
			srv, db := setupRelayServer(t)
			key, _ := seedUserWithCredit(t, srv, "arguments@example.com", "10")
			up, _ := captureResponsesUpstream(t, body.String(), "text/event-stream")
			setupResponsesChannel(t, srv, up.URL)
			testProfile(t, srv, up.URL, responsesProfile("responses", "stream", "tools"))
			w, _ := srv.do(t, "POST", "/v1/responses", key, object{"model": "test-model", "input": "go", "stream": true})
			got := decodeProtocolEvents(t, w.Body.String())
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			if len(got) == 0 || w.Code != 200 {
				t.Fatalf("empty stream, status=%d", w.Code)
			}
			end := got[len(got)-1]
			if issue == "complete" {
				if end["type"] != "response.completed" || inv.Status != "success" || len(got) != len(events) {
					t.Fatalf("valid stream rejected: %v", end)
				}
				output := end["response"].(object)["output"].([]any)
				if len(output) != 2 || !reflect.DeepEqual(output[0], items[0]) || !reflect.DeepEqual(output[1], items[1]) {
					t.Errorf("output changed %v", output)
				}
			} else if end["type"] != "response.failed" || strings.Contains(w.Body.String(), "response.completed") || inv.Status == "success" {
				t.Errorf("tool mismatch accepted: terminal=%s invocation=%s", end["type"], inv.Status)
			}
		})
	}
}
