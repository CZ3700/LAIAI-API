package task

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// Resolve the action once, before choosing an encoder. Only a request in the
// selected provider's own dialect may retain fields outside the conversion
// matrix. No customer path is ever spliced into a dispatch URL.
type nativeProtocol struct {
	Version, Action string
	Native          bool
}

type unsupportedField string

func (f unsupportedField) Error() string {
	key := string(f)
	if key == "" || len(key) > 64 || strings.IndexFunc(key, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-')
	}) >= 0 {
		key = "invalid_field"
	}
	return "unsupported video field: " + key
}

const (
	frameFields      = " images image_urls image_url image"
	clipFields       = " videos video_urls video_url"
	soundFields      = " audios audio_urls audio_url"
	generationFields = "model content prompt callback_url "
	arkFields        = generationFields + "resolution ratio duration camera_fixed seed generate_audio return_last_frame watermark stream service_tier execution_expires_after draft tools safety_identifier priority frames omni_reference_task_type output_format bitrate_mode fps framespersecond web_search size draft_task_id first_frame_image last_frame_image files links" + frameFields + clipFields + soundFields
	viduFields       = generationFields + "action n duration resolution aspect_ratio ratio size audio generate_audio is_rec seed off_peak watermark wm_position wm_url payload meta_data movement_amplitude style sounds" + frameFields + soundFields
	klingFields      = generationFields + "action contents settings options resolution ratio aspect_ratio duration audio generate_audio multi_shot camera_control seed watermark external_task_id watermark_info" + frameFields + clipFields
	miniFields       = generationFields + "resolution ratio duration seed generate_audio aigc_watermark watermark first_frame_image last_frame_image" + frameFields + clipFields + soundFields
	dashFields       = generationFields + "input parameters resolution ratio duration prompt_extend watermark seed audio generate_audio shot_type negative_prompt template img_url first_frame_url last_frame_url media files links size" + frameFields + clipFields + soundFields
	kitFields        = "model content callback_url action mode scene resolution fps framespersecond area safety_identifier duration" + clipFields
)

func supportedAction(path, requested, fallback string, actions ...string) (string, bool, error) {
	for _, action := range actions {
		if path == action || strings.HasPrefix(path, action+"/") {
			if requested != "" && requested != action {
				return "", false, unsupportedField("action")
			}
			return action, true, nil
		}
	}
	if requested != "" {
		if !slices.Contains(actions, requested) {
			return "", false, unsupportedField("action")
		}
		return requested, false, nil
	}
	return fallback, false, nil
}

// Inputs may contain role-bearing media in OpenAI content blocks. Preserve
// those roles and their order instead of taking an images-only projection.
func conversionInput(in SubmitInput) map[string]any {
	raw := buildAdapterInputMap(in)
	for _, group := range []struct{ field, kind string }{{"images", "image_url"}, {"videos", "video_url"}, {"audios", "audio_url"}} {
		if in.RawBody[group.field] != nil || in.Params[group.field] != nil {
			continue
		}
		var items []any
		for _, entry := range in.Content {
			part, _ := entry.(map[string]any)
			if part["type"] != group.kind {
				continue
			}
			if u := forward.AsMediaURL(part[group.kind]); u != "" {
				it := map[string]any{"url": u}
				if role, ok := part["role"].(string); ok && role != "" {
					it["role"] = role
				}
				items = append(items, it)
			}
		}
		if len(items) > 0 {
			raw[group.field] = items
		}
	}
	delete(raw, "action")
	return raw
}

func chooseKlingAction(in SubmitInput, model string) string {
	raw := conversionInput(in)
	contents, _ := raw["contents"].([]any)
	if len(contents) > 0 {
		path := forward.ResolveKlingDynamicPath("/text-to-video/", model, raw)
		return strings.Split(strings.TrimPrefix(path, "/"), "/")[0]
	}
	images := forward.CollectMediaValues(raw, []string{"images", "image_urls", "image_url", "image"})
	if strings.Contains(strings.ToLower(model), "omni") || len(images) > 2 || len(forward.CollectMediaValues(raw, []string{"videos", "video_url", "video_urls"})) > 0 {
		return "omni-video"
	}
	for _, item := range images {
		_, role := forward.ParseMediaItem(item, "")
		if role == "reference_image" || role == "reference" || role == "refer_image" {
			return "omni-video"
		}
	}
	if len(images) > 0 {
		return "image-to-video"
	}
	return "text-to-video"
}

