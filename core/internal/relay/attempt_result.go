package relay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/adapterhost"
)

var (
	errResponseIncomplete = errors.New("relay: valid but incomplete response")
	errMissingTerminal    = errors.New("relay: missing upstream terminal")
	errInvalidOutput      = errors.New("relay: malformed upstream payload")
	errClientDelivery     = errors.New("relay: client delivery failed")
)

type attemptResult struct {
	terminal                string
	delivery                string
	committed, usagePresent bool
	capacity                bool
	bytes                   int64
}

func (r attemptResult) healthy() bool {
	return r.terminal == "completed" || r.terminal == "incomplete" || r.terminal == "refused"
}

func resolveAttempt(u usage, upstream error, w *wireWriter, clientErr error) attemptResult {
	r := attemptResult{terminal: "completed", delivery: "pending", usagePresent: u.Present}
	if w != nil {
		r.committed, r.bytes = w.committed, w.bytes
		switch {
		case w.writeErr != nil:
			r.delivery = "failed"
		case clientErr != nil:
			r.delivery = "canceled"
		case !w.committed:
			r.delivery = "none"
		case upstream != nil && !errors.Is(upstream, errResponseIncomplete):
			r.delivery = "partial"
		default:
			r.delivery = "delivered"
		}
	}
	switch {
	case errors.Is(upstream, errResponseIncomplete):
		r.terminal = "incomplete"
	case errors.Is(upstream, errClientDelivery), errors.Is(upstream, context.Canceled):
		r.terminal = "unknown"
	case errors.Is(upstream, errEventCapacity):
		r.terminal, r.capacity = "unknown", true
	case errors.Is(upstream, errMissingTerminal), errors.Is(upstream, errStreamReadFail):
		r.terminal = "truncated"
	case errors.Is(upstream, errStreamStalled), errors.Is(upstream, errFirstProgress),
		errors.Is(upstream, errStreamMaxDuration), errors.Is(upstream, context.DeadlineExceeded),
		errors.Is(upstream, adapterhost.ErrTimeout):
		r.terminal = "timeout"
	case upstream != nil:
		r.terminal = "failed"
	case u.FinishReason == "content_filter" || u.FinishReason == "refusal":
		r.terminal = "refused"
	case u.FinishReason == "length":
		r.terminal = "incomplete"
	}
	return r
}

// Install below the protocol writers. Setting a Gin status only stages a
// header. Every operation that can put bytes on the wire is irreversible,
// including a failed first write, an empty flush and WriteHeaderNow.
type wireWriter struct {
	trace *attemptTrace
	gin.ResponseWriter
	pendingChat *pendingChatJSON
	jsonFlushed bool
	committed   bool
	bytes       int64
	writeErr    error
	timeout     time.Duration
	deadline    time.Time
	unsupported bool
	tlsDeadline func(time.Time) error
}

const defaultWriteTimeout = 15 * time.Second

