// Package task：异步任务编排（设计 §4.4 Task API；蓝本知识库 §6.2）。
// Seedance 类视频/图像生成的"提交→轮询→取产物"模式。
//
// 资金不变量：提交时 CreateHold（按计费快照估算）→ SUCCESS 时 SettleHoldExact（按上游
// 真实 completion_tokens）→ FAILURE/超时 Release 全退。终态转换 + 结算在同一事务内，
// CAS（WHERE status IN ...）防双重结算（NewAPI 任务系统陷阱 1）。
package task

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"

	pollBatch                  = 50
	defaultTaskTimeout         = 30 * time.Minute
	defaultCallbackBindTimeout = 15 * time.Minute
)

type Task struct {
	dashScopeImages   *relay.DashScopeImages
	hideArtifacts     bool
	Artifacts         []ArtifactView `gorm:"-" json:"artifacts,omitempty"`
	expiry            bool
	terminalReason    string
	rejectedID        string
	nativeAck         string
	transitionErr     error
	receipt           *taskVendorEvent
	owned             bool
	WorkflowVersion   int    `gorm:"column:workflow_version;->" json:"-"`
	Phase             string `gorm:"-" json:"phase,omitempty"`
	Stage             int    `gorm:"-" json:"stage,omitempty"`
	ReasonCode        string `gorm:"-" json:"reason_code,omitempty"`
	Revision          uint64 `gorm:"-" json:"revision,omitempty"`
	NextPollMS        int64  `gorm:"-" json:"next_poll_ms,omitempty"`
	run               *taskRun
	ID                uint64          `gorm:"primaryKey" json:"-"`
	TaskID            string          `gorm:"column:task_id" json:"id"`
	OrgID             uint64          `gorm:"column:org_id" json:"-"`
	UserID            *uint64         `gorm:"column:user_id" json:"-"`
	APIKeyID          uint64          `gorm:"column:api_key_id" json:"-"`
	Model             string          `gorm:"column:model" json:"model"`
	UpstreamModel     string          `gorm:"column:upstream_model" json:"-"`
	Modality          string          `gorm:"column:modality" json:"modality,omitempty"`
	Action            string          `gorm:"column:action" json:"action,omitempty"`
	ChannelID         uint64          `gorm:"column:channel_id" json:"-"`
	Provider          string          `gorm:"column:provider" json:"-"`
	Status            string          `gorm:"column:status" json:"status"`
	Progress          int             `gorm:"column:progress" json:"progress"`
	FailReason        string          `gorm:"column:fail_reason" json:"fail_reason,omitempty"`
	UpstreamTaskID    string          `gorm:"column:upstream_task_id" json:"-"`
	ResultURL         string          `gorm:"column:result_url" json:"result_url,omitempty"`
	ResultRef         string          `gorm:"column:result_ref" json:"-"` // 产物内部引用（0038）：平台 content 代理取流用，绝不外泄（veo URI 带渠道 key）
	HoldID            uint64          `gorm:"column:hold_id" json:"-"`
	CredentialID      uint64          `gorm:"column:credential_id" json:"-"` // 提交时选定的 key（0035）；轮询固定用它
	EstTokens         int64           `gorm:"column:est_tokens" json:"-"`
	ActualTokens      int64           `gorm:"column:actual_tokens" json:"completion_tokens,omitempty"`
	CostUSD           decimal.Decimal `gorm:"column:cost_usd" json:"cost_usd"`
	UpstreamCostRatio decimal.Decimal `gorm:"column:upstream_cost_ratio" json:"-"`
	PriceOutUSDPer1M  decimal.Decimal `gorm:"column:price_out_usd_per_1m" json:"-"` // 计费快照（陷阱 2）
	PricePerCallUSD   decimal.Decimal `gorm:"column:price_per_call_usd" json:"-"`   // 按次计价快照（0048）：MJ 等 PerCallUSD 模型结算依据
	HoldAmountUSD     decimal.Decimal `gorm:"column:hold_amount_usd" json:"-"`      // 冻结额快照 = key quota 预留额（0032）；0=旧行无预留
	GroupRatio        decimal.Decimal `gorm:"column:group_ratio" json:"-"`          // 计费倍率快照（0032）：hold 与结算同值纪律
	SubmittedAt       time.Time       `gorm:"column:submitted_at;autoCreateTime:milli" json:"submitted_at"`
	StartedAt         *time.Time      `gorm:"column:started_at" json:"started_at,omitempty"`
	FinishedAt        *time.Time      `gorm:"column:finished_at" json:"finished_at,omitempty"`
	UpdatedAt         time.Time       `gorm:"column:updated_at;autoUpdateTime:milli" json:"updated_at"`
	ForwardRuleEID    string          `gorm:"column:forward_rule_eid" json:"forward_rule_eid,omitempty"`
	BillingRulePID    string          `gorm:"column:billing_rule_pid" json:"billing_rule_pid,omitempty"`
	FeaturesJSON      string          `gorm:"column:features_json" json:"-"`
	RequestMetaJSON   string          `gorm:"column:request_meta_json" json:"-"`
	TimeMultiplier    decimal.Decimal `gorm:"column:time_multiplier" json:"-"`
	BillingDetail     string          `gorm:"column:billing_detail" json:"billing_detail,omitempty"`
	PollAttempts      int             `gorm:"column:poll_attempts" json:"-"`
	GroupName         string          `gorm:"column:group_name" json:"group_name,omitempty"`
	ChannelConfigID   uint64          `gorm:"column:channel_config_id" json:"-"`
}

func (Task) TableName() string { return "tasks" }

// Gate：数据面准入原语（keyGate 三项 + (org,model) 模型级限流），由 *relay.Relay 实现。
// task 不自建白名单/限流逻辑——与 chat 同一实例、同一 Redis/进程内窗口、同一语义（指令 P0-1）。
type Gate interface {
	GateKey(key *identity.APIKey, clientIP, model string) (code int, msg string, ok bool)
	AllowModelRate(orgID uint64, model string) (ok bool, rpm int)
	// AllowModelCreateRPM：平台级 (model) 受理窗口——火山官方 create_task_rpm 的我方
	// 镜像，保护上游账号配额；与 AllowModelRate 的 (org,model) 租户限流正交。
	// limit<=0 = 不限（直接放行，不产生窗口状态）。
	AllowModelCreateRPM(model string, limit int) bool
}

// RoutedPicker optionally exposes the in-memory O(1) group-isolated channel selector implemented by *relay.Relay.
type RoutedPicker interface {
	PickRoutedChannel(ctx context.Context, key *identity.APIKey, model string, attempt int, exclude, failedSubs map[uint64]bool) (*relay.Channel, error)
}

// Notifier：任务终态通知（§4.9 Notify）。task 包不依赖 notify 包（避免跨 bounded context），
// 由 server 装配时注入 *notify.Dispatcher.Emit 的适配。nil = 不通知（best-effort，绝不影响结算）。
type Notifier interface {
	Emit(orgID uint64, event string, payload map[string]any)
}

// AssetConvertError 表示视频前置素材转 asset:// 失败，客户端可直接按 400 处理。
type AssetConvertError struct {
	Message string
}

func (e *AssetConvertError) Error() string { return e.Message }

// AssetConverter 在规则启用 asset_convert / upstream_asset_convert 时将请求中的媒体 URL 转为 asset://。
type AssetConverter func(
	ctx context.Context,
	fwd *forward.ResolvedForward,
	orgID uint64,
	userID uint64,
	body map[string]any,
) ([]string, error)

// 通知事件名（与 notify 包常量对齐；此处独立声明避免包依赖倒置）。
const (
	eventTaskCompleted = "task.completed"
	eventTaskFailed    = "task.failed"
)

// Service：任务编排服务。M1 驻 core 进程，与 relay 同享 DB/Keyring。
type Service struct {
	MediaHosts          MediaHosts
	Extensions          *relay.ExtensionStore
	draining            atomic.Bool
	PollLease           time.Duration
	Dispatch            DispatchGate
	DB                  *gorm.DB
	Keyring             *crypto.Keyring
	Client              *http.Client
	Log                 *slog.Logger
	Now                 func() time.Time
	TaskTimeout         time.Duration        // 超过此时长未终态 → failed + 全退（陷阱 8：可配置，不硬编码）
	CallbackBindTimeout time.Duration        // 未回填 upstream_task_id 任务专属超时（防资金久冻）
	Gate                Gate                 // 准入（P0-1）：server 装配时注入 relay 实例；HandleCreate 缺装配即拒绝
	Rec                 *invocation.Recorder // 任务终态落 Invocation Store（请求日志可见视频消费）；nil=不记录
	Notify              Notifier             // 终态通知（§4.9）；nil=不通知（best-effort，绝不影响结算）
	Forward             *forward.Resolver    // 数据驱动转发规则解析器；nil=按默认 provider adaptor
	AssetConverter      AssetConverter       // 前置火山素材转换回调（asset_convert / upstream_asset_convert）
	CallbackSecret      []byte               // HMAC secret for vendor callback URL signing & safety_identifier derivation
	CallbackClient      *http.Client         // Outbound client for client callback_url delivery; nil = SSRF-guarded default
	PollConcurrency     int                  // 并发轮询协程数（PostgreSQL 默认 16）
	pollCursor          uint64               // 轮询游标（SQLite 兼容路径）：上次轮询到的最大 task id，回绕轮转。
	wakeCh              chan struct{}        // 提交新任务即时唤醒信号，消除空转
}

// Wake 非阻塞通知后台轮询器有新任务到达。
func (s *Service) Wake() {
	if s == nil || s.wakeCh == nil {
		return
	}
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// WakeChan 返回唤醒通道，供后台 worker select 等待。
func (s *Service) WakeChan() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.wakeCh
}

// emitNotify：best-effort 终态通知（payload 元数据-only，红线 7）。nil-safe。
func (s *Service) emitNotify(t *Task, event string) {
	if s.Notify == nil {
		return
	}
	s.Notify.Emit(t.OrgID, event, map[string]any{
		"task_id": t.TaskID, "model": t.Model, "status": t.Status,
		"cost_usd": t.CostUSD.StringFixed(8),
	})
}

func NewService(db *gorm.DB, kr *crypto.Keyring, log *slog.Logger) *Service {
	return &Service{
		Extensions:          relay.NewExtensionStore(db),
		DB:                  db,
		Keyring:             kr,
		Client:              relay.NewUpstreamClient(2 * time.Minute),
		Log:                 log,
		Now:                 time.Now,
		TaskTimeout:         defaultTaskTimeout,
		CallbackBindTimeout: defaultCallbackBindTimeout,
		wakeCh:              make(chan struct{}, 1),
	}
}

type SubmitInput struct {
	host           *hostProjection
	resolvedModel  string
	modelLimits    string
	parts          []videoPart
	parent         *Task
	videoWire      string
	versioned      bool
	protocol       nativeProtocol
	Action         string
	ParentID       string
	IdempotencyKey string
	OrgID          uint64
	UserID         *uint64
	APIKeyID       uint64
	GroupName      string
	Model          string
	Content        []any // 透传上游的 content 数组（薄透传，不做参数二次发明）
	// Params：model/content 之外的顶层任务参数（Seedance 2.0：generate_audio/ratio/duration/
	// watermark/resolution 等），原样透传上游。同时喂给 EstimateOutputTokens 做
	// duration/resolution 感知的 hold 上界（§3.8 "按 duration、resolution 预扣"）。
	Params map[string]any
	// RawBody：可选的原始请求体（国内原生协议如可灵 contents/settings、百炼 input/parameters、Vidu sounds 等）。
	RawBody map[string]any
	// PinChannelID：引用类动作（MJ change/modal 或 Seedance draft_task_id）钉回原任务渠道。
	PinChannelID uint64
	// PinChannelConfigID：引用类动作（Seedance draft_task_id）钉回原任务子渠道配置 ID。
	PinChannelConfigID uint64
	// PinCredentialID：引用类动作（Seedance draft_task_id）钉回原任务提交使用的凭证 ID。
	PinCredentialID uint64
	// RequestPath：入站路由路径（如 /api/v3/contents/generations/tasks），供 forward_rules 匹配。
	RequestPath string
	// InboundPath：触发本次创建的原始 HTTP 路由路径（用于按入站协议包装响应）。
	InboundPath string
	// RequestBaseURL：当前请求推断出的可公网回源根地址，用于改写上游 callback_url。
	RequestBaseURL string
	// Only v2 can deliver encrypted, scoped task artifacts.
	requireWorkflow bool
	dashScopeNative bool
	// Only the static MJ and Suno ingress sets this opt-in workflow version.
	creativeVersion string
}

