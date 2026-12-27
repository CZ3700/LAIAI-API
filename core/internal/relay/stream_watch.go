package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	"github.com/gin-gonic/gin"
)

type eventConsumer func(*protocolEvent) error

func consumeFrame(ev protocolEvent, consume eventConsumer) (eventKind, error) {
	if !ev.legacy {
		err := consume(&ev)
		return ev.kind, err
	}
	for line := range bytes.SplitSeq(ev.raw, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		data := bytes.TrimSpace(line[len("data:"):])
		frame := protocolEvent{raw: append(bytes.Clone(line), '\n', '\n'), data: data, kind: eventMetadata}
		if err := consume(&frame); err != nil {
			return frame.kind, err
		}
	}
	return eventCompleted, nil
}

type protocolFrameReader interface {
	next() (protocolEvent, error)
}

func pumpProtocol(ctx context.Context, body io.Reader, w gin.ResponseWriter, consume eventConsumer) error {
	d := eventDecoder{br: acquireSSEReader4K(body)}
	defer releaseSSEReader4K(d.br)
	defer d.release()
	return pumpFrames(ctx, body, w, &d, consume)
}

// Text and binary protocols share a single cancellation, deadline and
// backpressure contract. Only the physical frame boundary differs.
func pumpFrames(ctx context.Context, body io.Reader, w gin.ResponseWriter, d protocolFrameReader, consume eventConsumer) (result error) {
	// The HTTP transport can report cancellation before our timer is
	// scheduled. Preserve the same typed terminal on either wake-up.
	defer func() {
		if result != nil && !errors.Is(result, errClientDelivery) && errors.Is(context.Cause(ctx), errStreamMaxDuration) {
			result = errStreamMaxDuration
		}
	}()

	cfg := streamRuntimeFrom(ctx)
	if cfg.hbWriter == nil {
		cfg.hbWriter = w
	}
	if cfg.origClientCtx == nil {
		cfg.origClientCtx = ctx
	}
	closer, interruptible := body.(io.Closer)
	if !interruptible || cfg.hbWriter == nil {
		return pumpSynchronous(ctx, cfg, d, closer, consume)
	}

	// One interruptible reader, one network writer. The unbuffered handoff
	// applies backpressure before reading another event. No watchdog ever
	// touches a writer or holds a lock shared with another request.
	type item struct {
		ev  protocolEvent
		err error
	}
	read := make(chan item)
	next := make(chan struct{})
	stop := make(chan struct{})
	done := make(chan struct{})
	admission := &frameAdmission{ctx: ctx, client: cfg.origClientCtx, stop: stop}
	admission.attach(d)
	go func() {
		defer close(done)
		for {
			ev, err := d.next()
			select {
			case read <- item{ev, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
			select {
			case <-next:
			case <-stop:
				return
			}
		}
	}()
	defer func() {
		close(stop)
		if cfg.cancelUpstream != nil {
			cfg.cancelUpstream()
		} else {
			_ = closer.Close()
		}
		<-done
	}()

	timer := time.NewTimer(cfg.maxDuration)
	defer timer.Stop()
	first := cfg.firstProgress > 0
	idle := time.NewTimer(progressWindow(cfg, first))
	defer idle.Stop()
	hb := time.NewTimer(cfg.heartbeatEvery)
	defer hb.Stop()
	// The request may carry one already-in-flight tail record with usage.
	// Never write after cancellation, never initiate a new read on disconnect.
	drainTail := func() {
		if cfg.grace <= 0 || cfg.tailUsage == nil || cfg.wire == nil || !cfg.wire.committed {
			return
		}
		tail := time.NewTimer(min(cfg.grace, 250*time.Millisecond))
		defer tail.Stop()
		select {
		case it := <-read:
			if it.err == nil {
				cfg.tailUsage(&it.ev)
			}
		case <-tail.C:
		case <-ctx.Done():
		}
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-cfg.origClientCtx.Done():
			drainTail()
			return cfg.origClientCtx.Err()
		case <-timer.C:
			return errStreamMaxDuration
		case <-idle.C:
			if admission.waiting.Load() {
				return errEventCapacity
			}
			if first {
				return errFirstProgress
			}
			return errStreamStalled
		case <-hb.C:
			if ctx.Err() != nil || cfg.origClientCtx.Err() != nil {
				return context.Canceled
			}
			if _, err := cfg.hbWriter.Write(sseKeepAliveComment); err != nil {
				return errors.Join(errClientDelivery, err)
			}
			cfg.hbWriter.Flush()
			if cfg.wire != nil && cfg.wire.writeErr != nil {
				return errors.Join(errClientDelivery, cfg.wire.writeErr)
			}
			hb.Reset(cfg.heartbeatEvery)
		case it := <-read:
			if ctx.Err() != nil || cfg.origClientCtx.Err() != nil {
				if cfg.tailUsage != nil && it.err == nil {
					cfg.tailUsage(&it.ev)
				}
				return context.Canceled
			}
			if it.err == io.EOF {
				return nil
			}
			if it.err != nil {
				return it.err
			}
			kind, err := cfg.wire.timedFrame(it.ev, consume)
			if cfg.wire != nil && cfg.wire.writeErr != nil {
				return errors.Join(errClientDelivery, cfg.wire.writeErr)
			}
			if errors.Is(err, errTerminalRead) {
				return nil
			}
			if err != nil {
				return err
			}
			if kind.progresses() {
				first = false
				idle.Reset(cfg.chunkIdle)
				hb.Reset(cfg.heartbeatEvery)
			}
			select {
			case next <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

func progressWindow(cfg streamRuntimeCfg, first bool) time.Duration {
	if first {
		return min(cfg.firstProgress, cfg.chunkIdle)
	}
	return cfg.chunkIdle
}

// In-memory fixtures and the no-heartbeat path need no reader goroutine.
// A cancellable network source is closed to unblock Read, never the writer.
func pumpSynchronous(ctx context.Context, cfg streamRuntimeCfg, d protocolFrameReader, closer io.Closer, consume eventConsumer) error {
	start := time.Now()
	first := cfg.firstProgress > 0
	last := start
	admission := &frameAdmission{ctx: ctx, client: cfg.origClientCtx}
	admission.attach(d)
	var watch *time.Timer
	if closer != nil {
		abort := func() {
			if cfg.cancelUpstream != nil {
				cfg.cancelUpstream()
			} else {
				_ = closer.Close()
			}
		}
		stop := context.AfterFunc(ctx, abort)
		defer stop()
		watch = time.AfterFunc(min(progressWindow(cfg, first), cfg.maxDuration), abort)
		defer watch.Stop()
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		admission.until = last.Add(progressWindow(cfg, first))
		if limit := start.Add(cfg.maxDuration); limit.Before(admission.until) {
			admission.until = limit
		}
		ev, err := d.next()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(start) >= cfg.maxDuration {
			return errStreamMaxDuration
		}
		if errors.Is(err, errEventCapacity) {
			return err
		}
		if time.Since(last) >= progressWindow(cfg, first) {
			if first {
				return errFirstProgress
			}
			return errStreamStalled
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		kind, err := cfg.wire.timedFrame(ev, consume)
		if errors.Is(err, errTerminalRead) {
			return nil
		}
		if err != nil {
			return err
		}
		if kind.progresses() {
			first = false
			last = time.Now()
			if watch != nil {
				watch.Reset(min(cfg.chunkIdle, cfg.maxDuration-time.Since(start)))
			}
		}
	}
}

// Legacy translators receive only complete, canonical data records. The raw
// bytes (including comments and field delimiters) remain available to native
// protocols through pumpProtocol.
func pumpLineBytes(ctx context.Context, body io.Reader, w gin.ResponseWriter, onLine func([]byte) error) error {
	return pumpProtocol(ctx, body, w, func(e *protocolEvent) error {
		if len(e.data) == 0 {
			return nil
		}
		line := e.canonical()
		if line == nil {
			return errInvalidOutput
		}
		if !bytes.Equal(bytes.TrimSpace(e.data), sseDoneMarkerBytes) && !bytes.Contains(e.data, []byte(`"ping"`)) {
			e.kind = eventDelta
		}
		return onLine(line)
	})
}

func pumpLines(ctx context.Context, body io.Reader, handle func(string)) error {
	return pumpLineBytes(ctx, body, nil, func(p []byte) error { handle(string(p)); return nil })
}
