package server

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func reverseFrames(events ...string) string {
	var result strings.Builder
	for _, event := range events {
		for _, line := range strings.Split(event, "\n") {
			fmt.Fprintf(&result, "data: %s\n", line)
		}
		result.WriteString("\n")
	}
	return result.String()
}

const reverseCreated = `{"type":"response.created","response":{"id":"resp_a","object":"response","status":"in_progress"}}`
const reverseTool = `{"type":"function_call","name":"lookup","id":"item_a","call_id":"c1","arguments":"{}"}`
const reverseAdded = `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"item_a","name":"lookup","call_id":"c1","arguments":""}}`
const reverseFragment = `{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"item_a","delta":"{"}`
const reverseRest = `{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"item_a","delta":"}"}`
const reverseRefusal = `{"type":"message","role":"assistant","id":"msg_a","content":[{"type":"refusal","refusal":"do_not_answer"}]}`

func reverseResponse(items ...string) string {
	return `{"id":"resp_a","object":"response","status":"completed","output":[` + strings.Join(items, ",") + `],"usage":{"input_tokens":5,"output_tokens":4,"total_tokens":9,"output_tokens_details":{"reasoning_tokens":2}}}`
}

func reverseEnd(items ...string) string {
	return `{"type":"response.completed","response":` + reverseResponse(items...) + `}`
}

func reverseIncomplete(items ...string) string {
	return strings.NewReplacer("response.completed", "response.incomplete", `"status":"completed"`, `"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}`).Replace(reverseEnd(items...))
}

