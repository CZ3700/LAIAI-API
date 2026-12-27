package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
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
	if key != nil && model != "" {
		if ch, err := r.PickRoutedChannel(ctx, key, model, 0, nil, nil); err == nil && ch != nil {
			return r.resolveBillingRuleForChannel(ch, model)
		}
	}
	if s, ok := ctx.Value(routeContextKey{r}).(*routeSnapshot); ok {
		return s.binding(model, 0)
	}
	return r.cachedBillingRule(model)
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
	if ch != nil {
		if up, ok := ch.mappedModel(model); ok {
			return up
		}
	}
	if ch != nil && ch.routeView != nil {
		if b := ch.routeView.catalog.bindings[model]; b != nil {
			return cmp.Or(strings.TrimSpace(b.ModelAlias), model)
		}
		return model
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
	if m == nil {
		return 0
	}
	seen := make(map[string]struct{})
	var total int64
	addVal := func(v any) {
		switch x := v.(type) {
		case string:
			if s := strings.TrimSpace(x); s != "" {
				if _, ok := seen[s]; !ok {
					seen[s] = struct{}{}
					total++
				}
			}
		case []any:
			for _, item := range x {
				if u := forward.AsMediaURL(item); u != "" {
					if _, ok := seen[u]; !ok {
						seen[u] = struct{}{}
						total++
					}
				}
			}
		}
	}
	for _, k := range []string{"image", "images", "image_urls", "image_url"} {
		if v, exists := m[k]; exists {
			addVal(v)
		}
	}
	if inp, ok := m["input"].(map[string]any); ok {
		for _, k := range []string{"img_url", "image", "images"} {
			if v, exists := inp[k]; exists {
				addVal(v)
			}
		}
	}
	return total
}

func isResolutionTierLike(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "0.5k", "512", "1k", "1.5k", "2k", "3k", "4k":
		return true
	}
	return false
}

