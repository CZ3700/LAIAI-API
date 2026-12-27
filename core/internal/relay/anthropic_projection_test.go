package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func messagesTestStream(start, delta, body, reason string) string {
	return fmt.Sprintf("data: "+`{"type":"message_start","message":{"id":"m","role":"assistant","usage":%s}}`+"\n\n%sdata: "+`{"type":"message_delta","delta":{"stop_reason":%q},"usage":%s}`+"\n\ndata: "+`{"type":"message_stop"}`+"\n\n", start, body, reason, delta)
}

const messagesTextFrame = "data: " + `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"hi"}}` + "\n\ndata: " + `{"type":"content_block_stop","index":0}` + "\n\n"

func TestP08SparseMessagesUsage(t *testing.T) {
	const markers = `"cache_read_input_tokens":12,"cache_creation_input_tokens":800,"cache_creation":{"ephemeral_5m_input_tokens":300,"ephemeral_1h_input_tokens":500}`
	const full = `{"input_tokens":7,` + markers + `,"output_tokens":0}`
	for _, tc := range []struct {
		name, start, delta        string
		prompt, read, short, long int64
	}{
		{"repeat-input", full, `{"input_tokens":7,"output_tokens":3}`, 819, 12, 300, 500},
		{"late-cache", `{"input_tokens":7}`, `{` + markers + `,"output_tokens":3}`, 819, 12, 300, 500},
		{"sparse-ttl", `{"input_tokens":7,"cache_creation":{"ephemeral_5m_input_tokens":300}}`, `{"cache_read_input_tokens":12,"cache_creation":{"ephemeral_1h_input_tokens":500},"output_tokens":3}`, 819, 12, 300, 500},
		{"one-ttl-explicit-zero", full, `{"cache_creation":{"ephemeral_1h_input_tokens":0},"output_tokens":3}`, 819, 12, 300, 0},
		{"cache-reset", full, `{"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"output_tokens":3}`, 7, 0, 0, 0},
		{"input-reset", full, `{"input_tokens":0,"output_tokens":3}`, 812, 12, 300, 500},
	} {
		for _, ad := range []adapter{claudeMessagesAdapter{}, anthropicAdapter{}} {
			t.Run(fmt.Sprintf("%T/%s", ad, tc.name), func(t *testing.T) {
				c, rec := newSSECtx()
				stream := messagesTestStream(tc.start, tc.delta, messagesTextFrame, "end_turn")
				u, _, err := ad.pipeSSE(c, strings.NewReader(stream))
				s, l := u.CacheWrites()
				if err != nil || !u.completed || u.PromptTokens != tc.prompt || u.CompletionTokens != 3 || u.Cached() != tc.read || s != tc.short || l != tc.long || !strings.Contains(rec.Body.String(), "hi") {
					t.Fatalf("usage=%s completed=%v error=%v", buildUsageOnlyJSON(u), u.completed, err)
				}
			})
		}
	}
}

