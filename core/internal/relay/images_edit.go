package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// D1-b：图生图（/v1/images/edits）与变体（/v1/images/variations）。multipart(image[+mask]+prompt+n+model)，
// 与 /images/generations 同款 ImageUSD 按张计价/hold/对账/换渠道重试；仅上游端点后缀与请求体（multipart）不同。

// imageUpstreamURL：images 编辑/变体端点查 (format×mode) 矩阵（contract v2，mode.go）。
// 返回 (url, authHeader, authValuePrefix, err)——保持既有调用方签名。
func imageUpstreamURL(ch *Channel, model, suffix string) (string, string, string, error) {
	mode := ModeImagesEdits
	if suffix == "variations" {
		mode = ModeImagesVariations
	}
	spec, err := modeUpstreamSpec(ch, mode, model)
	if err != nil {
		return "", "", "", err
	}
	return spec.URL, spec.AuthHeader, spec.AuthPrefix, nil
}

// HandleImageEdits：POST /v1/images/edits —— 图生图编辑（multipart）。
func (r *Relay) HandleImageEdits(c *gin.Context) { r.imageMultipartHandler(c, "edits") }

// HandleImageVariations：POST /v1/images/variations —— 图像变体（multipart）。
func (r *Relay) HandleImageVariations(c *gin.Context) { r.imageMultipartHandler(c, "variations") }

