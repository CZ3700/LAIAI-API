package relay

// Realtime WebSocket relay（商用迭代指令 §3.9；设计 §4.4）。知识移植自 New API
// relay/channel/openai/relay-openai.go（协议/计费/生命周期知识，禁止照抄架构）。
//
// /v1/realtime?model=... 双向 WS 网关：客户端 OpenAI Realtime SDK 直连 → 我方透传帧到上游
// （OpenAI/Azure）→ 按上游 response.done 的权威 usage 逐轮计费。
//
// 计费（新资金模型，红线不破）：不开整会话 hold（时长/用量无上界）。建连预检余额；每个
// response.done 一次 capture（CreateHoldSharded+SettleHoldExact 同事务，走唯一写余额点，
// 幂等键 rt:<reqID>:<seq>）；余额不足回写 error 事件 + 拆连。断连/上游断/心跳超时都有明确
// 日志 + 结算路径。**v1 只认上游权威 usage**（不做本地估算 fallback→杜绝 New API 的双算 +
// flush race）：未走到 response.done 的中断响应不计费（bounded 少收，安全）。

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Realtime 可调超时（导出供测试缩短，与 StreamChunkTimeout 同款）。
var (
	RealtimeDialTimeout = 15 * time.Second
	RealtimePingPeriod  = 20 * time.Second
	RealtimeIdleTimeout = 60 * time.Second // 无消息/无 pong 超过此值判假死（心跳保活刷新）
	// RealtimeWriteWait：单帧写超时（对抗 review CONFIRMED HIGH）——对端只写不读把 TCP 发送缓冲填满时，
	// 无写截止的 WriteMessage 会永久阻塞→泵 goroutine 卡死→绕过 idle/ctx 收敛→goroutine+FD 泄漏（DoS）。
	RealtimeWriteWait  = 10 * time.Second
	RealtimeMaxSession = 30 * time.Minute // 会话硬上限（防健康 idle 会话零计费长驻，收口 DoS 面）
	realtimeReadLimit  = int64(2 << 20)   // 单帧上限 2MB（音频 base64 帧较大）
)

// writeRealtimeFrame：带写截止的数据帧写——写阻塞（对端不读）在 RealtimeWriteWait 后报错，交由
// 调用方当作断连收敛，绝不永久卡死。
func writeRealtimeFrame(conn *websocket.Conn, mt int, msg []byte) error {
	_ = conn.SetWriteDeadline(time.Now().Add(RealtimeWriteWait))
	return conn.WriteMessage(mt, msg)
}

// AzureRealtimeAPIVersion：Azure realtime 默认 api-version（渠道级覆盖留待扩展）。
const AzureRealtimeAPIVersion = "2025-04-01-preview"

var realtimeUpgrader = websocket.Upgrader{
	Subprotocols:    []string{"realtime"}, // 只回 realtime，绝不回 openai-insecure-api-key.*（含 key）
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// CheckOrigin：realtime 走 Bearer/子协议 key 鉴权（非 cookie），CSRF 面为零；放行跨域连接
	// 让浏览器 SDK 可用。鉴权在 upgrade 前已做（HandleRealtime）。
	CheckOrigin: func(*http.Request) bool { return true },
}

// A verified terminal can arrive just before a disconnect. Allow one short
// independent settlement attempt and retain numeric evidence if it times out.
const (
	realtimeSettlementTimeout = 500 * time.Millisecond
	realtimeReadbackTimeout   = 900 * time.Millisecond
	realtimeSettlementLimit   = realtimeSettlementTimeout + realtimeReadbackTimeout
	realtimeCommitLimit       = realtimeSettlementLimit - 100*time.Millisecond
)

var errRealtimeQuota = errors.New("realtime: quota exhausted")

type pendingRealtimeSettlement struct {
	Stage       string          `json:"stage"`
	Cause       string          `json:"cause"`
	Readbacks   int             `json:"readbacks,omitempty"`
	Turn        int             `json:"turn"`
	Sequence    int             `json:"sequence"`
	TextIn      int64           `json:"text_in"`
	TextOut     int64           `json:"text_out"`
	AudioIn     int64           `json:"audio_in"`
	AudioOut    int64           `json:"audio_out"`
	Cached      int64           `json:"cached"`
	ExpectedUSD decimal.Decimal `json:"expected_usd"`
}

