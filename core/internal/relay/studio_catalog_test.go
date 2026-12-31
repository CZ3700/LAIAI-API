package relay

import (
	"testing"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
)

func studioRateChannel(rule *pricing.BillingRule) *Channel {
	return &Channel{routeView: &routeSnapshot{catalog: routeCatalog{
		bindings: map[string]*pricing.ModelRuleBinding{"test": {BillingRuleID: 1, PreDeduction: decimal.NewFromInt(1)}},
		billing:  map[uint64]*pricing.BillingRule{1: rule},
	}}}
}

func TestStudioReferenceAudioRate(t *testing.T) {
	t.Parallel()
	const video = "https://cdn.example.com/ref.mp4"
	r := &Relay{}
	rule := &pricing.BillingRule{
		BillingType: pricing.BillingTypeDuration, BillingRule: "volc_audio_gen",
		ExtendedConfig: `{"price_table":{"text":1,"ref_video":0}}`,
	}
	ch := studioRateChannel(rule)
	for _, tc := range []struct {
		name string
		url  any
	}{
		{name: "string", url: video}, {name: "object", url: map[string]any{"url": video}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := map[string]any{"input": "test", "video_url": tc.url}
			estimated := extractArkAudioPreHoldFeatures(data)
			_, _, actual, chars, err := buildVolcArkAudio15Body(data, "seed-audio-1-5", true, nil)
			if err != nil || actual.Version != "ref_video" || estimated.Version != actual.Version || !estimated.HasVideo || r.speechPriced(ch, "test", chars, &estimated) {
				t.Fatalf("estimated=%s actual=%s err=%v", estimated.Version, actual.Version, err)
			}
		})
	}
	rule.ExtendedConfig = `{"price_table":{"separate":"0.25"}}`
	if !r.speechPriced(ch, "test", 0, nil) {
		t.Fatal("missing separate-only model")
	}
	rule.ExtendedConfig = `{"price_table":{"separate":"0.25"},"price_table_disabled":["separate"]}`
	if r.speechPriced(ch, "test", 0, nil) {
		t.Fatal("disabled rate is not a fallback")
	}
}

func TestStudioImageRate(t *testing.T) {
	t.Parallel()
	r := &Relay{}
	for _, tc := range []struct {
		name, kind, tiers, extended, base string
		input                             map[string]any
		catalog, qualified                bool
	}{
		{name: "high only", kind: "image_size_pixel", tiers: `[{"size":"1024x1024","quality_pricing":true,"rate_high":"0.4"}]`, input: map[string]any{"quality": "medium"}, catalog: true},
		{name: "disabled", kind: "image_size_pixel", tiers: `[{"size":"1024x1024","rate":"0.2","enabled":false}]`, input: map[string]any{}},
		{name: "edit only", kind: "image_resolution_io", tiers: `[{"resolution":"1k","input_rate":0.2}]`, input: map[string]any{"image": "https://cdn.example.com/i.png"}, catalog: true, qualified: true},
		{name: "disabled reference tier", kind: "vidu_image", extended: `{"price_table":{"img2img|1k":1},"price_table_disabled":["img2img|1k"]}`, input: map[string]any{}},
		{name: "reference only", kind: "vidu_image", extended: `{"price_table":{"img2img|1k":1}}`, input: map[string]any{}, catalog: true},
		{name: "batch rounds after multiplication", kind: "per_image", base: "0.0000004", input: map[string]any{"n": 4}, catalog: true, qualified: true},
		{name: "zero", kind: "per_image", input: map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := &pricing.BillingRule{BillingType: pricing.BillingTypeRequests, BillingRule: tc.kind, PricingTiers: tc.tiers, ExtendedConfig: tc.extended}
			if tc.base != "" {
				rule.FixedRate = decimal.RequireFromString(tc.base)
			}
			ch := studioRateChannel(rule)
			got, valid := r.imagePriced(ch, "test", nil, nil), r.imagePriced(ch, "test", nil, tc.input)
			if got != tc.catalog || valid != tc.qualified {
				t.Fatalf("catalog=%t route=%t", got, valid)
			}
		})
	}
}
