package relay

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestE05DifyInput(t *testing.T) {
	text := " 保留空白\n⛵"
	req := map[string]any{"model": "public", "messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": text}}}}}
	if v, _, field := appChatInput(req, false); field != "" || v != text {
		t.Fatalf("answer=%q issue=%q", v, field)
	}
	for name, v := range map[string]any{"user": "client", "n": 1.2, "stream": 0, "stream_options": map[string]any{"include_usage": true}, "max_completion_tokens": 8, "seed": 1, "tools": []any{}, "tool_choice": "none", "response_format": "json", "modalities": []any{"audio"}} {
		req[name] = v
		if _, _, missing := appChatInput(req, false); missing == "" {
			t.Error("accepted " + name)
		}
		delete(req, name)
	}
	for _, ch := range []*Channel{
		{Provider: ProviderDifyChat, BaseURL: "http://api.dify.ai"},
		{Provider: ProviderDifyChat, BaseURL: difyChatRoot, OwnerOrgID: 88},
		{Provider: ProviderDifyChat, BaseURL: difyChatRoot, DefaultForwardRuleID: 2},
		{Provider: ProviderDifyChat, BaseURL: difyChatRoot, Converter: ConverterNone},
		{Provider: ProviderDifyChat, BaseURL: difyChatRoot, ParamOverride: `{"user":"shared"}`},
		{Provider: ProviderDifyChat, BaseURL: difyChatRoot, HeaderOverride: `{"X-App":"changed"}`},
	} {
		if r, err := adapterForChannel(ch).buildRequest(t.Context(), ch, "synthetic", req, false); r != nil || err == nil {
			t.Fatal("unexpected Dify route")
		}
	}
}

func TestE05DifyReply(t *testing.T) {
	const identity = `"task_id":"task","message_id":"reply","conversation_id":"session"`
	const text = `{"event":"message",` + identity + `,"answer":"海风"}`
	const meta = `{"event":"message_end",` + identity + `,"metadata":{"usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11},"retriever_resources":["private"]}}`
	frame := func(data string) *protocolEvent { return &protocolEvent{data: []byte(data)} }
	for _, bad := range []string{
		`{}`, `{"event":"error","message":"private"}`, meta,
		strings.Replace(text, "海风", " ", 1), strings.Replace(text, "海风", "", 1),
		strings.Replace(text, "reply", "", 1), strings.Replace(text, "session", "", 1),
		strings.Replace(text, `"answer"`, `"answer":"a","answer"`, 1),
		strings.TrimSuffix(text, "}") + `,"status":"failed"}`,
		strings.TrimSuffix(text, "}") + `,"message_files":[{"type":"image"}]}`,
		strings.TrimSuffix(text, "}") + `,"mode":"agent-chat"}`,
	} {
		var s difyReply
		if _, err := s.project(frame(bad), false); err == nil {
			t.Error("accepted invalid blocking answer")
		}
	}
	s := difyReply{appChatReply: appChatReply{model: "alias", id: "public"}}
	if _, err := s.project(frame(meta), true); err == nil {
		t.Error("ended without content")
	}
	for _, msg := range []string{`{"event":"workflow_started","task_id":"task"}`, `{"event":"node_finished","task_id":"task"}`, `{"event":"ping"}`} {
		if chunk, err := s.project(frame(msg), true); err != nil || chunk.done || len(chunk.data) > 0 {
			t.Error("metadata became an answer")
		}
	}
	for i := range 2 {
		part, err := s.project(frame(text), true)
		raw := string(part.data)
		if err != nil || part.done || part.textBytes != len("海风") || strings.Contains(raw, `"role":"assistant"`) != (i == 0) || !strings.Contains(raw, `"model":"alias"`) {
			t.Error("invalid answer fragment")
		}
	}
	for _, wrong := range []string{strings.Replace(meta, "session", "other", 1), strings.Replace(meta, ":8", ":8.0", 1), strings.Replace(meta, ":3", ":null", 1), strings.Replace(meta, ":11", ":99", 1), strings.Replace(meta, "metadata", "answer", 1)} {
		if _, err := s.project(frame(wrong), true); err == nil {
			t.Error("invalid terminal accepted")
		}
	}
	for _, extra := range []string{`"error":"rejected"`, `"status":"error"`, `"message_files":[{"type":"image"}]`} {
		bad := strings.Replace(meta, `"metadata":{`, `"metadata":{`+extra+",", 1)
		if _, err := s.project(frame(bad), true); err == nil {
			t.Errorf("accepted terminal metadata %s", extra)
		}
	}
	chunk, err := s.project(frame(meta), true)
	var counts map[string]int
	if err != nil || !chunk.done || strings.Contains(string(chunk.data), "private") || json.Unmarshal(chunk.usage, &counts) != nil || counts["prompt_tokens"] != 8 || counts["completion_tokens"] != 3 || counts["total_tokens"] != 11 {
		t.Error("missing completion or incompatible usage")
	}
}
