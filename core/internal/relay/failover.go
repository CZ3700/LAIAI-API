package relay

// forwardWithFailover：非 chat 模态（embeddings/rerank/images/images_edit/audio）共用的换渠道重试骨架
// （Adapter contract v2 第二期，商用迭代指令 §3.1；由 audioForward 泛化而来——此前五个 handler 各抄一份
// 逐字近似的 ~40 行循环）。收编 cachedChannels 快照 + pickFromSnapshot(健康分) + selectCredential(多 key)
// + 凭证解密 + build + clientFor(proxy/SSRF).Do + classifyUpstreamError 处置 + noteKeyFailure(禁 key) +
// exclude 换渠道 + 全失败释放 hold/透传上游错误。
//
import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
)

// Only locally constructed validation messages are safe to return. Never
// turn a transport or provider error string into a response body.
type relayInputError struct{ message string }

func (e *relayInputError) Error() string { return e.message }

// forwardOpts：一次非 chat 换渠道转发的模态参数。
type forwardOpts struct {
	dispatchClass  string
	eligible       func(*Channel) bool
	boundInput     int64
	model          string // 选路模型名（对外名）
	key            *identity.APIKey
	hold           *ledger.Hold // 提交时冻结的 hold（全失败时 release）
	unsupported    error        // build 返回它（==）→ 该 provider 不支持本模态，400 终止不换渠道
	modality       string       // 400 消息/finish brief 用："embeddings"/"rerank"/"audio"/"image generation"/"image editing"
	logLabel       string       // 日志前缀："embeddings"/"rerank"/"audio"/"images"/"image-edit"
	policy         string       // 路由策略（0043，resolveRoutePolicy 求解；空=order 默认加权随机）
	attemptTimeout time.Duration
	// build：为选定渠道 + 解密凭证构造上游请求（含 URL/鉴权/模型映射/header override）。
	// 返回 opts.unsupported → 400；其他错误 → 500 upstream request build failed。
	build func(ctx context.Context, ch *Channel, credential string) (*http.Request, error)
}