var (
	ErrConcurrencyLimit   = fmt.Errorf("task: channel concurrency limit reached")
	ErrNoTaskAdaptor      = fmt.Errorf("task: provider has no task adaptor")
	ErrKeyQuotaExceeded   = fmt.Errorf("task: api key quota exceeded")
	ErrTaskNotCancellable = errors.New("task: task cannot be cancelled in current state")
)

// UpstreamRejectedError：已明确拒绝，含参数错误和明确未入队的 MJ 队列满。
// 本地校验保留字段说明。上游确认拒绝后由 rejectSubmit 返回固定错误码，避免带出私有正文。
type UpstreamRejectedError struct {
	StatusCode int
	Message    string
}

func (e *UpstreamRejectedError) Error() string {
	return fmt.Sprintf("task: upstream rejected submit (%d): %s", e.StatusCode, e.Message)
}

// Submit claims a request before any asset, quota, hold or upstream side effect.
func (s *Service) Submit(ctx context.Context, in SubmitInput) (*Task, error) {
	in.Model = strings.TrimSpace(in.Model)
	in.Action = cmp.Or(strings.TrimSpace(in.Action), "generate")
	if in.ParentID == "" {
		in.ParentID = draftParentID(in)
	}
	policy, run, existing, claimErr := s.prepareClaim(ctx, in)
	if claimErr != nil || existing != nil {
		return existing, claimErr
	}
	in.versioned = run != nil
	var legacyHash string
	if run == nil {
		var hashErr error
		legacyHash, hashErr = submissionHash(in)
		if hashErr != nil {
			return nil, hashErr
		}
	}
	attached := false
	defer func() {
		if !attached {
			s.abandonReservation(run)
		}
	}()
	// Seedance 样片转正片（draft_task_id）：强制钉回原任务渠道 + 配置 + 凭证并改写为上游 draft task ID。
	var draftHasVideo bool
	var derr error
	in, draftHasVideo, derr = s.resolveDraftTaskPinning(ctx, in)
	if derr != nil {
		return nil, derr
	}
	// Validate caller-supplied safety_identifier and callback_url before selecting channels or holding balance.
	clientSID := ""
	if v, ok := in.RawBody["safety_identifier"].(string); ok {
		clientSID = strings.TrimSpace(v)
	}
	if clientSID == "" {
		if v, ok := in.Params["safety_identifier"].(string); ok {
			clientSID = strings.TrimSpace(v)
		}
	}
	if clientSID != "" && !ValidateSafetyIdentifier(clientSID) {
		return nil, &UpstreamRejectedError{
			StatusCode: http.StatusBadRequest,
			Message:    "invalid safety_identifier: must be 1-64 printable ASCII characters without whitespace",
		}
	}
	clientCB := ExtractClientCallbackURL(in.RawBody)
	if clientCB == "" {
		clientCB = ExtractClientCallbackURL(in.Params)
	}
	if clientCB != "" {
		if verr := relay.ValidateAdvancedUpstreamURL(clientCB, relay.AllowPrivateFromDB(s.DB)); verr != nil {
			return nil, &UpstreamRejectedError{
				StatusCode: http.StatusBadRequest,
				Message:    "invalid callback_url: " + verr.Error(),
			}
		}
	}
	rawIn := cloneSubmitInput(in)

	reqPath := in.RequestPath
	if reqPath == "" {
		reqPath = "/v1/video/generations"
	}
	routeKey := &identity.APIKey{ID: in.APIKeyID, OrgID: in.OrgID, GroupName: in.GroupName, ModelLimits: in.modelLimits}
	if authenticated, ok := ctx.Value(submitterKey{}).(*identity.APIKey); ok {
		if authenticated.ID != in.APIKeyID || authenticated.OrgID != in.OrgID || !authenticated.AllowsModel(in.Model) {
			return nil, errUnavailable
		}
		routeKey = authenticated
	}
	failedSubs := map[uint64]bool{}
	var ch *relay.Channel
	var credID uint64
	var credEnc, credential string
	if rl, ok := s.routeAuthority(); ok && in.PinChannelID != 0 {
		var err error
		ch, err = rl.PinnedTarget(ctx, routeKey, in.Model, in.PinChannelID, in.PinChannelConfigID)
		if err != nil {
			return nil, errPinnedCredential
		}
	} else if in.PinChannelID != 0 {
		// 渠道亲和（MJ change/modal 或 Seedance draft_task_id）：引用任务的上游 id 只在原网关存在，强制钉回。
		var lerr error
		ch, lerr = relay.LoadChannelForID(s.DB, in.PinChannelID)
		if lerr != nil || ch.Status != 1 {
			return nil, relay.ErrNoChannel
		}
		if in.PinChannelConfigID != 0 {
			relay.HydrateChannelConfig(s.DB, ch, in.PinChannelConfigID)
			if ch.SelectedConfigID != in.PinChannelConfigID {
				return nil, errPinnedCredential
			}
		}
	} else {
		picked, err := s.pickAvailableTaskChannel(ctx, routeKey, in.Model, 0, map[uint64]bool{}, failedSubs, s.nativeTaskFilter(ctx, policy, rawIn, reqPath))
		if err != nil {
			return nil, err
		}
		ch, credID, credEnc, credential = picked.channel, picked.credentialID, picked.encrypted, picked.credential
	}
	taskID := idgen.NewTaskLogID()
	if run != nil {
		taskID = run.TaskID
	}
	selected := submitCandidate{channel: ch}
	price, err := s.configureTaskRoute(ctx, policy, &rawIn, &selected, reqPath, taskID)
	if err != nil {
		return nil, err
	}
	ad, fwd := selected.adaptor, selected.forward
	binding, bRule := selected.binding, selected.rule
	image := in.dashScopeNative && relay.IsDashScopeImage(reqPath)
	_, isVolc := ad.(volcengineTask)
	effectiveSID := clientSID
	autoSID := false
	if effectiveSID == "" && isVolc && len(s.CallbackSecret) > 0 {
		effectiveSID = DeriveSafetyIdentifier(s.CallbackSecret, in.OrgID, in.UserID, in.APIKeyID, taskID)
		autoSID = true
	}
	if effectiveSID != "" {
		if rawIn.Params == nil {
			rawIn.Params = make(map[string]any, 1)
		}
		rawIn.Params["safety_identifier"] = effectiveSID
		if rawIn.RawBody != nil {
			rawIn.RawBody["safety_identifier"] = effectiveSID
		}
	}

	// 选 key（0034 Multi-key）：若 draft_task_id 钉住了 CredentialID 则优先复用，保证同账号可查到样片。
	if in.PinChannelID != 0 {
		var ok bool
		credID, credEnc, ok = s.credentialForContinuation(ctx, ch, in.OrgID, in.PinCredentialID, in.Model)
		if !ok {
			return nil, errPinnedCredential
		}
		credential, err = s.openTaskCredential(ch, credID, credEnc)
		if err != nil {
			return nil, errPinnedCredential
		}
	}

	// 引用的上游任务号只在原账号有效。对实际选中并解密的凭证做最后一次匹配，
	// 包括同 ID 换密钥或改网关的情况，避免在不匹配时上传素材或预扣。
	if in.parent != nil && in.PinChannelID != 0 && !s.matchesTaskAccount(ctx, in.parent, ch, credID, credential) {
		return nil, errPinnedCredential
	}

	// 若命中的是级联超分转发规则，先校验分辨率合法性与配额限制，分离「客户端目标参数（用于计费/展示）」
	// 与「一阶段上游提交参数（底稿分辨率）」。
	var cascadeState *cascadePrepareResult
	attempt0Base := cloneSubmitInput(rawIn)
	if fwd != nil && fwd.IsCascade {
		var cerr error
		cascadeState, attempt0Base, cerr = s.prepareCascadeSubmit(ctx, fwd, bRule, attempt0Base)
		if cerr != nil {
			return nil, cerr
		}
		if run != nil {
			if err := s.pinEnhancer(ctx, routeKey, cascadeState.Meta, policy, in.RequestBaseURL); err != nil {
				return nil, err
			}
		}
	}

	// 若规则启用素材转换（asset_convert / upstream_asset_convert），在独立副本上将 HTTP 媒体 URL
	// 转为 asset://<id>，绝不污染 rawIn，确保跨国内/国际故障转移时可基于原始 URL 重新转换。
	convCache := make(map[assetConvertKey]assetConvertResult, 2)
	currentConvertedIn, assetConvertDetail, acErr := s.convertAssetsForAttempt(assetContext(ctx, run, policy, ch, credential), attempt0Base, fwd, convCache)
	if acErr != nil {
		if s.unconfirmedAsset(run) {
			return nil, errUnavailable
		}
		return nil, acErr
	}

	// 原子预占（审查 M-2）：渠道行 FOR UPDATE 串行化同渠道的所有 Submit →
	// 同事务内重新计数 → hold + 插入 queued 任务行（即"占住槽位"，下一个 Submit 数得到它）。
	// 消灭 count-then-act 竞态：N 个并发不会全部过闸。
	estTokens := ad.EstimateOutputTokens(rawIn.Model, currentConvertedIn.Content, rawIn.Params)
	if image {
		estTokens = relay.DashScopeImageReservation(rawIn.RawBody, resolveTaskUpstreamModel(ch, binding, in.Model), estTokens)
	}
	if cascadeState != nil && cascadeState.ResMul > 0 {
		estTokens = scaleTokensByMul(estTokens, cascadeState.ResMul)
	}
	billingGroup := strings.TrimSpace(in.GroupName)
	if billingGroup == "auto" {
		billingGroup = ""
	}
	ratio, pinnedRatio := ch.RouteGroupRatio(in.OrgID, billingGroup, in.Model)
	if !pinnedRatio {
		ratio = relay.EffectiveRatioForGroup(s.DB, in.OrgID, billingGroup, in.Model)
	}
	timeMult := pricing.ResolveTimeMultiplierAt(bRule, s.Now(), taskCSTZone)
	features := extractTaskVideoFeatures(currentConvertedIn.Content, rawIn.Params, timeMult)
	features.HasVideo = features.HasVideo || draftHasVideo
	if cascadeState != nil && cascadeState.TargetResolution != "" {
		features.Resolution = cascadeState.TargetResolution
	}
	if image {
		features = relay.DashScopeImageFeatures(rawIn.RawBody, estTokens)
		features.TimeMultiplier = &timeMult
	} else if in.dashScopeNative {
		dashScopeVideoFeatures(&features, rawIn.RawBody)
	}
	featuresJSON := encodeFeaturesSnapshot(features)

	var holdAmount decimal.Decimal
	var priceOutUSD, pricePerCallUSD decimal.Decimal
	var bRulePID, fRuleEID string
	if fwd != nil {
		fRuleEID = fwd.EID
	}
	if bRule != nil {
		bRulePID = bRule.PID
		holdAmount = computeTaskRuleHold(binding, bRule, estTokens, ratio, features)
	} else if image {
		holdAmount = price.ImageUSD.Mul(decimal.NewFromInt(estTokens)).Mul(ratio)
		featuresJSON = staticImageFeatures(features, price.ImageUSD)
	} else {
		holdAmount = price.ChatCost(0, 0, estTokens).Mul(ratio)
		priceOutUSD = price.OutputUSDPer1M
		pricePerCallUSD = price.PerCallUSD
	}
	// 与余额、冻结、任务、Key 的 NUMERIC(20,8) 同口径。尤其是同步拒绝时
	// 必须按实际预留的金额退还，不能沿用未舍入的内存值。
	holdAmount = holdAmount.Round(8)
	if in.creativeVersion != "" {
		if !holdAmount.IsPositive() {
			return nil, relay.ErrModelNotPriced
		}
		if bRule != nil {
			actual, _ := computeTaskRuleActual(binding, bRule, estTokens, ratio, featuresJSON, timeMult, 0)
			if bRule.BillingType != pricing.BillingTypeRequests || !actual.Round(8).IsPositive() || actual.Round(8).GreaterThan(holdAmount) {
				return nil, relay.ErrModelNotPriced
			}
		}
	}
	modality := ModalityForProvider(ch.Provider)
	if image {
		modality = "image"
	}
	if in.creativeVersion == "mjproxy-v1" && in.Action == "video" {
		modality = "video"
	}
	var cascadeMeta *cascadeTaskMeta
	if cascadeState != nil {
		cascadeMeta = cascadeState.Meta
	}
	effectiveGroup := ch.SelectedGroup
	if effectiveGroup == "" {
		effectiveGroup = strings.TrimSpace(in.GroupName)
	}
	if effectiveGroup == "" {
		effectiveGroup = "default"
	}
	storedCallback := clientCB
	if run != nil && clientCB != "" {
		run.CallbackEnc, err = s.Keyring.Encrypt(clientCB)
		if err != nil {
			return nil, errUnavailable
		}
		storedCallback = ""
	}
	t := &Task{
		TaskID: taskID,
		OrgID:  in.OrgID, UserID: in.UserID, APIKeyID: in.APIKeyID,
		Model: in.Model, UpstreamModel: resolveTaskUpstreamModel(ch, binding, in.Model),
		Modality: modality, Action: in.Action,
		ChannelID: ch.ID, Provider: ch.Provider,
		Status: StatusQueued, EstTokens: estTokens,
		PriceOutUSDPer1M:  priceOutUSD,
		PricePerCallUSD:   pricePerCallUSD, // 0048：按次计价快照（MJ 等），settle 与 hold 同口径
		UpstreamCostRatio: ch.EffectiveUpstreamCostRatio(),
		HoldAmountUSD:     holdAmount, GroupRatio: ratio,
		CredentialID:    credID, // 钉住提交用的 key（0035），轮询固定用它
		ForwardRuleEID:  fRuleEID,
		BillingRulePID:  bRulePID,
		FeaturesJSON:    featuresJSON,
		RequestMetaJSON: encodeRequestMetaFullWithCallback(rawIn, cascadeMeta, storedCallback, effectiveSID, autoSID),
		TimeMultiplier:  timeMult,
		BillingDetail:   assetConvertDetail,
		GroupName:       effectiveGroup,
		ChannelConfigID: ch.SelectedConfigID,
	}
	if run == nil {
		t.RequestMetaJSON, err = s.pinLegacyIdentity(t.RequestMetaJSON, legacyHash, policy, ch, credential)
		if err != nil {
			return nil, errUnavailable
		}
	}
	if bRule != nil {
		if err := s.pinTaskRule(t, binding, bRule); err != nil {
			return nil, errUnavailable
		}
	}
	t.attachRun(run)
	t.owned = run != nil
	if err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 锁渠道行（PostgreSQL/MySQL FOR UPDATE；SQLite 测试靠单连接串行）
		lockTx := tx
		if tx.Dialector.Name() != "sqlite" {
			lockTx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		lockCh := &relay.Channel{}
		if err := lockTx.First(lockCh, ch.ID).Error; err != nil {
			return err
		}
		// 用锁内重读的并发上限（而非锁外 ch 旧值）：与 FOR UPDATE 重读初衷一致，即便上限被并发下调也按最新值判闸。
		limit := lockCh.MaxConcurrentTasks
		if limit <= 0 {
			limit = 3 // 防御：历史行/手工插入未设值时不至于把渠道闸死
		}
		var active int64
		if err := tx.Model(&Task{}).
			Where("channel_id = ? AND status IN ?", ch.ID, []string{StatusQueued, StatusRunning}).
			Count(&active).Error; err != nil {
			return err
		}
		if int(active) >= limit {
			return ErrConcurrencyLimit
		}
		if run != nil {
			if err := reserveCascadeSlot(tx, t, ch, fwd, cascadeMeta); err != nil {
				return err
			}
		}
		// 两代任务都先准备好计费快照，再按组织预留 Key。预留、冻结与创建任务同事务回滚。
		// Use exactly the timestamp persisted on the task, even if the hold
		// or task insert waits across a quota reset. PostgreSQL stores µs.
		t.SubmittedAt = s.Now().UTC().Truncate(time.Microsecond)
		reserved, err := identity.ReserveKeyQuotaForOrg(tx, in.OrgID, in.APIKeyID, holdAmount, t.SubmittedAt)
		if err != nil {
			return errUnavailable
		}
		if !reserved {
			return ErrKeyQuotaExceeded
		}
		// 分片感知 hold：org 未分片(n≤1)时与 CreateHold 逐字一致（零回归），分片后按 TaskID 散列打散写热点。
		h, _, err := ledger.CreateHoldSharded(tx, in.OrgID, ledger.AccountUserCredit, t.TaskID, ledger.HoldInput{
			IdempotencyKey: "task:" + t.TaskID,
			Amount:         holdAmount,
			RefType:        "task", RefID: t.TaskID,
		})
		if err != nil {
			return err
		}
		t.HoldID = h.ID
		if err := tx.Create(t).Error; err != nil {
			return err
		}
		return s.attachReservation(tx, t)
	}); err != nil {
		return nil, err
	}

	attached = true
	// 上游提交（槽位已占）+ 换渠道故障转移（顶级审计修 2026-07 排名 1）：
	// 确认未受理（构建失败/拨号失败/渠道明确拒绝）→ 换下一渠道重试（hold/任务行不动，只改钉渠道）；
	// 上游 400 参数拒绝 → 终止不换渠道（换渠道也 400，客户端自己的问题）；
	// 候选耗尽 → release hold + 任务 failed（与旧单渠道行为一致的收尾语义）。
	tried := map[uint64]bool{}
	requireAssetPlan := run != nil && convertsMedia(fwd) && hasMediaInput(rawIn)
	var lastErr error
	for attempt := 0; attempt < maxSubmitAttempts; attempt++ {
		if attempt > 0 {
			if in.PinChannelID != 0 || in.creativeVersion != "" || retryUnsupported(ad) || needsVideoCapability(in) {
				break // 钉渠道（MJ 引用类动作）：换渠道无意义——目标网关不持有该任务
			}
			next, err := s.nextSubmitCandidate(ctx, routeKey, reqPath, attempt, tried, failedSubs, t, rawIn, policy, requireAssetPlan)
			if err != nil {
				if !errors.Is(err, relay.ErrNoChannel) {
					lastErr = err
				}
				break
			}
			ch, ad, fwd, credential, credEnc, binding = next.channel, next.adaptor, next.forward, next.credential, next.encrypted, next.binding
			effectiveSID = next.sid
			if run != nil && convertsMedia(fwd) && hasMediaInput(rawIn) {
				requireAssetPlan = true
			}
			candIn, candDetail, acErr := s.convertAssetsForAttempt(assetContext(ctx, t.run, policy, ch, credential), next.input, fwd, convCache)
			if acErr != nil {
				if s.unconfirmedAsset(t.run) {
					t.terminalReason = "asset_confirmation_pending"
					s.abortSubmit(t, t.terminalReason)
					return nil, errUnavailable
				}
				relay.MarkAttemptFailed(ch, tried, failedSubs)
				lastErr = acErr
				continue
			}
			currentConvertedIn, assetConvertDetail = candIn, candDetail
			// prev_err 只落合成摘要：*url.Error 会回显完整上游 URL，未来 adapter 若在
			// query 携凭证即泄漏（红线 7，与 handlers 的 StreamResult 同款纪律）。
			s.Log.Warn("task submit failover to another channel",
				"task", t.TaskID, "channel", ch.ID, "attempt", attempt, "prev_err", summarizeSubmitErr(lastErr))
		}
		attemptIn := applyTaskUpstreamModel(ch, binding, currentConvertedIn)
		_, attemptIsVolc := ad.(volcengineTask)
		sysCB := ""
		dispatchID := ""
		if run != nil {
			dispatchID = idgen.NewTaskLogID()
		}
		_, signedPolling := ad.(*extensionTask)
		if clientCB != "" && !signedPolling {
			attemptIn = cloneSubmitInput(attemptIn)
			if len(s.CallbackSecret) > 0 && strings.TrimSpace(in.RequestBaseURL) != "" {
				sysCB = s.callbackURL(in.RequestBaseURL, t, effectiveSID, dispatchID)
			}
			if attemptIn.Params != nil {
				RewriteUpstreamCallbackURL(attemptIn.Params, sysCB)
			}
			if attemptIn.RawBody != nil {
				RewriteUpstreamCallbackURL(attemptIn.RawBody, sysCB)
			}
		} else if attemptIsVolc && len(s.CallbackSecret) > 0 && isPublicCallbackBaseURL(in.RequestBaseURL) {
			attemptIn = cloneSubmitInput(attemptIn)
			sysCB = s.callbackURL(in.RequestBaseURL, t, effectiveSID, dispatchID)
			if attemptIn.Params == nil {
				attemptIn.Params = make(map[string]any, 1)
			}
			attemptIn.Params["callback_url"] = sysCB
			if attemptIn.RawBody != nil {
				attemptIn.RawBody["callback_url"] = sysCB
			}
		}

		ctx, err := s.authorizeVeo(ctx, ad, t.CredentialID, credential)
		if err != nil {
			lastErr = errUnavailable
			break
		}
		upReq, err := buildTaskSubmitRequest(ctx, ad, ch, fwd, credential, attemptIn)
		if err != nil {
			relay.MarkAttemptFailed(ch, tried, failedSubs)
			lastErr = err
			continue // 构建失败：换渠道（不同 provider 构建路径不同）
		}
		if run != nil {
			out, sendErr, canRetry := s.dispatchCreate(ctx, t, ch, ad, fwd, upReq, policy, t.CredentialID, credential, credEnc, assetConvertDetail, dispatchID, attempt)
			if !canRetry {
				return out, sendErr
			}
			relay.MarkAttemptFailed(ch, tried, failedSubs)
			lastErr = sendErr
			continue
		}
		if err := s.validateDispatchCredential(ctx, ch, t.OrgID, t.CredentialID, t.Model, credEnc); err != nil {
			lastErr = err
			relay.MarkAttemptFailed(ch, tried, failedSubs)
			continue
		}
		slot, err := s.acquireDispatch(ctx, ch, t, attempt, "media")
		if err != nil {
			lastErr = err
			relay.MarkAttemptFailed(ch, tried, failedSubs)
			continue
		}
		defer slot.Close()
		if !s.canSend(slot.Context, ch, t) || slot.credential.Validate(slot.Context, s.DB, ch, t.OrgID, t.CredentialID, t.Model, credEnc) != nil {
			slot.Close()
			lastErr = errUnavailable
			break
		}
		slot.sent = true
		resp, err := s.createRequest(upReq.WithContext(slot.Context), ch, t, ad, credEnc, slot.credential)
		if err != nil {
			slot.outcome(nil, err)
			slot.Close()
			if !retryUnsupported(ad) && failedBeforeConnect(err) {
				relay.MarkAttemptFailed(ch, tried, failedSubs)
				lastErr = fmt.Errorf("task: upstream unreachable: %w", err)
				continue
			}
			return s.unknownLegacyCreate(t, err, nil)
		}
		upstreamID, duplicate, err := parseCreateResponse(ad, resp)
		resp.Body.Close()
		slot.outcome(resp, err)
		slot.Close()
		if err == nil {
			return s.finishLegacyCreate(t, upstreamID, assetConvertDetail, duplicate)
		}
		var rej *UpstreamRejectedError
		if errors.As(err, &rej) {
			return nil, s.rejectSubmit(t, upstreamID, rej)
		}
		if retryDeclined(resp, err) {
			relay.MarkAttemptFailed(ch, tried, failedSubs)
			lastErr = err
			if ext, ok := ad.(*extensionTask); ok && ext.retryAfter > 0 {
				lastErr = &taskThrottle{wait: ext.retryAfter}
			}
			continue
		}
		return s.unknownLegacyCreate(t, nil, err)
	}
	if lastErr == nil {
		lastErr = relay.ErrNoChannel
	}
	if _, limited := errors.AsType[*taskThrottle](lastErr); limited || errors.Is(lastErr, ErrConcurrencyLimit) || errors.Is(lastErr, errCreateWindow) {
		t.terminalReason = "admission_limited"
	}
	s.abortSubmit(t, fmt.Sprintf("submit failed after %d channel(s): %s", len(tried), summarizeSubmitErr(lastErr)))
	return nil, lastErr
}

