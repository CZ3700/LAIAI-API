package relay

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/dberr"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// VerifyAPIKey validates rawKey with a short-TTL auth identity cache (KindAPIKey).
// Expiration is re-checked on every hit and invalidated on any token/org/user write.
func (r *Relay) VerifyAPIKey(ctx context.Context, rawKey string) (*identity.APIKey, error) {
	if k, ok := identity.PreVerifiedAPIKeyFromContext(ctx); ok && k != nil {
		return k, nil
	}
	if r == nil || r.DB == nil {
		return nil, identity.ErrKeyInvalid
	}
	if !strings.HasPrefix(rawKey, "sk-laiai-") {
		return nil, identity.ErrKeyInvalid
	}
	now := r.Now()
	if r.keyAuth == nil {
		return identity.VerifyKey(r.DB.WithContext(ctx), rawKey, now)
	}
	keyDigest := sha256.Sum256([]byte(rawKey))
	cached, err := r.keyAuth.getOrLoad(keyDigest, func() (*identity.APIKey, error) {
		return identity.VerifyKey(r.DB.WithContext(ctx), rawKey, now)
	})
	if err != nil {
		return nil, err
	}
	if cached.ExpiresAt != nil && now.After(*cached.ExpiresAt) {
		r.keyAuth.invalidate(keyDigest)
		return nil, identity.ErrKeyExpired
	}
	cp := *cached
	return &cp, nil
}

// EnableUsageCoalescing activates background write-behind batching for unlimited keys.
func (r *Relay) EnableUsageCoalescing(window time.Duration) {
	if r == nil || r.DB == nil {
		return
	}
	if r.usageCoalescer != nil {
		return
	}
	r.usageCoalescer = identity.NewKeyUsageCoalescer(r.DB, window, r.Now)
}

// FlushKeyUsage synchronously flushes any pending unlimited-key usage deltas to PostgreSQL.
func (r *Relay) FlushKeyUsage(ctx context.Context) error {
	if r == nil || r.usageCoalescer == nil {
		return nil
	}
	return r.usageCoalescer.Flush(ctx)
}

// CloseUsageCoalescer stops the background usage coalescer and drains remaining increments.
func (r *Relay) CloseUsageCoalescer() {
	if r == nil || r.usageCoalescer == nil {
		return
	}
	r.usageCoalescer.Close()
	if state, ok := r.usageCoalescer.WriteStats(); ok && state.DrainFailed && r.Log != nil {
		r.Log.Error("key usage drain incomplete; manual reconciliation required",
			"unconfirmed_keys", state.Unconfirmed, "write_failures", state.Failures)
	}
}

// This receipt belongs to the request, never to a cached APIKey shared by
// several requests. Keep the original calendar even across a long stream.
type keyQuotaReservation struct {
	orgID, keyID uint64
	limited      bool
	amount       decimal.Decimal
	reservedAt   time.Time
}

// A storage error is not evidence that a cheaper model can be admitted.
// On failure the caller no longer owns the unspent balance reservation.
func (r *Relay) reserveKeyQuota(key *identity.APIKey, holdID uint64, amount decimal.Decimal) (keyQuotaReservation, int) {
	if key == nil {
		r.release(holdID)
		return keyQuotaReservation{}, http.StatusServiceUnavailable
	}
	q := keyQuotaReservation{orgID: key.OrgID, keyID: key.ID, limited: key.HasAnyQuotaLimit(), amount: amount}
	if !q.limited {
		return q, 0
	}
	var ok bool
	err := dberr.RetryRejected(r.DB, func() error {
		var err error
		q.reservedAt = r.Now()
		ok, err = identity.ReserveKeyQuotaForOrg(r.DB, q.orgID, q.keyID, amount, q.reservedAt)
		return err
	})
	if err == nil && ok {
		// The database stores the reservation as NUMERIC(20,8). Compare
		// actual usage with that stored value, not a higher-scale estimate.
		if q.amount.Exponent() < -8 && r.DB.Dialector.Name() == "postgres" {
			q.amount = q.amount.Round(8)
		}
		return q, 0
	}
	r.release(holdID)
	if err != nil {
		return keyQuotaReservation{}, http.StatusServiceUnavailable
	}
	return keyQuotaReservation{}, http.StatusPaymentRequired
}

