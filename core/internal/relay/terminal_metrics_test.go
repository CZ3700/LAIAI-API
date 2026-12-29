package relay

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

// Advance the attempt clock only at physical boundaries. A held frame must
// retain the arrival time even when EOF and a slow write occur much later.
type timedInput struct {
	frames []string
	now    *time.Time
}

func (src *timedInput) Read(p []byte) (int, error) {
	*src.now = src.now.Add(10 * time.Millisecond)
	if len(src.frames) == 0 {
		return 0, io.EOF
	}
	s := src.frames[0]
	src.frames = src.frames[1:]
	if len(p) < len(s) {
		return 0, io.ErrShortBuffer
	}
	return copy(p, s), nil
}

type timedOutput struct {
	gin.ResponseWriter
	now *time.Time
}

func (dst timedOutput) Write(p []byte) (int, error) {
	*dst.now = dst.now.Add(5 * time.Millisecond)
	return dst.ResponseWriter.Write(p)
}

type tracedStream interface {
	pipeSSE(*gin.Context, io.Reader) (usage, int, error)
}

func timeStream(t *testing.T, ad tracedStream, input func(*time.Time) io.Reader) (invocation.Attempt, string, error) {
	t.Helper()
	c, w := newSSECtx()
	now := time.Now()
	wire := newWireWriter(timedOutput{c.Writer, &now}, 0)
	c.Writer = wire
	trace := &attemptTrace{start: now, clock: func() time.Time { return now }, wire: wire, row: invocation.Attempt{Stream: true}}
	wire.trace = trace
	c.Request = c.Request.WithContext(withStreamRuntime(t.Context(), streamRuntimeCfg{wire: wire}))
	_, _, err := ad.pipeSSE(c, input(&now))
	trace.release()
	return trace.row, w.Body.String(), err
}

func TestE07TerminalContent(t *testing.T) {
	sse := func(b string) string { return "data: " + b + "\n\n" }
	start := sse(`{"type":"response.created","response":{"id":"r","status":"in_progress"}}`)
	delta := sse(`{"type":"response.output_text.delta","item_id":"m","output_index":0,"content_index":0,"delta":"test"}`)
	end := sse(`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","output":[{"id":"m","type":"message","role":"assistant","content":[{"type":"output_text","text":"test"}]}]}}`)
	warm := sse(`{"type":"response.completed","response":{"id":"r","object":"response","status":"completed","output":[],"usage":{"input_tokens":0,"output_tokens":0}}}`)
	gem := sse(`{"candidates":[{"content":{"parts":[{"text":"test"}]},"finishReason":"STOP"}]}`)
	tool := sse(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"test","args":{}}}]},"finishReason":"STOP"}]}`)
	usage := sse(`{"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1,"totalTokenCount":3}}`)
	bad := sse(`{"error":{"message":"bad"}}`)
	interaction := sse(`{"event_type":"interaction.created","interaction":{"id":"i","status":"in_progress"}}`)
	complete := sse(`{"event_type":"interaction.completed","interaction":{"id":"i","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"test"}]}]}}`)
	resp := &nativeResponsesAdapter{env: &protocolEnvelope{operation: ModeResponses}}
	google := &googleNativeAdapter{env: &protocolEnvelope{vendor: &vendorIngress{family: "gemini"}}}
	for _, tt := range []struct {
		name         string
		adapter      tracedStream
		input        []string
		frames       int
		first, write int64
		failure      bool
	}{
		{"responses", resp, []string{start, end}, 1, 25000, 40000, false},
		{"responses_duplicate", resp, []string{start, delta, end}, 1, 25000, 30000, false},
		{"responses_empty", resp, []string{start, strings.Replace(end, "test", "", 1)}, 0, 0, 0, false},
		{"responses_invalid_tail", resp, []string{start, end, bad}, 0, 0, 0, true},
		{"responses_prewarm", &nativeResponsesAdapter{env: &protocolEnvelope{operation: ModeResponses, prewarm: true}}, []string{start, warm}, 0, 0, 0, false},
		{"responses_chat", openaiResponsesAdapter{}, []string{start, end}, 1, 20000, 40000, false},
		{"gemini", google, []string{gem, usage}, 1, 10000, 35000, false},
		{"gemini_tool", google, []string{tool, usage}, 1, 10000, 35000, false},
		{"gemini_invalid_tail", google, []string{tool, bad}, 0, 0, 0, true},
		{"gemini_chat", geminiAdapter{}, []string{gem}, 1, 10000, 15000, false},
		{"gemini_chat_tool", geminiAdapter{}, []string{tool, usage}, 1, 10000, 35000, false},
		{"interactions", &googleNativeAdapter{env: &protocolEnvelope{vendor: &vendorIngress{family: "gemini", interactions: true}}}, []string{interaction, complete}, 1, 25000, 40000, false},
		{"chat_length", openaiAdapter{}, []string{sse(`{"choices":[{"index":0,"delta":{"content":"test"},"finish_reason":"length"}]}`), sse("[DONE]")}, 1, 10000, 15000, false},
		{"legacy_chat", openaiAdapter{}, []string{"data: " + `{"choices":[{"index":0,"delta":{"content":"test"},"finish_reason":"stop"}]}` + "\ndata: [DONE]\n"}, 1, 20000, 25000, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row, out, err := timeStream(t, tt.adapter, func(now *time.Time) io.Reader { return &timedInput{tt.input, now} })
			if (err != nil) != tt.failure || (tt.frames > 0) != strings.Contains(out, "test") {
				t.Fatalf("unexpected delivery: visible=%v err=%v", strings.Contains(out, "test"), err)
			}
			if row.Frames != tt.frames || row.FirstContentUs != tt.first || row.LastContentUs != tt.first || row.FirstWriteUs != tt.write {
				t.Fatalf("frames=%d first=%d last=%d written=%d", row.Frames, row.FirstContentUs, row.LastContentUs, row.FirstWriteUs)
			}
		})
	}
}

func TestE07HeldBedrockTool(t *testing.T) {
	var data bytes.Buffer
	push := func(name, body string) { data.Write(awsEventFrame(name, []byte(body))) }
	push("messageStart", `{"role":"assistant"}`)
	push("contentBlockStart", `{"contentBlockIndex":0,"start":{"toolUse":{"name":"tooltest","toolUseId":"a"}}}`)
	push("contentBlockDelta", `{"contentBlockIndex":0,"delta":{"toolUse":{"input":"{}"}}}`)
	push("contentBlockStop", `{"contentBlockIndex":0}`)
	push("messageStop", `{"stopReason":"tool_use"}`)
	row, out, err := timeStream(t, bedrockAdapter{}, func(*time.Time) io.Reader { return &data })
	if err != nil || !strings.Contains(out, "tooltest") || row.Frames != 2 || row.FirstContentUs == 0 || row.FirstWriteUs <= row.LastContentUs {
		t.Fatalf("frames=%d first=%d delivered=%d err=%v", row.Frames, row.FirstContentUs, row.FirstWriteUs, err)
	}
}
