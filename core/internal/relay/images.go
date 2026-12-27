package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 图像生成模态（按张计价——Catalog 多单位计费第一例，设计 §4.3）。
// 协议 OpenAI 兼容透传（dall-e/gpt-image/CogView/SiliconFlow/方舟 images 均同形态）。
// 资金语义与 token 同构：hold = 请求张数 × 单价；capture = 实际返回张数 × 单价——
// "请求 4 张实出 1 张"的差额自动解冻，多出（不应发生）走 overage。

var errImagesUnsupported = fmt.Errorf("relay: provider does not serve openai-compatible image generation")

// buildImagesRequest：images/generations 上游请求。端点/鉴权查 (format×mode) 矩阵（contract v2）。
func buildImagesRequest(ctx context.Context, ch *Channel, credential string, rawBody []byte, model string) (*http.Request, error) {
	spec, err := modeUpstreamSpec(ch, ModeImagesGenerations, model)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.URL, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	spec.applyAuth(req, credential)
	return req, nil
}

func (r *Relay) HandleImages(c *gin.Context) {
	t0 := r.Now()
	rdb := r.DB.WithContext(c.Request.Context()) // 纯读预检绑 ctx（审查 M-6）

	rawKey := ExtractAPIKey(c)
	if rawKey == "" {
		relayErr(c, http.StatusUnauthorized, "missing api key")
		return
	}
	key, err := r.VerifyAPIKey(c.Request.Context(), rawKey)
	if err != nil {
		relayErr(c, http.StatusUnauthorized, "invalid api key")
		return
	}

	inv := &invocation.Invocation{
		OrgID: key.OrgID, UserID: key.UserID, APIKeyID: key.ID,
		RequestID: newTaskRequestID(), Modality: invocation.ModalityImage,
	}
	setClientMeta(inv, c)
	c.Header("X-Request-Id", inv.RequestID)
	finish := func(status string, code int, brief string) {
		r.finishForward(c, inv, status, code)
		if r.Rec == nil {
			return
		}
		inv.Status, inv.StatusCode, inv.ErrorBrief = status, code, brief
		inv.DurationMs = int(r.Now().Sub(t0).Milliseconds())
		r.Rec.Record(inv)
	}

	// Entitlements 功能门（P0-2）：超管可按 org 关闭图像生成。
	if ent, eerr := identity.LoadEntitlements(rdb, key.OrgID); eerr == nil && !ent.FeatureImages {
		finish("forbidden", http.StatusForbidden, "image generation disabled")
		relayErr(c, http.StatusForbidden, "image generation is not enabled for this organization")
		return
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBodySize))
	if err != nil {
		relayErr(c, http.StatusBadRequest, "cannot read request body")
		return
	}
	var rawMap map[string]any
	if err := json.Unmarshal(body, &rawMap); err != nil || rawMap == nil {
		relayErr(c, http.StatusBadRequest, "model and prompt are required")
		return
	}
	allowPrivate := AllowPrivateFromDB(r.DB)
	if cb := strFromMap(rawMap, "callback_url"); cb != "" {
		if verr := ValidateAdvancedUpstreamURL(cb, allowPrivate); verr != nil {
			relayErr(c, http.StatusBadRequest, "invalid callback_url: "+verr.Error())
			return
		}
	}
	if opts, ok := rawMap["options"].(map[string]any); ok {
		if cb := strFromMap(opts, "callback_url"); cb != "" {
			if verr := ValidateAdvancedUpstreamURL(cb, allowPrivate); verr != nil {
				relayErr(c, http.StatusBadRequest, "invalid callback_url: "+verr.Error())
				return
			}
		}
	}
	model := strFromMap(rawMap, "model")
	prompt := strFromMap(rawMap, "prompt")
	inpMap, _ := rawMap["input"].(map[string]any)
	hasInputPromptOrMsg := false
	if inpMap != nil {
		if prompt == "" {
			prompt = strFromMap(inpMap, "prompt")
		}
		if msgs, ok := inpMap["messages"].([]any); ok && len(msgs) > 0 {
			hasInputPromptOrMsg = true
		}
	}
	layerDecomp := forward.JSONTruthy(rawMap["layer_decomposition"])
	isToolsSync := strings.HasPrefix(c.Request.URL.Path, "/api/v1/tools-sync/")
	hasImgRef := countImageRefs(rawMap) > 0
	if model == "" || (prompt == "" && !layerDecomp && !hasInputPromptOrMsg && !(isToolsSync && hasImgRef)) {
		relayErr(c, http.StatusBadRequest, "model and prompt are required")
		return
	}
	n := numFromAny(rawMap["n"])
	if n <= 0 {
		if seqOpts, ok := rawMap["sequential_image_generation_options"].(map[string]any); ok {
			n = numFromAny(seqOpts["max_images"])
		}
	}
	if n <= 0 {
		n = 1
	}
	respFormat := strFromMap(rawMap, "response_format")

	if code, msg, ok := r.gateRelayKey(c.Request.Context(), key, c.ClientIP(), model); !ok { // Key 精细管控（0012）
		relayErr(c, code, msg)
		return
	}
	if ok, _ := r.allowModelRate(key.OrgID, model); !ok { // 模型级限流（gap #2）
		c.Header("Retry-After", "60")
		relayErr(c, http.StatusTooManyRequests, "model rate limit exceeded, slow down")
		return
	}
	inv.Model = model

	if !r.pinInbound(c, finish) {
		return
	}
	binding, bRule := r.peekHoldBillingRule(c.Request.Context(), key, model)
	logContentEnabled := binding != nil && binding.EnableLogContent == 1
	var capturedReqContent, capturedUpstreamReqContent string
	if logContentEnabled {
		capturedReqContent = invocation.SanitizeLogContent(string(body), invocation.DefaultMaxLogContentBytes)
	}
	reqCat := inferInboundCategory(c.Request.URL.Path)
	reqPath := c.Request.URL.Path
	peekFwd := r.resolveForwardRule(c.Request.Context(), model, reqCat, reqPath)
	if peekFwd != nil {
		inv.ForwardRuleEID = peekFwd.EID
	}
	maxN := 10 // OpenAI 上限同款；Seedream 组图允许到 15
	if strings.Contains(strings.ToLower(model), "seedream") || (peekFwd != nil && strings.Contains(strings.ToLower(peekFwd.TargetType), "volcengine")) {
		maxN = 15
	}
	if n > maxN {
		relayErr(c, http.StatusBadRequest, fmt.Sprintf("n must be between 1 and %d", maxN))
		return
	}

	groupRatio := r.prepareGroupRatio(key, inv, model) // 一层+二层倍率（0011/0027），hold/capture 同值
	timeMult := decimal.NewFromInt(1)
	var price *ModelPrice
	var holdAmount decimal.Decimal
	if bRule != nil {
		timeMult = pricing.ResolveTimeMultiplierAt(bRule, r.Now(), cstZone)
		inv.BillingRulePID = bRule.PID
		holdAmount = computeImageRuleHold(binding, bRule, rawMap, int64(n), groupRatio, timeMult)
	} else {
		var perr error
		price, perr = r.routePrice(c.Request.Context(), model)
		if perr != nil {
			relayErr(c, http.StatusBadRequest, fmt.Sprintf("model %q is not available", model))
			return
		}
		if !price.ImageUSD.IsPositive() {
			relayErr(c, http.StatusBadRequest,
				fmt.Sprintf("model %q is not priced for image generation", model))
			return
		}
		holdAmount = price.ImageUSD.Mul(decimal.NewFromInt(int64(n))).Mul(groupRatio)
	}

	var hold *ledger.Hold
	err = r.DB.Transaction(func(tx *gorm.DB) error {
		// 分片感知 hold：org 未分片(n≤1)时与 CreateHold 逐字一致（零回归），分片后按 RequestID 散列打散写热点。
		h, _, err := ledger.CreateHoldSharded(tx, key.OrgID, ledger.AccountUserCredit, inv.RequestID, ledger.HoldInput{
			IdempotencyKey: "img:" + inv.RequestID, // 每请求唯一 16-hex（非时间戳，杜绝纳秒碰撞共用 hold）
			Amount:         holdAmount,
			RefType:        "usage",
			RefID:          model,
		})
		hold = h
		return err
	})
	if err != nil {
		if errors.Is(err, ledger.ErrInsufficientBalance) {
			finish(invocation.StatusInsufficientBalance, http.StatusPaymentRequired, "insufficient balance")
			relayErr(c, http.StatusPaymentRequired, "insufficient balance")
			return
		}
		r.Log.Error("images hold failed", "err", err)
		relayErr(c, http.StatusInternalServerError, "billing error")
		return
	}
	// API Key 额度原子预留（P0-3）；无限额 key 跳过预锁
	if !r.reserveKeyQuota(key, holdAmount) {
		r.release(hold.ID)
		finish(invocation.StatusInsufficientBalance, http.StatusPaymentRequired, "api key quota exceeded")
		relayErr(c, http.StatusPaymentRequired, "this api key has reached its quota limit")
		return
	}
	quotaSettled := false
	defer func() {
		if !quotaSettled {
			r.releaseKeyQuotaReservation(key, holdAmount)
		}
	}()

	// 换渠道重试（Adapter contract v2 第二期：统一 forwardWithFailover）
	var upCred string // 胜出渠道的凭证（replicate 轮询/下载兜底用；build 按 attempt 顺序调用，最后一次即胜出）
	build := func(ctx context.Context, ch *Channel, credential string) (*http.Request, error) {
		upCred = credential
		reqCred := credential
		upBody, upModel := r.mappedRawBodyFor(ch, body, model) // 模型映射（0009 + model_alias）
		reqFwd, routeErr := r.resolveForwardRuleForChannel(ctx, ch, model, reqCat, reqPath)
		if routeErr != nil {
			return nil, routeErr
		}
		if reqFwd != nil {
			inv.ForwardRuleEID = reqFwd.EID
		} else {
			inv.ForwardRuleEID = ""
		}
		if reqFwd != nil {
			switch strings.ToLower(strings.TrimSpace(reqFwd.TargetType)) {
			case "volcengine_image":
				upBody = buildVolcengineImageBody(upModel, rawMap, upBody, n)
			case "dashscope_image":
				upBody = buildDashScopeImageBody(upModel, rawMap, upBody, n)
			case "kling":
				var nextPath string
				upBody, nextPath = buildKlingImageBody(upModel, rawMap, upBody, reqFwd.UpstreamPath)
				if nextPath != "" && nextPath != reqFwd.UpstreamPath {
					fCopy := *reqFwd
					fCopy.UpstreamPath = nextPath
					reqFwd = &fCopy
				}
				if tok, kerr := forward.ResolveKlingBearer(credential, r.Now()); kerr == nil && tok != "" {
					reqCred = tok
				}
			case "gpt":
				if hasImgRef && strings.HasSuffix(reqFwd.UpstreamPath, "/images/generations") {
					fCopy := *reqFwd
					fCopy.UpstreamPath = strings.TrimSuffix(reqFwd.UpstreamPath, "/images/generations") + "/images/edits"
					reqFwd = &fCopy
				}
				upBody = buildGPTImageBody(upModel, rawMap, upBody)
			case "gemini_image":
				upBody = buildGeminiImageBody(rawMap, upBody, n)
				if strings.HasSuffix(reqFwd.UpstreamPath, "/interactions") {
					fCopy := *reqFwd
					fCopy.UpstreamPath = "/v1beta/models/" + upModel + ":generateContent"
					reqFwd = &fCopy
				}
			}
		}
		var upReq *http.Request
		var err error
		if channelAdapterFamily(ch) == "replicate" { // Replicate 方言：prediction 协议（replicate.go）
			upReq, err = buildReplicateImagesRequest(ctx, ch, credential, upBody, upModel)
		} else {
			upReq, err = buildForwardModeRequest(ctx, ch, reqFwd, reqCred, "application/json", upBody, func() (*http.Request, error) {
				return buildImagesRequest(ctx, ch, credential, upBody, upModel)
			})
		}
		if err != nil {
			return nil, err
		}
		// 渠道级 header override（contract v2 作用域扩展）
		applyHeaderOverrideForMode(upReq, ch.HeaderOverride, reqCred, ModeImagesGenerations)
		if logContentEnabled {
			capturedUpstreamReqContent = snapshotUpstreamRequestBody(upReq)
		}
		return upReq, nil
	}
	defer closeForward(c)
	resp, ch, aborted := r.forwardWithFailover(c, inv, finish, forwardOpts{
		model: model, key: key, hold: hold, unsupported: errImagesUnsupported, modality: "image generation", logLabel: "images", policy: resolveRoutePolicy(c, key), build: build,
	})
	if aborted {
		return
	}
	responseBody := wrapCompressedBody(resp)
	defer responseBody.Close()

	if ch.EnforcesStrictResponse() && !IsLLMContentType(resp.Header.Get("Content-Type")) {
		r.release(hold.ID)
		finish(invocation.StatusUpstreamError, http.StatusBadGateway, "upstream returned invalid response type")
		relayErr(c, http.StatusBadGateway, "upstream returned an invalid response (check channel base_url)")
		return
	}
	if rid := resp.Header.Get("x-request-id"); rid != "" {
		inv.UpstreamRequestID = rid
	}
	raw, err := readResponseBody(responseBody, maxJSONResponseBytes)
	if err != nil {
		r.release(hold.ID)
		finish(invocation.StatusUpstreamError, http.StatusBadGateway, "upstream response body unreadable")
		relayErr(c, http.StatusBadGateway, "upstream read failed")
		return
	}
	inv.FRTMs = int(r.Now().Sub(t0).Milliseconds())

	// Replicate 方言收尾：prediction → OpenAI images 形态（超窗轮询兜底 + b64 保真下载）。
	// 失败 = 上游错误：释放 hold 不收费（图像按张计费，失败 = 0 张，绝不按请求张数收）。
	if channelAdapterFamily(ch) == "replicate" {
		fixed, ferr := replicateFinalizeImages(c.Request.Context(), r.clientFor(ch), r.guardedMediaClient(false),
			strings.TrimRight(ch.BaseURL, "/"), upCred, raw, respFormat == "b64_json", n, r.Now)
		if ferr != nil {
			r.release(hold.ID)
			r.Log.Warn("replicate prediction failed", "model", model, "err", ferr)
			finish(invocation.StatusUpstreamError, http.StatusBadGateway, "replicate prediction failed")
			relayErr(c, http.StatusBadGateway, "image generation failed at upstream")
			return
		}
		raw = fixed
	}

	// 按实际返回张数结算（data 数组长度，兼容 DashScope output.results / Gemini candidates）；解析失败按请求张数收
	var parsed struct {
		Data       []json.RawMessage `json:"data"`
		Candidates []json.RawMessage `json:"candidates"`
		Output     struct {
			Results []json.RawMessage `json:"results"`
		} `json:"output"`
	}
	actualN := n
	inv.UsageSource = invocation.UsageSourceUpstream
	if err := json.Unmarshal(raw, &parsed); err == nil {
		got := len(parsed.Data)
		if got == 0 {
			if len(parsed.Output.Results) > 0 && !strings.HasPrefix(c.Request.URL.Path, "/api/v1/services/") {
				if norm, merr := json.Marshal(map[string]any{
					"created": r.Now().Unix(),
					"data":    parsed.Output.Results,
				}); merr == nil {
					raw = norm
				}
			}
			got = len(parsed.Output.Results)
		}
		if got == 0 {
			if len(parsed.Candidates) > 0 && !strings.Contains(c.Request.URL.Path, ":generateContent") {
				if items := extractGeminiInlineImages(parsed.Candidates); len(items) > 0 {
					if norm, merr := json.Marshal(map[string]any{
						"created": r.Now().Unix(),
						"data":    items,
					}); merr == nil {
						raw = norm
					}
					got = len(items)
				}
			}
			if got == 0 {
				got = len(parsed.Candidates)
			}
		}
		if got > 0 {
			actualN = min(got, n)
		} else {
			inv.UsageSource = invocation.UsageSourceEstimated
			r.Log.Warn("images response without data array, charged by requested n", "model", model)
		}
	} else {
		inv.UsageSource = invocation.UsageSourceEstimated
		r.Log.Warn("images response without data array, charged by requested n", "model", model)
	}

	c.Data(http.StatusOK, "application/json", raw)

	byok := r.byokFactor(ch, key.OrgID)
	holdRule := bRule
	binding, bRule, price, timeMult = r.settleBillingContext(ch, model, bRule, timeMult, price, inv)
	if bRule == nil && (price == nil || !price.ImageUSD.IsPositive()) && holdRule != nil {
		bRule = holdRule
		inv.BillingRulePID = holdRule.PID
	}
	var actual decimal.Decimal
	var ruleDetail string
	effDisc := binding.EffectiveDiscount().Mul(groupRatio).Mul(byok)
	if bRule != nil {
		actual, ruleDetail = computeImageRuleActual(binding, bRule, rawMap, int64(actualN), groupRatio, byok, timeMult)
	} else {
		actual = price.ImageUSD.Mul(decimal.NewFromInt(int64(actualN))).Mul(groupRatio).Mul(byok).Round(8) // BYOK 费率（0044）
		ruleDetail = fmt.Sprintf("按张计费 -> (%d张 * %s单价 * %s倍率)", actualN, price.ImageUSD.String(), effDisc.StringFixed(2))
	}
	// 预留→实际对账（P0-3）：+(actual-hold) 落到真实 actual 并标记 settled
	defer func() {
		r.settleKeyQuota(context.Background(), key, holdAmount, actual)
		quotaSettled = true
	}()
	reason := fmt.Sprintf("images model=%s n=%d ×%s", model, actualN, groupRatio)
	billingDetail := pricing.FormatBillingDetail(ruleDetail, effDisc, pricing.DiscountSourceLabel(binding, groupRatio, byok), holdAmount, actual, pricing.CurrencyUnit(r.DB))
	var overage = decimal.Zero
	if err := r.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		overage, err = ledger.SettleHoldExact(tx, hold.ID, actual, "usage", model, reason)
		return err
	}); err != nil {
		r.Log.Error("IMAGES SETTLE FAILED — manual reconcile needed", "hold", hold.ID, "err", err)
	}
	if overage.IsPositive() {
		r.Log.Warn("images overage beyond hold", "overage", overage)
	}

	inv.CompletionTokens = int64(actualN) // 调用记录里张数记入 completion 槽位（语义：产出单位数）
	inv.CostUSD = actual
	inv.StatusCode = http.StatusOK
	r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedUpstreamReqContent, string(raw), false, billingDetail, buildCountUsageJSON(0, int64(actualN)))
	finish(invocation.StatusSuccess, http.StatusOK, "")
}
