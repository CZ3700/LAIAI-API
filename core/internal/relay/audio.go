package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/dberr"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 音频模态（gap P2-F）。两个 OpenAI 兼容端点：
//   /v1/audio/speech          —— TTS，JSON {model,input,voice}；按 input 字符数计价（SpeechCost）
//   /v1/audio/transcriptions  —— STT，multipart(file+model)；按次固定价（TranscriptionPerCall，时长不可靠）
// 资金语义与 image 同构：hold→capture 走 ledger，差额自动解冻。anthropic/gemini 不支持，回退报错。

var errAudioUnsupported = fmt.Errorf("relay: provider does not serve openai-compatible audio")

// audioUpstreamURL：音频端点查 (format×mode) 矩阵（contract v2，mode.go）。
// 返回 (url, authHeader, authValuePrefix, err)——保持既有调用方签名。
func audioUpstreamURL(ch *Channel, model, suffix string) (string, string, string, error) {
	var mode RelayMode
	switch suffix {
	case "speech":
		mode = ModeAudioSpeech
	case "transcriptions":
		mode = ModeAudioTranscriptions
	default: // translations
		mode = ModeAudioTranslations
	}
	spec, err := modeUpstreamSpec(ch, mode, model)
	if err != nil {
		return "", "", "", err
	}
	return spec.URL, spec.AuthHeader, spec.AuthPrefix, nil
}