// realtimeSession：一次会话的计费/记录上下文。
type realtimeSession struct {
	recheck  func(ctx context.Context) error
	orgID    uint64
	keyID    uint64
	pending  *pendingRealtimeSettlement
	reqID    string
	model    string
	upstream string // 上游模型名（映射后）
	price    *ModelPrice
	ratio    decimal.Decimal
	seq      int             // response.done 计数（幂等键序号）
	total    RealtimeUsage   // 会话累计 usage（日志/记录用）
	cost     decimal.Decimal // 会话累计实收
}

// realtimeAuthKey：从 Sec-WebSocket-Protocol 的 openai-insecure-api-key.<sk> 段抽平台 key
// （浏览器 ws 无法自定义 header 的标准做法），否则回退 Authorization: Bearer。
func realtimeAuthKey(c *gin.Context) string {
	for _, proto := range websocket.Subprotocols(c.Request) {
		if k, ok := strings.CutPrefix(proto, "openai-insecure-api-key."); ok && k != "" {
			return k
		}
	}
	if auth := c.GetHeader("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return ""
}

// HandleRealtime：GET /v1/realtime?model=... —— Realtime WS 网关。
func (r *Relay) HandleRealtime(c *gin.Context) {
	t0 := r.Now()
	// 1. 鉴权（upgrade 前——失败走普通 HTTP 401，不 upgrade）
	rawKey := realtimeAuthKey(c)
	if rawKey == "" {
		relayErr(c, http.StatusUnauthorized, "missing api key")
		return
	}
	key, err := r.VerifyAPIKey(c.Request.Context(), rawKey)
	if err != nil {
		relayErr(c, http.StatusUnauthorized, "invalid api key")
		return
	}
	entry := r.authenticatedLog(c, key, invocation.ModalityRealtime, "realtime", false, t0)
	defer entry.rejected()
	model := c.Query("model")
	entry.inv.IsStream, entry.inv.Model = true, model
	if model == "" {
		relayErr(c, http.StatusBadRequest, "model query param is required")
		return
	}
	if code, msg, ok := r.validateKey(key, c.ClientIP(), model); !ok {
		relayErr(c, code, msg)
		return
	}
	// A socket is not itself an inference. Each response (including VAD)
	// consumes one request in beginRealtimeTurn.
	if code := r.checkRealtimePolicy(key); code != 0 {
		relayErr(c, code, "realtime requires an available rate policy without strict token bounds")
		return
	}
	view := r.pinInbound(c, nil)
	if view == nil {
		return
	}
	price, err := r.routePrice(c.Request.Context(), model)
	if err != nil {
		relayErr(c, http.StatusBadRequest, "model "+model+" is not available")
		return
	}
	// fail-closed（对抗 review CONFIRMED）：realtime 音频是 dominant 成本，未配音频价绝不放行——
	// 否则音频按文本价漏收 10-20×（红线4）。运营须显式配 audio_input/audio_output 价。
	if !price.RealtimeAudioPriced() {
		relayErr(c, http.StatusBadRequest, "model "+model+" is not priced for realtime audio (set audio_input_usd_per_1m and audio_output_usd_per_1m)")
		return
	}
	// 2. 建连预检余额（正余额门槛；不开整会话 hold）
	avail, err := ledger.OrgAvailable(r.DB, key.OrgID, ledger.AccountUserCredit)
	if err != nil || !avail.IsPositive() {
		relayErr(c, http.StatusPaymentRequired, "insufficient balance")
		return
	}
	// 3. 选渠道 + 凭证（realtime 用分组路由选路，不喂健康分）
	ch, err := r.PickRoutedChannel(c.Request.Context(), key, model, 0, nil, nil)
	if err != nil {
		relayErr(c, http.StatusServiceUnavailable, "no upstream available for this model")
		return
	}
	credID, credEnc, credential, ok := r.dispatchCredential(c.Request.Context(), ch, key.OrgID, 0, model)
	if !ok || usesExtension(ch) || ValidateDispatchCredential(c.Request.Context(), r.DB, ch, key.OrgID, credID, model, credEnc) != nil {
		relayErr(c, http.StatusServiceUnavailable, "upstream configuration error")
		return
	}

	sess := &realtimeSession{
		recheck: func(ctx context.Context) error {
			return ValidateDispatchCredential(ctx, r.DB, ch, key.OrgID, credID, model, credEnc)
		},
		orgID: key.OrgID, keyID: key.ID, reqID: entry.inv.RequestID, model: model,
		upstream: r.ResolveUpstreamModel(ch, model), price: price,
		ratio: r.prepareGroupRatio(c.Request.Context(), view, key, nil, model), cost: decimal.Zero,
	}

	// 4. 先拨上游（失败则不 upgrade 客户端，直接 HTTP 502——比 upgrade 后再关体验好）
	lease, code := r.AcquireDispatchLease(c.Request.Context(), ch, key.OrgID, sess.reqID, 1, "ws")
	if code != 0 {
		c.Header("Retry-After", "1")
		relayErr(c, code, "realtime capacity unavailable")
		return
	}
	defer lease.Close()
	if err := r.CheckDispatch(lease.Context, key, ch); err != nil {
		relayErr(c, 503, "route unavailable")
		return
	}
	permit, _, err := r.AdmitTarget(lease.Context, ch)
	if err != nil || permit == nil {
		relayErr(c, http.StatusServiceUnavailable, "realtime target unavailable")
		return
	}
	defer permit.Finish(CircuitCanceled)
	var source CredentialDispatch
	if source.Validate(lease.Context, r.DB, ch, key.OrgID, credID, model, credEnc) != nil {
		relayErr(c, http.StatusServiceUnavailable, "upstream configuration error")
		return
	}
	entry.inv.ChannelID, entry.inv.Provider, entry.inv.ChannelConfigID, entry.inv.Attempts = ch.ID, ch.Provider, ch.SelectedConfigID, 1
	upConn, handshake, err := r.dialRealtimeUpstream(lease.Context, ch, credential, sess.upstream)
	if handshake != nil {
		source.Record(c.Request.Context(), r.DB, ch, credID, model, credEnc, handshake)
		if handshake.Body != nil {
			_ = handshake.Body.Close()
		}
	}
	if err != nil {
		if handshake != nil && handshake.StatusCode == http.StatusUnauthorized && ch.SelectedConfigID != 0 {
			r.noteCredentialFailure(c.Request.Context(), ch, credID, "realtime credential rejected", permit)
			permit.Rejected(handshake.StatusCode)
		} else if lease.Context.Err() == nil {
			permit.Finish(CircuitFailure)
		}
		r.Log.Warn("realtime handshake failed", "req", sess.reqID, "channel", ch.ID, "side", "upstream")
		relayErr(c, http.StatusBadGateway, "upstream realtime unavailable")
		return
	}
	defer upConn.Close()

	// 5. upgrade 客户端
	clientConn, err := realtimeUpgrader.Upgrade(c.Writer, c.Request, http.Header{"X-Request-Id": {sess.reqID}})
	if err != nil {
		r.Log.Warn("realtime handshake failed", "req", sess.reqID, "channel", ch.ID, "side", "client")
		return // Upgrade 已写错误响应
	}
	entry.done = true // The session emits its own aggregate, including every turn.
	defer clientConn.Close()
	releaseHandshake(c)

	r.Log.Info("realtime session opened", "req", sess.reqID, "org", sess.orgID, "model", model, "channel", ch.ID)

	// 6. 双向泵（含心跳/超时），阻塞至任一端关闭
	turns := newRealtimeTurns(r, sess, key, ch)
	cause := r.pumpRealtime(lease.Context, clientConn, upConn, turns)

	// 7. 会话终态：记 Invocation（脱敏，只 usage 数字）+ 日志（明确断连原因）
	result, invStatus, invCode := turns.close(cause)
	switch result {
	case "completed":
		permit.Finish(CircuitSuccess)
		r.enableChannelIfDisabled(ch)
		r.resetKeyFailures(credID)
	case "failed", "unknown":
		if sess.pending == nil {
			permit.Finish(CircuitFailure)
			r.observe(ch.ID, false)
		}
	}
	if r.Rec == nil {
		r.metrics.missingLogs.Add(1)
	} else {
		rtPrompt := sess.total.TextInput + sess.total.AudioInput
		rtCompletion := sess.total.TextOutput + sess.total.AudioOutput
		rtUsagePayload := map[string]any{
			"prompt_tokens":     rtPrompt,
			"completion_tokens": rtCompletion,
			"total_tokens":      rtPrompt + rtCompletion,
		}
		if sess.total.AudioInput > 0 {
			rtUsagePayload["prompt_tokens_details"] = map[string]any{"audio_tokens": sess.total.AudioInput}
		}
		if sess.total.AudioOutput > 0 {
			rtUsagePayload["completion_tokens_details"] = map[string]any{"audio_tokens": sess.total.AudioOutput}
		}
		content := map[string]any{"usage": rtUsagePayload}
		if len(turns.incomplete) > 0 {
			content["incomplete_turns"] = turns.incomplete
		}
		if len(turns.cancelledTurns) > 0 {
			content["cancelled_turns"] = turns.cancelledTurns
		}
		brief, source := "", ""
		if sess.seq > 0 {
			source = invocation.UsageSourceUpstream
		}
		if sess.pending != nil {
			brief = "billing_unknown"
			content["pending_settlement"] = sess.pending
		}
		var rtPending *invocation.InvocationContent
		if b, err := json.Marshal(content); err == nil {
			rtPending = &invocation.InvocationContent{
				RequestID:       sess.reqID,
				ResponseContent: string(b),
			}
		}
		r.Rec.Record(&invocation.Invocation{
			OrgID: key.OrgID, UserID: key.UserID, APIKeyID: key.ID,
			RequestID: sess.reqID, Model: model, Modality: invocation.ModalityRealtime,
			ChannelID: ch.ID, Provider: ch.Provider,
			Status: invStatus, StatusCode: invCode, Attempts: turns.next, ErrorBrief: brief,
			IsStream: true, FinishReason: result, Protocol: "realtime", CachedTokens: sess.total.CachedInput,
			PromptTokens:     rtPrompt,
			CompletionTokens: rtCompletion,
			CostUSD:          sess.cost, UsageSource: source,
			DurationMs:     int(r.Now().Sub(t0).Milliseconds()),
			PendingContent: rtPending,
		})
	}
	r.Log.Info("realtime session closed", "req", sess.reqID, "cause", cause,
		"status", result, "code", invCode, "cost", sess.cost.String(), "turns", turns.next, "duplicates", turns.duplicates, "unknown", turns.unknown)
}

// dialRealtimeUpstream：按 (OpenAI|Azure) 分叉构 wss URL + 鉴权头，带超时 + 渠道 proxy 拨号。
func (r *Relay) dialRealtimeUpstream(ctx context.Context, ch *Channel, credential, upModel string) (*websocket.Conn, *http.Response, error) {
	base := strings.TrimRight(ch.BaseURL, "/")
	wsURL := strings.Replace(strings.Replace(base, "https://", "wss://", 1), "http://", "ws://", 1)
	header := http.Header{}
	family := channelAdapterFamily(ch)
	esc := url.QueryEscape(upModel) // 模型名进 URL query 前转义（host 已 pin ch.BaseURL，纯防御）
	if family == "azure" {
		// Azure：/openai/realtime?deployment=<映射后模型>&api-version=；api-key 头
		wsURL += "/openai/realtime?deployment=" + esc + "&api-version=" + AzureRealtimeAPIVersion
		header.Set("api-key", credential)
	} else {
		// OpenAI 兼容：/realtime?model=；openai-beta + Bearer（后端直连 header 式，非子协议）
		wsURL += "/realtime?model=" + esc
		header.Set("Authorization", "Bearer "+credential)
		header.Set("OpenAI-Beta", "realtime=v1")
	}
	// 渠道级 header override（{{credential}} 占位；自定义认证上游）——复用 chat 同款
	applyHeaderOverride(&http.Request{Header: header}, ch.HeaderOverride, credential)

	dialer := &websocket.Dialer{
		HandshakeTimeout: RealtimeDialTimeout,
		Proxy:            wsProxyFor(ch), // 补 New API 缺口：wss 拨号支持渠道代理
	}
	dctx, cancel := context.WithTimeout(ctx, RealtimeDialTimeout)
	defer cancel()
	return dialer.DialContext(dctx, wsURL, header)
}

// Both sockets have exactly one data writer. Cancel before closing either
// socket, and wait for both readers plus the heartbeat before releasing leases.
func (r *Relay) pumpRealtime(parent context.Context, client, upstream *websocket.Conn, turns *realtimeTurns) string {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var once sync.Once
	var cause string
	stop := func(reason string) {
		once.Do(func() {
			cause = reason
			cancel()
			_ = client.Close()
			_ = upstream.Close()
		})
	}
	turns.stop = stop
	idle, ping, maxSession := RealtimeIdleTimeout, RealtimePingPeriod, RealtimeMaxSession
	refresh := func(conn *websocket.Conn) { _ = conn.SetReadDeadline(time.Now().Add(idle)) }
	for _, conn := range []*websocket.Conn{client, upstream} {
		conn.SetReadLimit(realtimeReadLimit)
		refresh(conn)
		conn.SetPongHandler(func(string) error { refresh(conn); return nil })
	}
	pump := func(src, dst *websocket.Conn, side, target string) {
		for {
			mt, b, err := src.ReadMessage()
			if err != nil {
				stop(classifyWSClose(err, side))
				return
			}
			refresh(src)
			if mt == websocket.TextMessage {
				reason := turns.accept(ctx, b, src == upstream)
				if reason != "" {
					// Only upstream→client may write data to the client. A
					// concurrent admission rejection uses a control frame.
					switch reason {
					case "billing_insufficient":
						writeRealtimeError(client, "insufficient balance or key quota")
					case "billing_unknown":
						deadline := time.Now().Add(min(RealtimeWriteWait, 100*time.Millisecond))
						_ = client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseInternalServerErr, reason), deadline)
					default:
						_ = client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, reason), time.Now().Add(RealtimeWriteWait))
					}
					stop(reason)
					return
				}
			}
			err = writeRealtimeFrame(dst, mt, b)
			if src == upstream && mt == websocket.TextMessage {
				turns.written(err == nil)
			}
			if err != nil {
				stop(target + "_write_failed")
				return
			}
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() { pump(client, upstream, "client", "upstream") })
	wg.Go(func() { pump(upstream, client, "upstream", "client") })
	wg.Go(func() {
		ticker := time.NewTicker(ping)
		timer := time.NewTimer(maxSession)
		defer ticker.Stop()
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				stop("client_context_done")
				return
			case <-timer.C:
				stop("max_session_duration")
				return
			case <-ticker.C:
				deadline := time.Now().Add(min(RealtimeWriteWait, 5*time.Second))
				if client.WriteControl(websocket.PingMessage, nil, deadline) != nil {
					stop("client_write_failed")
					return
				}
				if upstream.WriteControl(websocket.PingMessage, nil, deadline) != nil {
					stop("upstream_write_failed")
					return
				}
			}
		}
	})
	wg.Wait()
	return cause
}

