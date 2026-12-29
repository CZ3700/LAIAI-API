package relay

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

// All phase offsets refer to this request's local monotonic clock. They are
// never calculated by subtracting a client or a remote worker's wall time.
type phaseKey struct{}
type requestPhases struct {
	start           time.Time
	admitted, queue int64
}

func StartRequest(c *gin.Context, media bool) {
	ctx, id := invocation.WithRequestID(c.Request.Context(), media)
	if _, ok := ctx.Value(phaseKey{}).(*requestPhases); !ok {
		ctx = context.WithValue(ctx, phaseKey{}, &requestPhases{start: time.Now()})
	}
	c.Request = c.Request.WithContext(ctx)
	c.Header("X-Request-Id", id)
}

func requestID(c *gin.Context, media bool) string {
	if id := invocation.RequestID(c.Request.Context()); id != "" {
		return id
	}
	StartRequest(c, media)
	return invocation.RequestID(c.Request.Context())
}

type attemptSpec struct {
	operation, protocol, model string
	stream                     bool
	input, output              int64
	routeTime                  time.Time
}

type attemptTrace struct {
	start    time.Time
	clock    func() time.Time
	client   context.Context
	row      invocation.Attempt
	wire     *wireWriter
	metrics  *relayMetrics
	recorder *invocation.Recorder
	once     sync.Once
	retried  bool
	pending  frameTimes
	// HTTP callbacks may outlive RoundTrip or run concurrently. Only the
	// hooks below write these fields. Snapshot them once, under the lock.
	mu                               sync.Mutex
	dns, connect, tls, firstByte     int64
	dnsAt, connectAt, tlsAt          int64
	reused                           bool
	firstWriteAt, writeAt, writeDone int64
	feedback                         *feedbackBus
	key                              sampleKey
}

func (t *attemptTrace) elapsed() int64 {
	if t == nil {
		return 0
	}
	return max(1, t.clock().Sub(t.start).Microseconds())
}
func (t *attemptTrace) httpTrace() *httptrace.ClientTrace {
	start := func(dest *int64) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if *dest == 0 {
			*dest = t.elapsed()
		}
	}
	end := func(begin, dest *int64) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if *begin != 0 && *dest == 0 {
			*dest = max(1, t.elapsed()-*begin)
		}
	}
	return &httptrace.ClientTrace{
		DNSStart:             func(httptrace.DNSStartInfo) { start(&t.dnsAt) },
		DNSDone:              func(httptrace.DNSDoneInfo) { end(&t.dnsAt, &t.dns) },
		ConnectStart:         func(string, string) { start(&t.connectAt) },
		ConnectDone:          func(string, string, error) { end(&t.connectAt, &t.connect) },
		TLSHandshakeStart:    func() { start(&t.tlsAt) },
		TLSHandshakeDone:     func(tls.ConnectionState, error) { end(&t.tlsAt, &t.tls) },
		GotConn:              func(info httptrace.GotConnInfo) { t.mu.Lock(); t.reused = info.Reused; t.mu.Unlock() },
		GotFirstResponseByte: func() { start(&t.firstByte) },
	}
}

func (r *Relay) startAttempt(ctx context.Context, req *http.Request, keyOrg uint64, ch *Channel, b *retryBudget, w *wireWriter, id string) {
	// The sequence number also advances for chunks and independent socket
	// turns. Only a previous dispatch under this retry budget is a retry.
	prior := b.trace
	prior.release()
	b.trace = r.newAttemptTrace(ctx, keyOrg, ch, b.spec, b.calls, w, id)
	b.trace.retried = prior != nil
	*req = *req.WithContext(httptrace.WithClientTrace(req.Context(), b.trace.httpTrace()))
}