// HandleAudioSpeech：POST /v1/audio/speech —— TTS。按输入字符数计价，响应为二进制音频透传。
func (r *Relay) HandleAudioSpeech(c *gin.Context) {
	t0 := r.Now()
	key, entry, ok := r.audioPreamble(c, t0)
	if !ok {
		return
	}
	defer entry.rejected()
	inv, finish := entry.inv, entry.finish
	inv.Modality = invocation.ModalityAudioSpeech

	body, err := readResponseBody(c.Request.Body, maxRequestBodySize)
	if err != nil {
		relayErr(c, http.StatusBadRequest, "cannot read request body")
		return
	}
	var req struct {
		Model     string `json:"model"`
		Input     string `json:"input"`
		ReqParams struct {
			Text string `json:"text"`
		} `json:"req_params"`
	}
	var reqMap map[string]any
	jerr := json.Unmarshal(body, &req)
	_ = json.Unmarshal(body, &reqMap)
	inboundResID := strings.TrimSpace(c.GetHeader("X-Api-Resource-Id"))
	req.Model = cmp.Or(strings.TrimSpace(req.Model), inboundResID)
	for _, selector := range c.Request.Header.Values("X-Api-Resource-Id") {
		if id := strings.TrimSpace(selector); id != "" && id != req.Model {
			relayErr(c, http.StatusBadRequest, "conflicting model and resource selectors")
			return
		}
	}
	inputText := extractInboundAudioText(reqMap)
	if jerr != nil || !utf8.Valid(body) || req.Model == "" || (strings.TrimSpace(inputText) == "" && !hasNonEmptyContentArray(reqMap)) {
		relayErr(c, http.StatusBadRequest, "model and input or content are required")
		return
	}
	inv.Model = req.Model
	if code, msg, gok := r.gateRelayKey(c.Request.Context(), key, c.ClientIP(), req.Model); !gok {
		relayErr(c, code, msg)
		return
	}
	if !r.modelAdmission(c, key, req.Model) {
		return
	}

	chars := int64(utf8.RuneCountInString(inputText))
	initialFeatures := extractArkAudioPreHoldFeatures(reqMap)
	events := strFromMap(reqMap, "stream_format") == "sse"
	check := func(ch *Channel, upstream, target string) *relayInputError {
		if !r.speechPriced(ch, req.Model, chars, &initialFeatures) {
			return &relayInputError{message: "pricing unavailable: speech requires a positive character, request or duration rate"}
		}
		if target == "volcengine_tts" {
			if problem := validateTTSOptions(reqMap); problem != nil {
				return problem
			}
		}
		output := strings.ToLower(speechOutputFormat(reqMap))
		if events || strings.HasSuffix(c.Request.URL.Path, "/sse") {
			output = "sse"
		}
		capability := mediaCapabilityFor(ch, key.OrgID, upstream, "audio-v1", "speech", "json", output)
		if limit := speechCharacterLimit(target, upstream, capability); limit > 0 && chars > int64(limit) {
			return audioLimitError(limit)
		}
		return nil
	}
	view := r.pinMode(c, key, finish, modeDemand{model: req.Model, mode: ModeAudioSpeech, check: check})
	if view == nil {
		return
	}
	binding, bRule := r.peekHoldBillingRule(c.Request.Context(), key, req.Model)
	logContentEnabled := r.beginCapture(c.Request.Context(), key, binding)
	var capturedReqContent, capturedUpstreamReqContent string
	if logContentEnabled {
		capturedReqContent = invocation.SanitizeLogContent(string(body), invocation.DefaultMaxLogContentBytes)
	}
	reqCat := inferInboundCategory(c.Request.URL.Path)
	reqPath := c.Request.URL.Path

	groupRatio := r.prepareGroupRatio(c.Request.Context(), view, key, inv, req.Model)
	timeMult := decimal.NewFromInt(1)
	var price *ModelPrice
	var cost decimal.Decimal
	if bRule != nil {
		timeMult = pricing.ResolveTimeMultiplierAt(bRule, r.Now(), cstZone)
		inv.BillingRulePID = bRule.PID
		cost, _ = computeAudioRuleCostWithFeatures(binding, bRule, chars, initialFeatures, groupRatio, timeMult)
		cost = applyPreDeductionFloor(binding, groupRatio, cost)
	} else {
		var perr error
		price, perr = r.routePrice(c.Request.Context(), req.Model)
		if perr != nil {
			relayErr(c, http.StatusBadRequest, fmt.Sprintf("model %q is not available", req.Model))
			return
		}
		if !price.TTSPer1KChars.IsPositive() {
			relayErr(c, http.StatusBadRequest, fmt.Sprintf("model %q is not priced for text-to-speech", req.Model))
			return
		}
		cost = price.SpeechCost(chars).Mul(groupRatio) // TTS 确定性计价：字符数已知，hold=capture
	}
	hold, ok := r.audioHold(c, key, req.Model, cost, finish)
	if !ok {
		return
	}
	// API Key 额度原子预留（P0-3）；无限额 key 跳过预锁
	quotaHold, quotaCode := r.reserveKeyQuota(key, hold.ID, cost)
	if quotaCode != 0 {
		rejectKeyQuota(c, quotaCode, finish)
		return
	}
	quotaSettled := false
	defer func() {
		if !quotaSettled {
			r.releaseKeyQuotaReservation(quotaHold)
		}
	}()

	// 上游请求构建器（带模型映射）
	var attempt speechAttempt
	defer func() { attempt.stop() }()
	preferMP3 := strings.HasSuffix(strings.TrimRight(strings.ToLower(reqPath), "/"), "/audio/speech")
	isNativeArkInbound := strings.HasPrefix(reqPath, "/api/")
	arkFeat := initialFeatures
	build := func(ctx context.Context, ch *Channel, cred string) (*http.Request, error) {
		fwd, routeErr := r.resolveForwardRuleForChannel(ctx, ch, req.Model, reqCat, reqPath)
		if routeErr != nil {
			return nil, routeErr
		}
		attempt.stop()
		attempt = speechAttempt{native: isNativeArkInbound, events: events}
		arkFeat = initialFeatures
		respFormat := speechOutputFormat(reqMap)
		if fwd != nil {
			inv.ForwardRuleEID = fwd.EID
		} else {
			inv.ForwardRuleEID = ""
		}
		upBody, upModel := r.mappedRawBodyFor(ch, body, req.Model)
		targetType := ""
		if fwd != nil {
			targetType = strings.ToLower(strings.TrimSpace(fwd.TargetType))
		}
		attempt.target = targetType
		isVolcTTS := targetType == "volcengine_tts"
		isVolcArkAudio := targetType == "volcengine_ark_audio"
		isVolcAudio10 := targetType == "volcengine_audio_gen"
		var upMap map[string]any
		if isVolcArkAudio || isVolcAudio10 || isVolcTTS {
			if json.Unmarshal(upBody, &upMap) != nil || !matchesSpeechText(upMap, inputText) || (inputText == "" && !isVolcArkAudio) {
				return nil, &relayInputError{message: "speech text is missing or conflicting"}
			}
		}
		switch {
		case isVolcArkAudio:
			builtBody, builtFmt, builtFeat, builtChars, bErr := buildVolcArkAudio15Body(upMap, upModel, preferMP3, upBody)
			if bErr != nil {
				if bad, ok := bErr.(*relayInputError); ok {
					return nil, bad
				}
				return nil, errAudioUnsupported
			}
			upBody = builtBody
			respFormat = builtFmt
			if !r.speechPriced(ch, req.Model, chars, &builtFeat) {
				return nil, &relayInputError{message: "pricing unavailable for the selected audio reference mode"}
			}
			arkFeat = builtFeat
			if builtChars != chars {
				return nil, &relayInputError{message: "conflicting generation text"}
			}
		case isVolcAudio10:
			var buildErr error
			upBody, respFormat, buildErr = buildVolcAudio10Body(upMap, upModel, upBody)
			if buildErr != nil {
				return nil, buildErr
			}
		case isVolcTTS:
			if problem := validateTTSOptions(upMap); problem != nil {
				return nil, problem
			}
			upBody, respFormat = buildVolcengineTTSBody(upMap, upBody)
		}
		attempt.format = strings.ToLower(respFormat)
		output := attempt.format
		if attempt.events || strings.HasSuffix(reqPath, "/sse") {
			output = "sse"
		}
		capability := mediaCapabilityFor(ch, key.OrgID, upModel, "audio-v1", "speech", "json", output)
		if limit := speechCharacterLimit(targetType, upModel, capability); limit > 0 && speechExceedsLimit(upBody, chars, limit) {
			return nil, audioLimitError(limit)
		}
		attempt.stream = capability != nil
		hr, e := buildForwardModeRequest(ctx, ch, fwd, cred, "application/json", upBody, func() (*http.Request, error) {
			if isNativeArkInbound && (strings.Contains(strings.ToLower(ch.BaseURL), "volces") || strings.Contains(strings.ToLower(upModel), "seed-audio")) {
				u, uerr := forward.JoinUpstreamURL(ch.BaseURL, "/api/v3/contents/generations")
				if uerr != nil {
					return nil, uerr
				}
				r, rerr := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(upBody))
				if rerr != nil {
					return nil, rerr
				}
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer "+cred)
				return r, nil
			}
			url, ah, av, uerr := audioUpstreamURL(ch, upModel, "speech")
			if uerr != nil {
				return nil, uerr
			}
			r, rerr := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(upBody))
			if rerr != nil {
				return nil, rerr
			}
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set(ah, av+cred)
			return r, nil
		})
		if e != nil {
			return nil, e
		}
		if (isVolcTTS || inboundResID != "") && hr.Header.Get("X-Api-Resource-Id") == "" {
			hr.Header.Set("X-Api-Resource-Id", upModel)
		}
		if isVolcTTS {
			if hr.Header.Get("X-Api-Request-Id") == "" {
				hr.Header.Set("X-Api-Request-Id", inv.RequestID)
			}
			hr.Header.Set("X-Control-Require-Usage-Tokens-Return", "*")
		}
		// 渠道级 header override（contract v2 作用域扩展）
		applyHeaderOverrideForMode(hr, ch.HeaderOverride, cred, ModeAudioSpeech)
		if logContentEnabled {
			capturedUpstreamReqContent = snapshotUpstreamRequestBody(hr)
		}
		return attempt.bind(hr, r.speechRuntime(ch, t0, nil).firstProgress), nil
	}
	var attBudget time.Duration
	if isNativeArkInbound || strings.Contains(strings.ToLower(req.Model), "seed-audio-1-5") || strings.Contains(strings.ToLower(req.Model), "seed-audio-1.5") {
		attBudget = volcArkAudioAttemptTimeout
	}
	defer closeForward(c)
	resp, winCh, ferr := r.forwardWithFailover(c, inv, finish, forwardOpts{
		model: req.Model, key: key, hold: hold, unsupported: errAudioUnsupported, modality: "audio", logLabel: "audio", policy: resolveRoutePolicy(c, key), attemptTimeout: attBudget, build: build,
	})
	if ferr {
		return
	}
	if attempt.headers != nil {
		attempt.headers.Stop()
	}
	if rid := resp.Header.Get("x-request-id"); rid != "" {
		inv.UpstreamRequestID = rid
	}
	inv.FRTMs = int(r.Now().Sub(t0).Milliseconds())
	delivered, deliveryErr := r.deliverSpeech(c, resp, winCh, &attempt, inv, &arkFeat, t0)
	inv.IsStream = delivered.stream
	if deliveryErr != nil {
		a := c.MustGet(forwardKey).(*forwardAttempt)
		a.mediaErr = deliveryErr
		if delivered.emitted == 0 {
			a.delivery = "none"
		}
		r.release(hold.ID)
		code, brief := speechError(c, deliveryErr)
		finish(invocation.StatusUpstreamError, code, brief)
		return
	}
	// BYOK 费率（0044）：命中自有渠道按费率结算（非 BYOK=1，actual==cost 原语义不变）
	byok := r.byokFactor(winCh, key.OrgID)
	winBinding, winRule, winPrice, winTM := r.settleBillingContext(winCh, req.Model, bRule, timeMult, price, inv)
	settleCost := cost
	var ruleDetail string
	effDisc := winBinding.EffectiveDiscount().Mul(groupRatio).Mul(byok)
	if winRule != nil {
		settleCost, ruleDetail = computeAudioRuleCostWithFeatures(winBinding, winRule, chars, arkFeat, groupRatio, winTM)
	} else if winPrice != nil && winPrice.TTSPer1KChars.IsPositive() {
		settleCost = winPrice.SpeechCost(chars).Mul(groupRatio)
		ruleDetail = fmt.Sprintf("语音计费 -> (%d字符 * %s/千字符 * %s倍率)", chars, winPrice.TTSPer1KChars.String(), effDisc.StringFixed(2))
	}
	actual := settleCost.Mul(byok).Round(8)
	billingDetail := pricing.FormatBillingDetail(ruleDetail, effDisc, pricing.DiscountSourceLabel(winBinding, groupRatio, byok), cost, actual, pricing.CurrencyUnit(r.DB))
	r.audioSettle(c, key, req.Model, hold, actual, fmt.Sprintf("tts model=%s chars=%d ×%s", req.Model, chars, groupRatio))
	r.settleKeyQuota(context.Background(), quotaHold, actual)
	quotaSettled = true
	inv.PromptTokens = chars // 字符数记入 prompt 槽（语义：计价单位量）
	inv.CostUSD = actual
	inv.StatusCode = http.StatusOK
	respForLog := ""
	if logContentEnabled {
		respForLog = fmt.Sprintf(`{"content_type":%q,"bytes":%d}`, delivered.contentType, delivered.bytes)
		if strings.Contains(delivered.contentType, "json") {
			respForLog = string(delivered.pending)
		}
	}
	r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedUpstreamReqContent, respForLog, inv.IsStream, billingDetail, buildCountUsageJSON(chars, 0))
	finish(invocation.StatusSuccess, http.StatusOK, "")
}