// markAwaitingCallbackBind atomically flags an unbound task as awaiting vendor callback binding.
// If a fast callback already bound upstream_task_id or settled the task before Submit returned,
// it reloads the latest row instead of clobbering callback-merged metadata.
func (s *Service) markAwaitingCallbackBind(t *Task, reason string) {
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	meta.AwaitingCallbackBind = true
	meta.SubmitAmbiguousReason = reason
	b, err := json.Marshal(meta)
	if err != nil {
		return
	}
	raw := string(b)
	upd := s.DB.Model(&Task{}).
		Where("id = ? AND upstream_task_id = '' AND status IN ?", t.ID, []string{StatusQueued, StatusRunning}).
		Update("request_meta_json", raw)
	if upd.Error == nil && upd.RowsAffected == 1 {
		t.RequestMetaJSON = raw
		return
	}
	var fresh Task
	if err := s.DB.First(&fresh, t.ID).Error; err == nil {
		*t = fresh
	}
}

type assetConvertKey struct {
	account   string
	mode      string // "plugin" | "upstream"
	ns        string
	bindingID int64
}

type assetConvertResult struct {
	in     SubmitInput
	detail string
}

func cloneJSONValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		if tv == nil {
			return nil
		}
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			out[k] = cloneJSONValue(val)
		}
		return out
	case []any:
		if tv == nil {
			return nil
		}
		out := make([]any, len(tv))
		for i, val := range tv {
			out[i] = cloneJSONValue(val)
		}
		return out
	default:
		return v
	}
}

