package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

const (
	logCaptureJSONLimitBytes  = 64 << 10
	logCaptureSSELimitBytes   = 256 << 10
	logCaptureUsageLimitBytes = 16 << 10
	logCaptureLineMaxBytes    = 32 << 10
	logUpstreamReqReadLimit   = 128 << 10
)

// logCaptureWriter tees client-facing response bytes into a bounded buffer
// without ever blocking streaming writes or allocating past limit.
type logCaptureWriter struct {
	gin.ResponseWriter
	limit       int
	isStream    bool
	captureBody bool
	buf         bytes.Buffer
	usageBuf    bytes.Buffer
	linePending bytes.Buffer
}

func newLogCaptureWriter(inner gin.ResponseWriter, limit int, isStream, captureBody bool) *logCaptureWriter {
	if limit <= 0 {
		limit = logCaptureJSONLimitBytes
	}
	return &logCaptureWriter{
		ResponseWriter: inner,
		limit:          limit,
		isStream:       isStream,
		captureBody:    captureBody,
	}
}

func lineHasUsageMarker(line []byte) bool {
	return bytes.Contains(line, []byte(`"usage"`)) ||
		bytes.Contains(line, []byte(`"usageMetadata"`)) ||
		bytes.Contains(line, []byte(`"tokenhub_usage"`))
}

func (w *logCaptureWriter) appendUsageLine(line []byte) {
	if len(line) == 0 || !lineHasUsageMarker(line) || w.usageBuf.Len() >= logCaptureUsageLimitBytes {
		return
	}
	remain := logCaptureUsageLimitBytes - w.usageBuf.Len()
	if len(line) > remain {
		line = line[:remain]
	}
	_, _ = w.usageBuf.Write(line)
	if w.usageBuf.Len() < logCaptureUsageLimitBytes {
		_ = w.usageBuf.WriteByte('\n')
	}
}

func (w *logCaptureWriter) scanUsageLines(b []byte) {
	for len(b) > 0 {
		idx := bytes.IndexByte(b, '\n')
		if idx < 0 {
			if w.linePending.Len() < logCaptureLineMaxBytes {
				remain := logCaptureLineMaxBytes - w.linePending.Len()
				if len(b) > remain {
					b = b[:remain]
				}
				_, _ = w.linePending.Write(b)
			}
			return
		}
		chunk := b[:idx]
		if w.linePending.Len() > 0 {
			if w.linePending.Len() < logCaptureLineMaxBytes {
				remain := logCaptureLineMaxBytes - w.linePending.Len()
				if len(chunk) > remain {
					chunk = chunk[:remain]
				}
				_, _ = w.linePending.Write(chunk)
			}
			w.appendUsageLine(w.linePending.Bytes())
			w.linePending.Reset()
		} else {
			w.appendUsageLine(chunk)
		}
		b = b[idx+1:]
	}
}

func (w *logCaptureWriter) capture(b []byte) {
	if w == nil || len(b) == 0 {
		return
	}
	if w.isStream {
		w.scanUsageLines(b)
		if !w.captureBody {
			return
		}
	}
	if w.buf.Len() >= w.limit {
		return
	}
	remain := w.limit - w.buf.Len()
	if len(b) > remain {
		b = b[:remain]
	}
	_, _ = w.buf.Write(b)
}

func (w *logCaptureWriter) Write(b []byte) (int, error) {
	w.capture(b)
	return w.ResponseWriter.Write(b)
}

func (w *logCaptureWriter) WriteString(s string) (int, error) {
	w.capture([]byte(s))
	return w.ResponseWriter.WriteString(s)
}

func (w *logCaptureWriter) Flush() {
	w.ResponseWriter.Flush()
}

func (w *logCaptureWriter) String() string {
	if w == nil {
		return ""
	}
	return w.buf.String()
}

func (w *logCaptureWriter) UsageString() string {
	if w == nil {
		return ""
	}
	if !w.isStream {
		return w.buf.String()
	}
	if w.linePending.Len() > 0 && lineHasUsageMarker(w.linePending.Bytes()) {
		var out bytes.Buffer
		out.Write(w.usageBuf.Bytes())
		out.Write(w.linePending.Bytes())
		return out.String()
	}
	return w.usageBuf.String()
}

