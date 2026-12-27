// Package server：core 控制面 HTTP 层（Gin）。
// 业务逻辑一律在 internal/{identity,ledger,relay,...}，handler 只做参数与编排。
package server

import (
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/mailer"
	"github.com/laiai/laiai-next/core/internal/notify"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/task"
	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
	"gorm.io/gorm"
)

type Options struct {
	VendorIngress  VendorIngress
	ProtocolPolicy relay.ProtocolPolicy
	AuthSecret  []byte               // session token HMAC（必填）
	AdminToken  []byte               // X-Admin-Token；空 = admin API 整组禁用
	Keyring     *crypto.Keyring      // 渠道凭证信封加密；nil = 渠道管理禁用
	Recorder    *invocation.Recorder // 调用记录；nil = relay 不记录
	TaskService *task.Service        // 异步任务服务；nil = 按默认构造（main 传入以共享轮询实例）
	// AuthRateBurst：认证端点 per-IP 突发上限；0 = 生产默认 5。测试设大值绕开。
	AuthRateBurst int
	Mailer        mailer.Mailer // 邮件发送；nil = 邮件功能禁用（验证端点 503）
	Log           *slog.Logger
	// RedisRateLimiter：接入 Redis 跨实例限流（多实例部署用）；nil = relay 退化进程内限流。
	RedisRateLimiter *redis.Client
	// ReadDB：只读副本句柄（规模化）；nil = 用主库。🚨 只供「非金钱、容延迟」的分析/用量/排行/
	// 公开价目只读；余额/quota/hold 等金钱判定读永远用主 db（复制延迟致超发，资金红线）。
	ReadDB *gorm.DB
	// InvocationRetentionDays：调用日志保留天数的「启动期默认」（env 注入）。
	// 运营可用 ext_settings.log_retention_days 热覆盖；该值仅作未配置时的回退。0 = 永久保留。
	InvocationRetentionDays int
	// TrustedProxies（指令 P1-2）：可信反代 CIDR/IP。空 = 私网段默认；["none"] = 不信任任何代理头。
	// ClientIP 是 keyGate IP 白名单/认证限流/审计 IP 的共同口径。
	TrustedProxies []string

	// 多服务角色与长流并发治理（性能优化方案）：Role 空值等效 "all"（零回归兼容现有调用方）。
	Role                     string
	AffinityRules            []relay.AffinityRule
	Telemetry                string
	Rates                    admission.RatePolicy
	Capacity                 admission.Policy
	MaxInflightRequests      int
	DispatchLimit            int
	ChannelMaxConcurrent     int
	StreamMaxDuration        time.Duration
	UpstreamFirstByteTimeout time.Duration
	StreamChunkIdleTimeout   time.Duration
	ListenAddr               string
	InstanceName             string
	IsLeader                 func() bool
}

type Server struct {
	draining             atomic.Bool
	coordinationRequired bool
	extensions           *relay.ExtensionStore
	credentialLeases     *relay.CredentialManager
	db                   *gorm.DB
	readDB               *gorm.DB // 只读副本（规模化）；nil 时 readOnly() 回退主 db。仅非金钱分析读用。
	role                 string
	secret               []byte
	adminToken           []byte
	keyring              *crypto.Keyring
	redisClient          *redis.Client
	startedAt            time.Time
	instanceID           string
	instanceName         string
	hostname             string
	listenAddr           string
	isLeaderFn           func() bool
	cpuSampleMu          sync.Mutex
	lastCPUSample        hostCPUSample
	authLimiter          *ipLimiter
	diagLimiter          *ipLimiter         // per-user Key 检测配额（§4.8）——以 userID 为键，抗 IP 轮换
	twofaLimiter         *ipLimiter         // 2FA 二阶段 per-account 限流（防中间票窗口内暴力猜 TOTP）
	relay                *relay.Relay       // 渠道一键测试用；nil = 测试端点 503
	mailer               mailer.Mailer      // 邮件发送；nil = 邮件功能禁用
	notify               *notify.Dispatcher // 统一通知层（§4.9）；nil = 通知禁用
	log                  *slog.Logger
	now                  func() time.Time    // 可注入时钟，测试用
	invRetentionDefault  int                 // 调用日志保留天数的启动期默认（ext_settings 未配置时回退）
	invocationQueries    invocationQueryGate // v1 metadata queries: global 4, subject 2, zero wait.
	forwardResolver      *forward.Resolver
	taskService          *task.Service
	settingsCache        settingsCache
	upstreamHTTP         *http.Client
	arkHTTPClient        *http.Client
	arkOpenAIOverride    string
	arkPollOverride      time.Duration
	upstreamAssetGroupMu sync.Mutex
	maintenanceRunning   atomic.Bool
	dailySyncTracker     invocation.DailySyncTracker
	scheduleMu           sync.Mutex
	scheduleCh           chan struct{}
}

// readOnly 返回只读副本句柄（规模化：分析/用量/排行/公开价目等重读卸载到副本）；未配副本回退主库。
// 🚨 资金红线：仅用于「非金钱、容延迟」只读。余额/quota/hold 预检/任何写永远用 s.db（复制延迟致超发）。
func (s *Server) readOnly() *gorm.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

