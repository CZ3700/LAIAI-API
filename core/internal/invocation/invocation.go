// Package invocation：Invocation Store 元数据层（设计 §6.1）。
//
// 当前实现是**元数据-only** 存储：只落计费/审计所需的元数据，**绝不**持久化
// request/response payload（零 payload 捕获＝最强隐私默认）。
//
// 写入纪律（红线）：
//   - 绝不阻塞 relay 热路径——Record() 非阻塞投递，队列满则丢弃并计数（"宁缺不卡"）
//   - error_brief 等字段禁 payload/PII 明文，只存分类后的状态摘要
//   - 元数据是计费审计的一部分，per-org zero-retention 只豁免 payload，不豁免元数据
//
// PayloadObjectKey 是为「未来可选的 payload 捕获」预留的指针列，**当前未实现、恒为空**。
// 若日后启用 payload 捕获（P1-4 决策：暂不落地，先不超承诺），落地前必须满足：
// payload 体信封加密后存对象存储（如 R2），本表只持加密对象键；并严格遵守 per-org
// zero-retention（豁免 org 不写指针/不上传）。在此之前任何 API 都不应回显该字段。
package invocation

import (
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/dberr"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 终态状态值
const (
	StatusSuccess             = "success"
	StatusUpstreamError       = "upstream_error"
	StatusNoChannel           = "no_channel"
	StatusInsufficientBalance = "insufficient_balance"

	UsageSourceUpstream  = "upstream"
	UsageSourceEstimated = "estimated"
)

// 调用模态（0040）：请求日志按模态过滤用。值是对外 API 契约（/api/usage?modality=），只增不改。
const (
	ModalityChat        = "chat" // 含 anthropic/responses 入站方言（同一 chat 主链路）
	ModalityEmbeddings  = "embeddings"
	ModalityRerank      = "rerank"
	ModalityImage       = "image" // generations + edits + variations
	ModalityAudioSpeech = "audio_speech"
	ModalityAudioSTT    = "audio_transcription" // transcriptions + translations
	ModalityRealtime    = "realtime"
	ModalityVideo       = "video"
	ModalityMusic       = "music"
)

type Invocation struct {
	ID               uint64          `gorm:"primaryKey" json:"id"`
	OrgID            uint64          `gorm:"column:org_id" json:"-"`
	UserID           *uint64         `gorm:"column:user_id" json:"user_id,omitempty"`
	APIKeyID         uint64          `gorm:"column:api_key_id" json:"api_key_id"`
	RequestID        string          `gorm:"column:request_id" json:"request_id"`
	Model            string          `gorm:"column:model" json:"model"`
	Modality         string          `gorm:"column:modality" json:"modality,omitempty"` // 调用模态（0040）：chat|embeddings|rerank|image|audio_speech|audio_transcription|realtime|video|music；空=历史行
	ChannelID        uint64          `gorm:"column:channel_id" json:"-"`                // 渠道归属是平台内部信息
	Provider         string          `gorm:"column:provider" json:"-"`
	Status           string          `gorm:"column:status" json:"status"`
	StatusCode       int             `gorm:"column:status_code" json:"status_code"`
	IsStream         bool            `gorm:"column:is_stream" json:"is_stream"`
	Attempts         int             `gorm:"column:attempts" json:"-"`
	PromptTokens     int64           `gorm:"column:prompt_tokens" json:"prompt_tokens"`
	CompletionTokens int64           `gorm:"column:completion_tokens" json:"completion_tokens"`
	CostUSD          decimal.Decimal `gorm:"column:cost_usd" json:"cost_usd"`
	UsageSource      string          `gorm:"column:usage_source" json:"usage_source,omitempty"`
	FRTMs            int             `gorm:"column:frt_ms" json:"frt_ms"`
	DurationMs       int             `gorm:"column:duration_ms" json:"duration_ms"`
	// upstream_request_id 对请求所有者可见（排障闭环，顶级审计修排名 5）：这是开发者（尤其 BYOK）
	// 找厂商开工单的唯一凭证。id 本身是不透明串，不泄露渠道归属（ChannelID/Provider 仍 json:"-"）。
	UpstreamRequestID string `gorm:"column:upstream_request_id" json:"upstream_request_id,omitempty"`
	ErrorBrief        string `gorm:"column:error_brief" json:"error_brief,omitempty"`
	PayloadObjectKey  string `gorm:"column:payload_object_key" json:"-"`
	// 排障闭环增列（0045）：详情字段真实化。FinishReason/Protocol 空=历史行或非 chat。
	// UpstreamErrorCode 仅存分类 reason 或上游错误体白名单 code/type 枚举（红线 7/8：无自由文本）。
	FinishReason      string `gorm:"column:finish_reason" json:"finish_reason,omitempty"`
	Protocol          string `gorm:"column:protocol" json:"protocol,omitempty"`
	CachedTokens      int64  `gorm:"column:cached_tokens" json:"cached_tokens"`
	ReasoningTokens   int64  `gorm:"column:reasoning_tokens" json:"reasoning_tokens"`
	UpstreamErrorCode string `gorm:"column:upstream_error_code" json:"upstream_error_code,omitempty"`
	// 访客侧元数据（请求日志详情 CLIENT 栏）：真实 IP 经 Caddy XFF；UA/Referer 截断。属请求元数据非 payload。
	ClientIP           string             `gorm:"column:client_ip" json:"client_ip,omitempty"`
	UserAgent          string             `gorm:"column:user_agent" json:"user_agent,omitempty"`
	Referer            string             `gorm:"column:referer" json:"referer,omitempty"`
	ForwardRuleEID     string             `gorm:"column:forward_rule_eid" json:"forward_rule_eid,omitempty"`
	BillingRulePID     string             `gorm:"column:billing_rule_pid" json:"billing_rule_pid,omitempty"`
	UpstreamCostRatio  decimal.Decimal    `gorm:"column:upstream_cost_ratio" json:"-"`
	GroupName          string             `gorm:"column:group_name" json:"group_name,omitempty"`
	ChannelConfigID    uint64             `gorm:"column:channel_config_id" json:"-"`
	Endpoint           string             `gorm:"column:endpoint" json:"endpoint,omitempty"`
	UpstreamURL        string             `gorm:"column:upstream_url" json:"-"`
	ActionType         string             `gorm:"column:action_type" json:"action_type,omitempty"`
	ModelMID           string             `gorm:"column:model_mid" json:"model_mid,omitempty"`
	ChannelYID         string             `gorm:"column:channel_yid" json:"channel_yid,omitempty"`
	ChannelGroupAID    string             `gorm:"column:channel_group_aid" json:"channel_group_aid,omitempty"`
	RequestContent     string             `gorm:"column:request_content" json:"-"`
	ResponseContent    string             `gorm:"column:response_content" json:"-"`
	UpstreamReqContent string             `gorm:"column:upstream_req_content" json:"-"`
	BillingDetail      string             `gorm:"column:billing_detail" json:"-"`
	CreatedAt          time.Time          `gorm:"column:created_at;autoCreateTime:milli" json:"created_at"`
	PendingContent     *InvocationContent `gorm:"-" json:"-"`
}

func (Invocation) TableName() string { return "logs" }

const (
	defaultBuffer           = 4096
	pgTotalBuffer           = 32768
	batchSize               = 64
	pgBatchSize             = 256
	flushInterval           = 250 * time.Millisecond
	dailyStatsFlushInterval = time.Second
)

type recorderShard struct {
	ch chan *Invocation
}

// Recorder：无锁热路径异步批量写入器。PostgreSQL 下按多核分片并行批量 INSERT，
// usage_daily_stats 在内存中合并后由独立聚合协程每 1s 批量 Upsert，避免多分片行锁争用。
// 写库失败只告警不重试（元数据尽力而为；计费事实源是 journal，不依赖本表）。
type Recorder struct {
	attempts attemptQueue
	db       *gorm.DB
	log      *slog.Logger
	shards   []recorderShard
	batchSz  int
	seq      atomic.Uint64
	closing  atomic.Bool
	inFlight atomic.Int64
	wg       sync.WaitGroup
	dropped  atomic.Int64

	dailyMu       sync.Mutex
	dailyPending  map[dailyStatKey]*UsageDailyStat
	dailyStop     chan struct{}
	dailyStopOnce sync.Once
	dailyWG       sync.WaitGroup
	locMu         sync.RWMutex
	locFn         func() *time.Location
}

// SetLocation configures the site operational timezone provider used for real-time usage_daily_stats rollups.
func (r *Recorder) SetLocation(fn func() *time.Location) {
	if r == nil {
		return
	}
	r.locMu.Lock()
	r.locFn = fn
	r.locMu.Unlock()
}

func (r *Recorder) location() *time.Location {
	if r == nil {
		return resolveSyncLoc(nil)
	}
	r.locMu.RLock()
	fn := r.locFn
	r.locMu.RUnlock()
	if fn != nil {
		return resolveSyncLoc(fn())
	}
	return resolveSyncLoc(nil)
}

func NewRecorder(db *gorm.DB, log *slog.Logger) *Recorder {
	numShards := 1
	bufPerShard := defaultBuffer
	bSize := batchSize
	if db != nil && db.Dialector.Name() == "postgres" {
		numShards = min(max(runtime.GOMAXPROCS(0)/2, 2), 8)
		bufPerShard = max(512, pgTotalBuffer/numShards)
		bSize = pgBatchSize
	}
	r := &Recorder{
		db:           db,
		log:          log.With("component", "invocation"),
		shards:       make([]recorderShard, numShards),
		batchSz:      bSize,
		dailyPending: make(map[dailyStatKey]*UsageDailyStat, 64),
		dailyStop:    make(chan struct{}),
	}
	if db != nil && db.Dialector.Name() == "postgres" {
		r.attempts.input = make(chan Attempt, 4096)
		r.wg.Add(1)
		go r.attemptWorker()
	}
	r.dailyWG.Add(1)
	go r.dailyWorker(r.dailyStop)
	for i := range r.shards {
		r.shards[i].ch = make(chan *Invocation, bufPerShard)
		r.wg.Add(1)
		go r.worker(&r.shards[i])
	}
	return r
}

// Record 无锁非阻塞投递。队列满 → 丢弃 + 计数告警（绝不阻塞 relay 热路径）。
func (r *Recorder) Record(inv *Invocation) {
	if r == nil || inv == nil {
		return
	}
	r.inFlight.Add(1)
	defer r.inFlight.Add(-1)
	if r.closing.Load() || len(r.shards) == 0 || r.db == nil {
		r.dropped.Add(1)
		return
	}
	idx := r.seq.Add(1) % uint64(len(r.shards))
	select {
	case r.shards[idx].ch <- inv:
	default:
		if n := r.dropped.Add(1); n%100 == 1 {
			r.log.Warn("invocation queue full, records dropped", "total_dropped", n)
		}
	}
}

// Dropped 返回累计丢弃数（暴露给指标）。
func (r *Recorder) Dropped() int64 { return r.dropped.Load() }

// Close 停止接收、排空所有分片队列并同步落盘全部内存日统计（优雅停机路径调用；幂等）。
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	if r.closing.CompareAndSwap(false, true) {
		for r.inFlight.Load() > 0 {
			runtime.Gosched()
		}
		if r.attempts.input != nil {
			close(r.attempts.input)
		}
		for i := range r.shards {
			close(r.shards[i].ch)
		}
	}
	r.wg.Wait()
	r.dailyStopOnce.Do(func() {
		if r.dailyStop != nil {
			close(r.dailyStop)
		}
	})
	r.dailyWG.Wait()
}

