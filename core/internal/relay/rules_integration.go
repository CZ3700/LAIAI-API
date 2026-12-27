package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
)

type resolvedBillingRule struct {
	Binding *pricing.ModelRuleBinding
	Rule    *pricing.BillingRule
}

var (
	cstZone = time.FixedZone("CST", 8*3600)

	targetAdaptersMu     sync.RWMutex
	customTargetAdapters = make(map[string]func(*Channel) adapter)
)

// RegisterTargetAdapter 允许扩展包按 forward_rules.target_type 注册自定义同步协议适配器。
func RegisterTargetAdapter(targetType string, factory func(*Channel) adapter) {
	tt := strings.ToLower(strings.TrimSpace(targetType))
	if tt == "" || factory == nil {
		return
	}
	targetAdaptersMu.Lock()
	customTargetAdapters[tt] = factory
	targetAdaptersMu.Unlock()
}

func isMissingRuleTableErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") ||
		strings.Contains(msg, "doesn't exist") ||
		strings.Contains(msg, "does not exist")
}

// cachedBillingRule 读取 model_rule_bindings + billing_rules（45s TTL）。
// 未绑定返回 (nil, nil) 并缓存空结构；真实 DB 故障返回 err 以免把瞬时故障缓存为“无规则”。
func (r *Relay) cachedBillingRule(model string) (*pricing.ModelRuleBinding, *pricing.BillingRule) {
	if r.billingRules == nil {
		return nil, nil
	}
	res, err := r.billingRules.getOrLoad(model, func() (*resolvedBillingRule, error) {
		b, rule, err := pricing.ResolveModelRule(r.DB, model)
		if err != nil {
			if isMissingRuleTableErr(err) {
				return &resolvedBillingRule{}, nil
			}
			return nil, err
		}
		return &resolvedBillingRule{Binding: b, Rule: rule}, nil
	})
	if err != nil {
		r.Log.Warn("billing rule lookup failed, falling back to model_prices", "model", model, "err", err)
		return nil, nil
	}
	if res == nil {
		return nil, nil
	}
	return res.Binding, res.Rule
}

func (r *Relay) cachedBillingRuleByID(id uint64) *pricing.BillingRule {
	if id == 0 || r == nil || r.DB == nil {
		return nil
	}
	if r.billingRulesByID == nil {
		rule, err := pricing.ResolveBillingRuleByIDContext(context.Background(), r.DB, id)
		if err != nil {
			if !isMissingRuleTableErr(err) && r.Log != nil {
				r.Log.Warn("billing rule id lookup failed", "rule_id", id, "err", err)
			}
			return nil
		}
		return rule
	}
	rule, err := r.billingRulesByID.getOrLoad(id, func() (*pricing.BillingRule, error) {
		res, err := pricing.ResolveBillingRuleByIDContext(context.Background(), r.DB, id)
		if err != nil {
			if isMissingRuleTableErr(err) {
				return nil, nil
			}
			return nil, err
		}
		return res, nil
	})
	if err != nil {
		if r.Log != nil {
			r.Log.Warn("billing rule id lookup failed", "rule_id", id, "err", err)
		}
		return nil
	}
	return rule
}

func (r *Relay) resolveBillingRuleForChannel(ch *Channel, model string) (*pricing.ModelRuleBinding, *pricing.BillingRule) {
	if ch != nil && ch.routeView != nil {
		return ch.routeView.binding(model, ch.ModelBillingRuleID(model))
	}
	binding, baseRule := r.cachedBillingRule(model)
	if ch != nil {
		if overID := ch.ModelBillingRuleID(model); overID > 0 {
			if overRule := r.cachedBillingRuleByID(overID); overRule != nil {
				return binding, overRule
			}
		}
	}
	return binding, baseRule
}

func (r *Relay) peekHoldBillingRule(ctx context.Context, key *identity.APIKey, model string) (*pricing.ModelRuleBinding, *pricing.BillingRule) {
	b, rule, _ := r.peekHoldChannel(ctx, key, model)
	return b, rule
}

func (r *Relay) peekHoldChannel(ctx context.Context, key *identity.APIKey, model string) (*pricing.ModelRuleBinding, *pricing.BillingRule, *Channel) {
	if key != nil && model != "" {
		if ch, err := r.PickRoutedChannel(ctx, key, model, 0, nil, nil); err == nil && ch != nil {
			b, rule := r.resolveBillingRuleForChannel(ch, model)
			return b, rule, ch
		}
	}
	if s, ok := ctx.Value(routeContextKey{r}).(*routeSnapshot); ok {
		b, rule := s.binding(model, 0)
		return b, rule, nil
	}
	b, rule := r.cachedBillingRule(model)
	return b, rule, nil
}

