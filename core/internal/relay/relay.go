package relay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/dberr"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	defaultMaxTokens       = 4096
	maxOutputTokensCeiling = 1 << 20 // 1M：max_tokens 上限（审查 L-2），远超任何真实模型上下文
	maxCompletionChoices   = 128     // n 的 hold 上限（与 OpenAI n 上限一致），防 n 倍 hold 溢出/失真
	upstreamTimeout        = 5 * time.Minute
	maxErrorBodyBytes      = 2048 // 超大上游错误体截断（NewAPI rc.10 教训）
	maxRequestBodySize     = 10 << 20
	maxAttempts            = 3 // 1 次 + 2 次换渠道重试（知识库 §1）

	// geminiImplicitThinkingHoldTokens：gemini 系模型未显式给 thinkingBudget 时 hold 的隐式思考
	// 预算上浮（2.5 系默认开思考、dynamic budget 上限 24576，thoughts 不受 maxOutputTokens 约束）。
	// 只影响冻结额度不影响实收（settle 按真实 usage 退差）。
	geminiImplicitThinkingHoldTokens = 24576

	// MaxRequestBodySize：数据面统一请求体上限的导出别名。relay 各端点自身用 io.LimitReader，
	// task/video 等非本包数据面路由挂 MaxBytesReader 时复用同一上限（指令 P0-2）。
	MaxRequestBodySize = maxRequestBodySize
)

// StreamDisconnectGrace caps how long an active upstream SSE stream may keep draining
// after client disconnect to capture trailing usage chunks before cancellation.
var StreamDisconnectGrace = 3 * time.Second

type Relay struct {
	MediaResponses MediaResponseHandler
	protocol       protocolState
	draining       atomic.Bool
	metrics        relayMetrics
	circuits       circuitStore
	retries        retryPool
	usageWriters   settlementWriters
	dispatchLimit  int

	Extensions       *ExtensionStore
	CredentialLeases *CredentialManager

	DB      *gorm.DB
	Keyring *crypto.Keyring
	Client  *http.Client
	Log     *slog.Logger
	Rec     *invocation.Recorder // nil = 不记录（测试或显式禁用）
	Now     func() time.Time

	// 渠道连续失败计数（内存态，重启清零 = 保守）。达到运营配置的阈值才自动禁用，
	// 避免单次瞬时抖动误禁；成功一次即清零。配置见 ext_settings.channel_auto_disable/threshold。
	failMu     sync.Mutex
	failCounts map[uint64]int

	// key 级失败计数（0034 Multi-key，内存态）：与 channel 失败计数同哲学，但键为 credential id。
	// 达阈值禁该 key（禁后无 active key 才禁 channel），该 key 成功即清零。
	keyFailMu     sync.Mutex
	keyFailCounts map[uint64]int

	// 渠道健康分（无锁 atomic.Uint64 EWMA，M2 收尾）：每次 attempt 终态喂 1.0/0.0，α=0.3。
	// 作层内选路权重乘子（见 types.weightedPick），不影响 auto-disable 与计费。
	// 重启乐观置满分（未知=1.0），与 failCounts 同保守哲学。
	health  sync.Map // uint64 -> *atomic.Uint64 (math.Float64bits)
	frtEWMA sync.Map // uint64 -> *atomic.Uint64 (math.Float64bits of EWMA FRT ms)

	// 自动禁用内存追踪与单渠道并发舱壁（消除每请求无效 UPDATE 写库，并隔离慢渠道堆积）。
	autoDisabled                sync.Map // uint64 -> struct{}
	Entrance                    *admission.Entrance
	capacity                    admission.Pool
	channelInflight             sync.Map // uint64 -> *atomic.Int64
	defaultChannelMaxConcurrent int
	streamMaxDuration           time.Duration
	upstreamFirstByteTimeout    time.Duration
	streamChunkIdleTimeout      time.Duration

	// 渠道禁用建议（B-2，内存 set 追踪"当前有建议"的渠道，避免健康渠道每次成功都多余 UPDATE）。
	// 硬故障→记建议（落库+入 set），成功→清建议（出 set+清库）。不自动禁用，运营手动决定。
	suggestMu sync.Mutex
	suggested map[uint64]bool

	// 渠道级代理客户端缓存（按 proxy URL 复用，避免每请求新建 Transport）。
	proxyMu      sync.Mutex
	proxyClients map[string]*http.Client
	// advanced_custom 的 SSRF 守卫客户端（0036，按 allow-private 策略缓存两份；proxyMu 共用保护）。
	ssrfClients map[bool]*http.Client

	// Fixed windows are owned locally, or atomically by Redis for a shared deployment.
	windows     admission.Windows
	ratePolMu   sync.Mutex
	ratePolAt   time.Time
	rateEnabled bool

	feedback atomic.Pointer[feedbackBus]

	// BYOK 费率缓存（0044，byok.go）
	byokMu     sync.Mutex
	byokAt     time.Time
	byokRatio  decimal.Decimal
	byokLoaded bool
	rateRPM    int
	rateTPM    int

	// 热读缓存（WS-2）：极少变、读极热的运营配置。命中即把每请求 DB 读从 ~5 降到 0。
	// 失效=本地写后同步 invalidate + 跨实例 Redis pub/sub（invalidate.go）；TTL 兜底。
	// 绝不缓存任何资金可变字段（used_amount/quota/balance 永远走 DB 原子写）。
	channels         *snapCache[[]Channel]                   // status=1 渠道全表快照（8s）
	routeSnap        *snapCache[*routeSnapshot]              // O(1) 倒排路由与分组快照（8s）
	prices           *ttlCache[string, *ModelPrice]          // model → 定价（45s）
	billingRules     *ttlCache[string, *resolvedBillingRule] // model → 绑定与多模态计费规则（45s）
	billingRulesByID *ttlCache[uint64, *pricing.BillingRule] // rule_id → 计费规则（45s，按渠道单模型覆盖）
	ratios           *ttlCache[ratioKey, decimal.Decimal]    // (org,group,model) → 最终倍率（45s）
	keyAuth          *ttlCache[[32]byte, *identity.APIKey]   // sha256(key) → 鉴权身份热读缓存（5s）
	usageCoalescer   *identity.KeyUsageCoalescer             // 无限额令牌异步合并写器（nil=同步单写）
	Forward          *forward.Resolver                       // 数据驱动转发规则解析器（15s）
	invRedis         *redis.Client                           // 跨实例失效 pub/sub（nil = 单实例 TTL 兜底）
	invStop          chan struct{}
	invDone          chan struct{}
	routeState       routeSyncState
	affinitySecret   []byte
	affinityRules    []AffinityRule
	aff              affinityStore // Prompt-Cache / 会话粘性路由存储
}

// ratioKey：倍率缓存键（org × group × model 的最终倍率，含一层+二层合并）。
type ratioKey struct {
	org   uint64
	group string
	model string
}

// clientFor：渠道无代理 → 共享 Client；有代理 → 按 proxy URL 复用一个带代理 Transport 的 Client。
// 代理串无法解析时安全降级为直连（不阻断请求）。
func (r *Relay) clientFor(ch *Channel) *http.Client {
	// BYOK（0044）：base_url 用户可控 = SSRF 面——恒走拨号守卫且**绝不放行私网**
	// （不受 advanced_custom_allow_private 开关影响，严于 advanced_custom）。
	if ch != nil && ch.OwnerOrgID != 0 {
		return r.guardedClient(ByokAllowPrivateForTest) // 生产恒 false（变量仅测试可设）
	}
	// advanced_custom（0036）：SSRF 拨号守卫——对解析后真实 IP 复检（防 DNS rebinding）。
	// 独立于 proxy 缓存（其目标是上游而非代理；advanced_custom 一般不配 proxy）。
	if ch != nil && ch.isAdvancedCustom() {
		return r.ssrfClientFor(ch)
	}
	if ch == nil || ch.Proxy == "" {
		return r.Client
	}
	r.proxyMu.Lock()
	defer r.proxyMu.Unlock()
	if r.proxyClients == nil {
		r.proxyClients = map[string]*http.Client{}
	}
	if cl, ok := r.proxyClients[ch.Proxy]; ok {
		return cl
	}
	pu, err := url.Parse(ch.Proxy)
	if err != nil || pu.Host == "" {
		r.Log.Warn("invalid channel proxy, using direct", "channel", ch.ID, "proxy", ch.Proxy)
		r.proxyClients[ch.Proxy] = r.Client // 缓存降级结果，避免反复解析
		return r.Client
	}
	cl := NewUpstreamClient(0)
	cl.Transport = NewUpstreamTransport(nil, http.ProxyURL(pu))
	if len(r.proxyClients) >= maxCachedProxyClients {
		for k, old := range r.proxyClients {
			if old != nil && old != r.Client {
				old.CloseIdleConnections()
			}
			delete(r.proxyClients, k)
		}
	}
	r.proxyClients[ch.Proxy] = cl
	return cl
}

// ssrfClientFor：advanced_custom 渠道的 SSRF 守卫客户端。
func (r *Relay) ssrfClientFor(ch *Channel) *http.Client {
	return r.guardedClient(r.advancedAllowPrivate())
}

// guardedClient：带 SSRF 拨号守卫的客户端（按 allow-private 策略缓存两份）。probe 路径复用。
func (r *Relay) guardedClient(allowPrivate bool) *http.Client {
	r.proxyMu.Lock()
	defer r.proxyMu.Unlock()
	if r.ssrfClients == nil {
		r.ssrfClients = map[bool]*http.Client{}
	}
	if cl, ok := r.ssrfClients[allowPrivate]; ok {
		return cl
	}
	cl := NewGuardedClient(0, allowPrivate)
	r.ssrfClients[allowPrivate] = cl
	return cl
}

// Use a value copy to retain the guarded connection pool without weakening the
// cached API client's policy. Media redirects never use a cookie jar.
func (r *Relay) guardedMediaClient(allowPrivate bool) *http.Client {
	client := *r.guardedClient(allowPrivate)
	client.CheckRedirect = mediaCheckRedirect
	client.Jar = nil
	return &client
}

// AdvancedAllowPrivate：导出 allow-private 策略（admin 层 probe 校验用）。
func (r *Relay) AdvancedAllowPrivate() bool { return r.advancedAllowPrivate() }

// advancedAllowPrivate：ext_settings 读 advanced_custom_allow_private（默认 false）。
func (r *Relay) advancedAllowPrivate() bool {
	if r == nil || r.DB == nil {
		return false
	}
	var row struct{ Value string }
	r.DB.Table("ext_settings").Where("name = ?", "advanced_custom_allow_private").Take(&row)
	return row.Value == "true"
}

func hashRatioKey(rk ratioKey) uint64 {
	h := mixUint64(rk.org)
	h ^= fnv1aString(rk.group)
	h *= 1099511628211
	h ^= fnv1aString(rk.model)
	return h
}

func sfRatioKey(rk ratioKey) string {
	return strconv.FormatUint(rk.org, 10) + ":" + rk.group + ":" + rk.model
}

func hashUint64Key(id uint64) uint64 { return mixUint64(id) }

func sfUint64Key(id uint64) string { return strconv.FormatUint(id, 10) }

func hashDigest32(d [32]byte) uint64 { return binary.LittleEndian.Uint64(d[:8]) }

func sfDigest32(d [32]byte) string { return string(d[:]) }

func New(db *gorm.DB, kr *crypto.Keyring, rec *invocation.Recorder, log *slog.Logger) *Relay {
	now := time.Now
	r := &Relay{
		DB:            db,
		Keyring:       kr,
		Client:        NewUpstreamClient(0),
		Log:           log,
		Rec:           rec,
		Now:           now,
		failCounts:    map[uint64]int{},
		keyFailCounts: map[uint64]int{},
		suggested:     map[uint64]bool{},
		// 热读缓存 TTL：渠道快照短(8s，禁用/重启用要较快跟随)；价目/倍率长(45s，纯运营低频改)。
		channels:         newSnapCache[[]Channel](8*time.Second, now),
		routeSnap:        newSnapCache[*routeSnapshot](8*time.Second, now),
		prices:           newTTLCacheWithHash[string, *ModelPrice](45*time.Second, now, fnv1aString, nil),
		billingRules:     newTTLCacheWithHash[string, *resolvedBillingRule](45*time.Second, now, fnv1aString, nil),
		billingRulesByID: newTTLCacheWithHash[uint64, *pricing.BillingRule](45*time.Second, now, hashUint64Key, sfUint64Key),
		ratios:           newTTLCacheWithHash[ratioKey, decimal.Decimal](45*time.Second, now, hashRatioKey, sfRatioKey),
		keyAuth:          newTTLCacheWithHash[[32]byte, *identity.APIKey](5*time.Second, now, hashDigest32, sfDigest32),
		Forward:          forward.NewResolver(15 * time.Second),
	}
	r.Extensions = NewExtensionStore(db)
	r.CredentialLeases = NewCredentialManager(db, kr)
	r.aff.init(now)
	r.rehydrateSuggested() // 启动回填禁用建议与自动禁用集合（对抗 review）
	return r
}

// ConfigureConcurrency sets the fallback per-channel inflight concurrency limit.
func (r *Relay) ConfigureConcurrency(defaultChannelMaxConcurrent int) {
	if r == nil || defaultChannelMaxConcurrent < 0 {
		return
	}
	r.defaultChannelMaxConcurrent = defaultChannelMaxConcurrent
}

// ConfigureTimeouts configures streaming max duration, first-byte timeout, and chunk idle timeout.
func (r *Relay) ConfigureTimeouts(streamMax, firstByte, chunkIdle time.Duration) {
	if r == nil {
		return
	}
	if streamMax > 0 {
		r.streamMaxDuration = streamMax
	}
	if firstByte > 0 {
		r.upstreamFirstByteTimeout = firstByte
	}
	if chunkIdle > 0 {
		r.streamChunkIdleTimeout = chunkIdle
	}
}

