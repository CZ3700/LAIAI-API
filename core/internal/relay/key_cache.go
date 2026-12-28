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

// A storage error is not evidence that a cheaper model can be admitted.
// On failure the caller no longer owns the unspent balance reservation.
func (r *Relay) reserveKeyQuota(key *identity.APIKey, holdID uint64, amount decimal.Decimal) int {
	if key != nil && !key.HasAnyQuotaLimit() {
		return 0
	}
	if key == nil {
		r.release(holdID)
		return http.StatusServiceUnavailable
	}
	var ok bool
	now := r.Now()
	err := dberr.RetryRejected(r.DB, func() error {
		var err error
		ok, err = identity.ReserveKeyQuotaForOrg(r.DB, key.OrgID, key.ID, amount, now)
		return err
	})
	if err == nil && ok {
		return 0
	}
	r.release(holdID)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	return http.StatusPaymentRequired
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

func (r *Relay) releaseKeyQuotaReservation(key *identity.APIKey, amount decimal.Decimal) {
	if key == nil || !key.HasAnyQuotaLimit() {
		return
	}
	delta := amount.Neg()
	_ = dberr.RetryCompletion(r.DB, func(db *gorm.DB) error { return identity.AddKeyUsageSigned(db, key.ID, delta) })
}

func (r *Relay) settleKeyQuota(ctx context.Context, key *identity.APIKey, holdAmount, actual decimal.Decimal) {
	if key == nil {
		return
	}
	if !key.HasAnyQuotaLimit() {
		if r.usageCoalescer != nil {
			r.usageCoalescer.Record(key.ID, actual)
			return
		}
		db, now := r.DB.WithContext(ctx), r.Now()
		_ = dberr.RetryCompletion(db, func(q *gorm.DB) error { return identity.RecordUnlimitedKeyUsage(q, key.ID, actual, now) })
		return
	}
	db, delta := r.DB.WithContext(ctx), actual.Sub(holdAmount)
	_ = dberr.RetryCompletion(db, func(q *gorm.DB) error { return identity.AddKeyUsageSigned(q, key.ID, delta) })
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