// HandleAudioTranscription：POST /v1/audio/transcriptions —— STT 转写。
func (r *Relay) HandleAudioTranscription(c *gin.Context) { r.sttHandler(c, "transcriptions") }

// HandleAudioTranslation：POST /v1/audio/translations —— STT 翻译到英文（D1）。
// 与转写同款流程/计价（TranscriptionPerCall），仅上游端点后缀不同。
func (r *Relay) HandleAudioTranslation(c *gin.Context) { r.sttHandler(c, "translations") }

// Use the same immutable route view for eligibility, retries and billing.
// A channel override wins over legacy pricing, including when incompatible.
func (r *Relay) speechPriced(ch *Channel, model string, chars int64, feat *pricing.ExtractedFeatures) bool {
	_, rule := r.resolveBillingRuleForChannel(ch, model)
	if rule != nil {
		if !rule.SupportsSpeech() {
			return false
		}
		if feat == nil {
			return true // Catalog only. The selected mode is checked at dispatch.
		}
		unit := decimal.NewFromInt(1)
		cost, _ := computeAudioRuleCostWithFeatures(nil, rule, chars, *feat, unit, unit)
		return cost.IsPositive()
	}
	if ch == nil || ch.routeView == nil {
		return false
	}
	price := ch.routeView.catalog.prices[model]
	return (feat == nil || chars > 0) && price != nil && price.TTSPer1KChars.IsPositive()
}

