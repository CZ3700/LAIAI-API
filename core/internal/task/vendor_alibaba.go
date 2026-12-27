package task

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// v1 stores the original signed link for the content proxy. Rebuild the
// public address consistently across native, OpenAI and callback views.
func (t *Task) publicResultURL(meta *taskRequestMeta) string {
	if t.WorkflowVersion != 2 && meta.DashScopeNative && t.ResultURL != "" {
		return "/v1/videos/" + t.TaskID + "/content"
	}
	return t.ResultURL
}

// Keep the original endpoint's idempotency material stable across rollout.
// Derived resolution and audio metadata are not separate client parameters.
func dashScopeLegacyParams(raw map[string]any) map[string]any {
	params := maps.Clone(raw)
	nested, _ := raw["parameters"].(map[string]any)
	maps.Copy(params, nested)
	delete(params, "model")
	return params
}

func dashScopeSizeTier(size string) string {
	if len(size) > 32 || strings.ContainsAny(size, "eEkK") {
		return ""
	}
	switch pricing.NormalizePixelSize(size) {
	case "832x480", "480x832", "624x624":
		return "480P"
	case "720x1280", "1280x720", "960x960", "1088x832", "832x1088":
		return "720P"
	case "1080x1920", "1920x1080", "1440x1440", "1632x1248", "1248x1632":
		return "1080P"
	}
	return ""
}

// Hosted Wan uses the same quote and trusted duration receipt as DashScope.
// Keep the native ingress flag separate because it also selects the API view.
func usesDashScopeBilling(native bool, host *hostProjection) bool {
	return native || host != nil && host.Vendor == "alibaba"
}

func (t *Task) usesDashScopeBilling() bool {
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	return usesDashScopeBilling(meta.DashScopeNative, meta.Host)
}

func allowsDashScopeTaskPrice(image bool, rule *pricing.BillingRule, price *relay.ModelPrice) bool {
	if image {
		return relay.AllowsDashScopeImagePrice(rule, price)
	}
	if rule == nil {
		return price != nil && (price.OutputUSDPer1M.IsPositive() || price.PerCallUSD.IsPositive())
	}
	switch rule.BillingType {
	case pricing.BillingTypeDuration, pricing.BillingTypeTokens:
		return true
	case pricing.BillingTypeRequests:
		return rule.BillingRule == "fixed" || rule.BillingRule == "standard"
	}
	return false
}

func dashScopeVideoFeatures(features *pricing.ExtractedFeatures, raw map[string]any) {
	input, _ := raw["input"].(map[string]any)
	features.HasAudio = features.HasAudio || input["audio_url"] != nil
	features.HasVideo = features.HasVideo || input["video_url"] != nil
	images := int64(0)
	if features.ImageRefCount != nil {
		images = *features.ImageRefCount
	}
	for _, key := range []string{"first_frame_url", "last_frame_url"} {
		if input[key] != nil {
			images++
		}
	}
	media, _ := input["media"].([]any)
	for _, entry := range media {
		item, _ := entry.(map[string]any)
		switch item["type"] {
		case "first_frame", "last_frame", "reference_image", "image":
			images++
		case "video", "reference_video":
			features.HasVideo = true
		case "audio", "reference_audio":
			features.HasAudio = true
		}
	}
	if images > 0 {
		features.ImageRefCount = &images
		features.HasImageRef = true
	}
}

// Normalize only the derived pricing inputs, never the native request.
func dashScopeVideoParams(raw map[string]any) (map[string]any, bool) {
	src, _ := raw["parameters"].(map[string]any)
	params := maps.Clone(src)
	if d, present := src["duration"]; present {
		n, ok := d.(json.Number)
		seconds, err := n.Int64()
		if !ok || err != nil || seconds < 1 || seconds > 3600 {
			return nil, false
		}
		params["duration"] = float64(seconds)
	}
	if v, present := src["resolution"]; present {
		res, ok := v.(string)
		if _, known := aliResolutionUnits[strings.ToLower(res)]; !ok || !known {
			return nil, false
		}
	}
	if v, present := src["size"]; present {
		size, _ := v.(string)
		tier := dashScopeSizeTier(size)
		res, _ := src["resolution"].(string)
		if tier == "" || res != "" && !strings.EqualFold(res, tier) {
			return nil, false
		}
		params["resolution"] = tier
	}
	if v, present := src["audio"]; present {
		audio, ok := v.(bool)
		if !ok {
			return nil, false
		}
		params["generate_audio"] = audio
	}
	if v, present := src["n"]; present && v != json.Number("1") {
		return nil, false
	}
	return params, true
}

func (s *Service) HandleAlibabaCreate(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, relay.MaxRequestBodySize+1))
	if err != nil || len(raw) > relay.MaxRequestBodySize {
		if err == nil {
			err = &http.MaxBytesError{Limit: relay.MaxRequestBodySize}
		}
		nativeBodyError(c, err)
		return
	}
	obj, ok := relay.DecodeDashScope(raw)
	if !ok {
		taskErr(c, 400, "invalid DashScope request")
		return
	}
	model := strings.TrimSpace(obj["model"].(string))
	image := relay.IsDashScopeImage(c.Request.URL.Path)
	var params map[string]any
	if image {
		count, valid := relay.DashScopeImageCount(obj, false)
		if !valid || c.GetHeader("X-DashScope-Sse") != "" {
			taskErr(c, 400, "invalid asynchronous image parameters")
			return
		}
		params = map[string]any{"n": int64(count)}
	} else if params, ok = dashScopeVideoParams(obj); !ok {
		taskErr(c, 400, "invalid DashScope parameters")
		return
	}
	if !s.checkFeature(c, key, image) || !s.gateTaskKey(c, key, model) {
		return
	}
	t, err := s.submitHTTP(c, key, SubmitInput{
		Model: model, RawBody: obj, Params: params, Content: contentFromAnyMap(obj),
		requireWorkflow: c.FullPath() != relay.DashScopeVideo,
		dashScopeNative: true,
	})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	if t.Status == StatusFailed && t.ReasonCode == submitRejected {
		taskErr(c, http.StatusBadRequest, "DashScope rejected request parameters")
		return
	}
	if t.dashScopeImage() && t.Phase == phaseTerminal {
		c.JSON(http.StatusOK, dashScopeImageQuery(t))
		return
	}
	writeVendorReceipt(c, t, forward.WrapDashScopeCreate(taskToOfficialView(t)))
}