func (r *Relay) settleBillingContext(
	ch *Channel,
	model string,
	holdRule *pricing.BillingRule,
	holdTimeMult decimal.Decimal,
	price *ModelPrice,
	inv *invocation.Invocation,
) (*pricing.ModelRuleBinding, *pricing.BillingRule, *ModelPrice, decimal.Decimal) {
	winBinding, winRule := r.resolveBillingRuleForChannel(ch, model)
	if winRule != nil {
		tm := holdTimeMult
		if holdRule == nil || winRule.ID != holdRule.ID {
			tm = pricing.ResolveTimeMultiplierAt(winRule, r.Now(), cstZone)
		}
		if inv != nil {
			inv.BillingRulePID = winRule.PID
		}
		return winBinding, winRule, price, tm
	}
	if price == nil {
		if ch != nil && ch.routeView != nil {
			price = ch.routeView.catalog.prices[model]
		} else if p, err := r.cachedPrice(model); err == nil {
			price = p
		}
	}
	if price == nil && holdRule != nil {
		return winBinding, holdRule, nil, holdTimeMult
	}
	if inv != nil {
		inv.BillingRulePID = ""
	}
	return winBinding, nil, price, holdTimeMult
}

// resolveForwardRuleForChannel resolves forward rules using 4-tier hierarchy:
// channel_models.forward_rule_id > channels.default_forward_rule_id > model_rule_bindings.forward_rule_ids.
func (r *Relay) resolveForwardRuleForChannel(ctx context.Context, ch *Channel, model, category, reqPath string) (*forward.ResolvedForward, error) {
	if r.Forward == nil || model == "" {
		return nil, nil
	}
	q := forward.RouteRequest{Model: model, UpstreamModel: r.ResolveUpstreamModel(ch, model), Category: category, Path: reqPath}
	if ch != nil {
		q.ModelRule = ch.ModelForwardRuleID(model)
		q.ChannelRule = ch.DefaultForwardRuleID
		if ch.routeView != nil {
			if ch.routeView.catalog.rules == nil && q.ModelRule == 0 && q.ChannelRule == 0 {
				return nil, nil
			}
			return ch.routeView.catalog.rules.Resolve(q)
		}
	}
	fwd, err := r.Forward.ResolveRoute(ctx, r.DB, q)
	if isMissingRuleTableErr(err) && q.ModelRule == 0 && q.ChannelRule == 0 {
		return nil, nil
	}
	return fwd, err
}

// ResolveUpstreamModel applies precedence: channel model/sub mapping > model_rule_bindings.model_alias > model.
func (r *Relay) ResolveUpstreamModel(ch *Channel, model string) string {
	if up, resolved := ch.resolvedModel(model); resolved {
		return up
	}
	if b, _ := r.cachedBillingRule(model); b != nil && strings.TrimSpace(b.ModelAlias) != "" {
		return strings.TrimSpace(b.ModelAlias)
	}
	return model
}

// resolveForwardRule 查 model_rule_bindings 关联的 forward_rules 并按入站路径评分匹配。
func (r *Relay) resolveForwardRule(ctx context.Context, model, category, reqPath string) *forward.ResolvedForward {
	if r.Forward == nil || model == "" {
		return nil
	}
	if snap, ok := ctx.Value(routeContextKey{r}).(*routeSnapshot); ok {
		if snap.catalog.rules == nil {
			return nil
		}
		upstream := model
		if b := snap.catalog.bindings[model]; b != nil {
			upstream = cmp.Or(strings.TrimSpace(b.ModelAlias), model)
		}
		fwd, err := snap.catalog.rules.Resolve(forward.RouteRequest{Model: model, UpstreamModel: upstream, Category: category, Path: reqPath})
		if err != nil {
			return nil
		}
		return fwd
	}
	fwd, err := r.Forward.ResolveForModel(ctx, r.DB, model, category, reqPath)
	if err != nil {
		if !isMissingRuleTableErr(err) {
			r.Log.Warn("forward rule resolve failed", "model", model, "err", err)
		}
		return nil
	}
	return fwd
}

func inferInboundCategory(reqPath string) string {
	p := strings.ToLower(reqPath)
	switch {
	case strings.Contains(p, "/api/v1/tools-sync/"), strings.Contains(p, "/api/v1/tools/"):
		return "封装"
	case strings.Contains(p, "/images"), strings.Contains(p, "/multimodal-generation/generation"), strings.Contains(p, "/hunyuan-image/"):
		return "图片"
	case strings.Contains(p, "/video"), strings.Contains(p, "/generations/tasks"), strings.Contains(p, "/ent/v2/"):
		return "视频"
	case strings.Contains(p, "/audio"), strings.Contains(p, "/tts/"), strings.HasSuffix(strings.TrimRight(p, "/"), "/contents/generations"):
		return "音频"
	case strings.Contains(p, "/embeddings"):
		return "向量"
	case strings.Contains(p, "/rerank"):
		return "排序"
	default:
		return "聊天"
	}
}

