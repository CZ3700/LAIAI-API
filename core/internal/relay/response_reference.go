package relay

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// This short-lived reservation is shared by synchronous and background
// Responses. It cannot reconstruct a synchronous binding after cache loss.
type responseReferenceOwner struct {
	OrgID, APIKeyID         uint64
	Reference, Registration string
	Background              bool
	ExpiresAt               int64
}

func (responseReferenceOwner) TableName() string { return "relay_response_references" }

func responseOwner(db *gorm.DB, org, key uint64, id string) (*responseReferenceOwner, error) {
	var owner responseReferenceOwner
	err := db.Where("org_id=? AND api_key_id=? AND reference=? AND expires_at > "+responseClock(db), org, key, responseReference(org, key, id)).Take(&owner).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &owner, nil
}

// An INSERT is the serialization point for a provider ID across all gateway
// processes. A live owner may only re-observe its own response. Use the
// database clock for expiry and never extend a pending registration on EOF.
func (r *Relay) reserveResponseReference(ctx context.Context, e *protocolEnvelope, id string) (time.Duration, error) {
	var remaining int64
	err := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := responseNow(tx)
		if err != nil {
			return err
		}
		expiry := e.referenceExpiry
		if expiry == 0 {
			expiry = now + min(int64(e.targetProfile.RetentionSeconds), int64(localResponseRetention/time.Second))
		}
		if expiry <= now {
			return errBindingConflict
		}
		q := tx.Exec(`INSERT INTO relay_response_references
            (org_id,api_key_id,reference,registration,background,expires_at)
            VALUES (?,?,?,?,?,?)
            ON CONFLICT (org_id,api_key_id,reference) DO UPDATE SET
                registration=excluded.registration,background=excluded.background,expires_at=excluded.expires_at
            WHERE relay_response_references.expires_at<=?`,
			e.orgID, e.keyID, responseReference(e.orgID, e.keyID, id), e.requestID, e.background, expiry, now)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			prior, err := responseOwner(tx, e.orgID, e.keyID, id)
			if err != nil {
				return err
			}
			if prior == nil || prior.Registration != e.requestID || prior.Background != e.background {
				return errBindingConflict
			}
			expiry = prior.ExpiresAt
		}
		e.referenceExpiry = expiry
		remaining = expiry - now
		return nil
	})
	return time.Duration(remaining) * time.Second, err
}

func expireResponseReferences(db *gorm.DB, limit int) error {
	// Recheck expiry in the outer predicate so a concurrent claimant cannot
	// lose its registration to a worker cleaning up the previous owner.
	clock := responseClock(db)
	return db.Exec("DELETE FROM relay_response_references WHERE expires_at <= "+clock+
		" AND (org_id,api_key_id,reference) IN (SELECT org_id,api_key_id,reference FROM relay_response_references WHERE expires_at <= "+clock+" ORDER BY expires_at LIMIT ?)", limit).Error
}