func snapshotUpstreamRequestBody(upReq *http.Request) string {
	if upReq == nil || upReq.GetBody == nil {
		return ""
	}
	rc, err := upReq.GetBody()
	if err != nil {
		return ""
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, logUpstreamReqReadLimit))
	if err != nil || len(b) == 0 {
		return ""
	}
	return invocation.SanitizeLogContent(string(b), invocation.DefaultMaxLogContentBytes)
}

func buildUsageOnlyJSON(u usage) string {
	cached := u.Cached()
	reasoning := u.CompletionTokensDetails.ReasoningTokens
	cw5m, cw1h := u.CacheWrites()
	if u.PromptTokens == 0 && u.CompletionTokens == 0 && cached == 0 && reasoning == 0 && cw5m == 0 && cw1h == 0 {
		return ""
	}
	payload := map[string]any{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"total_tokens":      u.PromptTokens + u.CompletionTokens,
	}
	if cached > 0 || u.PromptTokensDetails.AudioTokens > 0 {
		pd := map[string]any{}
		if cached > 0 {
			pd["cached_tokens"] = cached
		}
		if u.PromptTokensDetails.AudioTokens > 0 {
			pd["audio_tokens"] = u.PromptTokensDetails.AudioTokens
		}
		payload["prompt_tokens_details"] = pd
	}
	if reasoning > 0 || u.CompletionTokensDetails.AudioTokens > 0 {
		cd := map[string]any{}
		if reasoning > 0 {
			cd["reasoning_tokens"] = reasoning
		}
		if u.CompletionTokensDetails.AudioTokens > 0 {
			cd["audio_tokens"] = u.CompletionTokensDetails.AudioTokens
		}
		payload["completion_tokens_details"] = cd
	}
	if cw5m > 0 || cw1h > 0 {
		payload["cache_creation_input_tokens"] = cw5m + cw1h
		cc := map[string]any{}
		if cw5m > 0 {
			cc["ephemeral_5m_input_tokens"] = cw5m
		}
		if cw1h > 0 {
			cc["ephemeral_1h_input_tokens"] = cw1h
		}
		payload["cache_creation"] = cc
	}
	b, err := json.Marshal(map[string]any{"usage": payload})
	if err != nil {
		return ""
	}
	return string(b)
}

func buildCountUsageJSON(promptTokens, completionTokens int64) string {
	b, err := json.Marshal(map[string]any{
		"usage": map[string]any{
			"prompt_tokens":     promptTokens,
			"completion_tokens": completionTokens,
			"total_tokens":      promptTokens + completionTokens,
		},
	})
	if err != nil {
		return ""
	}
	return string(b)
}

func attachInvocationContent(
	inv *invocation.Invocation,
	enabled bool,
	reqContent, upstreamReqContent, respContent string,
	isStream bool,
	billingDetail string,
	fallbackUsageJSON ...string,
) {
	if inv == nil {
		return
	}
	fallbackUsage := ""
	if len(fallbackUsageJSON) > 0 {
		fallbackUsage = fallbackUsageJSON[0]
	}
	var reqOut, upReqOut, respOut string
	if enabled {
		reqOut = invocation.SanitizeLogContent(reqContent, invocation.DefaultMaxLogContentBytes)
		upReqOut = invocation.SanitizeLogContent(upstreamReqContent, invocation.DefaultMaxLogContentBytes)
	}
	// Always persist the sanitized actual upstream response body in logs.response_content
	// (default UI view shows only the extracted usage envelope unless toggled to raw response).
	if respContent != "" {
		if isStream {
			respOut = invocation.AggregateSSEResponse(respContent, invocation.DefaultMaxLogContentBytes)
			if respOut == "" {
				respOut = invocation.SanitizeLogContent(respContent, invocation.DefaultMaxLogContentBytes)
			}
		} else {
			respOut = invocation.SanitizeLogContent(respContent, invocation.DefaultMaxLogContentBytes)
		}
		respOut = invocation.EnsureUsageInJSON(respOut, fallbackUsage)
	}
	if respOut == "" {
		respOut = fallbackUsage
	}
	if reqOut == "" && upReqOut == "" && respOut == "" && billingDetail == "" {
		return
	}
	inv.RequestContent = reqOut
	inv.ResponseContent = respOut
	inv.UpstreamReqContent = upReqOut
	inv.BillingDetail = billingDetail
	inv.PendingContent = &invocation.InvocationContent{
		RequestID:          inv.RequestID,
		RequestContent:     reqOut,
		ResponseContent:    respOut,
		UpstreamReqContent: upReqOut,
		BillingDetail:      billingDetail,
	}
}