// forwardWithFailover：执行换渠道重试。返回 (resp, winCh, aborted)：
//   - aborted=true：已写完客户端响应 + finish + release，调用方**直接 return**（成功/失败均已收尾）。
//   - resp!=nil：winCh 上 2xx 成功，调用方继续做响应处理（strict 校验用 winCh）+ settle（hold 留给 settle）。
func (r *Relay) forwardWithFailover(c *gin.Context, inv *invocation.Invocation, finish func(string, int, string), o forwardOpts) (*http.Response, *Channel, bool) {
	var resp *http.Response
	exclude := map[uint64]bool{}
	failedSubs := map[uint64]bool{}
	var lastStatus int
	dispatched := dispatchedRoute(inv)
	wire := trackWire(c)
	var budget retryBudget
	budget.spec = attemptSpec{operation: o.modality, protocol: inv.Protocol, stream: inv.IsStream, model: o.model}
	if r.windows.Policy.StrictTPM || o.boundInput > 0 || o.modality == "embeddings" || o.modality == "rerank" {
		budget.tokens = &tokenWindow{key: o.key, model: o.model}
	}
	total := o.attemptTimeout
	if total <= 0 {
		total = upstreamTimeout
	}
	ctx := c.Request.Context()
	budget.start(ctx, total, r.dispatchLimit)
	effects := o.modality != "embeddings" && o.modality != "rerank"
	class := "interactive"
	if effects {
		class = "media"
	}
	class = cmp.Or(o.dispatchClass, class)
	handedOff := false
	defer func() {
		if !handedOff && budget.lease != nil {
			budget.lease.Close()
			budget.finishTrace()
			budget.circuit.Finish(CircuitCanceled)
		}
	}()

	snap, snapErr := r.requestRoute(c.Request.Context()) // 取一次预编译路由快照，maxAttempts 次重试复用（WS-2）
	cursor := newRouteCursor(r, o.key, snap, o.model, exclude, failedSubs, o.policy, nil, 0)
	cursor.spec, cursor.effects = budget.spec, effects
	// Admission skips are bounded by unique candidates, independent of the
	// transport retry budget. Reselect only from this frozen request view.
	for scan := 0; scan <= cursor.maxScans; scan++ {

		if snapErr != nil {
			break
		}
		ch, pickErr := cursor.next(ctx)
		budget.spec.routeTime = time.Now()
		if pickErr != nil {
			break
		}
		if o.eligible != nil && !o.eligible(ch) {
			cursor.fail(ch, 0, false)
			continue
		}
		if !budget.prepare(ctx, wire) {
			if lastStatus == 0 {
				lastStatus = http.StatusGatewayTimeout
			}
			break
		}
		inv.ChannelID, inv.Provider = ch.ID, ch.Provider
		inv.ChannelConfigID = ch.SelectedConfigID
		if ch.SelectedGroup != "" {
			inv.GroupName = ch.SelectedGroup
		}
		if usesOperationExtension(c, ch) {
			r.release(o.hold.ID)
			finish(invocation.StatusUpstreamError, http.StatusBadRequest, "unsupported adapter operation")
			relayErr(c, http.StatusBadRequest, "unsupported adapter operation")
			return nil, nil, true
		}
		credID, credEnc, credential, credOK := r.dispatchCredential(c.Request.Context(), ch, o.key.OrgID, 0, o.model) // 选 key（0034 Multi-key）
		if !credOK {
			r.Log.Error("channel has no usable credential", "channel", ch.ID)
			cursor.fail(ch, credID, true)
			dispatched.local = true
			lastStatus = http.StatusServiceUnavailable
			continue
		}
		attCtx, attCancel := context.WithDeadline(ctx, budget.deadline)
		upReq, e := o.build(r.credentialContext(attCtx, ch, credID), ch, credential)
		if e != nil {
			attCancel()
			// build 失败 = 请求不合法，不换渠道：释放 hold + 转译（unsupported→400，其余→500）。
			r.release(o.hold.ID)
			if inputErr, ok := e.(*relayInputError); ok {
				finish(invocation.StatusUpstreamError, http.StatusBadRequest, inputErr.message)
				relayErr(c, http.StatusBadRequest, inputErr.message)
				return nil, nil, true
			}
			if e == o.unsupported {
				finish(invocation.StatusUpstreamError, http.StatusBadRequest, "provider lacks "+o.modality)
				relayErr(c, http.StatusBadRequest, fmt.Sprintf("provider %q does not support %s", ch.Provider, o.modality))
				return nil, nil, true
			}
			finish(invocation.StatusUpstreamError, http.StatusInternalServerError, "upstream request build failed")
			relayErr(c, http.StatusInternalServerError, "upstream request build failed")
			return nil, nil, true
		}
		if budget.tokens != nil && !r.windows.Policy.StrictTPM {
			budget.tokens.estimate = cmp.Or(o.boundInput, max(1, (upReq.ContentLength+3)/4))
		}
		if allowed, skip := r.admitAttempt(ctx, o.key, ch, attemptCredential{credID, o.model, credEnc}, &budget, wire, upReq, inv.RequestID, class); !allowed {
			if upReq.Body != nil {
				_ = upReq.Body.Close()
			}
			attCancel()
			lastStatus = budget.status
			dispatched.local = budget.admissionDenied
			if skip {
				cursor.fail(ch, credID, budget.credentialDenied)
				continue
			}
			break
		}
		inv.Attempts = budget.calls
		dispatched = dispatchedRoute(inv)
		var sent bool
		resp, sent, e = r.sendChatRequest(ch, nil, credID, credEnc, upReq)
		budget.accountLimited = budget.recordCredentialResponse(ctx, r.DB, ch, credID, o.model, credEnc, resp)
		if e != nil || resp != nil && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
			rejected := resp != nil && resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408
			r.settleTokens(ctx, budget.tokens, 0, !sent || rejected)
		}
		if e != nil {
			firstTimedOut := context.Cause(upReq.Context()) == errFirstProgress
			budget.trace.fail(sent, 0, firstTimedOut || errors.Is(e, context.DeadlineExceeded), !sent && !firstTimedOut && budget.calls < budget.limit)
			budget.lease.Close()
			if firstTimedOut {
				attCancel()
				budget.circuit.Finish(CircuitFailure)
				r.observe(ch.ID, false)
				lastStatus = http.StatusGatewayTimeout
				inv.UpstreamErrorCode = "first_progress_timeout"
				break
			}
			attCancel()
			// 下游 ctx 取消（客户端断连）不是渠道故障，不喂健康分/熔断并终止（对抗 review 修，同 chat 主循环）
			if c.Request.Context().Err() != nil {
				budget.circuit.Finish(CircuitCanceled)
				r.release(o.hold.ID)
				finish(invocation.StatusUpstreamError, 499, "client disconnected")
				return nil, nil, true
			}
			r.Log.Warn(o.logLabel+" upstream unreachable", "channel", ch.ID, "sent", sent)
			r.observe(ch.ID, false)               // 健康分：网络不可达
			budget.circuit.Finish(CircuitFailure) // 熔断：不可达计一次
			cursor.fail(ch, 0, false)
			budget.transportFailure(sent)
			lastStatus = budget.status
			resp = nil
			if !budget.eligible(ctx, wire, 0) {
				break
			}
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			c.Set(forwardKey, &forwardAttempt{dispatch: budget.lease.Context, trace: budget.trace, tokens: budget.tokens, ch: ch, credID: credID, credentialEnc: credEnc, wire: wire, circuit: budget.circuit, release: budget.lease.Close})
			handedOff = true
			inv.UpstreamErrorCode = "" // 成功清前次失败尝试的错误码（对抗 review，同 chat 主循环）
			resp.Body = wrapBodyCancel(resp.Body, attCancel)
			return resp, ch, false // 成功：winCh=ch，hold 留给调用方 settle
		}
		errBody, truncated := readRejection(resp, attCancel)
		budget.lease.Close()
		if resp.StatusCode == 404 {
			r.markModelForProbe(ctx, ch, o.model)
		}
		disp := classifyUpstreamError(ch.Provider, resp.StatusCode, errBody)
		inv.UpstreamErrorCode = upstreamErrorCode(disp.Reason, errBody) // 排障闭环（0045）
		if truncated {
			inv.UpstreamErrorCode = "upstream_error_body_truncated"
		}
		budget.reject(ctx, r, resp, disp.replayCode, disp, effects)
		budget.trace.fail(true, resp.StatusCode, false, budget.eligible(ctx, wire, 0))
		if healthPenalty(disp, resp.StatusCode) && !(disp.DisableChannel && ch.SelectedConfigID != 0) {
			r.observe(ch.ID, false) // 健康分：仅渠道整体可靠性失败（5xx/429/硬故障）；渠道特有 4xx 不计
		}
		r.Log.Warn(o.logLabel+" upstream error", "channel", ch.ID, "status", resp.StatusCode,
			"disable", disp.DisableChannel, "retryable", disp.Retryable)
		if disp.DisableChannel {
			r.noteCredentialFailure(c.Request.Context(), ch, credID, disp.Reason, budget.circuit)
		}
		budget.circuit.Rejected(resp.StatusCode)
		lastStatus = budget.status
		resp = nil
		if !budget.eligible(ctx, wire, 0) {
			break
		}
		cursor.fail(ch, credID, disp.DisableChannel)
	}
	// 全失败：释放 hold 并转译响应
	r.release(o.hold.ID)
	if ctx.Err() != nil {
		finish(invocation.StatusUpstreamError, 499, "client disconnected")
		return nil, nil, true
	}
	budget.applyWait(c.Writer.Header())
	if lastStatus == 0 {
		finish(invocation.StatusNoChannel, http.StatusServiceUnavailable, "no upstream available")
		relayErr(c, http.StatusServiceUnavailable, "no upstream available for this model")
		return nil, nil, true
	}
	status, brief := dispatched.rejection(inv, lastStatus)
	finish(status, lastStatus, brief)
	writeUpstreamRejection(c, lastStatus, inv.UpstreamErrorCode)
	return nil, nil, true
}