// Conversion codecs consume specific block fields. Checking only the top
// level would silently drop an unsupported media role, option, or media type.
func validateConvertedContent(content []any, allowed []string) error {
	for i, entry := range content {
		path := "content." + strconv.Itoa(i) + "."
		part, _ := entry.(map[string]any)
		kind := strField(part, "type")
		switch kind {
		case "text":
			text, ok := part["text"].(string)
			if !ok || text != "" && !slices.Contains(allowed, "prompt") {
				return unsupportedField(path + "text")
			}
		case "draft_task":
			if !slices.Contains(allowed, "draft_task_id") {
				return unsupportedField(path + "type")
			}
		case "image_url", "video_url", "audio_url":
			if !slices.Contains(allowed, kind) {
				return unsupportedField(path + "type")
			}
			if forward.AsMediaURL(part[kind]) == "" {
				return unsupportedField(path + kind)
			}
		default:
			return unsupportedField(path + "type")
		}
		for _, key := range slices.Sorted(maps.Keys(part)) {
			if key != "type" && key != kind && !(key == "role" && kind != "text" && kind != "draft_task") {
				return unsupportedField(path + key)
			}
		}
		if nested, ok := part[kind].(map[string]any); ok {
			field := "url"
			if kind == "draft_task" {
				field = "id"
			}
			for _, key := range slices.Sorted(maps.Keys(nested)) {
				if key != field {
					return unsupportedField(path + kind + "." + key)
				}
			}
		}
	}
	return nil
}

// Both vendor families have multiple adapters. Validate against the chosen
// v1 dialect only after routing, leaving v2/v3 and legacy inputs independent.
func validateHostedV1(in *SubmitInput, path string) error {
	raw := map[string]any{"model": in.Model}
	maps.Copy(raw, in.Params)
	_, err := vendorV1Input(path, raw)
	return err
}

