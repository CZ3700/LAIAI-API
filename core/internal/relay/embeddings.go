package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Embeddings 模态（RAG 工作负载的高频入口）。
// OpenAI 兼容输出按输入顺序返回，Azure 走 deployments 路径变体。
// 计费仅输入侧：hold 按 tiktoken 估算输入，capture 按上游 usage.prompt_tokens。
// 复用全部既有设施：渠道选择/错误分类/自动禁用/重试/SettleHoldExact/调用记录。

var errEmbeddingsUnsupported = fmt.Errorf("relay: provider does not serve openai-compatible embeddings")

// buildEmbeddingsRequest：embeddings 上游请求（透传 body）。端点/鉴权查 (format×mode) 矩阵
// （contract v2，mode.go）。anthropic/gemini 无 OpenAI 兼容 embeddings 端点 → 明确报错（不静默 404 浪费重试）。
func buildEmbeddingsRequest(ctx context.Context, ch *Channel, credential string, rawBody []byte, model string) (*http.Request, error) {
	spec, err := modeUpstreamSpec(ch, ModeEmbeddings, model)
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

// countEmbeddingsTokens：输入 token 估算（string | []string | token 数组）。
func countEmbeddingsTokens(input any, rawLen int) int64 {
	e := encoder()
	if e == nil {
		return EstimateTokens(rawLen)
	}
	switch v := input.(type) {
	case string:
		n := countText(e, v)
		if n < 1 {
			n = 1
		}
		return n
	case []any:
		var total int64
		for _, item := range v {
			switch x := item.(type) {
			case string:
				total += countText(e, x)
			case float64: // 已是 token id 数组：一个元素 = 一个 token
				total++
			case []any:
				total += int64(len(x))
			default:
				if b, err := json.Marshal(item); err == nil {
					total += EstimateTokens(len(b))
				}
			}
		}
		if total < 1 {
			total = 1
		}
		return total
	default:
		return EstimateTokens(rawLen)
	}
}

func (r *Relay) HandleEmbeddings(c *gin.Context) {
	t0 := r.Now()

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
		RequestID: requestID(c, false), Modality: invocation.ModalityEmbeddings,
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

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBodySize+1))
	if err != nil {
		relayErr(c, http.StatusBadRequest, "cannot read request body")
		return
	}
	if len(body) > maxRequestBodySize {
		relayErr(c, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	if engine := c.Param("engine"); engine != "" {
		obj, ok := strictObject(body)
		model, provided := obj["model"]
		if !ok || !nonblank(engine) || provided && model != engine {
			relayErr(c, http.StatusBadRequest, "engine and model must agree")
			return
		}
		obj["model"] = engine
		body, _ = json.Marshal(obj)
	}
	var req embeddingRequest
	if err := json.Unmarshal(body, &req); err != nil || req.Model == "" || req.Input == nil {
		relayErr(c, http.StatusBadRequest, "model and input are required")
		return
	}
	if !req.validate(c.Request.URL.Path) {
		relayErr(c, http.StatusBadRequest, "invalid embedding input, dimensions or encoding")
		return
	}
	if code, msg, ok := r.gateRelayKey(c.Request.Context(), key, c.ClientIP(), req.Model); !ok { // Key 精细管控（0012）
		relayErr(c, code, msg)
		return
	}
	if !r.modelAdmission(c, key, req.Model) {
		return
	}
	inv.Model = req.Model

	if !r.pinInbound(c, finish) {
		return
	}
	binding, bRule := r.peekHoldBillingRule(c.Request.Context(), key, req.Model)
	logContentEnabled := binding != nil && binding.EnableLogContent == 1
	var capturedReqContent, capturedUpstreamReqContent string
	if logContentEnabled {
		capturedReqContent = invocation.SanitizeLogContent(string(body), invocation.DefaultMaxLogContentBytes)
	}
	reqCat := inferInboundCategory(c.Request.URL.Path)
	reqPath := c.Request.URL.Path

	estIn := countEmbeddingsTokens(req.Input, len(body))
	groupRatio := r.prepareGroupRatio(key, inv, req.Model) // 一层+二层倍率（0011/0027），hold/capture 同值
	timeMult := decimal.NewFromInt(1)
	var price *ModelPrice
	var holdAmount decimal.Decimal
	if bRule != nil {
		timeMult = pricing.ResolveTimeMultiplierAt(bRule, r.Now(), cstZone)
		inv.BillingRulePID = bRule.PID
		holdAmount = computeInputTokenRuleHold(binding, bRule, estIn, groupRatio, timeMult)
	} else {
		var perr error
		price, perr = r.routePrice(c.Request.Context(), req.Model)
		if perr != nil {
			relayErr(c, http.StatusBadRequest, fmt.Sprintf("model %q is not available", req.Model))
			return
		}
		holdAmount = price.ChatCost(estIn, 0, 0).Mul(groupRatio)
	}
	var hold *ledger.Hold
	err = r.DB.Transaction(func(tx *gorm.DB) error {
		// 分片感知 hold：org 未分片(n≤1)时与 CreateHold 逐字一致（零回归），分片后按 RequestID 散列打散写热点。
		h, _, err := ledger.CreateHoldSharded(tx, key.OrgID, ledger.AccountUserCredit, inv.RequestID, ledger.HoldInput{
			IdempotencyKey: "emb:" + inv.RequestID, // 每请求唯一 16-hex（非时间戳，杜绝纳秒碰撞共用 hold）
			Amount:         holdAmount,
			RefType:        "usage",
			RefID:          req.Model,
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
		r.Log.Error("embeddings hold failed", "err", err)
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
	var plan embeddingPlan
	timer := retrievalTimer{start: t0}
	build := func(ctx context.Context, ch *Channel, credential string) (*http.Request, error) {
		fwd, routeErr := r.resolveForwardRuleForChannel(ctx, ch, req.Model, reqCat, reqPath)
		if routeErr != nil {
			return nil, routeErr
		}
		if fwd != nil {
			inv.ForwardRuleEID = fwd.EID
		} else {
			inv.ForwardRuleEID = ""
		}
		upBody, upModel := r.mappedRawBodyFor(ch, body, req.Model) // 模型映射（0009 + model_alias）
		var prepareErr error
		plan, upBody, prepareErr = req.prepare(ch, key.OrgID, upModel, upBody)
		if prepareErr != nil {
			return nil, prepareErr
		}
		upReq, err := buildForwardModeRequest(ctx, ch, fwd, credential, "application/json", upBody, func() (*http.Request, error) {
			return buildEmbeddingsRequest(ctx, ch, credential, upBody, upModel)
		})
		if err != nil {
			return nil, err
		}
		// 渠道级 header override（contract v2 作用域扩展）：自定义认证渠道可服务 embeddings
		applyHeaderOverrideForMode(upReq, ch.HeaderOverride, credential, ModeEmbeddings)
		if logContentEnabled {
			capturedUpstreamReqContent = snapshotUpstreamRequestBody(upReq)
		}
		return r.traceRetrieval(upReq, &timer), nil
	}
	defer closeForward(c)
	resp, ch, aborted := r.forwardWithFailover(c, inv, finish, forwardOpts{
		model: req.Model, key: key, hold: hold, unsupported: errEmbeddingsUnsupported, modality: "embeddings", logLabel: "embeddings", policy: resolveRoutePolicy(c, key), build: build,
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
	raw, inTokens, status := r.collectEmbeddings(&plan, key, c.MustGet(forwardKey).(*forwardAttempt), inv, resp.Request, raw)
	if status != 0 {
		if c.Request.Context().Err() != nil {
			status = 499
		}
		r.release(hold.ID)
		msg := "invalid embedding result"
		if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
			msg = "embedding batch temporarily unavailable"
			c.Header("Retry-After", "1")
		}
		finish(invocation.StatusUpstreamError, status, msg)
		if status != 499 {
			relayErr(c, status, msg)
		}
		return
	}
	r.retrievalParsed(inv, &timer, plan.count, plan.dimensions)
	inv.UsageSource = invocation.UsageSourceUpstream
	if plan.estimated {
		if !plan.split() {
			inTokens = estIn
		}
		inv.UsageSource = invocation.UsageSourceEstimated
		r.Log.Warn("embeddings usage missing from upstream, estimated", "model", req.Model)
	}

	c.Data(http.StatusOK, "application/json", raw)

	byok := r.byokFactor(ch, key.OrgID)
	binding, bRule, price, timeMult = r.settleBillingContext(ch, req.Model, bRule, timeMult, price, inv)
	var actual decimal.Decimal
	var billingDetail string
	effDisc := binding.EffectiveDiscount().Mul(groupRatio).Mul(byok)
	srcLabel := pricing.DiscountSourceLabel(binding, groupRatio, byok)
	unit := pricing.CurrencyUnit(r.DB)
	if bRule != nil {
		var ruleDetail string
		actual, ruleDetail = computeInputTokenRuleActual(binding, bRule, inTokens, groupRatio, byok, timeMult)
		billingDetail = pricing.FormatBillingDetail(ruleDetail, effDisc, srcLabel, holdAmount, actual, unit)
	} else {
		actual = price.ChatCost(inTokens, 0, 0).Mul(groupRatio).Mul(byok).Round(8) // BYOK 费率（0044，非 BYOK=1）
		billingDetail = pricing.FormatFallbackTokenDetail(inTokens, 0, 0, 0, 0, 0, 0, price.InputUSDPer1M, decimal.Zero, decimal.Zero, effDisc, srcLabel, holdAmount, actual, unit)
	}
	// 预留→实际对账（P0-3）：+(actual-hold) 落到真实 actual 并标记 settled（LIFO 先于退还 defer）
	defer func() {
		r.settleKeyQuota(context.Background(), key, holdAmount, actual)
		quotaSettled = true
	}()
	reason := fmt.Sprintf("embeddings model=%s in=%d ×%s", req.Model, inTokens, groupRatio)
	var overage = decimal.Zero
	if err := r.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		overage, err = ledger.SettleHoldExact(tx, hold.ID, actual, "usage", req.Model, reason)
		return err
	}); err != nil {
		r.Log.Error("EMBEDDINGS SETTLE FAILED — manual reconcile needed", "hold", hold.ID, "err", err)
	}
	if overage.IsPositive() {
		r.Log.Warn("embeddings overage beyond hold", "overage", overage)
	}

	inv.PromptTokens, inv.CostUSD = inTokens, actual
	inv.StatusCode = http.StatusOK
	fallbackUsage := fmt.Sprintf(`{"usage":{"prompt_tokens":%d,"total_tokens":%d}}`, inTokens, inTokens)
	r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedUpstreamReqContent, string(raw), false, billingDetail, fallbackUsage)
	finish(invocation.StatusSuccess, http.StatusOK, "")
}
