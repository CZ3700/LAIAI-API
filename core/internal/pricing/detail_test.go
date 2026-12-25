package pricing

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFormatBillingDetailAndSettlementNotes(t *testing.T) {
	t.Parallel()

	d68 := decimal.RequireFromString("0.68")
	pre := decimal.RequireFromString("0.3")
	actual := decimal.RequireFromString("0.002258")

	gotRefund := FormatBillingDetail(
		"标准 Tokens 计费 -> (86输入*20 + 16输出*100)/1M * 0.68倍率",
		d68, "全站折扣", pre, actual, "元",
	)
	wantRefund := "计算过程: Token 计费 -> (86输入*20 + 16输出*100)/1M * 0.68倍率(全站折扣) | [预扣结算] 已预扣 0.3元，实际消费 0.002258元，退还差额 0.297742元"
	if gotRefund != wantRefund {
		t.Fatalf("refund detail =\n%s\nwant:\n%s", gotRefund, wantRefund)
	}

	gotExtra := FormatPreDeductionSettlementNote(decimal.RequireFromString("0.1"), decimal.RequireFromString("0.25"), "USD")
	wantExtra := " | [预扣结算] 已预扣 0.1USD，实际消费 0.25USD，补扣差额 0.15USD"
	if gotExtra != wantExtra {
		t.Fatalf("extra note = %q, want %q", gotExtra, wantExtra)
	}

	gotExact := FormatPreDeductionSettlementNote(decimal.RequireFromString("0.5"), decimal.RequireFromString("0.5"), "元")
	wantExact := " | [预扣结算] 已预扣 0.5元，实际消费 0.5元，无需退补"
	if gotExact != wantExact {
		t.Fatalf("exact note = %q, want %q", gotExact, wantExact)
	}

	// Fallback token formula uses priceIn when priceCached is zero and replaces standard label.
	gotFallback := FormatFallbackTokenDetail(
		100, 14, 16, 0, 0, 0, 0,
		decimal.RequireFromString("20"), decimal.Zero, decimal.RequireFromString("100"),
		d68, "全站折扣", pre, actual, "元",
	)
	wantFallback := "计算过程: Token 计费 -> (86输入*20 + 16输出*100 + 14缓存读*20)/1M * 0.68倍率(全站折扣) | [预扣结算] 已预扣 0.3元，实际消费 0.002258元，退还差额 0.297742元"
	if gotFallback != wantFallback {
		t.Fatalf("fallback detail =\n%s\nwant:\n%s", gotFallback, wantFallback)
	}

	// Currency placeholder replacement.
	gotCurr := FormatBillingDetail("按次 -> 1次*0.5¤/次 * 1.00倍率", decimal.NewFromInt(1), "原价", decimal.Zero, decimal.RequireFromString("0.5"), "元")
	wantCurr := "计算过程: 按次 -> 1次*0.5元/次 * 1.00倍率(原价)"
	if gotCurr != wantCurr {
		t.Fatalf("currency replace = %q, want %q", gotCurr, wantCurr)
	}

	// Discount source label priority/combination.
	b := &ModelRuleBinding{
		GlobalDiscountEnabled: 1, GlobalDiscount: d68,
		SiteDiscountEnabled: 1, SiteDiscount: decimal.RequireFromString("0.9"),
	}
	if got := DiscountSourceLabel(b, decimal.RequireFromString("0.8"), decimal.NewFromInt(1)); got != "全站折扣+站点折扣+等级折扣" {
		t.Fatalf("DiscountSourceLabel = %q", got)
	}
	if got := DiscountSourceLabel(nil, decimal.NewFromInt(1), decimal.NewFromInt(1)); got != "原价" {
		t.Fatalf("DiscountSourceLabel(nil) = %q, want 原价", got)
	}
}

func TestCurrencyUnitFromDB(t *testing.T) {
	t.Parallel()

	// Nil DB defaults safely to USD.
	if got := CurrencyUnit(nil); got != "USD" {
		t.Fatalf("CurrencyUnit(nil) = %q, want USD", got)
	}

	openDB := func() *gorm.DB {
		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		if err := db.Exec(`CREATE TABLE ext_settings (name TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '')`).Error; err != nil {
			t.Fatalf("create ext_settings: %v", err)
		}
		return db
	}

	dbFull := openDB()
	dbFull.Exec(`INSERT INTO ext_settings (name, value) VALUES ('v1_full_settings_json', '{"currency":{"currency_unit":"元"}}')`)
	if got := CurrencyUnit(dbFull); got != "元" {
		t.Fatalf("CurrencyUnit(full) = %q, want 元", got)
	}

	dbFlag := openDB()
	dbFlag.Exec(`INSERT INTO ext_settings (name, value) VALUES ('currency_display_enabled', 'true')`)
	if got := CurrencyUnit(dbFlag); got != "元" {
		t.Fatalf("CurrencyUnit(flag) = %q, want 元", got)
	}

	dbDefault := openDB()
	if got := CurrencyUnit(dbDefault); got != "USD" {
		t.Fatalf("CurrencyUnit(default) = %q, want USD", got)
	}
}
