package relay

import (
	"errors"
	"maps"
	"strings"

	"github.com/laiai/laiai-next/core/internal/pricing"
)

// DashScopeImageCount returns the upper bound for the hold. A filtered item
// or an interleaved text block never contributes to the delivered count.
func DashScopeImageCount(obj map[string]any, synchronous bool) (int, bool) {
	params, _ := obj["parameters"].(map[string]any)
	for _, key := range []string{"prompt_extend", "enable_interleave", "enable_sequential", "stream", "layer_decomposition"} {
		if x, exists := params[key]; exists {
			if _, ok := x.(bool); !ok {
				return 0, false
			}
		}
	}
	for _, key := range []string{"size", "quality", "resolution"} {
		if value, ok := params[key]; ok && !nonblank(value) {
			return 0, false
		}
	}
	if params["stream"] == true && (!synchronous || params["enable_interleave"] != true) {
		return 0, false
	}
	if _, valid := imageInputEncoding(obj); !valid {
		return 0, false
	}
	input, _ := obj["input"].(map[string]any)
	for _, key := range []string{"base_image_url", "mask_image_url"} {
		if ref, exists := input[key]; exists {
			if _, valid := imageInputEncoding(map[string]any{"image": ref}); !valid || !nonblank(ref) {
				return 0, false
			}
		}
	}
	if params["enable_interleave"] == true {
		if _, ok := optionalBound(params, "n", 1, 1, 1); !ok || params["enable_sequential"] == true {
			return 0, false
		}
		n, ok := optionalBound(params, "max_images", 5, 1, 5)
		return int(n), ok
	}
	if _, exists := params["max_images"]; exists {
		return 0, false
	}
	// Older image synthesis and Wan 2.6 can return four images when n is
	// omitted. An alias need not contain the upstream model's name.
	def, limit := int64(4), int64(6)
	if params["enable_sequential"] == true {
		def, limit = 12, 12
	}
	n, ok := optionalBound(params, "n", def, 1, limit)
	return int(n), ok
}

// Apply service defaults after resolving the actual channel model. Never
// rewrite an omitted count into the request. A failover must still fit
// the selected hold if the destination uses a different default.
func DashScopeImageReservation(obj map[string]any, model string, bound int64) int64 {
	params, _ := obj["parameters"].(map[string]any)
	if params["n"] != nil || params["enable_interleave"] == true || params["enable_sequential"] == true {
		return bound
	}
	name := strings.ToLower(strings.TrimSpace(model))
	if strings.HasPrefix(name, "wan2.7-image") || strings.HasPrefix(name, "qwen-image") || strings.HasPrefix(name, "z-image-") {
		return 1
	}
	return 4
}

// Legacy editing uses a single base image and a separate mask. A mask
// isn't an additional reference image for pricing.
func DashScopeImageFeatures(obj map[string]any, count int64) pricing.ExtractedFeatures {
	f := extractImageFeaturesFromMap(obj, count)
	params, _ := obj["parameters"].(map[string]any)
	f.PromptExtend = f.PromptExtend || params["prompt_extend"] == true
	f.LayerDecomposition = f.LayerDecomposition || params["layer_decomposition"] == true
	input, _ := obj["input"].(map[string]any)
	if nonblank(input["base_image_url"]) {
		n := int64(1)
		if f.ImageRefCount != nil {
			n += *f.ImageRefCount
		}
		f.HasImageRef = true
		f.ImageRefCount = &n
	}
	return f
}

func AllowsDashScopeImagePrice(rule *pricing.BillingRule, price *ModelPrice) bool {
	if rule == nil {
		return price != nil && price.ImageUSD.IsPositive()
	}
	if rule.BillingType != pricing.BillingTypeRequests {
		return false
	}
	switch rule.BillingRule {
	case "fixed", "standard", "per_image", "image_resolution", "image_resolution_io", "image_size_pixel", "vidu_image", "volc_seedream_pro":
		return true
	}
	return false
}

// Only allow documented result fields. In particular, task/request IDs,
// per-item error text and signed URLs must not escape the delivery boundary.
type DashScopeImages struct {
	Stats    map[string]any    `json:"stats,omitempty"`
	Choices  []dashScopeChoice `json:"choices,omitempty"`
	Results  []dashScopeResult `json:"results,omitempty"`
	Finished *bool             `json:"finished,omitempty"`
}
type dashScopeChoice struct {
	FinishReason string `json:"finish_reason,omitempty"`
	Message      struct {
		Role    string          `json:"role"`
		Content []dashScopePart `json:"content"`
	} `json:"message"`
}
type dashScopePart struct {
	Type  string `json:"type,omitempty"`
	Text  string `json:"text,omitempty"`
	Image string `json:"image,omitempty"`
}
type dashScopeResult struct {
	URL  string `json:"url,omitempty"`
	Code string `json:"code,omitempty"`
}

// A successful response can include token and size diagnostics. Keep
// bounded scalar fields, but never use reported counts as proof of delivery.
func dashScopeImageStats(usage map[string]any) map[string]any {
	stats := map[string]any{}
	for _, key := range []string{"input_image_count", "output_image_count", "input_tokens", "output_tokens", "total_tokens"} {
		if n, ok := intBound(usage, key, 0, 1<<48); ok {
			stats[key] = n
		}
	}
	if val, _ := usage["output_image_type"].(string); isResolutionTierLike(val) {
		stats["output_image_type"] = val
	}
	if size, _ := usage["size"].(string); len(size) <= 32 && !strings.ContainsAny(size, "eE") && pricing.NormalizePixelSize(size) != "" {
		stats["size"] = size
	}
	return stats
}