// chargeRealtimeTurn：一轮 response.done 的 capture。CreateHoldSharded+SettleHoldExact 同事务
// （走唯一写余额点 applyBalanceDelta，红线1；幂等键 rt:<reqID>:<seq> 是这里的幂等闸，红线2）。
// 余额不足冒泡 ErrInsufficientBalance。
func (r *Relay) chargeRealtimeTurn(parent context.Context, sess *realtimeSession, turn int, u RealtimeUsage) error {
	sess.seq++
	// 累计（日志/记录）
	sess.total.TextInput += u.TextInput
	sess.total.TextOutput += u.TextOutput
	sess.total.AudioInput += u.AudioInput
	sess.total.AudioOutput += u.AudioOutput
	sess.total.CachedInput += u.CachedInput
	// Round(8) 对齐 DECIMAL(20,8) 存储口径（对抗 review CONFIRMED LOW）：cost 保留全精度时
	// MySQL 上 hold.amount 存值会被 ROUND(,8) 截断，破坏"hold==settle"等式→overage 分支 RowsAffected=0
	// →误报 insufficient 拆连；<0.5e-8 的微额 round 到 0 held 同样误报。Round 后内存与存储一致。
	cost := sess.price.RealtimeCost(u).Mul(sess.ratio).Round(8)
	if !cost.IsPositive() {
		return nil // 该轮无计费 token（如纯 session.update 触发的空 done）
	}
	idem := "rt:" + sess.reqID + ":" + itoa(sess.seq)
	// pgx uses the BeginTx context while waiting for COMMIT. A slow
	// acknowledgement must not cancel a completed transaction body at
	// the statement deadline. Share the old total budget with readback.
	start := time.Now()
	limit, stop := context.WithDeadline(context.WithoutCancel(parent), start.Add(realtimeSettlementLimit))
	defer stop()
	writeUntil := start.Add(realtimeSettlementTimeout)
	ctx, cancel := context.WithDeadline(limit, writeUntil)
	defer cancel()
	commitCtx, endTx := context.WithDeadline(limit, start.Add(realtimeCommitLimit))
	defer endTx()
	stopWriteTimeout := context.AfterFunc(ctx, endTx)
	defer stopWriteTimeout()
	stage := "begin"
	var receipt *ledger.Hold
	readyToCommit := func(h *ledger.Hold) error {
		if !stopWriteTimeout() || ctx.Err() != nil || !time.Now().Before(writeUntil) {
			return context.DeadlineExceeded
		}
		stage, receipt = "commit", h
		return nil
	}
	err := r.DB.WithContext(commitCtx).Transaction(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		// Lock first, charge only after the idempotency check. A replay may
		// arrive after the original charge exhausted the key's allowance.
		stage = "key_lock"
		exists, err := identity.LockKeyQuotaForOrg(tx, sess.orgID, sess.keyID)
		if err != nil {
			return err
		}
		stage = "hold"
		h, already, err := ledger.CreateHoldSharded(tx, sess.orgID, ledger.AccountUserCredit, sess.reqID, ledger.HoldInput{
			IdempotencyKey: idem, Amount: cost, RefType: "realtime", RefID: sess.reqID,
		})
		if err != nil {
			return err
		}
		stage = "account"
		if err := checkCreditAccount(tx, sess.orgID, h.AccountID); err != nil {
			return err
		}
		if already {
			stage = "replay"
			if !realtimeReceiptMatches(tx, sess, h, idem, cost) {
				return errors.New("realtime: inconsistent prior settlement")
			}
			// A replay cannot consume either the balance or key quota twice.
			return readyToCommit(h)
		}
		stage = "quota"
		if !exists {
			return identity.ErrKeyInvalid
		}
		// No deferred write-behind for realtime, even for unrestricted keys.
		// Key quota and the journal must commit or roll back together.
		ok, err := identity.ReserveKeyQuotaForOrg(tx, sess.orgID, sess.keyID, cost, r.Now())
		if err != nil {
			return err
		}
		if !ok {
			return errRealtimeQuota
		}
		stage = "capture"
		if _, err = ledger.SettleHoldExact(tx, h.ID, cost, "realtime", sess.reqID, "realtime turn "+itoa(sess.seq)); err != nil {
			return err
		}
		return readyToCommit(h)
	})
	if errors.Is(err, ledger.ErrAccountBinding) {
		stage = "account"
	} else if stage == "hold" && errors.Is(err, ledger.ErrInsufficientBalance) {
		// Opening this session required an existing, funded credit account.
		// The reservation path may provision a zero row on a cache miss.
		// Check after rollback, when that provisional row can no longer
		// disguise a missing account as an ordinary balance shortfall.
		var credit ledger.Account
		check := r.DB.WithContext(ctx).Select("id").
			Where("org_id = ? AND type = ?", sess.orgID, ledger.AccountUserCredit).
			Take(&credit)
		if check.Error != nil {
			ledger.InvalidateOrgMetaCache(r.DB, sess.orgID)
			stage, err = "account", check.Error
		}
	}
	cause := "storage"
	deadline := ctx
	if receipt != nil {
		deadline = commitCtx
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(deadline.Err(), context.DeadlineExceeded) {
		cause = "timeout"
	}
	var readbacks int
	if err != nil && receipt != nil {
		var confirmed bool
		confirmed, readbacks = r.awaitRealtimeCommit(limit, sess, receipt, idem, cost)
		if confirmed {
			err = nil
		}
	}
	if err == nil {
		sess.cost = sess.cost.Add(cost)
	} else if !errors.Is(err, ledger.ErrInsufficientBalance) && !errors.Is(err, errRealtimeQuota) {
		sess.pending = &pendingRealtimeSettlement{
			Stage: stage, Cause: cause, Readbacks: readbacks,
			Turn: turn, Sequence: sess.seq, ExpectedUSD: cost,
			TextIn: u.TextInput, TextOut: u.TextOutput, AudioIn: u.AudioInput, AudioOut: u.AudioOutput, Cached: u.CachedInput,
		}
		r.Log.Warn("realtime settlement pending reconciliation", "req", sess.reqID, "turn", turn, "sequence", sess.seq,
			"stage", stage, "cause", cause, "readbacks", readbacks,
			"text_in", u.TextInput, "text_out", u.TextOutput, "audio_in", u.AudioInput, "audio_out", u.AudioOutput, "cached", u.CachedInput,
			"expected_usd", cost.String())
	}
	return err
}