func cloneSubmitInput(in SubmitInput) SubmitInput {
	out := in
	if in.Content != nil {
		if cloned, ok := cloneJSONValue(in.Content).([]any); ok {
			out.Content = cloned
		}
	}
	if in.Params != nil {
		if cloned, ok := cloneJSONValue(in.Params).(map[string]any); ok {
			out.Params = cloned
		}
	}
	if in.RawBody != nil {
		if cloned, ok := cloneJSONValue(in.RawBody).(map[string]any); ok {
			out.RawBody = cloned
		}
	}
	return out
}

func (s *Service) convertAssetsForAttempt(
	ctx context.Context,
	baseIn SubmitInput,
	fwd *forward.ResolvedForward,
	cache map[assetConvertKey]assetConvertResult,
) (SubmitInput, string, error) {
	workIn := cloneSubmitInput(baseIn)
	// Durable claims already deduplicate the actual media. Cached entire
	// request bodies can carry a different stage plan or provider dialect.
	if baseIn.versioned {
		cache = nil
	}
	if s.AssetConverter == nil || fwd == nil || !fwd.AssetConvert && !fwd.UpstreamAssetConvert {
		if baseIn.versioned {
			if fwd != nil && (fwd.AssetConvert || fwd.UpstreamAssetConvert) {
				return SubmitInput{}, "", errUnavailable
			}
			if len(forward.AssetReferences(map[string]any{"body": baseIn.RawBody, "content": baseIn.Content, "params": baseIn.Params})) > 0 {
				return SubmitInput{}, "", &AssetConvertError{Message: "asset access unavailable"}
			}
		}
		return workIn, "", nil
	}
	var key assetConvertKey
	if fwd.UpstreamAssetConvert {
		key = assetConvertKey{mode: "upstream", bindingID: fwd.UpstreamAssetBindingID}
	} else {
		key = assetConvertKey{mode: "plugin", ns: cmp.Or(strings.TrimSpace(fwd.AssetConvertNS), "asset_manager")}
	}
	key.account = ReservationForAssets(ctx).Namespace
	if cache != nil {
		if hit, ok := cache[key]; ok {
			return cloneSubmitInput(hit.in), hit.detail, nil
		}
	}

	convBody := map[string]any{}
	for k, v := range workIn.RawBody {
		convBody[k] = cloneJSONValue(v)
	}
	if _, hasContent := convBody["content"]; !hasContent {
		if _, hasFI := convBody["FileInfos"]; !hasFI {
			if built := forward.BuildVolcengineContentArray(convBody); len(built) > 0 {
				convBody["content"] = built
			} else if len(workIn.Content) > 0 {
				if cloned, ok := cloneJSONValue(workIn.Content).([]any); ok {
					convBody["content"] = cloned
				}
			}
		}
	}
	var acUserID uint64
	if workIn.UserID != nil {
		acUserID = *workIn.UserID
	}
	logs, acErr := s.AssetConverter(ctx, fwd, workIn.OrgID, acUserID, convBody)
	if acErr != nil {
		return SubmitInput{}, "", &AssetConvertError{Message: acErr.Error()}
	}
	if convertedContent, ok := convBody["content"].([]any); ok && len(convertedContent) > 0 {
		if cloned, ok := cloneJSONValue(convertedContent).([]any); ok {
			workIn.Content = cloned
		}
	}
	if workIn.RawBody != nil {
		for k, v := range convBody {
			workIn.RawBody[k] = cloneJSONValue(v)
		}
	}
	var detail string
	if len(logs) > 0 {
		detail = "素材转换: " + strings.Join(logs, " | ")
	}
	if cache != nil {
		cache[key] = assetConvertResult{
			in:     cloneSubmitInput(workIn),
			detail: detail,
		}
	}
	return workIn, detail, nil
}

// maxSubmitAttempts：提交阶段最多尝试的渠道数（与 relay 主链路 1+2 重试预算对齐）。
const maxSubmitAttempts = 3

// Error summaries are bounded labels. SQL detail, adapter exceptions, and
// credentials embedded in URLs must not enter diagnostics or failover logs.
func summarizeSubmitErr(err error) string {
	if err == nil {
		return "upstream error"
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if strings.Contains(err.Error(), "unreachable") || urlErr.Timeout() {
			return "upstream unreachable"
		}
		return "upstream request failed"
	}
	if strings.Contains(err.Error(), "unreachable") {
		return "upstream unreachable"
	}
	if err.Error() == "database is locked" {
		return "database is locked"
	}
	return "task submit failed"
}

// submitErrorIsClientFault：200-信封 provider 的业务失败是否属**客户端**问题（参数非法/内容审查）——
// 命中才短路故障转移（UpstreamRejectedError）；否则视为**渠道侧**故障（欠费/限流/鉴权/内部错误）走换渠道
// （对抗 review CONFIRMED：此前四家把任何业务失败码都判客户端错误，导致渠道欠费/限流误短路 failover）。
// 双向判定：渠道侧特征词**优先**排除（凭证/额度/限流/内部/容量）→ 走 failover；再看客户端特征
// （invalid/参数/内容）。都不含 → 默认 failover（保守方向：误判渠道侧为客户端会短路故障转移=有害，
// 误判客户端为渠道侧只是多试渠道后仍失败=无害）。关键词跨家统一，比硬编码各家码表鲁棒。
func submitErrorIsClientFault(msg string) bool {
	m := strings.ToLower(msg)
	// 渠道侧特征：命中即**非**客户端错误（走换渠道），优先级高于下方客户端词
	// （"invalid api key" 含 invalid 但属渠道凭证问题）。
	for _, kw := range []string{
		"api key", "api_key", "apikey", "token", "credential", "unauthor", "authenticat",
		"authoriz", "signature", "sign is", "sign check", "sign error", "invalid sign", "验签", "签名",
		"permission denied", "access denied", "balance", "insufficient", "arrears", "欠费", "余额",
		"quota", "throttl", "rate limit", "ratelimit", "too many", "frequency", "限流", "频繁",
		"internal error", "internal server", "server error", "service unavailable", "unavailable",
		"timeout", "timed out", "overload", "try again", "busy", "504", "503", "502", "500",
	} {
		if strings.Contains(m, kw) {
			return false
		}
	}
	// 客户端特征：参数/内容/动作非法。
	for _, kw := range []string{
		"invalid", "sensitive", "violat", "policy", "prohibit", "illegal", "risk", "moderation",
		"unsafe", "blocked", "content", "bad request", "unsupported", "not support", "malformed",
		"not allowed", "missing", "required", "参数", "违规", "敏感", "非法", "不支持",
	} {
		if strings.Contains(m, kw) {
			return true
		}
	}
	return false // 无法判定 → 保守走 failover（渠道侧）
}

func (s *Service) pickTaskChannel(
	ctx context.Context,
	key *identity.APIKey,
	model string,
	attempt int,
	exclude, failedSubs map[uint64]bool,
	eligible func(*relay.Channel) error,
) (*relay.Channel, error) {
	if picker, ok := s.Gate.(RoutedPicker); ok {
		if rl, standard := picker.(*relay.Relay); standard {
			return s.extensionStore().PickTaskChannel(ctx, rl, key, model, exclude, failedSubs, usesNativeTask, eligible)
		}
		ch, err := picker.PickRoutedChannel(ctx, key, model, attempt, exclude, failedSubs)
		if err != nil || ch == nil {
			if err == nil {
				err = relay.ErrNoChannel
			}
			return nil, err
		}
		if rl, ok := s.routeAuthority(); ok {
			return rl.PinnedTarget(ctx, key, model, ch.ID, ch.SelectedConfigID)
		}
		return ch, nil
	}
	return s.extensionStore().PickTaskChannel(ctx, nil, key, model, exclude, failedSubs, usesNativeTask, eligible)
}

// configureTaskRoute applies the same constraints when qualifying a
// built-in candidate and when binding the selected task. The caller owns
// its input copy. Only the selected route can pin extension or parent state.
func (s *Service) configureTaskRoute(ctx context.Context, policy mediaPolicy, in *SubmitInput, route *submitCandidate, reqPath, taskID string) (*relay.ModelPrice, error) {
	ch := route.channel
	if in.host != nil && (!in.versioned || policy.DisableArtifactAPI || !relay.AllowsVendor(ctx, ch.Provider) || relay.VendorFamily(ctx) != in.host.Vendor) {
		return nil, errUnsupportedAction
	}
	binding, bRule := s.resolveTaskBillingRuleForChannel(ctx, ch, in.Model)
	var price *relay.ModelPrice
	if bRule == nil {
		var perr error
		price, perr = s.taskPrice(ctx, in.Model)
		if perr != nil {
			return nil, perr
		}
	}
	fwd, routeErr := s.resolveTaskForwardForChannel(ctx, ch, in.Model, reqPath)
	if routeErr != nil {
		return nil, routeErr
	}
	ad, err := s.taskAdaptor(ctx, ch, fwd, in.OrgID, in.APIKeyID, in.Model, taskID, nil)
	if err != nil {
		return nil, err
	}
	if _, xai := ad.(xaiVideoTask); xai && (bRule != nil || price == nil || !price.PerCallUSD.IsPositive()) {
		return nil, errUnsupportedAction
	}
	if in.host != nil && in.host.Vendor == "vertex-ai" && relay.IsVertexOmni(in.Model) {
		if _, native := ad.(*nativeVeoTask); !native || fwd != nil || bRule != nil || price == nil || !price.PerCallUSD.IsPositive() {
			return nil, errUnsupportedAction
		}
	}
	image := in.dashScopeNative && relay.IsDashScopeImage(reqPath)
	if usesDashScopeBilling(in.dashScopeNative, in.host) && !allowsDashScopeTaskPrice(image, bRule, price) {
		return nil, relay.ErrModelNotPriced
	}
	if in.creativeVersion == "mjproxy-v1" {
		if _, ok := ad.(midjourneyTask); !ok {
			return nil, errUnsupportedAction
		}
		mj := midjourneyTask{mode: mjMode(in.InboundPath), native: true}
		if in.Action == "upload-discord-images" {
			items, _ := in.Params["base64Array"].([]any)
			mj.uploads = len(items)
			if mj.uploads == 0 || mj.uploads > 5 {
				return nil, errUnsupportedAction
			}
		}
		ad = mj
	}
	if in.creativeVersion != "" && bRule != nil && bRule.BillingType != pricing.BillingTypeRequests {
		return nil, relay.ErrModelNotPriced
	}
	if in.creativeVersion != "" && fwd != nil {
		// This ingress only accepts the built-in adapter's fixed operation,
		// never an operator path, second stage or callback substitution.
		return nil, errUnsupportedAction
	}
	upstream := resolveTaskUpstreamModel(ch, binding, in.Model)
	if err := planNativeProtocol(in, ad, ch.Provider, upstream, policy); err != nil {
		return nil, err
	}
	if err := s.prepareVideoAction(ctx, policy, in, ch, upstream, ad); err != nil {
		return nil, err
	}
	if in.versioned {
		if _, isVeo := ad.(veoTask); isVeo {
			for _, fields := range []map[string]any{in.Params, in.RawBody} {
				parameters, _ := fields["parameters"].(map[string]any)
				for _, value := range []any{fields["sampleCount"], fields["n"], parameters["sampleCount"]} {
					if value != nil {
						if v, ok := anyFloat64(value); !ok || v != 1 {
							return nil, &UpstreamRejectedError{400, "sampleCount: this route supports one sample"}
						}
					}
				}
			}
		}
	}
	route.adaptor, route.forward = ad, fwd
	route.binding, route.rule = binding, bRule
	return price, nil
}

