package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrRouteRevoked = errors.New("routing or permission revision changed")

type routeSyncState struct {
	mu       sync.Mutex
	required atomic.Uint64
	active   atomic.Uint64
	retryAt  atomic.Int64
}

func (r *Relay) RouteWatermark() uint64 { return r.routeState.active.Load() }

func (r *Relay) revisioned() bool {
	return r != nil && r.DB != nil && r.DB.Dialector.Name() == "postgres"
}

// Advance the lower bound before dropping cached values. Even a loader
// started on a previous connection must meet this floor to serve a caller.
func (r *Relay) requireGeneration(g routeGeneration) {
	if g.Revision <= r.routeState.required.Load() {
		return
	}
	r.routeState.mu.Lock()
	defer r.routeState.mu.Unlock()
	if g.Revision <= r.routeState.required.Load() {
		return
	}
	r.routeState.required.Store(g.Revision)
	r.applyInvalidate(KindAll, "")
}

func (r *Relay) syncRoute(ctx context.Context) error {
	if !r.revisioned() {
		return nil
	}
	g, err := readRouteGeneration(r.DB.WithContext(ctx))
	if err != nil {
		return err
	}
	r.requireGeneration(g)
	if r.RouteWatermark() >= g.Revision && r.routeSnap != nil && r.routeSnap.ptr.Load() != nil {
		return nil
	}
	_, err = r.cachedRouteSnapshot()
	return err
}

// Only primary reads can authorize a dispatch. A valid earlier snapshot is
// sufficient for a policy-only update, never for a revocation. In-flight
// operations that already obtained a permit keep their pinned generation.
func (r *Relay) CheckDispatch(ctx context.Context, key *identity.APIKey, ch *Channel) error {
	if r.draining.Load() || ch == nil {
		return ErrRouteUnavailable
	}
	return r.checkViewAccess(ctx, key, ch.routeView)
}

// CheckReader verifies a caller already authorized to read a durable
// resource. It must not re-route the old task through today's model pool.
func (r *Relay) CheckReader(ctx context.Context, key *identity.APIKey) error {
	view, err := r.requestRoute(ctx)
	if err != nil {
		return ErrRouteUnavailable
	}
	return r.checkViewAccess(ctx, key, view)
}

func (r *Relay) checkViewAccess(ctx context.Context, key *identity.APIKey, view *routeSnapshot) error {
	if ctx.Err() != nil || r == nil || r.DB == nil {
		return ErrRouteUnavailable
	}
	if !r.revisioned() {
		return nil
	}
	g, err := readRouteGeneration(r.DB.WithContext(ctx))
	if err != nil {
		return ErrRouteUnavailable
	}
	if current, err := r.currentGrant(key, view, g); current || err != nil {
		return err
	}
	// Move new callers to the latest view before deciding whether THIS
	// already-authorized request can finish on its original plan.
	r.requireGeneration(g)
	if r.keyAuth != nil {
		r.keyAuth.invalidateAll()
	}
	return r.checkUnrelatedGrantChanges(ctx, key, view, g)
}

func (r *Relay) currentGrant(key *identity.APIKey, view *routeSnapshot, g routeGeneration) (bool, error) {
	if !g.valid() {
		return false, ErrRouteUnavailable
	}
	if view == nil || key == nil || key.ExpiresAt != nil && !r.Now().Before(*key.ExpiresAt) {
		return false, ErrRouteRevoked
	}
	return key.VerifiedAccessRevision == g.AccessRevision && view.accessRevision == g.AccessRevision, nil
}

// On the cold path only, require a complete and bounded primary outbox
// interval. A policy-only event keeps the previous access revision. Every
// access event in the interval must identify a *different* key. Even if
// the current key was later re-enabled it cannot reuse an old permit.
func (r *Relay) checkUnrelatedGrantChanges(ctx context.Context, key *identity.APIKey, view *routeSnapshot, g routeGeneration) error {
	const maxGrantEvents = 512
	floor := min(key.VerifiedAccessRevision, view.accessRevision)
	if floor == 0 || key.ID == 0 || max(key.VerifiedAccessRevision, view.accessRevision) > g.AccessRevision || g.AccessRevision-floor > maxGrantEvents {
		return ErrRouteRevoked
	}
	var allowed bool
	// Verify the head again in this statement. A later revocation between
	// reading the watermark and checking the event interval must fail closed.
	err := r.DB.WithContext(ctx).Raw(`SELECT EXISTS (
   SELECT 1 FROM route_generation gen
   JOIN api_keys k ON k.id=? AND k.org_id=?
   JOIN organizations o ON o.id=k.org_id AND o.status=1
   LEFT JOIN users u ON u.id=k.user_id AND u.status=1
   LEFT JOIN org_members m ON m.org_id=k.org_id AND m.user_id=k.user_id
   WHERE gen.singleton=1 AND gen.access_revision=? AND k.status=1
     AND (k.expires_at IS NULL OR k.expires_at>?)
     AND (k.user_id IS NULL OR (u.id IS NOT NULL AND m.id IS NOT NULL))
     AND (SELECT count(*) FROM route_revisions ev
          WHERE ev.revision>? AND ev.revision<=gen.access_revision
            AND (ev.revision<>ev.access_revision OR
              (ev.scope='api_keys' AND ev.changed_api_key_id<>k.id)))=?
 )`, key.ID, key.OrgID, g.AccessRevision, r.Now(), floor, g.AccessRevision-floor).Scan(&allowed).Error
	if err != nil {
		return ErrRouteUnavailable
	}
	if !allowed {
		return ErrRouteRevoked
	}
	return nil
}