func TestP07InvalidResponsesToChat(t *testing.T) {
	partial := reverseFrames(reverseCreated, reverseAdded, reverseFragment)
	full := partial + reverseFrames(reverseRest)
	done := reverseFrames(reverseEnd(reverseTool))
	for _, tc := range []struct{ name, wire string }{
		{"failed", `{"id":"resp_a","object":"response","status":"failed","error":{"message":"private_marker"},"output":[]}`},
		{"cancelled", strings.Replace(reverseResponse(reverseTool), "completed", "cancelled", 1)},
		{"missing_call_id", reverseResponse(strings.Replace(reverseTool, `"call_id":"c1",`, "", 1))},
		{"bad_arguments", reverseResponse(strings.Replace(reverseTool, "{}", "{", 1))},
		{"wrong_arguments", reverseResponse(strings.Replace(reverseTool, "{}", "[]", 1))},
		{"unknown_tool", reverseResponse(`{"type":"custom_tool_call","id":"item_c","call_id":"c1","name":"lookup","input":"echo a"}`)},
		{"conflicting_status", strings.Replace(reverseResponse(reverseTool), `"output":`, `"incomplete_details":{"reason":"max_output_tokens"},"output":`, 1)},
		{"duplicate_call", reverseResponse(reverseTool, strings.Replace(reverseTool, "item_a", "item_b", 1))},
		{"invalid_usage", strings.Replace(reverseResponse(reverseTool), `"total_tokens":9`, `"total_tokens":6`, 1)},
		{"truncated", partial},
		{"incomplete_tool_changed", full + reverseFrames(reverseIncomplete(strings.Replace(reverseTool, "c1", "c2", 1)))},
		{"incomplete_duplicate_call", full + reverseFrames(reverseIncomplete(reverseTool, strings.Replace(reverseTool, "item_a", "item_b", 1)))},
		{"incomplete_text_changed", reverseFrames(reverseCreated, `{"type":"response.refusal.delta","item_id":"msg_a","output_index":0,"delta":"another_value"}`, reverseIncomplete(reverseRefusal))},
		{"done_failed", full + reverseFrames(`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","name":"lookup","id":"item_a","call_id":"c1","arguments":"{}","status":"failed"}}`) + done},
		{"added_mismatched_call", strings.Replace(full+done, `"item":`, `"call_id":"c2","item":`, 1)},
		{"reasoning_id_changed", reverseFrames(reverseCreated, `{"type":"response.reasoning_summary_text.delta","item_id":"r1","output_index":0,"delta":"checked"}`, reverseEnd(`{"type":"reasoning","id":"r2","summary":[{"type":"summary_text","text":"checked"}]}`))},
		{"reasoning_replaced", reverseFrames(reverseCreated, `{"type":"response.reasoning_summary_text.delta","item_id":"r1","output_index":0,"delta":"checked"}`, reverseEnd(reverseRefusal))},
		{"no_terminal", full},
		{"cancelled_event", full + reverseFrames(`{"type":"response.cancelled","response":{"id":"resp_a","status":"cancelled","output":[]}}`)},
		{"truncated_arguments", partial + done},
		{"truncated_legacy", partial + reverseFrames(`{"type":"response.completed","response":{"id":"resp_a"}}`)},
		{"changed_item", full + strings.Replace(done, "item_a", "item_b", 1)},
		{"changed_call", full + strings.Replace(done, "c1", "c2", 1)},
		{"missing_stream_call_id", strings.Replace(full+done, `"call_id":"c1",`, "", 1)},
		{"changed_index", strings.Replace(full+done, `"output_index":0`, `"output_index":1`, 1)},
		{"changed_response", full + strings.Replace(done, "resp_a", "resp_b", 1)},
		{"changed_name", full + strings.Replace(done, "lookup", "update", 1)},
		{"changed_fragment_id", strings.Replace(full+done, `"item_id":"item_a"`, `"item_id":"item_b"`, 1)},
		{"changed_fragment_call_id", strings.Replace(full+done, `"item_id":`, `"call_id":"c2","item_id":`, 1)},
		{"changed_fragment_response_id", strings.Replace(full+done, `"item_id":`, `"response_id":"resp_b","item_id":`, 1)},
		{"unknown_item", reverseFrames(reverseCreated, reverseFragment, reverseRest) + done},
		{"changed_status", full + strings.Replace(done, `"status":"completed"`, `"status":"incomplete"`, 1)},
		{"double_terminal", full + done + done},
		{"after_terminal", full + done + reverseFrames(reverseFragment)},
		{"truncated_frame", full + done + "data: {"},
		{"conflicting_event", full + "event: response.failed\n" + done},
		{"refusal_replaced", reverseFrames(reverseCreated, `{"type":"response.refusal.delta","item_id":"msg_a","output_index":0,"delta":"different"}`, reverseEnd(reverseRefusal))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := setupRelayServer(t)
			stream := strings.HasPrefix(tc.wire, "data:")
			media := "application/json"
			if stream {
				media = "text/event-stream"
			}
			up, _ := captureResponsesUpstream(t, tc.wire, media)
			setupResponsesChannel(t, s, up.URL)
			key, _ := seedUserWithCredit(t, s, "bad-response@example.com", "20")
			w, _ := s.do(t, "POST", "/v1/chat/completions", key, wireMap{"model": "test-model", "stream": stream, "messages": []any{wireMap{"role": "user", "content": "go"}}})
			log := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			body := w.Body.String()
			if log.Status == "success" || strings.Contains(body, "[DONE]") || !strings.Contains(body, "error") || strings.Contains(body, `"finish_reason":"tool_calls"`) || strings.Contains(body, `"finish_reason":"stop"`) || strings.Contains(body, "private_marker") {
				t.Errorf("invalid response status=%d log=%s wire=%s", w.Code, log.Status, body)
			}
		})
	}
}

