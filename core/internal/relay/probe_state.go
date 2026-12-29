package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// A 404 invalidates evidence for exactly one model and final target. It does
// not open a target circuit. The capability probe consumes this metadata.
const recheckTTL = 5 * time.Minute

func probeStateKey(ch *Channel, model string) string {
	target, _ := circuitTarget(ch)
	hash := sha256.Sum256([]byte(model))
	return target + ":review:" + hex.EncodeToString(hash[:16])
}

func (r *Relay) markModelForProbe(ctx context.Context, ch *Channel, model string) {
	key := probeStateKey(ch, model)
	store := &r.circuits
	if store.redis != nil {
		_ = store.redis.Set(ctx, key, 1, recheckTTL).Err()
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	now := time.Now()
	if store.pending == nil {
		store.pending = map[string]time.Time{}
	}
	if len(store.pending) >= 4096 {
		var first string
		var earliest time.Time
		for k, until := range store.pending {
			if now.After(until) {
				delete(store.pending, k)
				continue
			}
			if earliest.IsZero() || until.Before(earliest) {
				first, earliest = k, until
			}
		}
		if len(store.pending) >= 4096 {
			delete(store.pending, first)
		}
	}
	store.pending[key] = now.Add(recheckTTL)
}

func (r *Relay) ModelNeedsProbe(ctx context.Context, ch *Channel, model string) bool {
	key := probeStateKey(ch, model)
	store := &r.circuits
	store.mu.Lock()
	until := store.pending[key]
	store.mu.Unlock()
	if time.Now().Before(until) {
		return true
	}
	if store.redis != nil {
		n, err := store.redis.Exists(ctx, key).Result()
		return err != nil || n > 0
	}
	return false
}
