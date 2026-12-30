package admission

import (
	"context"
	"crypto/rand"
	"regexp"
	"strings"
)

// TokenReservation is persisted in the same transaction as a background
// job. Keys contain only hashed scopes and the original fixed window.
// The account or limits in force when recovery runs may be different.
type TokenReservation struct {
	Pool  string
	Keys  []string
	Units int64
}

const opPrefix = "laiai:{rate}:v2:op:"

var rateCounter = regexp.MustCompile("^laiai:\\{rate\\}:v2:[0-9a-f]{32}:[0-9]{1,19}$")
var rateOperation = regexp.MustCompile("^laiai:\\{rate\\}:v2:op:[0-9a-f]{32}$")

// Only a successful durable handoff transfers ownership. If staging fails
// the original Receipt is still available to refund the synchronous caller.
func (r *Receipt) TokenReservation() *TokenReservation {
	if r == nil || r.batchKey != "" || len(r.keys) == 0 {
		return nil
	}
	t := &TokenReservation{Pool: "redis", Units: r.units}
	w := r.windows
	if w.Redis != nil {
		t.Keys = append([]string(nil), r.keys...)
		return t
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.localID == "" {
		w.localID = rand.Text()
	}
	t.Pool = w.localID
	op := opPrefix + hashScope(r.owner+strings.Join(r.keys, ","))
	t.Keys = append([]string{op}, r.keys...)
	if _, exists := w.local[op]; !exists {
		w.local[op] = balance{r.units, w.local[r.keys[0]].until}
	}
	return t
}

// The settlement CAS precedes this call. An expired receipt, a corrupt
// locator or a change of process in local mode leaves the full reserve intact.
func (w *Windows) ReconcileReservation(ctx context.Context, t *TokenReservation, actual int64) error {
	if t == nil {
		return nil
	}
	if len(t.Keys) < 2 || len(t.Keys) > 64 || !rateOperation.MatchString(t.Keys[0]) || t.Units <= 0 || t.Units > 1<<51 || actual < 0 || actual > 1<<51 {
		return ErrSettlement
	}
	seen := make(map[string]bool, len(t.Keys))
	for _, key := range t.Keys[1:] {
		if !rateCounter.MatchString(key) || seen[key] {
			return ErrSettlement
		}
		seen[key] = true
	}
	if w.Redis != nil {
		if t.Pool != "redis" {
			return ErrSettlement
		}
		return (&Receipt{windows: w, keys: t.Keys, units: t.Units}).settleShared(ctx, actual)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	marker := w.local[t.Keys[0]]
	if t.Pool == "" || w.localID != t.Pool || !marker.until.After(w.clock()) {
		return ErrSettlement
	}
	if marker.n == 0 {
		return nil
	}
	if marker.n != t.Units {
		return ErrSettlement
	}
	if err := w.settleLocalLocked(t.Keys[1:], t.Units, actual); err != nil {
		return err
	}
	marker.n = 0
	w.local[t.Keys[0]] = marker
	return nil
}