func applyForwardRuleOverlay(baseURL string, fwd *forward.ResolvedForward, credential string, upReq *http.Request) error {
	if fwd == nil || upReq == nil {
		return nil
	}
	if fwd.UpstreamPath != "" {
		parsedURL, err := forward.JoinUpstreamURL(baseURL, fwd.UpstreamPath)
		if err != nil {
			return err
		}
		upReq.URL = parsedURL
	}
	if strings.TrimSpace(fwd.AuthType) != "" {
		forward.ApplyAuth(upReq, fwd.AuthType, credential)
	}
	return nil
}

func buildForwardModeRequest(
	ctx context.Context,
	ch *Channel,
	fwd *forward.ResolvedForward,
	credential, contentType string,
	body []byte,
	fallback func() (*http.Request, error),
) (*http.Request, error) {
	if fwd != nil && fwd.UpstreamPath != "" {
		parsedURL, err := forward.JoinUpstreamURL(ch.BaseURL, fwd.UpstreamPath)
		if err != nil {
			return nil, err
		}
		upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, parsedURL.String(), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if contentType != "" {
			upReq.Header.Set("Content-Type", contentType)
		}
		authType := cmp.Or(strings.TrimSpace(fwd.AuthType), forward.AuthBearer)
		forward.ApplyAuth(upReq, authType, credential)
		return upReq, nil
	}
	upReq, err := fallback()
	if err != nil {
		return nil, err
	}
	if err := applyForwardRuleOverlay(ch.BaseURL, fwd, credential, upReq); err != nil {
		return nil, err
	}
	return upReq, nil
}

func strFromMap(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func numFromAny(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	}
	return 0
}

func countImageRefs(m map[string]any) int64 {
	var files int64
	seen := make(map[string]struct{})
	visitImageRefs(m, func(item any, mask bool) bool {
		if mask {
			return true
		}
		if n, ok := item.(uploadedImages); ok {
			files += int64(n)
		} else if url, _ := forward.ParseMediaItem(item, ""); url != "" {
			seen[url] = struct{}{}
		}
		return true
	})
	return files + int64(len(seen))
}

func isResolutionTierLike(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "0.5k", "512", "1k", "1.5k", "2k", "3k", "4k":
		return true
	}
	return false
}

func extractImageFeaturesFromMap(m map[string]any, count int64) pricing.ExtractedFeatures {
	sz := imageOption(m, "size")
	res := imageOption(m, "resolution")
	if res == "" && isResolutionTierLike(sz) {
		res = sz
	}
	feat := pricing.ExtractedFeatures{
		ImageCount:         &count,
		Size:               sz,
		Resolution:         res,
		Quality:            imageOption(m, "quality"),
		LayerDecomposition: m != nil && forward.JSONTruthy(m["layer_decomposition"]),
		PromptExtend:       m != nil && forward.JSONTruthy(m["prompt_extend"]),
	}
	if refCnt := countImageRefs(m); refCnt > 0 {
		feat.HasImageRef = true
		feat.ImageRefCount = &refCnt
	}
	return feat
}

func applyPreDeductionFloor(binding *pricing.ModelRuleBinding, groupRatio, amt decimal.Decimal) decimal.Decimal {
	if binding != nil && binding.PreDeduction.IsPositive() {
		pre := binding.PreDeduction.Mul(groupRatio).Round(6)
		if pre.GreaterThan(amt) {
			return pre
		}
	}
	return amt
}

func computeImageRuleHold(
	binding *pricing.ModelRuleBinding,
	rule *pricing.BillingRule,
	rawMap map[string]any,
	reqN int64,
	groupRatio, timeMult decimal.Decimal,
) decimal.Decimal {
	disc := binding.EffectiveDiscount().Mul(groupRatio)
	feat := extractImageFeaturesFromMap(rawMap, reqN)
	feat.TimeMultiplier = &timeMult
	amt, _ := pricing.ComputeCost(rule, pricing.UsageTokens{}, disc, feat)
	return applyPreDeductionFloor(binding, groupRatio, amt)
}