type submitCandidate struct {
	channel                    *relay.Channel
	adaptor                    Adaptor
	forward                    *forward.ResolvedForward
	binding                    *pricing.ModelRuleBinding
	rule                       *pricing.BillingRule
	credentialID               uint64
	credential, encrypted, sid string
	input                      SubmitInput
	meta                       string
	cascade                    *cascadeTaskMeta
}

// Select the account once, before a new job acquires resources or pins
// an adapter. A paused slot is not a failed upstream attempt. Pinned parent
// operations never enter this loop.
func (s *Service) pickAvailableTaskChannel(ctx context.Context, key *identity.APIKey, model string, attempt int, tried, failedSubs map[uint64]bool, eligible func(*relay.Channel) error) (*submitCandidate, error) {
	unavailable := false
	for {
		ch, err := s.pickTaskChannel(ctx, key, model, attempt, tried, failedSubs, eligible)
		if err != nil {
			if unavailable && errors.Is(err, relay.ErrNoChannel) {
				return nil, errUnavailable
			}
			return nil, err
		}
		id, enc, ok := s.credentialForDispatch(ctx, ch, key.OrgID, 0, model)
		if ok {
			if plain, err := s.openTaskCredential(ch, id, enc); err == nil {
				return &submitCandidate{channel: ch, credentialID: id, encrypted: enc, credential: plain}, nil
			}
		}
		before := len(tried) + len(failedSubs)
		relay.MarkAttemptFailed(ch, tried, failedSubs)
		if len(tried)+len(failedSubs) == before || ctx.Err() != nil {
			return nil, errUnavailable
		}
		unavailable = true
	}
}

func convertsMedia(fwd *forward.ResolvedForward) bool {
	return fwd != nil && (fwd.AssetConvert || fwd.UpstreamAssetConvert)
}

func hasMediaInput(in SubmitInput) bool {
	for _, entry := range in.Content {
		obj, _ := entry.(map[string]any)
		if obj["type"] != "text" {
			return true
		}
	}
	return in.RawBody["FileInfos"] != nil || in.Params["files"] != nil || in.Params["links"] != nil
}

func (p mediaPolicy) allowsRawMedia(ch *relay.Channel) bool {
	for _, allowed := range p.RawMediaInputs {
		if allowed.ChannelID == ch.ID && allowed.ConfigID != nil && *allowed.ConfigID == ch.SelectedConfigID {
			return true
		}
	}
	return false
}

// Prepare the entire replacement route from the untouched request. A rejected
// POST does not authorize converting a draft into a customer-visible result,
// sending asset URLs to another account, or skipping the new capacity limit.
func (s *Service) prepareReplacement(ctx context.Context, key *identity.APIKey, t *Task, next *submitCandidate, raw SubmitInput, policy mediaPolicy, requireAssetPlan bool) error {
	ch, ad, fwd := next.channel, next.adaptor, next.forward
	if t.dashScopeImage() && relay.DashScopeImageReservation(raw.RawBody, resolveTaskUpstreamModel(ch, next.binding, t.Model), t.EstTokens) > t.EstTokens {
		return errUnsupportedAction
	}
	if requireAssetPlan && !convertsMedia(fwd) && !policy.allowsRawMedia(ch) {
		return errUnsupportedAction
	}
	in := cloneSubmitInput(raw)
	previous := parseTaskRequestMeta(t.RequestMetaJSON)
	next.sid = previous.SafetyIdentifier
	auto := previous.SafetyIdentifierAuto
	_, isArk := ad.(volcengineTask)
	if auto && !isArk {
		delete(in.Params, "safety_identifier")
		delete(in.RawBody, "safety_identifier")
		next.sid, auto = "", false
	}
	upstream := resolveTaskUpstreamModel(ch, next.binding, t.Model)
	if err := planNativeProtocol(&in, ad, ch.Provider, upstream, policy); err != nil {
		return err
	}
	if in.host != nil {
		if err := s.prepareVideoAction(ctx, policy, &in, ch, upstream, ad); err != nil {
			return err
		}
	}
	if next.sid == "" && isArk && len(s.CallbackSecret) > 0 {
		next.sid = DeriveSafetyIdentifier(s.CallbackSecret, in.OrgID, in.UserID, in.APIKeyID, t.TaskID)
		auto = true
		if in.Params == nil {
			in.Params = map[string]any{}
		}
		in.Params["safety_identifier"] = next.sid
		if in.RawBody != nil {
			in.RawBody["safety_identifier"] = next.sid
		}
	}
	next.input = in
	if fwd != nil && fwd.IsCascade {
		plan, stage1, err := s.prepareCascadeSubmit(ctx, fwd, next.rule, in)
		if err != nil {
			return err
		}
		next.input, next.cascade = stage1, plan.Meta
		if t.WorkflowVersion == 2 {
			if err := s.pinEnhancer(ctx, key, next.cascade, policy, in.RequestBaseURL); err != nil {
				return err
			}
		}
	}
	if in.host != nil && !next.matchesHostedReservation(t, raw, in) {
		return errUnsupportedAction
	}
	next.meta = encodeRequestMetaFullWithCallback(in, next.cascade, previous.ClientCallbackURL, next.sid, auto)
	if t.WorkflowVersion != 2 {
		meta, err := s.pinLegacyIdentity(next.meta, previous.RequestHash, policy, ch, next.credential)
		if err != nil {
			return err
		}
		next.meta = meta
	}
	return nil
}

func (s *Service) nextSubmitCandidate(ctx context.Context, key *identity.APIKey, path string, attempt int, tried, failedSubs map[uint64]bool,
	t *Task, raw SubmitInput, policy mediaPolicy, requireAssetPlan bool) (*submitCandidate, error) {
	var lastErr error
	for {
		next, err := s.pickAvailableTaskChannel(ctx, key, t.Model, attempt, tried, failedSubs, s.nativeTaskFilter(ctx, policy, raw, path))
		if err != nil {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, err
		}
		ch := next.channel
		rule, routeErr := s.resolveTaskForwardForChannel(ctx, ch, t.Model, path)
		if routeErr != nil {
			relay.MarkAttemptFailed(ch, tried, failedSubs)
			lastErr = routeErr
			continue
		}
		next.forward = rule
		next.adaptor, err = s.taskAdaptor(ctx, ch, next.forward, t.OrgID, t.APIKeyID, t.Model, t.TaskID, nil)
		if err != nil {
			relay.MarkAttemptFailed(ch, tried, failedSubs)
			continue
		}
		next.binding, next.rule = s.resolveTaskBillingRuleForChannel(ctx, ch, t.Model)
		if err = s.prepareReplacement(ctx, key, t, next, raw, policy, requireAssetPlan); err != nil {
			lastErr = err
			relay.MarkAttemptFailed(ch, tried, failedSubs)
			continue
		}
		switch s.repinTask(ctx, t, next) {
		case repinOK:
			return next, nil
		case repinChannelFull:
			lastErr = ErrConcurrencyLimit
			relay.MarkAttemptFailed(ch, tried, failedSubs)
		default:
			return nil, errUnavailable
		}
	}
}

type repinResult int

const (
	repinOK repinResult = iota
	repinChannelFull
	repinTaskGone
)

// repinTask：换渠道重试前把任务行改钉到新渠道。并发闸在**新渠道**上重新过闸（锁渠道行 +
// 事务内重数，与 Submit 首次过闸同款纪律）；沿用首次预留和冻结，结算按实际接单渠道的计费快照。
// CAS 守卫 status=queued：任务若已被清扫器/并发轮询结算，绝不复活。
func (s *Service) repinTask(ctx context.Context, t *Task, candidate *submitCandidate) repinResult {
	next, credID, nextFwd, nextBRule, binding := candidate.channel, candidate.credentialID, candidate.forward, candidate.rule, candidate.binding
	var pinned *taskRun
	res := repinTaskGone
	fEID := ""
	if nextFwd != nil {
		fEID = nextFwd.EID
	}
	bPID := ""
	tm := decimal.NewFromInt(1)
	if nextBRule != nil {
		bPID = nextBRule.PID
		tm = pricing.ResolveTimeMultiplierAt(nextBRule, s.Now(), taskCSTZone)
	}
	var fallbackPrice *relay.ModelPrice
	if nextBRule == nil && t.BillingRulePID != "" {
		var err error
		fallbackPrice, err = s.taskPrice(ctx, t.Model)
		if err != nil || fallbackPrice == nil {
			return repinTaskGone
		}
	}
	// Only a confirmed rejection permits a new route. Replace its price
	// quote, PID and task metadata in the same guarded transaction.
	priced := *t
	priced.RequestMetaJSON = candidate.meta
	if nextBRule != nil || fallbackPrice != nil {
		priced.BillingRulePID = bPID
		if err := s.pinTaskRule(&priced, binding, nextBRule); err != nil {
			return repinTaskGone
		}
		if t.usesDashScopeBilling() && !allowsDashScopeTaskPrice(t.dashScopeImage(), nextBRule, fallbackPrice) {
			return repinTaskGone
		}
		if t.dashScopeImage() && !priced.repinImagePrice(fallbackPrice, binding, nextBRule, tm) {
			return repinTaskGone
		}
	}
	upModel := resolveTaskUpstreamModel(next, binding, t.Model)
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		lockTx := tx
		if tx.Dialector.Name() != "sqlite" {
			lockTx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		lockCh := &relay.Channel{}
		if err := lockTx.First(lockCh, next.ID).Error; err != nil {
			return err
		}
		limit := lockCh.MaxConcurrentTasks
		if limit <= 0 {
			limit = 3
		}
		var active int64
		if err := tx.Model(&Task{}).
			Where("channel_id = ? AND status IN ? AND id<>?", next.ID, []string{StatusQueued, StatusRunning}, t.ID).
			Count(&active).Error; err != nil {
			return err
		}
		if int(active) >= limit {
			res = repinChannelFull
			return nil
		}
		if t.WorkflowVersion == 2 {
			r, err := lockRun(tx, t, true)
			if err != nil {
				return err
			}
			if r.Phase != phaseReserved || t.UpstreamTaskID != "" || r.Stage != 1 {
				return errStaleRun
			}
			if r.Attempt > 0 {
				var step taskStep
				if err := stepQuery(tx, r).Where("confirmation='rejected'").Take(&step).Error; err != nil {
					return errStaleRun
				}
			}
			copyTask := *t
			copyTask.run = r
			r.CascadeBucket = ""
			if err := reserveCascadeSlot(tx, &copyTask, next, nextFwd, candidate.cascade); err != nil {
				return err
			}
			if err := advanceRun(tx, r, phaseReserved, "", map[string]any{
				"origin_provider": next.Provider, "cascade_bucket": r.CascadeBucket, "route_enc": "",
			}); err != nil {
				return err
			}
			pinned = r
		}
		updates := map[string]any{
			"request_meta_json":   priced.RequestMetaJSON,
			"features_json":       priced.FeaturesJSON,
			"channel_id":          next.ID,
			"provider":            next.Provider,
			"credential_id":       credID,
			"channel_config_id":   next.SelectedConfigID,
			"forward_rule_eid":    fEID,
			"upstream_model":      upModel,
			"upstream_cost_ratio": next.EffectiveUpstreamCostRatio(),
		}
		if nextBRule != nil || fallbackPrice != nil {
			updates["billing_rule_pid"] = bPID
			updates["time_multiplier"] = tm
			if fallbackPrice != nil {
				updates["price_out_usd_per_1m"] = fallbackPrice.OutputUSDPer1M
				updates["price_per_call_usd"] = fallbackPrice.PerCallUSD
			}
		}
		if next.SelectedGroup != "" {
			updates["group_name"] = next.SelectedGroup
		}
		upd := tx.Model(&Task{}).Where("id = ? AND status = ?", t.ID, StatusQueued).Updates(updates)
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected != 1 {
			return errStaleRun
		}
		res = repinOK
		return nil
	})
	if errors.Is(err, ErrConcurrencyLimit) {
		return repinChannelFull
	}
	if err != nil {
		s.Log.Error("task repin unavailable", "task", t.TaskID, "channel", next.ID)
		return repinTaskGone
	}
	if res == repinOK {
		t.RequestMetaJSON, t.FeaturesJSON = priced.RequestMetaJSON, priced.FeaturesJSON
		t.attachRun(pinned)
		t.ChannelID, t.Provider, t.CredentialID = next.ID, next.Provider, credID
		t.ChannelConfigID = next.SelectedConfigID
		t.ForwardRuleEID = fEID
		t.UpstreamModel = upModel
		if nextBRule != nil || fallbackPrice != nil {
			t.BillingRulePID = bPID
			t.TimeMultiplier = tm
			if fallbackPrice != nil {
				t.PriceOutUSDPer1M = fallbackPrice.OutputUSDPer1M
				t.PricePerCallUSD = fallbackPrice.PerCallUSD
			}
		}
		if next.SelectedGroup != "" {
			t.GroupName = next.SelectedGroup
		}
	}
	return res
}