// Log 返回服务器 logger（payment/audit 等用）。
func (s *Server) Log() *slog.Logger {
	if s.log == nil {
		return slog.Default()
	}
	return s.log
}

// NotifyWakeChan returns the wakeup channel for the outbox delivery worker.
func (s *Server) NotifyWakeChan() <-chan struct{} {
	if s == nil || s.notify == nil {
		return nil
	}
	return s.notify.WakeChan()
}

const controlPlaneBodyLimit = 1 << 20 // 1MB：控制面 JSON 足够（审查 M2）

// New 构建 HTTP handler。后台 job（对账等）需 *Server 句柄时用 NewWithServer。
func New(db *gorm.DB, opts Options) *gin.Engine {
	r, _ := NewWithServer(db, opts)
	return r
}

// NewWithServer 同 New，但额外返回 *Server，供 main.go 启动后台 job（ReconcileTopups 等）。
func NewWithServer(db *gorm.DB, opts Options) (*gin.Engine, *Server) {
	log := opts.Log
	if log == nil {
		log = slog.New(slog.NewJSONHandler(os.Stdout, nil))
	}
	authBurst := opts.AuthRateBurst
	if authBurst == 0 {
		authBurst = 5 // 生产默认：5 突发 + 1/秒补充
	}
	role := normalizeServiceRole(opts.Role)
	servesGateway := role == "all" || role == "gateway"
	servesAdmin := role == "all" || role == "admin"

	s := &Server{
		db: db, readDB: opts.ReadDB, role: role, secret: opts.AuthSecret,
		adminToken: opts.AdminToken, keyring: opts.Keyring,
		redisClient:         opts.RedisRateLimiter,
		coordinationRequired: opts.RedisRateLimiter != nil || opts.Capacity.Shared || opts.Rates.LocalBatch > 0,
		startedAt:           time.Now().UTC(),
		listenAddr:          opts.ListenAddr,
		isLeaderFn:          opts.IsLeader,
		authLimiter:         newIPLimiter(rate.Every(time.Second), authBurst),
		twofaLimiter:        newIPLimiter(rate.Every(time.Second), authBurst), // 与 auth 同档（生产默认 5）；测试设大值绕开
		diagLimiter:         newIPLimiter(rate.Every(30*time.Second), 20),     // per-user 诊断配额（§4.8 对抗 review）：突发 20 后 2/min，抗 IP 轮换的账号侧封顶
		log:                 log,
		now:                 time.Now,
		invRetentionDefault: opts.InvocationRetentionDays,
		scheduleCh:          make(chan struct{}),
	}
	s.initRuntimeIdentity(role, opts)
	s.extensions = relay.NewExtensionStore(db)
	s.credentialLeases = relay.NewCredentialManager(db, opts.Keyring)
	// 邮件走「settings 热配优先 + env 回退」包装：admin 后台填 SMTP 即生效，无需重启/改 env。
	s.mailer = &settingsMailer{s: s, env: opts.Mailer}
	s.authLimiter.useRedis(opts.RedisRateLimiter)  // 多实例：auth 限流跨副本聚合（nil 退化进程内）
	s.twofaLimiter.useRedis(opts.RedisRateLimiter) // 同上：2FA per-account 限流跨副本聚合
	s.diagLimiter.useRedis(opts.RedisRateLimiter)  // 同上：诊断 per-user 配额跨副本聚合
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery(), s.rejectDuringDrain)
	r.Use(func(c *gin.Context) {
		if c.Request.Header.Get("Origin") != "" || c.Request.Header.Get("Referer") != "" {
			task.NoteBrowserOrigin(c.Request)
		}
		c.Next()
	})
	// 可信反代（指令 P1-2）：gin 默认信任一切来源的 X-Forwarded-For——直连 core 的请求可伪造
	// 客户端 IP，绕过 keyGate IP 白名单/认证限流/审计口径。显式收窄：
	//   未配置 → 私网段默认（容器拓扑：core 仅经同网 Caddy 可达，Caddy 会重写不可信 XFF）；
	//   "none" → 不信任任何代理头（core 直接对公网时用）；
	//   其余  → 运营显式给出的 CIDR/IP 列表（CN2/CF 前置拓扑照 runbook 配）。
	trusted := opts.TrustedProxies
	switch {
	case len(trusted) == 1 && trusted[0] == "none":
		trusted = nil
	case len(trusted) == 0:
		trusted = []string{"127.0.0.1/32", "::1/128", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}
	}
	if err := r.SetTrustedProxies(trusted); err != nil {
		// config.Load 已做启动校验；此处仅兜底直连构造（测试）传坏值
		log.Error("invalid trusted proxies, refusing all proxy headers", "err", err)
		_ = r.SetTrustedProxies(nil)
	}

	// Worker shares the dispatch limiter and forward resolver but has no ingress Gate.
	var rl *relay.Relay
	if opts.Keyring != nil {
		rl = relay.New(db, opts.Keyring, opts.Recorder, log.With("component", "relay"))
		rl.Extensions = s.extensions
		rl.CredentialLeases = s.credentialLeases
		rl.SetProtocolPolicy(opts.ProtocolPolicy)
		rl.ConfigureConcurrency(opts.ChannelMaxConcurrent)
		rl.ConfigureCapacity(opts.Capacity, opts.RedisRateLimiter)
		rl.Entrance = admission.NewEntrance(opts.MaxInflightRequests, opts.Capacity)
		rl.ConfigureDispatchLimit(opts.DispatchLimit)
		rl.ConfigureTimeouts(opts.StreamMaxDuration, opts.UpstreamFirstByteTimeout, opts.StreamChunkIdleTimeout)
		rl.ConfigureAffinity(opts.AffinityRules, opts.AuthSecret)
		rl.ConfigureRates(opts.Rates, opts.RedisRateLimiter)
		rl.CountersOnly(opts.Telemetry == "counters")
		if opts.Recorder != nil && opts.Telemetry == "counters" {
			opts.Recorder.PauseAttempts(true)
		}
		rl.UseRedisRateLimiter(opts.RedisRateLimiter)    // 非 nil 才接入；nil 退化进程内限流
		rl.SubscribeInvalidations(opts.RedisRateLimiter) // 跨实例热读缓存失效（同一 Redis 客户端复用）
		s.relay = rl
		s.forwardResolver = rl.Forward // 共享同一解析器实例（Redis 失效跨实例同步）
	} else {
		s.forwardResolver = forward.NewResolver(15 * time.Second)
	}

	// 统一通知层（§4.9）：邮件复用 settingsMailer；出站 webhook 走 guarded client（SSRF 纪律，
	// 恒不放行私网，与 BYOK 同档）。Emit 是 best-effort，keyring 缺失时 webhook 通道不可用（邮件仍可）。
	s.notify = &notify.Dispatcher{
		DB: db, Keyring: opts.Keyring, Log: log.With("component", "notify"),
		Mail:       s.mailer.Send,
		MailActive: s.mailer.Active,
		HTTP:       relay.NewGuardedClient(10*time.Second, false),
		Now:        s.now,
	}
	s.notify.EnableWake()

	r.GET("/healthz", s.healthz)
	r.GET("/readyz", s.readyz)
	if rl != nil && opts.Telemetry != "private" {
		r.GET("/internal/relay/metrics", s.adminRequired(identity.PlatRoleAdmin), s.internalRelayMetrics)
	}
	r.GET("/assets/icons/lobe/:file", s.handleServeLobeIcon)
	inflightGuard := maxInflightMiddleware(rl)
	if servesGateway {
		r.GET("/v1/balance", echoTraceHeaders(), s.getTokenBalance)
		r.GET("/v1/user/balance", echoTraceHeaders(), s.getUserBalance)
		models := r.Group("", echoTraceHeaders())
		if inflightGuard != nil {
			models.Use(inflightGuard)
		}
		for _, path := range []string{"/v1/models", "/v1beta/models", "/v1beta/openai/models", "/api/v3/models"} {
			models.GET(path, s.listPricedModels)
			models.GET(path+"/:id", s.listPricedModels)
		}
	}

	if servesAdmin {
		api := r.Group("/api")
		api.Use(bodyLimit(controlPlaneBodyLimit)) // 控制面体上限（审查 M2）
		{
			// 认证端点限流（审查 H1）：挡暴力破解 + Argon2 内存放大
			api.POST("/auth/register", s.authRateLimit(), s.register)
			api.POST("/auth/login", s.authRateLimit(), s.login)
			api.POST("/auth/send-verification", s.authRateLimit(), s.sendVerification)
			api.POST("/auth/2fa", s.authRateLimit(), s.twofaVerifyLogin) // 登录二阶段
			api.GET("/auth/oauth", s.getOAuthProviders)                  // 已配置的 OAuth 提供方
			api.GET("/auth/oauth/:provider/start", s.authRateLimit(), s.oauthStart)
			api.GET("/auth/oauth/:provider/callback", s.authRateLimit(), s.oauthCallback) // 限流：callback 触发外联 token 交换 + 建号
			api.POST("/auth/telegram", s.authRateLimit(), s.telegramLogin)                // Telegram Login Widget（gap P1-C）
			api.GET("/pricing", s.getPricing)                                             // 公开价目（营销站/模型市场同源）
			api.GET("/config", s.getConfig)                                               // 公开运营配置（站名/注册开关/公告/法务）
			api.GET("/orgs/public", s.publicJoinableOrgs)                                 // 公开开放加入的团队组织列表
			api.GET("/status", s.publicStatus)                                            // 公开状态页（粗粒度组件健康，M3）
			api.POST("/payment/callback/:provider", s.paymentCallback)                    // 支付 webhook（验签入金，无需登录）

			// authed：会话令牌 + 用户 active（P0-1：封禁用户旧令牌即时失效）。
			authed := api.Group("", s.authRequired(), s.requireActiveUser())
			{
				// —— 账户级（仅需用户 active）：个人资料 / 2FA / 列我的组织 / 切换组织 ——
				// 被移出当前 org 的有效用户仍可在此列出并切换到其它有效 org（switchOrg 校验目标 membership）。
				authed.GET("/me", s.me)
				authed.PATCH("/me", s.updateProfile)
				authed.PUT("/me/preferences", s.updatePreferences)
				authed.POST("/me/password", s.changePassword)
				authed.POST("/me/2fa/setup", s.twofaSetup)
				authed.POST("/me/2fa/enable", s.twofaEnable)
				authed.POST("/me/2fa/disable", s.twofaDisable)
				authed.POST("/me/2fa/backup-codes", s.twofaRegenBackup)  // 重置备用码（gap #3）
				authed.POST("/me/verify", s.authRateLimit(), s.meVerify) // 二次验证换 step-up 令牌（gap #4）；限流防暴力猜密码/TOTP
				authed.GET("/orgs", s.listOrgs)
				authed.POST("/orgs", s.createOrg)
				authed.POST("/orgs/join", s.joinOrg)
				authed.POST("/auth/switch", s.switchOrg)
				authed.POST("/diagnostics/check", s.authRateLimit(), s.checkKey) // Key 检测工具站（§4.8）；限流防拿平台当扫描器/SSRF 跳板
				// 团队邀请（被邀请人侧，0029）：未入队前不能 org-scoped，故挂 authed。
				authed.GET("/invitations", s.listMyInvitations)              // 我收到的待确认邀请
				authed.POST("/invitations/:id/accept", s.acceptInvitation)   // 接受 → 入队
				authed.POST("/invitations/:id/decline", s.declineInvitation) // 拒绝

				// —— org-scoped（P0-1：还需 org active + 当前会话用户仍是该 org 成员）——
				org := authed.Group("", s.requireActiveMembership())
				{
					s.registerCredentialLeases(org, true)
					org.POST("/keys", s.requireStepUpForKeys(), s.createKey) // 受开关保护：开启则需 step-up
					org.GET("/keys", s.listKeys)
					org.DELETE("/keys/:id", s.revokeKey)
					org.DELETE("/keys/:id/purge", s.deleteKey)
					org.GET("/usage", s.getUsage)
					org.GET("/logs/unified", s.getUnifiedLogs) // 统一调用流水 + 异步视频任务聚合日志
					org.GET("/usage/export", s.getUsageExport) // 调用明细 CSV 自助导出（Latency/Usage 页）
					org.GET("/usage/summary", s.getUsageSummary)
					org.GET("/usage/by-model", s.getUsageByModel)
					org.GET("/usage/by-key", s.getUsageByKey)         // 仪表盘密钥排行榜
					org.GET("/usage/perf-stats", s.getUsagePerfStats) // 延迟/成功率 服务端分位聚合（Latency 页）
					org.GET("/balance", s.getBalance)
					org.GET("/ledger", s.getLedger)
					org.GET("/payment/methods", s.getPaymentMethods)
					org.POST("/payment/create", s.createTopup)
					org.GET("/payment/orders", s.listTopups)
					org.GET("/payment/recharge-stats", s.getRechargeStats) // 仪表盘本月/近7日充值聚合
					org.GET("/affiliate", s.getAffiliate)
					org.GET("/org/balance-alert", s.getBalanceAlert)     // 余额低预警阈值（0042）
					org.PUT("/org/balance-alert", s.putBalanceAlert)     // 仅 owner/admin
					org.GET("/org/notify-settings", s.getNotifySettings) // 统一通知订阅（§4.9 Notify）
					org.PUT("/org/notify-settings", s.putNotifySettings) // 仅 owner/admin
					org.GET("/org/byok-channels", s.listByokChannels)    // BYOK 自带上游 Key（0044）
					org.POST("/org/byok-channels", s.createByokChannel)
					org.PATCH("/org/byok-channels/:id", s.patchByokChannel)
					org.DELETE("/org/byok-channels/:id", s.deleteByokChannel)
					org.GET("/org/members", s.listMembers)
					org.POST("/org/members", s.inviteMember) // 发邀请（pending），对方确认后才入队
					org.DELETE("/org/members/:user_id", s.removeMember)
					org.GET("/org/invitations", s.listOrgInvitations)         // 本团队待确认邀请（管理者）
					org.DELETE("/org/invitations/:id", s.revokeOrgInvitation) // 撤销待确认邀请（管理者）
					org.GET("/org/join-settings", s.getOrgJoinSettings)       // 读取团队自助加入设置
					org.PUT("/org/join-settings", s.putOrgJoinSettings)       // 更新团队自助加入设置（仅团队管理者）
					org.GET("/tickets", s.listMyTickets)                      // 当前组织客服工单列表
					org.POST("/tickets", s.createTicket)                      // 提交客服工单
				}
			}

			// —— support 级（客服只读排查）：仅工单与统一日志/统计只读视图（禁止改渠道/动资金/改设置）——
			adminSupport := api.Group("/admin", s.adminRequired(identity.PlatRoleSupport))
			{
				adminSupport.GET("/log-stats", s.adminLogStats)           // 日志量 + 保留期一览
				adminSupport.GET("/logs/unified", s.adminListUnifiedLogs) // 全平台统一调用+视频任务只读视图
				adminSupport.GET("/tickets", s.adminListTickets)          // 全平台客服工单只读列表
				adminSupport.GET("/tickets/:id", s.adminGetTicket)        // 全平台客服工单只读详情
			}

			admin := api.Group("/admin", s.adminRequired(identity.PlatRoleAdmin))
			{
				// —— admin 级（运营）：渠道 / 模型定价 / 查看 ——（对标 NewAPI AdminAuth）
				s.registerExtensions(admin)
				s.registerCredentialLeases(admin, false)
				admin.GET("/task-access-impact", s.adminTaskAccessImpact)
				admin.GET("/forward-rules/:id/cascade-preview", s.adminCascadePreview)
				admin.POST("/task-deliveries/:id/replay", s.adminReplayTaskDelivery)
				admin.POST("/channels", s.adminCreateChannel)
				admin.GET("/channels", s.adminListChannels)
				admin.PUT("/channels/:id", s.adminUpdateChannel)
				admin.POST("/channels/:id/disable", s.adminDisableChannel) // 手动禁用（status→0）
				admin.POST("/channels/:id/enable", s.adminEnableChannel)   // 重新启用恢复（→1）
				admin.DELETE("/channels/:id", s.adminDeleteChannel)        // 真正删除渠道行
				admin.POST("/channels/:id/test", s.adminTestChannel)
				admin.POST("/channels/probe", s.adminProbeChannel)
				admin.POST("/diagnostics/check", s.adminCheckKey) // Key 检测丰富指纹（§4.8 v1.1，运维检测上游质量）
				// 渠道多 key 管理（0034 Multi-key）
				admin.GET("/channels/:id/credentials", s.adminListChannelKeys)
				admin.POST("/channels/:id/credentials", s.adminAddChannelKey)
				admin.POST("/channels/:id/credentials/:cid/disable", s.adminDisableChannelKey)
				admin.POST("/channels/:id/credentials/:cid/enable", s.adminEnableChannelKey)
				admin.DELETE("/channels/:id/credentials/:cid", s.adminDeleteChannelKey)
				admin.GET("/channels/:id/fetch-models", s.adminFetchChannelModels) // 自动拉模型+缺失检测（gap P2-D）
				// 上游模型同步动作（0037 §3.10）：一键上货/下架/忽略
				admin.POST("/channels/:id/apply-models", s.adminApplyChannelModels)
				admin.POST("/channels/:id/mark-removed", s.adminMarkChannelModelsRemoved)
				admin.POST("/channels/:id/ignore-models", s.adminIgnoreChannelModels)
				admin.POST("/model-prices", s.adminUpsertPrice)
				admin.GET("/model-prices", s.adminListPrices)
				admin.GET("/model-mapping-conflicts", s.adminMappingConflicts)
				admin.POST("/model-meta", s.adminUpsertModelMeta) // 模型元数据 upsert（gap P2-D）
				admin.GET("/model-catalog", s.adminModelCatalog)
				admin.GET("/pricing-catalog", s.adminPricingCatalog)
				admin.GET("/providers", s.adminListProviders)
				admin.GET("/orgs", s.adminListOrgs)
				admin.POST("/orgs", s.adminCreateTeamOrg)
				admin.PUT("/orgs/:id/join-settings", s.adminSetOrgJoinSettings)
				admin.POST("/tickets/:id/reply", s.adminReplyTicket)
				admin.PATCH("/tickets/:id/status", s.adminUpdateTicketStatus)
				admin.GET("/overview", s.adminOverview)
				admin.GET("/analytics", s.adminAnalytics)
				admin.GET("/channel-health", s.adminChannelHealth)          // M2 渠道健康看板
				admin.GET("/model-channel-stats", s.adminModelChannelStats) // (model×channel) 交叉看板（§5）
				admin.GET("/logs/:id/attempts", s.adminLogAttempts)
				admin.GET("/audit-logs", s.adminListAuditLogs)
				admin.GET("/users", s.adminListUsers)
				admin.GET("/users/:id", s.adminGetUser)
				admin.GET("/users/:id/wallet-details", s.adminGetUserWalletDetails)
				admin.POST("/users", s.adminCreateUser)
				admin.PUT("/users/:id", s.adminUpdateUser)
				admin.DELETE("/users/:id", s.adminDeleteUser)
				admin.POST("/users/:id/impersonate", s.adminImpersonateUser)
				admin.POST("/users/:id/manage", s.adminManageUser)           // 含 targetRole 守卫（不能动同级/更高）
				admin.POST("/users/:id/remark", s.adminSetUserRemark)        // 运营备注（gap P2-B，含等级守卫）
				admin.GET("/usage/by-user", s.adminUsageByUser)              // 全平台按用户聚合用量（gap P2-B）
				admin.GET("/usage/by-user/export", s.adminUsageByUserExport) // 同上 CSV 导出

				admin.GET("/channel-categories", s.adminListChannelCategories)
				admin.POST("/channel-categories", s.adminCreateChannelCategory)
				admin.PUT("/channel-categories/:id", s.adminUpdateChannelCategory)
				admin.DELETE("/channel-categories/:id", s.adminDeleteChannelCategory)

				admin.GET("/billing-rules", s.adminListBillingRules)
				admin.POST("/billing-rules", s.adminCreateBillingRule)
				admin.PUT("/billing-rules/:id", s.adminUpdateBillingRule)
				admin.DELETE("/billing-rules/:id", s.adminDeleteBillingRule)

				admin.GET("/forward-rules", s.adminListForwardRules)
				admin.POST("/forward-rules", s.adminCreateForwardRule)
				admin.PUT("/forward-rules/:id", s.adminUpdateForwardRule)
				admin.DELETE("/forward-rules/:id", s.adminDeleteForwardRule)

				admin.GET("/model-rule-bindings", s.adminListModelRuleBindings)
				admin.POST("/model-rule-bindings", s.adminUpsertModelRuleBinding)
				admin.PUT("/model-rule-bindings/:model", s.adminUpsertModelRuleBinding)
				admin.DELETE("/model-rule-bindings/:model", s.adminDeleteModelRuleBinding)

				// —— superadmin 级（资金 / 系统设置 / 定价策略 / 授权）——（对标 NewAPI RootAuth）
				su := admin.Group("", s.requireSuperadmin())
				{
					// 跨租户全平台调用明细（org_id/user_id/model/cost）：限 superadmin（P2-3）
					su.GET("/invocations", s.adminListInvocations)
					su.POST("/channels/:id/protocols/probe", s.adminProbeProtocol)
					su.GET("/invocations/export", func(c *gin.Context) { s.handleInvocationExportV1(c, true) })
					su.POST("/credits", s.adminGrantCredit) // 授信入金（动钱）
					su.GET("/settings", s.adminGetSettings) // 系统设置
					su.PUT("/settings", s.adminSetSettings)
					su.GET("/group-ratios", s.adminListGroupRatios) // 差异化定价倍率
					su.POST("/group-ratios", s.adminUpsertGroupRatio)
					su.DELETE("/group-ratios/:name", s.adminDeleteGroupRatio)
					su.GET("/model-group-ratios", s.adminListModelGroupRatios) // 二层 (分组,模型) 倍率（gap P2-F）
					su.POST("/model-group-ratios", s.adminUpsertModelGroupRatio)
					su.DELETE("/model-group-ratios", s.adminDeleteModelGroupRatio)
					su.PUT("/orgs/:id/group", s.adminSetOrgGroup)            // 指派计费分组（定价）
					su.PUT("/orgs/:id/entitlements", s.adminSetEntitlements) // P0-2 功能调配
					su.PUT("/orgs/:id/shards", s.adminSetOrgShards)          // 规模化：账户分片数（巨客户写吞吐）
					su.POST("/users/:id/role", s.adminSetUserRole)           // 授角色
					su.GET("/payment-channels", s.adminListPaymentChannels)
					su.POST("/payment-channels", s.adminUpsertPaymentChannel)
					su.DELETE("/payment-channels/:id", s.adminDeletePaymentChannel)
					su.POST("/payment-channels/:id/test", s.adminTestPaymentChannel)
					su.GET("/payment-channels/route-preview", s.adminPaymentRoutePreview)
				}
			}
		}
	}

	// The callback endpoint and manual controls can transition tasks on any role.
	// Assemble all consumers before exposing routes or starting background workers.
	ts := opts.TaskService
	if ts == nil {
		ts = task.NewService(db, opts.Keyring, log.With("component", "task"))
	}
	if servesGateway && rl != nil && ts.Gate == nil {
		ts.Gate = rl
	}
	if ts.Dispatch == nil && rl != nil {
		ts.Dispatch = rl
	}
	if ts.Rec == nil {
		ts.Rec = opts.Recorder
	}
	if ts.Notify == nil {
		ts.Notify = s.notify
	}
	if ts.Forward == nil {
		ts.Forward = s.forwardResolver
	}
	if len(ts.CallbackSecret) == 0 && len(opts.AuthSecret) > 0 {
		ts.CallbackSecret = opts.AuthSecret
	}
	s.taskService = ts
	s.wireTaskAssetConverter(ts)

	// Relay 数据面：仅 servesGateway 时挂载（gateway / all）

	if servesGateway && rl != nil {
		// 客户端可观测性头透传（DevEx 承诺）：x-trace-id / x-user-id / x-agent-name 原样回显到响应头，
		// 客户端据此把自己的 trace 与我方 X-Request-Id 对齐。中间件挂在 relay 路由组，不动各 handler。
		vendors := vendorIngress{enabled: opts.VendorIngress, rl: rl, ts: ts}
		rg := r.Group("", vendors.relayTrace())
		if inflightGuard != nil {
			rg.Use(inflightGuard)
		}
		rg.POST("/v1/chat/completions", rl.HandleChatCompletions)
		for _, path := range []string{"/v1/completions", "/v1/edits", "/v1/moderations", "/v1/alpha/search", "/v1/tools/search", "/v1/tools/fetch"} {
			rg.POST(path, rl.HandleNativeOperation)
		}
		// 国内与各厂商原生兼容入站端点：火山方舟 /api/v3、Anthropic /v1/messages、Google Gemini /v1 & /v1beta
		rg.POST("/api/v3/chat/completions", rl.HandleChatCompletions)
		rg.POST("/api/v3/responses", rl.HandleResponses)
		rg.POST("/api/v3/images/generations", rl.HandleImages)
		rg.POST("/api/v3/tts/unidirectional", rl.HandleAudioSpeech)
		rg.POST("/api/v3/tts/unidirectional/sse", rl.HandleAudioSpeech)
		rg.POST("/api/v3/contents/generations", rl.HandleAudioSpeech)
		rg.POST("/api/v3/embeddings/multimodal", rl.HandleEmbeddings)
		rg.POST("/v1/messages", rl.HandleAnthropicMessages)
		rg.POST("/v1/messages/count_tokens", rl.HandleMessagesCount)
		rg.POST("/api/compatible/v1/messages", rl.HandleAnthropicMessages)
		rg.POST("/api/compatible/v1/messages/count_tokens", rl.HandleMessagesCount)
		rg.POST("/anthropic/v1/messages", rl.HandleAnthropicMessages)
		rg.POST("/anthropic/v1/messages/count_tokens", rl.HandleMessagesCount)
		rg.POST("/v1/models/*action", rl.HandleGeminiNative)
		rg.POST(geminiBetaAction, vendors.googleOrGemini())
		rg.POST("/v1/interactions", rl.HandleGeminiNative)
		rg.POST("/v1beta/interactions", rl.HandleGeminiNative)
		// 按实际终端和动作分流，原生与兼容路径共用治理。
		rg.GET("/v1/capabilities", rl.HandleCapabilities)
		rl.UseResponseCapacity()
		rg.GET("/v1/responses", rl.HandleResponsesWS)
		rg.POST("/v1/responses", rl.HandleResponses)
		rg.GET("/v1/responses/:id", rl.HandleResponseLookup)
		rg.POST("/v1/responses/:id/cancel", rl.HandleResponseLookup)
		rg.POST("/v1/responses/compact", rl.HandleResponsesCompact)
		rg.POST("/v1/embeddings", rl.HandleEmbeddings)
		rg.POST("/v1/engines/:engine/embeddings", rl.HandleEmbeddings)
		rg.POST("/compatible-mode/v1/embeddings", rl.HandleEmbeddings)
		rg.POST("/v1/rerank", rl.HandleRerank) // 重排序（WS-1，RAG；Jina/SiliconFlow/Cohere/Qwen）
		rg.POST("/compatible-api/v1/reranks", rl.HandleRerank)
		rg.POST("/api/v1/services/rerank/text-rerank/text-rerank", rl.HandleRerank)
		rg.POST("/v1/images/generations", rl.HandleImages)
		rg.POST("/v1/images/omni-image", rl.HandleImages)
		rg.POST("/v1/images/multi-image2image", rl.HandleImages)
		rg.POST("/v1/wand/hunyuan-image/v3-generation", rl.HandleImages)
		rg.POST("/v1/wand/hunyuan-image/v35-generation", rl.HandleImages)
		rg.POST("/api/v1/services/aigc/multimodal-generation/generation", rl.HandleImages)
		rg.POST("/api/v1/tools-sync/enhance-image", rl.HandleImages)
		rg.POST("/api/v1/tools-sync/remove-image-background", rl.HandleImages)
		rg.POST("/v1/images/edits", rl.HandleImageEdits)                 // 图生图编辑（D1，multipart，按张计价）
		rg.POST("/v1/images/variations", rl.HandleImageVariations)       // 图像变体（D1，multipart）
		rg.POST("/v1/audio/speech", rl.HandleAudioSpeech)                // TTS（gap P2-F，按字符计价）
		rg.POST("/v1/audio/transcriptions", rl.HandleAudioTranscription) // STT（gap P2-F，按次固定价）
		rg.POST("/v1/audio/translations", rl.HandleAudioTranslation)     // STT 翻译到英文（D1，同转写计价）
		rg.GET("/v1/realtime", rl.HandleRealtime)                        // Realtime WS 网关（§3.9；OpenAI/Azure，token 实时计费）

		r.NoRoute(echoTraceHeaders(), func(c *gin.Context) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		})

		// 异步任务（Seedance 类视频生成，设计 §4.4 Task API）
		// 数据面体上限（P0-2）：与 relay 各端点 io.LimitReader 同一上限，超限 413
		vg := r.Group("", echoTraceHeaders(), bodyLimit(relay.MaxRequestBodySize))
		if guard := inflightByClass(rl, mediaClass); guard != nil {
			vg.Use(guard)
		}
		// Seedance / 火山方舟原生异步视频任务入站（/api/v3/contents/generations/tasks）
		vg.POST("/api/v3/contents/generations/tasks", ts.HandleArkNativeCreate)
		vg.GET("/api/v3/contents/generations/tasks", ts.HandleArkNativeList)
		vg.GET("/api/v3/contents/generations/tasks/:id", ts.HandleArkNativeGet)
		vg.DELETE("/api/v3/contents/generations/tasks/:id", ts.HandleArkNativeCancel)
		// 火山方舟素材资产代理（/api?Action=CreateAsset&...）与上游素材转ID（/v1/plugin/:rid/assets）
		vg.POST("/api", s.handleArkAssetProxy)
		vg.POST("/v1/plugin/:rid/assets", s.handleUpstreamAssetProxy)
		// Vidu 官方原生入口（/ent/v2/*）
		vg.POST("/ent/v2/text2video", ts.HandleViduNativeCreate)
		vg.POST("/ent/v2/img2video", ts.HandleViduNativeCreate)
		vg.POST("/ent/v2/start-end2video", ts.HandleViduNativeCreate)
		vg.POST("/ent/v2/reference2video", ts.HandleViduNativeCreate)
		vg.GET("/ent/v2/tasks/:id/creations", ts.HandleViduNativeGet)
		// MiniMax V2 官方原生入口（/v2/video_generation）
		vg.POST("/v2/video_generation", ts.HandleMiniMaxV2NativeCreate)
		vg.GET("/v2/query/video_generation/:id", ts.HandleMiniMaxV2NativeGet)
		vg.GET("/v2/query/video_generation", ts.HandleMiniMaxV2NativeGet)
		// 可灵 3.0 / Omni 原生入口（顶层与 /v1 兼容）
		vg.POST("/text-to-video/:model_id", ts.HandleKlingV3NativeCreate)
		vg.POST("/image-to-video/:model_id", ts.HandleKlingV3NativeCreate)
		vg.POST("/omni-video/:model_id", ts.HandleKlingV3NativeCreate)
		vg.GET("/tasks", ts.HandleKlingV3NativeList)
		vg.POST("/v1/text-to-video/:model_id", ts.HandleKlingV3NativeCreate)
		vg.POST("/v1/image-to-video/:model_id", ts.HandleKlingV3NativeCreate)
		vg.POST("/v1/omni-video/:model_id", ts.HandleKlingV3NativeCreate)
		vg.GET("/v1/tasks", ts.HandleKlingV3NativeList)
		// 阿里百炼 DashScope 原生 + 火山 MediaKit 视频增强入口
		vg.POST("/api/v1/services/aigc/video-generation/video-synthesis", ts.HandleDashScopeNativeCreate)
		vg.GET("/api/v1/tasks/:id", ts.HandleDashScopeNativeGet)
		vg.POST("/api/v1/tools/enhance-video", ts.HandleMediaKitNativeCreate)
		vg.POST("/api/v1/tools/enhance-video-fast", ts.HandleMediaKitNativeCreate)
		vg.POST("/api/v1/tools/enhance-video-generative", ts.HandleMediaKitNativeCreate)
		vg.POST("/api/v1/tools/erase-video-subtitle", ts.HandleMediaKitNativeCreate)
		vg.POST("/api/v1/tools/erase-video-subtitle-pro", ts.HandleMediaKitNativeCreate)
		// OpenAI 视频标准兼容入口（/v1/video/generations + /v1/videos + /v1/tasks/:id）
		vg.POST("/v1/video/generations", ts.HandleCreate)
		vg.GET("/v1/video/generations/:id", ts.HandleGet)
		vg.GET("/v1/video/generations/:id/content", ts.HandleContent)
		vg.HEAD("/v1/video/generations/:id/content", ts.HandleContent)
		vg.DELETE("/v1/video/generations/:id", ts.HandleCancel)
		vg.GET("/v1/images/omni-image/:id", ts.HandleGet)
		vg.GET("/v1/images/multi-image2image/:id", ts.HandleGet)
		vg.GET("/v1/images/generations/:id", ts.HandleGet)
		vg.POST("/v1/videos", ts.HandleCreate)
		vg.POST("/v1/videos/generations", vendors.xaiAlias(ts.HandleCreate))
		vg.POST("/v1/videos/:id/remix", ts.HandleRemix)
		vg.POST("/v1/videos/edits", vendors.xaiAlias(ts.HandleEdit))
		vg.POST("/v1/videos/extensions", vendors.xaiAlias(ts.HandleExtend))
		vg.GET("/v1/videos/*rest", vendors.xaiAlias(vendors.videoGet()))
		vg.HEAD("/v1/videos/*rest", ts.HandleVideosWildcardGet)
		vg.DELETE("/v1/videos/*rest", ts.HandleVideosWildcardDelete)
		vg.GET("/v1/tasks/:id", ts.HandleGet)
		vg.GET("/v1/tasks/:id/artifacts", ts.HandleArtifacts)
		vg.GET("/v1/tasks/:id/artifacts/:ordinal/content", ts.HandleArtifactContent)
		vg.HEAD("/v1/tasks/:id/artifacts/:ordinal/content", ts.HandleArtifactContent)
		vg.DELETE("/v1/tasks/:id", ts.HandleCancel)
		// Midjourney（mjproxy 网关方言，丝滑度批 C-4）：MJ 客户端生态标准协议；task 骨架复用
		vg.POST("/mj/submit/:action", ts.HandleMJSubmit)
		vg.GET("/mj/task/:id/fetch", ts.HandleMJFetch)
		vg.POST("/mj/task/list-by-condition", ts.HandleMJList)
		vg.GET("/mj/image/:id", ts.HandleMJImage)
		vendors.rg, vendors.vg = rg, vg
		vendors.register()
	}
	// Public vendor callback webhook (HMAC-verified against task_id + safety_identifier).
	r.POST("/api/v1/relay/vendor-callback", bodyLimit(1<<20), s.taskService.HandleVendorCallback)
	r.POST("/api/v1/relay/vendor-callback/:id", bodyLimit(1<<20), s.taskService.HandleVendorCallback)

	if servesAdmin {
		s.registerV1CompatRoutes(r)
	}

	return r, s
}

func normalizeServiceRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "gateway", "admin", "worker":
		return strings.ToLower(strings.TrimSpace(role))
	default:
		return "all"
	}
}

func fail(c *gin.Context, code int, msg string) {
	c.AbortWithStatusJSON(code, gin.H{"error": msg})
}