func newWireWriter(w gin.ResponseWriter, timeout time.Duration) *wireWriter {
	return &wireWriter{ResponseWriter: w, timeout: timeout, committed: w.Written()}
}
func (w *wireWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// When an HTTP/1.x write times out, net/http closes its TLS connection
// inside the same Write. The TLS close alert can install a new five-second
// deadline. Keep the original deadline on that single transport only.
// Never cancel a multiplexed connection or call Gin from the timer.
func (w *wireWriter) bindTransport(req *http.Request) {
	if w == nil || req == nil || req.ProtoMajor != 1 || req.TLS == nil || w.tlsDeadline != nil {
		return
	}
	var raw http.ResponseWriter = w.ResponseWriter
	for range 12 {
		u, ok := raw.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		raw = u.Unwrap()
	}
	if d, ok := raw.(interface{ SetWriteDeadline(time.Time) error }); ok {
		w.tlsDeadline = d.SetWriteDeadline
	}
}

// Only a still-blocked operation can trigger this callback. Join it before
// resetting deadlines or letting net/http recycle the response object.
func (w *wireWriter) guardTLSClose() func() {
	deadline, set := w.deadline, w.tlsDeadline
	stop, done := make(chan struct{}), make(chan struct{})
	timer := time.AfterFunc(time.Until(deadline)+10*time.Millisecond, func() {
		defer close(done)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			if set(deadline) != nil {
				return
			}
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	})
	return func() {
		if !timer.Stop() {
			close(stop)
			<-done
		}
	}
}

func (w *wireWriter) before() error {
	if w.writeErr != nil {
		return w.writeErr
	}
	if w.timeout > 0 && !w.unsupported {
		now := time.Now()
		if w.deadline.IsZero() || w.deadline.Sub(now) < w.timeout*3/4 {
			w.deadline = now.Add(w.timeout)
			err := http.NewResponseController(w.ResponseWriter).SetWriteDeadline(w.deadline)
			if errors.Is(err, http.ErrNotSupported) {
				w.unsupported = true
			} else if err != nil {
				w.writeErr = err
				return err
			}
		}
	}
	w.committed = true
	return nil
}

// Clear write deadlines while awaiting the next model event. A long but
// healthy reasoning pause should not consume a downstream write budget.
func (w *wireWriter) idle() {
	if w.deadline.IsZero() || w.unsupported {
		return
	}
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Time{})
	w.deadline = time.Time{}
}
func (w *wireWriter) wrote(n, want int, err error) (int, error) {
	if err == nil && n != want {
		err = io.ErrShortWrite
	}
	if w.trace != nil && n > 0 && err == nil {
		w.trace.writeDone = w.trace.elapsed()
		if w.trace.writeAt == 0 {
			w.trace.writeAt = w.trace.writeDone
		}
	}
	w.bytes += int64(n)
	if err != nil {
		w.writeErr = err
	}
	return n, err
}
func (w *wireWriter) WriteHeaderNow() {
	if w.before() == nil {
		if w.tlsDeadline != nil && !w.unsupported && !w.deadline.IsZero() {
			defer w.guardTLSClose()()
		}
		w.ResponseWriter.WriteHeaderNow()
	}
}
func (w *wireWriter) Write(p []byte) (int, error) {
	if err := w.before(); err != nil {
		return 0, err
	}
	if w.trace != nil && len(p) > 0 && w.trace.firstWriteAt == 0 {
		w.trace.firstWriteAt = w.trace.elapsed()
	}
	if w.tlsDeadline != nil && !w.unsupported && !w.deadline.IsZero() {
		defer w.guardTLSClose()()
	}
	n, err := w.ResponseWriter.Write(p)
	return w.wrote(n, len(p), err)
}
func (w *wireWriter) WriteString(s string) (int, error) {
	if err := w.before(); err != nil {
		return 0, err
	}
	if w.trace != nil && len(s) > 0 && w.trace.firstWriteAt == 0 {
		w.trace.firstWriteAt = w.trace.elapsed()
	}
	if w.tlsDeadline != nil && !w.unsupported && !w.deadline.IsZero() {
		defer w.guardTLSClose()()
	}
	n, err := w.ResponseWriter.WriteString(s)
	return w.wrote(n, len(s), err)
}
func (w *wireWriter) Flush() {
	if w.before() != nil {
		return
	}
	if w.tlsDeadline != nil && !w.unsupported && !w.deadline.IsZero() {
		defer w.guardTLSClose()()
	}
	if inner, ok := w.ResponseWriter.(interface{ Unwrap() http.ResponseWriter }); ok {
		w.ResponseWriter.WriteHeaderNow()
		w.writeErr = http.NewResponseController(inner.Unwrap()).Flush()
	} else {
		w.ResponseWriter.Flush()
	}
	w.idle()
}

func trackWire(c *gin.Context) *wireWriter {
	target := &c.Writer
	switch w := c.Writer.(type) {
	case *responsesWriter:
		target = &w.ResponseWriter
	case *anthropicWriter:
		target = &w.ResponseWriter
	case *geminiInboundWriter:
		target = &w.ResponseWriter
	}
	if w, ok := (*target).(*wireWriter); ok {
		w.bindTransport(c.Request)
		return w
	}
	w := newWireWriter(*target, defaultWriteTimeout)
	w.bindTransport(c.Request)
	*target = w
	return w
}

func finalizeBridge(w gin.ResponseWriter) {
	if f, ok := w.(interface{ finalize() }); ok {
		f.finalize()
	}
}

func upstreamFailureStatus(err error) int {
	switch {
	case errors.Is(err, errStreamMaxDuration), errors.Is(err, errFirstProgress), errors.Is(err, errStreamStalled), errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	case errors.Is(err, errEventCapacity):
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadGateway
	}
}

// Return a stable client-facing error in the ingress dialect. In particular
// never copy arbitrary upstream messages, request headers or private URLs.
func writeUpstreamRejection(c *gin.Context, status int, code string) {
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	msg := "upstream request failed"
	switch status {
	case 400, 413, 422:
		msg = "request was rejected, check model and input parameters"
	case 404:
		msg = "requested model or operation is unavailable"
	case 429:
		msg = "rate limit exceeded, retry after the indicated delay"
	case 504, 524:
		msg = "upstream timed out"
	}
	if code == "context_length_exceeded" {
		msg = "context length exceeded, reduce input or output tokens"
	}
	relayErr(c, status, msg)
}

// Separate the deadline governing progress from the end-to-end request
// budget. Gateway capacity failures must not invalidate a healthy channel.
func streamDiagnostic(err error) (code, brief string) {
	switch {
	case errors.Is(err, errEventCapacity):
		return "stream_frame_capacity", "gateway stream buffer capacity exhausted"
	case errors.Is(err, errFirstProgress):
		return "stream_first_progress_timeout", "stream exceeded first progress deadline"
	case errors.Is(err, errStreamStalled):
		return "stream_idle_timeout", "stream stalled between events"
	case errors.Is(err, errStreamMaxDuration):
		return "stream_max_duration", "stream exceeded max duration"
	case errors.Is(err, context.DeadlineExceeded):
		return "stream_deadline", "stream deadline exceeded"
	}
	return "", ""
}