func planNativeProtocol(in *SubmitInput, ad Adaptor, provider, model string, policy mediaPolicy) error {
	in.protocol = nativeProtocol{}
	if native, ok := ad.(*nativeVeoTask); ok {
		return native.plan(in, model, policy)
	}
	if !creativeReferencesBound(provider, in) {
		return errUnsupportedAction
	}
	if in.creativeVersion != "" {
		if !in.versioned || policy.DisableArtifactAPI || model != in.Model || slices.Contains(policy.DisabledAdapters, provider+"/"+in.Action+"/"+in.creativeVersion) {
			return errUnsupportedAction
		}
		in.protocol = nativeProtocol{Version: in.creativeVersion, Action: in.Action, Native: true}
		return nil
	}
	if _, ok := ad.(klingTask); ok {
		_, action := klingSubmitFields(*in)
		native := in.InboundPath == "/v1/videos/text2video" || in.InboundPath == "/v1/videos/image2video"
		if native && in.InboundPath != "/v1/videos/"+action {
			return errUnsupportedAction
		}
		if in.host != nil {
			if err := validateHostedV1(in, "/v1/videos/"+action); err != nil {
				return err
			}
			native = true
		}
		if native && slices.Contains(policy.DisabledAdapters, provider+"/"+action+"/kling-v1") {
			return errUnsupportedAction
		}
		in.protocol = nativeProtocol{Version: "kling-v1", Action: action, Native: native}
		return nil
	}
	if _, ok := ad.(hailuoTask); ok && (in.InboundPath == "/v1/video_generation" || in.host != nil) {
		if slices.Contains(policy.DisabledAdapters, provider+"/generation/hailuo-v1") {
			return errUnsupportedAction
		}
		if in.host != nil {
			if err := validateHostedV1(in, "/v1/video_generation"); err != nil {
				return err
			}
		}
		in.protocol = nativeProtocol{Version: "hailuo-v1", Action: "generation", Native: true}
		return planHailuoV1(in, model)
	}
	if _, ok := ad.(jimengVideoTask); ok && (in.InboundPath == jimengNativeCreate || in.host != nil && in.host.Vendor == "jimeng") {
		if slices.Contains(policy.DisabledAdapters, provider+"/generation/jimeng-v3") {
			return errUnsupportedAction
		}
		return planJimeng(in, model)
	}
	if !in.versioned {
		return nil
	}
	var plan nativeProtocol
	var fields string
	var err error
	path := in.InboundPath
	action := strField(in.Params, "action")
	switch ad.(type) {
	case soraTask:
		if in.host == nil {
			return nil
		}
		plan = nativeProtocol{"sora-v1", in.Action, false}
		fields = generationFields + "duration size"
	case volcengineTask:
		plan = nativeProtocol{"ark-v3", "generate", path == "/api/v3/contents/generations/tasks"}
		if forward.JSONTruthy(in.Params["draft"]) {
			plan.Action = "draft"
		} else if in.ParentID != "" {
			plan.Action = "continuation"
		}
		fields = arkFields
	case viduTask:
		plan.Version, fields = "vidu-v2", viduFields
		fallback := strings.TrimPrefix(forward.ResolveViduDynamicPath("", "", conversionInput(*in)), "/ent/v2/")
		plan.Action, plan.Native, err = supportedAction(strings.TrimPrefix(path, "/ent/v2/"), action, fallback, "text2video", "img2video", "reference2video", "start-end2video")
	case minimaxV2Task:
		plan = nativeProtocol{"minimax-v2", "generation", path == "/v2/video_generation"}
		fields = miniFields
		if in.host != nil {
			if err := planHostedMiniMax(in); err != nil {
				return err
			}
		}
	case klingV3Task:
		plan.Version, fields = "kling-v3", klingFields
		if in.host != nil {
			p := map[string]any{"resolution": "720p"}
			maps.Copy(p, in.Params)
			in.Params = p
		}
		plan.Action, plan.Native, err = supportedAction(strings.TrimPrefix(strings.TrimPrefix(path, "/v1"), "/"), action, chooseKlingAction(*in, model), "text-to-video", "image-to-video", "omni-video")
	case aliTask:
		plan = nativeProtocol{"dashscope-v1", "synthesis", path == relay.DashScopeVideo}
		if ad.(aliTask).image {
			if !relay.IsDashScopeImage(path) || !in.requireWorkflow {
				return errUnsupportedAction
			}
			action, _, _ := strings.Cut(strings.TrimPrefix(path, "/api/v1/services/aigc/"), "/")
			plan = nativeProtocol{"dashscope-image-v1", action, true}
		} else if path == relay.DashScopeImageVideo {
			plan.Action, plan.Native = "image2video", true
		}
		fields = dashFields
	case volcMediaEnhanceTask:
		plan.Version, fields = "mediakit-v1", kitFields
		plan.Action, plan.Native, err = supportedAction(strings.TrimPrefix(path, "/api/v1/tools/"), action, "enhance-video", "enhance-video", "enhance-video-fast", "enhance-video-generative", "erase-video-subtitle", "erase-video-subtitle-pro")
	default:
		return nil
	}
	if err != nil {
		return err
	}
	// A per-adapter rollback blocks new dispatches of that version. Prior
	// tasks retain their pinned route and their original result parser.
	if slices.Contains(policy.DisabledAdapters, provider+"/"+plan.Action+"/"+plan.Version) {
		return errUnsupportedAction
	}
	if !plan.Native {
		allowed := strings.Fields(fields)
		for _, obj := range []map[string]any{in.Params, in.RawBody} {
			for _, key := range slices.Sorted(maps.Keys(obj)) {
				if !slices.Contains(allowed, key) || key == "action" && strField(obj, key) == "" {
					return unsupportedField(key)
				}
			}
		}
		if err := validateConvertedContent(in.Content, allowed); err != nil {
			return err
		}
	}
	in.protocol = plan
	return nil
}

func rawNativeBody(in SubmitInput, model string) map[string]any {
	raw := maps.Clone(in.RawBody)
	if raw == nil {
		raw = map[string]any{}
	}
	// The selected route owns model and callback authority, including case
	// aliases accepted by JSON decoders. Preserve the original nested dialect.
	for k := range raw {
		if strings.EqualFold(k, "model") || k != "callback_url" && strings.EqualFold(k, "callback_url") {
			delete(raw, k)
		}
	}
	if model != "" {
		raw["model"] = model
	}
	return raw
}

func trustedDuration(seconds, milliseconds any) (float64, string) {
	s, _ := anyFloat64(seconds)
	ms := durationMS(s)
	if milliseconds != nil {
		n, ok := anyFloat64(milliseconds)
		if !ok || n <= 0 || n >= float64(math.MaxInt64) || math.Trunc(n) != n || seconds != nil && ms != int64(n) {
			return 0, ""
		}
		ms = int64(n)
	}
	if ms <= 0 {
		return 0, ""
	}
	return float64(ms) / 1000, "provider"
}

func (r *QueryResult) unknown(raw string) {
	// Preserve a stable classification without retaining vendor text. Legacy
	// polling still treats an unfamiliar state as nonterminal.
	r.Status = StatusRunning
	r.UnknownStatusHash = digest(strings.TrimSpace(raw))
}

func (r *QueryResult) normalized() QueryResult {
	if r.ProviderCancelled {
		r.Status = StatusCancelled
	}
	if r.UnknownStatusHash != "" {
		r.Status = ""
	}
	return *r
}