func (r *Relay) inflightCounter(channelID uint64) *atomic.Int64 {
	if v, ok := r.channelInflight.Load(channelID); ok {
		return v.(*atomic.Int64)
	}
	actual, _ := r.channelInflight.LoadOrStore(channelID, new(atomic.Int64))
	return actual.(*atomic.Int64)
}

func (r *Relay) channelInflightCount(channelID uint64) int64 {
	if r == nil || channelID == 0 {
		return 0
	}
	if v, ok := r.channelInflight.Load(channelID); ok {
		return max(int64(0), v.(*atomic.Int64).Load())
	}
	return 0
}

func (r *Relay) tryAcquireChannelSlot(ch *Channel) (func(), bool) {
	if r == nil || ch == nil || ch.ID == 0 {
		return func() {}, true
	}
	limit := ch.EffectiveMaxConcurrent(r.defaultChannelMaxConcurrent)
	ctr := r.inflightCounter(ch.ID)
	for {
		cur := ctr.Load()
		if limit > 0 && cur >= int64(limit) {
			return nil, false
		}
		if ctr.CompareAndSwap(cur, cur+1) {
			var once sync.Once
			return func() { once.Do(func() { ctr.Add(-1) }) }, true
		}
	}
}

const (
	frtEWMAAlpha        = 0.25
	frtHealthyThreshold = 1000.0 // <= 1s 首包延迟不降权
	frtDecayScaleMs     = 5000.0 // 超出阈值后按 1/(1+excess/5000ms) 平滑衰减
	frtFactorFloor      = 0.25   // 最低保底权重，防止慢渠道被彻底饿死
)

func (r *Relay) observeFRT(channelID uint64, frtMs float64) {
	if r == nil || channelID == 0 || frtMs < 0 {
		return
	}
	var ptr *atomic.Uint64
	if v, found := r.frtEWMA.Load(channelID); found {
		ptr = v.(*atomic.Uint64)
	} else {
		fresh := new(atomic.Uint64)
		fresh.Store(math.Float64bits(frtMs))
		actual, loaded := r.frtEWMA.LoadOrStore(channelID, fresh)
		if !loaded {
			return
		}
		ptr = actual.(*atomic.Uint64)
	}
	for {
		oldBits := ptr.Load()
		old := math.Float64frombits(oldBits)
		next := frtEWMAAlpha*frtMs + (1-frtEWMAAlpha)*old
		if ptr.CompareAndSwap(oldBits, math.Float64bits(next)) {
			return
		}
	}
}

func (r *Relay) frtFactor(channelID uint64) float64 {
	if r == nil || channelID == 0 {
		return 1.0
	}
	v, ok := r.frtEWMA.Load(channelID)
	if !ok {
		return 1.0
	}
	ewma := math.Float64frombits(v.(*atomic.Uint64).Load())
	if ewma <= frtHealthyThreshold {
		return 1.0
	}
	return max(frtFactorFloor, 1.0/(1.0+(ewma-frtHealthyThreshold)/frtDecayScaleMs))
}

func (r *Relay) channelSelectionFactor(ch *Channel) float64 {
	if ch == nil {
		return 1.0
	}
	factor := r.healthFactor(ch.ID) * r.frtFactor(ch.ID)
	in := float64(r.channelInflightCount(ch.ID))
	if in <= 0 {
		return factor
	}
	if limit := ch.EffectiveMaxConcurrent(r.defaultChannelMaxConcurrent); limit > 0 {
		return factor * max(0.15, 1.0-0.75*(in/float64(limit)))
	}
	return factor / (1.0 + in/256.0)
}

func (r *Relay) syncAutoDisabled(disabledIDs []uint64) {
	if r == nil {
		return
	}
	seen := make(map[uint64]struct{}, len(disabledIDs))
	for _, id := range disabledIDs {
		seen[id] = struct{}{}
		r.autoDisabled.Store(id, struct{}{})
	}
	r.autoDisabled.Range(func(k, _ any) bool {
		id := k.(uint64)
		if _, ok := seen[id]; !ok {
			r.autoDisabled.Delete(id)
		}
		return true
	})
}

// 健康分 EWMA 参数（M2 收尾）：α 越大越灵敏；floor 保证不健康渠道不被硬排除。
const (
	healthEWMAAlpha = 0.3
	healthFloor     = 0.1
)

// observe：把一次 attempt 结果喂进渠道健康 EWMA（成功 1.0 / 失败 0.0）。
// 内存态、无锁 CAS 并发安全；zero-value sync.Map 兼容不经 New 构造的测试实例。
func (r *Relay) observe(channelID uint64, ok bool) {
	sample := 0.0
	if ok {
		sample = 1.0
	}
	var ptr *atomic.Uint64
	if v, found := r.health.Load(channelID); found {
		ptr = v.(*atomic.Uint64)
	} else {
		fresh := new(atomic.Uint64)
		fresh.Store(math.Float64bits(1.0)) // 乐观默认：新/未知渠道满分
		actual, _ := r.health.LoadOrStore(channelID, fresh)
		ptr = actual.(*atomic.Uint64)
	}
	for {
		oldBits := ptr.Load()
		h := math.Float64frombits(oldBits)
		next := healthEWMAAlpha*sample + (1-healthEWMAAlpha)*h
		if ptr.CompareAndSwap(oldBits, math.Float64bits(next)) {
			return
		}
	}
}

// healthFactor：渠道健康因子∈[floor,1]，作 weightedPick 层内权重乘子。未知=1.0。
func (r *Relay) healthFactor(channelID uint64) float64 {
	v, seen := r.health.Load(channelID)
	if !seen {
		return 1.0
	}
	h := math.Float64frombits(v.(*atomic.Uint64).Load())
	if h < healthFloor {
		return healthFloor
	}
	return h
}

// autoDisablePolicy：从 ext_settings 读取自动禁用策略（开关 + 阈值）。
// 失败路径才调用（低频），不缓存以支持热更新。
// 缺省：**关闭**（手动管理渠道开关，用户要求）——新渠道首调抖动一次不再被误自动下线；
// 运营如需"坏渠道自动剔除"可把 channel_auto_disable 置 true（并调 channel_disable_threshold 容忍瞬抖）。
func (r *Relay) autoDisablePolicy() (enabled bool, threshold int) {
	enabled, threshold = false, 1
	var rows []struct{ Name, Value string }
	r.DB.Table("ext_settings").Where("name IN ?",
		[]string{"channel_auto_disable", "channel_disable_threshold"}).Find(&rows)
	for _, row := range rows {
		switch row.Name {
		case "channel_auto_disable":
			enabled = row.Value == "true"
		case "channel_disable_threshold":
			if n, err := strconv.Atoi(row.Value); err == nil && n > 0 {
				threshold = n
			}
		}
	}
	return
}

// noteFailure：渠道一次"应禁用"级失败 → 累加计数；达阈值才真正禁用（受总开关约束）。
func (r *Relay) noteFailure(channelID uint64, reason string) {
	enabled, threshold := r.autoDisablePolicy()
	if !enabled {
		return // 运营关闭了自动禁用：交人工处理
	}
	r.failMu.Lock()
	r.failCounts[channelID]++
	n := r.failCounts[channelID]
	r.failMu.Unlock()
	// 不在此处清零：disableChannel 是异步且可能失败的 DB 写。计数保留，
	// 若禁用没落库，下次失败会再次触发禁用；真正清零只在成功请求时（resetFailures）。
	if n >= threshold {
		r.disableChannel(channelID, fmt.Sprintf("%s (%d consecutive failures)", reason, n))
	}
}

// resetFailures：渠道一次成功 → 清零连续失败计数。
func (r *Relay) resetFailures(channelID uint64) {
	r.failMu.Lock()
	delete(r.failCounts, channelID)
	r.failMu.Unlock()
}

// noteSuggestDisable：渠道硬故障 → 记录**禁用建议**（B-2，不自动禁用）。落库覆盖式（最新原因+
// 时间），admin 渠道列表显示，运营手动决定。内存 set 去重（同一渠道反复硬故障只在首次落库，
// 避免每次失败都打 DB）。reason 是分类器合成串（无 provider/自由文本，红线 7 安全）。
func (r *Relay) noteSuggestDisable(channelID uint64, reason string) {
	r.suggestMu.Lock()
	already := r.suggested[channelID]
	r.suggestMu.Unlock()
	if already {
		return // 已记过建议（内存标记＝已落库），不重复打 DB
	}
	go func() {
		// 落库**成功后**才置内存标记（对抗 review：mark-before-write 下首次 UPDATE 失败会永久压制
		// 重试，坏渠道永不产生建议）。失败不置标记 → 下次硬故障重试落库。
		if err := r.DB.Model(&Channel{}).Where("id = ?", channelID).
			Updates(map[string]any{"suggest_disable_reason": clipMeta(reason, 255), "suggest_disabled_at": r.Now()}).Error; err != nil {
			r.Log.Warn("note suggest-disable failed", "channel", channelID)
			return
		}
		r.suggestMu.Lock()
		r.suggested[channelID] = true
		r.suggestMu.Unlock()
	}()
}

// rehydrateSuggested：启动时从 DB 回填有禁用建议的渠道到内存 set（对抗 review：进程重启后
// 内存 set 清空，已落库建议的渠道恢复后 clearSuggestDisable 因 had=false 空转、建议永不清除）。
// 回填后成功请求能正确清除陈旧建议。异步、best-effort，失败不致命。
func (r *Relay) rehydrateSuggested() {
	go func() {
		var ids []uint64
		if err := r.DB.Model(&Channel{}).Where("suggest_disable_reason <> ''").Pluck("id", &ids).Error; err != nil {
			r.Log.Warn("rehydrate suggested set failed", "err", err)
		} else {
			r.suggestMu.Lock()
			for _, id := range ids {
				r.suggested[id] = true
			}
			r.suggestMu.Unlock()
		}
		var disabledIDs []uint64
		if err := r.DB.Model(&Channel{}).Where("status = 2").Pluck("id", &disabledIDs).Error; err == nil && len(disabledIDs) > 0 {
			for _, id := range disabledIDs {
				r.autoDisabled.Store(id, struct{}{})
			}
		}
	}()
}

// clearSuggestDisable：渠道一次成功 → 撤销禁用建议（渠道又好了）。仅对内存 set 里有建议的渠道
// 打 DB（健康渠道零多余 UPDATE）。
func (r *Relay) clearSuggestDisable(channelID uint64) {
	r.suggestMu.Lock()
	had := r.suggested[channelID]
	delete(r.suggested, channelID)
	r.suggestMu.Unlock()
	if !had {
		return
	}
	go func() {
		if err := r.DB.Model(&Channel{}).Where("id = ? AND suggest_disable_reason <> ''", channelID).
			Updates(map[string]any{"suggest_disable_reason": "", "suggest_disabled_at": nil}).Error; err != nil {
			r.Log.Warn("clear suggest-disable failed", "channel", channelID)
		}
	}()
}

// keyGate：API Key 精细管控校验（IP 白名单 / 累计及周期额度 / 模型白名单）。返回 (HTTP 码, 文案, 是否放行)。
func keyGate(key *identity.APIKey, clientIP, model string) (int, string, bool) {
	if !key.AllowsIP(clientIP) {
		return http.StatusForbidden, "this api key is not allowed from your ip address", false
	}
	if key.QuotaExhaustedAt(time.Now().UTC(), nil) {
		return http.StatusPaymentRequired, "this api key has reached its quota limit", false
	}
	if !key.AllowsModel(model) {
		return http.StatusForbidden, "this api key is not allowed to use model " + model, false
	}
	return 0, "", true
}

// gateKey 校验 Key 管控（IP/累计及周期额度/模型/RPS/RPM）。
func (r *Relay) validateKey(key *identity.APIKey, clientIP, model string) (int, string, bool) {
	if key == nil {
		return http.StatusUnauthorized, "invalid api key", false
	}
	if !key.AllowsIP(clientIP) {
		return http.StatusForbidden, "this api key is not allowed from your ip address", false
	}
	if key.QuotaExhaustedAt(r.Now(), nil) {
		return http.StatusPaymentRequired, "this api key has reached its quota limit", false
	}
	if !key.AllowsModel(model) {
		return http.StatusForbidden, "this api key is not allowed to use model " + model, false
	}
	return 0, "", true
}

func (r *Relay) gateKey(ctx context.Context, key *identity.APIKey, clientIP, model string) (int, string, bool) {
	if code, msg, ok := r.validateKey(key, clientIP, model); !ok {
		return code, msg, false
	}
	return r.keyWindow(ctx, key)
}

// GateKey / AllowModelRate：准入原语的导出封装（task/video 与 chat 共用同一限流窗口与校验语义）。
func (r *Relay) GateKey(key *identity.APIKey, clientIP, model string) (code int, msg string, ok bool) {
	return r.gateKey(context.Background(), key, clientIP, model)
}

func (r *Relay) gateRelayKey(ctx context.Context, key *identity.APIKey, clientIP, model string) (int, string, bool) {
	return r.gateKey(ctx, key, clientIP, model)
}

func (r *Relay) relayModelAllowed(_ context.Context, key *identity.APIKey, model string) bool {
	return key != nil && key.AllowsModel(model)
}

func (r *Relay) pickRelayChannel(_ context.Context, key *identity.APIKey, channels []Channel, model string, attempt int, exclude map[uint64]bool, policy string, pref *providerPref) (*Channel, error) {
	if key == nil {
		return nil, ErrNoChannel
	}
	return r.pickSnapshotPolicy(channels, model, attempt, exclude, policy, key.OrgID, pref)
}