func computeImageRuleActual(
	binding *pricing.ModelRuleBinding,
	rule *pricing.BillingRule,
	rawMap map[string]any,
	actualN int64,
	groupRatio, byok, timeMult decimal.Decimal,
) (decimal.Decimal, string) {
	disc := binding.EffectiveDiscount().Mul(groupRatio).Mul(byok)
	feat := extractImageFeaturesFromMap(rawMap, actualN)
	feat.TimeMultiplier = &timeMult
	return pricing.ComputeCost(rule, pricing.UsageTokens{}, disc, feat)
}

func computeInputTokenRuleHold(
	binding *pricing.ModelRuleBinding,
	rule *pricing.BillingRule,
	estIn int64,
	groupRatio, timeMult decimal.Decimal,
) decimal.Decimal {
	disc := binding.EffectiveDiscount().Mul(groupRatio)
	feat := pricing.ExtractedFeatures{TimeMultiplier: &timeMult}
	amt, _ := pricing.ComputeCost(rule, pricing.UsageTokens{Prompt: estIn, Total: estIn, HasTotalTokens: true}, disc, feat)
	return applyPreDeductionFloor(binding, groupRatio, amt)
}

func computeInputTokenRuleActual(
	binding *pricing.ModelRuleBinding,
	rule *pricing.BillingRule,
	inTokens int64,
	groupRatio, byok, timeMult decimal.Decimal,
) (decimal.Decimal, string) {
	disc := binding.EffectiveDiscount().Mul(groupRatio).Mul(byok)
	feat := pricing.ExtractedFeatures{TimeMultiplier: &timeMult}
	return pricing.ComputeCost(rule, pricing.UsageTokens{Prompt: inTokens, Total: inTokens, HasTotalTokens: true}, disc, feat)
}

func computeAudioRuleCost(
	binding *pricing.ModelRuleBinding,
	rule *pricing.BillingRule,
	chars int64,
	groupRatio, timeMult decimal.Decimal,
) (decimal.Decimal, string) {
	return computeAudioRuleCostWithFeatures(binding, rule, chars, pricing.ExtractedFeatures{}, groupRatio, timeMult)
}

func computeAudioRuleCostWithFeatures(
	binding *pricing.ModelRuleBinding,
	rule *pricing.BillingRule,
	chars int64,
	feat pricing.ExtractedFeatures,
	groupRatio, timeMult decimal.Decimal,
) (decimal.Decimal, string) {
	disc := binding.EffectiveDiscount().Mul(groupRatio)
	feat.TimeMultiplier = &timeMult
	if chars > 0 && feat.TextCharacters == nil {
		c := chars
		feat.TextCharacters = &c
	}
	amt, detail := pricing.ComputeCost(rule, pricing.UsageTokens{}, disc, feat)
	amt = applyPreDeductionFloor(binding, groupRatio, amt)
	return amt, detail
}

func adapterForTarget(targetType string, ch *Channel) adapter {
	tt := strings.ToLower(strings.TrimSpace(targetType))
	targetAdaptersMu.RLock()
	factory, ok := customTargetAdapters[tt]
	targetAdaptersMu.RUnlock()
	if ok {
		return factory(ch)
	}

	switch tt {
	case "anthropic":
		return anthropicAdapter{}
	case "gemini":
		return geminiAdapter{}
	case "openai-responses", "responses":
		return openaiResponsesAdapter{}
	case "volcengine", "volcengine_chat":
		return volcengineChatAdapter{}
	case "openai":
		return openaiAdapter{}
	default:
		return adapterForChannel(ch)
	}
}

// buildForwardAwareRequest 在命中 forward_rules 时按 target_type / upstream_path / auth_type 构建上游请求。
func buildForwardAwareRequest(
	ctx context.Context,
	ch *Channel,
	fwd *forward.ResolvedForward,
	credential string,
	req map[string]any,
	stream bool,
) (*http.Request, adapter, error) {
	return buildForwardAwareRequestWithRaw(ctx, ch, fwd, credential, req, nil, stream)
}