// The first primary snapshot can precede the end of an ambiguous COMMIT.
// Read new snapshots under a single independent deadline. Never run the
// transaction twice, even when all probes fail or the client disconnects.
func (r *Relay) awaitRealtimeCommit(parent context.Context, sess *realtimeSession, h *ledger.Hold, idem string, cost decimal.Decimal) (bool, int) {
	ctx, cancel := context.WithTimeout(parent, realtimeReadbackTimeout)
	defer cancel()
	reads := 0
	for _, wait := range [...]time.Duration{0, 20, 80, 200, 350} {
		if wait != 0 {
			select {
			case <-ctx.Done():
				return false, reads
			case <-time.After(wait * time.Millisecond):
			}
		}
		if ctx.Err() != nil {
			break
		}
		reads++
		if r.confirmRealtimeCommit(ctx, sess, h, idem, cost) {
			return true, reads
		}
	}
	return false, reads
}

// The transaction body finished but its COMMIT reply was lost. Only the
// original hold and matching capture entry on the primary are affirmative
// evidence. Failure to read them is never permission to send or charge again.
func (r *Relay) confirmRealtimeCommit(parent context.Context, sess *realtimeSession, h *ledger.Hold, idem string, cost decimal.Decimal) bool {
	ctx, cancel := context.WithTimeout(parent, 200*time.Millisecond)
	defer cancel()
	return realtimeReceiptMatches(r.DB.WithContext(ctx), sess, h, idem, cost)
}

