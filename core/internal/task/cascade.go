package task

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

const maxCascadeS2Resubmit = 3

// cascadeTaskMeta 持久化在 tasks.request_meta_json（json:"-"），绝不直吐给非管理员客户端。
type cascadeTaskMeta struct {
	Version            int     `json:"version,omitempty"`
	Ratio              string  `json:"ratio,omitempty"`
	ShortEdgePX        int     `json:"short_edge_px,omitempty"`
	MaxConcurrent      int     `json:"max_concurrent,omitempty"`
	S2ConfigID         uint64  `json:"s2_config_id,omitempty"`
	S2Provider         string  `json:"s2_provider,omitempty"`
	S2DispatchID       string  `json:"s2_dispatch_id,omitempty"`
	S2CancelPending    bool    `json:"s2_cancel_pending,omitempty"`
	S2Declined         bool    `json:"s2_declined,omitempty"`
	S2RouteEnc         string  `json:"s2_route_enc,omitempty"`
	S2CallbackBaseEnc  string  `json:"s2_callback_base_enc,omitempty"`
	Stage              int     `json:"stage"` // 1 = 一阶段生成底稿，2 = 二阶段超分增强
	Engine             string  `json:"engine"`
	TargetResolution   string  `json:"target_resolution"`
	BaseResolution     string  `json:"base_resolution"`
	ResMul             float64 `json:"res_mul"`
	SkipS2             bool    `json:"skip_s2,omitempty"`
	EnhanceMode        string  `json:"enhance_mode,omitempty"`
	EnhanceScene       string  `json:"enhance_scene,omitempty"`
	S2Model            string  `json:"s2_model,omitempty"`
	S2UpstreamPath     string  `json:"s2_upstream_path,omitempty"`
	S2TimeoutMins      uint64  `json:"s2_timeout_mins,omitempty"`
	FPS                int64   `json:"fps,omitempty"`
	S1VideoURL         string  `json:"s1_video_url,omitempty"`
	S1LastFrameURL     string  `json:"s1_last_frame_url,omitempty"`
	S1CompletionTokens int64   `json:"s1_completion_tokens,omitempty"`
	S2ChannelID        uint64  `json:"s2_channel_id,omitempty"`
	S2CredentialID     uint64  `json:"s2_credential_id,omitempty"`
	S2TaskID           string  `json:"s2_task_id,omitempty"`
	S2SubmittedAt      int64   `json:"s2_submitted_at,omitempty"`
	S2ResubmitCount    int     `json:"s2_resubmit_count,omitempty"`
}

// taskRequestMeta 封装 tasks.request_meta_json 的完整内部状态（向后兼容旧平铺 KV 字段）。
type taskRequestMeta struct {
	Host                  *hostProjection  `json:"media_host,omitempty"`
	VendorCostTicks       int64            `json:"vendor_cost_ticks,omitempty"`
	BillingVersion        int              `json:"billing_snapshot_version,omitempty"`
	CreatedWithKey        bool             `json:"created_with_key,omitempty"`
	RequestHash           string           `json:"request_hash,omitempty"`
	AccountScope          string           `json:"account_scope,omitempty"`
	LegacyRouteEnc        string           `json:"legacy_route_enc,omitempty"`
	RejectedSubmissionID  *string          `json:"rejected_submission_id,omitempty"`
	ConflictHash          string           `json:"conflict_hash,omitempty"`
	DurationSource        string           `json:"duration_source,omitempty"`
	DashScopeNative       bool             `json:"dashscope_native,omitempty"`
	AdapterVersion        string           `json:"adapter_version,omitempty"`
	ProtocolAction        string           `json:"protocol_action,omitempty"`
	ExpectedOutputs       int              `json:"expected_outputs,omitempty"`
	Duration              float64          `json:"duration,omitempty"`
	Resolution            string           `json:"resolution,omitempty"`
	Ratio                 string           `json:"ratio,omitempty"`
	Size                  string           `json:"size,omitempty"`
	FPS                   float64          `json:"fps,omitempty"`
	GenerateAudio         bool             `json:"generate_audio,omitempty"`
	Watermark             bool             `json:"watermark,omitempty"`
	ServiceTier           string           `json:"service_tier,omitempty"`
	Draft                 bool             `json:"draft,omitempty"`
	OutputFormat          string           `json:"output_format,omitempty"`
	ExecutionExpiresAfter int64            `json:"execution_expires_after,omitempty"`
	SafetyIdentifier      string           `json:"safety_identifier,omitempty"`
	SafetyIdentifierAuto  bool             `json:"safety_identifier_auto,omitempty"`
	OmniReferenceTaskType string           `json:"omni_reference_task_type,omitempty"`
	Seed                  *int64           `json:"seed,omitempty"`
	CameraFixed           *bool            `json:"camera_fixed,omitempty"`
	ReturnLastFrame       bool             `json:"return_last_frame,omitempty"`
	ClientCallbackURL     string           `json:"client_callback_url,omitempty"`
	CancelPending         bool             `json:"cancel_pending,omitempty"`
	AwaitingCallbackBind  bool             `json:"awaiting_callback_bind,omitempty"`
	SubmitAmbiguousReason string           `json:"submit_ambiguous_reason,omitempty"`
	CallbackBoundAt       int64            `json:"callback_bound_at,omitempty"`
	LastFrameURL          string           `json:"last_frame_url,omitempty"`
	ViduType              string           `json:"vidu_type,omitempty"`
	InboundPath           string           `json:"inbound_path,omitempty"`
	Cascade               *cascadeTaskMeta `json:"cascade,omitempty"`
}