func (r *Relay) pickRelayChannelWithAffinity(_ context.Context, key *identity.APIKey, channels []Channel, model string, attempt int, exclude map[uint64]bool, policy string, pref *providerPref, stickyChannelID uint64) (*Channel, error) {
	if key == nil {
		return nil, ErrNoChannel
	}
	return r.pickSnapshotPolicyWithAffinity(channels, model, attempt, exclude, policy, key.OrgID, pref, stickyChannelID)
}

func (r *Relay) needsReasoningSuffixFallback(model string) bool {
	base, _, ok := splitReasoningSuffix(model)
	if !ok {
		return false
	}
	chs, err := r.cachedChannels()
	if err != nil {
		return false
	}
	for i := range chs {
		if chs[i].ServesModel(model) {
			return false
		}
	}
	for i := range chs {
		if chs[i].ServesModel(base) {
			return true
		}
	}
	if _, bRule := r.cachedBillingRule(base); bRule != nil {
		return true
	}
	_, err = r.cachedPrice(base)
	return err == nil
}

func isAnthropicLikeChannel(ch *Channel, upstreamModel string) bool {
	if ch == nil {
		return false
	}
	if ch.Provider == "anthropic" || ch.Converter == ConverterToAnthropic {
		return true
	}
	return ch.Provider == "vertex" && strings.Contains(strings.ToLower(upstreamModel), "claude")
}

func stripInternalMsgFields(req map[string]any) map[string]any {
	rawMsgs, ok := req["messages"].([]any)
	if !ok {
		return req
	}
	hasInternal := false
	for _, rm := range rawMsgs {
		if m, ok := rm.(map[string]any); ok {
			if _, exists := m["_thinking_blocks"]; exists {
				hasInternal = true
				break
			}
		}
	}
	if !hasInternal {
		return req
	}
	clonedReq := maps.Clone(req)
	clonedMsgs := make([]any, len(rawMsgs))
	for i, rm := range rawMsgs {
		if m, ok := rm.(map[string]any); ok {
			if _, exists := m["_thinking_blocks"]; exists {
				mc := maps.Clone(m)
				delete(mc, "_thinking_blocks")
				clonedMsgs[i] = mc
				continue
			}
		}
		clonedMsgs[i] = rm
	}
	clonedReq["messages"] = clonedMsgs
	return clonedReq
}

func prepareAttemptRequest(req map[string]any, ch *Channel, upstreamModel string, suffixBudget int64) map[string]any {
	out, _ := prepareAttemptRequestTracked(req, ch, upstreamModel, suffixBudget)
	return out
}

func prepareAttemptRequestTracked(req map[string]any, ch *Channel, upstreamModel string, suffixBudget int64) (map[string]any, bool) {
	mutated := strings.TrimSpace(ch.ParamOverride) != ""
	base := applyParamOverrideChannel(req, ch)
	if isAnthropicLikeChannel(ch, upstreamModel) {
		if suffixBudget > 0 {
			cp := maps.Clone(base)
			cp["_suffix_thinking_budget"] = suffixBudget
			return cp, true
		}
		return base, mutated
	}
	cleaned := stripInternalMsgFields(base)
	if hasInternalMsgFields(base) {
		mutated = true
	}
	if _, hasSB := cleaned["_suffix_thinking_budget"]; hasSB {
		cp := maps.Clone(cleaned)
		delete(cp, "_suffix_thinking_budget")
		return cp, true
	}
	return cleaned, mutated
}

func hasInternalMsgFields(req map[string]any) bool {
	msgs, ok := req["messages"].([]any)
	if !ok {
		return false
	}
	for _, rm := range msgs {
		m, ok := rm.(map[string]any)
		if !ok {
			continue
		}
		for k := range m {
			if strings.HasPrefix(k, "_") {
				return true
			}
		}
	}
	return false
}

func (r *Relay) AllowModelRate(orgID uint64, model string) (ok bool, rpm int) {
	return r.allowModelRate(orgID, model)
}

// outputCapAliases：所有能声明"输出 token 上限"的字段（标准 + 方言别名）。
// hold 估算、转发体 ceiling 钳制、param_override 受保护键三处共用同一清单——
// openai 系 adapter 整 map 透传，TGI（max_new_tokens）/ Ollama（num_predict）/
// Anthropic legacy（max_tokens_to_sample）/ Responses（max_output_tokens）方言上游
// 会认这些别名，漏掉任何一个都等于绕过输出冻结上限（P0-2 同类负余额漏洞，对抗 review）。
var outputCapAliases = [...]string{
	"max_tokens", "max_completion_tokens",
	"max_output_tokens", "max_new_tokens", "num_predict", "max_tokens_to_sample",
}

// requestedMaxOutput：取请求声明的输出 token 上限（全部别名取较大者），用于 hold 估算。
// 确保 hold 不低于上游可能产出——堵住「只传别名字段绕过输出冻结上限、借 overage 把余额
// 刷成负数」的 P0-2 漏洞。都没声明返回 0（调用方回退默认）。
func requestedMaxOutput(req map[string]any) int64 {
	var m int64
	for _, k := range outputCapAliases {
		if v, ok := req[k].(float64); ok && v > 0 && int64(v) > m {
			m = int64(v)
		}
	}
	return m
}

// newRequestID：平台级聊天/同步请求 id（log_<26位小写ULID>，对齐 tkeapi）。
func newRequestID() string {
	return idgen.NewLogID()
}

// newTaskRequestID：非聊天类（图片/音频/任务）请求 id（tsk_<26位小写ULID>，对齐 tkeapi）。
func newTaskRequestID() string {
	return idgen.NewTaskLogID()
}

// firstByteReader 记录首字节到达时刻（frt，NewAPI logs 表的黄金指标），adapter 无感知。
type firstByteReader struct {
	inner   io.Reader
	once    sync.Once
	onFirst func()
}

func (f *firstByteReader) Read(p []byte) (int, error) {
	n, err := f.inner.Read(p)
	if n > 0 {
		f.once.Do(f.onFirst)
	}
	return n, err
}

func (f *firstByteReader) Close() error {
	if c, ok := f.inner.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

type cancelOnCloseReadCloser struct {
	io.ReadCloser
	cancel func()
	once   sync.Once
}

func wrapBodyCancel(rc io.ReadCloser, cancel func()) io.ReadCloser {
	if rc == nil || cancel == nil {
		return rc
	}
	return &cancelOnCloseReadCloser{ReadCloser: rc, cancel: cancel}
}

func (c *cancelOnCloseReadCloser) Close() error {
	err := c.ReadCloser.Close()
	c.once.Do(c.cancel)
	return err
}

type usage struct {
	metadataOnly                bool // Failed stream with no delivered model content.
	missingInput, missingOutput bool
	completed                   bool
	Present                     bool  `json:"-"` // Explicit zero counts are valid reports.
	PromptTokens                int64 `json:"prompt_tokens"`
	CompletionTokens            int64 `json:"completion_tokens"`
	// 缓存命中输入（OpenAI 兼容：prompt_tokens 的子集，按缓存价折扣计费）+ 音频输入
	// （prompt_tokens 的子集，gpt-4o-audio 等；≈16× 文本价，按 audio 价补收差额，见 AudioSurcharge）
	PromptTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
		AudioTokens  int64 `json:"audio_tokens"`
	} `json:"prompt_tokens_details"`
	// 推理/思考 token（completion_tokens 的子集，OpenAI o 系列口径）。仅观测用：
	// 各家的思考 token 都已折入 CompletionTokens 按 output 价计费，这里不再参与计价。
	// 音频输出（completion_tokens 的子集）：同输入，按 audio 输出价补收差额。
	CompletionTokensDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
		AudioTokens     int64 `json:"audio_tokens"`
	} `json:"completion_tokens_details"`
	// Anthropic 写缓存 token（prompt_tokens 的子集，上游实收 1.25x/2x 输入价）。
	// 内部计费字段，由 anthropic adapter 填充，不来自 OpenAI JSON（见 CacheWriteSurcharge）。
	CacheWrite5m  int64 `json:"-"`
	CacheWrite1h  int64 `json:"-"`
	cacheObserved cacheObservation
	// 真实 finish_reason（排障闭环 0045，观测用）：各 adapter pipe 显式赋值，不来自 usage JSON。
	FinishReason string `json:"-"`
}

// Cached 返回命中提示缓存的输入 token 数（钳到 PromptTokens 内）。
func (u usage) Cached() int64 {
	c := u.PromptTokensDetails.CachedTokens
	if c > u.PromptTokens {
		return u.PromptTokens
	}
	return c
}

// AudioIn/AudioOut 返回音频输入/输出 token（各自钳到 prompt/completion 内，防上游异常数据算飞）。
func (u usage) AudioIn() int64 {
	a := u.PromptTokensDetails.AudioTokens
	if a < 0 {
		return 0
	}
	if a > u.PromptTokens {
		return u.PromptTokens
	}
	return a
}

func (u usage) AudioOut() int64 {
	a := u.CompletionTokensDetails.AudioTokens
	if a < 0 {
		return 0
	}
	if a > u.CompletionTokens {
		return u.CompletionTokens
	}
	return a
}

// CacheWrites 返回写缓存 token（5m, 1h），总量钳到 PromptTokens 内（防上游异常数据把溢价算飞）。
func (u usage) CacheWrites() (int64, int64) {
	w5m, w1h := u.CacheWrite5m, u.CacheWrite1h
	if w5m < 0 {
		w5m = 0
	}
	if w1h < 0 {
		w1h = 0
	}
	if w5m+w1h > u.PromptTokens {
		if w5m > u.PromptTokens {
			w5m = u.PromptTokens
		}
		w1h = u.PromptTokens - w5m
	}
	return w5m, w1h
}

// HandleChatCompletions：POST /v1/chat/completions
// 计费时序 = hold（按估算上限冻结）→ 转发 → capture（按真实 usage 结算，差额自动解冻）。
// 上游失败 → release 全额解冻。结构性消灭"预检黑盒"类问题（TrustQuota 事故）。
// setClientMeta 记录访客侧元数据（请求日志详情 CLIENT 栏）。真实 IP 走 gin ClientIP——core 仅经
// Caddy 内网可达、X-Forwarded-For 由 Caddy 设置（不可被客户端伪造），与 keyGate 的 IP 白名单同源。
// UA 只保留常用客户端产品名与版本，Referer 只保留来源。
func setClientMeta(inv *invocation.Invocation, c *gin.Context) {
	inv.ClientIP = clipMeta(c.ClientIP(), 64)
	inv.UserAgent = diagnosticUserAgent(c.GetHeader("User-Agent"))
	inv.Referer = diagnosticReferer(c.GetHeader("Referer"))
}

// clipMeta 按字节截断并去除尾部半个 rune（防 utf8mb4 列存进非法 UTF-8）。
func clipMeta(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxBytes], "")
}

type chatPayload struct {
	budget retryBudget

	started          time.Time
	storage          *requestStorage
	protocol         *protocolEnvelope
	raw              []byte
	buf              *bytes.Buffer
	req              map[string]any
	rawPassthroughOK bool
}

func (p *chatPayload) release() {
	if p == nil {
		return
	}
	p.raw = nil
	p.req = nil
	if p.protocol != nil {
		p.protocol.chatInput = nil
		p.protocol.blocks = nil
		p.protocol.demand.body = nil
		if p.protocol.vendor != nil {
			p.protocol.vendor.input = nil
		}
	}
	if p.storage != nil {
		p.storage.release()
		p.storage = nil
	} else if p.buf != nil {
		releaseBodyBuffer(p.buf)
	}
	p.buf = nil
}

func (r *Relay) HandleChatCompletions(c *gin.Context) {
	r.handleProtocol(c, nil)
}

