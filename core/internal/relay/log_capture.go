package relay

import (
	"bytes"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

const (
	logCaptureJSONLimitBytes = 64 << 10
	logCaptureSSELimitBytes  = 256 << 10
	logUpstreamReqReadLimit  = 128 << 10
)

// logCaptureWriter tees client-facing response bytes into a bounded buffer
// without ever blocking streaming writes or allocating past limit.
type logCaptureWriter struct {
	gin.ResponseWriter
	limit int
	buf   bytes.Buffer
}

func newLogCaptureWriter(inner gin.ResponseWriter, limit int) *logCaptureWriter {
	if limit <= 0 {
		limit = logCaptureJSONLimitBytes
	}
	return &logCaptureWriter{
		ResponseWriter: inner,
		limit:          limit,
	}
}

func (w *logCaptureWriter) capture(b []byte) {
	if w == nil || len(b) == 0 || w.buf.Len() >= w.limit {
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

func attachInvocationContent(
	inv *invocation.Invocation,
	enabled bool,
	reqContent, upstreamReqContent, respContent string,
	isStream bool,
	billingDetail string,
) {
	if !enabled || inv == nil {
		return
	}
	sanitizedResp := ""
	if isStream {
		sanitizedResp = invocation.AggregateSSEResponse(respContent, invocation.DefaultMaxLogContentBytes)
	} else {
		sanitizedResp = invocation.SanitizeLogContent(respContent, invocation.DefaultMaxLogContentBytes)
	}
	inv.PendingContent = &invocation.InvocationContent{
		RequestID:          inv.RequestID,
		RequestContent:     invocation.SanitizeLogContent(reqContent, invocation.DefaultMaxLogContentBytes),
		ResponseContent:    sanitizedResp,
		UpstreamReqContent: invocation.SanitizeLogContent(upstreamReqContent, invocation.DefaultMaxLogContentBytes),
		BillingDetail:      billingDetail,
	}
}