type attemptCredential struct {
	id         uint64
	model, enc string
}

// A local source veto is not a transport attempt. Check the built request's
// exact credential before reserving TPM, provider RPM or retry credit.
func (r *Relay) checkAttemptSource(ctx, send context.Context, key *identity.APIKey, ch *Channel, credential attemptCredential, budget *retryBudget) error {
	budget.CredentialDispatch = CredentialDispatch{}
	if key == nil {
		return ErrRouteRevoked
	}
	if r == nil || r.DB == nil || r.draining.Load() || ch == nil || ctx.Err() != nil {
		return ErrRouteUnavailable
	}
	// This is a new primary read after request construction. Only accept
	// the slot if the same statement also proves both grant versions.
	if r.revisioned() {
		var g routeGeneration
		slot, direct, err := readDirectSlot(r.DB.WithContext(ctx), ch, &g)
		if err != nil || ctx.Err() != nil || r.draining.Load() {
			return ErrRouteUnavailable
		}
		if direct {
			current, err := r.currentGrant(key, ch.routeView, g)
			if err != nil {
				return err
			}
			if current {
				if !validCredentialInput(send, ch, key.OrgID, credential.enc) {
					return ErrCredentialUnavailable
				}
				if err := slot.validate(ch, credential.id, credential.enc, false); err != nil {
					return err
				}
				budget.unmanaged = credentialTarget(ch, credential.id)
				return nil
			}
		}
	}
	// A changed grant requires the complete revocation check, followed by
	// another fresh credential read. Never reuse an earlier slot here.
	if err := r.CheckDispatch(ctx, key, ch); err != nil {
		return err
	}
	if err := budget.CredentialDispatch.Validate(send, r.DB, ch, key.OrgID, credential.id, credential.model, credential.enc); err != nil {
		return ErrCredentialUnavailable
	}
	return nil
}

func (r *Relay) admitAttempt(ctx context.Context, key *identity.APIKey, ch *Channel, credential attemptCredential, budget *retryBudget, wire *wireWriter, req *http.Request, requestID, class string) (bool, bool) {
	budget.credentialDenied = false
	budget.admissionDenied = true
	lease, code := r.AcquireDispatchLease(req.Context(), ch, key.OrgID, requestID, budget.calls+1, class)
	if code != 0 {
		r.metrics.denied.lease.Add(1)
		budget.status = code
		if code == http.StatusTooManyRequests {
			until := time.Now().Add(time.Second)
			if budget.waitUntil.IsZero() || until.Before(budget.waitUntil) {
				budget.waitUntil = until
			}
			return false, true
		}
		budget.again = false
		return false, false
	}
	admitted := false
	defer func() {
		if !admitted {
			lease.Close()
		}
	}()
	*req = *req.WithContext(lease.Context)
	permit, status, err := r.AdmitTarget(ctx, ch)
	if err != nil || permit == nil {
		if err != nil {
			r.metrics.denied.circuit.Add(1)
		} else {
			r.metrics.denied.open.Add(1)
		}
		budget.credentialDenied = status.credentialDenied
		budget.status = http.StatusServiceUnavailable
		if status.Remaining > 0 {
			until := time.Now().Add(time.Duration(status.Remaining) * time.Second)
			if budget.waitUntil.IsZero() || until.Before(budget.waitUntil) {
				budget.waitUntil = until
			}
		}
		return false, err == nil
	}
	if err := r.checkAttemptSource(ctx, req.Context(), key, ch, credential, budget); err != nil {
		permit.Finish(CircuitCanceled)
		budget.status = http.StatusServiceUnavailable
		if errors.Is(err, ErrCredentialUnavailable) {
			r.metrics.denied.credential.Add(1)
			budget.credentialDenied = true
			return false, ctx.Err() == nil
		}
		if errors.Is(err, ErrRouteRevoked) {
			r.metrics.denied.revoked.Add(1)
		} else {
			r.metrics.denied.source.Add(1)
		}
		budget.again = false
		return false, false
	}
	if code := r.prepareTokens(ctx, budget.tokens, ch, req); code != 0 {
		r.metrics.denied.tokens.Add(1)
		permit.Finish(CircuitCanceled)
		budget.status = code
		return false, code == 429 || code == 400
	}
	defer func() {
		if !admitted {
			r.settleTokens(ctx, budget.tokens, 0, true)
		}
	}()
	window, code := r.DispatchWindow(ctx, ch, requestID, budget.calls+1)
	if code != 0 {
		r.metrics.denied.window.Add(1)
		permit.Finish(CircuitCanceled)
		budget.status = code
		if code == 429 {
			until := time.Now().Truncate(time.Minute).Add(time.Minute)
			if budget.waitUntil.IsZero() || until.Before(budget.waitUntil) {
				budget.waitUntil = until
			}
		}
		return false, code == 429
	}
	budget.admissionDenied = false
	allowed, skip := budget.take(ctx, r, wire, req)
	if !allowed {
		if err := window.Settle(ctx, 0, true); err != nil {
			r.Log.Warn("rate reservation rollback failed", "request", requestID)
		}
		permit.Finish(CircuitCanceled)
	} else {
		budget.circuit = permit
		budget.lease = lease
		r.startAttempt(ctx, req, key.OrgID, ch, budget, wire, requestID)
		admitted = true
	}
	return allowed, skip
}