func extractImageFeaturesFromMap(m map[string]any, count int64) pricing.ExtractedFeatures {
	sz := strFromMap(m, "size")
	res := strFromMap(m, "resolution")
	if res == "" && isResolutionTierLike(sz) {
		res = sz
	}
	feat := pricing.ExtractedFeatures{
		ImageCount:         &count,
		Size:               sz,
		Resolution:         res,
		Quality:            strFromMap(m, "quality"),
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
	if rawMap == nil || rawMap["contents"] != nil {
		return orig
	}
	parts := []map[string]any{}
	if p := strFromMap(rawMap, "prompt"); p != "" {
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
	for _, k := range []string{"image", "images", "image_urls", "image_url"} {
		switch x := rawMap[k].(type) {
		case string:
			addDataURI(x)
		case []any:
			for _, item := range x {
				if u := forward.AsMediaURL(item); u != "" {
					addDataURI(u)
				}
			}
		}
	}
	genCfg := map[string]any{"responseModalities": []string{"IMAGE"}}
	if n > 1 {
		genCfg["candidateCount"] = n
	}
	imgCfg := map[string]any{}
	sz := strFromMap(rawMap, "size")
	ar := strFromMap(rawMap, "ratio", "aspect_ratio", "aspectRatio")
	if ar == "" && strings.Contains(sz, ":") {
		ar = sz
	}
	if ar != "" {
		imgCfg["aspectRatio"] = ar
	}
	res := strFromMap(rawMap, "resolution")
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

func extractGeminiInlineImages(candidates []json.RawMessage) []map[string]any {
	type inlineData struct {
		Data string `json:"data"`
	}
	type part struct {
		InlineDataCamel *inlineData `json:"inlineData"`
		InlineDataSnake *inlineData `json:"inline_data"`
	}
	var items []map[string]any
	for _, rawCand := range candidates {
		var cand struct {
			Content struct {
				Parts []part `json:"parts"`
			} `json:"content"`
		}
		if err := json.Unmarshal(rawCand, &cand); err != nil {
			continue
		}
		for _, p := range cand.Content.Parts {
			var data string
			if p.InlineDataCamel != nil && p.InlineDataCamel.Data != "" {
				data = p.InlineDataCamel.Data
			} else if p.InlineDataSnake != nil && p.InlineDataSnake.Data != "" {
				data = p.InlineDataSnake.Data
			}
			if data != "" {
				items = append(items, map[string]any{"b64_json": data})
			}
		}
	}
	return items
}

func buildVolcengineImageBody(model string, rawMap map[string]any, orig []byte, n int) []byte {
	if rawMap == nil {
		return orig
	}
	fwd := maps.Clone(rawMap)
	if model != "" {
		fwd["model"] = model
	}
	if strFromMap(fwd, "size") == "" {
		res := cmp.Or(strFromMap(fwd, "resolution"), "2k")
		fwd["size"] = res
	}
	delete(fwd, "resolution")

	imgURLs := forward.CollectURLs(rawMap, []string{"image", "image_urls", "image_url", "images"})
	delete(fwd, "images")
	delete(fwd, "image_urls")
	delete(fwd, "image_url")
	delete(fwd, "image")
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
	for _, u := range forward.CollectURLs(rawMap, []string{"image", "image_urls", "image_url", "images"}) {
		content = append(content, map[string]any{"image": u})
	}
	if p := strFromMap(rawMap, "prompt"); p != "" {
		content = append(content, map[string]any{"text": p})
	}

	params := map[string]any{}
	if np := strFromMap(rawMap, "negative_prompt"); np != "" {
		params["negative_prompt"] = np
	}
	if n > 0 {
		params["n"] = n
	}
	if sz := strFromMap(rawMap, "size"); sz != "" {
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
	if mn := strFromMap(rawMap, "model_name"); mn != "" {
		result["model_name"] = mn
	} else if model != "" {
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
		result["resolution"] = cmp.Or(strFromMap(rawMap, "size"), "1k")
	}

	outPath := upstreamPath
	if result["subject_image_list"] == nil && result["image_list"] == nil {
		urls := forward.CollectURLs(rawMap, []string{"image", "image_urls", "image_url", "images"})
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
	urls := forward.CollectURLs(rawMap, []string{"image", "image_urls", "image_url", "images", "image[]"})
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
	delete(fwd, "image")
	delete(fwd, "image_url")
	delete(fwd, "images")
	delete(fwd, "image_urls")
	delete(fwd, "image[]")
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
	respFormat := strFromMap(rawMap, "response_format")
	if rp, ok := rawMap["req_params"].(map[string]any); ok {
		if respFormat == "" {
			if ap, ok := rp["audio_params"].(map[string]any); ok {
				respFormat = strFromMap(ap, "format")
			}
		}
		if respFormat == "" {
			respFormat = "mp3"
		}
		fwd := maps.Clone(rawMap)
		if fwd["user"] == nil {
			fwd["user"] = map[string]any{"uid": "laiai"}
		}
		if b, err := json.Marshal(fwd); err == nil {
			return b, respFormat
		}
		return orig, respFormat
	}

	if respFormat == "" {
		respFormat = "mp3"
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
		"text":    strFromMap(rawMap, "input"),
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
	var audioBuf bytes.Buffer
	type ttsEvent struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    string `json:"data"`
	}
	parsePayload := func(payload string) error {
		trimmed := strings.TrimSpace(payload)
		if trimmed == "" || trimmed == "[DONE]" {
			return nil
		}
		var ev ttsEvent
		if err := json.Unmarshal([]byte(trimmed), &ev); err != nil {
			return nil
		}
		if ev.Code != 0 && ev.Code != 20000000 {
			return fmt.Errorf("volcengine_tts upstream error (code=%d): %s", ev.Code, ev.Message)
		}
		if strings.TrimSpace(ev.Data) != "" {
			cleaned := strings.Join(strings.Fields(ev.Data), "")
			dec, err := base64.StdEncoding.DecodeString(cleaned)
			if err != nil {
				return fmt.Errorf("volcengine_tts invalid base64 audio chunk: %w", err)
			}
			audioBuf.Write(dec)
		}
		return nil
	}

	sawDataLine := false
	for line := range strings.SplitSeq(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if payload, ok := strings.CutPrefix(t, "data:"); ok {
			sawDataLine = true
			if err := parsePayload(payload); err != nil {
				return nil, err
			}
		}
	}
	if !sawDataLine {
		if err := parsePayload(string(raw)); err != nil {
			return nil, err
		}
	}
	return audioBuf.Bytes(), nil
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