func (r *Relay) transcriptionPriced(ch *Channel, model string) bool {
	_, rule := r.resolveBillingRuleForChannel(ch, model)
	if rule != nil {
		return rule.SupportsTranscription()
	}
	if ch == nil || ch.routeView == nil {
		return false
	}
	price := ch.routeView.catalog.prices[model]
	return price != nil && price.TranscriptionPerCall.IsPositive()
}

// sttHandler handles multipart transcription and translation at a per-call price.
func (r *Relay) sttHandler(c *gin.Context, suffix string) {
	t0 := r.Now()
	key, entry, ok := r.audioPreamble(c, t0)
	if !ok {
		return
	}
	defer entry.rejected()
	inv, finish := entry.inv, entry.finish
	inv.Modality = invocation.ModalityAudioSTT

	body, err := readResponseBody(c.Request.Body, maxRequestBodySize)
	if err != nil {
		relayErr(c, http.StatusBadRequest, "cannot read request body")
		return
	}
	ctHeader := c.GetHeader("Content-Type")
	model, format, valid := speechForm(body, ctHeader)
	if !valid {
		relayErr(c, http.StatusBadRequest, "multipart form with a model field is required")
		return
	}
	inv.Model = model
	if code, msg, gok := r.gateRelayKey(c.Request.Context(), key, c.ClientIP(), model); !gok {
		relayErr(c, code, msg)
		return
	}
	if !r.modelAdmission(c, key, model) {
		return
	}
	hoMode := ModeAudioTranscriptions
	if suffix == "translations" {
		hoMode = ModeAudioTranslations
	}
	check := func(ch *Channel, actual, _ string) *relayInputError {
		if !supportedTranscription(ch, key.OrgID, actual, suffix, format) {
			return &relayInputError{message: "unsupported audio response_format for this model"}
		}
		if !r.transcriptionPriced(ch, model) {
			return &relayInputError{message: "pricing unavailable: transcription requires a positive per-request rate"}
		}
		return nil
	}
	view := r.pinMode(c, key, finish, modeDemand{model: model, mode: hoMode, check: check})
	if view == nil {
		return
	}
	binding, bRule := r.peekHoldBillingRule(c.Request.Context(), key, model)
	logContentEnabled := r.beginCapture(c.Request.Context(), key, binding)
	var capturedReqContent string
	if logContentEnabled {
		capturedReqContent = fmt.Sprintf(`{"model":%q,"content_type":%q,"bytes":%d}`, model, ctHeader, len(body))
	}
	reqCat := inferInboundCategory(c.Request.URL.Path)
	reqPath := c.Request.URL.Path

	groupRatio := r.prepareGroupRatio(c.Request.Context(), view, key, inv, model)
	timeMult := decimal.NewFromInt(1)
	var price *ModelPrice
	var cost decimal.Decimal
	if bRule != nil {
		timeMult = pricing.ResolveTimeMultiplierAt(bRule, r.Now(), cstZone)
		inv.BillingRulePID = bRule.PID
		cost, _ = computeAudioRuleCost(binding, bRule, 0, groupRatio, timeMult)
		cost = applyPreDeductionFloor(binding, groupRatio, cost)
	} else {
		var perr error
		price, perr = r.routePrice(c.Request.Context(), model)
		if perr != nil {
			relayErr(c, http.StatusBadRequest, fmt.Sprintf("model %q is not available", model))
			return
		}
		if !price.TranscriptionPerCall.IsPositive() {
			relayErr(c, http.StatusBadRequest, fmt.Sprintf("model %q is not priced for transcription", model))
			return
		}
		cost = price.TranscriptionPerCall.Mul(groupRatio) // 按次固定，hold=capture
	}
	hold, ok := r.audioHold(c, key, model, cost, finish)
	if !ok {
		return
	}
	// API Key 额度原子预留（P0-3）；无限额 key 跳过预锁
	quotaHold, quotaCode := r.reserveKeyQuota(key, hold.ID, cost)
	if quotaCode != 0 {
		rejectKeyQuota(c, quotaCode, finish)
		return
	}
	quotaSettled := false
	defer func() {
		if !quotaSettled {
			r.releaseKeyQuotaReservation(quotaHold)
		}
	}()

	// P2-11：应用渠道模型映射——URL 用上游名（Azure deployment 形态），multipart 的 model
	// 字段也重写为上游名（OpenAI 兼容 STT 模型在表单字段里）。无映射时原样透传。
	build := func(ctx context.Context, ch *Channel, cred string) (*http.Request, error) {
		fwd, routeErr := r.resolveForwardRuleForChannel(ctx, ch, model, reqCat, reqPath)
		if routeErr != nil {
			return nil, routeErr
		}
		if fwd != nil {
			inv.ForwardRuleEID = fwd.EID
		} else {
			inv.ForwardRuleEID = ""
		}
		actual := r.ResolveUpstreamModel(ch, model)
		if problem := check(ch, actual, ""); problem != nil {
			return nil, problem
		}
		upBody, upCT := mappedMultipartWithUpstream(body, ctHeader, model, actual)
		hr, e := buildForwardModeRequest(ctx, ch, fwd, cred, upCT, upBody, func() (*http.Request, error) {
			url, ah, av, uerr := audioUpstreamURL(ch, actual, suffix)
			if uerr != nil {
				return nil, uerr
			}
			r, rerr := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(upBody))
			if rerr != nil {
				return nil, rerr
			}
			r.Header.Set("Content-Type", upCT) // 映射后用新 boundary；无映射则原 boundary
			r.Header.Set(ah, av+cred)
			return r, nil
		})
		if e != nil {
			return nil, e
		}
		// 渠道级 header override（contract v2 作用域扩展）：multipart 模态 Content-Type 防御性跳过
		applyHeaderOverrideForMode(hr, ch.HeaderOverride, cred, hoMode)
		return hr, nil
	}
	defer closeForward(c)
	resp, winCh, ferr := r.forwardWithFailover(c, inv, finish, forwardOpts{
		model: model, key: key, hold: hold, unsupported: errAudioUnsupported, modality: "audio", logLabel: "audio", policy: resolveRoutePolicy(c, key), build: build,
	})
	if ferr {
		return
	}
	responseBody := wrapCompressedBody(resp)
	defer responseBody.Close()
	if rid := resp.Header.Get("x-request-id"); rid != "" {
		inv.UpstreamRequestID = rid
	}
	inv.FRTMs = int(r.Now().Sub(t0).Milliseconds())
	raw, err := readResponseBody(responseBody, maxJSONResponseBytes)
	if err != nil {
		r.release(hold.ID)
		finish(invocation.StatusUpstreamError, http.StatusBadGateway, "upstream response body unreadable")
		relayErr(c, http.StatusBadGateway, "upstream read failed")
		return
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = map[string]string{"json": "application/json", "verbose_json": "application/json", "vtt": "text/vtt", "text": "text/plain", "srt": "application/x-subrip"}[format]
	}
	if !validTranscription(raw, ct, format) {
		r.release(hold.ID)
		finish(invocation.StatusUpstreamError, http.StatusBadGateway, "invalid transcription format")
		relayErr(c, http.StatusBadGateway, "invalid upstream audio transcription")
		return
	}
	c.Data(http.StatusOK, ct, raw)

	// BYOK 费率（0044）：命中自有渠道按费率结算（非 BYOK=1，actual==cost 原语义不变）
	byok := r.byokFactor(winCh, key.OrgID)
	winBinding, winRule, winPrice, winTM := r.settleBillingContext(winCh, model, bRule, timeMult, price, inv)
	settleCost := cost
	var ruleDetail string
	effDisc := winBinding.EffectiveDiscount().Mul(groupRatio).Mul(byok)
	if winRule != nil {
		settleCost, ruleDetail = computeAudioRuleCost(winBinding, winRule, 0, groupRatio, winTM)
	} else if winPrice != nil && winPrice.TranscriptionPerCall.IsPositive() {
		settleCost = winPrice.TranscriptionPerCall.Mul(groupRatio)
		ruleDetail = fmt.Sprintf("按次计费 -> (1次 * %s单价 * %s倍率)", winPrice.TranscriptionPerCall.String(), effDisc.StringFixed(2))
	}
	actual := settleCost.Mul(byok).Round(8)
	billingDetail := pricing.FormatBillingDetail(ruleDetail, effDisc, pricing.DiscountSourceLabel(winBinding, groupRatio, byok), cost, actual, pricing.CurrencyUnit(r.DB))
	r.audioSettle(c, key, model, hold, actual, fmt.Sprintf("%s model=%s ×%s", suffix, model, groupRatio))
	r.settleKeyQuota(context.Background(), quotaHold, actual)
	quotaSettled = true
	inv.CostUSD = actual
	inv.StatusCode = http.StatusOK
	r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedReqContent, string(raw), false, billingDetail, buildCountUsageJSON(inv.PromptTokens, inv.CompletionTokens))
	finish(invocation.StatusSuccess, http.StatusOK, "")
}

