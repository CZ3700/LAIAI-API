package task

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
)

var taskCSTZone = time.FixedZone("CST", 8*3600)

func isMissingRuleTable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") ||
		strings.Contains(msg, "doesn't exist") ||
		strings.Contains(msg, "does not exist")
}

func (s *Service) resolveTaskBillingRule(ctx context.Context, model string) (*pricing.ModelRuleBinding, *pricing.BillingRule) {
	b, rule, err := pricing.ResolveModelRuleContext(ctx, s.DB, model)
	if err != nil {
		if !isMissingRuleTable(err) && s.Log != nil {
			s.Log.Warn("task billing rule lookup failed, falling back to model_prices", "model", model)
		}
		return nil, nil
	}
	return b, rule
}

func (s *Service) resolveTaskBillingRuleForChannel(ctx context.Context, ch *relay.Channel, model string) (*pricing.ModelRuleBinding, *pricing.BillingRule) {
	if b, rule, pinned := ch.RouteBilling(model); pinned {
		return b, rule
	}
	b, baseRule := s.resolveTaskBillingRule(ctx, model)
	if ch != nil {
		if overID := ch.ModelBillingRuleID(model); overID > 0 {
			overRule, err := pricing.ResolveBillingRuleByIDContext(ctx, s.DB, overID)
			if err != nil {
				if !isMissingRuleTable(err) && s.Log != nil {
					s.Log.Warn("task channel billing rule lookup failed", "channel", ch.ID, "model", model, "rule_id", overID)
				}
			} else if overRule != nil {
				return b, overRule
			}
		}
	}
	return b, baseRule
}

func (s *Service) resolveTaskForward(ctx context.Context, model, reqPath string) *forward.ResolvedForward {
	if s.Forward == nil || model == "" {
		return nil
	}
	fwd, err := s.Forward.ResolveForModel(ctx, s.DB, model, "视频", reqPath)
	if err != nil && !isMissingRuleTable(err) && s.Log != nil {
		s.Log.Warn("task forward rule resolve failed", "model", model)
	}
	return fwd
}

func (s *Service) resolveTaskForwardForChannel(ctx context.Context, ch *relay.Channel, model, path string) (*forward.ResolvedForward, error) {
	var rule *forward.ResolvedForward
	var err error
	category := "视频"
	if relay.VendorFamily(ctx) == "alibaba" && relay.IsDashScopeImage(path) {
		category = "图片"
		if path == relay.DashScopeMultimodal {
			path = relay.DashScopeImage
		}
	}
	if rl, ok := s.routeAuthority(); ok {
		rule, err = rl.ResolveChannelRule(ctx, ch, model, category, path)
	} else if s.Forward != nil && model != "" {
		var cmID, chID uint64
		if ch != nil {
			cmID = ch.ModelForwardRuleID(model)
			chID = ch.DefaultForwardRuleID
		}
		rule, err = s.Forward.ResolveForChannelModel(ctx, s.DB, cmID, chID, model, category, path)
	}
	// Absent rules may use a legacy adapter. An explicit disabled or mismatched
	// route must never silently dispatch via the inferred fallback.
	if err != nil && !isMissingRuleTable(err) {
		return nil, errUnavailable
	}
	if relay.VendorFamily(ctx) == "alibaba" {
		// Persist the selected operation in the existing encrypted route.
		// A different worker must choose the same parser after rollback.
		if rule == nil && category == "图片" {
			rule = &forward.ResolvedForward{TargetType: "dashscope_image", UpstreamPath: path, AuthType: forward.AuthBearer}
		}
		if rule == nil && ch != nil && relay.DashScopeBaseURL(ch.BaseURL) != ch.BaseURL {
			rule = &forward.ResolvedForward{TargetType: "dashscope", UpstreamPath: path, AuthType: forward.AuthBearer}
		}
		if !relay.AllowsDashScopeRoute(path, rule) {
			return nil, relay.ErrNoChannel
		}
		return rule, nil
	}
	if rule == nil && ch != nil {
		rule = forward.InferVideoForwardFromBaseURL(ch.BaseURL)
	}
	return rule, nil
}

func (s *Service) taskPrice(ctx context.Context, model string) (*relay.ModelPrice, error) {
	if rl, ok := s.routeAuthority(); ok {
		return rl.RoutePrice(ctx, model)
	}
	return relay.GetPrice(s.DB, model)
}

func resolveTaskUpstreamModel(ch *relay.Channel, binding *pricing.ModelRuleBinding, model string) string {
	if up, matched := ch.MatchUpstreamModel(model); matched {
		return up
	}
	if binding != nil && strings.TrimSpace(binding.ModelAlias) != "" {
		return strings.TrimSpace(binding.ModelAlias)
	}
	return model
}