const forwardKey = "relay.forward"

// Called by the handler, after body close and downstream delivery. Also
// handles a panic or early return between receiving 2xx and finishForward.
func closeForward(c *gin.Context) {
	if v, ok := c.Get(forwardKey); ok {
		a := v.(*forwardAttempt)
		a.circuit.Finish(CircuitCanceled)
		a.release()
		a.trace.release()
	}
}

type forwardAttempt struct {
	dispatch      context.Context
	trace         *attemptTrace
	tokens        *tokenWindow
	release       func()
	circuit       *CircuitPermit
	ch            *Channel
	credID        uint64
	credentialEnc string
	wire          *wireWriter
	done          bool

	// The protocol handler knows whether a committed byte was valid media
	// or an error envelope. Preserve this distinction at the common exit.
	delivery    string
	bodyWritten bool
	mediaErr    error
	chunkUsage  bool
}

// The caller validates the actual modality response, after the headers.
// A downstream write fault never contributes to upstream failure streaks.
func (r *Relay) finishForward(c *gin.Context, inv *invocation.Invocation, status string, code int) string {
	v, ok := c.Get(forwardKey)
	if !ok {
		return ""
	}
	a := v.(*forwardAttempt)
	if a.done {
		return ""
	}
	a.done = true
	if inv != nil && a.tokens != nil {
		r.settleTokens(c.Request.Context(), a.tokens, inv.PromptTokens+inv.CompletionTokens, status == invocation.StatusSuccess && inv.UsageSource == invocation.UsageSourceUpstream)
	}
	a.wire.idle()
	defer a.circuit.Finish(CircuitCanceled)
	if inv != nil && (inv.UpstreamErrorCode == "image_refused" || inv.UpstreamErrorCode == "image_pending") {
		state := "refused"
		if inv.UpstreamErrorCode == "image_pending" {
			state = "pending"
		}
		a.trace.complete(attemptResult{terminal: state, delivery: "none"}, code, 0, false)
		return "none"
	}
	clientErr := c.Request.Context().Err()
	var err error
	if status != invocation.StatusSuccess {
		err = a.mediaErr
		if err == nil {
			err = errInvalidOutput
		}
		if code == 499 || clientErr != nil {
			err = context.Canceled
		}
	} else if a.bodyWritten {
		clientErr = nil
	}
	result := resolveAttempt(usage{}, err, a.wire, clientErr)
	if a.delivery != "" && result.delivery != "failed" && result.delivery != "canceled" {
		result.delivery = a.delivery
	}
	if inv != nil && a.trace != nil {
		a.trace.row.Stream = inv.IsStream
		a.trace.complete(result, code, inv.CompletionTokens, a.chunkUsage || inv.UsageSource == invocation.UsageSourceUpstream)
	}
	if result.healthy() {
		r.enableChannelIfDisabled(a.ch)
		r.resetKeyFailures(a.credID)
		a.circuit.Finish(CircuitSuccess)
		if inv.FRTMs > 0 {
			r.observeFRT(a.ch.ID, float64(inv.FRTMs))
		}
	} else if result.terminal != "unknown" {
		r.observe(a.ch.ID, false)
		a.circuit.Finish(CircuitFailure)
	}
	return result.delivery
}