func TestP07ResponsesToChatSemantics(t *testing.T) {
	itemB := strings.NewReplacer("item_a", "item_b", "c1", "c2", "{}", `{\"x\":2}`).Replace(reverseTool)
	reason := `{"type":"reasoning","id":"r1","summary":[{"type":"summary_text","text":"checked"}]}`
	for _, tc := range []struct {
		name, wire    string
		stream, tools bool
	}{
		{"json", reverseResponse(reverseRefusal, reason), false, false},
		{"snapshot", reverseFrames(reverseEnd(reverseRefusal, reason)), true, false},
		{"refusal", reverseFrames(reverseCreated, `{"type":"response.refusal.delta","output_index":0,
"item_id":"msg_a","content_index":0,"delta":"do_not_answer"}`, `{"type":"response.refusal.done","output_index":0,"item_id":"msg_a","content_index":0,"refusal":"do_not_answer"}`, `{"type":"response.reasoning_summary_text.delta","output_index":1,"item_id":"r1","delta":"checked"}`, reverseEnd(reverseRefusal, reason)), true, false},
		{"tools", reverseFrames(reverseCreated, reverseAdded, strings.NewReplacer("item_a", "item_b", "c1", "c2", `"output_index":0`, `"output_index":1`).Replace(reverseAdded), reverseFragment, `{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"item_b","delta":"{\"x\":2}"}`, reverseRest, reverseEnd(reverseTool, itemB)), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := setupRelayServer(t)
			media := "application/json"
			if tc.stream {
				media = "text/event-stream"
			}
			up, _ := captureResponsesUpstream(t, tc.wire, media)
			setupResponsesChannel(t, s, up.URL)
			key, _ := seedUserWithCredit(t, s, "reverse-fields@example.com", "20")
			w, out := s.do(t, "POST", "/v1/chat/completions", key, wireMap{"model": "test-model", "stream": tc.stream, "messages": []any{wireMap{"role": "user", "content": "go"}}})
			log := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			if log.Status != "success" || w.Code != 200 {
				t.Fatalf("HTTP=%d log=%s %s", w.Code, log.Status, w.Body)
			}
			var frames []wireMap
			if !tc.stream {
				frames = []wireMap{out}
			} else {
				for _, line := range strings.Split(w.Body.String(), "\n") {
					payload, ok := strings.CutPrefix(line, "data: ")
					if !ok || payload == "[DONE]" {
						continue
					}
					var frame wireMap
					if err := json.Unmarshal([]byte(payload), &frame); err != nil {
						t.Fatal(err)
					}
					frames = append(frames, frame)
				}
				if strings.Count(w.Body.String(), "data: [DONE]") != 1 {
					t.Fatalf("terminal %s", w.Body)
				}
			}
			var refusal, reasoning, finish string
			ids, args := map[int]string{}, map[int]string{}
			for _, frame := range frames {
				if frame["id"] != "chatcmpl-a" {
					t.Fatalf("switched id %v", frame)
				}
				choice := frame["choices"].([]any)[0].(wireMap)
				if f, _ := choice["finish_reason"].(string); f != "" {
					finish += f
				}
				msg, _ := choice["message"].(wireMap)
				if tc.stream {
					msg, _ = choice["delta"].(wireMap)
				}
				if v, _ := msg["refusal"].(string); v != "" {
					refusal += v
				}
				if v, _ := msg["reasoning_content"].(string); v != "" {
					reasoning += v
				}
				calls, _ := msg["tool_calls"].([]any)
				for _, v := range calls {
					call := v.(wireMap)
					i := int(call["index"].(float64))
					if id, _ := call["id"].(string); id != "" {
						ids[i] += id
					}
					fn := call["function"].(wireMap)
					if a, _ := fn["arguments"].(string); a != "" {
						args[i] += a
					}
				}
			}
			if tc.tools {
				if !reflect.DeepEqual(ids, map[int]string{0: "c1", 1: "c2"}) || !reflect.DeepEqual(args, map[int]string{0: "{}", 1: `{"x":2}`}) || finish != "tool_calls" {
					t.Errorf("tools %v %v finish=%s %s", ids, args, finish, w.Body)
				}
			} else if refusal != "do_not_answer" || reasoning != "checked" || finish != "stop" {
				t.Errorf("refusal=%q reasoning=%q finish=%s %s", refusal, reasoning, finish, w.Body)
			}
			u, _ := frames[len(frames)-1]["usage"].(wireMap)
			d, _ := u["completion_tokens_details"].(wireMap)
			if u["total_tokens"] != float64(9) || d["reasoning_tokens"] != float64(2) {
				t.Errorf("usage=%v", u)
			}
		})
	}
}

func TestP07PartialRefusalToChat(t *testing.T) {
	s, _ := setupRelayServer(t)
	item := strings.Replace(reverseRefusal, `"type":"message"`, `"type":"message","status":"incomplete"`, 1)
	wire := reverseFrames(reverseCreated, `{"type":"response.refusal.delta","item_id":"msg_a","output_index":0,"delta":"do_not_answer"}`, reverseIncomplete(item))
	up, _ := captureResponsesUpstream(t, wire, "text/event-stream")
	setupResponsesChannel(t, s, up.URL)
	key, _ := seedUserWithCredit(t, s, "reverse-partial@example.com", "20")
	w, _ := s.do(t, "POST", "/v1/chat/completions", key, wireMap{"model": "test-model", "stream": true, "messages": []any{wireMap{"role": "user", "content": "go"}}})
	body := w.Body.String()
	if w.Code != 200 || strings.Count(body, `"refusal":"do_not_answer"`) != 1 || !strings.Contains(body, `"finish_reason":"length"`) || strings.Count(body, "data: [DONE]") != 1 || !strings.Contains(body, `"total_tokens":9`) {
		t.Fatalf("truncated refusal lost its usage or terminal: %s", body)
	}
}