func rejectKeyQuota(c *gin.Context, code int, finish func(string, int, string)) {
	if code == http.StatusPaymentRequired {
		finish(invocation.StatusInsufficientBalance, code, "api key quota exceeded")
		relayErr(c, code, "this api key has reached its quota limit")
		return
	}
	finish(invocation.StatusUpstreamError, code, "quota storage unavailable")
	relayErr(c, code, "quota storage unavailable")
}

func (r *Relay) releaseKeyQuotaReservation(q keyQuotaReservation) {
	if q.limited {
		r.settleKeyQuota(context.Background(), q, decimal.Zero)
	}
}

func (r *Relay) settleKeyQuota(ctx context.Context, q keyQuotaReservation, actual decimal.Decimal) {
	if !q.limited && r.usageCoalescer != nil {
		r.usageCoalescer.Record(q.keyID, actual)
		return
	}
	at := q.reservedAt
	delta := actual
	if q.limited {
		delta = actual.Sub(q.amount)
	} else {
		at = r.Now()
	}
	if delta.IsZero() {
		return
	}
	err := dberr.RetryCompletion(r.DB.WithContext(ctx), func(db *gorm.DB) error {
		if q.limited {
			return identity.AdjustReservedKeyUsage(db, q.orgID, q.keyID, delta, at)
		}
		return identity.RecordUnlimitedKeyUsage(db, q.keyID, delta, at)
	})
	if err != nil {
		n := r.metrics.quotaWriteFailures.Add(1)
		if r.Log != nil && n%100 == 1 {
			r.Log.Warn("synchronous key usage write unconfirmed", "total", n)
		}
	}
}

func (r *Relay) prepareGroupRatio(ctx context.Context, view *routeSnapshot, key *identity.APIKey, inv *invocation.Invocation, model string) decimal.Decimal {
	billingGroup := view.billingGroup(key)
	if inv != nil && key != nil {
		inv.GroupName = cmp.Or(billingGroup, strings.TrimSpace(key.GroupName), "default")
	}
	if key == nil {
		return decimal.NewFromInt(1)
	}
	baseRatio := view.groupRatio(billingGroup, model, true)
	return r.applyUserModelDiscount(ctx, view, key, model, baseRatio)
}

func (r *Relay) applyUserModelDiscount(ctx context.Context, view *routeSnapshot, key *identity.APIKey, model string, baseRatio decimal.Decimal) decimal.Decimal {
	if r == nil || r.DB == nil || key == nil || key.UserID == nil || *key.UserID == 0 || model == "" {
		return baseRatio
	}
	var raw string
	if err := r.DB.WithContext(ctx).Table("users").Select("model_discounts").Where("id = ?", *key.UserID).Scan(&raw).Error; err != nil {
		return baseRatio
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return baseRatio
	}
	var discounts map[string]float64
	if err := json.Unmarshal([]byte(raw), &discounts); err != nil || len(discounts) == 0 {
		return baseRatio
	}
	b := view.catalog.bindings[model]
	userVal, ok := discounts[model]
	if !ok && b != nil && b.Mid != "" {
		userVal, ok = discounts[b.Mid]
	}
	if !ok || userVal <= 0 || userVal > 2 {
		return baseRatio
	}
	eff := decimal.NewFromFloat(userVal)
	if eff.GreaterThanOrEqual(baseRatio) {
		eff = baseRatio
	}
	if b != nil && b.SiteDiscountEnabled == 1 && b.SiteDiscount.IsPositive() && eff.LessThan(b.SiteDiscount) {
		eff = b.SiteDiscount
	}
	return eff
}
