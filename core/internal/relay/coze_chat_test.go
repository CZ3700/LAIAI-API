package relay

import (
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/forward"
)

func TestE05CozeBindingStrict(t *testing.T) {
	if ValidCozeBinding("123", `{"123":"123"}`) {
		t.Fatal("public bot identity")
	}
	for _, raw := range []string{
		`{"public":"0"}`, `{"public":"01"}`, `{"public":"1x"}`, `{"public":"123456789012345678901"}`,
		`{"public":3}`, `{"public":"1","public":"2"}`, `{"public":"1","*":"1"}`, `{"public":"1","re:x":"1"}`, `{"public":" 1"}`,
	} {
		if ValidCozeBinding("public", raw) {
			t.Errorf("accepted %s", raw)
		}
	}
	ch := &Channel{Provider: ProviderCozeChat, BaseURL: "https://api.coze.cn", Models: "public", ModelMapping: `{"public":"123"}`}
	ch.compile()
	if !ch.admitsFixedChat("public") || ch.admitsFixedChat("123") || ch.admitsFixedChat("unknown") {
		t.Fatal("model binding")
	}
	req := map[string]any{"model": "987", "messages": []any{map[string]any{"role": "user", "content": "hello"}}}
	if r, err := adapterForChannel(ch).buildRequest(t.Context(), ch, "fixture", req, false); r != nil || err == nil {
		t.Fatal("changed bot was dispatched")
	}
	ch.ModelMapping = `{"public":"987"}`
	if ch.admitsFixedChat("public") {
		t.Fatal("invalid mapping reused")
	}
}

func TestE05CozeEvents(t *testing.T) {
	const chat = `"id":"123","conversation_id":"456","bot_id":"789"`
	const msg = `"chat_id":"123","conversation_id":"456","bot_id":"789","content_type":"text","role":"assistant"`
	const answer = msg + `,"type":"answer","id":"888"`
	const created = chat + `,"status":"created"`
	const end = chat + `,"status":"completed","usage":{"input_count":3,"output_count":7,"token_count":10}`
	const full = answer + `,"content":"海面"`
	const verbose = msg + `,"type":"verbose","id":"999","content":"{\"msg_type\":\"generate_answer_finish\",\"data\":\"\"}"`
	const complete = "conversation.chat.completed"
	const done = "conversation.message.completed"
	const delta = "conversation.message.delta"
	const start = "conversation.chat.created"
	event := func(kind, body string) *protocolEvent {
		if kind != "done" {
			body = "{" + body + "}"
		}
		return &protocolEvent{name: []byte(kind), data: []byte(body)}
	}
	build := func(stream bool, frames ...*protocolEvent) (cozeReply, string) {
		t.Helper()
		s := cozeReply{appChatReply: appChatReply{model: "test", id: "public"}, bot: "789"}
		var content string
		for _, ev := range frames {
			c, err := s.project(ev, stream)
			if err != nil {
				t.Fatalf("valid %s: %v", ev.name, err)
			}
			content += string(c.data)
		}
		return s, content
	}
	opened := event(start, created)
	part := event(delta, answer+`,"content":"海"`)
	rest := event(delta, answer+`,"content":"面"`)
	last := event(done, full)
	closeChat := event(complete, end)
	stop := event("done", `"[DONE]"`)
	for _, stream := range []bool{false, true} {
		for _, pre := range [][]*protocolEvent{{opened}, {opened, part, rest}} {
			s, out := build(stream, append(pre, last, event(done, verbose), closeChat, stop)...)
			if !s.done || strings.Count(out, "海") != 1 || strings.Count(out, "面") != 1 || strings.Count(out, `"finish_reason":"stop"`) != 1 || strings.Count(out, `"total_tokens":10`) != 1 || strings.Contains(out, "789") {
				t.Fatalf("invalid terminal %s", out)
			}
		}
	}
	fresh, _ := build(true, opened)
	partial, _ := build(true, opened, part)
	accepted, _ := build(true, opened, last)
	closed, _ := build(true, opened, last, closeChat)
	replace := func(raw, old, next string) string { return strings.Replace(raw, old, next, 1) }
	for _, tc := range []struct {
		name  string
		state cozeReply
		ev    *protocolEvent
	}{
		{"duplicate-create", fresh, opened}, {"duplicate-answer", accepted, last}, {"late-delta", closed, rest},
		{"chat-id", fresh, event(done, replace(full, "123", "999"))}, {"bot-id", fresh, event(done, replace(full, "789", "999"))},
		{"conversation", fresh, event(done, replace(full, "456", "999"))}, {"message-id", partial, event(delta, replace(full, "888", "999"))},
		{"requires-action", accepted, event(complete, end+`,"required_action":{"type":"call"}`)},
		{"failure", accepted, event(complete, end+`,"last_error":{"code":1}`)},
		{"tool", fresh, event(done, replace(full, "answer", "tool_response"))}, {"role", fresh, event(done, replace(full, "assistant", "user"))},
		{"audio", fresh, event(done, replace(full, "text", "audio"))}, {"empty", fresh, event(done, replace(full, "海面", " "))},
		{"reasoning", fresh, event(done, full+`,"reasoning_content":"private"`)},
		{"message-action", fresh, event(done, full+`,"required_action":{"type":"call"}`)},
		{"message-error", fresh, event(done, full+`,"last_error":{"code":1}`)},
		{"increment", partial, last}, {"ambiguous", fresh, event(done, full+`,"content":"other"`)},
		{"wrong-complete", accepted, event(complete, replace(end, "123", "321"))},
		{"counter", accepted, event(complete, replace(end, ":10", ":9"))}, {"negative", accepted, event(complete, replace(end, ":3", ":-3"))},
		{"missing-end", partial, closeChat}, {"missing-completion", accepted, stop}, {"bad-done", closed, event("done", "[DONE]")},
		{"status", accepted, event(complete, replace(end, "completed", "failed"))}, {"late-error", closed, event("error", "")},
		{"verbose", accepted, event(done, replace(verbose, "generate_answer_finish", "other"))}, {"error-body", accepted, event(complete, end+`,"error":"no"`)},
		{"extra", fresh, event(delta, answer+`,"content":"`+strings.Repeat("x", forward.MaxAdapterMetadata+1)+`"`)},
		{"bytes", cozeReply{bytes: 8 * forward.MaxAdapterMetadata}, &protocolEvent{raw: []byte(" ")}},
		{"frames", cozeReply{events: 8192}, &protocolEvent{}},
	} {
		if chunk, err := tc.state.project(tc.ev, true); err == nil || chunk.done || len(chunk.data) > 0 {
			t.Errorf("accepted %s", tc.name)
		}
	}
	for _, kind := range []string{"failed", "canceled", "requires_action", "paused", "other"} {
		copy := partial
		if _, err := copy.project(event("conversation.chat."+kind, chat), true); err == nil {
			t.Errorf("accepted %s", kind)
		}
	}
}