func (r *Relay) handleProtocol(c *gin.Context, envelope *protocolEnvelope) {
	id := protocolRequestID(c)
	t0 := r.Now()

	// 1. API Key 认证
	rawKey := ExtractAPIKey(c)
	if rawKey == "" {
		protocolIngressError(c, http.StatusUnauthorized, "missing api key")
		return
	}
	var key *identity.APIKey
	var err error
	if ingressProtocol(c) == "responses" || envelope != nil && envelope.vendor != nil && (envelope.vendor.interactions || !r.revisioned()) {
		key, err = identity.VerifyKey(r.DB.WithContext(c.Request.Context()), rawKey, t0)
	} else {
		key, err = r.VerifyAPIKey(c.Request.Context(), rawKey)
	}
	if err != nil {
		protocolIngressError(c, http.StatusUnauthorized, "invalid api key")
		return
	}

	// 调用记录（Invocation Store 元数据，设计 §6.1）；finish 在每个终态出口调用一次
	inv := &invocation.Invocation{
		OrgID:     key.OrgID,
		UserID:    key.UserID,
		APIKeyID:  key.ID,
		RequestID: id,
		Modality:  invocation.ModalityChat, // anthropic/responses 入站方言同走本链路，同标 chat
		Protocol:  ingressProtocol(c),      // 入站方言真实记录（排障闭环 0045）：openai|anthropic|responses
	}
	setClientMeta(inv, c)
	recorded := false
	finish := func(status string, code int, brief string) {
		if recorded {
			return
		}
		recorded = true
		inv.Status, inv.StatusCode, inv.ErrorBrief = status, code, brief
		inv.DurationMs = int(r.Now().Sub(t0).Milliseconds())
		r.prepareInvocation(c.Request.Context(), key, inv)
		r.recordInvocation(inv)
	}

	// Keep pre-dispatch failures searchable and never double-record a terminal call.
	defer func() {
		if !recorded && c.Writer.Status() >= 400 && (envelope == nil || !envelope.managed) {
			status, brief := rejectionRecord(inv, c.Writer.Status())
			finish(status, c.Writer.Status(), brief)
		}
	}()

	if envelope != nil && envelope.ws != nil {
		releaseTurn, admitted := r.responseCapacity().Turn.acquire(c, key.OrgID, key.ID, id)
		if !admitted {
			return
		}
		defer releaseTurn()
	}

	rawBody, bodyBuf, ok := readProtocolBody(c)
	if !ok {
		return
	}
	if envelope != nil && envelope.decode != nil {
		var finalize func()
		rawBody, finalize = envelope.decode(c, rawBody)
		releaseBodyBuffer(bodyBuf)
		bodyBuf = nil
		if rawBody == nil {
			return
		}
		defer finalize()
	}
	var parsedReq map[string]any
	if err := parseProtocolRequest(rawBody, &parsedReq, envelope); err != nil || parsedReq == nil {
		releaseBodyBuffer(bodyBuf)
		protocolIngressError(c, http.StatusBadRequest, "invalid json")
		return
	}
	if envelope == nil {
		envelope = &protocolEnvelope{}
	}
	if envelope.operation == "" {
		envelope.operation = ModeChat
	}
	envelope.orgID, envelope.keyID = key.OrgID, key.ID
	envelope.relay, envelope.requestID = r, id
	envelope.policy = r.protocolPolicy()
	if r.MediaResponses != nil && inv.Protocol == "responses" && c.Request.URL.Path == "/v1/responses" {
		model, _ := parsedReq["model"].(string)
		if r.MediaResponses.HostsResponse(model) {
			inv.Model = model
			c.Header("Cache-Control", "private, no-store")
			if envelope.operation != ModeResponses || envelope.ws != nil || envelope.policy.DisableNative || envelope.policy.StopNewBindings {
				releaseBodyBuffer(bodyBuf)
				unavailableFeature("media_responses").write(c)
				return
			}
			if c.Request.URL.RawQuery != "" {
				releaseBodyBuffer(bodyBuf)
				invalidField("query").write(c)
				return
			}
			if !classifyGeneration(c, "media") {
				releaseBodyBuffer(bodyBuf)
				return
			}
			deliver, managed := r.MediaResponses.CreateMediaResponse(c, key, model, rawBody, r.mediaDeadlines(t0))
			releaseBodyBuffer(bodyBuf)
			bodyBuf, rawBody, parsedReq = nil, nil, nil
			envelope.managed = managed
			if deliver != nil {
				deliver()
			}
			return
		}
	}
	scrubbed := scrubInternalFields(parsedReq, inv.Protocol == "anthropic")
	payload := &chatPayload{started: t0, raw: rawBody, buf: bodyBuf, req: parsedReq, rawPassthroughOK: !scrubbed && inv.Protocol == "openai", protocol: envelope}
	rawBody = nil
	parsedReq = nil
	defer payload.release()

	model, _ := payload.req["model"].(string)
	if model == "" {
		relayErr(c, http.StatusBadRequest, "model is required")
		return
	}
	suffixEffort := ""
	if r.needsReasoningSuffixFallback(model) {
		if base, effort, ok := splitReasoningSuffix(model); ok {
			model = base
			suffixEffort = effort
			payload.req["model"] = base
			payload.rawPassthroughOK = false
		}
	}
	routePolicy := resolveRoutePolicy(c, key)                                                // 路由策略（0043）：X-LAIAI-Route 头 > key 默认 > order
	if code, msg, ok := r.gateRelayKey(c.Request.Context(), key, c.ClientIP(), model); !ok { // Key 精细管控（0012）
		relayErr(c, code, msg)
		return
	}
	if !r.modelAdmission(c, key, model) {
		return
	}
	stream, _ := payload.req["stream"].(bool)
	_, hadProvider := payload.req["provider"]
	pref := parseProviderPref(payload.req) // provider preference（设计 §4.4）：解析并从转发体剥除
	if hadProvider {
		payload.rawPassthroughOK = false
	}
	if _, hasModels := payload.req["models"]; hasModels {
		payload.rawPassthroughOK = false
	}
	// 模型级 fallback 链（设计 §4.4，2026-07-11；顶级审计修排名 7，对标 OpenRouter models:[a,b,c]）：
	// 主模型"此路不通"类失败（无渠道/上游耗尽/余额或额度不足）自动降级下一模型；
	// 客户端 400 类与已开始写响应的失败绝不换模型。每个模型独立 hold（serveChatModel 自建自释）。
	chain := parseModelChain(payload.req, model)
	inv.Model = model
	if p := envelope.inspect(payload.req, payload.raw); p != nil {
		p.write(c)
		return
	}
	if envelope.operation == ModeResponsesWS {
		stream = true
	}
	if envelope.previousID != "" || envelope.operation == ModeResponsesWS || envelope.background || envelope.store {
		chain = chain[:1]
	}
	for i, m := range chain {
		if i > 0 {
			// 降级模型重新过模型白名单 + 模型级限流（IP/quota/key RPM 已在入口过、与模型无关）
			if !r.relayModelAllowed(c.Request.Context(), key, m) {
				continue
			}
			if status, _ := r.ModelWindow(c.Request.Context(), key.OrgID, m); status != 0 {
				if status == http.StatusServiceUnavailable {
					relayErr(c, status, "rate coordinator unavailable")
					return
				}
				continue
			}
			payload.rawPassthroughOK = false
			r.Log.Warn("model fallback: trying next model", "model", m, "chain_pos", i)
		}
		iterSuffix := ""
		if i == 0 {
			iterSuffix = suffixEffort
		}
		if r.serveChatModel(c, key, inv, finish, payload, m, stream, routePolicy, pref, i, i == len(chain)-1, iterSuffix) == chatDone {
			return
		}
	}
	// 角落：链尾模型全被白名单/限流跳过 → 此前的 chatNextModel 都没写响应，统一失败收尾
	finish(invocation.StatusNoChannel, http.StatusServiceUnavailable, "model fallback chain exhausted")
	relayErr(c, http.StatusServiceUnavailable, "no upstream available for this model")
}

// maxModelChain：fallback 链长上限（与重试预算同哲学，防长链放大尾延迟）。
const maxModelChain = 3

// parseModelChain：解析 OpenRouter 兼容的 models:[a,b,c] 并从转发体剥除。
// 返回 [主模型, 备选...]（去空/去重/钳 maxModelChain）；无 models 字段 → [主模型]。
func parseModelChain(req map[string]any, model string) []string {
	raw, has := req["models"]
	chain := []string{model}
	if !has {
		return chain
	}
	delete(req, "models") // 上游不认识该字段
	arr, ok := raw.([]any)
	if !ok {
		return chain
	}
	seen := map[string]bool{model: true}
	for _, v := range arr {
		s, _ := v.(string)
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		chain = append(chain, s)
		if len(chain) >= maxModelChain {
			break
		}
	}
	return chain
}

// chatOutcome：serveChatModel 的收尾语义。
type chatOutcome int

const (
	chatDone      chatOutcome = iota // 已写响应并收尾（成功或终态失败）
	chatNextModel                    // fallback：本模型此路不通且**未写任何响应**——调用方切下一模型
)

