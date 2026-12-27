package relay

import (
	"context"
	"errors"

	"github.com/laiai/laiai-next/core/internal/identity"
	"gorm.io/gorm"
)

// Recovery never needs a customer's plaintext API key. It still requires the
// original active key and active organization/user membership before polling.
func (r *Relay) recoveryIdentity(ctx context.Context, j *responseJob) (*identity.APIKey, error) {
	db := r.DB.WithContext(ctx)
	var key identity.APIKey
	if r.revisioned() {
		gen, err := readRouteGeneration(db)
		if err != nil {
			return nil, err
		}
		key.VerifiedAccessRevision = gen.AccessRevision
	}
	if err := db.Where("id=? AND org_id=? AND status=?", j.APIKeyID, j.OrgID, identity.StatusActive).Take(&key).Error; err != nil {
		return nil, err
	}
	if key.ExpiresAt != nil && !r.Now().Before(*key.ExpiresAt) {
		return nil, identity.ErrKeyExpired
	}
	if key.UserID != nil {
		if err := identity.VerifyActiveMembership(db, *key.UserID, key.OrgID); err != nil {
			return nil, err
		}
	} else if err := identity.VerifyOrgActive(db, key.OrgID); err != nil {
		return nil, err
	}
	return &key, nil
}

// PollResponsesOnce can safely run in multiple processes. Only a current
// owner/epoch/revision may accept a provider observation. Settling from a
// durable terminal observation never requires another network call.
func (r *Relay) PollResponsesOnce(ctx context.Context, limit int) (int, error) {
	if limit <= 0 || r.Keyring == nil || r.draining.Load() {
		return 0, nil
	}
	limit = min(limit, 100)
	db := r.DB.WithContext(ctx)
	clock := responseClock(db)
	if err := expireResponseReferences(db, limit); err != nil {
		return 0, err
	}
	// Drop the encrypted locator at the retention boundary. An unsettled
	// operation without usage remains quarantined for reconciliation.
	expired := db.Model(&responseJob{}).Select("request_id").Where("reference IS NOT NULL AND expires_at <= " + clock + " AND lease_until <= " + clock).Order("expires_at").Limit(limit)
	if err := db.Model(&responseJob{}).Where("request_id IN (?) AND lease_until <= "+clock, expired).Updates(map[string]any{
		"response_enc": "", "reference": nil, "revision": gorm.Expr("revision + 1"), "updated_unix": gorm.Expr(clock),
		"state": gorm.Expr("CASE WHEN settled=FALSE AND usage_json='' THEN 'uncertain' ELSE state END"),
	}).Error; err != nil {
		return 0, err
	}
	var jobs []responseJob
	err := db.Where("settled=FALSE AND state<>'uncertain' AND next_poll <= " + clock + " AND lease_until <= " + clock).Order("next_poll, request_id").Limit(limit).Find(&jobs).Error
	if err != nil {
		return 0, err
	}
	var first error
	for i := range jobs {
		if r.draining.Load() {
			return i, first
		}
		if ctx.Err() != nil {
			return i, ctx.Err()
		}
		j := &jobs[i]
		err := r.recoverResponse(ctx, j)
		if err == nil || errors.Is(err, errResponseLease) {
			continue
		}
		// An admission refusal while draining is local. Leave a due job
		// immediately available to the next healthy peer.
		if r.draining.Load() {
			return i, first
		}
		// A stale owner cannot even overwrite a newer retry schedule.
		_ = j.cas(db).Where("lease_until <= " + clock).Updates(map[string]any{
			"next_poll": gorm.Expr(clock + " + 30"), "revision": j.Revision + 1, "updated_unix": gorm.Expr(clock),
		}).Error
		if first == nil {
			first = err
		}
	}
	return len(jobs), first
}

func (r *Relay) recoverResponse(ctx context.Context, j *responseJob) error {
	if j.canSettle() {
		return r.settleResponse(ctx, j)
	}
	if j.State == "submitting" {
		return j.markAcceptanceUnknown(r.DB.WithContext(ctx), true)
	}
	if j.Reference == nil {
		return errBindingConflict
	}
	id, err := r.Keyring.Decrypt(j.ResponseEnc)
	if err != nil || !validResponseID(id) || responseReference(j.OrgID, j.APIKeyID, id) != *j.Reference {
		return errBindingConflict
	}
	key, err := r.recoveryIdentity(ctx, j)
	if err != nil {
		return err
	}
	b, err := j.binding()
	if err != nil {
		return err
	}
	target, problem := r.responseTarget(ctx, key, b)
	if problem != nil {
		return ErrNoChannel
	}
	result := r.retrieveResponse(ctx, target, j, id, false)
	if result.err != nil && j.Owner == "" && j.Retries > 0 {
		return nil
	} // durable retry already scheduled
	return result.err
}