// Identical replays and lost COMMIT acknowledgements require the same
// evidence. Replays must read it inside the transaction holding the key.
func realtimeReceiptMatches(db *gorm.DB, sess *realtimeSession, h *ledger.Hold, idem string, cost decimal.Decimal) bool {
	var n int64
	err := db.Table("ledger_holds AS h").
		Joins("JOIN ledger_accounts AS a ON a.id=h.account_id").
		Joins("JOIN ledger_journal AS j ON j.hold_id=h.id AND j.account_id=a.id AND j.ref_type=h.ref_type AND j.ref_id=h.ref_id").
		Where("a.org_id=? AND a.type=? AND a.id=?", sess.orgID, ledger.AccountUserCredit, h.AccountID).
		Where("h.id=? AND h.idempotency_key=? AND h.ref_type='realtime' AND h.ref_id=?", h.ID, idem, sess.reqID).
		Where("h.status=? AND h.amount=? AND h.captured_amount=?", ledger.HoldCaptured, cost, cost).
		Where("j.idempotency_key=? AND j.kind=? AND j.delta=?", "capture:"+strconv.FormatUint(h.ID, 10), ledger.KindCapture, cost.Neg()).
		Count(&n).Error
	return err == nil && n == 1
}

// A count of zero is a report. Null, duplicate or malformed counts must
// not be silently converted to a zero-valued integral field.
type realtimeCount struct {
	n   int64
	set bool
}