// serveChatModel：单模型的完整服务周期（估算→hold→quota 预留→换渠道重试→回传→结算），
// 由 HandleChatCompletions 提取（模型级 fallback 链按模型重入）。last=false 时"此路不通"
// 类失败不写响应、返回 chatNextModel——返回前 hold 已释放、quota 预留由 defer 退还。
func (r *Relay) serveChatModel(c *gin.Context, key *identity.APIKey, inv *invocation.Invocation, finish func(string, int, string), payload *chatPayload, model string, stream bool, routePolicy string, pref *providerPref, chainIdx int, last bool, suffixEffort string) chatOutcome {
	wire := trackWire(c)
	defer wire.idle()
	req := maps.Clone(payload.req)
	req["model"] = model
	// fallback 链重入（设计 §4.4）：inv 是跨模型共享的同一指针。重置上一模型可能写下的诊断字段，
	// 否则本模型若在进入换渠道循环体前就终态失败（无渠道/余额不足/quota 不足），记录会残留上一模型的
	// channel_id/provider/错误码（对抗 review：观测数据失真，误把 no_channel 归因到无关渠道）。
	inv.ChannelID, inv.ChannelConfigID, inv.Provider, inv.UpstreamErrorCode = 0, 0, "", ""
	inv.ForwardRuleEID, inv.BillingRulePID, inv.UpstreamCostRatio = "", "", decimal.NewFromInt(1)

	var choice affinityChoice
	var choiceErr error
	if payload.protocol.previousID == "" && payload.protocol.ws == nil && !payload.protocol.background && !payload.protocol.store {
		choice, choiceErr = r.affinityFor(c.Request, key, model, req)
	}
	if choiceErr != nil {
		finish(invocation.StatusUpstreamError, 400, "explicit session required")
		relayErr(c, 400, choiceErr.Error())
		return chatDone
	}
	body := payload.raw
	maxTokens := int64(defaultMaxTokens)
	if v := requestedMaxOutput(req); v > 0 { // 同时识别 max_tokens 与 max_completion_tokens（P0-2）
		maxTokens = v
		if maxTokens > maxOutputTokensCeiling {
			maxTokens = maxOutputTokensCeiling // 钳上限（审查 L-2）：防超大值把 hold 撑成误导性"余额不足"
		}
	}
	// Preserve the original request. Accounting admission retains its historic
	// ceiling. If admission succeeds reject oversized limits before dispatch.
	modelRawClean := payload.rawPassthroughOK
	exceeded := false
	for _, f := range outputCapAliases {
		if n, ok := req[f].(float64); ok && n > maxOutputTokensCeiling {
			exceeded = true
		}
	}
	var suffixBudget int64
	if suffixEffort != "" {
		required := payload.protocol.required
		defer func() { payload.protocol.required = required }()
		suffixBudget = reasoningEffortBudget(payload.protocol.applyEffort(req, suffixEffort))
		modelRawClean = false
	}
	// 扩展思考（Anthropic thinking）：thinking token 计入 output 计费，anthropic 适配器会把上游
	// max_tokens 上调到 budget+4096。hold 必须同口径计入，否则低余额可借 overage 把 org 余额刷负
	// （与下方 n 倍同类资金红线）。对非 anthropic 渠道无害（只多冻结、settle 按真实 usage 退差）。
	if th, ok := req["thinking"].(map[string]any); ok {
		if bt, ok := th["budget_tokens"].(float64); ok && bt > 0 {
			if want := int64(bt) + int64(defaultMaxTokens); want > maxTokens {
				maxTokens = want
				if maxTokens > maxOutputTokensCeiling {
					maxTokens = maxOutputTokensCeiling
				}
			}
		}
	} else if suffixBudget > 0 {
		if want := suffixBudget + int64(defaultMaxTokens); want > maxTokens {
			maxTokens = want
			if maxTokens > maxOutputTokensCeiling {
				maxTokens = maxOutputTokensCeiling
			}
		}
	}
	// Gemini 思考（thinkingConfig 方言）：thoughts 计入 output 计费（顶级审计修排名 3），且 Gemini 的
	// thoughts **不受 maxOutputTokens 约束**（与 Anthropic 含在 max_tokens 内不同）→ hold 须在输出上限
	// 之外**加上**思考预算，否则默认开思考的 2.5 系借 overage 刷负余额（对抗 review CONFIRMED，
	// 与上方 Anthropic thinking 同类红线）。显式 thinkingBudget≥0 精确取值（0=关思考）；未显式/动态(-1)
	// 按隐式上限保守上浮。按模型名前缀识别（hold 在选渠道前，无 provider 可用）；多冻结由 settle 退差。
	if strings.HasPrefix(strings.ToLower(model), "gemini") {
		thinkBudget := int64(geminiImplicitThinkingHoldTokens)
		if tc, ok := req["thinkingConfig"].(map[string]any); ok {
			if bt, ok := tc["thinkingBudget"].(float64); ok && bt >= 0 {
				thinkBudget = int64(bt)
			}
		}
		maxTokens += thinkBudget
		if maxTokens > maxOutputTokensCeiling {
			maxTokens = maxOutputTokensCeiling
		}
	}
	// 多候选 n（OpenAI 上限 128）：输出 token 随 n 倍增、usage 计入全部候选，故 hold 也须按 n 倍冻结，
	// 否则 n 大 + max_completion_tokens 大可绕过余额闸、借 overage 把余额刷成负（P0-2 同类）。
	// best_of（vLLM 系方言）：服务端生成 best_of 个候选、usage 计全部——与 n 同口径纳入倍增与夹紧
	// （对抗 review：openai 系 adapter 整 map 透传，漏掉 best_of 即同类洞）。
	holdOutput := maxTokens
	candidates := int64(1)
	for _, f := range [...]string{"n", "best_of"} {
		if nv, ok := req[f].(float64); ok && nv > 1 {
			cand := int64(nv)
			if cand > maxCompletionChoices {
				cand = maxCompletionChoices
				req[f] = float64(cand) // 同步夹紧**转发体**：否则上游按原始值产出全部候选，
				modelRawClean = false
				// capture 按真实倍数结算 > 夹紧后 hold，超出走 AllowNegative overage 刷负余额（资金红线）。
			}
			if cand > candidates {
				candidates = cand
			}
		}
	}
	if candidates > 1 {
		holdOutput = maxTokens * candidates
	}
	inv.Model, inv.IsStream = model, stream
	class := generationClass(stream, holdOutput)
	if payload.protocol.ws != nil {
		class = "ws_turn"
	}
	if !classifyGeneration(c, class) {
		finish(invocation.StatusNoChannel, http.StatusTooManyRequests, "workload at capacity")
		return chatDone
	}
	observed, creation, affStatus := r.aff.begin(c.Request.Context(), choice)
	if affStatus != 0 {
		finish(invocation.StatusNoChannel, affStatus, "session route unavailable")
		c.Header("Retry-After", "1")
		relayErr(c, affStatus, "session route unavailable")
		return chatDone
	}
	if creation != nil {
		original := c.Request
		c.Request = c.Request.WithContext(creation.Context)
		defer func() { c.Request = original; creation.Close() }()
	}
	if choice.strict && observed.hit {
		last = true
	}
	// 3. 定价与规则解析（优先按路由预测渠道单模型 billing_rule_id 覆盖 → model_rule_bindings + billing_rules → legacy model_prices）
	payload.protocol.limits.bedrockChecked = false
	payload.protocol.demand.body = req
	payload.protocol.demand.output = requestedMaxOutput(req)
	payload.protocol.demand.suffix = suffixBudget
	routeSnap, problem := r.planProtocol(c, key, payload.protocol, model, pref)
	if problem != nil {
		if !last && payload.protocol.sessionRef == nil && (problem.status == 503 || problem.code == "context_length_exceeded") {
			return chatNextModel
		}
		problem.write(c)
		return chatDone
	}
	// Restrict all price and rule lookups to the same authorized view.
	// The full snapshot on the envelope is reused for a permitted fallback.
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), routeContextKey{r}, routeSnap))
	binding, bRule := r.peekHoldBillingRule(c.Request.Context(), key, model)
	var first *Channel
	if payload.protocol.background {
		first, _ = r.pickRoutedChannel(c.Request.Context(), key, routeSnap, model, 0, nil, nil, routePolicy, pref, 0)
		if first == nil || usesExtension(first) {
			bindingUnavailable().write(c)
			return chatDone
		}
		binding, bRule = r.resolveBillingRuleForChannel(first, model)
	}
	logContentEnabled := !payload.protocol.sensitive && r.beginCapture(c.Request.Context(), key, binding)
	var capturedReqContent, capturedUpstreamReqContent string
	if logContentEnabled {
		capturedReqContent = invocation.SanitizeLogContent(string(body), invocation.DefaultMaxLogContentBytes)
	}
	timeMult := decimal.NewFromInt(1)
	if bRule != nil {
		timeMult = pricing.ResolveTimeMultiplierAt(bRule, r.Now(), cstZone)
		inv.BillingRulePID = bRule.PID
	}
	var price *ModelPrice
	if bRule == nil {
		var perr error
		price, perr = r.routePrice(c.Request.Context(), model)
		if perr != nil {
			if !last {
				return chatNextModel // 该模型未定价/不存在 → 降级下一模型
			}
			relayErr(c, http.StatusBadRequest, fmt.Sprintf("model %q is not available", model))
			return chatDone
		}
	}
	reqServiceTier, _ := req["service_tier"].(string)
	reqCat := inferInboundCategory(c.Request.URL.Path)
	reqPath := c.Request.URL.Path
	billingGroup := routeSnap.billingGroup(key)
	inv.GroupName = cmp.Or(billingGroup, strings.TrimSpace(key.GroupName), "default")

	// 4. Hold：小报文 tiktoken / 大报文零分配启发式估算输入 + max_tokens 上限 冻结（整个重试周期只 hold 一次）
	estIn := CountChatTokensFast(req, body)
	if v := payload.protocol.vendor; v != nil {
		estIn = max(estIn, v.estimated)
	}
	tokens := &tokenWindow{key: key, model: model, estimate: estIn}
	payload.budget.tokens = tokens
	defer func() { r.settleTokens(context.Background(), tokens, 0, !tokens.uncertain) }()
	// Anthropic 写缓存溢价（1h=2x 输入价，结算点 CacheWriteSurcharge 补收）必须进 hold，否则带
	// cache_control 的大 prompt 结算必超 hold、借 AllowNegative overage 刷负余额（对抗 review
	// CONFIRMED，与 thinking budget 同类红线）。检测走原始 body 字节（覆盖块/工具/system 任何形态；
	// 正文里恰好出现该字符串只是多冻结——保守方向，settle 退差）。
	holdIn := estIn
	if bytes.Contains(body, []byte(`"cache_control"`)) || payload.protocol.vendor != nil && payload.protocol.vendor.cache {
		holdIn = estIn * 2 // 最坏情形：全部输入按 1h 写缓存 2x
	}
	// 计费倍率（0011 一层 + 0027 二层 (分组,模型)）：hold/capture 取同一次值，避免中途改配置导致 release 算错
	groupRatio := routeSnap.groupRatio(billingGroup, model, true)
	var holdAmount decimal.Decimal
	if bRule != nil {
		holdAmount = computeBillingRuleHold(binding, bRule, holdIn, holdOutput, groupRatio, timeMult, reqServiceTier)
	} else {
		holdAmount = price.ChatCost(holdIn, 0, holdOutput).Mul(groupRatio) // holdOutput 含 n 倍；按次固定价时忽略 token（gap P2-F）
	}
	if payload.protocol.background {
		if exceeded {
			windowExceeded().write(c)
			return chatDone
		}
		funds := responseFunds{Binding: binding, Rule: bRule, Price: price, Hold: holdAmount, Ratio: groupRatio, TimeMultiplier: timeMult, Tier: reqServiceTier,
			QuotaReserved: key.HasAnyQuotaLimit()}
		payload.budget.spec = attemptSpec{operation: string(payload.protocol.operation), protocol: inv.Protocol, model: model, input: estIn, output: holdOutput}
		r.submitResponse(c, key, inv, payload, first, req, suffixBudget, funds)
		return chatDone
	}
	// fallback 链：每模型独立幂等键（绝不共用 hold 跨模型结算错价，设计 §4.4）；
	// chainIdx=0 保持历史键形（零回归）。
	idem := "relay:" + inv.RequestID
	if chainIdx > 0 {
		idem = fmt.Sprintf("relay:%s#%d", inv.RequestID, chainIdx)
	}
	var hold *ledger.Hold
	err := dberr.RetryTransaction(r.DB, func(tx *gorm.DB) error {
		// 分片感知 hold（CreateHoldSharded）：org 未分片(n≤1)时与 CreateHold 逐字一致（零回归），
		// 巨客户配 shardCount>1 后按 RequestID 散列打散写热点、不足跨片回退——届时只升级配置即可。
		h, _, err := ledger.CreateHoldSharded(tx, key.OrgID, ledger.AccountUserCredit, inv.RequestID, ledger.HoldInput{
			IdempotencyKey: idem, // 每请求唯一 16-hex（非时间戳，杜绝纳秒碰撞共用 hold）
			Amount:         holdAmount,
			RefType:        "usage",
			RefID:          model,
		})
		hold = h
		return err
	})
	if err != nil {
		if errors.Is(err, ledger.ErrInsufficientBalance) {
			if !last {
				return chatNextModel // 备选模型可能更便宜 → 降级（设计 §4.4）
			}
			finish(invocation.StatusInsufficientBalance, http.StatusPaymentRequired, "insufficient balance")
			relayErr(c, http.StatusPaymentRequired, "insufficient balance")
			return chatDone
		}
		r.Log.Error("hold failed", "err", err)
		relayErr(c, http.StatusInternalServerError, "billing error")
		return chatDone
	}

	if exceeded {
		r.release(hold.ID)
		windowExceeded().write(c)
		return chatDone
	}

	// 4b. API Key 额度原子预留（P0-3：限额 key 并发锁预扣；无限额 key 免除热行锁，结算单写/合并落库）。
	quotaHold, quotaCode := r.reserveKeyQuota(key, hold.ID, holdAmount)
	if quotaCode != 0 {
		if !last && quotaCode == http.StatusPaymentRequired {
			return chatNextModel // quota 预留是金额维度，备选模型可能更便宜 → 降级
		}
		rejectKeyQuota(c, quotaCode, finish)
		return chatDone
	}
	quotaSettled := false
	defer func() {
		if !quotaSettled { // 未走到 capture（任何失败/释放路径）→ 退还预留
			r.releaseKeyQuotaReservation(quotaHold)
		}
	}()

	// 5. 换渠道重试循环（知识库 §1/§2：分类驱动；hold 跨重试只此一份）。
	// 请求体已在内存（req map），每次 attempt 由 adapter 重建上游请求——天然可重放，
	// 不需要 NewAPI 的磁盘 BufStorage。
	var resp *http.Response
	var ch *Channel
	var lastAd adapter
	var selectedUpstream string
	var attemptStart time.Time
	var credID uint64 // 本次终选的 credential id（0034 Multi-key）：成功清其失败计数，失败按 key 禁用
	exclude := map[uint64]bool{}
	failedSubs := map[uint64]bool{}
	budget := &payload.budget
	budget.spec = attemptSpec{operation: string(payload.protocol.operation), protocol: inv.Protocol, stream: stream, model: model, input: estIn, output: holdOutput}
	if v := payload.protocol.vendor; v != nil {
		budget.spec.operation = v.operationName()
	}
	defer budget.finishTrace()
	lastStatus := budget.status
	dispatched := dispatchedRoute(inv)
	effects := payload.protocol.vendor != nil && payload.protocol.vendor.managed || hasManagedEffect(req) || payload.protocol.previousID != "" || payload.protocol.ws != nil || payload.protocol.background || payload.protocol.store

	// 路由快照取一次（8s 缓存），3 次重试复用同一份；exclude 走内存（WS-2 #1 读瓶颈消除）。
	origReqCtx := c.Request.Context()
	var affinityWinner affinityTarget
	var streamGraceCtx context.Context
	var streamCancel context.CancelFunc
	cleanupStreamGrace := func() {}
	activeSlotRelease := func() {}
	activeCancelNonStream := func() {}
	defer func() {
		cleanupStreamGrace()
		activeSlotRelease()
		activeCancelNonStream()
	}()
	cursor := newRouteCursor(r, key, routeSnap, model, exclude, failedSubs, routePolicy, pref, 0)
	cursor.spec, cursor.effects = budget.spec, effects
	if observed.hit {
		cursor.pinAffinity(observed.target, choice.strict)
		cursor.prefixHint = strings.HasPrefix(choice.key, "p:") && !choice.strict
	}
	// Admission skips are bounded by unique candidates, independent of the
	// transport retry budget. Reselect only from this frozen request view.
	for scan := 0; scan <= cursor.maxScans; scan++ {
		attempt := budget.calls
		if attempt > 0 && payload.protocol.ws != nil {
			break
		}
		var pickErr error
		ch, pickErr = cursor.next(origReqCtx)
		budget.spec.routeTime = time.Now()
		if pickErr != nil {
			if scan == 0 && errors.Is(pickErr, ErrNoChannel) {
				r.metrics.denied.noCandidate.Add(1)
			}
			break
		}
		total := max(upstreamTimeout, ch.EffectiveFirstByteTimeout(0))
		if stream {
			total = ch.EffectiveStreamMaxDuration(cmp.Or(r.streamMaxDuration, StreamMaxDuration))
		}
		if !payload.started.IsZero() {
			total -= r.Now().Sub(payload.started)
		}
		budget.start(origReqCtx, total, r.dispatchLimit)
		if !budget.prepare(origReqCtx, wire) {
			r.metrics.denied.budget.Add(1)
			if lastStatus == 0 && origReqCtx.Err() == nil {
				lastStatus = http.StatusGatewayTimeout
			}
			break
		}
		inv.ChannelID, inv.Provider = ch.ID, ch.Provider
		inv.ChannelConfigID = ch.SelectedConfigID
		if ch.SelectedGroup != "" {
			inv.GroupName = ch.SelectedGroup
		}
		inv.UpstreamCostRatio = ch.EffectiveUpstreamCostRatio()
		attemptFwd, routeErr := r.resolveForwardRuleForChannel(origReqCtx, ch, model, reqCat, reqPath)
		if routeErr != nil {
			activeSlotRelease()
			activeSlotRelease = func() {}
			cursor.fail(ch, 0, false)
			lastStatus = http.StatusServiceUnavailable
			dispatched.local = true
			inv.UpstreamErrorCode = "route_unavailable"
			continue
		}
		if attemptFwd != nil {
			inv.ForwardRuleEID = attemptFwd.EID
		} else {
			inv.ForwardRuleEID = ""
		}
		attemptStart = r.Now()
		extension, extensionErr := r.pinChat(origReqCtx, routeSnap, ch, key, model, strings.TrimSpace(c.GetHeader("X-Session-Id")), stream, payload.protocol.sessionRef)
		if extensionErr != nil {
			if usesExtension(ch) && payload.protocol.sessionRef == nil {
				activeSlotRelease()
				activeSlotRelease = func() {}
				cursor.fail(ch, 0, false)
				dispatched.local = true
				lastStatus = http.StatusServiceUnavailable
				continue
			}
			r.release(hold.ID)
			finish(invocation.StatusNoChannel, http.StatusServiceUnavailable, "adapter unavailable")
			relayErr(c, http.StatusServiceUnavailable, "adapter unavailable")
			return chatDone
		}
		if extension != nil {
			defer extension.Close()
		}
		// 选 key（0034 Multi-key）：按渠道模式从启用 key 挑一个（优先用快照预解密凭证）；无 key → 换渠道。
		credEnc, credential, credOK := "", "", false
		var pin uint64
		if extension != nil && extension.pinned {
			pin = extension.ref.CredentialID
		}
		credID, credEnc, credential, credOK = r.selectProtocolCredential(origReqCtx, payload.protocol, ch, pin)
		if !credOK && extension != nil && extension.pinned {
			r.release(hold.ID)
			finish(invocation.StatusNoChannel, http.StatusServiceUnavailable, "adapter credential unavailable")
			relayErr(c, http.StatusServiceUnavailable, "adapter credential unavailable")
			return chatDone
		}
		if !credOK && payload.protocol.parent != nil {
			r.release(hold.ID)
			bindingNotFound().write(c)
			return chatDone
		}
		if !credOK {
			activeSlotRelease()
			activeSlotRelease = func() {}
			r.Log.Error("channel has no usable credential", "channel", ch.ID)
			cursor.fail(ch, credID, true)
			dispatched.local = true
			lastStatus = http.StatusServiceUnavailable
			continue
		}
		if observed.valid {
			affinityWinner = affinityTargetFor(ch, credID, credEnc, model)
			if observed.hit && choice.strict && affinityWinner != observed.target {
				r.aff.constrained.Add(1)
				dispatched.local = true
				lastStatus = http.StatusServiceUnavailable
				break
			}
		}
		// Ordinary Chat has no Responses or vendor continuation to bind.
		if e := payload.protocol; e.operation != ModeChat || e.vendor != nil {
			e.targetProfile = e.decisions[endpointOf(ch)].profile
			e.target = newResponseBinding(e, ch, e.targetProfile, credID, credEnc)
		}
		// 模型映射（0009）：channel_models/model_mapping > model_rule_bindings.model_alias > 原名；
		// 每次 attempt 按当前渠道覆盖写，计费/记录/对外响应仍用对外名（inv.Model / price 已定）。
		upModel := r.ResolveUpstreamModel(ch, model)
		selectedUpstream = upModel
		direct := modelRawClean && upModel == model && extension == nil && attemptFwd == nil
		attemptBase := payload.protocol.attemptBase(req, ch, direct)
		attemptBase["model"] = upModel
		attemptReq, attemptMutated := payload.protocol.prepareAttempt(attemptBase, ch, upModel, suffixBudget)
		effectiveStream, _ := attemptReq["stream"].(bool)
		if payload.protocol.operation == ModeResponsesWS {
			effectiveStream = true
		}
		if attemptReq["model"] != upModel || effectiveStream != stream {
			r.release(hold.ID)
			finish(invocation.StatusUpstreamError, http.StatusBadRequest, "incompatible upstream override")
			relayErr(c, http.StatusBadRequest, "request conflicts with model or protocol policy")
			return chatDone
		}
		var passthroughRaw []byte
		if modelRawClean && !attemptMutated && upModel == model {
			passthroughRaw = body
		}
		reqCtx := origReqCtx
		var nonStreamCancel context.CancelFunc
		var fbTimer *time.Timer
		var headersDone atomic.Bool
		var firstByteTimedOut atomic.Bool
		if stream {
			cleanupStreamGrace()
			gCtx, gCancel := context.WithCancel(context.WithoutCancel(origReqCtx))
			grace := min(StreamDisconnectGrace, 250*time.Millisecond)
			stopWatch := context.AfterFunc(origReqCtx, func() {
				if !headersDone.Load() || grace <= 0 {
					gCancel()
					return
				}
				time.AfterFunc(grace, gCancel)
			})
			attCtx, attCancel := context.WithDeadlineCause(gCtx, budget.deadline, errStreamMaxDuration)
			fbTimeout := ch.EffectiveFirstByteTimeout(cmp.Or(r.upstreamFirstByteTimeout, UpstreamFirstByteTimeout))
			fbTimer = time.AfterFunc(fbTimeout, func() {
				if headersDone.CompareAndSwap(false, true) {
					firstByteTimedOut.Store(true)
					attCancel()
				}
			})
			// The pump must interrupt a blocked network reader without
			// cancelling terminal validation, binding or the client's final
			// write. The parent still enforces the overall deadline.
			streamGraceCtx = attCtx
			transportCtx, stopTransport := context.WithCancel(attCtx)
			reqCtx, streamCancel = transportCtx, stopTransport
			cleanupStreamGrace = func() {
				stopTransport()
				fbTimer.Stop()
				headersDone.Store(true)
				stopWatch()
				attCancel()
				gCancel()
			}
		} else {
			nonStreamBudget := max(upstreamTimeout, ch.EffectiveFirstByteTimeout(0))
			reqCtx, nonStreamCancel = context.WithTimeout(origReqCtx, min(nonStreamBudget, time.Until(budget.deadline)))
			activeCancelNonStream = nonStreamCancel
		}
		// 渠道级 param override（0033，指令 §3.4）：在**本 attempt 的副本**上深合并（无 override
		// 零拷贝返回原 map）——换渠道重试各用各的 override，绝不残留。资金钳制键受保护（overrides.go）。
		reqCtx = r.credentialContext(reqCtx, ch, credID)
		if AppChatProvider(ch.Provider) {
			reqCtx = r.bindAppUser(reqCtx, key, ch, credID, attemptReq)
		}
		var upReq *http.Request
		var ad adapter
		if extension != nil {
			ad = extension
			upReq, err = extension.buildRequest(reqCtx, ch, credential, attemptReq, stream)
		} else {
			upReq, ad, err = payload.build(reqCtx, ch, attemptFwd, credential, attemptReq, passthroughRaw, stream)
		}
		lastAd = ad
		if err != nil {
			if fbTimer != nil {
				fbTimer.Stop()
				headersDone.Store(true)
			}
			activeCancelNonStream()
			activeCancelNonStream = func() {}
			r.release(hold.ID)
			var issue *protocolProblem
			if errors.As(err, &issue) {
				finish(invocation.StatusUpstreamError, issue.status, "unsupported protocol conversion")
				issue.write(c)
				return chatDone
			}
			finish(invocation.StatusUpstreamError, http.StatusInternalServerError, "upstream request build failed")
			relayErr(c, http.StatusInternalServerError, "upstream request build failed")
			return chatDone // 请求本身不合法，换渠道/换模型都无意义
		}
		// 渠道级 header override（0033）：adapter 默认头之后应用（运营优先级最高），
		// {{credential}} 占位符注入解密凭证——自定义认证头不需要明文 key 进配置。
		if extension == nil {
			applyHeaderOverrideChannel(upReq, ch, credential)
		}
		budget.adapterModelDenied = false
		budget.adapterModelPool = ""
		if extension != nil {
			budget.adapterModelPool = adapterModelPool(upReq, ch, credID, upModel)
		}
		allowed, skip := r.admitAttempt(origReqCtx, key, ch, attemptCredential{credID, model, credEnc}, budget, wire, upReq, inv.RequestID, class)
		if !allowed {
			if upReq.Body != nil {
				_ = upReq.Body.Close()
			}
			cleanupStreamGrace()
			activeCancelNonStream()
			activeCancelNonStream = func() {}
			activeSlotRelease()
			activeSlotRelease = func() {}
			lastStatus = budget.status
			dispatched.local = budget.admissionDenied
			if skip {
				cursor.fail(ch, credID, (budget.credentialDenied || budget.adapterModelDenied) && (extension == nil || !extension.pinned))
				continue
			}
			break
		}
		activeSlotRelease = budget.lease.Close
		if appChatAdapter(ad) {
			// One application can trigger work before returning headers. Seal
			// the shared transport budget across targets and model fallbacks.
			budget.limit = budget.calls
			effects = true
		}
		if extension != nil {
			budget.trace.row.AdapterVersion = extension.TraceAdapterVersion()
		}
		inv.Attempts = budget.calls
		dispatched = dispatchedRoute(inv)
		defer budget.circuit.Finish(CircuitCanceled)
		if logContentEnabled {
			capturedUpstreamReqContent = snapshotUpstreamRequestBody(upReq)
		}
		payload.retainUpload(upReq)
		var sent bool
		tokens.uncertain = true
		if socket := payload.protocol.ws; socket != nil {
			sent = true
			resp, err = socket.exchange(payload.protocol, ch, upReq)
		} else if spark, ok := ad.(*sparkAdapter); ok {
			resp, sent, err = spark.exchange(r.clientFor(ch), upReq, credential)
		} else if legacy, ok := ad.(*legacyTextAdapter); ok {
			resp, sent, err = legacy.exchange(r.clientFor(ch), upReq, credential, func() error {
				return r.checkAttemptSource(origReqCtx, upReq.Context(), key, ch, attemptCredential{credID, model, credEnc}, budget)
			})
		} else {
			resp, sent, err = r.sendChatRequest(ch, extension, credID, credEnc, upReq)
		}
		budget.accountLimited = budget.recordCredentialResponse(origReqCtx, r.DB, ch, credID, model, credEnc, resp)
		if err != nil || resp != nil && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
			rejected := resp != nil && resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408
			r.settleTokens(origReqCtx, tokens, 0, !sent || rejected)
		}
		if stream {
			if !headersDone.CompareAndSwap(false, true) || firstByteTimedOut.Load() {
				fbTimer.Stop()
				if resp != nil && resp.Body != nil {
					_ = resp.Body.Close()
				}
				if err == nil {
					err = context.DeadlineExceeded
				}
			} else {
				fbTimer.Stop()
			}
		}
		if errors.Is(err, errLegacyRevoked) {
			budget.trace.fail(false, 0, false, false)
			budget.circuit.Finish(CircuitCanceled)
			r.release(hold.ID)
			finish(invocation.StatusUpstreamError, http.StatusServiceUnavailable, "channel unavailable after ticket exchange")
			relayErr(c, http.StatusServiceUnavailable, "channel unavailable")
			return chatDone
		}
		if extension != nil && (err != nil || resp.StatusCode < 200 || resp.StatusCode >= 300) {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			budget.trace.fail(sent, status, errors.Is(err, context.DeadlineExceeded), false)
			if sent && origReqCtx.Err() == nil && (status == 0 || status >= 500) {
				budget.circuit.Finish(CircuitFailure)
				r.observe(ch.ID, false)
			} else {
				budget.circuit.Finish(CircuitCanceled)
			}
			if resp != nil {
				_ = resp.Body.Close()
				inv.UpstreamErrorCode = extension.ErrorCategory(resp.StatusCode)
			}
			r.release(hold.ID)
			if err == nil && status == http.StatusTooManyRequests && inv.UpstreamErrorCode == "rate_limit" {
				// Only signed classifications enter the shared retry pool.
				// Publish the cooldown, then finish without redispatching.
				budget.reject(origReqCtx, r, resp, inv.UpstreamErrorCode, upstreamDisposition{}, effects)
				budget.applyWait(c.Writer.Header())
				finish(invocation.StatusUpstreamError, status, "adapter rate limited")
				writeUpstreamRejection(c, status, inv.UpstreamErrorCode)
				return chatDone
			}
			finish(invocation.StatusUpstreamError, http.StatusBadGateway, "adapter dispatch failed")
			relayErr(c, http.StatusBadGateway, "adapter dispatch failed")
			return chatDone
		}
		if err != nil {
			timedOut := firstByteTimedOut.Load() || errors.Is(err, context.DeadlineExceeded)
			budget.trace.fail(sent, 0, timedOut, !sent && !timedOut && budget.calls < budget.limit)
			activeCancelNonStream()
			activeCancelNonStream = func() {}
			activeSlotRelease()
			activeSlotRelease = func() {}
			// 下游客户端断连/超时（ctx 取消）不是渠道故障——绝不喂健康分/熔断（对抗 review CONFIRMED：
			// 否则客户端批量中止可硬熔断健康渠道），且换渠道重试也是继续对已死 ctx 打水漂，直接终止。
			if origReqCtx.Err() != nil {
				r.release(hold.ID)
				finish(invocation.StatusUpstreamError, 499, "client disconnected")
				return chatDone
			}
			r.Log.Warn("upstream unreachable", "channel", ch.ID, "attempt", inv.Attempts, "sent", sent)
			r.observe(ch.ID, false)               // 健康分：网络不可达 = 渠道可靠性失败
			budget.circuit.Finish(CircuitFailure) // 熔断：不可达计一次
			r.aff.evictTarget(context.Background(), ch.ID, finalConfigID(ch))
			cursor.fail(ch, 0, false)
			budget.transportFailure(sent)
			if firstByteTimedOut.Load() || errors.Is(err, context.DeadlineExceeded) {
				budget.status = http.StatusGatewayTimeout
				budget.again = false
			}
			lastStatus = budget.status
			resp = nil
			if !budget.eligible(origReqCtx, wire, 0) {
				break
			}
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			break // 成功
		}
		cancelRejection := activeCancelNonStream
		if stream {
			cancelRejection = streamCancel
		}
		errBody, truncated := readRejection(resp, cancelRejection)
		activeCancelNonStream = func() {}
		if resp.StatusCode == 404 {
			r.markModelForProbe(origReqCtx, ch, model)
		}
		disp := classifyUpstreamError(ch.Provider, resp.StatusCode, errBody)
		inv.UpstreamErrorCode = upstreamErrorCode(disp.Reason, errBody)
		if truncated {
			inv.UpstreamErrorCode = "upstream_error_body_truncated"
		}
		budget.reject(origReqCtx, r, resp, disp.replayCode, disp, effects)
		budget.trace.fail(true, resp.StatusCode, false, budget.eligible(origReqCtx, wire, 0))
		if healthPenalty(disp, resp.StatusCode) && !(disp.DisableChannel && ch.SelectedConfigID != 0) {
			r.observe(ch.ID, false) // 健康分：仅渠道整体可靠性失败（5xx/429/硬故障）；渠道特有 4xx 不计
		}
		if disp.DisableChannel || resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			r.aff.evictTarget(context.Background(), ch.ID, finalConfigID(ch))
		}
		// 不记原始上游错误体（审查 M-5）：可能回显请求片段/org 标识/prompt 碎片，
		// 违反"操作日志禁 payload/PII"红线。只记分类后的 reason。
		r.Log.Warn("upstream error", "channel", ch.ID, "attempt", attempt, "status", resp.StatusCode,
			"disable", disp.DisableChannel, "retryable", disp.Retryable, "reason", disp.Reason)
		if disp.DisableChannel {
			r.noteCredentialFailure(origReqCtx, ch, credID, disp.Reason, budget.circuit)
		}
		budget.circuit.Rejected(resp.StatusCode)
		lastStatus = budget.status
		resp = nil
		if origReqCtx.Err() != nil {
			r.release(hold.ID)
			finish(invocation.StatusUpstreamError, 499, "client disconnected")
			return chatDone
		}
		if !budget.eligible(origReqCtx, wire, 0) {
			activeSlotRelease()
			activeSlotRelease = func() {}
			break // 400/408/504/524 等：重试无意义，直接透传
		}
		activeSlotRelease()
		activeSlotRelease = func() {}
		cursor.fail(ch, credID, disp.DisableChannel)
	}
	if resp == nil {
		// 所有尝试失败：release 全额解冻，透传最后一个上游错误（或无渠道/舱壁满载）
		r.release(hold.ID)
		if origReqCtx.Err() != nil {
			finish(invocation.StatusUpstreamError, 499, "client disconnected")
			return chatDone
		}
		if lastStatus == 0 {
			if !last {
				return chatNextModel // 该模型无可用渠道或全满 → 降级下一模型
			}
			finish(invocation.StatusNoChannel, http.StatusServiceUnavailable, "no upstream available")
			relayErr(c, http.StatusServiceUnavailable, "no upstream available for this model")
			return chatDone
		}
		// 上游耗尽：仅"上游自身不行"类（5xx/429）降级下一模型；客户端 400 类绝不换模型
		// （换了也一样错，且掩盖真错误——设计 §4.4）。
		if !last && (budget.calls == 0 && lastStatus != http.StatusGatewayTimeout || budget.eligible(origReqCtx, wire, 0)) && (lastStatus >= 500 || lastStatus == http.StatusTooManyRequests) {
			return chatNextModel
		}
		// error_brief 只存状态摘要，不存上游错误体（红线 8：禁 payload 回流元数据）
		budget.applyWait(c.Writer.Header())
		inv.StatusCode = lastStatus
		r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedUpstreamReqContent, "", false, "")
		status, brief := dispatched.rejection(inv, lastStatus)
		finish(status, lastStatus, brief)
		writeUpstreamRejection(c, lastStatus, inv.UpstreamErrorCode)
		return chatDone
	}
	rawBody := wrapCompressedBody(resp)
	defer rawBody.Close()
	ad := lastAd
	if ad == nil {
		ad = adapterForChannel(ch)
	}

	// 上游响应校验（部署冒烟暴露）：200 但 content-type 非 JSON/SSE（如中转站返回 HTML 首页）
	// 判为上游异常——不透传垃圾、不误计费成 success。渠道级开关可放宽。
	if ch.EnforcesStrictResponse() && !IsLLMContentType(resp.Header.Get("Content-Type")) {
		r.aff.evictTarget(context.Background(), ch.ID, finalConfigID(ch))
		r.release(hold.ID)
		budget.trace.fail(true, resp.StatusCode, false, false)
		r.Log.Warn("upstream returned non-LLM content-type, rejecting", "channel", ch.ID)
		r.observe(ch.ID, false)
		budget.circuit.Finish(CircuitFailure)
		finish(invocation.StatusUpstreamError, http.StatusBadGateway, "upstream returned invalid response type")
		relayErr(c, http.StatusBadGateway, "upstream returned an invalid response (check channel base_url)")
		return chatDone
	}

	// 上游 request-id（找厂商开工单的唯一凭证，rc.6）；frt = 最后一次尝试开始 → 首字节
	if rid := resp.Header.Get("x-request-id"); rid != "" {
		inv.UpstreamRequestID = rid
	} else if rid := resp.Header.Get("request-id"); rid != "" {
		inv.UpstreamRequestID = rid
	}
	respBody := &firstByteReader{inner: rawBody, onFirst: func() {
		if !stream {
			inv.FRTMs = int(r.Now().Sub(attemptStart).Milliseconds())
		}
	}}

	// HTTP 2xx is provisional. Only a validated protocol terminal may
	// re-enable a target, clear failures or establish affinity.
	if count, ok := req["n"].(float64); ok && count > 0 {
		c.Set(chatChoiceCountKey, int(count))
	}

	// 7. 响应回传（adapter 转换）+ usage 抽取 + capture
	// 对外 model 名存 context：上游响应不含 model 名的 adapter（bedrock Converse）回显时读它，
	// 避免回给客户端 {"model":""}（对抗 review）。其它 adapter 用上游 resp.Model，忽略此值。
	c.Set(respModelKey, model)
	c.Set(respUpstreamModelKey, selectedUpstream)
	// 请求体大对象堆内存即时解钉：收到 2xx 响应头、进入长达 600s 的流传输之前彻底释放 req map 与 rawBody，
	// 防止数万条长连接把数百 KB~MB 的请求 AST 钉死在 Go 存活堆上。
	vendor := payload.protocol.vendor
	nativeVendor := vendor != nil && payload.protocol.decisions[endpointOf(ch)].level == levelNative
	if nativeVendor {
		vendor.selectNativeWriter(c, wire)
	}
	payload.release()
	req = nil
	body = nil

	var u usage
	var outBytes int
	var streamErr error
	var pending pendingChatJSON
	var ttc *thinkingToContentWriter
	var capW *logCaptureWriter
	origWriter := c.Writer
	capLimit := logCaptureJSONLimitBytes
	if stream {
		capLimit = logCaptureSSELimitBytes
	}
	if logContentEnabled {
		capW = newLogCaptureWriter(origWriter, capLimit, stream, logContentEnabled)
		c.Writer = capW
	}
	claude, projectingMessages := origWriter.(*anthropicWriter)
	if projectingMessages {
		_, fromClaude := ad.(anthropicAdapter)
		_, fromVertex := ad.(vertexAdapter)
		claude.st.external = !(fromClaude || fromVertex && vertexClaudeFromCtx(c))
	}
	if ch.ThinkingToContent == 1 && payload.protocol.operation == ModeChat && !nativeVendor && !projectingMessages {
		ttc = &thinkingToContentWriter{ResponseWriter: c.Writer, stream: stream}
		c.Writer = ttc
	}
	if stream {
		streamMax := ch.EffectiveStreamMaxDuration(cmp.Or(r.streamMaxDuration, StreamMaxDuration))
		streamIdle := ch.EffectiveStreamChunkIdleTimeout(cmp.Or(r.streamChunkIdleTimeout, StreamChunkTimeout))
		baseStreamCtx := streamGraceCtx
		if baseStreamCtx == nil {
			baseStreamCtx = c.Request.Context()
		}
		first := ch.EffectiveFirstByteTimeout(cmp.Or(r.upstreamFirstByteTimeout, UpstreamFirstByteTimeout))
		first = max(time.Nanosecond, first-r.Now().Sub(attemptStart))
		if !payload.started.IsZero() {
			streamMax = max(time.Nanosecond, streamMax-r.Now().Sub(payload.started))
		}
		runtimeStreamCtx := withStreamRuntime(baseStreamCtx, streamRuntimeCfg{
			firstProgress:  first,
			wire:           wire,
			cancelUpstream: streamCancel,
			grace:          StreamDisconnectGrace,
			maxDuration:    streamMax,
			chunkIdle:      streamIdle,
			heartbeatEvery: StreamHeartbeatInterval,
			origClientCtx:  origReqCtx,
			hbWriter:       wire,
		})
		origReq := c.Request
		c.Request = origReq.WithContext(runtimeStreamCtx)
		u, outBytes, streamErr = ad.pipeSSE(c, respBody)
		c.Request = origReq
	} else {
		wire.pendingChat = &pending
		u, outBytes, streamErr = ad.pipeJSON(c, respBody)
		wire.pendingChat = nil
	}
	if ttc != nil {
		if stream || streamErr == nil {
			ttc.finalize()
		}
		c.Writer = origWriter
	} else if capW != nil {
		c.Writer = origWriter
	}
	if origReqCtx.Err() != nil && !u.completed {
		streamErr = context.Canceled
	}
	diagnostic, brief := streamDiagnostic(streamErr)
	inv.UpstreamErrorCode = diagnostic
	if streamErr != nil && diagnostic == "" {
		if _, ok := ad.(*ExtensionCall); ok {
			// Internal classification only. Keep the public status, body and
			// the decision about whether this response was committed intact.
			inv.UpstreamErrorCode = extensionResponseCode(streamErr)
		}
	}
	if streamErr != nil && !errors.Is(streamErr, errResponseIncomplete) && !wire.committed && origReqCtx.Err() == nil {
		code := upstreamFailureStatus(streamErr)
		// Record the uncommitted upstream outcome before writing a gateway
		// error. The first gateway error byte is never model content.
		result := resolveAttempt(u, streamErr, wire, nil)
		budget.trace.complete(result, resp.StatusCode, u.CompletionTokens, u.Present && !u.missingOutput)
		r.release(hold.ID)
		if result.capacity {
			budget.circuit.Finish(CircuitCanceled)
		} else {
			r.observe(ch.ID, false)
			budget.circuit.Finish(CircuitFailure)
			r.aff.evictTarget(context.Background(), ch.ID, finalConfigID(ch))
		}
		c.Header("Content-Type", "application/json")
		msg := "upstream did not return a valid response"
		if errors.Is(streamErr, errStreamReadFail) {
			msg = "upstream read failed"
		}
		relayErr(c, code, cmp.Or(brief, msg))
		finalizeBridge(origWriter)
		finish(invocation.StatusUpstreamError, code, cmp.Or(brief, "invalid upstream response"))
		return chatDone
	}
	if origReqCtx.Err() == nil && wire.writeErr == nil {
		finalizeBridge(origWriter)
		// A valid Chat response may not project to the requested dialect.
		// Delivery, terminal status and billing follow the actual projection.
		if projectingMessages {
			if stream {
				outBytes = claude.st.modelBytes
			}
			if claude.st.failed {
				if streamErr == nil {
					streamErr = errInvalidOutput
				}
				u.completed = false
				u.FinishReason = ""
				if claude.st.modelBytes == 0 {
					u = usage{metadataOnly: true}
				}
			} else if claude.st.finish != "" {
				u.FinishReason = claude.st.finish
			}
		}
		if g, ok := origWriter.(*geminiInboundWriter); ok && g.bridge.failed && wire.writeErr == nil {
			if streamErr == nil {
				streamErr = errInvalidOutput
			}
			u.completed = false
			if !g.bridge.delivered {
				u = usage{metadataOnly: true}
			}
		}
	}
	terminalErr := streamErr
	if errors.Is(streamErr, errClientDelivery) && u.completed {
		terminalErr = nil
	}
	result := resolveAttempt(u, terminalErr, wire, origReqCtx.Err())
	reportedOut, reportedUsage := u.CompletionTokens, u.Present && !u.missingOutput
	if pending.out == nil {
		budget.trace.complete(result, resp.StatusCode, reportedOut, reportedUsage)
	}
	if stream && budget.trace != nil {
		inv.FRTMs = int(budget.trace.row.FirstContentUs / 1000)
	}
	if result.healthy() {
		r.enableChannelIfDisabled(ch)
		r.resetKeyFailures(credID)
		budget.circuit.Finish(CircuitSuccess)
		if inv.FRTMs > 0 {
			r.observeFRT(ch.ID, float64(inv.FRTMs))
		}
		if observed.valid && result.delivery == "delivered" {
			r.aff.save(origReqCtx, observed, affinityWinner)
		}
	} else if result.terminal != "unknown" {
		r.observe(ch.ID, false)
		budget.circuit.Finish(CircuitFailure)
		r.aff.evictTarget(context.Background(), ch.ID, finalConfigID(ch))
	}
	if errors.Is(streamErr, errResponseIncomplete) {
		streamErr = nil
	}
	if result.delivery == "failed" || result.delivery == "canceled" {
		streamErr = errClientDelivery
		if result.bytes == 0 && !u.Present && !u.completed {
			r.release(hold.ID)
			finish(invocation.StatusUpstreamError, 499, "client disconnected")
			return chatDone
		}
	}
	r.settleTokens(origReqCtx, tokens, u.PromptTokens+u.CompletionTokens, u.Present && !u.missingInput && !u.missingOutput)
	if streamErr != nil && u.metadataOnly && u.Present {
		// Do not estimate either missing half from a frame containing no
		// model output. Preserve explicit counters, including zeroes.
		u.missingInput, u.missingOutput = false, false
	}
	if streamErr != nil && u.metadataOnly && !u.Present {
		// Keep the conservative rate reservation separate from payment.
		// Do not bill a per-request fee or estimate tokens from framing.
		r.release(hold.ID)
		code := upstreamFailureStatus(streamErr)
		if errors.Is(streamErr, errClientDelivery) {
			code = 499
		}
		finish(invocation.StatusUpstreamError, code, cmp.Or(brief, "stream ended before model output"))
		return chatDone
	}
	inv.UsageSource = invocation.UsageSourceUpstream
	// 第三档兜底（**按字段独立判定**）：上游缺某项 usage 就按估算补（宁可少收不多收）。
	// 必须分字段而非 &&：Anthropic 流式 message_start 早置 prompt、completion 仅末帧给，
	// 客户端中途断连会留下 prompt>0 & completion=0；若合并判定会用 completion=0 结算，
	// 把已下发的输出近乎免费计费（BUG-H2 收入泄漏）。
	if u.PromptTokens == 0 && (!u.Present || u.missingInput) {
		u.PromptTokens = estIn
		inv.UsageSource = invocation.UsageSourceEstimated
	}
	if u.CompletionTokens == 0 && (!u.Present || u.missingOutput) {
		u.CompletionTokens = EstimateTokens(outBytes)
		inv.UsageSource = invocation.UsageSourceEstimated
	}
	if inv.UsageSource == invocation.UsageSourceEstimated {
		r.Log.Warn("usage missing/partial from upstream, estimated", "channel", ch.ID, "model", model)
	}

	// BYOK（0044）：命中自有渠道按费率结算（非 BYOK 因子恒为 1）
	byok := r.byokFactor(ch, key.OrgID)
	binding, bRule, price, timeMult = r.settleBillingContext(ch, model, bRule, timeMult, price, inv)
	cw5m, cw1h := u.CacheWrites()          // Anthropic 写缓存溢价（1.25x/2x 输入价，差额补收）
	aIn, aOut := u.AudioIn(), u.AudioOut() // 音频 token 价差补收（gpt-4o-audio 等，≈16× 文本价）
	var actual decimal.Decimal
	var reason string
	if bRule != nil {
		actual, reason = computeBillingRuleActual(binding, bRule, u, cw5m, cw1h, aIn, groupRatio, byok, timeMult, reqServiceTier)
	} else {
		actual = price.ChatCost(u.PromptTokens, u.Cached(), u.CompletionTokens).
			Add(price.CacheWriteSurcharge(cw5m, cw1h)).
			Add(price.AudioSurcharge(aIn, aOut)).Mul(groupRatio).Mul(byok).Round(8)
		reason = fmt.Sprintf("model=%s in=%d cached=%d out=%d ×%s", model, u.PromptTokens, u.Cached(), u.CompletionTokens, groupRatio)
		if cw5m > 0 || cw1h > 0 {
			reason += fmt.Sprintf(" cw5m=%d cw1h=%d", cw5m, cw1h)
		}
		if aIn > 0 || aOut > 0 {
			reason += fmt.Sprintf(" audioIn=%d audioOut=%d", aIn, aOut)
		}
		if !byok.Equal(decimalOne) {
			reason += " byok×" + byok.String()
		}
	}
	settleCtx, cancelSettle := context.WithTimeout(context.WithoutCancel(origReqCtx), 15*time.Second)
	defer cancelSettle()
	var overage = decimal.Zero
	if err := r.commitUsage(settleCtx, hold.AccountID, func(tx *gorm.DB) error {
		var err error
		overage, err = ledger.SettleHoldExact(tx, hold.ID, actual, "usage", model, reason)
		return err
	}); err != nil {
		// 响应已发出，结算失败只能告警人工对账（journal 漂移自检会兜住）
		r.Log.Error("SETTLE FAILED — manual reconcile needed", "hold", hold.ID, "err", err)
	}
	if overage.IsPositive() {
		r.Log.Warn("usage overage beyond hold", "hold", hold.Amount, "actual", actual, "overage", overage)
	}

	inv.PromptTokens, inv.CompletionTokens, inv.CostUSD = u.PromptTokens, u.CompletionTokens, actual
	// 排障闭环（0045）：真实 finish_reason + 缓存/思考 token 拆分进观测层。
	// finish_reason 截断到列宽内（对抗 review：中转渠道可回传任意超长值，否则整批 invocation
	// 插入在 MySQL 严格模式下失败、丢计费审计元数据）。成功路径清 UpstreamErrorCode——
	// 换渠道重试成功后不该携带前次失败尝试的错误码（对抗 review：与胜出渠道 request_id 错配）。
	inv.FinishReason = clipMeta(u.FinishReason, 31)
	inv.CachedTokens, inv.ReasoningTokens = u.Cached(), u.CompletionTokensDetails.ReasoningTokens
	// 预留→实际对账（P0-3）：used_amount 已 +holdAmount，这里 +(actual-hold) 使其落到真实 actual；
	// 标记 settled 让上面的退还 defer 不再触发。已交付的部分 token 照实计费（actual），不退。
	r.settleKeyQuota(settleCtx, quotaHold, actual)
	quotaSettled = true
	if pending.out != nil {
		result = pending.deliver(origReqCtx, wire, u)
		budget.trace.complete(result, resp.StatusCode, reportedOut, reportedUsage)
		if result.delivery != "delivered" {
			streamErr = errClientDelivery
		} else if observed.valid {
			r.aff.save(origReqCtx, observed, affinityWinner)
		}
	}
	rawResp := capW.String()
	// P1-5：流中途 stall/读错误/600s 会话上限断开 → 已发 200 头的截断流，照实计费但**不可记为 success**。
	// 已开始写响应，绝不换模型（设计 §4.4）。
	effDisc := groupRatio.Mul(binding.EffectiveDiscount()).Mul(byok)
	srcLabel := pricing.DiscountSourceLabel(binding, groupRatio, byok)
	unit := pricing.CurrencyUnit(r.DB)
	var billingDetail string
	if bRule != nil {
		billingDetail = pricing.FormatBillingDetail(reason, effDisc, srcLabel, holdAmount, actual, unit)
	} else {
		billingDetail = pricing.FormatFallbackTokenDetail(
			u.PromptTokens, u.Cached(), u.CompletionTokens, cw5m, cw1h, aIn, aOut,
			price.InputUSDPer1M, price.CachedInputUSDPer1M, price.OutputUSDPer1M,
			effDisc, srcLabel, holdAmount, actual, unit,
		)
	}
	usageFallback := buildUsageOnlyJSON(u)
	if streamErr != nil {
		if errors.Is(streamErr, errClientDelivery) {
			inv.UpstreamErrorCode = "client_disconnected"
			r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedUpstreamReqContent, rawResp, stream, billingDetail, usageFallback)
			finish(invocation.StatusUpstreamError, 499, "client disconnected")
			return chatDone
		}
		if diagnostic != "" {
			inv.StatusCode = upstreamFailureStatus(streamErr)
			r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedUpstreamReqContent, rawResp, stream, billingDetail, usageFallback)
			r.Log.Warn("stream interrupted after partial output", "channel", ch.ID, "model", model, "code", diagnostic)
			finish(invocation.StatusUpstreamError, inv.StatusCode, brief)
			return chatDone
		}
		inv.StatusCode = http.StatusBadGateway
		r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedUpstreamReqContent, rawResp, stream, billingDetail, usageFallback)
		r.Log.Warn("upstream stream ended abnormally — recording as upstream_error",
			"channel", ch.ID, "model", model, "err", streamErr)
		finish(invocation.StatusUpstreamError, http.StatusBadGateway, "upstream stream ended abnormally")
		return chatDone
	}
	inv.StatusCode = http.StatusOK
	r.attachInvocationContent(inv, logContentEnabled, capturedReqContent, capturedUpstreamReqContent, rawResp, stream, billingDetail, usageFallback)
	// The legacy aggregate counts a valid length-limited response as
	// delivered. Attempt telemetry records incomplete and refused separately.
	finish(invocation.StatusSuccess, http.StatusOK, "")
	return chatDone
}

