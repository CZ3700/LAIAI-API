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
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
)

const maxCascadeS2Resubmit = 3

// cascadeTaskMeta 持久化在 tasks.request_meta_json（json:"-"），绝不直吐给非管理员客户端。
type cascadeTaskMeta struct {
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
	S2ConfigID         uint64  `json:"s2_config_id,omitempty"`
	S2Provider         string  `json:"s2_provider,omitempty"`
	S2CredentialID     uint64  `json:"s2_credential_id,omitempty"`
	S2TaskID           string  `json:"s2_task_id,omitempty"`
	S2SubmittedAt      int64   `json:"s2_submitted_at,omitempty"`
	S2ResubmitCount    int     `json:"s2_resubmit_count,omitempty"`
}

// taskRequestMeta 封装 tasks.request_meta_json 的完整内部状态（向后兼容旧平铺 KV 字段）。
type taskRequestMeta struct {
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
		InboundPath:          strings.TrimSpace(in.InboundPath),
		Cascade:              cascade,
		ClientCallbackURL:    strings.TrimSpace(clientCallbackURL),
		SafetyIdentifier:     strings.TrimSpace(effectiveSafetyID),
		SafetyIdentifierAuto: safetyAuto && strings.TrimSpace(effectiveSafetyID) != "",
	}
	if strings.Contains(strings.ToLower(in.InboundPath), "/ent/v2/") {
		meta.ViduType = forward.InferViduType(in.InboundPath)
	}
	pick := func(key string) any {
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
	if d, ok := anyFloat64(pick("duration")); ok && d > 0 {
		meta.Duration = d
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
	meta.GenerateAudio = forward.JSONTruthy(pick("generate_audio"))
	meta.Watermark = forward.JSONTruthy(pick("watermark"))
	meta.ReturnLastFrame = forward.JSONTruthy(pick("return_last_frame"))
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
	if meta.ClientCallbackURL == "" {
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
	if res.Duration > 0 && meta.Duration != res.Duration {
		meta.Duration = res.Duration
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

// resolveDraftTaskPinning 处理 Seedance 2.5 draft_task_id：将平台 task_id 映射并钉回原任务渠道+配置+凭证，
// 同步改写 Params/RawBody/Content/RawBody.content 中的上游 id，并继承阶段一的 HasVideo 计费特征。
func (s *Service) resolveDraftTaskPinning(ctx context.Context, in SubmitInput) (SubmitInput, bool, error) {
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
	if draftID == "" || s.DB == nil {
		return in, false, nil
	}
	var src Task
	if err := s.DB.WithContext(ctx).
		Where("org_id = ? AND task_id = ?", in.OrgID, draftID).
		First(&src).Error; err != nil || src.UpstreamTaskID == "" {
		if strings.HasPrefix(draftID, "tsk_") || strings.HasPrefix(draftID, "task_") {
			return in, false, &UpstreamRejectedError{
				StatusCode: 400,
				Message:    "referenced draft task not found",
			}
		}
		return in, false, nil
	}
	var srcFeat struct {
		HasVideo bool `json:"has_video"`
	}
	if strings.TrimSpace(src.FeaturesJSON) != "" {
		_ = json.Unmarshal([]byte(src.FeaturesJSON), &srcFeat)
	}
	out := in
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

	if err := cascadeCheckResolution(targetRes, bRule); err != nil {
		return nil, in, err
	}

	// 检查 res_limit 并处理降级策略
	ratioStr := ""
	if rat, ok := in.Params["ratio"].(string); ok {
		ratioStr = strings.ToLower(strings.TrimSpace(rat))
	}
	if limitExceeded := s.checkCascadeResLimit(ctx, fwd, targetRes, ratioStr); limitExceeded {
		fb := strings.ToLower(strings.TrimSpace(fwd.ResLimitFallback))
		if fb != "" && fb != targetRes {
			targetRes = fb
		} else {
			return nil, in, ErrConcurrencyLimit
		}
	}

	baseRes := fwd.CascadeResolveBase(targetRes)
	resMul := fwd.LookupResMul(targetRes)
	skipS2 := isDraft || hasDraftTask || !fwd.IsResEnhanceEnabled(targetRes) || strings.EqualFold(baseRes, targetRes)

	if !skipS2 && fwd.CascadeEngine == "tencent" {
		return nil, in, errors.New("Tencent MPS cascade enhancement is unavailable")
	}

	mode, s2Path, s2Model := fwd.ResolveVolcEnhanceTarget(targetRes)
	var fps int64
	if f, ok := anyFloat64(firstAnyNonNil(in.Params["fps"], in.Params["framespersecond"])); ok && f > 0 {
		fps = int64(f)
	}

	meta := &cascadeTaskMeta{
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

func (s *Service) checkCascadeResLimit(ctx context.Context, fwd *forward.ResolvedForward, targetRes, ratio string) bool {
	if s.DB == nil || fwd == nil || len(fwd.ResLimit) == 0 {
		return false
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
		return false
	}
	var active int64
	_ = s.DB.WithContext(ctx).Model(&Task{}).
		Where("forward_rule_eid = ? AND status IN ?", fwd.EID, []string{StatusQueued, StatusRunning}).
		Count(&active).Error
	return int(active) >= limit
}

func scaleTokensByMul(tokens int64, mul float64) int64 {
	if tokens <= 0 || mul <= 0 {
		return tokens
	}
	return int64(math.Round(float64(tokens) * mul))
}

func (s *Service) persistCascadeMeta(t *Task, meta *taskRequestMeta) {
	b, err := json.Marshal(meta)
	if err != nil {
		return
	}
	raw := string(b)
	_ = s.DB.Model(&Task{}).Where("id = ?", t.ID).Update("request_meta_json", raw).Error
	t.RequestMetaJSON = raw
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
			s.submitCascadeStage2(ctx, t, fwd, meta)
			return
		}
		ad, err := adaptorForTask(t.Provider, fwd)
		if err != nil {
			s.Log.Error("cascade stage1 adaptor missing", "task", t.TaskID, "provider", t.Provider)
			return
		}
		cred, client, ok := s.nativeContinuation(ctx, t, s1Channel)
		if !ok {
			s.Log.Error("cascade stage1 credential unavailable", "task", t.TaskID)
			return
		}
		upReq, err := buildTaskQueryRequest(ctx, ad, s1Channel, fwd, cred, t.UpstreamTaskID)
		if err != nil {
			return
		}
		resp, err := client.Do(upReq)
		if err != nil {
			s.Log.Warn("cascade stage1 query unreachable", "task", t.TaskID, "err", err)
			return
		}
		defer resp.Body.Close()
		res, err := ad.ParseQuery(resp)
		if err != nil {
			s.Log.Warn("cascade stage1 query parse failed", "task", t.TaskID, "err", err)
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
		case StatusSucceeded:
			if res.ResultURL == "" && res.ResultRef != "" {
				if fetcher, ok := ad.(ResultFetcher); ok {
					u, ferr := fetcher.FetchResultURL(ctx, client, s1Channel, cred, res.ResultRef)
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
			s.persistCascadeMeta(t, meta)
			s.submitCascadeStage2(ctx, t, fwd, meta)
		}
		return
	}

	if cm.Engine == "tencent" {
		s.settleFailure(t, "Tencent MPS cascade enhancement is unavailable", false)
		return
	}

	// Stage 2: 轮询超分通道
	timeoutSecs := int64(cmp.Or(cm.S2TimeoutMins, uint64(10))) * 60
	if cm.S2SubmittedAt > 0 && s.Now().Unix()-cm.S2SubmittedAt > timeoutSecs {
		if cm.S2ResubmitCount < maxCascadeS2Resubmit {
			cm.S2ResubmitCount++
			cm.Stage = 1
			cm.S2TaskID = ""
			cm.S2ChannelID, cm.S2ConfigID, cm.S2Provider = 0, 0, ""
			cm.S2CredentialID = 0
			s.persistCascadeMeta(t, meta)
			s.Log.Warn("cascade stage2 timeout, resubmitting", "task", t.TaskID, "attempt", cm.S2ResubmitCount)
			s.submitCascadeStage2(ctx, t, fwd, meta)
			return
		}
		s.settleFailure(t, "cascade stage2 super-resolution timeout", false)
		return
	}

	s2Ch := &relay.Channel{}
	if err := s.DB.First(s2Ch, cm.S2ChannelID).Error; err != nil {
		s.settleFailure(t, "cascade stage2 channel missing", false)
		return
	}
	if cm.S2ConfigID != 0 {
		relay.HydrateChannelConfig(s.DB.WithContext(ctx), s2Ch, cm.S2ConfigID)
	}
	stage := &Task{TaskID: t.TaskID, OrgID: t.OrgID, APIKeyID: t.APIKeyID, ChannelID: cm.S2ChannelID, ChannelConfigID: cm.S2ConfigID, CredentialID: cm.S2CredentialID, Provider: cmp.Or(cm.S2Provider, "volcengine_media_enhance"), Model: cmp.Or(cm.S2Model, "vve-sd")}
	s2Cred, client, ok := s.nativeContinuation(ctx, stage, s2Ch)
	if !ok {
		s.Log.Warn("cascade stage2 credential unavailable", "task", t.TaskID)
		return
	}
	s2Fwd := buildCascadeS2Forward(cm)
	ad := volcMediaEnhanceTask{}
	upReq, err := buildTaskQueryRequest(ctx, ad, s2Ch, s2Fwd, s2Cred, cm.S2TaskID)
	if err != nil {
		return
	}
	resp, err := client.Do(upReq)
	if err != nil {
		s.Log.Warn("cascade stage2 query unreachable", "task", t.TaskID, "err", err)
		return
	}
	defer resp.Body.Close()
	s2Res, err := ad.ParseQuery(resp)
	if err != nil {
		s.Log.Warn("cascade stage2 query parse failed", "task", t.TaskID, "err", err)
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
	case StatusFailed:
		s.settleFailure(t, "cascade stage2 failed: "+s2Res.FailReason, true)
	}
}

func (s *Service) submitCascadeStage2(
	ctx context.Context,
	t *Task,
	fwd *forward.ResolvedForward,
	meta *taskRequestMeta,
) {
	cm := meta.Cascade
	if cm == nil || cm.S1VideoURL == "" {
		return
	}
	if cm.Engine == "tencent" {
		s.settleFailure(t, "Tencent MPS cascade enhancement is unavailable", false)
		return
	}

	s2Model := cmp.Or(cm.S2Model, "vve-sd")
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
	cred, err := s.Keyring.Decrypt(credEnc)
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
	client := s.credentialClient(s2Ch, t.OrgID, credID, s2Model, credEnc)
	resp, err := client.Do(upReq)
	if err != nil {
		s.Log.Warn("cascade stage2 submit unreachable, will retry", "task", t.TaskID, "err", err)
		return
	}
	defer resp.Body.Close()
	s2TaskID, err := ad.ParseSubmit(resp)
	if err != nil {
		var rej *UpstreamRejectedError
		if errors.As(err, &rej) {
			s.settleFailure(t, "cascade stage2 rejected: "+rej.Message, true)
			return
		}
		s.Log.Warn("cascade stage2 submit failed, will retry", "task", t.TaskID, "err", err)
		return
	}
	cm.Stage = 2
	cm.S2ChannelID = s2Ch.ID
	cm.S2ConfigID, cm.S2Provider = s2Ch.SelectedConfigID, s2Ch.Provider
	cm.S2CredentialID = credID
	cm.S2TaskID = s2TaskID
	cm.S2SubmittedAt = s.Now().Unix()
	s.persistCascadeMeta(t, meta)
	_ = fwd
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

// Retain the unscoped helper for unmigrated platform-only consumers.
// A managed account requires a task identity and a model-scoped check.
func (s *Service) resolveChannelCredential(ch *relay.Channel, credID uint64) (string, bool) {
	ctx := context.Background()
	if ch == nil || s.Keyring == nil || ch.OwnerOrgID != 0 || !relay.NewCredentialManager(s.DB, nil).AllowsUnmanagedAccess(ctx, ch.ID, ch.SelectedConfigID) {
		return "", false
	}
	id, enc, ok := s.credentialForContinuation(ctx, ch, 0, credID, "")
	if !ok || s.validateDispatchCredential(ctx, ch, 0, id, "", enc) != nil {
		return "", false
	}
	plain, err := s.Keyring.Decrypt(enc)
	return plain, err == nil && plain != ""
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
		meta.Cascade.S2ChannelID, meta.Cascade.S2ConfigID, meta.Cascade.S2Provider = 0, 0, ""
		meta.Cascade.S2CredentialID = 0
		meta.Cascade.S2TaskID = ""
	}
	if lastFrameURL != "" {
		meta.LastFrameURL = lastFrameURL
	}
	if b, err := json.Marshal(meta); err == nil {
		_ = s.DB.Model(&Task{}).Where("id = ?", t.ID).Update("request_meta_json", string(b)).Error
		t.RequestMetaJSON = string(b)
	}
	s.settleSuccess(t, QueryResult{
		Status:           StatusSucceeded,
		ResultURL:        finalVideoURL,
		LastFrameURL:     lastFrameURL,
		CompletionTokens: scaledTokens,
	})
}