// Publish the newest watermark in a locked batch. A crash after publication
// and before COMMIT is harmless: receivers coalesce duplicate generations.
// SKIP LOCKED allows independent processes to drain disjoint pending batches.
func (r *Relay) publishRevisions(ctx context.Context) error {
	if r.invRedis == nil || !r.revisioned() {
		return nil
	}
	return r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var batch []routeGeneration
		if err := tx.Table("route_revisions").Select("revision,access_revision").Where("published_at IS NULL").Order("revision").Limit(512).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Find(&batch).Error; err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		high := batch[len(batch)-1]
		msg, _ := json.Marshal(invMsg{Kind: KindAll, Revision: high.Revision, AccessRevision: high.AccessRevision})
		if err := r.invRedis.Publish(ctx, cacheInvalidateChannel, msg).Err(); err != nil {
			return err
		}
		ids := make([]uint64, len(batch))
		for i, g := range batch {
			ids[i] = g.Revision
		}
		return tx.Table("route_revisions").Where("revision IN ?", ids).Update("published_at", gorm.Expr("clock_timestamp()")).Error
	})
}

func (r *Relay) refreshRoute(ctx context.Context) {
	if !r.revisioned() {
		return
	}
	bounded, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	if err := r.syncRoute(bounded); err != nil && ctx.Err() == nil && r.Log != nil {
		r.Log.Warn("route revision refresh unavailable", "revision", r.RouteWatermark())
	}
}

// RunRouteSync runs in each data-plane process, including single-node PG
// without Redis. Pubsub is an acceleration hint, never a source of truth.
func (r *Relay) RunRouteSync(ctx context.Context) {
	if !r.revisioned() {
		return
	}
	r.refreshRoute(ctx)
	compare := time.NewTicker(2 * time.Second)
	defer compare.Stop()
	var out <-chan time.Time
	if r.invRedis != nil {
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		out = t.C
	}
	var nextPublish time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-compare.C:
			r.refreshRoute(ctx)
		case now := <-out:
			if now.Before(nextPublish) {
				continue
			}
			bounded, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
			err := r.publishRevisions(bounded)
			cancel()
			if err != nil {
				nextPublish = now.Add(time.Second)
				if ctx.Err() == nil && r.Log != nil {
					r.Log.Warn("route outbox delivery deferred")
				}
			}
		}
	}
}

// RouteReady never builds the snapshot on the probe path. The background
// synchronizer is responsible for loading and atomically publishing it.
func (r *Relay) RouteReady(ctx context.Context) bool {
	if r.draining.Load() {
		return false
	}
	if !r.revisioned() {
		return true
	}
	if r.routeSnap == nil || r.routeSnap.ptr.Load() == nil {
		return false
	}
	g, err := readRouteGeneration(r.DB.WithContext(ctx))
	if err != nil {
		return false
	}
	return r.RouteWatermark() >= max(g.Revision, r.routeState.required.Load())
}

func (r *Relay) BeginDrain() { r.draining.Store(true) }