// imageMultipartHandler：edits/variations 共用实现（multipart 输入，按返回张数 ImageUSD 计价）。
func (r *Relay) imageMultipartHandler(c *gin.Context, suffix string) {
	t0 := r.Now()
	rdb := r.DB.WithContext(c.Request.Context())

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
	inv := &invocation.Invocation{OrgID: key.OrgID, UserID: key.UserID, APIKeyID: key.ID, RequestID: newTaskRequestID(), Modality: invocation.ModalityImage}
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

	// Entitlements 功能门（P0-2）：与生成共用 FeatureImages 开关。
	if ent, eerr := identity.LoadEntitlements(rdb, key.OrgID); eerr == nil && !ent.FeatureImages {
		finish("forbidden", http.StatusForbidden, "image editing disabled")
		relayErr(c, http.StatusForbidden, "image editing is not enabled for this organization")
		return
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBodySize))
	if err != nil {
		relayErr(c, http.StatusBadRequest, "cannot read request body")
		return
	}
	ctHeader := c.GetHeader("Content-Type")
	isJSONEdit := suffix == "edits" && strings.Contains(strings.ToLower(ctHeader), "application/json")
	var (
		model  string
		n      = 1
		rawMap map[string]any
	)
	if isJSONEdit {
		if err := json.Unmarshal(body, &rawMap); err != nil || rawMap == nil {
			relayErr(c, http.StatusBadRequest, "invalid json request body")
			return
		}
		model = strFromMap(rawMap, "model")
		if model == "" || countImageRefs(rawMap) == 0 {
			relayErr(c, http.StatusBadRequest, "model and image are required")
			return
		}
		if nv := numFromAny(rawMap["n"]); nv > 0 {
			n = nv
		}
	} else {
		model = multipartField(body, ctHeader, "model")
		if model == "" {
			relayErr(c, http.StatusBadRequest, "multipart form with a model field is required")
			return
		}
		if ns := multipartField(body, ctHeader, "n"); ns != "" {
			if v, e := strconv.Atoi(ns); e == nil && v > 0 {
				n = v
			}
		}
	}
	if n > 10 { // 同生成：防按张 hold 被恶意撑爆
		relayErr(c, http.StatusBadRequest, "n must be between 1 and 10")
		return
	}
	if code, msg, ok := r.gateRelayKey(c.Request.Context(), key, c.ClientIP(), model); !ok {
		relayErr(c, code, msg)
		return
	}
	if ok, _ := r.allowModelRate(key.OrgID, model); !ok {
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
		if isJSONEdit {
			capturedReqContent = invocation.SanitizeLogContent(string(body), invocation.DefaultMaxLogContentBytes)
		} else {
			capturedReqContent = fmt.Sprintf(`{"model":%q,"content_type":%q,"bytes":%d}`, model, ctHeader, len(body))
		}
	}
	reqPath := c.Request.URL.Path
	peekFwd := r.resolveForwardRule(c.Request.Context(), model, "图片", reqPath)
	if peekFwd != nil {
		inv.ForwardRuleEID = peekFwd.EID
	}

	groupRatio := r.prepareGroupRatio(key, inv, model)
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
			relayErr(c, http.StatusBadRequest, fmt.Sprintf("model %q is not priced for image generation", model))
			return
		}
		holdAmount = price.ImageUSD.Mul(decimal.NewFromInt(int64(n))).Mul(groupRatio)
	}

	var hold *ledger.Hold
	err = r.DB.Transaction(func(tx *gorm.DB) error {
		// 分片感知 hold：org 未分片(n≤1)时与 CreateHold 逐字一致（零回归），分片后按 RequestID 散列打散写热点。
		h, _, e := ledger.CreateHoldSharded(tx, key.OrgID, ledger.AccountUserCredit, inv.RequestID, ledger.HoldInput{
			IdempotencyKey: "imgedit:" + inv.RequestID,
			Amount:         holdAmount, RefType: "usage", RefID: model,
		})
		hold = h
		return e
	})
	if err != nil {
		if errors.Is(err, ledger.ErrInsufficientBalance) {
			finish(invocation.StatusInsufficientBalance, http.StatusPaymentRequired, "insufficient balance")
			relayErr(c, http.StatusPaymentRequired, "insufficient balance")
			return
		}
		r.Log.Error("image-edit hold failed", "err", err)
		relayErr(c, http.StatusInternalServerError, "billing error")
		return
	}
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
	hoMode := ModeImagesEdits
	if suffix == "variations" {
		hoMode = ModeImagesVariations
	}
	build := func(ctx context.Context, ch *Channel, cred string) (*http.Request, error) {
		fwd, routeErr := r.resolveForwardRuleForChannel(ctx, ch, model, "图片", reqPath)
		if routeErr != nil {
			return nil, routeErr
		}
		if fwd != nil && strings.HasSuffix(fwd.UpstreamPath, "/images/generations") {
			fCopy := *fwd
			fCopy.UpstreamPath = strings.TrimSuffix(fwd.UpstreamPath, "/images/generations") + "/images/" + suffix
			fwd = &fCopy
		}
		if fwd != nil {
			inv.ForwardRuleEID = fwd.EID
		} else {
			inv.ForwardRuleEID = ""
		}
		var upBody []byte
		var upCT string
		if isJSONEdit {
			upBody, _ = r.mappedRawBodyFor(ch, body, model)
			upCT = "application/json"
		} else {
			upBody, upCT = r.mappedMultipartBody(ch, body, ctHeader, model) // 重写 multipart 的 model 字段
		}
		upReq, berr := buildForwardModeRequest(ctx, ch, fwd, cred, upCT, upBody, func() (*http.Request, error) {
			url, ah, av, uerr := imageUpstreamURL(ch, r.ResolveUpstreamModel(ch, model), suffix)
			if uerr != nil {
				// 任意 URL 构造失败=该 provider 不支持图像编辑→400（保真旧语义，不依赖 mode.go 不变量）。
				return nil, errImagesUnsupported
			}
			req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(upBody))
			if rerr != nil {
				return nil, rerr
			}
			req.Header.Set("Content-Type", upCT)
			req.Header.Set(ah, av+cred)
			return req, nil
		})
		if berr != nil {
			return nil, berr
		}
		// 渠道级 header override（contract v2 作用域扩展）：multipart 模态 Content-Type 防御性跳过
		applyHeaderOverrideForMode(upReq, ch.HeaderOverride, cred, hoMode)
		if logContentEnabled {
			if isJSONEdit {
				capturedUpstreamReqContent = snapshotUpstreamRequestBody(upReq)
			} else {
				capturedUpstreamReqContent = capturedReqContent
			}
		}
		return upReq, nil
	}
	defer closeForward(c)
	resp, ch, aborted := r.forwardWithFailover(c, inv, finish, forwardOpts{
		model: model, key: key, hold: hold, unsupported: errImagesUnsupported, modality: "image editing", logLabel: "image-edit", policy: resolveRoutePolicy(c, key), build: build,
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
	raw, rerr := readResponseBody(responseBody, maxJSONResponseBytes)
	if rerr != nil {
		r.release(hold.ID)
		finish(invocation.StatusUpstreamError, http.StatusBadGateway, "upstream response body unreadable")
		relayErr(c, http.StatusBadGateway, "upstream read failed")
		return
	}
	inv.FRTMs = int(r.Now().Sub(t0).Milliseconds())

	// 按实际返回张数结算；解析失败按请求张数收（保守 + 日志）
	var parsed struct {
		Data []json.RawMessage `json:"data"`
	}
	actualN := n
	inv.UsageSource = invocation.UsageSourceUpstream
	if e := json.Unmarshal(raw, &parsed); e == nil && len(parsed.Data) > 0 {
		actualN = min(len(parsed.Data), n)
	} else {
		inv.UsageSource = invocation.UsageSourceEstimated
		r.Log.Warn("image-edit response without data array, charged by requested n", "model", model)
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
	defer func() {
		r.settleKeyQuota(context.Background(), key, holdAmount, actual)
		quotaSettled = true
	}()
	reason := fmt.Sprintf("images-%s model=%s n=%d ×%s", suffix, model, actualN, groupRatio)
	billingDetail := pricing.FormatBillingDetail(ruleDetail, effDisc, pricing.DiscountSourceLabel(binding, groupRatio, byok), holdAmount, actual, pricing.CurrencyUnit(r.DB))
	if err := r.DB.Transaction(func(tx *gorm.DB) error {
		_, e := ledger.SettleHoldExact(tx, hold.ID, actual, "usage", model, reason)
		return e
	}); err != nil {
		r.Log.Error("IMAGE-EDIT SETTLE FAILED — manual reconcile needed", "hold", hold.ID, "err", err)
	}
	inv.CompletionTokens = int64(actualN)
	inv.CostUSD = actual
	inv.StatusCode = http.StatusOK
	r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedUpstreamReqContent, string(raw), false, billingDetail, buildCountUsageJSON(0, int64(actualN)))
	finish(invocation.StatusSuccess, http.StatusOK, "")
}
