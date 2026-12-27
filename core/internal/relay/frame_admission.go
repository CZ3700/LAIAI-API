package relay

import (
	"context"
	"sync/atomic"
	"time"
)

// SSE and Bedrock compete for the same bound. A pending projection may
// already hold an input slot, so only the pump reader can wait for space.
var largeEventSlots = make(chan struct{}, maxLargeEvents)

type frameAdmission struct {
	ctx, client context.Context
	stop        <-chan struct{}
	waiting     atomic.Bool
	until       time.Time // set only by the synchronous reader
}

type frameGate struct{ gate *frameAdmission }

func (g *frameGate) setAdmission(a *frameAdmission) { g.gate = a }

func (g *frameGate) takeLarge() error {
	select {
	case largeEventSlots <- struct{}{}:
	default:
		a := g.gate
		if a == nil {
			return errEventCapacity
		}
		var expiry <-chan time.Time
		if !a.until.IsZero() {
			timer := time.NewTimer(time.Until(a.until))
			defer timer.Stop()
			expiry = timer.C
		}
		a.waiting.Store(true)
		defer a.waiting.Store(false)
		select {
		case largeEventSlots <- struct{}{}:
		case <-a.ctx.Done():
			return a.ctx.Err()
		case <-a.client.Done():
			return a.client.Err()
		case <-a.stop:
			return context.Canceled
		case <-expiry:
			return errEventCapacity
		}
	}
	largeEventsInUse.Add(1)
	return nil
}

func releaseLarge() {
	largeEventsInUse.Add(-1)
	<-largeEventSlots
}

type gatedReader interface{ setAdmission(*frameAdmission) }

func (a *frameAdmission) attach(d protocolFrameReader) {
	if r, ok := d.(gatedReader); ok {
		r.setAdmission(a)
	}
}

var _ gatedReader = (*eventDecoder)(nil)
var _ gatedReader = (*awsFrameReader)(nil)
