package relay

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestR05OperationAndToolIdentity(t *testing.T) {
	const typed = `{"choices":[{"message":{"content":[{"type":"text","text":"ok"}]},"finish_reason":"stop"}]}`
	const first = `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"function","id":"c1","function":{"name":"probe","arguments":"{\"x\":"}}]}}]}` + "\n\n"
	const last = `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"
	const old = `{"object":"text_completion","choices":[{"index":0,"text":"legacy","finish_reason":"stop"}]}`
	for _, tc := range []struct {
		name, raw  string
		stream, ok bool
	}{
		{"legacy", old, false, false},
		{"legacy-stream", "data: " + old + "\n\n" + matrixDone, true, false},
		{"typed", typed, false, true},
		{"empty-part", strings.Replace(typed, `{"type":"text","text":"ok"}`, "null", 1), false, false},
		{"mistyped-part", strings.Replace(typed, `"ok"`, "42", 1), false, false},
		{"tool", first + last + matrixDone, true, true},
		{"id-rotation", first + strings.Replace(last, `"function":`, `"id":"c2","function":`, 1) + matrixDone, true, false},
		{"fn-rotation", first + strings.Replace(last, `"arguments":`, `"name":"other","arguments":`, 1) + matrixDone, true, false},
		{"phantom-tool", matrixDelta + strings.Replace(matrixFinish, "stop", "tool_calls", 1) + matrixDone, true, false},
		{"non-object-arguments", `{"choices":[{"message":{"tool_calls":[{"id":"call","function":{"name":"f","arguments":"null"}}]},"finish_reason":"tool_calls"}]}`, false, false},
		{"duplicate-argument", `{"choices":[{"message":{"tool_calls":[{"id":"call","function":{"name":"f","arguments":"{\"x\":1,\"x\":2}"}}]},"finish_reason":"tool_calls"}]}`, false, false},
		{"ambiguous-result", `{"choices":[{"message":{"content":"ok"},"text":"legacy","finish_reason":"stop"}]}`, false, false},
		{"other-role", `{"choices":[{"message":{"role":"user","content":"input echo"},"finish_reason":"stop"}]}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/", nil)
			pipe := (openaiAdapter{}).pipeJSON
			if tc.stream {
				pipe = (openaiAdapter{}).pipeSSE
			}
			u, _, err := pipe(c, strings.NewReader(tc.raw))
			if (err == nil) != tc.ok || u.completed != tc.ok || !tc.ok && (!tc.stream && w.Body.Len() != 0 || strings.Contains(w.Body.String(), "[DONE]")) {
				t.Errorf("success=%v completed=%v err=%v sent=%d", tc.ok, u.completed, err, w.Body.Len())
			}
		})
	}
}

func TestR05MetadataOnlyUnfinished(t *testing.T) {
	for _, body := range []string{":ping\n\n", `data: {"choices":[{"delta":{"role":"assistant"}}]}` + "\n\n", "event: error\ndata: {}\n\n", matrixDelta} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", nil)
		u, _, err := (openaiAdapter{}).pipeSSE(c, strings.NewReader(body))
		if err == nil || u.metadataOnly != (body != matrixDelta) || u.completed {
			t.Errorf("body=%q metadataOnly=%v err=%v", body, u.metadataOnly, err)
		}
	}
}
func TestR07DiscardInvalidUsageOnLiveFrame(t *testing.T) {
	var p chatProgress
	if _, err := p.parse([]byte(`{"choices":[{"index":0,"delta":{"content":"hi"}}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`), true); err != nil {
		t.Fatal(err)
	}
	if _, err := p.parse([]byte(`{"choices":[{"index":0,"delta":{"content":7}}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`), true); !errors.Is(err, errInvalidOutput) {
		t.Fatal(err)
	}
	if !p.u.Present || p.u.PromptTokens != 0 || p.u.CompletionTokens != 0 {
		t.Error("invalid payload overwrote authoritative zero usage")
	}
}

func TestR07TailRequiresValidatedUsage(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		valid         bool
	}{
		{"", `{"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":20}}`, true},
		{"message", `{"choices":[{"delta":{"content":"!"}}],"usage":{"prompt_tokens":30,"completion_tokens":20}}`, true},
		{"error", `{"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":20}}`, false},
		{"", `{"error":{"message":"invalid"},"usage":{"prompt_tokens":30,"completion_tokens":20}}`, false},
		{"", `{"choices":"bad","usage":{"prompt_tokens":30,"completion_tokens":20}}`, false},
		{"", `{"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":20,"prompt_tokens":30}}`, false},
		{"", `{"type":"response.failed","usage":{"prompt_tokens":30,"completion_tokens":20}}`, false},
	} {
		p := &chatProgress{modelOutput: true, u: usage{Present: true}}
		p.readTail(&protocolEvent{name: []byte(tc.name), data: []byte(tc.payload)})
		if !p.u.Present || tc.valid && (p.u.PromptTokens != 30 || p.u.CompletionTokens != 20) || !tc.valid && (p.u.PromptTokens != 0 || p.u.CompletionTokens != 0) {
			t.Errorf("tail %s %s: got %d / %d", tc.name, tc.payload, p.u.PromptTokens, p.u.CompletionTokens)
		}
	}
}
func TestR07ProgressRequiresMeaningfulToolBytes(t *testing.T) {
	var p chatProgress
	for _, body := range []string{`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":""}}]}}]}`, `{"choices":[{"delta":{"function_call":{}}}]}`} {
		if kind, err := p.parse([]byte(body), true); err != nil || kind.progresses() {
			t.Errorf("empty fragment kind=%v err=%v", kind, err)
		}
	}
	if kind, err := p.parse([]byte(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","function":{"name":"read"}}]}}]}`), true); err != nil || kind != eventTool {
		t.Errorf("name kind=%v err=%v", kind, err)
	}
	a := resolveAttempt(usage{}, errors.Join(errClientDelivery, context.DeadlineExceeded), &wireWriter{committed: true, writeErr: context.DeadlineExceeded}, nil)
	if a.terminal != "unknown" || a.delivery != "failed" {
		t.Errorf("write timeout is a client delivery event: %+v", a)
	}
}
