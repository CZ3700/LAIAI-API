package pricing

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const currencyUnitCacheTTL = 10 * time.Second

type currencyUnitCacheEntry struct {
	unit      string
	expiresAt time.Time
}

var (
	currencyUnitMu    sync.RWMutex
	currencyUnitCache = map[weak.Pointer[sql.DB]]currencyUnitCacheEntry{}
)

// CurrencyUnit returns the configured site currency display unit ("元", "USD", etc.)
// cached briefly per *sql.DB instance. Safely defaults to "USD" if unavailable.
func CurrencyUnit(db *gorm.DB) string {
	if db == nil {
		return "USD"
	}
	sdb, err := db.DB()
	if err != nil || sdb == nil {
		return "USD"
	}
	wp := weak.Make(sdb)
	now := time.Now()
	currencyUnitMu.RLock()
	if entry, ok := currencyUnitCache[wp]; ok && now.Before(entry.expiresAt) {
		currencyUnitMu.RUnlock()
		return entry.unit
	}
	currencyUnitMu.RUnlock()

	unit := loadCurrencyUnitFromDB(db)
	currencyUnitMu.Lock()
	currencyUnitCache[wp] = currencyUnitCacheEntry{
		unit:      unit,
		expiresAt: now.Add(currencyUnitCacheTTL),
	}
	currencyUnitMu.Unlock()
	return unit
}

func loadCurrencyUnitFromDB(db *gorm.DB) string {
	var rows []struct {
		Name  string `gorm:"column:name"`
		Value string `gorm:"column:value"`
	}
	if err := db.Table("ext_settings").
		Select("name, value").
		Where("name IN ?", []string{"v1_full_settings_json", "currency_display_enabled"}).
		Find(&rows).Error; err != nil {
		return "USD"
	}
	var fullRaw, dispRaw string
	for _, r := range rows {
		switch r.Name {
		case "v1_full_settings_json":
			fullRaw = r.Value
		case "currency_display_enabled":
			dispRaw = strings.TrimSpace(r.Value)
		}
	}
	if strings.TrimSpace(fullRaw) != "" {
		var parsed struct {
			Currency struct {
				CurrencyUnit string `json:"currency_unit"`
			} `json:"currency"`
		}
		if json.Unmarshal([]byte(fullRaw), &parsed) == nil {
			if u := strings.TrimSpace(parsed.Currency.CurrencyUnit); u != "" {
				return u
			}
		}
	}
	if strings.EqualFold(dispRaw, "true") {
		return "元"
	}
	return "USD"
}

// DiscountSourceLabel summarizes the active discount sources contributing to the multiplier.
func DiscountSourceLabel(binding *ModelRuleBinding, groupRatio, byok decimal.Decimal) string {
	one := decimal.NewFromInt(1)
	var parts []string
	if binding != nil && binding.GlobalDiscountEnabled == 1 && binding.GlobalDiscount.IsPositive() {
		parts = append(parts, "全站折扣")
	}
	if binding != nil && binding.SiteDiscountEnabled == 1 && binding.SiteDiscount.IsPositive() {
		parts = append(parts, "站点折扣")
	}
	if groupRatio.IsPositive() && !groupRatio.Equal(one) {
		parts = append(parts, "等级折扣")
	}
	if byok.IsPositive() && !byok.Equal(one) {
		parts = append(parts, "BYOK")
	}
	if len(parts) == 0 {
		return "原价"
	}
	return strings.Join(parts, "+")
}

// FormatPreDeductionSettlementNote formats pre-deduction vs actual settlement reconciliation
// matching tkeapi's money.rs format.
func FormatPreDeductionSettlementNote(preDeducted, actual decimal.Decimal, unit string) string {
	if !preDeducted.IsPositive() {
		return ""
	}
	unit = cmp.Or(strings.TrimSpace(unit), "USD")
	roundedPre := RoundMoney(preDeducted)
	roundedActual := RoundMoney(actual)
	delta := roundedActual.Sub(roundedPre)
	var action string
	switch {
	case delta.IsNegative():
		action = fmt.Sprintf("退还差额 %s%s", FormatCleanMoney(delta.Neg()), unit)
	case delta.IsPositive():
		action = fmt.Sprintf("补扣差额 %s%s", FormatCleanMoney(delta), unit)
	default:
		action = "无需退补"
	}
	return fmt.Sprintf(" | [预扣结算] 已预扣 %s%s，实际消费 %s%s，%s",
		FormatCleanMoney(roundedPre), unit,
		FormatCleanMoney(roundedActual), unit,
		action,
	)
}

// FormatBillingDetail normalizes a rule formula into the unified "计算过程: ... | [预扣结算] ..." display format.
func FormatBillingDetail(
	ruleDetail string,
	discount decimal.Decimal,
	sourceLabel string,
	preDeducted, actual decimal.Decimal,
	unit string,
) string {
	unit = cmp.Or(strings.TrimSpace(unit), "USD")
	note := FormatPreDeductionSettlementNote(preDeducted, actual, unit)
	out := strings.TrimSpace(ruleDetail)
	if out == "" {
		return strings.TrimPrefix(note, " | ")
	}
	out = strings.ReplaceAll(out, "标准 Tokens 计费", "Token 计费")
	out = strings.ReplaceAll(out, "¤", unit)
	if sourceLabel != "" {
		oldTag := fmt.Sprintf("%s倍率", fmtDiscount(discount))
		newTag := fmt.Sprintf("%s倍率(%s)", fmtDiscount(discount), sourceLabel)
		out = strings.Replace(out, oldTag, newTag, 1)
	}
	if !strings.HasPrefix(out, "计算过程:") {
		out = "计算过程: " + out
	}
	return out + note
}

// FormatFallbackTokenDetail builds a human-readable token formula when no billing_rule is bound
// and passes it through FormatBillingDetail.
func FormatFallbackTokenDetail(
	prompt, cached, completion, cw5m, cw1h, aIn, aOut int64,
	priceIn, priceCached, priceOut decimal.Decimal,
	discount decimal.Decimal,
	sourceLabel string,
	preDeducted, actual decimal.Decimal,
	unit string,
) string {
	billCached := max(0, min(cached, prompt))
	billPrompt := max(0, prompt-billCached)
	cp := priceCached
	if !cp.IsPositive() {
		cp = priceIn
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Token 计费 -> (%d输入*%s + %d输出*%s", billPrompt, fmtRate(priceIn), max(0, completion), fmtRate(priceOut))
	if billCached > 0 {
		fmt.Fprintf(&sb, " + %d缓存读*%s", billCached, fmtRate(cp))
	}
	if cw5m > 0 {
		fmt.Fprintf(&sb, " + %d缓存写5m", cw5m)
	}
	if cw1h > 0 {
		fmt.Fprintf(&sb, " + %d缓存写1h", cw1h)
	}
	if aIn > 0 {
		fmt.Fprintf(&sb, " + %d音频输入", aIn)
	}
	if aOut > 0 {
		fmt.Fprintf(&sb, " + %d音频输出", aOut)
	}
	fmt.Fprintf(&sb, ")/1M * %s倍率", fmtDiscount(discount))
	return FormatBillingDetail(sb.String(), discount, sourceLabel, preDeducted, actual, unit)
}
