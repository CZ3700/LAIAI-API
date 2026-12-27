package task

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
)

func (t *Task) dashScopeImage() bool {
	return t.WorkflowVersion == 2 && t.Modality == "image" && remoteProvider(t.Provider) == "dashscope"
}

func dashScopeImageResult(raw []byte) (QueryResult, error) {
	layout, err := relay.ParseDashScopeImages(raw)
	if err != nil {
		return QueryResult{}, err
	}
	result := QueryResult{Status: StatusSucceeded}
	n, err := layout.MapImages(func(ref string) (string, error) {
		result.addArtifact("image", ref, nil)
		return "artifact", nil
	})
	if err != nil || n == 0 {
		return QueryResult{}, errUnavailable
	}
	// Store the ordering and text once, alongside the encrypted first
	// artifact. The public response is rebuilt from authorized rows only.
	result.Artifacts[0].DashScope = layout
	result.CompletionTokens = int64(n)
	return result, nil
}

func (s *Service) loadDashScopeImages(ctx context.Context, t *Task) error {
	_, a, err := s.loadArtifact(ctx, t, 1)
	if err != nil || a.DashScope == nil {
		return errUnavailable
	}
	i := 0
	n, err := a.DashScope.MapImages(func(marker string) (string, error) {
		if marker != "artifact" || i >= len(t.Artifacts) || t.Artifacts[i].Ordinal != i+1 || t.Artifacts[i].Kind != "image" {
			return "", errUnavailable
		}
		i++
		return t.Artifacts[i-1].URL, nil
	})
	if err != nil || n != len(t.Artifacts) || int64(n) != t.ActualTokens {
		return errUnavailable
	}
	t.dashScopeImages = a.DashScope
	return nil
}

func dashScopeImageQuery(t *Task) map[string]any {
	v := taskToOfficialView(t)
	// Use the same status vocabulary, without any video usage or duration.
	v.ResultURL, v.Versioned, v.Duration, v.CompletionTokens = "", false, 0, 0
	if v.FailReason != "" {
		v.FailReason = "DashScope task failed"
	}
	resp := forward.WrapDashScopeQuery(v)
	if t.Status != StatusSucceeded {
		return resp
	}
	out := resp["output"].(map[string]any)
	resp["usage"] = map[string]any{"image_count": t.ActualTokens}
	if t.hideArtifacts {
		out["results"] = []map[string]string{{"url": t.ResultURL}}
	} else if p := t.dashScopeImages; p != nil {
		if len(p.Choices) > 0 {
			out["choices"] = p.Choices
		}
		if len(p.Results) > 0 {
			out["results"] = p.Results
		}
		if p.Finished != nil {
			out["finished"] = *p.Finished
		}
	}
	return resp
}

// Store an image rate independently of the token and per-call rates. Just
// like the existing snapshots, this never consults current rates at poll time.
func staticImageFeatures(f pricing.ExtractedFeatures, price decimal.Decimal) string {
	raw, _ := json.Marshal(taskBillingFeatures{ExtractedFeatures: f, ImageUSD: &price})
	return string(raw)
}

func (t *Task) dashScopeImageCost(b *pricing.ModelRuleBinding, rule *pricing.BillingRule, n int64, ratio decimal.Decimal) (decimal.Decimal, string, error) {
	var f taskBillingFeatures
	if json.Unmarshal([]byte(t.FeaturesJSON), &f) != nil || f.ImageCount == nil || *f.ImageCount != t.EstTokens || n < 1 || n > t.EstTokens {
		return decimal.Zero, "", errBillingSnapshot
	}
	if rule != nil {
		if !relay.AllowsDashScopeImagePrice(rule, nil) || f.ImageUSD != nil {
			return decimal.Zero, "", errBillingSnapshot
		}
		f.ImageCount, f.TimeMultiplier = &n, &t.TimeMultiplier
		amt, detail := pricing.ComputeCost(rule, pricing.UsageTokens{}, b.EffectiveDiscount().Mul(ratio), f.ExtractedFeatures)
		return amt, detail, nil
	}
	if f.ImageUSD == nil || !f.ImageUSD.IsPositive() {
		return decimal.Zero, "", errBillingSnapshot
	}
	amt := f.ImageUSD.Mul(decimal.NewFromInt(n)).Mul(ratio)
	return amt, fmt.Sprintf("按张计费 -> (%d张 * %s单价 * %s倍率)", n, f.ImageUSD.String(), ratio.StringFixed(2)), nil
}

func (t *Task) repinImagePrice(price *relay.ModelPrice, b *pricing.ModelRuleBinding, rule *pricing.BillingRule, tm decimal.Decimal) bool {
	if !relay.AllowsDashScopeImagePrice(rule, price) {
		return false
	}
	var f pricing.ExtractedFeatures
	if json.Unmarshal([]byte(t.FeaturesJSON), &f) != nil {
		return false
	}
	f.TimeMultiplier = &tm
	var amount decimal.Decimal
	if rule != nil {
		amount = computeTaskRuleHold(b, rule, t.EstTokens, t.GroupRatio, f)
	} else {
		amount = price.ImageUSD.Mul(decimal.NewFromInt(t.EstTokens)).Mul(t.GroupRatio)
		t.FeaturesJSON = staticImageFeatures(f, price.ImageUSD)
	}
	return amount.Round(8).LessThanOrEqual(t.HoldAmountUSD)
}