func (r *Relay) release(holdID uint64) {
	if err := dberr.RetryCompletionTransaction(r.DB, func(tx *gorm.DB) error {
		return ledger.Release(tx, holdID)
	}); err != nil {
		r.Log.Error("RELEASE FAILED — funds stuck in hold", "hold", holdID, "err", err)
	}
}

// disableChannel 异步禁用渠道（知识库 §2.2）。一次成功请求会自动重启用（见 enableChannelIfDisabled）。
// 用独立 goroutine + 新 context，不依赖已可能结束的请求 context。
func (r *Relay) disableChannel(channelID uint64, reason string) {
	r.autoDisabled.Store(channelID, struct{}{})
	r.aff.evictChannel(context.Background(), channelID)
	go func() {
		if err := r.DB.Model(&Channel{}).Where("id = ? AND status = 1", channelID).
			Update("status", 2).Error; err != nil { // 2 = auto-disabled
			r.Log.Error("channel auto-disable failed", "channel", channelID, "err", err)
			return
		}
		r.broadcastInvalidate(KindChannel, "") // 渠道快照即时失效（本地 + 跨实例），坏渠道不再被选
		r.Log.Warn("channel auto-disabled", "channel", channelID, "reason", reason)
	}()
}

// enableChannelIfDisabled：成功请求后清零失败计数；仅当渠道被标记为 auto-disabled 时才异步写库恢复。
func (r *Relay) enableChannelIfDisabled(ch *Channel) {
	if ch == nil {
		return
	}
	r.resetFailures(ch.ID)
	r.observe(ch.ID, true)       // 健康分：一次成功（三类 relay 共用此成功钩子）
	r.clearSuggestDisable(ch.ID) // 渠道又好了 → 撤销禁用建议（B-2，共用钩子覆盖 chat/failover/realtime）
	_, tracked := r.autoDisabled.LoadAndDelete(ch.ID)
	if !tracked && ch.Status != 2 {
		return
	}
	go func(chID uint64) {
		res := r.DB.Model(&Channel{}).Where("id = ? AND status = 2", chID).Update("status", 1)
		if res.Error == nil && res.RowsAffected > 0 {
			r.broadcastInvalidate(KindChannel, "") // 重启用的渠道即时回到快照可被选
			r.Log.Info("channel auto-re-enabled after success", "channel", chID)
		}
	}(ch.ID)
}