// abortSubmit：预占后上游提交失败——CAS 把任务转 failed 并释放 hold（与轮询失败同款语义，
// 保证槽位释放 + 资金退还，且不与并发轮询重复结算）。
func (s *Service) abortSubmit(t *Task, reason string) {
	s.settleFailure(t, "submit failed: "+reason, false)
}

// Get：org 隔离读取（红线 5）。
func (s *Service) Get(orgID uint64, taskID string) (*Task, error) {
	ctx := context.Background()
	return readTaskSnapshot(ctx, s, func(view *Service) (*Task, error) {
		return view.taskWithRun(ctx, view.DB.Where("task_id = ? AND org_id = ?", taskID, orgID))
	})
}

// PollOnce：轮询一轮——超时清扫 + 未终态任务认领并并发查询上游转移，返回本轮观测到的活跃任务数。
func (s *Service) PollOnce(ctx context.Context) int {
	if s.draining.Load() || ctx.Err() != nil {
		return 0
	}
	if s.DB != nil && s.DB.Dialector.Name() == "postgres" && s.pollsOnly(ctx) {
		return s.pollDue(ctx, "")
	}
	s.sweepTimedOut()

	if s.DB != nil && s.DB.Dialector.Name() == "postgres" {
		s.recoverLegacyBindings(ctx)
		s.recoverDispatches(ctx)
		s.sweepVersioned(ctx)
		n := s.pollDue(ctx, "")
		if s.draining.Load() || ctx.Err() != nil {
			return n
		}
		const pgClaimBatch = 100
		now := s.Now().UTC()
		cooldownCutoff := now.Add(-2 * time.Second)
		var tasks []Task
		err := s.DB.WithContext(ctx).Raw(
			`WITH claimed AS (
				SELECT id FROM tasks
				WHERE workflow_version=1 AND status IN (?, ?)
				  AND upstream_task_id <> ''
				  AND (poll_attempts = 0 OR updated_at <= ?)
				ORDER BY updated_at ASC, id ASC
				LIMIT ?
				FOR UPDATE SKIP LOCKED
			)
			UPDATE tasks AS t
			SET poll_attempts = t.poll_attempts + 1,
			    updated_at = ?
			FROM claimed
			WHERE t.id = claimed.id
			RETURNING t.*`,
			StatusQueued, StatusRunning, cooldownCutoff, pgClaimBatch, now,
		).Scan(&tasks).Error
		if err != nil {
			s.Log.Error("task poll claim failed")
			return n
		}
		if len(tasks) == 0 {
			return n
		}
		conc := s.PollConcurrency
		if conc <= 0 {
			conc = 16
		}
		g, gctx := errgroup.WithContext(ctx)
		g.SetLimit(conc)
		for i := range tasks {
			t := &tasks[i]
			g.Go(func() error {
				s.pollOne(gctx, t)
				return nil
			})
		}
		_ = g.Wait()
		return n + len(tasks)
	}

	// SQLite / 非 PostgreSQL 路径：保持游标轮转，避免内存 SQLite 连接池竞态
	var tasks []Task
	if err := s.DB.Where("status IN ? AND id > ?", []string{StatusQueued, StatusRunning}, s.pollCursor).
		Order("id").Limit(pollBatch).Find(&tasks).Error; err != nil {
		s.Log.Error("task poll query failed")
		return 0
	}
	if len(tasks) < pollBatch {
		s.pollCursor = 0 // 本轮不足一批＝已到在途尾部 → 下轮从头，完成回绕
	} else {
		s.pollCursor = tasks[len(tasks)-1].ID
	}
	for i := range tasks {
		if ctx.Err() != nil {
			return len(tasks)
		}
		s.pollOne(ctx, &tasks[i])
	}
	return len(tasks)
}

func (s *Service) pollOne(ctx context.Context, t *Task) {
	if t.UpstreamTaskID == "" {
		// 提交后回填 upstream_task_id 之前的在途窗口被 poller 捞到：空 id 查询注定 404，直接跳过；
		// 若回填永久失败，sweepTimedOut 会按超时把该 queued 任务 settleFailure 全退（资金不卡）。
		s.Log.Warn("task has empty upstream_task_id, skipping poll (sweep will time out)", "task", t.TaskID)
		return
	}
	ch := &relay.Channel{}
	if err := s.DB.First(ch, t.ChannelID).Error; err != nil {
		s.Log.Error("task channel missing", "task", t.TaskID)
		return
	}
	if t.ChannelConfigID != 0 {
		relay.HydrateChannelConfig(s.DB, ch, t.ChannelConfigID)
	}
	fwd := s.resolveTaskForwardByEID(ctx, t.ForwardRuleEID, t.Model)
	if fwd == nil {
		fwd = forward.InferVideoForwardFromBaseURL(ch.BaseURL)
	}
	if meta := parseTaskRequestMeta(t.RequestMetaJSON); meta != nil && meta.Cascade != nil {
		s.pollCascadeTask(ctx, t, ch, fwd, meta)
		return
	}
	if !taskTargetMatches(t, ch) {
		s.Log.Error("task target unavailable", "task", t.TaskID)
		return
	}
	ch = ch.ForTaskContinuation(t.Model, t.UpstreamModel)
	ad, err := s.taskAdaptor(ctx, ch, fwd, t.OrgID, t.APIKeyID, t.Model, t.TaskID, t)
	if err != nil {
		s.Log.Error("task adaptor missing", "task", t.TaskID, "provider", t.Provider)
		return
	}
	result, err := s.queryLegacy(ctx, t, ad, ch, fwd, t.CredentialID, t.Model, t.UpstreamTaskID)
	if err != nil {
		s.Log.Warn("task upstream query unavailable", "task", t.TaskID)
		return
	}

	switch result.Status {
	case StatusRunning:
		if t.Status == StatusQueued {
			now := s.Now()
			// 非终态转移也走 CAS，输了说明并发轮询已处理
			s.DB.Model(&Task{}).Where("id = ? AND status = ?", t.ID, StatusQueued).
				Updates(map[string]any{"status": StatusRunning, "started_at": now})
		}
	case StatusSucceeded:
		// 产物二跳取件（接口缺口②）：succeeded 但只给了中间引用（hailuo file_id）时，用同一 key
		// 发第二请求换真实产物 URL。取件失败=本轮未就绪，return 下轮重试（绝不误判任务失败——
		// 视频已生成，只是取件抖动；sweepTimedOut 兜底防永久卡住）。
		if result.ResultURL == "" && result.ResultRef != "" {
			switch fetcher := ad.(type) {
			case ContentStreamer:
				// 产物经平台代理下发（sora 二进制/veo 带 key URI）：对外 URL=代理路径，ResultRef 落库
				// 供 HandleContent 用渠道凭证实时取流。绝不把上游引用直接暴露给用户。
				_ = fetcher
				result.ResultURL = "/v1/video/generations/" + t.TaskID + "/content"
			case ResultFetcher:
				url, ferr := s.fetchArtifactURL(ctx, t, ch, fetcher, result.ResultRef)
				if ferr != nil || url == "" {
					s.Log.Warn("task result fetch not ready, will retry", "task", t.TaskID)
					return
				}
				result.ResultURL = url
			}
		}
		// succeeded 但产物 URL 仍空（对抗 review CONFIRMED）：视频/音乐类任务 succeeded 必有可下载产物，
		// 空 URL = 上游"状态先到产物后到"窗口 / 缺 ResultFetcher / 二跳未就绪——本轮重试，绝不为取不回的
		// 产物按次全额结算（B 类会收满 est）。sweepTimedOut 30min 兜底：真·无产物则超时失败退款。
		// 豁免按次计价任务（PerCallUSD>0，MJ 等）：费用固定与产物 URL 无关，且 describe/shorten 类
		// 动作产出本就是文本（imageUrl 恒空）——不豁免会永卡至超时全退，而客户端已经过 /mj fetch
		// 透传拿走产物 = 成功却分文未收（对抗 review CONFIRMED HIGH，资金红线）。
		if result.ResultURL == "" && !t.PricePerCallUSD.IsPositive() {
			s.Log.Warn("task reported succeeded but result URL empty, will retry", "task", t.TaskID)
			return
		}
		s.settleSuccess(t, result)
	case StatusCancelled:
		s.settleCancel(t, "cancelled upstream")
	case StatusFailed:
		s.settleFailure(t, result.FailReason, true) // FailReason 是上游原文（可能回显 prompt 片段）
	}
}

// settleSuccess：CAS 终态转移 + 资金结算在同一事务（赢者结算，输者无操作）。
func (s *Service) settleSuccess(t *Task, result QueryResult) {
	s.settleSuccessWithMeta(t, t.RequestMetaJSON, result)
}