func TestP08NativeMessageEvidence(t *testing.T) {
	const start = `{"type":"content_block_start","index":0,"content_block":`
	const close = "data: " + `{"type":"content_block_stop","index":0}` + "\n\n"
	const extra = "data: " + `{"type":"provider_metadata","trace":"sample"}` + "\n\n"
	const tool = `{"type":"tool_use","name":"read","id":"a"`
	const partial = "data: " + `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}` + "\n\n"
	block := func(b string) string { return "data: " + start + b + "}\n\n" + close }
	for _, tc := range []struct {
		name, body, reason string
		ok                 bool
	}{
		{"additional-metadata", extra + messagesTextFrame, "end_turn", true},
		{"unknown-only", block(`{"type":"provider_metadata"}`), "end_turn", false},
		{"empty-text", block(`{"type":"text","text":""}`), "end_turn", false},
		{"unknown-delta", strings.Replace(messagesTextFrame, close, "data: "+`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`+"\n\n"+close, 1), "end_turn", false},
		{"missing-input", block(tool + `}`), "tool_use", false},
		{"explicit-empty", block(tool + `,"input":{}}`), "tool_use", true},
		{"delta-only", strings.Replace(block(tool+`}`), close, partial+close, 1), "tool_use", true},
		{"conflicting-input", strings.Replace(block(tool+`,"input":{"x":1}}`), close, partial+close, 1), "tool_use", false},
		{"event-injection", strings.Replace(extra, `provider_metadata`, `metadata\ndata: fake`, 1) + messagesTextFrame, "end_turn", false},
		{"context-exhaustion", "", "model_context_window_exceeded", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newSSECtx()
			stream := messagesTestStream(`{}`, `{}`, tc.body, tc.reason)
			u, n, err := (claudeMessagesAdapter{}).pipeSSE(c, strings.NewReader(stream))
			if tc.ok != (err == nil) || tc.ok != u.completed || tc.ok != strings.Contains(rec.Body.String(), "event: message_stop") {
				t.Fatalf("err=%v completed=%v", err, u.completed)
			}
			if tc.name == "additional-metadata" && (n != 2 || !strings.Contains(rec.Body.String(), "provider_metadata")) {
				t.Errorf("metadata lost or counted as %d model bytes", n)
			}
			if tc.name == "context-exhaustion" && u.FinishReason != "length" {
				t.Errorf("reason %s", u.FinishReason)
			}
		})
	}
	for _, block := range []string{`{"type":"provider_metadata"}`, `{"type":"tool_use","id":"x","name":"f","input":{"n":1,"n":2}}`, `{"type":"text","text":""}`} {
		c, _ := newSSECtx()
		raw := `{"id":"x","type":"message","role":"assistant","content":[` + block + `],"stop_reason":"end_turn"}`
		if _, _, err := (claudeMessagesAdapter{}).pipeJSON(c, strings.NewReader(raw)); err == nil {
			t.Errorf("unknown or malformed block counted as valid output: %s", block)
		}
	}
}