// ---- 热读缓存包裹（WS-2）----
// 一律用 r.DB（裸库）加载，不用请求级 rdb：缓存值跨请求共享，绑某个请求 context 会让该请求
// 断连时取消别人正复用的加载查询。代价：填充那一次查询不随客户端断连取消（极快小表，净收益正）。

// cachedChannels 返回 status=1 活跃渠道快照（8s TTL），同时刷新 autoDisabled 集合并预解密启用密钥。
func (r *Relay) cachedChannels() ([]Channel, error) {
	return r.channels.getOrLoad(func() ([]Channel, error) {
		var allChs []Channel
		if err := r.DB.Where("status IN (1, 2)").Order("priority DESC, id").Find(&allChs).Error; err != nil {
			return nil, err
		}
		chs := make([]Channel, 0, len(allChs))
		var disabledIDs []uint64
		for _, ch := range allChs {
			if ch.Status == 2 {
				disabledIDs = append(disabledIDs, ch.ID)
				continue
			}
			chs = append(chs, ch)
		}
		r.syncAutoDisabled(disabledIDs)

		var creds []ChannelCredential
		if err := r.DB.Where("status = ?", CredentialActive).Order("channel_id, id").Find(&creds).Error; err != nil {
			return nil, err
		}
		byChannel := make(map[uint64][]ChannelCredential, len(chs))
		for _, c := range creds {
			if r.Keyring != nil && c.CredentialEnc != "" {
				if p, err := r.Keyring.Decrypt(c.CredentialEnc); err == nil {
					c.plainCred = p
				}
			}
			byChannel[c.ChannelID] = append(byChannel[c.ChannelID], c)
		}
		for i := range chs {
			chs[i].Credentials = byChannel[chs[i].ID]
			chs[i].compile()
			if r.Keyring != nil && chs[i].CredentialEnc != "" && chs[i].compiled != nil {
				if p, err := r.Keyring.Decrypt(chs[i].CredentialEnc); err == nil {
					chs[i].compiled.plainCred = p
				}
			}
		}
		return chs, nil
	})
}