func (v *realtimeCount) UnmarshalJSON(raw []byte) error {
	if v.set {
		return errInvalidOutput
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n < 0 {
		return errInvalidOutput
	}
	v.n, v.set = n, true
	return nil
}

func (v realtimeCount) agrees(n int64) bool { return !v.set || v.n == n }

// Only provider-reported modalities justify a text/audio price split. An
// explicit aggregate zero also has exactly one possible allocation.
func parseRealtimeDone(msg []byte) (RealtimeUsage, bool) {
	type details struct {
		Text   realtimeCount `json:"text_tokens"`
		Audio  realtimeCount `json:"audio_tokens"`
		Cached realtimeCount `json:"cached_tokens"`
		Image  realtimeCount `json:"image_tokens"`
	}
	var ev struct {
		Type     string `json:"type"`
		Response struct {
			Usage *struct {
				Input  realtimeCount `json:"input_tokens"`
				Output realtimeCount `json:"output_tokens"`
				Total  realtimeCount `json:"total_tokens"`
				In     details       `json:"input_token_details"`
				Out    details       `json:"output_token_details"`
			} `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal(msg, &ev) != nil || ev.Type != "response.done" || ev.Response.Usage == nil {
		return RealtimeUsage{}, false
	}
	d := ev.Response.Usage
	if d.In.Image.n != 0 || d.Out.Image.n != 0 || d.Out.Cached.n != 0 {
		return RealtimeUsage{}, false
	}
	u := RealtimeUsage{
		TextInput: d.In.Text.n, AudioInput: d.In.Audio.n, CachedInput: d.In.Cached.n,
		TextOutput: d.Out.Text.n, AudioOutput: d.Out.Audio.n,
	}
	if !u.valid() {
		return RealtimeUsage{}, false
	}
	input, output := u.TextInput+u.AudioInput, u.TextOutput+u.AudioOutput
	if !d.Input.agrees(input) || !d.Output.agrees(output) || !d.Total.agrees(input+output) {
		return RealtimeUsage{}, false
	}
	return u, d.In.Text.set || d.In.Audio.set || d.Out.Text.set || d.Out.Audio.set ||
		d.Total.set || d.Input.set && d.Output.set
}

// writeRealtimeError：按 Realtime 协议回写 error 事件（补 New API 缺口——不静默关闭）。带写截止。
func writeRealtimeError(conn *websocket.Conn, msg string) {
	b, _ := json.Marshal(gin.H{"type": "error", "error": gin.H{"type": "laiai_error", "message": msg}})
	_ = writeRealtimeFrame(conn, websocket.TextMessage, b)
}

// classifyWSClose：断连原因分类（明确日志——验收项）。正常关闭与异常/超时区分。
func classifyWSClose(err error, side string) string {
	if errors.Is(err, websocket.ErrReadLimit) {
		return side + "_message_too_large"
	}
	if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
		return side + "_closed"
	}
	// Gorilla reports a TCP EOF without a close frame as 1006. Keep its
	// transport cause separate until both pumps have drained.
	var ce *websocket.CloseError
	if side == "client" && errors.As(err, &ce) && ce.Code == websocket.CloseAbnormalClosure && ce.Text == io.ErrUnexpectedEOF.Error() {
		return "client_eof"
	}
	if e, ok := err.(net.Error); ok && e.Timeout() {
		return side + "_idle_timeout" // 心跳超时（假死）——补 New API 缺口
	}
	return side + "_read_error"
}

func itoa(n int) string { return strconv.Itoa(n) }

// wsProxyFor：ws 拨号代理——渠道配了 proxy 用它，否则回退环境代理（与 HTTP 路径口径一致）。
func wsProxyFor(ch *Channel) func(*http.Request) (*url.URL, error) {
	if ch.Proxy != "" {
		if pu, err := url.Parse(ch.Proxy); err == nil && pu.Host != "" {
			return http.ProxyURL(pu)
		}
	}
	return http.ProxyFromEnvironment
}