func TestP08MessagesToolProjection(t *testing.T) {
	tool := func(index int, id, name, args string) map[string]any {
		return map[string]any{"index": index, "type": "function", "id": id, "function": map[string]any{"name": name, "arguments": args}}
	}
	const large = `{"value":9007199254740993}`
	for _, tc := range []struct {
		name  string
		calls []map[string]any
		ok    bool
	}{
		{"valid", []map[string]any{tool(0, "x", "read", large)}, true},
		{"scalar", []map[string]any{tool(0, "x", "read", "42")}, false},
		{"array", []map[string]any{tool(0, "x", "read", "[]")}, false},
		{"duplicate-argument", []map[string]any{tool(0, "x", "read", `{"x":1,"x":2}`)}, false},
		{"duplicate-id", []map[string]any{tool(0, "x", "read", "{}"), tool(1, "x", "read", "{}")}, false},
		{"missing-id", []map[string]any{tool(0, "", "read", "{}")}, false},
		{"missing-name", []map[string]any{tool(0, "x", "", "{}")}, false},
		{"missing-args", []map[string]any{tool(0, "x", "read", "")}, false},
		{"partial", []map[string]any{tool(0, "x", "read", "{")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, _ := json.Marshal(tc.calls)
			raw := `{"id":"m","choices":[{"index":0,"message":{"tool_calls":` + string(calls) + `},"finish_reason":"tool_calls"}]}`
			res, ok := openaiRespToAnthropic([]byte(raw))
			if ok != tc.ok || ok && !strings.Contains(string(res), "9007199254740993") {
				t.Errorf("json ok=%v", ok)
			}
			c, rec := newSSECtx()
			aw := &anthropicWriter{ResponseWriter: c.Writer, stream: true}
			aw.WriteString("data: " + strings.Replace(raw, `"message"`, `"delta"`, 1) + "\n\ndata: [DONE]\n\n")
			aw.finalize()
			body := rec.Body.String()
			if strings.Contains(body, "event: message_stop") != tc.ok || strings.Contains(body, "event: content_block_stop") != tc.ok || tc.ok && !strings.Contains(body, "9007199254740993") {
				t.Errorf("incorrect tool stream terminal")
			}
		})
	}
	for _, tc := range []struct {
		name, id, fn string
		ok           bool
	}{
		{"interleaved", "", "", true}, {"id-change", "bad", "", false}, {"name-change", "", "bad", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newSSECtx()
			aw := &anthropicWriter{ResponseWriter: c.Writer, stream: true}
			for _, call := range []any{tool(0, "x", "read", `{"x":`), tool(1, "y", "read", `{"y":`), tool(0, tc.id, tc.fn, "1}"), tool(1, "", "", "2}")} {
				b, _ := json.Marshal(call)
				aw.WriteString("data: " + `{"id":"m","choices":[{"index":0,"delta":{"tool_calls":[` + string(b) + `]}}]}` + "\n\n")
			}
			aw.WriteString("data: " + `{"choices":[{"index":0,"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n")
			aw.finalize()
			if strings.Contains(rec.Body.String(), "event: message_stop") != tc.ok || (strings.Count(rec.Body.String(), "event: content_block_stop") == 2) != tc.ok {
				t.Errorf("invalid interleaved call terminal")
			}
		})
	}
}

func TestP08ChatToolHistory(t *testing.T) {
	for _, args := range []string{`{"x":9007199254740993}`, `{"x":1,"x":2}`, "", "42", "{"} {
		req := map[string]any{"model": "m", "messages": []any{map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "x", "type": "function", "function": map[string]any{"name": "get", "arguments": args}}}}}}
		out, err := anthropicRequestBody(req, false)
		b, _ := json.Marshal(out)
		if (err == nil) != strings.Contains(args, "9007199254740993") || err == nil && !strings.Contains(string(b), "9007199254740993") {
			t.Errorf("input %q converted=%v", args, err == nil)
		}
	}
}

func TestP08MessagesStartAndCallBoundaries(t *testing.T) {
	stream := messagesTestStream(`{}`, `{}`, messagesTextFrame, "end_turn")
	for _, add := range []string{`"type":"error"`, `"content":[{"type":"tool_use","input":42}]`, `"stop_reason":"end_turn"`} {
		c, rec := newSSECtx()
		raw := strings.Replace(stream, `"message":{`, `"message":{`+add+",", 1)
		u, _, err := (claudeMessagesAdapter{}).pipeSSE(c, strings.NewReader(raw))
		if err == nil || u.completed || rec.Body.Len() != 0 {
			t.Errorf("malformed message_start accepted: %s", add)
		}
	}
	c, rec := newSSECtx()
	aw := &anthropicWriter{ResponseWriter: c.Writer, stream: true}
	aw.WriteString(`data: {"id":"m","choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}

data: {"id":"m","choices":[{"delta":{"content":"after-tool"},"finish_reason":"tool_calls"}]}

data: [DONE]

`)
	aw.finalize()
	if strings.Contains(rec.Body.String(), "message_stop") || strings.Contains(rec.Body.String(), "after-tool") {
		t.Error("reordered text in front of a pending tool")
	}
}

type messagesInterruptedWriter struct{ gin.ResponseWriter }

func (w messagesInterruptedWriter) Write(data []byte) (int, error) {
	if bytes.Contains(data, []byte("event: content_block_start")) {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseWriter.Write(data)
}

func TestP08MessagesDisconnectBeforeContent(t *testing.T) {
	c, _ := newSSECtx()
	c.Writer = messagesInterruptedWriter{c.Writer}
	wire := messagesTestStream(`{}`, `{}`, messagesTextFrame, "end_turn")
	u, n, err := (claudeMessagesAdapter{}).pipeSSE(c, strings.NewReader(wire))
	if err == nil || !u.metadataOnly || n != 0 {
		t.Errorf("failed content write counted as %d bytes, metadataOnly=%v, err=%v", n, u.metadataOnly, err)
	}
}

func TestP08MessagesHistoryDuplicateCall(t *testing.T) {
	const call = `{"type":"tool_use","id":"same","name":"read","input":{}}`
	raw := `{"model":"m","max_tokens":32,"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[` + call + "," + call + `]}]}`
	c, _ := newSSECtx()
	v := vendorIngress{family: "anthropic"}
	if b, _ := v.prepare(c, []byte(raw)); b != nil {
		t.Error("duplicate call IDs accepted within one turn")
	}
}