func buildForwardAwareRequestWithRaw(
	ctx context.Context,
	ch *Channel,
	fwd *forward.ResolvedForward,
	credential string,
	req map[string]any,
	rawBody []byte,
	stream bool,
) (*http.Request, adapter, error) {
	if fwd == nil {
		ad := adapterForChannel(ch)
		if len(rawBody) > 0 {
			if oa, ok := ad.(openaiAdapter); ok {
				upReq, err := oa.buildRequestRaw(ctx, ch, credential, rawBody, req, stream)
				return upReq, ad, err
			}
		}
		upReq, err := ad.buildRequest(ctx, ch, credential, req, stream)
		return upReq, ad, err
	}

	if ch.Converter == ConverterToOllama {
		return nil, nil, unavailableFeature("operation")
	}
	ad := adapterForTarget(fwd.TargetType, ch)
	// 浅拷贝渠道视图（绝不原地修改共享渠道快照）
	chCopy := *ch
	if fwd.UpstreamPath != "" {
		chCopy.UpstreamPath = fwd.UpstreamPath
	}
	var (
		upReq *http.Request
		err   error
	)
	if len(rawBody) > 0 {
		if oa, ok := ad.(openaiAdapter); ok {
			upReq, err = oa.buildRequestRaw(ctx, &chCopy, credential, rawBody, req, stream)
		} else {
			upReq, err = ad.buildRequest(ctx, &chCopy, credential, req, stream)
		}
	} else {
		upReq, err = ad.buildRequest(ctx, &chCopy, credential, req, stream)
	}
	if err != nil {
		return nil, ad, err
	}
	if fwd.UpstreamPath != "" {
		tt := strings.ToLower(strings.TrimSpace(fwd.TargetType))
		switch tt {
		case "openai", "volcengine_chat", "", "openai-responses", "responses", "anthropic", "gemini":
			upPath := fwd.UpstreamPath
			if tt == "gemini" {
				model, _ := req["model"].(string)
				if upPath == "/v1/interactions" || strings.HasSuffix(upPath, "/v1/interactions") {
					upPath = "/v1/models/" + model + ":generateContent"
				} else if strings.HasSuffix(upPath, "/interactions") {
					upPath = "/v1beta/models/" + model + ":generateContent"
				}
				if stream && strings.Contains(upPath, ":generateContent") {
					upPath = strings.Replace(upPath, ":generateContent", ":streamGenerateContent", 1)
				}
			}
			parsedURL, uerr := forward.JoinUpstreamURL(ch.BaseURL, upPath)
			if uerr != nil {
				return nil, ad, uerr
			}
			if parsedURL.RawQuery == "" && upReq.URL != nil && upReq.URL.RawQuery != "" {
				parsedURL.RawQuery = upReq.URL.RawQuery
			}
			upReq.URL = parsedURL
		}
	}
	if strings.TrimSpace(fwd.AuthType) != "" {
		forward.ApplyAuth(upReq, fwd.AuthType, credential)
	}
	return upReq, ad, nil
}

// computeBillingRuleHold 基于 billing_rules + model_rule_bindings 计算请求级预冻结金额。
func computeBillingRuleHold(
	binding *pricing.ModelRuleBinding,
	rule *pricing.BillingRule,
	holdIn int64,
	holdOutput int64,
	groupRatio decimal.Decimal,
	timeMult decimal.Decimal,
	serviceTier string,
) decimal.Decimal {
	disc := groupRatio.Mul(binding.EffectiveDiscount())
	feat := pricing.ExtractedFeatures{
		ServiceTier:    serviceTier,
		TimeMultiplier: &timeMult,
	}
	var holdAmount decimal.Decimal
	if rule != nil {
		holdAmount, _ = pricing.ComputeCost(rule, pricing.UsageTokens{
			Prompt:     holdIn,
			Completion: holdOutput,
		}, disc, feat)
	}
	if binding != nil && binding.PreDeduction.IsPositive() {
		pre := binding.PreDeduction.Mul(groupRatio).Round(6)
		if pre.GreaterThan(holdAmount) {
			holdAmount = pre
		}
	}
	return holdAmount
}

// computeBillingRuleActual 基于上游真实 usage + 锁定峰谷倍率 + billing_rules 引擎结算实际费用。
func computeBillingRuleActual(
	binding *pricing.ModelRuleBinding,
	rule *pricing.BillingRule,
	u usage,
	cw5m, cw1h, aIn int64,
	groupRatio, byok, timeMult decimal.Decimal,
	serviceTier string,
) (decimal.Decimal, string) {
	disc := groupRatio.Mul(binding.EffectiveDiscount()).Mul(byok)
	ut := pricing.UsageTokens{
		Prompt:          u.PromptTokens,
		Completion:      u.CompletionTokens,
		Total:           u.PromptTokens + u.CompletionTokens,
		HasTotalTokens:  true,
		Cached:          u.Cached(),
		CacheCreation:   cw5m + cw1h,
		CacheCreation1h: cw1h,
		AudioTokens:     aIn,
		ReasoningTokens: u.CompletionTokensDetails.ReasoningTokens,
	}
	feat := pricing.ExtractedFeatures{
		ServiceTier:    serviceTier,
		TimeMultiplier: &timeMult,
	}
	return pricing.ComputeCost(rule, ut, disc, feat)
}