// —— 音频处理共用件 ——

// audioPreamble：auth + invocation 初始化 + finish 闭包（与 images 同构）。
func (r *Relay) audioPreamble(c *gin.Context, t0 time.Time) (*identity.APIKey, *requestLog, bool) {
	rawKey := ExtractAPIKey(c)
	if rawKey == "" {
		relayErr(c, http.StatusUnauthorized, "missing api key")
		return nil, nil, false
	}
	key, err := r.VerifyAPIKey(c.Request.Context(), rawKey)
	if err != nil {
		relayErr(c, http.StatusUnauthorized, "invalid api key")
		return nil, nil, false
	}
	return key, r.authenticatedLog(c, key, "", "", true, t0), true
}

// audioHold：建 hold（余额不足/失败已转译响应）。
func (r *Relay) audioHold(c *gin.Context, key *identity.APIKey, model string, amount decimal.Decimal, finish func(string, int, string)) (*ledger.Hold, bool) {
	var hold *ledger.Hold
	err := dberr.RetryTransaction(r.DB, func(tx *gorm.DB) error {
		reqID := c.Writer.Header().Get("X-Request-Id")
		// 分片感知 hold：org 未分片(n≤1)时与 CreateHold 逐字一致（零回归），分片后按 RequestID 散列打散写热点。
		h, _, e := ledger.CreateHoldSharded(tx, key.OrgID, ledger.AccountUserCredit, reqID, ledger.HoldInput{
			IdempotencyKey: "audio:" + reqID, // 每请求唯一 16-hex（非时间戳，杜绝纳秒碰撞共用 hold）
			Amount:         amount, RefType: "usage", RefID: model,
		})
		hold = h
		return e
	})
	if err != nil {
		if errors.Is(err, ledger.ErrInsufficientBalance) {
			finish(invocation.StatusInsufficientBalance, http.StatusPaymentRequired, "insufficient balance")
			relayErr(c, http.StatusPaymentRequired, "insufficient balance")
			return nil, false
		}
		r.Log.Error("audio hold failed", "err", err)
		relayErr(c, http.StatusInternalServerError, "billing error")
		return nil, false
	}
	return hold, true
}

