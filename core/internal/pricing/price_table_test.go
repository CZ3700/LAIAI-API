package pricing

import "testing"

func TestDisabledPriceTiers(t *testing.T) {
	// Operators keep disabled prices so they can be re-enabled later. They may
	// never raise the fallback price of a different tier, even with mixed casing.
	for _, tc := range []struct {
		name, kind, config, want string
	}{
		{"image", "vidu_image", `{"price_table":{"text|1k":31,"text|2k":5,"image|2k":52},"price_table_disabled":["TEXT|1K"]}`, "5"},
		{"video", "vidu_video", `{"price_table":{"Text|720p":22,"text|1080p":3},"price_table_disabled":["text|720p"]}`, "3"},
		{"cascade", "volc_enhance_cascade", `{"price_table":{"standard|1080p|yes":14,"standard|1080p|no":4},"price_table_disabled":["standard|1080p|yes"]}`, "4"},
		{"all disabled uses base", "vidu_video", `{"price_table":{"text|1080p":31},"price_table_disabled":["text|1080p"]}`, "7"},
		{"exact beats fallback", "vidu_video", `{"price_table":{"text|540p":2,"text|1080p":31}}`, "2"},
		{"zero audio tier", "volc_audio_gen", `{"price_table":{"text":6,"ref_video":0},"price_table_disabled":["text"]}`, "0"},
		{"all audio disabled uses base", "volc_audio_gen", `{"price_table":{"text":6},"price_table_disabled":["text"]}`, "7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := &BillingRule{
				BillingType: BillingTypeDuration, BillingRule: tc.kind, DurationRate: dec("7"),
				FixedRate: dec("7"), ExtendedConfig: tc.config,
			}
			if tc.kind == "vidu_image" {
				rule.BillingType = BillingTypeRequests
			}
			cost, _ := ComputeCost(rule, UsageTokens{}, dec("1"), ExtractedFeatures{DurationSeconds: ptrDec("1")})
			assertDecEq(t, tc.kind, cost, dec(tc.want))
		})
	}
}