func buildGeminiImageBody(rawMap map[string]any, orig []byte, n int) []byte {
	if rawMap == nil {
		return orig
	}
	if rawMap["contents"] != nil {
		// A compatible n alongside native contents must reach the upstream
		// even when the caller provided only part of generationConfig.
		if n <= 1 {
			return orig
		}
		cfgKey, countKey := "generationConfig", "candidateCount"
		if _, ok := rawMap["generation_config"]; ok {
			cfgKey, countKey = "generation_config", "candidate_count"
		}
		cfg, _ := rawMap[cfgKey].(map[string]any)
		if _, exists := firstMapAny(cfg, "candidateCount", "candidate_count"); exists {
			return orig
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(orig, &obj) != nil || obj == nil {
			return orig
		}
		gen := map[string]json.RawMessage{}
		if v, exists := obj[cfgKey]; exists && (json.Unmarshal(v, &gen) != nil || gen == nil) {
			return orig
		}
		gen[countKey], _ = json.Marshal(n)
		obj[cfgKey], _ = json.Marshal(gen)
		body, err := json.Marshal(obj)
		if err != nil {
			return orig
		}
		return body
	}
	parts := []map[string]any{}
	input, _ := rawMap["input"].(map[string]any)
	if p := cmp.Or(strFromMap(rawMap, "prompt"), strFromMap(input, "prompt")); p != "" {
		parts = append(parts, map[string]any{"text": p})
	}
	addDataURI := func(s string) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(s), "data:")
		if !ok {
			return
		}
		mime, b64, ok := strings.Cut(rest, ";base64,")
		if !ok || mime == "" || b64 == "" {
			return
		}
		parts = append(parts, map[string]any{
			"inline_data": map[string]any{"mime_type": mime, "data": b64},
		})
	}
	for _, ref := range imageReferences(rawMap) {
		addDataURI(ref)
	}
	genCfg := map[string]any{"responseModalities": []string{"IMAGE"}}
	if n > 1 {
		genCfg["candidateCount"] = n
	}
	imgCfg := map[string]any{}
	sz := imageOption(rawMap, "size")
	ar := strFromMap(rawMap, "ratio", "aspect_ratio", "aspectRatio")
	if ar == "" && strings.Contains(sz, ":") {
		ar = sz
	}
	if ar != "" {
		imgCfg["aspectRatio"] = ar
	}
	res := imageOption(rawMap, "resolution")
	if res == "" && isResolutionTierLike(sz) {
		res = sz
	}
	if res != "" {
		imgCfg["imageSize"] = strings.ToUpper(res)
	}
	if len(imgCfg) > 0 {
		genCfg["imageConfig"] = imgCfg
	}
	out := map[string]any{
		"contents":         []map[string]any{{"role": "user", "parts": parts}},
		"generationConfig": genCfg,
	}
	if forward.JSONTruthy(rawMap["google_search"]) ||
		forward.JSONTruthy(rawMap["web_search"]) ||
		forward.JSONTruthy(rawMap["google_image_search"]) {
		out["tools"] = []map[string]any{{"google_search": map[string]any{}}}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return orig
	}
	return b
}

func extractGeminiInlineImages(candidates []json.RawMessage, limit ...int) []map[string]any {
	maxImages := 0
	if len(limit) > 0 {
		maxImages = limit[0]
	}
	items, _ := scanGeminiImages(candidates, maxImages, false)
	return items
}

// Validate the same parts for both dialects. For native output rewrite only
// candidates that contain invalid or excess inline images. Keep text, roles,
// safety metadata and the original relative order of every retained part.
func scanGeminiImages(candidates []json.RawMessage, maxImages int, native bool) (items []map[string]any, changed bool) {
	for i, raw := range candidates {
		var candidate, content map[string]json.RawMessage
		var parts []json.RawMessage
		if json.Unmarshal(raw, &candidate) != nil || json.Unmarshal(candidate["content"], &content) != nil || json.Unmarshal(content["parts"], &parts) != nil {
			continue
		}
		keep := parts[:0]
		for _, rawPart := range parts {
			var part map[string]json.RawMessage
			if json.Unmarshal(rawPart, &part) != nil {
				continue
			}
			camel, snake := part["inlineData"], part["inline_data"]
			if camel == nil && snake == nil {
				keep = append(keep, rawPart)
				continue
			}
			if maxImages > 0 && len(items) >= maxImages || camel != nil && snake != nil {
				continue
			}
			if camel == nil {
				camel = snake
			}
			var media struct {
				Data      string `json:"data"`
				Mime      string `json:"mimeType"`
				MimeSnake string `json:"mime_type"`
			}
			if json.Unmarshal(camel, &media) != nil {
				continue
			}
			mimeType := cmp.Or(media.Mime, media.MimeSnake)
			if mimeType != "" && !strings.HasPrefix(mimeType, "image/") || !validImageBase64(media.Data, mimeType) {
				continue
			}
			items = append(items, map[string]any{"b64_json": media.Data})
			keep = append(keep, rawPart)
		}
		if native && len(keep) != len(parts) {
			changed = true
			content["parts"], _ = json.Marshal(keep)
			candidate["content"], _ = json.Marshal(content)
			candidates[i], _ = json.Marshal(candidate)
		}
	}
	return items, changed
}