func parseTaskRequestMeta(raw string) *taskRequestMeta {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return &taskRequestMeta{}
	}
	var meta taskRequestMeta
	if err := json.Unmarshal([]byte(trimmed), &meta); err != nil {
		return &taskRequestMeta{}
	}
	return &meta
}

func encodeRequestMetaFull(in SubmitInput, cascade *cascadeTaskMeta) string {
	return encodeRequestMetaFullWithCallback(in, cascade, "", "", false)
}

func encodeRequestMetaFullWithCallback(
	in SubmitInput,
	cascade *cascadeTaskMeta,
	clientCallbackURL string,
	effectiveSafetyID string,
	safetyAuto bool,
) string {
	meta := taskRequestMeta{
		CreatedWithKey:  in.IdempotencyKey != "",
		DashScopeNative: in.dashScopeNative,
		InboundPath:     strings.TrimSpace(in.InboundPath),
		Host:            in.host,
		AdapterVersion:  in.protocol.Version, ProtocolAction: in.protocol.Action,
		Cascade:              cascade,
		ClientCallbackURL:    strings.TrimSpace(clientCallbackURL),
		SafetyIdentifier:     strings.TrimSpace(effectiveSafetyID),
		SafetyIdentifierAuto: safetyAuto && strings.TrimSpace(effectiveSafetyID) != "",
	}
	if strings.Contains(strings.ToLower(in.InboundPath), "/ent/v2/") {
		meta.ViduType = forward.InferViduType(in.InboundPath)
	} else if in.protocol.Version == "vidu-v2" {
		meta.ViduType = in.protocol.Action
	}
	pick := func(key string) any {
		for _, nested := range []string{"settings", "parameters"} {
			if obj, ok := in.RawBody[nested].(map[string]any); ok && obj[key] != nil {
				return obj[key]
			}
		}
		if in.Params != nil {
			if v, ok := in.Params[key]; ok && v != nil {
				return v
			}
		}
		if in.RawBody != nil {
			if v, ok := in.RawBody[key]; ok && v != nil {
				return v
			}
		}
		return nil
	}
	if d, ok := anyFloat64(pick("duration")); ok && durationMS(d) > 0 {
		meta.Duration = d
		if in.versioned {
			meta.DurationSource = "request"
		}
	}
	if r, ok := pick("resolution").(string); ok {
		meta.Resolution = strings.TrimSpace(r)
	}
	if rat, ok := pick("ratio").(string); ok && strings.TrimSpace(rat) != "" {
		meta.Ratio = strings.TrimSpace(rat)
	} else if ar, ok := pick("aspect_ratio").(string); ok && strings.TrimSpace(ar) != "" {
		meta.Ratio = strings.TrimSpace(ar)
	}
	if sz, ok := pick("size").(string); ok {
		meta.Size = strings.TrimSpace(sz)
	}
	if fps, ok := anyFloat64(firstAnyNonNil(pick("fps"), pick("framespersecond"))); ok && fps > 0 {
		meta.FPS = fps
	}
	meta.GenerateAudio = forward.JSONTruthy(firstAnyNonNil(pick("generate_audio"), pick("audio"))) || pick("audio") == "native"
	meta.Watermark = forward.JSONTruthy(pick("watermark"))
	meta.ReturnLastFrame = forward.JSONTruthy(pick("return_last_frame"))
	if n, ok := anyFloat64(firstAnyNonNil(pick("n"), pick("sampleCount"), pick("num_videos"))); ok && n > 1 && n <= 256 {
		// A DashScope image batch can include filtered items. n is a maximum.
		if in.protocol.Version != "dashscope-image-v1" {
			meta.ExpectedOutputs = int(n)
		}
	}
	if st, ok := pick("service_tier").(string); ok {
		meta.ServiceTier = strings.TrimSpace(st)
	}
	meta.Draft = forward.JSONTruthy(pick("draft"))
	if of, ok := pick("output_format").(string); ok {
		meta.OutputFormat = strings.TrimSpace(of)
	}
	if exp, ok := anyFloat64(pick("execution_expires_after")); ok && exp > 0 {
		meta.ExecutionExpiresAfter = int64(exp)
	}
	if meta.SafetyIdentifier == "" {
		if sid, ok := pick("safety_identifier").(string); ok {
			meta.SafetyIdentifier = strings.TrimSpace(sid)
		}
	}
	if ot, ok := pick("omni_reference_task_type").(string); ok {
		meta.OmniReferenceTaskType = strings.TrimSpace(ot)
	}
	if seedF, ok := anyFloat64(pick("seed")); ok {
		seedV := int64(seedF)
		meta.Seed = &seedV
	}
	if cf, ok := pick("camera_fixed").(bool); ok {
		meta.CameraFixed = &cf
	}
	if meta.ClientCallbackURL == "" && !in.versioned {
		meta.ClientCallbackURL = ExtractClientCallbackURL(in.RawBody)
		if meta.ClientCallbackURL == "" {
			meta.ClientCallbackURL = ExtractClientCallbackURL(in.Params)
		}
	}
	if cascade != nil && cascade.TargetResolution != "" {
		meta.Resolution = cascade.TargetResolution
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func mergeQueryResultMeta(raw string, res QueryResult) string {
	meta := parseTaskRequestMeta(raw)
	changed := false
	if res.VendorCostTicks > 0 && meta.VendorCostTicks != res.VendorCostTicks {
		meta.VendorCostTicks = res.VendorCostTicks
		changed = true
	}
	if s := strings.TrimSpace(res.LastFrameURL); s != "" && meta.LastFrameURL != s {
		meta.LastFrameURL = s
		changed = true
	}
	if s := strings.TrimSpace(res.Resolution); s != "" && meta.Resolution != s {
		meta.Resolution = s
		changed = true
	}
	if s := strings.TrimSpace(res.Ratio); s != "" && meta.Ratio != s {
		meta.Ratio = s
		changed = true
	}
	if ms := durationMS(res.Duration); ms > 0 && (meta.Duration != res.Duration || meta.DurationSource != res.DurationSource) {
		meta.Duration = float64(ms) / 1000
		meta.DurationSource = firstNonEmptyStr(res.DurationSource, "provider")
		changed = true
	}
	if res.FramesPerSecond > 0 && meta.FPS != res.FramesPerSecond {
		meta.FPS = res.FramesPerSecond
		changed = true
	}
	if res.Seed != nil && (meta.Seed == nil || *meta.Seed != *res.Seed) {
		v := *res.Seed
		meta.Seed = &v
		changed = true
	}
	if s := strings.TrimSpace(res.OutputFormat); s != "" && meta.OutputFormat != s {
		meta.OutputFormat = s
		changed = true
	}
	if s := strings.TrimSpace(res.ServiceTier); s != "" && meta.ServiceTier != s {
		meta.ServiceTier = s
		changed = true
	}
	// Preserve existing bound safety_identifier; only backfill when absent.
	if s := strings.TrimSpace(res.SafetyIdentifier); s != "" && meta.SafetyIdentifier == "" {
		meta.SafetyIdentifier = s
		changed = true
	}
	if !changed {
		return raw
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return raw
	}
	return string(b)
}

func updateRequestMetaLastFrame(raw, lastFrameURL string) string {
	if strings.TrimSpace(lastFrameURL) == "" {
		return raw
	}
	meta := parseTaskRequestMeta(raw)
	meta.LastFrameURL = strings.TrimSpace(lastFrameURL)
	b, err := json.Marshal(meta)
	if err != nil {
		return raw
	}
	return string(b)
}

func firstAnyNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func findDraftTaskIDInContent(content []any) string {
	for _, raw := range content {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if ty, _ := m["type"].(string); ty == "draft_task" {
			if dt, ok := m["draft_task"].(map[string]any); ok {
				if idStr, ok := dt["id"].(string); ok && strings.TrimSpace(idStr) != "" {
					return strings.TrimSpace(idStr)
				}
			}
		}
	}
	return ""
}

func rewriteDraftTaskIDInContent(content []any, upstreamID string) []any {
	newContent := make([]any, len(content))
	for i, item := range content {
		m, ok := item.(map[string]any)
		if !ok {
			newContent[i] = item
			continue
		}
		if ty, _ := m["type"].(string); ty == "draft_task" {
			cm := maps.Clone(m)
			if dt, ok := cm["draft_task"].(map[string]any); ok {
				dtCopy := maps.Clone(dt)
				dtCopy["id"] = upstreamID
				cm["draft_task"] = dtCopy
			}
			newContent[i] = cm
		} else {
			newContent[i] = m
		}
	}
	return newContent
}

func draftParentID(in SubmitInput) string {
	draftID, _ := in.Params["draft_task_id"].(string)
	draftID = strings.TrimSpace(draftID)
	if draftID == "" && in.RawBody != nil {
		if rawID, ok := in.RawBody["draft_task_id"].(string); ok {
			draftID = strings.TrimSpace(rawID)
		}
	}
	if draftID == "" {
		draftID = findDraftTaskIDInContent(in.Content)
	}
	if draftID == "" && in.RawBody != nil {
		if rawContent, ok := in.RawBody["content"].([]any); ok {
			draftID = findDraftTaskIDInContent(rawContent)
		}
	}
	return draftID
}

// Resolve a caller-visible draft and pin its original account and route.
func (s *Service) resolveDraftTaskPinning(ctx context.Context, in SubmitInput) (SubmitInput, bool, error) {
	draftID := draftParentID(in)
	if draftID == "" || s.DB == nil {
		return in, false, nil
	}
	src, err := s.getForKey(ctx, &identity.APIKey{ID: in.APIKeyID, OrgID: in.OrgID, ModelLimits: in.modelLimits}, draftID, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Legacy malformed IDs are invalid parameters. A syntactically valid
		// platform reference is always hidden outside its granted scope.
		if !in.versioned && !strings.HasPrefix(draftID, "tsk_") {
			return in, false, &UpstreamRejectedError{400, "invalid draft_task_id"}
		}
		return in, false, gorm.ErrRecordNotFound
	}
	if in.versioned || src != nil && src.WorkflowVersion == 2 {
		if err != nil {
			return in, false, errUnavailable
		}
		if src.Status != StatusSucceeded {
			return in, false, errParentPending
		}
		if src.UpstreamTaskID == "" || !parseTaskRequestMeta(src.RequestMetaJSON).Draft {
			return in, false, &UpstreamRejectedError{400, "draft_task_id must refer to a successful draft"}
		}
		if src.WorkflowVersion == 2 {
			if _, _, _, _, err := s.continuationChannel(ctx, src); err != nil {
				return in, false, errPinnedCredential
			}
		}
	}
	if err != nil || src.UpstreamTaskID == "" {
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return in, false, errUnavailable
		}
		return in, false, &UpstreamRejectedError{StatusCode: 400, Message: "referenced draft task not found"}
	}
	var srcFeat struct {
		HasVideo bool `json:"has_video"`
	}
	if strings.TrimSpace(src.FeaturesJSON) != "" {
		_ = json.Unmarshal([]byte(src.FeaturesJSON), &srcFeat)
	}
	out := in
	out.parent = src
	out.PinChannelID = src.ChannelID
	out.PinChannelConfigID = src.ChannelConfigID
	out.PinCredentialID = src.CredentialID
	if out.Params != nil {
		cp := maps.Clone(out.Params)
		if _, exists := cp["draft_task_id"]; exists {
			cp["draft_task_id"] = src.UpstreamTaskID
		}
		out.Params = cp
	}
	if out.RawBody != nil {
		cp := maps.Clone(out.RawBody)
		if _, exists := cp["draft_task_id"]; exists {
			cp["draft_task_id"] = src.UpstreamTaskID
		}
		if rawContent, ok := cp["content"].([]any); ok && len(rawContent) > 0 {
			cp["content"] = rewriteDraftTaskIDInContent(rawContent, src.UpstreamTaskID)
		}
		out.RawBody = cp
	}
	if len(out.Content) > 0 {
		out.Content = rewriteDraftTaskIDInContent(out.Content, src.UpstreamTaskID)
	}
	return out, srcFeat.HasVideo, nil
}

type cascadePrepareResult struct {
	TargetResolution string
	ResMul           float64
	Meta             *cascadeTaskMeta
}

func (s *Service) prepareCascadeSubmit(
	ctx context.Context,
	fwd *forward.ResolvedForward,
	bRule *pricing.BillingRule,
	in SubmitInput,
) (*cascadePrepareResult, SubmitInput, error) {
	isDraft := forward.JSONTruthy(in.Params["draft"])
	hasDraftTask := findDraftTaskIDInContent(in.Content) != ""
	if !hasDraftTask {
		if did, ok := in.Params["draft_task_id"].(string); ok && strings.TrimSpace(did) != "" {
			hasDraftTask = true
		}
	}
	if !hasDraftTask && in.RawBody != nil {
		if did, ok := in.RawBody["draft_task_id"].(string); ok && strings.TrimSpace(did) != "" {
			hasDraftTask = true
		} else if rawContent, ok := in.RawBody["content"].([]any); ok {
			hasDraftTask = findDraftTaskIDInContent(rawContent) != ""
		}
	}
	targetRes := ""
	if r, ok := in.Params["resolution"].(string); ok {
		targetRes = strings.ToLower(strings.TrimSpace(r))
	}
	if targetRes == "" {
		if isDraft {
			targetRes = "480p"
		} else {
			targetRes = "720p"
		}
	}

	if forward.ResolutionPixels(targetRes) == 0 {
		return nil, in, &UpstreamRejectedError{400, "invalid target resolution"}
	}
	if fwd.CascadeVersion == 2 && !in.versioned {
		return nil, in, errUnavailable
	}
	if err := cascadeCheckResolution(targetRes, bRule); err != nil {
		return nil, in, err
	}

	// 检查 res_limit 并处理降级策略
	ratioStr := ""
	if rat, ok := in.Params["ratio"].(string); ok {
		ratioStr = strings.ToLower(strings.TrimSpace(rat))
	}
	if fwd.CascadeVersion == 2 {
		if raw := in.Params["ratio"]; raw != nil {
			if _, ok := raw.(string); !ok {
				return nil, in, unsupportedField("ratio")
			}
		}
		if ratioStr != "" && ratioStr != "adaptive" && ratioStr != "auto" {
			ratioStr = forward.CascadeRatio(ratioStr)
			if ratioStr == "" {
				return nil, in, unsupportedField("ratio")
			}
		}
	}
	selected := fwd.CascadeFor(targetRes, ratioStr)
	fwd = &selected
	limitExceeded, err := s.checkCascadeResLimit(ctx, fwd, targetRes, ratioStr)
	if err != nil {
		return nil, in, err
	}
	if limitExceeded {
		fb := strings.ToLower(strings.TrimSpace(fwd.ResLimitFallback))
		if forward.ResolutionPixels(fb) > 0 && fb != targetRes && cascadeCheckResolution(fb, bRule) == nil {
			targetRes = fb
		} else {
			return nil, in, ErrConcurrencyLimit
		}
	}

	baseRes := fwd.CascadeResolveBase(targetRes)
	resMul := fwd.LookupResMul(targetRes)
	skipS2 := isDraft || hasDraftTask || !fwd.IsResEnhanceEnabled(targetRes) || strings.EqualFold(baseRes, targetRes)

	if skipS2 && in.versioned {
		baseRes = targetRes
	}
	if forward.ResolutionPixels(baseRes) == 0 {
		return nil, in, errUnavailable
	}
	if !skipS2 && fwd.CascadeEngine == "tencent" {
		return nil, in, errors.New("Tencent MPS cascade enhancement is unavailable")
	}

	mode, s2Path, s2Model := fwd.ResolveVolcEnhanceTarget(targetRes)
	var fps int64
	rawFPS := firstAnyNonNil(in.Params["fps"], in.Params["framespersecond"])
	f, ok := anyFloat64(rawFPS)
	if !skipS2 && fwd.CascadeVersion == 2 && rawFPS != nil && (!ok || f <= 0 || f != math.Trunc(f) || f > math.MaxInt32) {
		return nil, in, unsupportedField("fps")
	}
	if ok && f > 0 {
		fps = int64(f)
	}

	meta := &cascadeTaskMeta{
		Version: fwd.CascadeVersion, Ratio: ratioStr, ShortEdgePX: cmp.Or(fwd.ResShortEdgePX[targetRes], forward.ResolutionPixels(targetRes)), MaxConcurrent: fwd.ResConcurrency[targetRes],
		Stage:            1,
		Engine:           cmp.Or(fwd.CascadeEngine, "volc"),
		TargetResolution: targetRes,
		BaseResolution:   baseRes,
		ResMul:           resMul,
		SkipS2:           skipS2,
		EnhanceMode:      mode,
		EnhanceScene:     cmp.Or(fwd.ResScene, "aigc"),
		S2Model:          s2Model,
		S2UpstreamPath:   s2Path,
		S2TimeoutMins:    cmp.Or(fwd.S2TimeoutMins, uint64(10)),
		FPS:              fps,
	}

	stage1In := in
	stage1In.Params = maps.Clone(in.Params)
	if stage1In.Params == nil {
		stage1In.Params = map[string]any{}
	}
	stage1In.Params["resolution"] = baseRes
	if stage1In.RawBody != nil {
		stage1In.RawBody = maps.Clone(stage1In.RawBody)
		stage1In.RawBody["resolution"] = baseRes
	}
	return &cascadePrepareResult{
		TargetResolution: targetRes,
		ResMul:           resMul,
		Meta:             meta,
	}, stage1In, nil
}

func cascadeCheckResolution(targetRes string, bRule *pricing.BillingRule) error {
	if bRule == nil || strings.TrimSpace(bRule.ExtendedConfig) == "" || bRule.ExtendedConfig == "{}" {
		return nil
	}
	var ext struct {
		ResolutionRates map[string]any `json:"resolution_rates"`
	}
	if err := json.Unmarshal([]byte(bRule.ExtendedConfig), &ext); err != nil || len(ext.ResolutionRates) == 0 {
		return nil
	}
	for k := range ext.ResolutionRates {
		if strings.EqualFold(k, targetRes) {
			return nil
		}
	}
	return &UpstreamRejectedError{
		StatusCode: 400,
		Message:    fmt.Sprintf("unsupported resolution %q for billing rule", targetRes),
	}
}

func (s *Service) checkCascadeResLimit(ctx context.Context, fwd *forward.ResolvedForward, targetRes, ratio string) (bool, error) {
	if s.DB == nil || fwd == nil || fwd.CascadeVersion == 2 || len(fwd.ResLimit) == 0 {
		return false, nil
	}
	limit := 0
	if ratio != "" {
		if v, ok := fwd.ResLimit[targetRes+"@"+ratio]; ok {
			limit = v
		}
	}
	if limit == 0 {
		if v, ok := fwd.ResLimit[targetRes]; ok {
			limit = v
		}
	}
	if limit <= 0 {
		return false, nil
	}
	var active int64
	if err := s.DB.WithContext(ctx).Model(&Task{}).
		Where("forward_rule_eid = ? AND status IN ?", fwd.EID, []string{StatusQueued, StatusRunning}).
		Count(&active).Error; err != nil {
		return false, errUnavailable
	}
	return int(active) >= limit, nil
}

func scaleTokensByMul(tokens int64, mul float64) int64 {
	if tokens <= 0 || mul <= 0 {
		return tokens
	}
	return int64(math.Round(float64(tokens) * mul))
}

func (s *Service) pollCascadeTask(
	ctx context.Context,
	t *Task,
	s1Channel *relay.Channel,
	fwd *forward.ResolvedForward,
	meta *taskRequestMeta,
) {
	cm := meta.Cascade
	if cm == nil {
		return
	}
	if cm.Stage <= 1 {
		if cm.S1VideoURL != "" {
			if cm.S2CancelPending {
				s.settleCancel(t, "cancelled before enhancement")
				return
			}
			s.submitCascadeStage2(ctx, t, meta)
			return
		}
		if !taskTargetMatches(t, s1Channel) || !s.acceptsNativeTask(ctx, t.OrgID, t.APIKeyID, t.TaskID) {
			return
		}
		ad, err := adaptorForTask(t.Provider, fwd)
		if err != nil {
			s.Log.Error("cascade stage1 adaptor missing", "task", t.TaskID, "provider", t.Provider)
			return
		}
		res, err := s.queryLegacy(ctx, t, ad, s1Channel, fwd, t.CredentialID, t.Model, t.UpstreamTaskID)
		if err != nil {
			s.Log.Warn("cascade stage1 query parse failed", "task", t.TaskID)
			return
		}
		switch res.Status {
		case StatusRunning:
			if t.Status == StatusQueued {
				now := s.Now()
				s.DB.Model(&Task{}).Where("id = ? AND status = ?", t.ID, StatusQueued).
					Updates(map[string]any{"status": StatusRunning, "started_at": now})
			}
		case StatusFailed:
			s.settleFailure(t, res.FailReason, true)
		case StatusCancelled:
			s.settleCancel(t, "cancelled upstream")
		case StatusSucceeded:
			if cm.S2CancelPending {
				s.settleCancel(t, "cancelled before enhancement")
				return
			}
			if res.ResultURL == "" && res.ResultRef != "" {
				if fetcher, ok := ad.(ResultFetcher); ok {
					u, ferr := s.fetchArtifactURL(ctx, t, s1Channel, fetcher, res.ResultRef)
					if ferr != nil || u == "" {
						s.Log.Warn("cascade stage1 fetch result not ready", "task", t.TaskID)
						return
					}
					res.ResultURL = u
				}
			}
			if res.ResultURL == "" {
				s.Log.Warn("cascade stage1 empty result_url, retrying", "task", t.TaskID)
				return
			}
			baseTokens := res.CompletionTokens
			if baseTokens <= 0 {
				// 从估算中按 ResMul 还原未缩放底稿 token，再统一乘 ResMul 保持口径一致。
				if cm.ResMul > 0 && t.EstTokens > 0 {
					baseTokens = int64(math.Round(float64(t.EstTokens) / cm.ResMul))
				}
			}
			if cm.SkipS2 {
				scaled := scaleTokensByMul(baseTokens, cm.ResMul)
				s.scrubCascadeAndSettleSuccess(t, meta, res.ResultURL, res.LastFrameURL, scaled)
				return
			}
			// 进入阶段 2：保存 S1 临时 URL（绝不写入 ResultURL 暴露给客户端），状态保持 running。
			cm.S1VideoURL = res.ResultURL
			cm.S1LastFrameURL = res.LastFrameURL
			cm.S1CompletionTokens = baseTokens
			if t.Status == StatusQueued {
				now := s.Now()
				_ = s.DB.Model(&Task{}).Where("id = ? AND status = ?", t.ID, StatusQueued).
					Updates(map[string]any{"status": StatusRunning, "started_at": now}).Error
				t.Status = StatusRunning
			}
			if err := saveLegacyTaskMeta(s.DB.WithContext(ctx), t, meta); err != nil {
				return
			}
			s.submitCascadeStage2(ctx, t, meta)
		}
		return
	}

	if cm.Engine == "tencent" {
		s.settleFailure(t, "Tencent MPS cascade enhancement is unavailable", false)
		return
	}

	if meta.ConflictHash != "" {
		s.settleFailure(t, errRemoteConflict.Error(), false)
		return
	}
	if cm.S2Declined {
		s.settleLegacyDecline(t, cm)
		return
	}
	// The per-provider timeout is not a negative acknowledgement. Keep the
	// receipt and reconcile until completion or the task-wide deadline.
	if cm.S2TaskID == "" || cm.S2DispatchID == "" {
		if err := s.bindLegacyEnhancement(ctx, t, meta, cm.S2TaskID); err != nil {
			if errors.Is(err, errRemoteConflict) {
				s.settleFailure(t, errRemoteConflict.Error(), false)
			}
			return
		}
	}

	s2Ch := &relay.Channel{}
	if err := s.DB.First(s2Ch, cm.S2ChannelID).Error; err != nil {
		s.settleFailure(t, "cascade stage2 channel missing", false)
		return
	}
	if cm.S2ConfigID != 0 {
		relay.HydrateChannelConfig(s.DB.WithContext(ctx), s2Ch, cm.S2ConfigID)
	}
	if s2Ch.Status != 1 || s2Ch.SelectedConfigID != cm.S2ConfigID || cm.S2Provider != "" && cm.S2Provider != s2Ch.Provider || !s.acceptsNativeTask(ctx, t.OrgID, t.APIKeyID, t.TaskID) {
		return
	}
	s2Res, err := s.queryLegacy(ctx, t, volcMediaEnhanceTask{}, s2Ch, buildCascadeS2Forward(cm), cm.S2CredentialID, cm.S2Model, cm.S2TaskID)
	if err != nil {
		s.Log.Warn("cascade stage2 query parse failed", "task", t.TaskID)
		return
	}
	switch s2Res.Status {
	case StatusSucceeded:
		if s2Res.ResultURL == "" {
			s.Log.Warn("cascade stage2 empty result_url, retrying", "task", t.TaskID)
			return
		}
		scaled := scaleTokensByMul(cm.S1CompletionTokens, cm.ResMul)
		s.scrubCascadeAndSettleSuccess(t, meta, s2Res.ResultURL, cm.S1LastFrameURL, scaled)
	case StatusCancelled:
		s.settleCancel(t, "enhancement cancelled upstream")
	case StatusFailed:
		s.settleFailure(t, "cascade stage2 failed: "+s2Res.FailReason, true)
	}
}

func (s *Service) submitCascadeStage2(ctx context.Context, t *Task, meta *taskRequestMeta) {
	cm := meta.Cascade
	if cm == nil || cm.Stage > 1 || cm.S2DispatchID != "" || cm.S2CancelPending || cm.S1VideoURL == "" {
		return
	}
	if cm.Engine == "tencent" {
		s.settleFailure(t, "Tencent MPS cascade enhancement is unavailable", false)
		return
	}

	if !s.acceptsNativeTask(ctx, t.OrgID, t.APIKeyID, t.TaskID) {
		return
	}
	s2Model := cmp.Or(cm.S2Model, "vve-sd")
	cm.S2Model = s2Model
	s2Ch, err := s.pickStage2Channel(s2Model)
	if err != nil {
		s.settleFailure(t, "cascade stage2 channel unavailable", false)
		return
	}
	credID, credEnc, ok := s.credentialForDispatch(ctx, s2Ch, t.OrgID, 0, s2Model)
	if !ok {
		s.settleFailure(t, "cascade stage2 channel has no credential", false)
		return
	}
	cred, err := s.openTaskCredential(s2Ch, credID, credEnc)
	if err != nil {
		s.settleFailure(t, "cascade stage2 credential decrypt failed", false)
		return
	}
	s2Fwd := buildCascadeS2Forward(cm)
	ad := volcMediaEnhanceTask{}
	params := map[string]any{
		"video_url":  cm.S1VideoURL,
		"mode":       cmp.Or(cm.EnhanceMode, "standard"),
		"scene":      cmp.Or(cm.EnhanceScene, "aigc"),
		"resolution": cm.TargetResolution,
	}
	if cm.FPS > 0 {
		params["fps"] = cm.FPS
	}
	upReq, err := buildTaskSubmitRequest(ctx, ad, s2Ch, s2Fwd, cred, SubmitInput{
		Model:   s2Model,
		Params:  params,
		RawBody: params,
	})
	if err != nil {
		s.settleFailure(t, "cascade stage2 build request failed", false)
		return
	}
	target := *t
	target.Stage, target.CredentialID = 2, credID
	slot, err := s.acquireDispatch(ctx, s2Ch, &target, cm.S2ResubmitCount, "media")
	if err != nil {
		return
	}
	defer slot.Close()
	if err := s.startLegacyEnhancement(slot.Context, t, meta, s2Ch, credID, cred); err != nil {
		return
	}
	if !s.canSend(slot.Context, s2Ch, t) || slot.credential.Validate(slot.Context, s.DB, s2Ch, t.OrgID, credID, s2Model, credEnc) != nil {
		s.rejectLegacyEnhancement(t, cm.S2DispatchID, true)
		return
	}
	slot.sent = true
	target.RequestMetaJSON = t.RequestMetaJSON
	resp, err := s.createRequest(upReq.WithContext(slot.Context), s2Ch, &target, ad, credEnc, slot.credential)
	if err != nil {
		slot.outcome(nil, err)
		if failedBeforeConnect(err) {
			s.rejectLegacyEnhancement(t, cm.S2DispatchID, true)
		}
		return
	}
	defer resp.Body.Close()
	id, _, err := parseCreateResponse(ad, resp)
	slot.outcome(resp, err)
	if err != nil {
		var rejection *UpstreamRejectedError
		switch {
		case errors.As(err, &rejection):
			s.rejectLegacyEnhancement(t, cm.S2DispatchID, false)
		case retryDeclined(resp, err):
			s.rejectLegacyEnhancement(t, cm.S2DispatchID, true)
		}
		return
	}
	if err := s.bindLegacyEnhancement(context.Background(), t, meta, id); errors.Is(err, errRemoteConflict) {
		s.settleFailure(t, errRemoteConflict.Error(), false)
	}
}

func (s *Service) pickStage2Channel(s2Model string) (*relay.Channel, error) {
	candidates := []string{s2Model}
	candidates = append(candidates, "volcengine_media_enhance", "vve-sd", "vve-ft", "vve-pf", "vve-gt")
	for _, m := range candidates {
		if m == "" {
			continue
		}
		if ch, err := relay.PickChannelForAttempt(s.DB, m, 0, nil, nil); err == nil {
			return ch, nil
		}
	}
	var fallback relay.Channel
	if err := s.DB.Where("provider = ? AND status = 1 AND owner_org_id = 0", "volcengine_media_enhance").
		Order("priority DESC, id ASC").First(&fallback).Error; err == nil {
		return &fallback, nil
	}
	return nil, relay.ErrNoChannel
}

func buildCascadeS2Forward(cm *cascadeTaskMeta) *forward.ResolvedForward {
	return &forward.ResolvedForward{
		TargetType:   "volcengine_media_enhance",
		UpstreamPath: cmp.Or(cm.S2UpstreamPath, "/api/v1/tools/enhance-video"),
		PollPath:     "/api/v1/tasks/${task_id}",
		AuthType:     forward.AuthBearer,
	}
}

func (s *Service) resolveChannelCredential(ctx context.Context, ch *relay.Channel, orgID, credID uint64, model string) (string, bool) {
	if ch == nil || s.Keyring == nil {
		return "", false
	}
	selected, enc, ok := s.credentialForContinuation(ctx, ch, orgID, credID, model)
	if !ok || credID != 0 && selected != credID || s.validateDispatchCredential(ctx, ch, orgID, selected, model, enc) != nil {
		return "", false
	}
	key, err := s.openTaskCredential(ch, selected, enc)
	return key, err == nil
}

func (s *Service) scrubCascadeAndSettleSuccess(
	t *Task,
	meta *taskRequestMeta,
	finalVideoURL string,
	lastFrameURL string,
	scaledTokens int64,
) {
	// 终态落库前清空内部 S1 临时链接与 S2 渠道信息，只保留对外安全字段（target_resolution/res_mul/last_frame_url）。
	if meta.Cascade != nil {
		meta.Cascade.S1VideoURL = ""
		meta.Cascade.S1LastFrameURL = ""
		meta.Cascade.clearEnhancer()
	}
	if lastFrameURL != "" {
		meta.LastFrameURL = lastFrameURL
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return
	}
	s.settleSuccessWithMeta(t, string(b), QueryResult{
		Status:           StatusSucceeded,
		ResultURL:        finalVideoURL,
		LastFrameURL:     lastFrameURL,
		CompletionTokens: scaledTokens,
	})
}