func (r *Recorder) accumulateDailyStats(batch []*Invocation) {
	if len(batch) == 0 {
		return
	}
	r.dailyMu.Lock()
	if r.dailyPending == nil {
		r.dailyPending = make(map[dailyStatKey]*UsageDailyStat, len(batch))
	}
	foldDailyStatsInto(r.dailyPending, batch, r.location())
	r.dailyMu.Unlock()
}

func (r *Recorder) flushDailyStats() {
	r.dailyMu.Lock()
	if len(r.dailyPending) == 0 {
		r.dailyMu.Unlock()
		return
	}
	snapshot := r.dailyPending
	r.dailyPending = make(map[dailyStatKey]*UsageDailyStat, min(len(snapshot), 256))
	r.dailyMu.Unlock()

	rows := sortDailyStatMap(snapshot)
	if err := UpsertDailyStatRows(r.db, rows); err != nil && !isMissingDailyStatsTable(err) {
		r.log.Warn("invocation daily stats rollup failed", "rows", len(rows), "err", err)
	}
}

func (r *Recorder) dailyWorker(stopCh <-chan struct{}) {
	defer r.dailyWG.Done()
	ticker := time.NewTicker(dailyStatsFlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			r.flushDailyStats()
		case <-stopCh:
			r.flushDailyStats()
			return
		}
	}
}