func buildVolcengineImageBody(model string, rawMap map[string]any, orig []byte, n int) []byte {
	if rawMap == nil {
		return orig
	}
	fwd := maps.Clone(rawMap)
	if model != "" {
		fwd["model"] = model
	}
	fwd["size"] = cmp.Or(imageOption(rawMap, "size"), imageOption(rawMap, "resolution"), "2k")
	delete(fwd, "resolution")

	imgURLs := imageReferences(rawMap)
	clearImageAliases(fwd)
	if len(imgURLs) == 1 {
		fwd["image"] = imgURLs[0]
	} else if len(imgURLs) > 1 {
		fwd["image"] = imgURLs
	}

	if n > 1 {
		fwd["sequential_image_generation"] = "auto"
		fwd["sequential_image_generation_options"] = map[string]any{"max_images": n}
	}
	delete(fwd, "n")

	if forward.JSONTruthy(rawMap["web_search"]) && fwd["tools"] == nil {
		fwd["tools"] = []map[string]any{{"type": "web_search"}}
	}
	delete(fwd, "web_search")

	b, err := json.Marshal(fwd)
	if err != nil {
		return orig
	}
	return b
}

func buildDashScopeImageBody(model string, rawMap map[string]any, orig []byte, n int) []byte {
	if rawMap == nil {
		return orig
	}
	if rawMap["input"] != nil {
		fwd := maps.Clone(rawMap)
		if model != "" {
			fwd["model"] = model
		}
		if b, err := json.Marshal(fwd); err == nil {
			return b
		}
		return orig
	}

	content := make([]map[string]any, 0, 4)
	for _, u := range imageReferences(rawMap) {
		content = append(content, map[string]any{"image": u})
	}
	if p := strFromMap(rawMap, "prompt"); p != "" {
		content = append(content, map[string]any{"text": p})
	}

	params := map[string]any{}
	if nested, ok := rawMap["parameters"].(map[string]any); ok {
		maps.Copy(params, nested)
	}
	if np := strFromMap(rawMap, "negative_prompt"); np != "" {
		params["negative_prompt"] = np
	}
	if n > 0 {
		params["n"] = n
	}
	if sz := imageOption(rawMap, "size"); sz != "" {
		params["size"] = strings.ReplaceAll(sz, "x", "*")
	}
	for _, k := range []string{"style", "quality", "prompt_extend", "watermark", "seed"} {
		if v, ok := rawMap[k]; ok && v != nil {
			params[k] = v
		}
	}

	out := map[string]any{
		"model": model,
		"input": map[string]any{
			"messages": []map[string]any{{"role": "user", "content": content}},
		},
		"parameters": params,
	}
	b, err := json.Marshal(out)
	if err != nil {
		return orig
	}
	return b
}

var klingImagePassthroughKeys = []string{
	"model_name", "prompt", "negative_prompt", "n", "aspect_ratio", "resolution",
	"image", "image_list", "element_list", "subject_image_list", "image_fidelity",
	"series_amount", "callback_url", "external_task_id", "image_reference",
	"result_type", "watermark_info",
}

func buildKlingImageBody(model string, rawMap map[string]any, orig []byte, upstreamPath string) ([]byte, string) {
	if rawMap == nil {
		return orig, upstreamPath
	}
	result := map[string]any{}
	if model != "" {
		result["model_name"] = model
	}
	for _, k := range klingImagePassthroughKeys {
		if k == "model_name" {
			continue
		}
		if v, ok := rawMap[k]; ok && v != nil {
			result[k] = v
		}
	}
	if result["aspect_ratio"] == nil {
		if ratio, ok := rawMap["ratio"]; ok && ratio != nil {
			result["aspect_ratio"] = ratio
		}
	}
	if result["resolution"] == nil {
		result["resolution"] = cmp.Or(imageOption(rawMap, "resolution"), imageOption(rawMap, "size"), "1k")
	}
	if count, valid := requestedImageCount(rawMap); valid && count > 1 {
		result["n"] = count
	}

	outPath := upstreamPath
	if result["subject_image_list"] == nil && result["image_list"] == nil {
		urls := imageReferences(rawMap)
		delete(result, "image")
		delete(result, "image_url")
		delete(result, "images")
		delete(result, "image_urls")
		if strings.Contains(strings.ToLower(upstreamPath), "omni-image") {
			if len(urls) > 0 {
				list := make([]map[string]any, 0, len(urls))
				for _, u := range urls {
					list = append(list, map[string]any{"image": u})
				}
				result["image_list"] = list
			}
		} else {
			if len(urls) == 1 {
				result["image"] = urls[0]
			} else if len(urls) >= 2 {
				list := make([]map[string]any, 0, len(urls))
				for _, u := range urls {
					list = append(list, map[string]any{"subject_image": u})
				}
				result["subject_image_list"] = list
				if strings.HasSuffix(upstreamPath, "/images/generations") {
					outPath = strings.TrimSuffix(upstreamPath, "/images/generations") + "/images/multi-image2image"
				}
			}
		}
	}

	b, err := json.Marshal(result)
	if err != nil {
		return orig, upstreamPath
	}
	return b, outPath
}

