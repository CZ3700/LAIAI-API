package relay

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/shopspring/decimal"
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
}

func (r *Relay) reserveKeyQuota(key *identity.APIKey, amount decimal.Decimal) bool {
	if key != nil && !key.HasAnyQuotaLimit() {
		return true
	}
	if key == nil {
		return false
	}
	return identity.ReserveKeyQuota(r.DB, key.ID, amount)
}

func (r *Relay) releaseKeyQuotaReservation(key *identity.APIKey, amount decimal.Decimal) {
	if key == nil || !key.HasAnyQuotaLimit() {
		return
	}
	_ = identity.AddKeyUsageSigned(r.DB, key.ID, amount.Neg())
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
		_ = identity.RecordUnlimitedKeyUsage(r.DB.WithContext(ctx), key.ID, actual, r.Now())
		return
	}
	_ = identity.AddKeyUsageSigned(r.DB.WithContext(ctx), key.ID, actual.Sub(holdAmount))
}

func (r *Relay) prepareGroupRatio(key *identity.APIKey, inv *invocation.Invocation, model string) decimal.Decimal {
	billingGroup := r.resolveBillingGroup(key)
	if inv != nil && key != nil {
		inv.GroupName = cmp.Or(billingGroup, strings.TrimSpace(key.GroupName), "default")
	}
	if key == nil {
		return decimal.NewFromInt(1)
	}
	baseRatio := r.cachedRatioForGroup(key.OrgID, billingGroup, model)
	return r.applyUserModelDiscount(key, model, baseRatio)
}

func (r *Relay) applyUserModelDiscount(key *identity.APIKey, model string, baseRatio decimal.Decimal) decimal.Decimal {
	if r == nil || r.DB == nil || key == nil || key.UserID == nil || *key.UserID == 0 || model == "" {
		return baseRatio
	}
	var raw string
	if err := r.DB.Table("users").Select("model_discounts").Where("id = ?", *key.UserID).Scan(&raw).Error; err != nil {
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
	var b struct {
		Mid                 string          `gorm:"column:mid"`
		SiteDiscount        decimal.Decimal `gorm:"column:site_discount"`
		SiteDiscountEnabled int8            `gorm:"column:site_discount_enabled"`
	}
	_ = r.DB.Table("model_rule_bindings").
		Select("mid, site_discount, site_discount_enabled").
		Where("model = ?", model).Limit(1).Scan(&b).Error
	userVal, ok := discounts[model]
	if !ok && b.Mid != "" {
		userVal, ok = discounts[b.Mid]
	}
	if !ok || userVal <= 0 || userVal > 2 {
		return baseRatio
	}
	eff := decimal.NewFromFloat(userVal)
	if eff.GreaterThanOrEqual(baseRatio) {
		eff = baseRatio
	}
	if b.SiteDiscountEnabled == 1 && b.SiteDiscount.IsPositive() && eff.LessThan(b.SiteDiscount) {
		eff = b.SiteDiscount
	}
	return eff
}