// cachedPrice 返回模型定价（45s TTL）。GetPrice 是纯函数，原样复用。
func (r *Relay) cachedPrice(model string) (*ModelPrice, error) {
	return r.prices.getOrLoad(model, func() (*ModelPrice, error) {
		return GetPrice(r.DB, model)
	})
}

// cachedRatio 返回 (org,model) 最终倍率（45s TTL）。整体作一个值缓存，保证 hold/capture 取同值
// （不拆一层/二层，不破坏合并语义）。任何异常回退 1（绝不返回 0 倍率致免费/错算钱）。
func (r *Relay) cachedRatio(org uint64, model string) decimal.Decimal {
	return r.cachedRatioForGroup(org, "", model)
}

func (r *Relay) cachedRatioForGroup(org uint64, group, model string) decimal.Decimal {
	v, err := r.ratios.getOrLoad(ratioKey{org, group, model}, func() (decimal.Decimal, error) {
		return EffectiveRatioForGroup(r.DB, org, group, model), nil
	})
	if err != nil || !v.IsPositive() {
		return decimal.NewFromInt(1)
	}
	return v
}

func relayErr(c *gin.Context, code int, msg string) {
	if _, native := c.Writer.(*wireWriter); native && (ingressProtocol(c) == "anthropic" || ingressProtocol(c) == "gemini") {
		protocolIngressError(c, code, msg)
		return
	}
	if ingressProtocol(c) == "responses" {
		if code == 429 && c.Writer.Header().Get("Retry-After") == "" {
			c.Header("Retry-After", "60")
		}
		responsesErr(c, code, responsesErrTypeFor(code), msg)
		return
	}
	if code == http.StatusTooManyRequests && c.Writer.Header().Get("Retry-After") == "" {
		c.Header("Retry-After", "60") // 限流窗口 60s 固定，统一出口设置（文档承诺 429 带 Retry-After）
	}
	id := c.Writer.Header().Get("X-Request-Id")
	if id == "" {
		id = newRequestID()
		c.Header("X-Request-Id", id)
	}
	c.AbortWithStatusJSON(code, gin.H{"error": gin.H{"message": msg, "type": "laiai_relay_error", "request_id": id}})
}