func (r *Relay) newAttemptTrace(ctx context.Context, keyOrg uint64, ch *Channel, spec attemptSpec, attempt int, w *wireWriter, id string) *attemptTrace {
	t := &attemptTrace{client: ctx, start: time.Now(), clock: time.Now, metrics: &r.metrics, recorder: r.Rec, wire: w, feedback: r.feedback.Load()}
	a := &t.row
	if t.feedback != nil {
		if t.feedback.mode == "off" {
			// Legacy latency and throughput only group by model and parent channel.
			t.key.class.model = spec.model
			t.key.target.parent = ch.ID
		} else {
			t.key = sampleKey{spec.class(), measuredTarget(ch, spec.model)}
		}
	}
	if req, ok := ctx.Value(phaseKey{}).(*requestPhases); ok {
		t.start = req.start
		a.AdmittedUs, a.QueueUs = req.admitted, req.queue
	}
	a.RequestID, a.OrgID, a.ChannelID, a.ConfigID = id, keyOrg, ch.ID, ch.SelectedConfigID
	if ch.routeView != nil {
		a.RouteRevision = ch.routeView.revision
	}
	a.Attempt, a.EventSeq = attempt, 1
	a.AdapterVersion = "native-v1"
	a.Protocol, a.Operation, a.Stream = protocolName(spec.protocol), operationName(spec.operation), spec.stream
	if !spec.routeTime.IsZero() {
		a.RoutedUs = max(1, spec.routeTime.Sub(t.start).Microseconds())
	}
	a.Terminal, a.Delivery, a.Effect = "unknown", "none", "unknown"
	a.CreatedAt = time.Now().UTC()
	a.DispatchUs = t.elapsed()
	if w != nil {
		w.trace = t
	}
	r.metrics.active.Add(1)
	return t
}

// Only an event that the protocol parser recognizes as content or a tool
// delta can advance content time. Client write time is observed separately.
func (t *attemptTrace) frame(k eventKind, arrival int64, delivered bool) {
	if t == nil || !k.hasContent() {
		return
	}
	t.recordFrames(frameTimes{first: arrival, last: arrival, count: 1}, delivered)
}

// Parsers may hold executable calls or terminal snapshots until validation
// finishes. Retain only timestamps and a count, never an extra payload copy.
type frameTimes struct {
	first, last int64
	count       int
}

func (f *frameTimes) add(at int64) {
	if f.count == 0 {
		f.first = at
	}
	f.last = at
	f.count++
}

func (t *attemptTrace) recordFrames(f frameTimes, delivered bool) {
	t.row.Frames += f.count
	if t.row.FirstContentUs == 0 || f.first < t.row.FirstContentUs {
		t.row.FirstContentUs = f.first
	}
	t.row.LastContentUs = max(t.row.LastContentUs, f.last)
	if delivered {
		t.row.LastWriteUs = t.elapsed()
		if t.row.FirstWriteUs == 0 {
			t.row.FirstWriteUs = t.row.LastWriteUs
		}
	}
}

// Called after the parser validates the buffered output and attempts its
// actual write. A bad trailer discards the tentative times with the buffer.
func publishHeldFrames(ctx context.Context, delivered bool) {
	w := streamRuntimeFrom(ctx).wire
	if w == nil || w.trace == nil || w.trace.pending.count == 0 {
		return
	}
	t := w.trace
	t.recordFrames(t.pending, delivered && w.writeErr == nil && w.bytes > 0)
	t.pending = frameTimes{}
}

func (w *wireWriter) timedFrame(ev protocolEvent, consume eventConsumer) (eventKind, error) {
	if w == nil || w.trace == nil {
		return consumeFrame(ev, consume)
	}
	// A legacy record can contain more than one logical frame. Classify
	// each after validation while leaving the watchdog's result unchanged.
	return consumeFrame(ev, func(frame *protocolEvent) error {
		arrival, before := w.trace.elapsed(), w.bytes
		err := consume(frame)
		if err != nil && w.writeErr == nil {
			return err
		}
		if !frame.content && !frame.kind.hasContent() {
			return err
		}
		if frame.held {
			w.trace.pending.add(arrival)
		} else {
			w.trace.recordFrames(frameTimes{first: arrival, last: arrival, count: 1}, w.writeErr == nil && w.bytes > before)
		}
		return err
	})
}

