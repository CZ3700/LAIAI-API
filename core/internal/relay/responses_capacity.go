package relay

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
)

// A slot succeeds only with a release function. Socket lifetime, handshake
// lifetime and a response.create turn are intentionally independent.
type ResponseSlot func(ctx context.Context, orgID, keyID uint64, requestID string) (release func(), status int)

type ResponseCapacity struct {
	Connection       ResponseSlot
	Turn             ResponseSlot
	ReleaseHandshake func(*gin.Context)
}

// UseResponseCapacity hands off the HTTP handshake to a socket. The
// common admission path acquires and renews the distributed lease per turn.
func (r *Relay) UseResponseCapacity() {
	r.SetResponseCapacity(ResponseCapacity{
		ReleaseHandshake: releaseHandshake,
		Turn: func(ctx context.Context, orgID, keyID uint64, id string) (func(), int) {
			release, ok := r.Entrance.Take(ctx, orgID, "ws_response")
			if !ok {
				return nil, http.StatusTooManyRequests
			}
			return release, 0
		},
	})
}

func (r *Relay) SetResponseCapacity(capacity ResponseCapacity) {
	r.protocol.capacity.Store(&capacity)
}

func (r *Relay) responseCapacity() ResponseCapacity {
	if hooks := r.protocol.capacity.Load(); hooks != nil {
		return *hooks
	}
	return ResponseCapacity{}
}

func (slot ResponseSlot) acquire(c *gin.Context, orgID, keyID uint64, id string) (func(), bool) {
	if slot == nil {
		return func() {}, true
	}
	release, status := slot(c.Request.Context(), orgID, keyID, id)
	if status == 0 && release != nil {
		return release, true
	}
	if status < 400 || status >= 600 {
		status = http.StatusServiceUnavailable
	}
	if status == http.StatusTooManyRequests {
		c.Header("Retry-After", "1")
	}
	protocolIngressError(c, status, "WebSocket capacity exhausted")
	return nil, false
}
