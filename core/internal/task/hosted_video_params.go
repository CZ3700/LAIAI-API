package task

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/shopspring/decimal"
)

// decodeTaskMap already returns small integer literals as exact float64s.
// Decimal or exponent spellings must also be exact before the caller checks
// integrality. Bound both the coefficient and exponent before expanding powers
// of ten. The widest supported control is a uint32 seed.
func hostedExactNumber(value any) (float64, bool) {
	raw, ok := value.(json.Number)
	if !ok {
		return jsonFloat(value)
	}
	if len(raw) > 64 {
		return 0, false
	}
	n, err := decimal.NewFromString(raw.String())
	if err != nil || n.Exponent() < -64 || n.Exponent() > 10 {
		return 0, false
	}
	return n.Float64()
}

func hostedAspectRatio(fields map[string]any) {
	if ratio, exists := fields["ratio"]; exists {
		fields["aspect_ratio"] = ratio
		delete(fields, "ratio")
	}
}

var hostedVideoFields = map[string]string{
	"sora":    "duration size",
	"doubao":  "duration resolution ratio seed generate_audio watermark",
	"alibaba": "duration resolution seed watermark negative_prompt",
	"vidu":    "duration resolution ratio seed",
	"kling":   "duration ratio",
	"hailuo":  "duration resolution",
}

// Resolve wire defaults before taking the idempotency and billing snapshots.
// Only the hosted entry points use these conversions. A raw size cannot stand
// in for a tier unless the outgoing vendor format carries the same meaning.
func normalizeHostedVideo(vendor, prompt string, fields map[string]any) error {
	allowed, known := hostedVideoFields[vendor]
	if !known {
		return errUnsupportedAction
	}
	if err := validateVendorFields(fields, allowed); err != nil {
		return err
	}
	for _, k := range []string{"generate_audio", "watermark"} {
		if v, exists := fields[k]; exists {
			if _, ok := v.(bool); !ok {
				return unsupportedField(k)
			}
		}
	}
	resolution := strings.ToLower(strField(fields, "resolution"))
	ratio := strField(fields, "ratio")
	switch vendor {
	case "alibaba":
		if resolution == "" {
			resolution = "720p"
		}
		if _, known := aliResolutionUnits[resolution]; !known {
			return unsupportedField("resolution")
		}
		fields["resolution"] = strings.ToUpper(resolution)
		if fields["duration"] == nil {
			fields["duration"] = float64(5)
		}
		if _, exists := fields["negative_prompt"]; exists {
			negative := strField(fields, "negative_prompt")
			if negative == "" {
				return unsupportedField("negative_prompt")
			}
			fields["negative_prompt"] = negative
		}
	case "doubao":
		if hasDirectiveMarker(prompt) && forward.ExtractArkPromptResolution(prompt) != "" {
			return unsupportedField("resolution")
		}
		if resolution == "" {
			resolution = "720p"
		}
		if _, known := seedanceResolutionPixels[resolution]; !known {
			return unsupportedField("resolution")
		}
		fields["resolution"] = resolution
		if ratio != "" && !slices.Contains([]string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16", "adaptive"}, ratio) {
			return unsupportedField("ratio")
		}
	case "vidu", "kling":
		if ratio != "" && !slices.Contains([]string{"16:9", "9:16", "1:1"}, ratio) {
			return unsupportedField("ratio")
		}
		hostedAspectRatio(fields)
		if fields["duration"] == nil {
			fields["duration"] = float64(5)
		}
		if vendor == "vidu" {
			if resolution == "" {
				resolution = "540p"
			}
			if !slices.Contains([]string{"360p", "480p", "512", "540p", "720p", "1080p"}, resolution) {
				return unsupportedField("resolution")
			}
			fields["resolution"] = resolution
		}
	case "hailuo":
		if resolution != "" {
			if _, known := hailuoResolutionUnits[resolution]; !known {
				return unsupportedField("resolution")
			}
			fields["resolution"] = strings.ToUpper(resolution)
		}
	case "sora":
		size := strField(fields, "size")
		if size == "" {
			size = "720x1280"
		}
		if !slices.Contains([]string{"720x1280", "1280x720", "1024x1792", "1792x1024"}, size) {
			return unsupportedField("size")
		}
		fields["size"] = size
		if fields["duration"] == nil {
			fields["duration"] = float64(4)
		}
		if !jsonNumberIn(fields["duration"], 4, 8, 12) {
			return unsupportedField("duration")
		}
	}
	return nil
}

// The v2 text-to-video adapter requires an explicit ratio. Only its 768P
// output has a corresponding tier in the built-in MiniMax price estimator.
func planHostedMiniMax(in *SubmitInput) error {
	p := map[string]any{"duration": float64(6), "resolution": "768P", "ratio": "16:9"}
	maps.Copy(p, in.Params)
	if d, ok := jsonFloat(p["duration"]); !ok || d < 4 || d > 15 {
		return unsupportedField("duration")
	}
	if p["resolution"] != "768P" {
		return unsupportedField("resolution")
	}
	in.Params = p
	return nil
}

// A replacement keeps the original hold and feature snapshot. Model-specific
// defaults can change the tier even at equal token estimates, and a different
// physical model can change the estimate at an identical requested tier.
func (next *submitCandidate) matchesHostedReservation(t *Task, original, planned SubmitInput) bool {
	for _, field := range []string{"duration", "resolution", "size", "generate_audio"} {
		if original.Params[field] != planned.Params[field] {
			return false
		}
	}
	tokens := next.adaptor.EstimateOutputTokens(planned.Model, planned.Content, planned.Params)
	if next.cascade != nil && next.cascade.ResMul > 0 {
		tokens = scaleTokensByMul(tokens, next.cascade.ResMul)
	}
	return tokens == t.EstTokens
}