func (t *attemptTrace) fail(sent bool, status int, timeout, retry bool) {
	if t == nil {
		return
	}
	a := &t.row
	a.StatusCode = status
	a.Terminal = "failed"
	switch {
	case !sent:
		a.Effect = "not_sent"
	case status >= 400 && status < 500 && status != 408:
		a.Effect = "rejected"
	default:
		a.Effect = "unknown"
	}
	switch {
	case t.client != nil && t.client.Err() != nil:
		a.Terminal, a.Delivery, a.ErrorFamily = "unknown", "canceled", "client"
		a.CanceledUs = t.elapsed()
	case timeout || status == 504 || status == 408 || status == 524:
		a.Terminal, a.ErrorFamily = "timeout", "timeout"
	case status == 429:
		a.ErrorFamily = "rate"
	case status >= 400 && status < 500:
		a.ErrorFamily = "rejected"
	case status != 0:
		a.ErrorFamily = "upstream"
	case !sent:
		a.ErrorFamily = "connect"
	default:
		a.ErrorFamily = "transport"
	}
	if retry && a.ErrorFamily != "client" {
		a.RetryReason = a.ErrorFamily
	}
}

func (t *attemptTrace) complete(result attemptResult, status int, output int64, usage bool) {
	if t == nil {
		return
	}
	a := &t.row
	a.StatusCode, a.OutputTokens, a.UsagePresent = status, output, usage
	a.Terminal, a.Delivery, a.Committed = result.terminal, result.delivery, result.committed
	a.Effect = "accepted"
	switch {
	case result.delivery == "canceled" || result.delivery == "failed":
		a.ErrorFamily = "client"
		if result.delivery == "canceled" {
			a.CanceledUs = t.elapsed()
		}
	case result.capacity:
		a.ErrorFamily = "capacity"
	case result.terminal == "timeout":
		a.ErrorFamily = "timeout"
	case result.terminal == "truncated":
		a.ErrorFamily = "truncated"
	case result.terminal == "refused":
		a.ErrorFamily = "refused"
	case result.terminal == "pending":
		// Accepted asynchronous work has no failure to report.
		a.ErrorFamily = ""
	case !result.healthy():
		a.ErrorFamily = "invalid"
	}
}

func (t *attemptTrace) release() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		a := &t.row
		if w := t.wire; w != nil && w.trace == t {
			w.trace = nil
			// Some modality handlers finish accounting before serializing
			// their response. Delivery is only final at resource release.
			if a.Effect == "accepted" {
				a.Committed = w.committed
				if w.writeErr != nil {
					a.Delivery, a.ErrorFamily = "failed", "client"
				} else if a.Delivery == "none" && w.bytes > 0 && a.Terminal == "completed" {
					a.Delivery = "delivered"
				}
				if !a.Stream && (a.Terminal == "completed" || a.Terminal == "incomplete") && t.firstWriteAt > 0 {
					a.FirstContentUs, a.LastContentUs = t.firstWriteAt, t.firstWriteAt
					a.FirstWriteUs = t.writeAt
				}
				// A stream frame is complete after Flush. The writer can finish
				// a few microseconds earlier, so don't move its timestamp back.
				a.LastWriteUs = max(a.LastWriteUs, t.writeDone)
			}
		}
		if a.Terminal == "" {
			a.Terminal = "unknown"
		}
		// After a checked final flush the client may close the connection
		// while the handler is still recording a successful operation.
		// A partial image batch can also have a complete JSON document.
		flushed := t.wire != nil && t.wire.jsonFlushed &&
			(a.Delivery == "delivered" || a.Delivery == "partial" && a.Terminal == "completed")
		if !flushed && t.client != nil && t.client.Err() != nil && a.CanceledUs == 0 {
			a.CanceledUs = t.elapsed()
		}
		t.mu.Lock()
		a.DNSUs, a.ConnectUs, a.TLSUs, a.Reused, a.FirstByteUs = t.dns, t.connect, t.tls, t.reused, t.firstByte
		t.mu.Unlock()
		a.ReleasedUs = t.elapsed()
		if t.metrics != nil {
			if t.client != nil {
				t.metrics.active.Add(-1)
			}
			t.metrics.record(*a, t.retried)
			if t.recorder == nil && !t.metrics.countersOnly.Load() {
				t.metrics.missingAttempts.Add(1)
			}
		}
		if t.feedback != nil {
			t.feedback.record(observedFact(t.clock(), t.key, *a))
		}
		t.recorder.RecordAttempt(responseAttemptDetail(*a))
	})
}

func (b *retryBudget) finishTrace() { b.trace.release() }