func (p *DashScopeImages) PublicOutput() map[string]any {
	out := map[string]any{}
	if len(p.Choices) > 0 {
		out["choices"] = p.Choices
	}
	if len(p.Results) > 0 {
		out["results"] = p.Results
	}
	if p.Finished != nil {
		out["finished"] = *p.Finished
	}
	return out
}

func (p *DashScopeImages) Usage(count int64) map[string]any {
	usage := map[string]any{"image_count": count}
	if p != nil {
		maps.Copy(usage, p.Stats)
	}
	if _, ok := usage["output_image_count"]; ok {
		usage["output_image_count"] = count
	}
	return usage
}

var errDashScopeImage = errors.New("invalid DashScope image result")

func ParseDashScopeImages(raw []byte) (*DashScopeImages, error) {
	return parseDashScopeImages(raw, false)
}

func parseDashScopeImages(raw []byte, stream bool) (*DashScopeImages, error) {
	top, ok := strictObject(raw)
	if !ok {
		return nil, errDashScopeImage
	}
	return decodeDashScopeImages(top, stream, nil)
}

func decodeDashScopeImages(top map[string]any, stream bool, hosted *hostedImage) (*DashScopeImages, error) {
	out, _ := top["output"].(map[string]any)
	if out == nil || top["code"] != nil || top["error"] != nil || out["code"] != nil || out["error"] != nil || out["task_status"] != nil && out["task_status"] != "SUCCEEDED" {
		return nil, errDashScopeImage
	}
	usage, _ := top["usage"].(map[string]any)
	p := &DashScopeImages{Stats: dashScopeImageStats(usage)}
	if finished, exists := out["finished"]; exists {
		v, ok := finished.(bool)
		if !ok || !stream && !v {
			return nil, errDashScopeImage
		}
		p.Finished = &v
	}
	if items, ok := out["results"].([]any); ok && len(items) > 0 && out["choices"] == nil {
		for _, item := range items {
			entry, _ := item.(map[string]any)
			ref, _ := entry["url"].(string)
			switch {
			case nonblank(entry["code"]) && ref == "":
				p.Results = append(p.Results, dashScopeResult{Code: "ImageFailed"})
			case validMediaURL(ref) && entry["code"] == nil && entry["error"] == nil:
				p.Results = append(p.Results, dashScopeResult{URL: ref})
			default:
				return nil, errDashScopeImage
			}
		}
		return p, nil
	}
	choices, ok := out["choices"].([]any)
	if !ok || len(choices) == 0 || out["results"] != nil {
		return nil, errDashScopeImage
	}
	for _, item := range choices {
		choice, _ := item.(map[string]any)
		var c dashScopeChoice
		c.FinishReason, _ = choice["finish_reason"].(string)
		msg, _ := choice["message"].(map[string]any)
		if hosted != nil && (!hosted.complete(choice) || !hosted.complete(msg) || msg["role"] != nil && msg["role"] != "assistant") {
			return nil, errDashScopeImage
		}
		parts, _ := msg["content"].([]any)
		if stream && c.FinishReason == "stop" && len(parts) == 0 {
			c.Message.Content = []dashScopePart{}
		} else if len(parts) == 0 {
			return nil, errDashScopeImage
		}
		if choice["error"] != nil || c.FinishReason != "" && c.FinishReason != "stop" && !(stream && c.FinishReason == "null") {
			return nil, errDashScopeImage
		}
		c.Message.Role = "assistant"
		for _, part := range parts {
			block, _ := part.(map[string]any)
			if hosted != nil && !hosted.complete(block) {
				return nil, errDashScopeImage
			}
			typ, _ := block["type"].(string)
			ref, _ := block["image"].(string)
			text, _ := block["text"].(string)
			switch {
			case validMediaURL(ref) && block["text"] == nil && (typ == "" || typ == "image"):
				c.Message.Content = append(c.Message.Content, dashScopePart{Type: typ, Image: ref})
			case text != "" && block["image"] == nil && (typ == "" || typ == "text"):
				if privateDashScopeText(text, top["request_id"], out["task_id"]) {
					return nil, errDashScopeImage
				}
				c.Message.Content = append(c.Message.Content, dashScopePart{Type: typ, Text: text})
			default:
				return nil, errDashScopeImage
			}
		}
		p.Choices = append(p.Choices, c)
	}
	return p, nil
}

func privateDashScopeText(text string, identifiers ...any) bool {
	if strings.Contains(text, "://") && strings.Contains(text, "?") {
		return true
	}
	for _, v := range identifiers {
		if id, _ := v.(string); id != "" && (text == id || len(id) >= 8 && strings.Contains(text, id)) {
			return true
		}
	}
	return false
}

// Replace every deliverable image in order. The caller owns the projection
// and provides the conversion at the encrypted storage or client boundary.
func (p *DashScopeImages) MapImages(convert func(string) (string, error)) (int, error) {
	n := 0
	visit := func(ref *string) error {
		if *ref == "" {
			return nil
		}
		v, err := convert(*ref)
		if err != nil {
			return err
		}
		*ref = v
		n++
		return nil
	}
	for i := range p.Results {
		if err := visit(&p.Results[i].URL); err != nil {
			return n, err
		}
	}
	for _, c := range p.Choices {
		for i := range c.Message.Content {
			if err := visit(&c.Message.Content[i].Image); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}