// audioSettle 使用实际渠道的费用结算，释放预扣中超出实扣的部分。
// 注意：per-key 额度统计不在此处——调用方用 P0-3 的 reserve(cost)+quotaSettled 记账，避免双计。
func (r *Relay) audioSettle(c *gin.Context, key *identity.APIKey, model string, hold *ledger.Hold, cost decimal.Decimal, reason string) {
	_ = c
	if err := dberr.RetryCompletionTransaction(r.DB, func(tx *gorm.DB) error {
		_, e := ledger.SettleHoldExact(tx, hold.ID, cost, "usage", model, reason)
		return e
	}); err != nil {
		r.Log.Error("AUDIO SETTLE FAILED — manual reconcile needed", "hold", hold.ID, "err", err)
	}
}

// multipartField：从 multipart body 提取某个非文件表单字段值（用于取 transcription 的 model）。
// 解析失败/无该字段返回 ""。只读 boundary 解析，不消费原始 body（调用方仍持原 body 透传）。
func multipartField(body []byte, contentType, field string) string {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	boundary := params["boundary"]
	if boundary == "" {
		return ""
	}
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, e := mr.NextPart()
		if e != nil {
			return ""
		}
		if part.FormName() == field && part.FileName() == "" {
			val, _ := io.ReadAll(io.LimitReader(part, 1<<16))
			return strings.TrimSpace(string(val))
		}
		_ = part.Close()
	}
}