// A legacy cascade must not discard its private receipt before accounting
// and the public result commit together.
func (s *Service) settleSuccessWithMeta(t *Task, meta string, result QueryResult) {
	// 计费快照，不读实时价。0048：快照含 PerCallUSD——按次模型（MJ）此前重建价缺该字段，
	// Cost 走 token 路径算出 0（成功却收 0，资金 bug）。
	price := &relay.ModelPrice{OutputUSDPer1M: t.PriceOutUSDPer1M, PerCallUSD: t.PricePerCallUSD}
	ratio := t.GroupRatio
	if !ratio.IsPositive() {
		ratio = decimal.NewFromInt(1) // 0032 前旧行/异常快照：按 1 兜底（与历史行为一致）
	}
	actual := decimal.Zero
	usageSource := invocation.UsageSourceUpstream
	billingDetail := ""
	ledgerReason := fmt.Sprintf("task model=%s tokens=%d", t.Model, result.CompletionTokens)
	effDisc := ratio
	srcLabel := pricing.DiscountSourceLabel(nil, ratio, decimal.NewFromInt(1))
	unit := pricing.CurrencyUnit(s.DB)
	usedFallbackToken := false
	var fallbackTokens int64
	b, bRule, quoteErr := s.settlementRule(t)
	if quoteErr != nil {
		s.deferInvalidQuote(t)
		return
	}
	if t.dashScopeImage() {
		actual, billingDetail, quoteErr = t.dashScopeImageCost(b, bRule, result.CompletionTokens, ratio)
		if quoteErr != nil {
			s.deferInvalidQuote(t)
			return
		}
		if bRule != nil {
			effDisc = ratio.Mul(b.EffectiveDiscount())
			srcLabel = pricing.DiscountSourceLabel(b, ratio, decimal.NewFromInt(1))
		}
		ledgerReason = billingDetail
	} else if bRule != nil {
		effDisc = ratio.Mul(b.EffectiveDiscount())
		srcLabel = pricing.DiscountSourceLabel(b, ratio, decimal.NewFromInt(1))
		billTokens := result.CompletionTokens
		if billTokens <= 0 {
			billTokens = t.EstTokens
			usageSource = invocation.UsageSourceEstimated
		}
		var measuredSeconds float64
		if bRule.BillingType == pricing.BillingTypeDuration && result.DurationSource == "provider" && result.Duration > 0 && t.usesDashScopeBilling() {
			measuredSeconds = result.Duration
			usageSource = invocation.UsageSourceUpstream
		}
		actual, billingDetail = computeTaskRuleActual(b, bRule, billTokens, ratio, t.FeaturesJSON, t.TimeMultiplier, measuredSeconds)
		if billingDetail != "" {
			ledgerReason = billingDetail
		}
	} else {
		switch {
		case price.PerCallUSD.IsPositive():
			// 按次固定价：usage 与金额无关（MJ 等不报 token），无需"缺 usage"告警
			actual = price.PerCallUSD.Mul(ratio)
			billingDetail = fmt.Sprintf("按次计费 -> (1次 * %s单价 * %s倍率)", price.PerCallUSD.String(), effDisc.StringFixed(2))
		case result.CompletionTokens > 0:
			actual = price.Cost(0, 0, result.CompletionTokens).Mul(ratio)
			usedFallbackToken = true
			fallbackTokens = result.CompletionTokens
		default:
			// 上游没给 usage：按预估收（保守；上游 usage 缺失会在日志可见）
			actual = price.Cost(0, 0, t.EstTokens).Mul(ratio)
			usedFallbackToken = true
			fallbackTokens = t.EstTokens
			usageSource = invocation.UsageSourceEstimated
			s.Log.Warn("task usage missing from upstream, charged by estimate", "task", t.TaskID)
		}
	}
	// 扣余额前先舍入，否则 PostgreSQL 对余额减法与流水分别舍入可能差一个最小单位。
	actual = actual.Round(8)
	// capture 永不超过 hold（预授权语义 + 资金红线①防护，对抗 review CONFIRMED）：
	// A 类任务（kling/vidu）上游用量单位量纲无法先验封顶，若 EstimateOutputTokens 低估、真实
	// usage 超出预冻结，结算超出部分由平台吸收（记 warn 供标定），绝不 overage 把用户余额打成负。
	// 对已标定的 seedance（估算是宽上界）此 cap 恒不触发，纯防御。旧行（hold_amount_usd=0）跳过。
	if t.HoldAmountUSD.IsPositive() && actual.GreaterThan(t.HoldAmountUSD) {
		s.Log.Warn("task actual exceeds hold — capping at hold (platform absorbs excess, estimate needs calibration)",
			"task", t.TaskID, "model", t.Model, "actual", actual.String(), "hold", t.HoldAmountUSD.String())
		actual = t.HoldAmountUSD
	}
	if usedFallbackToken {
		billingDetail = pricing.FormatFallbackTokenDetail(0, 0, fallbackTokens, 0, 0, 0, 0, decimal.Zero, decimal.Zero, price.OutputUSDPer1M, effDisc, srcLabel, t.HoldAmountUSD, actual, unit)
	} else {
		billingDetail = pricing.FormatBillingDetail(billingDetail, effDisc, srcLabel, t.HoldAmountUSD, actual, unit)
	}
	won := false
	reqMetaJSON := mergeQueryResultMeta(meta, result)
	var finishedAt time.Time
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		r, guardErr := s.terminalGuard(tx, t)
		if errors.Is(guardErr, errStaleRun) && result.uploadDispatchID != "" {
			r, guardErr = lockCancelledUpload(tx, t)
		}
		if guardErr != nil {
			return guardErr
		}
		now := s.Now()
		finishedAt = now
		updMap := map[string]any{
			"status": StatusSucceeded, "result_url": result.ResultURL,
			"result_ref":    result.ResultRef, // 代理下发厂商的内部引用（0038；其余厂商为空/审计留痕）
			"actual_tokens": result.CompletionTokens, "cost_usd": actual,
			"billing_detail": clipReason(billingDetail, 500),
			"finished_at":    now,
		}
		if reqMetaJSON != "" && reqMetaJSON != t.RequestMetaJSON {
			updMap["request_meta_json"] = reqMetaJSON
		}
		res := tx.Model(&Task{}).
			Where("id = ? AND status IN ?", t.ID, []string{StatusQueued, StatusRunning}).
			Updates(updMap)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil // CAS 输了：另一个轮询已结算，本事务什么都不做（陷阱 1）
		}
		won = true
		if err := settleTaskHold(tx, t, StatusSucceeded, actual, ledgerReason); err != nil {
			return err
		}
		return s.terminalTx(tx, t, r, StatusSucceeded, usageSource, result)
	})
	if err != nil {
		t.transitionErr = err
		if !errors.Is(err, errStaleRun) {
			s.Log.Error("TASK SETTLE FAILED — manual reconcile needed", "task", t.TaskID)
		}
		return
	}
	if !won {
		return
	}
	t.Status, t.CostUSD, t.BillingDetail = StatusSucceeded, actual, billingDetail
	t.ResultURL, t.ActualTokens, t.RequestMetaJSON, t.FinishedAt = result.ResultURL, result.CompletionTokens, reqMetaJSON, &finishedAt
	if t.WorkflowVersion == 2 {
		s.Wake()
		return
	}
	s.recordInvocation(t, invocation.StatusSuccess, http.StatusOK, result.CompletionTokens, actual, usageSource, "", result.RawUsage)
	s.emitNotify(t, eventTaskCompleted) // 终态通知（§4.9）：CAS 赢者唯一 emit 点，天然不重
	s.deliverClientCallback(t)
	s.Log.Info("task succeeded", "task", t.TaskID, "cost", actual)
}

func (s *Service) settleFailure(t *Task, reason string, upstreamOrigin bool) {
	if reason == "" {
		reason = "upstream reported failure"
	}
	s.settleTerminalRelease(t, StatusFailed, reason, upstreamOrigin, http.StatusBadGateway, QueryResult{})
}

func (s *Service) settleCancel(t *Task, reason string) {
	if reason == "" {
		reason = "cancelled"
	}
	s.settleTerminalRelease(t, StatusCancelled, reason, false, 499, QueryResult{})
}

// Public task views, native views and callbacks all read the same terminal
// record. Preserve exact public categories only. A valid prefix may still be
// followed by the original prompt, an account identifier or a signed URL.
func publicTaskFailure(reason string) string {
	switch reason {
	case "task failed", "upstream video generation failed", "video filtered",
		"content filtered by safety system", "content policy violation", "content policy",
		"content_policy", "content_policy_violation", "content_filter", "safety_violation",
		"invalid_input", "quota exceeded", "rate_limit_exceeded", "insufficient_quota",
		"cascade stage2 failed: enhance gpu oom", "cascade stage2 failed: media enhance failed",
		"DashScope task failed", "media enhance failed", "submit rejected: invalid_input",
		"submit rejected: " + mjBadInput, "submit rejected: " + mjSensitiveWords, "submit rejected: " + mjQueueFull:
		return reason
	default:
		return "upstream reported failure"
	}
}

// settleTerminalRelease atomically records a failed/cancelled transition and
// releases the reservation. Only the CAS winner emits completion records.
func (s *Service) settleTerminalRelease(t *Task, targetStatus, reason string, upstreamOrigin bool, invCode int, result QueryResult) {
	if upstreamOrigin && remoteProvider(t.Provider) == "dashscope" && parseTaskRequestMeta(t.RequestMetaJSON).DashScopeNative {
		// A DashScope failure may echo the account's task ID or a signed URL.
		// Store only a public reason so other query and callback views are safe.
		reason = "DashScope task failed"
	} else if upstreamOrigin {
		reason = publicTaskFailure(reason)
	}
	reason = clipReason(reason, 1024) // fail_reason VARCHAR(1024) 上限（0156；按字节截断比字符限制更保守）
	brief := "task failed"
	if targetStatus == StatusCancelled {
		brief = "task cancelled"
	} else if upstreamOrigin {
		brief = "upstream reported failure"
	}
	won := false
	var finishedAt time.Time
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		r, guardErr := s.terminalGuard(tx, t)
		if guardErr != nil {
			return guardErr
		}
		now := s.Now()
		finishedAt = now
		query := tx.Model(&Task{}).Where("id = ? AND status IN ?", t.ID, []string{StatusQueued, StatusRunning})
		updates := map[string]any{"status": targetStatus, "fail_reason": reason, "finished_at": now}
		if t.Provider == xaiProvider && result.VendorCostTicks > 0 {
			updates["request_meta_json"] = mergeQueryResultMeta(t.RequestMetaJSON, result)
		}
		if t.terminalReason == submitRejected {
			query = query.Where("upstream_task_id=''")
			if r == nil {
				query = query.Where("request_meta_json=?", t.RequestMetaJSON)
			}
		}
		res := query.Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil // CAS 输了
		}
		won = true
		if err := settleTaskHold(tx, t, targetStatus, decimal.Zero, ""); err != nil {
			return err
		}
		return s.terminalTx(tx, t, r, targetStatus, "", result)
	})
	if err != nil {
		t.transitionErr = err
		if !errors.Is(err, errStaleRun) {
			s.Log.Error("TASK FAIL-RELEASE FAILED — funds stuck", "task", t.TaskID)
		}
		return
	}
	if !won {
		return
	}
	t.Status = targetStatus
	t.FailReason = reason
	t.FinishedAt = &finishedAt
	if t.WorkflowVersion == 2 {
		s.Wake()
		return
	}
	s.recordInvocation(t, invocation.StatusUpstreamError, invCode, 0, decimal.Zero, "", brief, nil)
	s.emitNotify(t, eventTaskFailed) // 终态通知（§4.9）：CAS 赢者唯一 emit 点
	s.deliverClientCallback(t)
	s.Log.Warn("task ended without charge", "status", targetStatus, "task", t.TaskID)
}

// recordInvocation：任务终态落 Invocation Store（视频消费进请求日志/用量口径，P0-1 配套）。
// request_id 复用对外 task_id（uk_inv_request 唯一键 + CAS 赢者唯一，天然不重）。
func (s *Service) recordInvocation(t *Task, status string, code int, tokens int64, cost decimal.Decimal, usageSource, brief string, rawUsage json.RawMessage) {
	if s.Rec == nil {
		return
	}
	modality := invocation.ModalityVideo
	switch t.Provider { // 非视频 task 厂商的模态归类（usage/控制台按模态分账依赖）
	case "suno":
		modality = invocation.ModalityMusic
	case "midjourney":
		modality = invocation.ModalityImage
	}
	respMap := map[string]any{
		"status":  t.Status,
		"task_id": t.TaskID,
	}
	if cleaned := invocation.UsageCounts(rawUsage); len(cleaned) > 0 {
		respMap["usage"] = cleaned
	} else if tokens > 0 || t.Status == StatusSucceeded {
		respMap["usage"] = map[string]any{
			"prompt_tokens":     int64(0),
			"completion_tokens": tokens,
			"total_tokens":      tokens,
		}
	}
	respBytes, _ := json.Marshal(respMap)
	var pending *invocation.InvocationContent
	if t.BillingDetail != "" || len(respBytes) > 0 {
		pending = &invocation.InvocationContent{
			RequestID:       t.TaskID,
			BillingDetail:   t.BillingDetail,
			ResponseContent: string(respBytes),
		}
	}
	s.Rec.Record(&invocation.Invocation{
		OrgID: t.OrgID, UserID: t.UserID, APIKeyID: t.APIKeyID,
		RequestID: t.TaskID, Model: t.Model, Modality: modality,
		ChannelID: t.ChannelID, Provider: t.Provider,
		Status: status, StatusCode: code,
		CompletionTokens: tokens, CostUSD: cost, UsageSource: usageSource,
		UpstreamRequestID: t.UpstreamTaskID,
		ForwardRuleEID:    t.ForwardRuleEID,
		BillingRulePID:    t.BillingRulePID,
		GroupName:         t.GroupName,
		ChannelConfigID:   t.ChannelConfigID,
		DurationMs:        int(s.Now().Sub(t.SubmittedAt).Milliseconds()),
		ErrorBrief:        brief,
		PendingContent:    pending,
	})
}

