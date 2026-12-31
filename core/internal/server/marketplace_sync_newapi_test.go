package server

import (
	"fmt"
	"testing"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
)

func TestNewAPIFixedPricing(t *testing.T) {
	for _, tc := range []struct {
		expr, rule, amount string
	}{
		{`tier("standard", fixed(0.08))`, "fixed", "0.08"},
		{`(tier('per call', fixed(.123456)))`, "fixed", "0.123456"},
		{`tier("image", fixed(0.04)) * image_count`, "per_image", "0.12"},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			payload := fmt.Sprintf(`{"data":[{"model_name":"image-preview","billing_mode":"tiered_expr","billing_expr":%q,"model_ratio":37.5}]}`, tc.expr)
			got, tiers, fallback, err := convertNewAPIPricingToMarketplace([]byte(payload), defaultNewAPIQuotaPerUnit)
			if err != nil || len(got.Models) != 1 || fallback != 0 || tiers != 0 {
				t.Fatalf("err=%v models=%d tiers=%d fallback=%d", err, len(got.Models), tiers, fallback)
			}
			rule, ok := normalizeUpstreamBillingRule(got.Models[0].Billing)
			if !ok || rule.BillingType != pricing.BillingTypeRequests || rule.BillingRule != tc.rule || !rule.PromptRate.IsZero() {
				t.Fatalf("invalid fixed rule: %+v", rule)
			}
			count := int64(3)
			amount, _ := pricing.ComputeCost(&rule, pricing.UsageTokens{Prompt: 9000}, decimal.NewFromInt(1), pricing.ExtractedFeatures{ImageCount: &count})
			if !amount.Equal(decimal.RequireFromString(tc.amount)) {
				t.Fatalf("charged %s, want %s", amount, tc.amount)
			}
		})
	}
}

func TestNewAPIUnsupportedFixedExpressions(t *testing.T) {
	for _, expr := range []string{
		`fixed(0.06)`, `tier("a", fixed(-1))`, `tier("a", fixed(p))`, `tier("a", fixed(0.02) + p * 3)`,
		`tier("a", fixed(1e308))`, `tier("a", fixed(0.00000001))`, `tier("a", fixed(0.02)) * p`,
		`len <= 2000 ? tier("a", fixed(0.1)) : tier("b", p * 2)`,
	} {
		payload := fmt.Sprintf(`{"data":[{"model_name":"sample","billing_mode":"tiered_expr","billing_expr":%q,"model_ratio":37.5}]}`, expr)
		if _, _, _, err := convertNewAPIPricingToMarketplace([]byte(payload), defaultNewAPIQuotaPerUnit); err == nil {
			t.Errorf("unsupported price would fall back to a placeholder: %s", expr)
		}
	}
}

func TestNewAPISignedVendorIDs(t *testing.T) {
	const payload = `{
		"success":true,
		"vendors":[
			{"id":0,"name":"Unknown"},
			{"id":-1014,"name":"xAI","icon":"Grok"},
			{"id":1014,"name":"Positive"},
			{"id":-1,"name":"Negative"},
			{"id":18446744073709551615,"name":"Unsigned"},
			{"id":-2,"name":"Unused"}
		],
		"data":[
			{"model_name":"grok","vendor_id":-1014,"quota_type":1,"model_price":0.21},
			{"model_name":"positive","vendor_id":1014},
			{"model_name":"negative","vendor_id":-1},
			{"model_name":"unsigned","vendor_id":18446744073709551615},
			{"model_name":"orphan","vendor_id":-3,"owner_by":"Fallback"},
			{"model_name":"omitted","owner_by":"Default"},
			{"model_name":"zero","vendor_id":0,"owner_by":"Default"},
			{"model_name":"absent","vendor_id":null,"owner_by":"Default"}
		]
	}`
	got, _, _, err := convertNewAPIPricingToMarketplace([]byte(payload), defaultNewAPIQuotaPerUnit)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"xAI", "Positive", "Negative", "Unsigned", "Fallback", "Default", "Default", "Default"}
	if len(got.Models) != len(names) || len(got.Providers) != 4 {
		t.Fatalf("models=%d providers=%d", len(got.Models), len(got.Providers))
	}
	for i, model := range got.Models {
		if model.ProviderName != names[i] {
			t.Errorf("model %s matched provider %q, want %q", model.Name, model.ProviderName, names[i])
		}
		for _, p := range got.Providers {
			if (model.ProviderID == p.ID) != (p.Name == names[i]) {
				t.Errorf("incorrect provider association for %s with %s", model.Name, p.Name)
			}
		}
	}
	if b := got.Models[0].Billing; b == nil || !b.FixedRate.Equal(decimal.RequireFromString("0.21")) {
		t.Fatalf("fixed price changed: %+v", b)
	}
}

func TestNewAPIInvalidVendorIDs(t *testing.T) {
	for _, id := range []string{"1.5", "1e3", "18446744073709551616", "-9223372036854775809", `"oops"`, "false"} {
		for _, tmpl := range []string{
			`{"data":[{"model_name":"a","vendor_id":%s}]}`,
			`{"data":[{"model_name":"a"}],"vendors":[{"id":%s}]}`,
		} {
			payload := fmt.Sprintf(tmpl, id)
			if _, _, _, err := convertNewAPIPricingToMarketplace([]byte(payload), defaultNewAPIQuotaPerUnit); err == nil {
				t.Errorf("accepted invalid vendor ID in %s", payload)
			}
		}
	}
}