func buildGPTImageBody(model string, rawMap map[string]any, orig []byte) []byte {
	if rawMap == nil {
		return orig
	}
	if arr, ok := rawMap["images"].([]any); ok && len(arr) > 0 {
		if m, ok := arr[0].(map[string]any); ok && m["image_url"] != nil {
			fwd := maps.Clone(rawMap)
			if model != "" {
				fwd["model"] = model
			}
			delete(fwd, "response_format")
			if b, err := json.Marshal(fwd); err == nil {
				return b
			}
			return orig
		}
	}
	urls := imageReferences(rawMap)
	if len(urls) == 0 {
		return orig
	}
	fwd := maps.Clone(rawMap)
	if model != "" {
		fwd["model"] = model
	}
	entries := make([]map[string]any, 0, len(urls))
	for _, u := range urls {
		entries = append(entries, map[string]any{"image_url": u})
	}
	clearImageAliases(fwd)
	delete(fwd, "response_format")
	fwd["images"] = entries

	b, err := json.Marshal(fwd)
	if err != nil {
		return orig
	}
	return b
}

func buildVolcengineTTSBody(rawMap map[string]any, orig []byte) ([]byte, string) {
	if rawMap == nil {
		return orig, "mp3"
	}
	text := extractInboundAudioText(rawMap)
	respFormat := speechOutputFormat(rawMap)
	if rp, ok := rawMap["req_params"].(map[string]any); ok {
		fwd := maps.Clone(rawMap)
		params := maps.Clone(rp)
		params["text"] = text
		if voice := strFromMap(rawMap, "voice"); voice != "" && strFromMap(params, "speaker") == "" {
			params["speaker"] = voice
		}
		audio, _ := params["audio_params"].(map[string]any)
		audio = maps.Clone(audio)
		if audio == nil {
			audio = make(map[string]any)
		}
		audio["format"] = respFormat
		if rate := numFromAny(rawMap["sample_rate"]); rate > 0 && audio["sample_rate"] == nil {
			audio["sample_rate"] = rate
		}
		if speed := rawMap["speed"]; speed != nil && audio["speech_rate"] == nil {
			audio["speech_rate"] = speed
		}
		params["audio_params"] = audio
		fwd["req_params"] = params
		if fwd["user"] == nil {
			fwd["user"] = map[string]any{"uid": "laiai"}
		}
		if b, err := json.Marshal(fwd); err == nil {
			return b, respFormat
		}
		return orig, respFormat
	}

	sampleRate := 24000
	if sr := numFromAny(rawMap["sample_rate"]); sr > 0 {
		sampleRate = sr
	}
	var speechRate any = 0
	if sp, ok := rawMap["speed"]; ok && sp != nil {
		speechRate = sp
	}
	reqParams := map[string]any{
		"text":    text,
		"speaker": strFromMap(rawMap, "voice"),
		"audio_params": map[string]any{
			"format":      respFormat,
			"sample_rate": sampleRate,
			"speech_rate": speechRate,
		},
	}
	if mix, ok := rawMap["mix_speaker"]; ok && mix != nil {
		reqParams["mix_speaker"] = mix
	}
	out := map[string]any{
		"user":       map[string]any{"uid": "laiai"},
		"req_params": reqParams,
	}
	b, err := json.Marshal(out)
	if err != nil {
		return orig, respFormat
	}
	return b, respFormat
}

func decodeVolcengineTTSSSE(raw []byte) ([]byte, error) {
	return decodeSpeechPayload(raw)
}

func audioMIMEType(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "opus", "ogg_opus":
		return "audio/ogg"
	case "aac":
		return "audio/aac"
	case "flac":
		return "audio/flac"
	case "wav":
		return "audio/wav"
	case "pcm":
		return "audio/pcm"
	default:
		return "audio/mpeg"
	}
}
