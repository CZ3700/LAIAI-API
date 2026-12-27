package relay

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/redis/go-redis/v9"
)

// ConfigureCapacity runs before the gateway or worker is started.
func (r *Relay) ConfigureCapacity(policy admission.Policy, cli *redis.Client) {
	r.capacity.Policy = policy
	r.capacity.Redis = cli
}

// AcquireDispatchLease checks all configured dimensions in a single critical
// section. Always pass lease.Context to the transport. A release cannot be
// used twice, even when a deadline races a transport error or a panic.
func (r *Relay) AcquireDispatchLease(ctx context.Context, ch *Channel, org uint64, requestID string, attempt int, class string) (*admission.Lease, int) {
	if r.draining.Load() {
		return nil, http.StatusServiceUnavailable
	}
	p := r.capacity.Policy
	if p.ClassLimit(class) < 0 || (ch == nil && class != "ws_response" && class != "ws_socket") || p.Org > 0 && org == 0 {
		return nil, http.StatusServiceUnavailable
	}
	var parent, target string
	var cap int
	var count func()
	if ch != nil {
		cap = ch.EffectiveMaxConcurrent(r.defaultChannelMaxConcurrent)
		if p == (admission.Policy{}) {
			if ctx.Err() != nil {
				return nil, http.StatusServiceUnavailable
			}
			release, ok := r.tryAcquireChannelSlot(ch)
			if !ok {
				return nil, http.StatusTooManyRequests
			}
			l, code := r.capacity.Acquire(ctx, "", nil, release)
			if code != 0 {
				release()
			}
			return l, code
		}
		if cap > 0 {
			parent = strconv.FormatUint(ch.ID, 10)
		}
		if p.Target > 0 {
			target, _ = circuitTarget(ch)
		}
		counter := r.inflightCounter(ch.ID)
		count = func() { counter.Add(-1) }
	} else {
		count = func() {}
	}
	var id string
	if p.Shared {
		id = requestID + ":" + strconv.Itoa(attempt) + ":" + newRequestID()
	}
	dims := r.capacity.Dimensions(org, parent, target, cap, class)
	l, code := r.capacity.Acquire(ctx, id, dims, count)
	if code == 0 && ch != nil {
		r.inflightCounter(ch.ID).Add(1)
	}
	return l, code
}

func (r *Relay) AcquireDispatch(ctx context.Context, ch *Channel, requestID string, attempt int, class string) (func(), int) {
	// Callers unable to propagate cancellation may only use a local permit.
	if r.capacity.Policy.Shared {
		return nil, http.StatusServiceUnavailable
	}
	l, code := r.AcquireDispatchLease(ctx, ch, 0, requestID, attempt, class)
	if code != 0 {
		return nil, code
	}
	return l.Close, 0
}

// Unauthenticated requests cannot acquire a place in an organization's queue.
// A queued key is rechecked by the handler before it can issue any request.
func (r *Relay) EnterRequest(c *gin.Context, class string) (func(), bool) {
	ctx := c.Request.Context()
	var org uint64
	if r.capacity.Policy.QueueMS > 0 {
		raw := ExtractAPIKey(c)
		if class == "ws" && raw == "" {
			raw = realtimeAuthKey(c)
		}
		if key, err := r.VerifyAPIKey(ctx, raw); err == nil {
			org = key.OrgID
		}
	}
	begin := time.Now()
	release, ok := r.Entrance.Take(ctx, org, class)
	if p, _ := ctx.Value(phaseKey{}).(*requestPhases); p != nil {
		p.admitted = max(1, time.Since(p.start).Microseconds())
		p.queue = time.Since(begin).Microseconds()
	}
	if ok && class == "ws" {
		c.Set("relay.handshake.release", release)
	}
	return release, ok
}
func releaseHandshake(c *gin.Context) {
	if release, ok := c.Get("relay.handshake.release"); ok {
		release.(func())()
	}
}