// mappedMultipartBody：渠道对该模型有映射时，重写 multipart 的 model 字段为上游名，
// 其余 part（含音频文件）原样复制并保留 header，用新 boundary 重新编码；返回新 body 与
// 新 Content-Type。无映射/解析失败 → 原样返回（不破坏透传）。修复 P2-11：STT 模型映射缺失。
func (r *Relay) mappedMultipartBody(ch *Channel, body []byte, contentType, platformModel string) ([]byte, string) {
	return mappedMultipartWithUpstream(body, contentType, platformModel, r.ResolveUpstreamModel(ch, platformModel))
}

func mappedMultipartBody(ch *Channel, body []byte, contentType, platformModel string) ([]byte, string) {
	return mappedMultipartWithUpstream(body, contentType, platformModel, ch.UpstreamModel(platformModel))
}

func mappedMultipartWithUpstream(body []byte, contentType, platformModel, upstream string) ([]byte, string) {
	if upstream == "" || upstream == platformModel {
		return body, contentType // 无映射，原样透传
	}
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return body, contentType
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for {
		p, e := mr.NextRawPart()
		if e == io.EOF {
			break
		}
		if e != nil {
			return body, contentType // 解析失败，回退原样透传
		}
		if p.FormName() == "model" && p.FileName() == "" {
			_ = p.Close()
			if w, we := mw.CreatePart(p.Header); we != nil {
				return body, contentType
			} else if _, we := io.WriteString(w, upstream); we != nil {
				return body, contentType
			}
			continue
		}
		w, we := mw.CreatePart(p.Header) // 保留 Content-Disposition/Content-Type（文件名等）
		if we == nil {
			_, we = io.Copy(w, p)
		}
		_ = p.Close()
		if we != nil {
			return body, contentType
		}
	}
	if mw.Close() != nil {
		return body, contentType
	}
	return buf.Bytes(), mw.FormDataContentType()
}