func applyTaskUpstreamModel(ch *relay.Channel, binding *pricing.ModelRuleBinding, in SubmitInput) SubmitInput {
	if in.resolvedModel == "" {
		in.resolvedModel = resolveTaskUpstreamModel(ch, binding, in.Model)
	}
	return in
}

// Keep the public model available for authorization and action names. An
// already resolved wire target must never be run through mapping a second time.
func (in SubmitInput) wireModel(ch *relay.Channel) string {
	if in.resolvedModel != "" {
		return in.resolvedModel
	}
	if ch == nil {
		return in.Model
	}
	return ch.UpstreamModel(in.Model)
}

func (s *Service) resolveTaskForwardByEID(ctx context.Context, eid, model string) *forward.ResolvedForward {
	eid = strings.TrimSpace(eid)
	if eid == "" || s.DB == nil {
		return nil
	}
	// 优先走内存快照缓存，避免轮询协程每轮查库
	if s.Forward != nil {
		fwd, err := s.Forward.ResolveByEID(ctx, s.DB, eid, "/v1/videos", model)
		if err == nil {
			return fwd
		}
		if !isMissingRuleTable(err) && s.Log != nil {
			s.Log.Warn("task forward EID cache lookup failed", "eid", eid)
		}
	}
	var row forward.ForwardRule
	if err := s.DB.WithContext(ctx).Where("eid = ? AND is_active = 1", eid).First(&row).Error; err != nil {
		return nil
	}
	fwd, err := forward.ParseForwardConfig(row.ConfigJSON, "/v1/videos", "", row.EID, row.ID, row.Name, model)
	if err != nil {
		return nil
	}
	return &fwd
}

func extractTaskVideoFeatures(content []any, params map[string]any, timeMult decimal.Decimal) pricing.ExtractedFeatures {
	feat := pricing.ExtractedFeatures{TimeMultiplier: &timeMult}
	if params != nil {
		if r, ok := params["resolution"].(string); ok {
			feat.Resolution = r
		}
		if sz, ok := params["size"].(string); ok {
			feat.Size = sz
		}
		if st, ok := params["service_tier"].(string); ok {
			feat.ServiceTier = st
		}
		if snd, ok := params["sound"].(string); ok {
			feat.Sound = snd
		}
		if ga, ok := params["generate_audio"].(bool); ok {
			feat.HasAudio = ga
		}
		if d, ok := anyFloat64(params["duration"]); ok {
			if d == -1 {
				d = 10
			}
			if d > 0 {
				dd := decimal.NewFromFloat(d)
				feat.DurationSeconds = &dd
			}
		}
		if f, ok := anyFloat64(params["fps"]); ok && f > 0 {
			fd := decimal.NewFromFloat(f)
			feat.FPS = &fd
		} else if f, ok := anyFloat64(params["framespersecond"]); ok && f > 0 {
			fd := decimal.NewFromFloat(f)
			feat.FPS = &fd
		}
	}
	var imgCount int64
	for _, raw := range content {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		t := strings.ToLower(mapStringFold(m, "type"))
		switch t {
		case "video", "video_url":
			feat.HasVideo = true
		case "audio", "audio_url":
			feat.HasAudio = true
		case "image", "image_url":
			feat.HasImageRef = true
			imgCount++
		}
		if mapAnyFold(m, "image_url") != nil || mapStringFold(m, "image") != "" {
			if t != "video" && t != "video_url" {
				feat.HasImageRef = true
			}
		}
		if mapAnyFold(m, "video_url") != nil {
			feat.HasVideo = true
		}
	}
	if imgCount > 0 {
		feat.ImageRefCount = &imgCount
	}
	return feat
}

// jsonFloat accepts JSON numbers only. Numeric strings are a separate
// protocol feature and must not silently become valid billing parameters.
func jsonFloat(v any) (float64, bool) {
	if n, ok := v.(json.Number); ok {
		f, err := n.Float64()
		return f, err == nil
	}
	f, ok := v.(float64)
	return f, ok
}

func anyFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		n, err := x.Float64()
		return n, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func encodeFeaturesSnapshot(feat pricing.ExtractedFeatures) string {
	b, err := json.Marshal(feat)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// ModalityForProvider maps task provider names to invocation modality values.
func ModalityForProvider(provider string) string {
	switch provider {
	case "suno":
		return "music"
	case "midjourney":
		return "image"
	default:
		return "video"
	}
}

func encodeRequestMeta(params map[string]any) string {
	if len(params) == 0 {
		return "{}"
	}
	meta := make(map[string]any, 6)
	for _, k := range []string{"duration", "resolution", "ratio", "size", "fps", "framespersecond", "generate_audio", "watermark", "service_tier"} {
		if v, ok := params[k]; ok {
			meta[k] = v
		}
	}
	if len(meta) == 0 {
		return "{}"
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func computeTaskRuleHold(b *pricing.ModelRuleBinding, rule *pricing.BillingRule, estTokens int64, ratio decimal.Decimal, feat pricing.ExtractedFeatures) decimal.Decimal {
	disc := ratio.Mul(b.EffectiveDiscount())
	cost, _ := pricing.ComputeCost(rule, pricing.UsageTokens{
		Prompt:     estTokens,
		Completion: estTokens,
	}, disc, feat)
	if b != nil && b.PreDeduction.IsPositive() {
		pre := b.PreDeduction.Mul(ratio).Round(6)
		if pre.GreaterThan(cost) {
			cost = pre
		}
	}
	return cost
}

func computeTaskRuleActual(b *pricing.ModelRuleBinding, rule *pricing.BillingRule, completionTokens int64, ratio decimal.Decimal, featuresJSON string, timeMult decimal.Decimal, measuredSeconds float64) (decimal.Decimal, string) {
	var feat pricing.ExtractedFeatures
	if strings.TrimSpace(featuresJSON) != "" {
		_ = json.Unmarshal([]byte(featuresJSON), &feat)
	}
	if measuredSeconds > 0 {
		seconds := decimal.NewFromFloat(measuredSeconds)
		feat.DurationSeconds = &seconds
	}
	if timeMult.IsPositive() {
		feat.TimeMultiplier = &timeMult
	}
	disc := ratio.Mul(b.EffectiveDiscount())
	return pricing.ComputeCost(rule, pricing.UsageTokens{
		Completion: completionTokens,
	}, disc, feat)
}

func adaptorForTask(provider string, fwd *forward.ResolvedForward) (Adaptor, error) {
	if fwd != nil && strings.TrimSpace(fwd.TargetType) != "" {
		tt := strings.TrimSpace(fwd.TargetType)
		if tt == "dashscope_image" && remoteProvider(provider) == "dashscope" && relay.IsDashScopeImage(fwd.UpstreamPath) {
			return aliTask{image: true}, nil
		}
		if tt == "openai" {
			return openaiVideoTask{}, nil
		}
		if ad, err := adaptorFor(tt); err == nil {
			return ad, nil
		}
	}
	return adaptorFor(provider)
}

// ForwardAwareAdaptor 允许适配器直接消费 ResolvedForward（用于动态路径选路、body+URL 联合签名与异步 Header）。
type ForwardAwareAdaptor interface {
	SubmitRequestWithForward(ctx context.Context, ch *relay.Channel, fwd *forward.ResolvedForward, credential string, in SubmitInput) (*http.Request, error)
	QueryRequestWithForward(ctx context.Context, ch *relay.Channel, fwd *forward.ResolvedForward, credential, upstreamTaskID string) (*http.Request, error)
}

func buildTaskSubmitRequest(ctx context.Context, ad Adaptor, ch *relay.Channel, fwd *forward.ResolvedForward, credential string, in SubmitInput) (*http.Request, error) {
	if fwd != nil && fwd.ContentToPrompt {
		prompt, _ := taskContentParts(in.Content)
		if prompt != "" {
			cp := maps.Clone(in.Params)
			if cp == nil {
				cp = make(map[string]any, 1)
			}
			if _, exists := cp["prompt"]; !exists {
				cp["prompt"] = prompt
			}
			in.Params = cp
		}
	}
	if fa, ok := ad.(ForwardAwareAdaptor); ok {
		return fa.SubmitRequestWithForward(ctx, ch, fwd, credential, in)
	}
	req, err := ad.SubmitRequest(ctx, ch, credential, in)
	if err != nil || fwd == nil {
		return req, err
	}
	if fwd.UpstreamPath != "" {
		expanded := forward.ExpandUpstreamPath(fwd.UpstreamPath, in.wireModel(ch), "")
		parsedURL, uerr := forward.JoinUpstreamURL(ch.BaseURL, expanded)
		if uerr != nil {
			return nil, uerr
		}
		req.URL = parsedURL
	}
	if fwd.AuthType != "" {
		forward.ApplyAuth(req, fwd.AuthType, credential)
	}
	return req, nil
}

func buildTaskQueryRequest(ctx context.Context, ad Adaptor, ch *relay.Channel, fwd *forward.ResolvedForward, credential, upstreamTaskID string) (*http.Request, error) {
	if fa, ok := ad.(ForwardAwareAdaptor); ok {
		return fa.QueryRequestWithForward(ctx, ch, fwd, credential, upstreamTaskID)
	}
	req, err := ad.QueryRequest(ctx, ch, credential, upstreamTaskID)
	if err != nil || fwd == nil {
		return req, err
	}
	if fwd.PollPath != "" {
		expanded := forward.ExpandUpstreamPath(fwd.PollPath, "", upstreamTaskID)
		parsedURL, uerr := forward.JoinUpstreamURL(ch.BaseURL, expanded)
		if uerr != nil {
			return nil, uerr
		}
		req.URL = parsedURL
	}
	if fwd.AuthType != "" {
		forward.ApplyAuth(req, fwd.AuthType, credential)
	}
	return req, nil
}

// ── Seedance / Volcengine Ark 原生视频任务入站端点（/api/v3/contents/generations/tasks） ──────

func bindArkNativeCreate(c *gin.Context) (*createReq, error) {
	all, err := readTaskJSONBody(c, true)
	if err != nil {
		return nil, err
	}
	rawCopy := make(map[string]any, len(all))
	for k, v := range all {
		rawCopy[k] = v
	}
	req := &createReq{}
	req.Model, _ = all["model"].(string)
	req.Content, _ = all["content"].([]any)
	for k, v := range all {
		if strings.EqualFold(k, "model") {
			if req.Model == "" {
				req.Model, _ = v.(string)
			}
			delete(all, k)
		} else if strings.EqualFold(k, "content") {
			if req.Content == nil {
				req.Content, _ = v.([]any)
			}
			delete(all, k)
		}
	}
	// 兼容仅传顶层 prompt / draft_task_id / images / videos / audios / first_frame_image / last_frame_image 的客户端请求
	if len(req.Content) == 0 {
		if built := forward.BuildVolcengineContentArray(all); len(built) > 0 {
			req.Content = built
		} else if _, hasFiles := all["files"]; hasFiles {
			req.Content = []any{map[string]any{"type": "text", "text": ""}}
		} else if _, hasLinks := all["links"]; hasLinks {
			req.Content = []any{map[string]any{"type": "text", "text": ""}}
		}
	}
	if req.Model == "" || len(req.Content) == 0 {
		return nil, errMissingModelContent
	}
	delete(rawCopy, "model")
	delete(rawCopy, "Model")
	delete(rawCopy, "MODEL")
	req.RawBody = rawCopy
	if len(all) > 0 {
		req.Params = all
	}
	return req, nil
}

// HandleArkNativeCreate 处理 POST /api/v3/contents/generations/tasks（Seedance / 火山方舟原生接口）。
func (s *Service) HandleArkNativeCreate(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	req, err := bindArkNativeCreate(c)
	if err != nil {
		if _, isTooLarge := errors.AsType[*http.MaxBytesError](err); isTooLarge {
			taskErr(c, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		taskErr(c, http.StatusBadRequest, "model and content are required")
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	if !s.gateVideoCreate(c, key, req.Model) {
		return
	}
	t, err := s.submitHTTP(c, key, SubmitInput{
		Model:   req.Model,
		Content: req.Content,
		Params:  req.Params,
		RawBody: req.RawBody,
	})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	writeVendorReceipt(c, t, forward.WrapVolcengineCreate(taskToOfficialView(t)))
}

// HandleArkNativeGet 处理 GET /api/v3/contents/generations/tasks/:id。
func (s *Service) HandleArkNativeGet(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getForKey(c.Request.Context(), key, c.Param("id"), true)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	c.JSON(http.StatusOK, forward.WrapVolcengineQuery(taskToOfficialView(t)))
}

// HandleArkNativeCancel 处理 DELETE /api/v3/contents/generations/tasks/:id。
// queued 态直接取消退款；running 态对 Volcengine/Ark 等支持上游 DELETE 的渠道先调用上游取消后再结算退款。
func (s *Service) HandleArkNativeCancel(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getForKey(c.Request.Context(), key, c.Param("id"), false)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	if t.Status != StatusQueued && t.Status != StatusRunning {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{
			"error": gin.H{
				"code":    "InvalidTaskState",
				"message": "task cannot be cancelled in current state",
			},
		})
		return
	}
	cancelled, err := s.CancelTask(c.Request.Context(), key.OrgID, t.TaskID, false)
	if err != nil {
		if errors.Is(err, ErrTaskNotCancellable) {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{
				"error": gin.H{
					"code":    "InvalidTaskState",
					"message": "task cannot be cancelled in current state",
				},
			})
			return
		}
		denyUnavailable(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": cancelled.TaskID, "status": cancelled.Status})
}
