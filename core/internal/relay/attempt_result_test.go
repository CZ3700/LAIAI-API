package relay

import (
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const matrixDelta = `data: {"choices":[{"index":0,"delta":{"content":"你好"}}]}` + "\n\n"
const matrixFinish = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
const matrixDone = "data: [DONE]\n\n"

func TestR05TerminalMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, body             string
		stream, success, empty bool
	}{
		{"json-error", `{"error":{"code":400,"message":"never_public"}}`, false, false, true},
		{"invalid-json", `{"choices":[`, false, false, true},
		{"json-without-result", `{"usage":{"prompt_tokens":42}}`, false, false, true},
		{"json-tool", `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"c","type":"function","function":{"name":"fn","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, false, true, false},
		{"empty", "", true, false, true},
		{"heartbeat-only", ":ping\r\n\r\n", true, false, true},
		{"usage-only", `data: {"choices":[],"usage":{"prompt_tokens":10}}` + "\n\n" + matrixDone, true, false, true},
		{"truncated", matrixDelta, true, false, false},
		{"finish-without-done", matrixDelta + matrixFinish, true, false, false},
		{"failed", matrixDelta + `data: {"error":{"message":"never_public"}}` + "\n\n" + matrixDone, true, false, false},
		{"partial-tool", `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"tool","function":{"name":"fn","arguments":"{\"a\":"}}]}}]}` + "\n\n" + matrixDone, true, false, false},
		{"tool", `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"tool","function":{"name":"fn","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n" + matrixDone, true, true, false},
		{"missing-choice", matrixDelta + `data: {"choices":[{"index":1,"delta":{"content":"other"}}]}` + "\n\n" + matrixFinish + matrixDone, true, false, false},
		{"line-over-limit", "data: " + strings.Repeat("x", sseMaxLineBytes-5) + "\r\n\r\n", true, false, true},
		{"multiline-crlf", "data:{\"choices\":\r\ndata:[{\"index\":0,\"delta\":{\"content\":\"你好\"},\"finish_reason\":\"stop\"}]}\r\n\r\ndata:[DONE]\r\n\r\n", true, true, false},
		{"duplicate-terminal", matrixDelta + matrixFinish + matrixDone + matrixDone, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newSSECtx()
			var err error
			r := strings.NewReader(tc.body)
			if tc.stream {
				_, _, err = (openaiAdapter{}).pipeSSE(c, r)
			} else {
				_, _, err = (openaiAdapter{}).pipeJSON(c, r)
			}
			if (err == nil) != tc.success {
				t.Errorf("success=%v error=%v", tc.success, err)
			}
			if tc.empty && (rec.Body.Len() != 0 || c.Writer.Written()) {
				t.Errorf("invalid first frame committed %d bytes", rec.Body.Len())
			}
			if strings.Contains(rec.Body.String(), "never_public") {
				t.Error("raw upstream error leaked")
			}
			if tc.stream && strings.Count(rec.Body.String(), "[DONE]") != boolCount(tc.success) {
				t.Error("wrong count of successful end markers")
			}
		})
	}
}

func boolCount(v bool) int {
	if v {
		return 1
	}
	return 0
}

func TestR05TransportParity(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%v", h2), func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, b := range []byte(matrixDelta + matrixFinish + matrixDone) {
					_, _ = w.Write([]byte{b})
					w.(http.Flusher).Flush()
				}
			}))
			srv.EnableHTTP2 = h2
			srv.StartTLS()
			defer srv.Close()
			for _, dialect := range []string{"chat", "responses", "messages", "gemini"} {
				res, err := srv.Client().Get(srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				if (res.ProtoMajor == 2) != h2 {
					t.Fatal("transport mismatch")
				}
				c, rec := newSSECtx()
				switch dialect {
				case "responses":
					c.Writer = &responsesWriter{ResponseWriter: c.Writer, stream: true, sink: newResponseSink(c)}
				case "messages":
					c.Writer = &anthropicWriter{ResponseWriter: c.Writer, stream: true}
				case "gemini":
					c.Writer = &geminiInboundWriter{ResponseWriter: c.Writer, stream: true, model: "test"}
				}
				_, _, err = (openaiAdapter{}).pipeSSE(c, res.Body)
				res.Body.Close()
				if bridge, ok := c.Writer.(*responsesWriter); ok {
					bridge.finalize(err)
				}
				if finalizer, ok := c.Writer.(interface{ finalize() }); ok {
					finalizer.finalize()
				}
				if err != nil || !strings.Contains(rec.Body.String(), "你好") {
					t.Fatalf("%s broken unicode: err=%v output=%s", dialect, err, rec.Body)
				}
			}
		})
	}
}

type partialWriter struct{ gin.ResponseWriter }

func (p partialWriter) Write(b []byte) (int, error) { return min(1, len(b)), io.ErrClosedPipe }
func TestR05WriteFailure(t *testing.T) {
	c, _ := newSSECtx()
	c.Writer = partialWriter{c.Writer}
	_, _, err := (openaiAdapter{}).pipeSSE(c, strings.NewReader(matrixDelta+matrixDone))
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("delivery failure not propagated: %v", err)
	}
}