func (r *Recorder) worker(sh *recorderShard) {
	defer r.wg.Done()
	batch := make([]*Invocation, 0, r.batchSz)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	flush := func() {
		if len(batch) == 0 {
			return
		}
		for _, inv := range batch {
			if inv.ActionType == "" {
				inv.ActionType = ActionTypeFor(inv.Modality, "")
			}
			if inv.PendingContent != nil {
				if inv.RequestContent == "" {
					inv.RequestContent = inv.PendingContent.RequestContent
				}
				if inv.ResponseContent == "" {
					inv.ResponseContent = inv.PendingContent.ResponseContent
				}
				if inv.UpstreamReqContent == "" {
					inv.UpstreamReqContent = inv.PendingContent.UpstreamReqContent
				}
				if inv.BillingDetail == "" {
					inv.BillingDetail = inv.PendingContent.BillingDetail
				}
			}
		}
		// The worker drains at batchSz, so this is one atomic insert.
		if err := dberr.RetryCompletion(r.db, func(db *gorm.DB) error {
			return db.CreateInBatches(batch, r.batchSz).Error
		}); err != nil {
			total := r.dropped.Add(int64(len(batch)))
			r.log.Error("log batch insert failed", "count", len(batch), "total_dropped", total)
		} else {
			r.accumulateDailyStats(batch)
		}
		clear(batch)
		batch = batch[:0]
	}
	for {
		select {
		case inv, ok := <-sh.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, inv)
			if len(batch) >= r.batchSz {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

// PurgeOlderThan 删除 cutoff 之前的记录，分批进行（避免长事务锁表）。
// 返回删除总数。SQLite/MySQL 双方言兼容（先选 id 再删，不依赖 DELETE...LIMIT）。
func PurgeOlderThan(db *gorm.DB, cutoff time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	var total int64
	for {
		var ids []uint64
		if err := db.Model(&Invocation{}).Where("created_at < ?", cutoff).
			Order("id").Limit(batch).Pluck("id", &ids).Error; err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}
		if cerr := db.Where("invocation_id IN ?", ids).Delete(&InvocationContent{}).Error; cerr != nil && !isMissingContentTableErr(cerr) {
			return total, cerr
		}
		res := db.Where("id IN ?", ids).Delete(&Invocation{})
		if res.Error != nil {
			return total, res.Error
		}
		total += res.RowsAffected
		if len(ids) < batch {
			return total, nil
		}
	}
}