// taskContentParts：把 OpenAI 风格 content 数组拆成 prompt 文本 + 图片 URL 列表，供不吃 content
// 数组、要平铺 prompt/image 字段的厂商 adaptor（kling/vidu 等）用。ModelArk 系（doubao）原生吃
// content 数组，走 payload["content"]=in.Content 透传，不用本函数。
// content 项形如 {type:"text",text:...} / {type:"image_url",image_url:{url:...}}（大小写变体键容忍）。
func taskContentParts(content []any) (prompt string, images []string) {
	var texts []string
	for _, item := range content {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if t := mapStringFold(m, "text"); t != "" {
			texts = append(texts, t)
		}
		// image_url.url（嵌套）或直接 image 字段
		if iu, ok := mapAnyFold(m, "image_url").(map[string]any); ok {
			if u := mapStringFold(iu, "url"); u != "" {
				images = append(images, u)
			}
		} else if u := mapStringFold(m, "image"); u != "" {
			images = append(images, u)
		}
	}
	return strings.Join(texts, "\n"), images
}

func mapAnyFold(m map[string]any, key string) any {
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return nil
}

func mapStringFold(m map[string]any, key string) string {
	if s, ok := mapAnyFold(m, key).(string); ok {
		return s
	}
	return ""
}

// clipReason：按字节截断并去除尾部半个 rune（utf8mb4 列防非法 UTF-8，与 relay.clipMeta 同款）。
func clipReason(sv string, maxBytes int) string {
	if len(sv) <= maxBytes {
		return sv
	}
	return strings.ToValidUTF8(sv[:maxBytes], "")
}

// sweepTimedOut：僵尸任务清扫（CAS + 全退；上限每轮 100，知识库 §6.2）。
func (s *Service) sweepTimedOut() {
	now := s.Now()
	bindTimeout := s.CallbackBindTimeout
	if bindTimeout <= 0 {
		bindTimeout = defaultCallbackBindTimeout
	}
	if s.TaskTimeout > 0 && s.TaskTimeout < bindTimeout {
		bindTimeout = s.TaskTimeout
	}
	bindCutoff := now.Add(-bindTimeout)
	var unbound []Task
	legacy := s.DB
	deadline := "submitted_at < ?"
	if s.DB.Dialector.Name() == "postgres" {
		legacy = legacy.Where("workflow_version=1").Session(&gorm.Session{})
	} else if s.DB.Dialector.Name() == "sqlite" {
		// Old rows can retain a local offset, new reservations use UTC.
		// SQLite compares timestamp text lexically. Include the boundary
		// millisecond here and check the original precision below.
		deadline = "julianday(submitted_at) <= julianday(?)"
		legacy = legacy.Order("julianday(submitted_at), id").Session(&gorm.Session{})
	}
	// A rejected receipt needs no binding timeout. Filter by marker only
	// among unbound legacy rows, then verify the decoded evidence before
	// releasing a hold. A coincidental substring must not cause a refund.
	if err := legacy.Where(`status IN ? AND upstream_task_id='' AND (`+deadline+` OR request_meta_json LIKE ?)`,
		[]string{StatusQueued, StatusRunning}, bindCutoff, `%"rejected_submission_id"%`).Limit(100).Find(&unbound).Error; err == nil {
		for i := range unbound {
			t := &unbound[i]
			if parseTaskRequestMeta(t.RequestMetaJSON).RejectedSubmissionID != nil {
				t.terminalReason = submitRejected
				s.settleFailure(t, submitRejected, false)
			} else if t.SubmittedAt.Before(bindCutoff) {
				s.settleFailure(t, fmt.Sprintf("callback bind timeout (%s): upstream task id not received", bindTimeout), false)
			}
		}
	}

	cutoff := now.Add(-s.TaskTimeout)
	var tasks []Task
	if err := legacy.Where("status IN ? AND "+deadline,
		[]string{StatusQueued, StatusRunning}, cutoff).Limit(100).Find(&tasks).Error; err != nil {
		return
	}
	for i := range tasks {
		if tasks[i].SubmittedAt.Before(cutoff) {
			s.settleFailure(&tasks[i], fmt.Sprintf("task timeout (%s)", s.TaskTimeout), false)
		}
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("t%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func (s *Service) findScopedTask(ctx context.Context, orgID uint64, idOrTaskID string, admin bool) (*Task, error) {
	ref := strings.TrimSpace(idOrTaskID)
	if ref == "" {
		return nil, gorm.ErrRecordNotFound
	}
	q := s.DB.WithContext(ctx).Model(&Task{})
	if !admin || orgID > 0 {
		q = q.Where("org_id = ?", orgID)
	}
	t := &Task{}
	if err := q.Where("task_id = ?", ref).First(t).Error; err == nil {
		return t, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if numID, err := strconv.ParseUint(ref, 10, 64); err == nil && numID > 0 {
		qNum := s.DB.WithContext(ctx).Model(&Task{})
		if !admin || orgID > 0 {
			qNum = qNum.Where("org_id = ?", orgID)
		}
		if err := qNum.Where("id = ?", numID).First(t).Error; err != nil {
			return nil, err
		}
		return t, nil
	}
	return nil, gorm.ErrRecordNotFound
}

// SyncTask 主动向游离上游查询在途任务最新状态并落库结算（用于控制台「手动同步」）。
func (s *Service) SyncTask(ctx context.Context, orgID uint64, idOrTaskID string, admin bool) (*Task, error) {
	t, err := s.findScopedTask(ctx, orgID, idOrTaskID, admin)
	if err != nil {
		return nil, err
	}
	if t.WorkflowVersion == 2 {
		s.pollDue(ctx, t.TaskID)
		return s.Get(t.OrgID, t.TaskID)
	}
	if (t.Status == StatusQueued || t.Status == StatusRunning) && t.UpstreamTaskID != "" && s.Keyring != nil {
		s.pollOne(ctx, t)
		reloaded := &Task{}
		if err := s.DB.WithContext(ctx).First(reloaded, t.ID).Error; err == nil {
			return reloaded, nil
		}
	}
	return t, nil
}

// CancelTask 取消在途任务并原子触发 CAS 失败退款（ledger.Release + Key 配额回退）。
func (s *Service) CancelTask(ctx context.Context, orgID uint64, idOrTaskID string, admin bool) (*Task, error) {
	t, err := readTaskSnapshot(ctx, s, func(view *Service) (*Task, error) {
		t, err := view.findScopedTask(ctx, orgID, idOrTaskID, admin)
		if err != nil {
			return nil, err
		}
		if t.Status != StatusQueued && t.Status != StatusRunning {
			return nil, ErrTaskNotCancellable
		}
		if t.WorkflowVersion == 2 {
			if err := view.loadRun(ctx, t); err != nil {
				return nil, err
			}
		}
		return t, nil
	})
	if err != nil {
		return nil, err
	}
	if t.WorkflowVersion == 2 {
		return s.cancelWorkflow(ctx, t)
	}
	// Native Veo has no cancellation receipt. The legacy queued state
	// can already represent a dispatched operation, so a customer DELETE
	// must not release its hold before the authoritative terminal result.
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	if version := nativeVeoVersion(t.Provider); !admin && version != "" && meta.AdapterVersion == version {
		return nil, ErrTaskNotCancellable
	}
	if cm := meta.Cascade; cm != nil && !cm.SkipS2 {
		active, err := s.markLegacyCascadeCancel(ctx, t)
		if err != nil {
			return nil, err
		}
		if active {
			return t, nil
		}
	}
	fwd := s.resolveTaskForwardByEID(ctx, t.ForwardRuleEID, t.Model)
	cancelPath := ""
	authType := ""
	if fwd != nil {
		cancelPath = strings.TrimSpace(fwd.CancelPath)
		authType = strings.TrimSpace(fwd.AuthType)
	}
	if cancelPath == "" && (t.Provider == "volcengine" || t.Provider == "ark") {
		cancelPath = "/api/v3/contents/generations/tasks/${task_id}"
	}
	mustConfirm := !admin && t.Status == StatusRunning
	if mustConfirm && cancelPath == "" {
		return nil, ErrTaskNotCancellable
	}
	if mustConfirm || t.UpstreamTaskID != "" && s.Keyring != nil && cancelPath != "" {
		err := s.sendUpstreamCancel(ctx, t, cancelPath, authType)
		if errors.Is(err, errRemoteConflict) || errors.Is(err, errPinnedCredential) {
			// Preserve pending on reload without overwriting a concurrent
			// completion or a newer cascade stage.
			meta := parseTaskRequestMeta(t.RequestMetaJSON)
			meta.CancelPending = true
			raw, encodeErr := json.Marshal(meta)
			if encodeErr != nil {
				return nil, encodeErr
			}
			if updateErr := s.DB.WithContext(ctx).Model(&Task{}).
				Where("id=? AND org_id=? AND upstream_task_id=? AND request_meta_json=? AND status IN ?", t.ID, t.OrgID, t.UpstreamTaskID, t.RequestMetaJSON, []string{StatusQueued, StatusRunning}).
				Update("request_meta_json", string(raw)).Error; updateErr != nil {
				return nil, updateErr
			}
			return s.Get(t.OrgID, t.TaskID)
		}
		if mustConfirm && err != nil {
			return nil, err
		}
	}
	s.settleCancel(t, "cancelled via console")
	if t.transitionErr != nil && !errors.Is(t.transitionErr, errStaleRun) {
		return nil, errUnavailable
	}
	reloaded := &Task{}
	if err := s.DB.WithContext(ctx).First(reloaded, t.ID).Error; err == nil {
		return reloaded, nil
	}
	return t, nil
}

func (s *Service) sendUpstreamCancel(ctx context.Context, t *Task, cancelPath, authType string) error {
	if s.Keyring == nil || t.UpstreamTaskID == "" || cancelPath == "" {
		return ErrTaskNotCancellable
	}
	ch := &relay.Channel{}
	if err := s.DB.WithContext(ctx).First(ch, t.ChannelID).Error; err != nil {
		return err
	}
	if t.ChannelConfigID != 0 {
		relay.HydrateChannelConfig(s.DB.WithContext(ctx), ch, t.ChannelConfigID)
	}
	if !taskTargetMatches(t, ch) || !s.acceptsNativeTask(ctx, t.OrgID, t.APIKeyID, t.TaskID) {
		return errPinnedCredential
	}
	ch = ch.ForTaskContinuation(t.Model, t.UpstreamModel)
	credID, credential, enc, err := s.taskCredential(ctx, t, ch)
	if err != nil || s.validateDispatchCredential(ctx, ch, t.OrgID, credID, t.Model, enc) != nil {
		return errPinnedCredential
	}
	expanded := forward.ExpandUpstreamPath(cancelPath, cmp.Or(t.UpstreamModel, ch.UpstreamModel(t.Model)), t.UpstreamTaskID)
	parsedURL, err := forward.JoinUpstreamURL(ch.BaseURL, expanded)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, parsedURL.String(), nil)
	if err != nil {
		return err
	}
	if authType == "" {
		authType = forward.AuthBearer
	}
	forward.ApplyAuth(req, authType, credential)
	slot, err := s.continuationSlot(ctx, t, ch, 0, credID, t.Model, enc)
	if err != nil {
		return err
	}
	defer slot.Close()
	slot.sent = true
	resp, err := s.Client.Do(req.WithContext(slot.Context))
	slot.outcome(resp, err)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	slot.credential.Record(ctx, s.DB, ch, credID, t.Model, enc, resp)
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upstream cancel returned HTTP %d", resp.StatusCode)
	}
	_, err = cancellationReceipt(resp, t.UpstreamTaskID)
	return err
}

// BeginDrain stops worker admissions. Already leased operations have a
// separate cancellation budget and must retain their ability to commit.
func (s *Service) BeginDrain() { s.draining.Store(true) }