func TestR05CommitBoundary(t *testing.T) {
	for _, op := range []string{"headers", "body", "string", "flush", "short", "buffered"} {
		t.Run(op, func(t *testing.T) {
			c, _ := newSSECtx()
			if op == "short" {
				c.Writer = partialWriter{c.Writer}
			}
			wire := newWireWriter(c.Writer, 0)
			wire.Header().Set("Content-Type", "application/json")
			wire.WriteHeader(200)
			if wire.committed {
				t.Fatal("status preparation committed bytes")
			}
			switch op {
			case "headers":
				wire.WriteHeaderNow()
			case "body":
				wire.Write([]byte("x"))
			case "string":
				wire.WriteString("y")
			case "flush":
				wire.Flush()
			case "short":
				wire.Write([]byte("xy"))
				if wire.bytes != 1 || wire.writeErr == nil {
					t.Fatalf("undetected short write: %+v", wire)
				}
				result := resolveAttempt(usage{Present: true}, nil, wire, nil)
				if result.terminal != "completed" || result.delivery != "failed" {
					t.Fatalf("delivery changed upstream terminal: %+v", result)
				}
			case "buffered":
				bridge := &responsesWriter{ResponseWriter: wire, sink: responseBridgeSink{ctx: t.Context(), client: wire}}
				bridge.Write([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"x"},"finish_reason":"stop"}]}`))
				if wire.committed {
					t.Fatal("bridge buffer committed before finalize")
				}
				bridge.finalize(nil)
				size := wire.bytes
				bridge.finalize(nil)
				if wire.bytes != size {
					t.Fatal("finalization duplicated the response")
				}
			}
			if !wire.committed {
				t.Errorf("%s did not establish irreversible boundary", op)
			}
		})
	}
	result := resolveAttempt(usage{Present: true, FinishReason: "length"}, errResponseIncomplete, nil, nil)
	if result.terminal != "incomplete" || !result.usagePresent || !result.healthy() {
		t.Errorf("legal incomplete terminal %+v", result)
	}
}

func TestSSEBoundaries(t *testing.T) {
	for _, size := range []int{sseMaxLineBytes - 1, sseMaxLineBytes, sseMaxLineBytes + 1} {
		for _, delim := range []string{"\n", "\r\n"} {
			body := "data: " + strings.Repeat("x", size-6) + delim + delim
			got := 0
			err := pumpLineBytes(t.Context(), strings.NewReader(body), nil, func(p []byte) error { got += len(p); return nil })
			if size > sseMaxLineBytes && (!errors.Is(err, errEventTooLarge) || got != 0) {
				t.Errorf("overflow dispatched=%d err=%v", got, err)
			}
			if size <= sseMaxLineBytes && (err != nil || got != size) {
				t.Errorf("legal size %d got %d err=%v", size, got, err)
			}
		}
	}
	event := strings.Repeat("data: "+strings.Repeat("x", sseMaxLineBytes-6)+"\n", 3) + "\n"
	got := 0
	err := pumpLineBytes(t.Context(), strings.NewReader(event), nil, func(p []byte) error { got += len(p); return nil })
	if !errors.Is(err, errEventTooLarge) || got != 0 || largeEventsInUse.Load() != 0 {
		t.Errorf("event overflow=%d err=%v retained=%d", got, err, largeEventsInUse.Load())
	}
}

func TestR05TranslatedTerminals(t *testing.T) {
	cases := []struct {
		name              string
		adapter           adapter
		ok, delta, failed string
	}{
		{"messages", anthropicAdapter{}, `{"type":"message_stop"}`, `{"type":"message_start","message":{"id":"m","usage":{"input_tokens":0}}}`, `{"type":"error","error":{"message":"private-marker"}}`},
		{"responses", openaiResponsesAdapter{}, `{"type":"response.completed","response":{"id":"r","usage":{"input_tokens":0,"output_tokens":0}}}`, `{"type":"response.output_text.delta","delta":"go"}`, `{"type":"response.failed","response":{"error":{"message":"private-marker"}}}`},
		{"gemini", geminiAdapter{}, `{"candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":0,"candidatesTokenCount":0}}`, `{"candidates":[{"index":0,"content":{"parts":[{"text":"go"}]}}]}`, `{"error":{"message":"private-marker"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prefix := "data:" + tc.delta + "\r\n\r\n"
			if tc.name == "messages" {
				for _, ev := range []string{`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"go"}}`, `{"type":"content_block_stop","index":0}`, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":0}}`} {
					prefix += "data:" + ev + "\r\n\r\n"
				}
			}
			for _, suffix := range []string{tc.ok, "", tc.failed, `{"x":`} {
				c, out := newSSECtx()
				body := prefix
				if suffix != "" {
					body += "data: " + suffix + "\n\n"
				}
				u, _, err := tc.adapter.pipeSSE(c, strings.NewReader(body))
				if (err == nil) != (suffix == tc.ok) || strings.Contains(out.Body.String(), "private-marker") || strings.Count(out.Body.String(), "[DONE]") != boolCount(suffix == tc.ok) {
					t.Errorf("suffix %s err=%v, output=%s", suffix, err, out.Body)
				}
				if suffix == tc.ok && (!u.Present || u.CompletionTokens != 0 || u.PromptTokens != 0) {
					t.Errorf("zero usage lost: %+v", u)
				}
			}
			for _, v := range []string{`{"error":{"message":"private-marker"}}`, "[]", "{}", "{"} {
				c, out := newSSECtx()
				if _, _, err := tc.adapter.pipeJSON(c, strings.NewReader(v)); err == nil || out.Body.Len() != 0 {
					t.Errorf("invalid data committed: %q", v)
				}
			}
		})
	}
}

func TestR05MissingMessageBlockBoundary(t *testing.T) {
	events := []string{
		`{"type":"message_start","message":{"id":"m","usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"go"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`}
	for _, omit := range []int{1, 3} {
		var s strings.Builder
		for i, ev := range events {
			if i != omit {
				s.WriteString("data:" + ev + "\n\n")
			}
		}
		c, out := newSSECtx()
		_, _, err := (anthropicAdapter{}).pipeSSE(c, strings.NewReader(s.String()))
		if err == nil || strings.Contains(out.Body.String(), "[DONE]") {
			t.Errorf("missing event %d was accepted", omit)
		}
	}
}
