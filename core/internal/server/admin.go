package server

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 平台管理 API（M1 内部验证阶段）：X-Admin-Token 门禁（常数时间比较）。
// M3 Console 落地后升级为正式 root RBAC；资金类操作的审计 = journal 本身（kind=grant 全留痕）。

// resolveAdmin：解析「带有效身份」的访问者（RBAC，0020）。只解析身份与角色，不做门槛判定
//
//	—— 门槛交给 adminRequired(min)，这样 min 参数对所有层级（support/admin/superadmin）都生效。
//	优先级：1) X-Admin-Token 命中 → root 破玻璃（视同 superadmin）；2) Bearer session 有效且用户在职 → 该用户身份与角色。
//
// 返回 (审计标签, 角色, userID, 是否有有效身份)。
func (s *Server) resolveAdmin(c *gin.Context) (label, role string, uid uint64, ok bool) {
	if len(s.adminToken) > 0 {
		got := c.GetHeader("X-Admin-Token")
		if subtle.ConstantTimeCompare([]byte(got), s.adminToken) == 1 {
			return "root-token", identity.PlatRoleSuperadmin, 0, true
		}
	}
	h := c.GetHeader("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		claims, err := identity.VerifySessionToken(s.secret, strings.TrimPrefix(h, "Bearer "), s.now())
		if err == nil {
			var u identity.User
			if e := s.db.WithContext(c.Request.Context()).
				Select("id, role, status").First(&u, claims.UserID).Error; e == nil &&
				u.Status == identity.StatusActive {
				r := identity.NormalizeRole(u.Role)
				// 审计标签只存 user#id(role)，不含 email（P2-4：审计日志禁 PII，红线 8）
				c.Set("claims", claims)
				return fmt.Sprintf("user#%d(%s)", u.ID, r), r, u.ID, true
			}
		}
	}
	return "", "", 0, false
}

// adminRequired：后台门禁，要求访问者角色 ≥ min。
//
//	无有效身份 → 401；有身份但权限不足 → 403。通过后把身份写进 context（审计/二次校验用）。
func (s *Server) adminRequired(min string) gin.HandlerFunc {
	return func(c *gin.Context) {
		label, role, uid, ok := s.resolveAdmin(c)
		if !ok {
			fail(c, http.StatusUnauthorized, "admin access required")
			return
		}
		if identity.RoleRank(role) < identity.RoleRank(min) {
			fail(c, http.StatusForbidden, "insufficient role")
			return
		}
		c.Set("actor_label", label)
		c.Set("actor_role", role)
		c.Set("actor_id", uid)
		c.Next()
	}
}

// requireSuperadmin：在 adminRequired 之后追加，限定仅 superadmin（角色管理等高危操作）。
func (s *Server) requireSuperadmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		role, _ := c.Get("actor_role")
		if r, _ := role.(string); identity.RoleRank(r) < identity.RoleRank(identity.PlatRoleSuperadmin) {
			fail(c, http.StatusForbidden, "superadmin role required")
			return
		}
		c.Next()
	}
}

type grantReq struct {
	OrgID          uint64 `json:"org_id" binding:"required"`
	Mode           string `json:"mode"`            // add | subtract | override；空=add（向后兼容）
	CreditCategory string `json:"credit_category"` // system | gift；仅 add 时区分 admin_grant vs admin_gift
	AmountUSD      string `json:"amount_usd" binding:"required"`
	Reason         string `json:"reason" binding:"required"`
	IdempotencyKey string `json:"idempotency_key" binding:"required"`
}

var errBadAdjustMode = errors.New("invalid adjust mode")

// adminGrantCredit：授信入账（红线 2：幂等键由调用方提供，UNIQUE 兜底）。
func (s *Server) adminGrantCredit(c *gin.Context) {
	var req grantReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "org_id, amount_usd, reason, idempotency_key required")
		return
	}
	amount, err := decimal.NewFromString(req.AmountUSD)
	if err != nil || amount.IsNegative() {
		fail(c, http.StatusBadRequest, "amount_usd must be a non-negative decimal string")
		return
	}
	mode := req.Mode
	if mode == "" {
		mode = "add" // 向后兼容：旧调用方不传 mode 即为授信
	}
	if (mode == "add" || mode == "subtract") && !amount.IsPositive() {
		fail(c, http.StatusBadRequest, "amount_usd must be positive for add/subtract")
		return
	}

	// 三档调账，全部走 ledger 事务（红线：余额永不直接 UPDATE；扣减由 Post 的可用余额守卫兜底）：
	//   add=授信(+) / subtract=扣减(-) / override=订正到目标值(delta=目标-当前，正补负扣)
	var applied, noop bool
	var balanceAfter decimal.Decimal
	adjust := func(tx *gorm.DB) error {
		acc, err := ledger.EnsureAccount(tx, req.OrgID, ledger.AccountUserCredit) // 主分片（shard 0），调账落点
		if err != nil {
			return err
		}
		var delta decimal.Decimal
		var kind, refType, orderNo string
		switch mode {
		case "add":
			refType = "admin_grant"
			if strings.EqualFold(strings.TrimSpace(req.CreditCategory), "gift") {
				refType = "admin_gift"
				orderNo = idgen.NewGiftOrderNo(s.now())
			} else {
				orderNo = idgen.NewSystemOrderNo(s.now())
			}
			delta, kind = amount, ledger.KindGrant
		case "subtract":
			delta, kind, refType = amount.Neg(), ledger.KindDebit, "admin_debit"
			orderNo = idgen.NewSystemOrderNo(s.now())
		case "override":
			total, lerr := ledger.LockOrgPosted(tx, req.OrgID, ledger.AccountUserCredit)
			if lerr != nil {
				return lerr
			}
			delta = amount.Sub(total)
			if delta.IsZero() {
				noop, balanceAfter = true, total
				return nil
			}
			if delta.IsNegative() {
				kind, refType = ledger.KindDebit, "admin_override"
			} else {
				kind, refType = ledger.KindGrant, "admin_override"
			}
			orderNo = idgen.NewSystemOrderNo(s.now())
		default:
			return errBadAdjustMode
		}
		_, applied, err = ledger.Post(tx, ledger.PostInput{
			IdempotencyKey: "admin_adjust:" + req.IdempotencyKey,
			AccountID:      acc.ID,
			Kind:           kind,
			Delta:          delta,
			RefType:        refType,
			RefID:          orderNo,
			Reason:         req.Reason,
		})
		if err != nil {
			return err
		}
		// 报告 org 全分片总额（未分片时 == 该账户余额，与旧 entry.BalanceAfter 一致）。
		posted, _, berr := ledger.OrgBalances(tx, req.OrgID, ledger.AccountUserCredit)
		if berr != nil {
			return berr
		}
		balanceAfter = posted
		return nil
	}
	err = s.db.WithContext(c.Request.Context()).Transaction(adjust)
	switch {
	case errors.Is(err, errBadAdjustMode):
		fail(c, http.StatusBadRequest, "mode must be add, subtract or override")
		return
	case errors.Is(err, ledger.ErrInsufficientBalance):
		fail(c, http.StatusConflict, "insufficient available balance for this adjustment")
		return
	case err != nil:
		fail(c, http.StatusInternalServerError, "adjustment failed")
		return
	}
	if !applied && !noop {
		s.writeAudit(c, "credit_"+mode, strconv.FormatUint(req.OrgID, 10), mode+" "+req.AmountUSD+" USD: "+req.Reason)
	}
	c.JSON(http.StatusOK, gin.H{
		"balance_after": balanceAfter, "already_applied": applied, "noop": noop,
	})
}

type channelReq struct {
	Name               string            `json:"name" binding:"required"`
	Provider           string            `json:"provider" binding:"required"`
	BaseURL            string            `json:"base_url"` // 缺省取厂商档案默认端点（providers.go）
	APIKey             string            `json:"api_key" binding:"required"`
	Models             []string          `json:"models" binding:"required"`
	Weight             int               `json:"weight"`
	Priority           int               `json:"priority"`             // 大者先用；重试降层
	MaxConcurrentTasks int               `json:"max_concurrent_tasks"` // 任务并发闸，默认 3
	ModelMapping       map[string]string `json:"model_mapping"`        // 对外名→上游名（可选）
	Proxy              string            `json:"proxy"`                // 渠道级出网代理（0019，可选）
	ParamOverride      string            `json:"param_override"`       // JSON 请求体深合并（0033，可选）
	HeaderOverride     string            `json:"header_override"`      // JSON 请求头覆盖（0033，可选）
	CredentialMode     string            `json:"credential_mode"`      // random|polling|weighted（0034，可选）
	Converter          string            `json:"converter"`            // 格式转换器（0036 advanced_custom，可选）
	UpstreamPath       string            `json:"upstream_path"`        // 自定义端点路径（0036，可选）
	ModelSyncEnabled   bool              `json:"model_sync_enabled"`   // opt-in 周期自动检测上游模型（0037）
	CategoryID         uint64            `json:"category_id"`          // 渠道分类 ID（0160，0=未分组）
	UpstreamCostRatio  *decimal.Decimal  `json:"upstream_cost_ratio"`  // 上游进货成本倍率（0160，默认 1）
	ThinkingToContent  bool              `json:"thinking_to_content"`  // 将 reasoning_content 折叠为 <think> 文本
	AppUserMode        *string           `json:"app_user_mode"`
}

// validateAdvancedFields：converter 枚举 + upstream_path 组合 + advanced_custom 的 SSRF base_url 校验。
// provider=advanced_custom 或 converter 非空视为 advanced，需过 SSRF。
func (s *Server) validateAdvancedFields(provider, converter, upstreamPath, baseURL string) error {
	if !relay.ValidConverter(converter) {
		return errBadRequest("converter must be none|openai_chat_to_anthropic_messages|openai_chat_to_gemini_generate_content|openai_chat_to_openai_responses|openai_chat_to_ollama_chat|openai_chat_to_wenxin_rpc|openai_chat_to_zhipu_v3|openai_chat_to_palm_message")
	}
	if converter == relay.ConverterToOllama && !relay.ValidOllamaTarget(provider, baseURL) {
		return errBadRequest("native Ollama chat requires an ollama or advanced_custom service root")
	}
	// upstream_path 仅 openai 系 adapter（converter 空/none）生效；配非 openai converter 会被静默丢弃
	// → fail-loud 拒绝（对抗 review）。
	if strings.TrimSpace(upstreamPath) != "" && converter != "" && converter != relay.ConverterNone {
		return errBadRequest("upstream_path only applies to the OpenAI-compatible converter (none)")
	}
	if provider == relay.ProviderAdvancedCustom || converter != "" {
		allowPrivate := s.getSetting("advanced_custom_allow_private") == "true"
		if err := relay.ValidateAdvancedUpstreamURL(baseURL, allowPrivate); err != nil {
			return errBadRequest(err.Error())
		}
	}
	return nil
}

// errBadRequest：轻量 400 错误载体（供 validateAdvancedFields 返回，handler 转 fail）。
type errBadRequest string

func (e errBadRequest) Error() string { return string(e) }

// validCredentialMode：空/合法返回规范值，非法返回空+false。
func validCredentialMode(m string) (string, bool) {
	switch m {
	case "":
		return relay.CredentialModeRandom, true
	case relay.CredentialModeRandom, relay.CredentialModePolling, relay.CredentialModeWeighted:
		return m, true
	}
	return "", false
}

// auditOverrideKeys：override 变更审计明细——只记 keys 列表，绝不记值（指令 §3.4）。
func auditOverrideKeys(kind, raw string) string {
	keys := relay.OverrideKeys(raw)
	if len(keys) == 0 {
		return kind + " cleared"
	}
	return kind + " keys: [" + strings.Join(keys, " ") + "]"
}

// marshalMapping：映射序列化为存储格式（空 map → 空串 = 不映射）。
func marshalMapping(m map[string]string) (string, bool) {
	if len(m) == 0 {
		return "", true
	}
	b, err := json.Marshal(m)
	if err != nil || relay.ValidateModelMapping(string(b)) != nil {
		return "", false
	}
	return string(b), true
}

// invalidateCache：admin 写后失效 relay 热读缓存（本地 + 跨实例 Redis 广播）。
// relay 缺失（keyring 未配的测试路径）时安全 no-op。WS-2 多实例一致性 + 单实例改配即时生效。
func (s *Server) invalidateCache(kind, key string) {
	if s.relay != nil {
		s.relay.InvalidateCache(kind, key)
	}
	if s.forwardResolver != nil && (kind == relay.KindForwardRule || kind == relay.KindAll) {
		s.forwardResolver.Invalidate()
	}
}

func (s *Server) adminCreateChannel(c *gin.Context) {
	if s.keyring == nil {
		fail(c, http.StatusServiceUnavailable, "LAIAI_DATA_KEYS not configured")
		return
	}
	var req channelReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "name, provider, api_key, models required")
		return
	}
	if req.BaseURL == "" {
		req.BaseURL = relay.DefaultBaseURLFor(req.Provider)
		if req.BaseURL == "" {
			fail(c, http.StatusBadRequest, "base_url required for provider "+req.Provider)
			return
		}
	}
	if !usableChannelKey(req.APIKey) {
		fail(c, http.StatusBadRequest, "api_key required")
		return
	}
	if relay.CloudKeyProvider(req.Provider) && (!relay.ValidCloudKeyTarget(req.Provider, req.BaseURL, req.Converter, req.UpstreamPath, req.HeaderOverride) ||
		relay.AppChatProvider(req.Provider) && !relay.ValidAppChatParameters(req.ParamOverride) ||
		req.Provider == relay.ProviderSparkWS && (strings.TrimSpace(req.Proxy) != "" || !relay.ValidAppChatParameters(req.ParamOverride)) ||
		!relay.ValidCloudCredential(req.Provider, strings.TrimSpace(req.APIKey)) || req.ModelSyncEnabled) {
		fail(c, http.StatusBadRequest, "invalid cloud API key channel configuration")
		return
	}
	key, ok := s.channelKeyEdit(c, &req.APIKey)
	if !ok {
		return
	}
	weight := req.Weight
	if weight <= 0 {
		weight = 1
	}
	maxTasks := req.MaxConcurrentTasks
	if maxTasks <= 0 {
		maxTasks = 3 // Seedance 公测档默认
	}
	mapping, ok := marshalMapping(req.ModelMapping)
	if !ok || req.Provider == relay.ProviderCozeChat && !relay.ValidCozeBinding(strings.Join(req.Models, ","), mapping) {
		fail(c, http.StatusBadRequest, "invalid model_mapping")
		return
	}
	if err := relay.ValidateParamOverride(req.ParamOverride); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := relay.ValidateHeaderOverride(req.HeaderOverride); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	credMode, ok := validCredentialMode(req.CredentialMode)
	if !ok {
		fail(c, http.StatusBadRequest, "credential_mode must be random|polling|weighted")
		return
	}
	if err := s.validateAdvancedFields(req.Provider, req.Converter, req.UpstreamPath, req.BaseURL); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	upstreamRatio := decimal.NewFromInt(1)
	if req.UpstreamCostRatio != nil {
		if !req.UpstreamCostRatio.IsPositive() {
			fail(c, http.StatusBadRequest, "upstream_cost_ratio must be positive")
			return
		}
		upstreamRatio = *req.UpstreamCostRatio
	}
	ch := &relay.Channel{
		Name: req.Name, Provider: req.Provider,
		BaseURL:       strings.TrimRight(req.BaseURL, "/"),
		CredentialEnc: key.CredentialEnc, Models: strings.Join(req.Models, ","),
		Weight: weight, Priority: req.Priority,
		MaxConcurrentTasks: maxTasks, StrictResponse: 1,
		ModelMapping: mapping, Proxy: strings.TrimSpace(req.Proxy),
		ParamOverride: strings.TrimSpace(req.ParamOverride), HeaderOverride: strings.TrimSpace(req.HeaderOverride),
		CredentialMode: credMode,
		Converter:      strings.TrimSpace(req.Converter), UpstreamPath: strings.TrimSpace(req.UpstreamPath),
		ModelSyncEnabled:  b2i8(req.ModelSyncEnabled),
		ThinkingToContent: b2i8(req.ThinkingToContent),
		Status:            1,
		CategoryID:        req.CategoryID,
		UpstreamCostRatio: upstreamRatio,
	}
	if relay.LegacyTextConverter(ch.Converter) && (!relay.ValidLegacyTextTarget(ch) ||
		!relay.ValidLegacyTextCredential(ch.Converter, strings.TrimSpace(req.APIKey))) {
		fail(c, http.StatusBadRequest, "invalid legacy text channel")
		return
	}
	if req.AppUserMode != nil {
		cfg, valid := ch.ConfigWithAppUserMode(*req.AppUserMode)
		if !valid {
			fail(c, http.StatusBadRequest, "invalid application user mode")
			return
		}
		ch.ConfigJSON = cfg
	}
	// 渠道行 + 首个 key 子表行同事务落库（0034 Multi-key）：channels.credential_enc 保留作
	// legacy mirror，子表行为选 key 的实际来源，与 0034 迁移回填的形态一致。
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if e := tx.Create(ch).Error; e != nil {
			return e
		}
		key.ChannelID = ch.ID
		if e := tx.Create(key).Error; e != nil {
			return e
		}
		return promoteChannelModelsToListedTx(tx, ch, req.Models)
	}); err != nil {
		fail(c, http.StatusInternalServerError, "channel create failed")
		return
	}
	detail := "created channel " + ch.Name + " (" + ch.Provider + ")"
	if ch.ParamOverride != "" {
		detail += "; " + auditOverrideKeys("param_override", ch.ParamOverride)
	}
	if ch.HeaderOverride != "" {
		detail += "; " + auditOverrideKeys("header_override", ch.HeaderOverride)
	}
	if ch.Converter != "" || ch.UpstreamPath != "" {
		detail += "; advanced converter=" + ch.Converter + " path=" + ch.UpstreamPath
	}
	s.writeAudit(c, "channel_create", strconv.FormatUint(ch.ID, 10), detail)
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusCreated, gin.H{"id": ch.ID, "name": ch.Name})
}

type updateChannelReq struct {
	BaseURL            *string            `json:"base_url"`
	APIKey             *string            `json:"api_key"` // 省略=不改凭证
	Models             []string           `json:"models"`
	Weight             *int               `json:"weight"`
	Priority           *int               `json:"priority"`
	StrictResponse     *bool              `json:"strict_response"`
	ThinkingToContent  *bool              `json:"thinking_to_content"`
	AppUserMode        *string            `json:"app_user_mode"`
	ModelMapping       *map[string]string `json:"model_mapping"`        // 指针区分"不改"与"清空"
	Proxy              *string            `json:"proxy"`                // 指针区分"不改"与"清空代理"
	ParamOverride      *string            `json:"param_override"`       // 指针区分"不改"与"清空"（0033）
	HeaderOverride     *string            `json:"header_override"`      // 同上
	CredentialMode     *string            `json:"credential_mode"`      // random|polling|weighted（0034）
	Converter          *string            `json:"converter"`            // 格式转换器（0036）
	UpstreamPath       *string            `json:"upstream_path"`        // 自定义端点路径（0036）
	ModelSyncEnabled   *bool              `json:"model_sync_enabled"`   // 周期自动检测上游模型（0037）
	MaxConcurrentTasks *int               `json:"max_concurrent_tasks"` // 任务并发总闸；0=未设（运行时兜底 3）
	CategoryID         *uint64            `json:"category_id"`          // 渠道分类 ID（0160）
	UpstreamCostRatio  *decimal.Decimal   `json:"upstream_cost_ratio"`  // 上游进货成本倍率（0160）
}

// adminUpdateChannel：PUT /api/admin/channels/:id —— 编辑渠道（部署冒烟暴露的高频缺口）。
// 只更新提供的字段；api_key 省略则保留原凭证。
func (s *Server) adminUpdateChannel(c *gin.Context) {
	if s.keyring == nil {
		fail(c, http.StatusServiceUnavailable, "LAIAI_DATA_KEYS not configured")
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid channel id")
		return
	}
	var req updateChannelReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	updates := map[string]any{}
	if req.BaseURL != nil {
		updates["base_url"] = strings.TrimRight(*req.BaseURL, "/")
	}
	var patch channelPatch
	var modelMids []string
	if req.Models != nil {
		patch.models, modelMids = s.resolveCanonicalChannelModels(c.Request.Context(), req.Models)
		updates["models"] = joinTrim(patch.models)
	}
	if req.Weight != nil {
		updates["weight"] = *req.Weight
	}
	if req.Priority != nil {
		updates["priority"] = *req.Priority
	}
	if req.StrictResponse != nil {
		updates["strict_response"] = b2i8(*req.StrictResponse)
	}
	if req.ThinkingToContent != nil {
		updates["thinking_to_content"] = b2i8(*req.ThinkingToContent)
	}
	if req.ModelMapping != nil {
		mapping, ok := marshalMapping(*req.ModelMapping)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid model_mapping")
			return
		}
		updates["model_mapping"] = mapping
		patch.mapping = *req.ModelMapping
	}
	if req.Proxy != nil {
		updates["proxy"] = strings.TrimSpace(*req.Proxy)
	}
	if req.ModelSyncEnabled != nil {
		updates["model_sync_enabled"] = b2i8(*req.ModelSyncEnabled)
	}
	if req.MaxConcurrentTasks != nil {
		if *req.MaxConcurrentTasks < 0 || *req.MaxConcurrentTasks > 10000 {
			fail(c, http.StatusBadRequest, "max_concurrent_tasks must be within 0..10000")
			return
		}
		updates["max_concurrent_tasks"] = *req.MaxConcurrentTasks
	}
	if req.CategoryID != nil {
		updates["category_id"] = *req.CategoryID
	}
	if req.UpstreamCostRatio != nil {
		if !req.UpstreamCostRatio.IsPositive() {
			fail(c, http.StatusBadRequest, "upstream_cost_ratio must be positive")
			return
		}
		updates["upstream_cost_ratio"] = *req.UpstreamCostRatio
	}
	// advanced_custom（0036）：converter/upstream_path 变更 + SSRF 复核。converter 或 base_url
	// 任一改动即按（现有 provider + 生效 converter + 生效 base_url）重跑校验，防改配置绕过 SSRF。
	changeTarget := req.Converter != nil || req.UpstreamPath != nil || req.BaseURL != nil
	if changeTarget || req.HeaderOverride != nil || req.ParamOverride != nil || req.APIKey != nil || req.ModelSyncEnabled != nil || req.Proxy != nil {
		var cur relay.Channel
		if e := s.db.Select("provider", "base_url", "converter", "upstream_path", "header_override").First(&cur, id).Error; e != nil {
			fail(c, http.StatusNotFound, "channel not found")
			return
		}
		effConverter := cur.Converter
		if req.Converter != nil {
			effConverter = strings.TrimSpace(*req.Converter)
			updates["converter"] = effConverter
		}
		effUpstreamPath := cur.UpstreamPath
		if req.UpstreamPath != nil {
			effUpstreamPath = strings.TrimSpace(*req.UpstreamPath)
			updates["upstream_path"] = effUpstreamPath
		}
		effBaseURL := cur.BaseURL
		if req.BaseURL != nil {
			effBaseURL = strings.TrimRight(*req.BaseURL, "/")
		}
		if relay.LegacyTextConverter(cur.Converter) || relay.LegacyTextConverter(effConverter) {
			// Never repurpose an existing key pool, even if the replacement
			// root or converter would pass its own creation checks.
			if effConverter != cur.Converter || effBaseURL != cur.BaseURL || effUpstreamPath != "" ||
				req.Proxy != nil && strings.TrimSpace(*req.Proxy) != "" ||
				req.HeaderOverride != nil && !relay.ValidAppChatParameters(*req.HeaderOverride) ||
				req.ParamOverride != nil && !relay.ValidAppChatParameters(*req.ParamOverride) ||
				req.APIKey != nil && usableChannelKey(*req.APIKey) && !relay.ValidLegacyTextCredential(effConverter, strings.TrimSpace(*req.APIKey)) ||
				req.ModelSyncEnabled != nil && *req.ModelSyncEnabled {
				fail(c, http.StatusBadRequest, "legacy text channels require a dedicated target")
				return
			}
		}
		if relay.CloudKeyProvider(cur.Provider) {
			headers := cur.HeaderOverride
			if req.HeaderOverride != nil {
				headers = *req.HeaderOverride
			}
			if !relay.ValidCloudKeyTarget(cur.Provider, effBaseURL, effConverter, effUpstreamPath, headers) ||
				relay.AppChatProvider(cur.Provider) && req.ParamOverride != nil && !relay.ValidAppChatParameters(*req.ParamOverride) ||
				cur.Provider == relay.ProviderSparkWS && (req.Proxy != nil && strings.TrimSpace(*req.Proxy) != "" || req.ParamOverride != nil && !relay.ValidAppChatParameters(*req.ParamOverride)) ||
				req.APIKey != nil && usableChannelKey(*req.APIKey) && !relay.ValidCloudCredential(cur.Provider, strings.TrimSpace(*req.APIKey)) ||
				req.ModelSyncEnabled != nil && *req.ModelSyncEnabled {
				fail(c, http.StatusBadRequest, "invalid cloud API key channel configuration")
				return
			}
		}
		if changeTarget {
			if err := s.validateAdvancedFields(cur.Provider, effConverter, effUpstreamPath, effBaseURL); err != nil {
				fail(c, http.StatusBadRequest, err.Error())
				return
			}
		}
	}
	auditDetail := "channel config updated"
	if req.ParamOverride != nil {
		if err := relay.ValidateParamOverride(*req.ParamOverride); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
		updates["param_override"] = strings.TrimSpace(*req.ParamOverride)
		auditDetail += "; " + auditOverrideKeys("param_override", *req.ParamOverride)
	}
	if req.HeaderOverride != nil {
		if err := relay.ValidateHeaderOverride(*req.HeaderOverride); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
		updates["header_override"] = strings.TrimSpace(*req.HeaderOverride)
		auditDetail += "; " + auditOverrideKeys("header_override", *req.HeaderOverride)
	}
	if req.CredentialMode != nil {
		cm, ok := validCredentialMode(*req.CredentialMode)
		if !ok {
			fail(c, http.StatusBadRequest, "credential_mode must be random|polling|weighted")
			return
		}
		updates["credential_mode"] = cm
	}
	key, ok := s.channelKeyEdit(c, req.APIKey)
	if !ok {
		return
	}
	if key != nil {
		updates["credential_enc"] = key.CredentialEnc
	}
	if len(updates) == 0 && req.AppUserMode == nil {
		fail(c, http.StatusBadRequest, "nothing to update")
		return
	}
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var ch relay.Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND owner_org_id=0", id).Take(&ch).Error; err != nil {
			return err
		}
		if req.AppUserMode != nil {
			cfg, valid := ch.ConfigWithAppUserMode(*req.AppUserMode)
			if !valid {
				return errChannelConfig
			}
			updates["config_json"] = cfg
		}
		if ch.Provider == relay.ProviderCozeChat && (req.Models != nil || req.ModelMapping != nil) {
			models, mapping := ch.Models, ch.ModelMapping
			if next, ok := updates["models"].(string); ok {
				models = next
			}
			if next, ok := updates["model_mapping"].(string); ok {
				mapping = next
			}
			if !relay.ValidCozeBinding(models, mapping) {
				return errChannelConfig
			}
		}
		if key != nil {
			if err := syncSingleChannelKey(tx, &ch, key); err != nil {
				return err
			}
		}
		if err := tx.Model(&ch).Where("owner_org_id=0").Updates(updates).Error; err != nil {
			return err
		}
		if patch.models != nil {
			if err := updateV1ChannelMeta(tx, id, func(meta *v1ChannelMeta) { meta.ModelMids = modelMids }); err != nil {
				return err
			}
		}
		return s.patchChannelRelations(tx, &ch, patch)
	})
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		fail(c, http.StatusNotFound, "channel not found")
		return
	case errors.Is(err, relay.ErrCredentialUnavailable):
		fail(c, http.StatusConflict, "use credential rotation")
		return
	case errors.Is(err, errChannelKeyScope):
		fail(c, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, errChannelConfig):
		fail(c, http.StatusBadRequest, "invalid channel binding")
		return
	case err != nil:
		fail(c, http.StatusInternalServerError, "channel update failed")
		return
	}
	if patch.models != nil {
		s.invalidateSettingsCache()
	}
	s.writeAudit(c, "channel_update", strconv.FormatUint(id, 10), auditDetail)
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusOK, gin.H{"updated": id})
}

func (s *Server) adminListChannels(c *gin.Context) {
	rdb := s.db.WithContext(c.Request.Context())
	var channels []relay.Channel
	if err := rdb.Order("id").Find(&channels).Error; err != nil {
		fail(c, http.StatusInternalServerError, "list failed")
		return
	}
	// 累计调用数 + 质量（14 天窗口，与 overview 同口径）
	since := s.now().UTC().AddDate(0, 0, -13).Format("2006-01-02")
	calls := s.channelCallCounts(rdb, since)
	quality := s.channelQualityStats(rdb, since)
	// 每渠道启用 key 数（0034 Multi-key）：一次聚合查询，避免 N+1。
	keyCounts := map[uint64]int{}
	var kcRows []struct {
		ChannelID uint64
		N         int
	}
	rdb.Model(&relay.ChannelCredential{}).
		Select("channel_id, count(*) as n").
		Where("status = ?", relay.CredentialActive).Group("channel_id").Scan(&kcRows)
	for _, r := range kcRows {
		keyCounts[r.ChannelID] = r.N
	}
	out := make([]gin.H, 0, len(channels))
	for _, ch := range channels {
		modelCount := 0
		if ch.Models != "" {
			modelCount = len(strings.Split(ch.Models, ","))
		}
		total := calls[ch.ID]
		q := quality[ch.ID]
		successRate := 1.0 // 无调用视作健康（不误报红）
		if total > 0 {
			successRate = float64(q.Succeeded) / float64(total)
		}
		out = append(out, gin.H{ // 凭证永不回显，连密文都不给
			"id": ch.ID, "name": ch.Name, "provider": ch.Provider,
			"base_url": ch.BaseURL, "models": ch.Models, "model_count": modelCount,
			"weight": ch.Weight, "priority": ch.Priority,
			"max_concurrent_tasks": ch.MaxConcurrentTasks,
			"strict_response":      ch.EnforcesStrictResponse(),
			"thinking_to_content":  ch.ThinkingToContent == 1,
			"model_mapping":        ch.ModelMapping, "calls": total, "status": ch.Status,
			"success_rate": successRate, "avg_latency_ms": q.AvgDuration, "errors": q.Errors,
			"proxy": ch.Proxy,
			// override 配置回显给编辑表单（值本身非凭证——凭证只经 {{credential}} 占位符注入）
			"param_override": ch.ParamOverride, "header_override": ch.HeaderOverride,
			"credential_mode": ch.CredentialMode, "key_count": keyCounts[ch.ID],
			"converter": ch.Converter, "upstream_path": ch.UpstreamPath,
			// 模型同步（0037）：徽标显示新检测到的可上货模型 + 忽略清单 + 开关
			"model_sync_enabled": ch.ModelSyncEnabled == 1, "detected_models": ch.DetectedModels,
			"ignored_models": ch.IgnoredModels, "last_sync_at": ch.LastSyncAt,
			// 禁用建议（0047 B-2）：硬故障时给运营的手动禁用建议（不自动禁）
			"suggest_disable_reason": ch.SuggestDisableReason, "suggest_disabled_at": ch.SuggestDisabledAt,
			"category_id": ch.CategoryID, "upstream_cost_ratio": ch.UpstreamCostRatio,
		})
		if relay.AppChatProvider(ch.Provider) {
			out[len(out)-1]["app_user_mode"] = ch.AppUserMode()
		}
	}
	c.JSON(http.StatusOK, gin.H{"channels": out})
}

// adminDisableChannel：禁用而非删除（调度池即时剔除；审计留痕）。
func (s *Server) adminDisableChannel(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid channel id")
		return
	}
	res := s.db.Model(&relay.Channel{}).Where("id = ? AND owner_org_id = 0", id).Update("status", 0)
	if res.Error != nil || res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "channel not found")
		return
	}
	s.writeAudit(c, "channel_disable", strconv.FormatUint(id, 10), "channel disabled")
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusOK, gin.H{"disabled": id})
}

// adminEnableChannel：手动重新启用渠道（手动禁用 status=0 / 自动禁用 status=2 → 1，回到调度池）。
// 用户要求：被禁用渠道需有「重新开启恢复」功能。
func (s *Server) adminEnableChannel(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid channel id")
		return
	}
	// 拒绝重启用一个无 active key 的渠道（对抗 review）：否则选 key 会回退 legacy credential_enc
	// 镜像，把运营已禁用的 key 复活。存在子表行但全禁用时先启用某把 key。
	var total, active int64
	s.db.Model(&relay.ChannelCredential{}).Where("channel_id = ?", id).Count(&total)
	if total > 0 {
		s.db.Model(&relay.ChannelCredential{}).Where("channel_id = ? AND status = ?", id, relay.CredentialActive).Count(&active)
		if active == 0 {
			fail(c, http.StatusBadRequest, "channel has no active key — enable a key first")
			return
		}
	}
	res := s.db.Model(&relay.Channel{}).Where("id = ? AND owner_org_id = 0", id).Update("status", 1)
	if res.Error != nil || res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "channel not found")
		return
	}
	var ch relay.Channel
	if qerr := s.db.Select("id, owner_org_id, status, models").First(&ch, id).Error; qerr == nil {
		_ = promoteChannelModelsToListedTx(s.db, &ch, splitCSVUnique(ch.Models))
	}
	s.writeAudit(c, "channel_enable", strconv.FormatUint(id, 10), "channel re-enabled")
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusOK, gin.H{"enabled": id})
}

// adminDeleteChannel：真正删除渠道行（用户要求「删除」按钮）。安全：invocations.channel_id 无外键
// 约束（0005），历史调用记录仅留悬空数字 id（analytics 过滤 channel_id>0，不 JOIN）；在途请求已把
// *Channel 取进内存（pickFromSnapshot），删除 + 失效缓存只影响下一份快照。
func (s *Server) adminDeleteChannel(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid channel id")
		return
	}
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := relay.EraseCredentialLeases(tx, relay.CredentialTarget{ChannelID: id}); err != nil {
			return err
		}
		if err := tx.Where("channel_id = ?", id).Delete(&relay.ChannelCredential{}).Error; err != nil {
			return err
		}
		if err := tx.Where("channel_id = ?", id).Delete(&ChannelSubTargetRow{}).Error; err != nil && !isMissingSchemaErr(err) {
			return err
		}
		res := tx.Where("id = ? AND owner_org_id = 0", id).Delete(&relay.Channel{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if errors.Is(err, relay.ErrCredentialReferenced) {
		fail(c, http.StatusConflict, "detach references to the managed configuration first")
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "channel not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "delete failed")
		return
	}
	s.writeAudit(c, "channel_delete", strconv.FormatUint(id, 10), "channel deleted")
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

// The original admin form replaces a complete price sheet, including
// omitted rates. Only the v1 model editor and imports submit partial rates.
type priceReq struct {
	Model                string `json:"model" binding:"required"`
	InputUSDPer1M        string `json:"input_usd_per_1m" binding:"required"`
	OutputUSDPer1M       string `json:"output_usd_per_1m" binding:"required"`
	ImageUSD             string `json:"image_usd"`                  // 每张图 USD；图像模型必填，其他模型省略
	CachedInputUSDPer1M  string `json:"cached_input_usd_per_1m"`    // 缓存命中输入价（0010，省略=按 input 全价）
	PerCallUSD           string `json:"per_call_usd"`               // 按次固定价（0027，gap P2-F）
	TTSPer1KChars        string `json:"tts_usd_per_1k_chars"`       // TTS 每千字符 USD（0027）
	TranscriptionPerCall string `json:"transcription_usd_per_call"` // 转录每次固定价 USD（0027）
	AudioInputUSDPer1M   string `json:"audio_input_usd_per_1m"`     // Realtime 音频输入价（0039）
	AudioOutputUSDPer1M  string `json:"audio_output_usd_per_1m"`    // Realtime 音频输出价（0039）
}

// Some deployments require non-null token rates on INSERT. On conflict,
// update only the supplied rates, even when the caller supplied zero.
func upsertPriceColumns(tx *gorm.DB, p *relay.ModelPrice, columns []string) error {
	conflict := clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, DoNothing: len(columns) == 0}
	if len(columns) > 0 {
		conflict.DoUpdates = clause.AssignmentColumns(columns)
	}
	return tx.Clauses(conflict).Create(p).Error
}

// adminUpsertPrice：模型定价 upsert（uk_model_prices_model 兜底）。
func (s *Server) adminUpsertPrice(c *gin.Context) {
	var req priceReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "model, input_usd_per_1m, output_usd_per_1m required")
		return
	}
	in, err1 := decimal.NewFromString(req.InputUSDPer1M)
	out, err2 := decimal.NewFromString(req.OutputUSDPer1M)
	if err1 != nil || err2 != nil || in.IsNegative() || out.IsNegative() {
		fail(c, http.StatusBadRequest, "prices must be non-negative decimal strings")
		return
	}
	p := &relay.ModelPrice{Model: req.Model, InputUSDPer1M: in, OutputUSDPer1M: out}
	columns := []string{"input_usd_per_1m", "output_usd_per_1m"}
	for _, rate := range []struct {
		column string
		raw    string
		dst    *decimal.Decimal
	}{
		{"image_usd", req.ImageUSD, &p.ImageUSD},
		{"cached_input_usd_per_1m", req.CachedInputUSDPer1M, &p.CachedInputUSDPer1M},
		{"per_call_usd", req.PerCallUSD, &p.PerCallUSD},
		{"tts_usd_per_1k_chars", req.TTSPer1KChars, &p.TTSPer1KChars},
		{"transcription_usd_per_call", req.TranscriptionPerCall, &p.TranscriptionPerCall},
		{"audio_input_usd_per_1m", req.AudioInputUSDPer1M, &p.AudioInputUSDPer1M},
		{"audio_output_usd_per_1m", req.AudioOutputUSDPer1M, &p.AudioOutputUSDPer1M},
	} {
		if rate.raw != "" {
			v, err := decimal.NewFromString(rate.raw)
			if err != nil || v.IsNegative() {
				fail(c, http.StatusBadRequest, rate.column+" must be a non-negative decimal string")
				return
			}
			*rate.dst = v
		}
		columns = append(columns, rate.column)
	}
	err := upsertPriceColumns(s.db.WithContext(c.Request.Context()), p, columns)
	if err != nil {
		fail(c, http.StatusInternalServerError, "price upsert failed")
		return
	}
	s.writeAudit(c, "price_upsert", p.Model, "set price in="+req.InputUSDPer1M+" out="+req.OutputUSDPer1M+" /1M USD")
	s.invalidateCache(relay.KindPrice, p.Model)
	c.JSON(http.StatusOK, gin.H{"model": p.Model})
}

// adminListProviders：厂商注册表（Console 下拉数据源）。
func (s *Server) adminListProviders(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"providers": relay.ListProviders()})
}

func (s *Server) adminListPrices(c *gin.Context) {
	var prices []relay.ModelPrice
	if err := s.db.Order("model").Find(&prices).Error; err != nil {
		fail(c, http.StatusInternalServerError, "list failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"prices": prices})
}

// adminTestChannel：POST /api/admin/channels/:id/test {model?}
// 真实最小请求探活（不计费不记录不触发禁用）。model 缺省取渠道模型列表第一个。
func (s *Server) adminTestChannel(c *gin.Context) {
	if s.relay == nil {
		fail(c, http.StatusServiceUnavailable, "relay not configured")
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid channel id")
		return
	}
	ch := &relay.Channel{}
	if err := s.db.Where("owner_org_id = 0").First(ch, id).Error; err != nil {
		fail(c, http.StatusNotFound, "channel not found")
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	_ = c.ShouldBindJSON(&req) // body 可空
	model := req.Model
	if model == "" {
		model = strings.TrimSpace(strings.Split(ch.Models, ",")[0])
	}
	if model == "" {
		fail(c, http.StatusBadRequest, "channel has no models configured")
		return
	}
	c.JSON(http.StatusOK, s.relay.TestChannel(c.Request.Context(), ch, model))
}

// adminListOrgs：GET /api/admin/orgs —— 组织清单 + 余额/冻结/成员数（运营视图）。
// 只读聚合，不回显任何 PII 之外字段（email 是运营定位用户的必需最小集）。
func (s *Server) adminListOrgs(c *gin.Context) {
	var rows []struct {
		ID            uint64          `json:"id"`
		Name          string          `json:"name"`
		Kind          int8            `json:"kind"`
		Status        int8            `json:"status"`
		Group         string          `json:"group"`
		OwnerEmail    string          `json:"owner_email"`
		Members       int64           `json:"members"`
		PostedBalance decimal.Decimal `json:"balance"`
		HeldAmount    decimal.Decimal `json:"held"`
		Calls         int64           `json:"calls"`       // 生涯调用数
		Spend         decimal.Decimal `json:"spend"`       // 生涯消耗
		LastActive    string          `json:"last_active"` // 最近一次调用时间（空=从未调用）
		// Entitlements（P0-2 功能调配）：无配置行 → COALESCE 回平台默认（全开/不限）。
		FeatureImages bool `json:"feature_images"`
		FeatureVideo  bool `json:"feature_video"`
		MaxMembers      int    `json:"max_members"`
		MaxAPIKeys      int    `json:"max_api_keys"`
		ShardCount      int    `json:"shard_count"` // 规模化：余额账户物理分片数（无配置=1）
		AllowJoin       int8   `json:"allow_join"`
		JoinPublic      int8   `json:"join_public"`
		JoinCode        string `json:"join_code"`
		JoinDefaultRole string `json:"join_default_role"`
	}
	// 活跃度子查询独立聚合（每 org 一行），避免与 members 子查询交叉相乘。
	// 余额/冻结用相关子查询 SUM 跨所有分片（分片 org 的 ledger_accounts 有多行；JOIN 会扇出→行重复/漏算）。
	err := s.db.Raw(`
		SELECT o.id, o.name, o.kind, o.status, o.group_name AS "group",
		       COALESCE((SELECT u.email FROM org_members om
		           JOIN users u ON u.id = om.user_id
		           WHERE om.org_id = o.id AND om.role IN ('superadmin', 'owner')
		           ORDER BY om.id LIMIT 1), '') AS owner_email,
		       (SELECT COUNT(*) FROM org_members m WHERE m.org_id = o.id) AS members,
		       (SELECT COALESCE(SUM(la.posted_balance), 0) FROM ledger_accounts la
		           WHERE la.org_id = o.id AND la.type = 'user_credit') AS posted_balance,
		       (SELECT COALESCE(SUM(la.held_amount), 0) FROM ledger_accounts la
		           WHERE la.org_id = o.id AND la.type = 'user_credit') AS held_amount,
		       COALESCE(iv.calls, 0) AS calls,
		       COALESCE(iv.spend, 0) AS spend,
		       COALESCE(CAST(iv.last_active AS TEXT), '') AS last_active,
		       o.feature_images AS feature_images,
		       o.feature_video AS feature_video,
		       o.max_members AS max_members,
		       o.max_api_keys AS max_api_keys,
		       o.credit_shards AS shard_count,
		       o.allow_join AS allow_join,
		       o.join_public AS join_public,
		       COALESCE(o.join_code, '') AS join_code,
		       COALESCE(NULLIF(o.join_default_role, ''), 'user') AS join_default_role
		FROM organizations o
		LEFT JOIN (
		    SELECT org_id, COUNT(*) AS calls,
		           COALESCE(SUM(cost_usd), 0) AS spend, MAX(created_at) AS last_active
		    FROM logs GROUP BY org_id
		) iv ON iv.org_id = o.id
		ORDER BY o.id`).Scan(&rows).Error
	if err != nil {
		fail(c, http.StatusInternalServerError, "query failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"orgs": rows})
}

// channelCallCounts：各渠道窗口内累计调用数（channel_id → count）。
func (s *Server) channelCallCounts(rdb *gorm.DB, since string) map[uint64]int64 {
	type row struct {
		ChannelID uint64
		Calls     int64
	}
	var rows []row
	rdb.Model(&invocation.Invocation{}).
		Select("channel_id, COUNT(*) AS calls").
		Where("created_at >= ? AND channel_id > 0", since).
		Group("channel_id").Scan(&rows)
	out := make(map[uint64]int64, len(rows))
	for _, r := range rows {
		out[r.ChannelID] = r.Calls
	}
	return out
}

// chQuality：渠道窗口质量（成功数 / 平均时延 / 错误数）。
type chQuality struct {
	Succeeded   int64
	AvgDuration float64
	Errors      int64
}

// channelQualityStats：各渠道窗口内质量聚合（channel_id → chQuality）。
// 与 channelCallCounts 同 since 口径，便于用 calls 当分母算成功率。
func (s *Server) channelQualityStats(rdb *gorm.DB, since string) map[uint64]chQuality {
	type row struct {
		ChannelID   uint64
		Succeeded   int64
		AvgDuration float64
		Errors      int64
	}
	var rows []row
	rdb.Model(&invocation.Invocation{}).
		Select("channel_id, "+
			"SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END) AS succeeded, "+
			"COALESCE(AVG(duration_ms), 0) AS avg_duration, "+
			"SUM(CASE WHEN status <> 'success' THEN 1 ELSE 0 END) AS errors").
		Where("created_at >= ? AND channel_id > 0", since).
		Group("channel_id").Scan(&rows)
	out := make(map[uint64]chQuality, len(rows))
	for _, r := range rows {
		out[r.ChannelID] = chQuality{Succeeded: r.Succeeded, AvgDuration: r.AvgDuration, Errors: r.Errors}
	}
	return out
}

// adminOverview：GET /api/admin/overview —— 平台级运营概览（admin 仪表盘）。
// 渠道健康分布 + 调用量/成功率 + 总收入 + 模型 top + 各渠道调用。窗口 14 天。
func (s *Server) adminOverview(c *gin.Context) {
	rdb := s.db.WithContext(c.Request.Context())
	const windowDays = 14
	now := s.now().UTC() // 与 created_at 的 UTC 存储口径一致（DSN loc=UTC），与 analytics.go/渠道健康同窗，避免跨时区日界偏移
	since := now.AddDate(0, 0, -windowDays+1).Format("2006-01-02")
	today := now.Format("2006-01-02")

	// 渠道健康分布（status: 1=active, 0=disabled, 2=auto-disabled）
	type chCount struct {
		Status int8
		N      int64
	}
	var chCounts []chCount
	rdb.Model(&relay.Channel{}).Select("status, COUNT(*) AS n").Group("status").Scan(&chCounts)
	var total, active, disabled, autoDisabled int64
	for _, cc := range chCounts {
		total += cc.N
		switch cc.Status {
		case 1:
			active = cc.N
		case 2:
			autoDisabled = cc.N
		default:
			disabled = cc.N
		}
	}

	var callsToday, callsWindow, succeeded int64
	rdb.Model(&invocation.Invocation{}).Where("created_at >= ?", today).Count(&callsToday)
	rdb.Model(&invocation.Invocation{}).Where("created_at >= ?", since).Count(&callsWindow)
	rdb.Model(&invocation.Invocation{}).Where("created_at >= ? AND status = ?", since, "success").Count(&succeeded)

	var revenue decimal.Decimal
	rdb.Model(&invocation.Invocation{}).Where("created_at >= ?", since).
		Select("COALESCE(SUM(cost_usd), 0)").Scan(&revenue)

	type modelStat struct {
		Model string          `json:"model"`
		Calls int64           `json:"calls"`
		Cost  decimal.Decimal `json:"cost"`
	}
	var topModels []modelStat
	rdb.Model(&invocation.Invocation{}).
		Select("model, COUNT(*) AS calls, COALESCE(SUM(cost_usd), 0) AS cost").
		Where("created_at >= ?", since).
		Group("model").Order("calls DESC").Limit(8).Scan(&topModels)
	if topModels == nil {
		topModels = []modelStat{}
	}

	// 各渠道调用（含禁用渠道，运营要看历史活跃度）
	calls := s.channelCallCounts(rdb, since)
	var channels []relay.Channel
	rdb.Order("status DESC, id").Find(&channels)
	type chHealth struct {
		ID     uint64 `json:"id"`
		Name   string `json:"name"`
		Status int8   `json:"status"`
		Calls  int64  `json:"calls"`
	}
	health := make([]chHealth, 0, len(channels))
	for _, ch := range channels {
		health = append(health, chHealth{ch.ID, ch.Name, ch.Status, calls[ch.ID]})
	}

	successRate := 1.0
	if callsWindow > 0 {
		successRate = float64(succeeded) / float64(callsWindow)
	}
	c.JSON(http.StatusOK, gin.H{
		"window_days":    windowDays,
		"channels":       gin.H{"total": total, "active": active, "disabled": disabled, "auto_disabled": autoDisabled},
		"calls_today":    callsToday,
		"calls_window":   callsWindow,
		"success_rate":   successRate,
		"revenue_window": revenue,
		"top_models":     topModels,
		"channel_health": health,
	})
}

// adminListInvocations：GET /api/admin/invocations —— 全局调用日志（不受 org 隔离）。
// 筛选：status / model / channel_id / org_id / since / until（YYYY-MM-DD）。分页。
// admin 视图回显平台内部字段（org/channel/provider/上游 id），普通 /api/usage 仍隐藏这些。
func (s *Server) adminListInvocations(c *gin.Context) {
	if s.dispatchInvocationQueryV1(c, true) {
		return
	}
	rdb := s.db.WithContext(c.Request.Context())
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	q := rdb.Model(&invocation.Invocation{})
	if v := c.Query("status"); v != "" {
		q = q.Where("status = ?", v)
	}
	if v := c.Query("model"); v != "" {
		q = q.Where("model = ?", v)
	}
	if v := c.Query("channel_id"); v != "" {
		if id, err := strconv.ParseUint(v, 10, 64); err == nil {
			q = q.Where("channel_id = ?", id)
		}
	}
	if v := c.Query("org_id"); v != "" {
		if id, err := strconv.ParseUint(v, 10, 64); err == nil {
			q = q.Where("org_id = ?", id)
		}
	}
	if v := c.Query("since"); v != "" {
		q = q.Where("created_at >= ?", v)
	}
	if v := c.Query("until"); v != "" {
		// until 当天全部毫秒都要含进来：created_at 是 DATETIME(3)，旧 `< v+" 23:59:59"` 会漏掉
		// 23:59:59.001–.999 的毫秒级记录。改用「次日 00:00 严格上界」与 since 左闭对称；解析失败则忽略该过滤。
		if d, err := time.Parse("2006-01-02", v); err == nil {
			q = q.Where("created_at < ?", d.AddDate(0, 0, 1).Format("2006-01-02"))
		}
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		fail(c, http.StatusInternalServerError, "invocation query failed")
		return
	}
	var rows []invocation.Invocation
	if err := q.Order("id DESC").Limit(pageSize).Offset((page - 1) * pageSize).Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "invocation query failed")
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		// 超管视图：回显全部落库元数据字段（含 user_id / api_key_id）。
		// 普通 /api/usage 仍按 json tag 隐藏平台内部字段。
		// 注（P1-4）：本表是**元数据-only** 存储，不落 request/response payload——
		// 故不回显 payload_object_key（当前恒为空、指向不存在的对象，回显即"超承诺"）。
		out = append(out, gin.H{
			"id": r.ID, "created_at": r.CreatedAt, "request_id": r.RequestID,
			"org_id": r.OrgID, "user_id": r.UserID, "api_key_id": r.APIKeyID, "model": r.Model,
			"channel_id": r.ChannelID, "provider": r.Provider,
			"status": r.Status, "status_code": r.StatusCode, "is_stream": r.IsStream,
			"attempts": r.Attempts, "prompt_tokens": r.PromptTokens, "completion_tokens": r.CompletionTokens,
			"cost_usd": r.CostUSD, "usage_source": r.UsageSource,
			"frt_ms": r.FRTMs, "duration_ms": r.DurationMs,
			"upstream_request_id": r.UpstreamRequestID, "error_brief": r.ErrorBrief,
		})
	}
	c.JSON(http.StatusOK, gin.H{"total": total, "page": page, "page_size": pageSize, "items": out})
}

// adminCheckKey：POST /api/admin/diagnostics/check {provider, api_key, base_url?}
// Diagnostics admin 丰富指纹（§4.8 v1.1，批次 8）——运维检测上游渠道质量：端点真实 IP/PTR、
// 全套签名响应头、key 平台指纹、官方验真（启发式）、中转判断+手数。
// 红线 7：被测 key 只在内存用于本次探测，绝不落库/日志/回显（handler 不 log 请求体）。
// 门控 adminRequired（可信运营者）→ 上一轮对抗 review 的"公网侦察 oracle"顾虑对本档不成立，
// 故拨号守卫随运营 allow-private 开关（operator 合法内网上游可探，与 adminProbeChannel 同口径）。
func (s *Server) adminCheckKey(c *gin.Context) {
	if s.relay == nil {
		fail(c, http.StatusServiceUnavailable, "relay not configured")
		return
	}
	var req struct {
		Provider string `json:"provider"`
		APIKey   string `json:"api_key"`
		BaseURL  string `json:"base_url"`
	}
	if err := c.ShouldBindJSON(&req); err != nil { // 绑定失败不 log 请求体（含 key）
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Provider = strings.TrimSpace(req.Provider)
	req.APIKey = strings.TrimSpace(req.APIKey)
	req.BaseURL = strings.TrimSpace(req.BaseURL)
	if req.Provider == "" || !usableChannelKey(req.APIKey) {
		fail(c, http.StatusBadRequest, "provider and api_key are required")
		return
	}
	// custom base_url：字面 metadata IP 恒拦（IMDS 反射 oracle）；advanced 内网放行随运营开关。
	if req.BaseURL != "" && relay.IsMetadataURL(req.BaseURL) {
		fail(c, http.StatusBadRequest, "base_url host blocked: cloud metadata endpoint")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	res := s.relay.CheckKeyDetailed(ctx, req.APIKey, req.BaseURL, req.Provider, s.relay.AdvancedAllowPrivate())
	// req.APIKey 此后不再被引用；不落库/日志/回显（DetailedDiagResult 无 key 字段）。
	c.JSON(http.StatusOK, res)
}

// adminProbeChannel：POST /api/admin/channels/probe {api_key, base_url}
// 上货前自检：试出正确 base_url 格式 + 拉可调模型列表。不落库不计费。
func (s *Server) adminProbeChannel(c *gin.Context) {
	if s.relay == nil {
		fail(c, http.StatusServiceUnavailable, "relay not configured")
		return
	}
	var req struct {
		APIKey   string `json:"api_key" binding:"required"`
		BaseURL  string `json:"base_url" binding:"required"`
		Provider string `json:"provider"` // 可选；决定 /models 鉴权与解析口径（P2-10），空=openai 兼容
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "api_key and base_url required")
		return
	}
	req.APIKey = strings.TrimSpace(req.APIKey)
	if !usableChannelKey(req.APIKey) {
		fail(c, http.StatusBadRequest, "api_key required")
		return
	}
	if !relay.SupportsModelProbe(req.Provider) {
		fail(c, http.StatusBadRequest, "provider does not support model discovery")
		return
	}
	// SSRF（对抗 review）：probe 曾用裸客户端可打内网/metadata 并回显响应。
	//   - advanced_custom：配置期校验 + 拨号守卫（与 create/update 同策略）。
	//   - 任何 provider：字面 metadata IP 恒拦（IMDS 反射 oracle，永不合法探测目标）。
	guarded := req.Provider == relay.ProviderAdvancedCustom
	if guarded {
		if err := relay.ValidateAdvancedUpstreamURL(req.BaseURL, s.relay.AdvancedAllowPrivate()); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
	} else if relay.IsMetadataURL(req.BaseURL) {
		fail(c, http.StatusBadRequest, "base_url host blocked: cloud metadata endpoint")
		return
	}
	c.JSON(http.StatusOK, s.relay.ProbeChannel(c.Request.Context(), req.APIKey, req.BaseURL, req.Provider, guarded))
}

// —— 分组倍率（0011，差异化定价） ——

type GroupRatio struct {
	Name  string          `gorm:"primaryKey;column:name" json:"name"`
	Ratio decimal.Decimal `gorm:"column:ratio" json:"ratio"`
}

func (GroupRatio) TableName() string { return "group_ratios" }

// adminListGroupRatios：GET /api/admin/group-ratios
func (s *Server) adminListGroupRatios(c *gin.Context) {
	var rows []GroupRatio
	if err := s.db.Order("name").Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "list failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"groups": rows})
}

// adminUpsertGroupRatio：POST /api/admin/group-ratios {name, ratio}
func (s *Server) adminUpsertGroupRatio(c *gin.Context) {
	var req struct {
		Name  string `json:"name" binding:"required"`
		Ratio string `json:"ratio" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "name and ratio required")
		return
	}
	ratio, err := decimal.NewFromString(req.Ratio)
	if err != nil || ratio.IsNegative() {
		fail(c, http.StatusBadRequest, "ratio must be a non-negative decimal string")
		return
	}
	g := &GroupRatio{Name: req.Name, Ratio: ratio}
	if err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.AssignmentColumns([]string{"ratio"}),
	}).Create(g).Error; err != nil {
		fail(c, http.StatusInternalServerError, "upsert failed")
		return
	}
	s.writeAudit(c, "group_ratio_set", g.Name, "ratio = "+req.Ratio)
	s.invalidateCache(relay.KindRatio, "")
	s.invalidateCache(relay.KindChannel, "")
	s.invalidateCache(relay.KindAPIKey, "")
	c.JSON(http.StatusOK, gin.H{"name": g.Name})
}

// adminDeleteGroupRatio：DELETE /api/admin/group-ratios/:name（default 不可删）
func (s *Server) adminDeleteGroupRatio(c *gin.Context) {
	name := c.Param("name")
	if name == "default" {
		fail(c, http.StatusBadRequest, "the default group cannot be deleted")
		return
	}
	if err := s.db.Where("name = ?", name).Delete(&GroupRatio{}).Error; err != nil {
		fail(c, http.StatusInternalServerError, "delete failed")
		return
	}
	s.writeAudit(c, "group_ratio_delete", name, "group ratio deleted")
	s.invalidateCache(relay.KindRatio, "")
	s.invalidateCache(relay.KindChannel, "")
	s.invalidateCache(relay.KindAPIKey, "")
	c.JSON(http.StatusOK, gin.H{"deleted": name})
}

// —— 二层分组倍率（0027，gap P2-F）：(分组, 模型) → 倍率，叠加在分组倍率之上 ——

type ModelGroupRatio struct {
	GroupName string          `gorm:"primaryKey;column:group_name" json:"group_name"`
	Model     string          `gorm:"primaryKey;column:model" json:"model"`
	Ratio     decimal.Decimal `gorm:"column:ratio" json:"ratio"`
}

func (ModelGroupRatio) TableName() string { return "model_group_ratios" }

// adminListModelGroupRatios：GET /api/admin/model-group-ratios
func (s *Server) adminListModelGroupRatios(c *gin.Context) {
	var rows []ModelGroupRatio
	if err := s.db.Order("group_name, model").Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "list failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

// adminUpsertModelGroupRatio：POST /api/admin/model-group-ratios {group_name, model, ratio}
func (s *Server) adminUpsertModelGroupRatio(c *gin.Context) {
	var req struct {
		GroupName string `json:"group_name" binding:"required"`
		Model     string `json:"model" binding:"required"`
		Ratio     string `json:"ratio" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "group_name, model and ratio required")
		return
	}
	ratio, err := decimal.NewFromString(req.Ratio)
	if err != nil || ratio.IsNegative() {
		fail(c, http.StatusBadRequest, "ratio must be a non-negative decimal string")
		return
	}
	g := &ModelGroupRatio{GroupName: req.GroupName, Model: req.Model, Ratio: ratio}
	if err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "group_name"}, {Name: "model"}},
		DoUpdates: clause.AssignmentColumns([]string{"ratio"}),
	}).Create(g).Error; err != nil {
		fail(c, http.StatusInternalServerError, "upsert failed")
		return
	}
	s.writeAudit(c, "model_group_ratio_set", req.GroupName+"/"+req.Model, "ratio = "+req.Ratio)
	s.invalidateCache(relay.KindRatio, "")
	c.JSON(http.StatusOK, gin.H{"group_name": req.GroupName, "model": req.Model})
}

// adminDeleteModelGroupRatio：DELETE /api/admin/model-group-ratios?group_name=&model=
func (s *Server) adminDeleteModelGroupRatio(c *gin.Context) {
	groupName, model := c.Query("group_name"), c.Query("model")
	if groupName == "" || model == "" {
		fail(c, http.StatusBadRequest, "group_name and model query params required")
		return
	}
	if err := s.db.Where("group_name = ? AND model = ?", groupName, model).Delete(&ModelGroupRatio{}).Error; err != nil {
		fail(c, http.StatusInternalServerError, "delete failed")
		return
	}
	s.writeAudit(c, "model_group_ratio_delete", groupName+"/"+model, "deleted")
	s.invalidateCache(relay.KindRatio, "")
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// adminSetOrgGroup：PUT /api/admin/orgs/:id/group {group}
func (s *Server) adminSetOrgGroup(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid org id")
		return
	}
	var req struct {
		Group string `json:"group" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "group required")
		return
	}
	res := s.db.Model(&identity.Organization{}).Where("id = ?", id).Update("group_name", req.Group)
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "update failed")
		return
	}
	if res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "org not found")
		return
	}
	s.writeAudit(c, "org_group_set", strconv.FormatUint(id, 10), "group → "+req.Group)
	s.invalidateCache(relay.KindRatio, "") // 改 org 分组影响该 org 所有 (org,model) 倍率
	s.invalidateCache(relay.KindAPIKey, "")
	c.JSON(http.StatusOK, gin.H{"id": id, "group": req.Group})
}

// adminSetEntitlements：PUT /api/admin/orgs/:id/entitlements —— 超管按 org 分配功能与上限（P0-2）。
// 整行覆盖语义：请求体即新配置；缺省字段按零值落库（feature=关、上限=0/不限）。
func (s *Server) adminSetEntitlements(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid org id")
		return
	}
	var req struct {
		FeatureImages bool `json:"feature_images"`
		FeatureVideo  bool `json:"feature_video"`
		MaxMembers    int  `json:"max_members"`
		MaxAPIKeys    int  `json:"max_api_keys"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.MaxMembers < 0 || req.MaxAPIKeys < 0 {
		fail(c, http.StatusBadRequest, "limits must be non-negative (0 = unlimited)")
		return
	}
	// org 必须存在（避免给不存在的 org 写孤儿配置）。
	var exists int64
	if err := s.db.Model(&identity.Organization{}).Where("id = ?", id).Count(&exists).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query failed")
		return
	}
	if exists == 0 {
		fail(c, http.StatusNotFound, "org not found")
		return
	}
	ent := identity.Entitlements{
		OrgID:         id,
		FeatureImages: req.FeatureImages,
		FeatureVideo:  req.FeatureVideo,
		MaxMembers:    req.MaxMembers,
		MaxAPIKeys:    req.MaxAPIKeys,
	}
	if err := identity.UpsertEntitlements(s.db, ent); err != nil {
		fail(c, http.StatusInternalServerError, "update failed")
		return
	}
	s.writeAudit(c, "org_entitlements_set", strconv.FormatUint(id, 10),
		fmt.Sprintf("images=%t video=%t max_members=%d max_keys=%d",
			ent.FeatureImages, ent.FeatureVideo, ent.MaxMembers, ent.MaxAPIKeys))
	c.JSON(http.StatusOK, gin.H{
		"org_id": id, "feature_images": ent.FeatureImages, "feature_video": ent.FeatureVideo,
		"max_members": ent.MaxMembers, "max_api_keys": ent.MaxAPIKeys,
	})
}

// adminSetOrgShards：PUT /api/admin/orgs/:id/shards {type?, shard_count} —— 规模化：设置某 org 余额账户
// 的物理分片数（巨客户单账户行写吞吐触顶时打散）。type 缺省 user_credit。shard_count=1 即关闭分片。
// 扩容即时生效（hold 立即按新分片数散列）；rebalancer 周期把充值默认入的主片余额摊到各片。
// ⚠ 缩容（调小 shard_count）前应确认高 shard 资金已 rebalance 回低片，否则其余额暂不被新 hold 选中。
func (s *Server) adminSetOrgShards(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid org id")
		return
	}
	var req struct {
		Type       string `json:"type"`
		ShardCount int    `json:"shard_count"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.ShardCount < 1 || req.ShardCount > 64 {
		fail(c, http.StatusBadRequest, "shard_count must be between 1 and 64")
		return
	}
	accType := req.Type
	if accType == "" {
		accType = ledger.AccountUserCredit
	}
	var exists int64
	if err := s.db.Model(&identity.Organization{}).Where("id = ?", id).Count(&exists).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query failed")
		return
	}
	if exists == 0 {
		fail(c, http.StatusNotFound, "org not found")
		return
	}
	if err := ledger.SetShardConfig(s.db, id, accType, req.ShardCount); err != nil {
		fail(c, http.StatusInternalServerError, "set shard config failed")
		return
	}
	s.writeAudit(c, "org_shards_set", strconv.FormatUint(id, 10),
		fmt.Sprintf("type=%s shard_count=%d", accType, req.ShardCount))
	c.JSON(http.StatusOK, gin.H{"org_id": id, "type": accType, "shard_count": req.ShardCount})
}

// adminCreateUser：POST /api/admin/users —— 管理员新增用户并指定平台角色（默认 user）。
// 仅 superadmin（含 X-Admin-Token）可直接创建 support/admin/superadmin 或非 default 计费分组。
func (s *Server) adminCreateUser(c *gin.Context) {
	var req struct {
		Email       string `json:"email" binding:"required"`
		Password    string `json:"password" binding:"required"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Group       string `json:"group"`
		AdminRemark string `json:"admin_remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "email and password are required")
		return
	}
	role := cmp.Or(strings.ToLower(strings.TrimSpace(req.Role)), identity.PlatRoleUser)
	if !identity.ValidRole(role) {
		fail(c, http.StatusBadRequest, "invalid role (user|support|admin|superadmin)")
		return
	}
	actorRole := c.GetString("actor_role")
	if role != identity.PlatRoleUser && identity.RoleRank(actorRole) < identity.RoleRank(identity.PlatRoleSuperadmin) {
		fail(c, http.StatusForbidden, "superadmin role required to assign non-user roles")
		return
	}
	group := cmp.Or(strings.TrimSpace(req.Group), "default")
	if group != "default" && identity.RoleRank(actorRole) < identity.RoleRank(identity.PlatRoleSuperadmin) {
		fail(c, http.StatusForbidden, "superadmin role required to assign custom billing group")
		return
	}
	if isReservedSyntheticEmail(req.Email) {
		fail(c, http.StatusBadRequest, "this email domain is reserved")
		return
	}
	remark := strings.TrimSpace(req.AdminRemark)
	if len([]rune(remark)) > 500 {
		fail(c, http.StatusBadRequest, "remark too long (max 500 chars)")
		return
	}

	var user *identity.User
	var org *identity.Organization
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var rerr error
		user, org, rerr = identity.Register(tx, identity.RegisterInput{
			Email:         req.Email,
			Password:      req.Password,
			DisplayName:   req.DisplayName,
			EmailVerified: true,
		})
		if rerr != nil {
			return rerr
		}
		updates := map[string]any{}
		if role != identity.PlatRoleUser {
			updates["role"] = role
		}
		if remark != "" {
			updates["admin_remark"] = remark
		}
		if len(updates) > 0 {
			if err := tx.Model(&identity.User{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
				return err
			}
		}
		if group != "default" {
			if err := tx.Model(&identity.Organization{}).Where("id = ?", org.ID).Update("group_name", group).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrEmailTaken):
			fail(c, http.StatusConflict, "email already registered")
		case errors.Is(err, identity.ErrInvalidInput):
			fail(c, http.StatusBadRequest, err.Error())
		default:
			fail(c, http.StatusInternalServerError, "create user failed")
		}
		return
	}

	// 红线 8：审计日志详情禁止落邮箱明文（PII）。
	s.writeAudit(c, "user_create", strconv.FormatUint(user.ID, 10), "created user role="+role)
	c.JSON(http.StatusCreated, gin.H{
		"id":           user.ID,
		"uid":          cmp.Or(strings.TrimSpace(user.UID), strconv.FormatUint(user.ID, 10)),
		"email":        user.Email,
		"display_name": user.DisplayName,
		"role":         role,
		"status":       user.Status,
		"org_id":       org.ID,
		"group":        group,
		"admin_remark": remark,
	})
}

var giftCreditRefTypes = []string{
	"admin_gift",
	"topup_bonus",
	"welcome_grant",
	"invite_grant",
	"redemption",
}

var giftLedgerRefTypes = []string{
	"admin_gift",
	"topup_bonus",
	"welcome_grant",
	"invite_grant",
	"redemption",
	"redemption_refund",
}

type adminUserRow struct {
	ID                uint64          `gorm:"column:id" json:"id"`
	UID               string          `gorm:"column:uid" json:"uid"`
	Email             string          `gorm:"column:email" json:"email"`
	DisplayName       string          `gorm:"column:display_name" json:"display_name"`
	Status            int8            `gorm:"column:status" json:"status"`
	Role              string          `gorm:"column:role" json:"role"`
	OrgID             uint64          `gorm:"column:org_id" json:"org_id"`
	Balance           decimal.Decimal `gorm:"column:balance" json:"balance"`
	CommissionBalance decimal.Decimal `gorm:"-" json:"commission_balance"`
	GiftReceived      decimal.Decimal `gorm:"-" json:"gift_received"`
	MonthSpend        decimal.Decimal `gorm:"-" json:"month_spend"`
	Spend             decimal.Decimal `gorm:"-" json:"spend"`
	Calls             int64           `gorm:"-" json:"calls"`
	Group             string          `gorm:"column:group" json:"group"`
	Invited           int64           `gorm:"column:invited" json:"invited"`
	InviterOrgID      uint64          `gorm:"column:inviter_org_id" json:"inviter_org_id"`
	AdminRemark       string          `gorm:"column:admin_remark" json:"admin_remark"`
	Mobile            string          `gorm:"column:mobile" json:"mobile"`
	WechatID          string          `gorm:"column:wechat_id" json:"wechat_id"`
	WechatName        string          `gorm:"column:wechat_name" json:"wechat_name"`
	PayEnabled        int8            `gorm:"column:pay_enabled" json:"pay_enabled"`
	ModelDiscounts    string          `gorm:"column:model_discounts" json:"model_discounts"`
	TOTPEnabled       int8            `gorm:"column:totp_enabled" json:"totp_enabled"`
	KYCCount          int64           `gorm:"-" json:"kyc_count"`
	CreatedAt         time.Time       `gorm:"column:created_at" json:"created_at"`
	UpdatedAt         time.Time       `gorm:"column:updated_at" json:"updated_at"`
}

func (s *Server) hydrateAdminUserRows(ctx context.Context, rows []adminUserRow) {
	if len(rows) == 0 {
		return
	}
	userIDs := make([]uint64, 0, len(rows))
	orgIDs := make([]uint64, 0, len(rows))
	for _, r := range rows {
		userIDs = append(userIDs, r.ID)
		if r.OrgID > 0 {
			orgIDs = append(orgIDs, r.OrgID)
		}
	}
	rdb := s.db.WithContext(ctx)
	if len(orgIDs) > 0 {
		var stats []struct {
			OrgID uint64
			Calls int64
			Spend decimal.Decimal
		}
		_ = rdb.Table("logs").
			Select("org_id, COUNT(*) AS calls, COALESCE(SUM(cost_usd), 0) AS spend").
			Where("org_id IN ?", orgIDs).
			Group("org_id").
			Scan(&stats).Error
		statMap := make(map[uint64]struct {
			calls int64
			spend decimal.Decimal
		}, len(stats))
		for _, st := range stats {
			statMap[st.OrgID] = struct {
				calls int64
				spend decimal.Decimal
			}{calls: st.Calls, spend: st.Spend}
		}
		for i := range rows {
			if st, ok := statMap[rows[i].OrgID]; ok {
				rows[i].Calls = st.calls
				rows[i].Spend = st.spend
			}
		}

		now := s.now().UTC()
		monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		var mStats []struct {
			OrgID uint64
			Spend decimal.Decimal
		}
		_ = rdb.Table("logs").
			Select("org_id, COALESCE(SUM(cost_usd), 0) AS spend").
			Where("org_id IN ? AND created_at >= ?", orgIDs, monthStart).
			Group("org_id").
			Scan(&mStats).Error
		mMap := make(map[uint64]decimal.Decimal, len(mStats))
		for _, ms := range mStats {
			mMap[ms.OrgID] = ms.Spend
		}

		var commRows []struct {
			OrgID   uint64
			Balance decimal.Decimal
		}
		_ = rdb.Model(&ledger.Account{}).
			Select("org_id, COALESCE(SUM(posted_balance), 0) AS balance").
			Where("org_id IN ? AND type = ?", orgIDs, ledger.AccountUserCommission).
			Group("org_id").
			Scan(&commRows).Error
		commMap := make(map[uint64]decimal.Decimal, len(commRows))
		for _, cr := range commRows {
			commMap[cr.OrgID] = cr.Balance
		}

		var giftRows []struct {
			OrgID uint64
			Total decimal.Decimal
		}
		_ = rdb.Table("ledger_journal j").
			Joins("JOIN ledger_accounts a ON a.id = j.account_id").
			Select("a.org_id, COALESCE(SUM(j.delta), 0) AS total").
			Where("a.org_id IN ? AND a.type = ? AND j.delta > 0 AND j.ref_type IN ?", orgIDs, ledger.AccountUserCredit, giftCreditRefTypes).
			Group("a.org_id").
			Scan(&giftRows).Error
		giftMap := make(map[uint64]decimal.Decimal, len(giftRows))
		for _, gr := range giftRows {
			giftMap[gr.OrgID] = gr.Total
		}

		for i := range rows {
			rows[i].MonthSpend = mMap[rows[i].OrgID]
			rows[i].CommissionBalance = commMap[rows[i].OrgID]
			rows[i].GiftReceived = giftMap[rows[i].OrgID]
		}
	}
	var kycStats []struct {
		UserID uint64
		Cnt    int64
	}
	if err := rdb.Table("user_kyc").
		Select("user_id, COUNT(*) AS cnt").
		Where("user_id IN ?", userIDs).
		Group("user_id").
		Scan(&kycStats).Error; err == nil {
		kycMap := make(map[uint64]int64, len(kycStats))
		for _, ks := range kycStats {
			kycMap[ks.UserID] = ks.Cnt
		}
		for i := range rows {
			rows[i].KYCCount = kycMap[rows[i].ID]
		}
	}
	for i := range rows {
		if strings.TrimSpace(rows[i].UID) == "" {
			rows[i].UID = strconv.FormatUint(rows[i].ID, 10)
		}
		if strings.TrimSpace(rows[i].ModelDiscounts) == "" {
			rows[i].ModelDiscounts = "{}"
		}
	}
}

func (s *Server) queryAdminUserRowByID(ctx context.Context, id uint64) (*adminUserRow, error) {
	rows := make([]adminUserRow, 0, 1)
	err := s.db.WithContext(ctx).Raw(`
		SELECT u.id, COALESCE(u.uid, '') AS uid, u.email, u.display_name, u.status, u.role, u.admin_remark,
		       u.mobile, u.wechat_id, u.wechat_name, u.pay_enabled, u.model_discounts,
		       u.totp_enabled, u.created_at, u.updated_at,
		       COALESCE(o.id, 0) AS org_id,
		       (SELECT COALESCE(SUM(la.posted_balance), 0) FROM ledger_accounts la
		           WHERE la.org_id = o.id AND la.type = 'user_credit') AS balance,
		       COALESCE(o.group_name, 'default') AS "group",
		       COALESCE(o.inviter_org_id, 0) AS inviter_org_id,
		       (SELECT COUNT(*) FROM organizations oi WHERE oi.inviter_org_id = o.id) AS invited
		FROM users u
		LEFT JOIN organizations o ON o.id = (
		    SELECT om.org_id FROM org_members om
		    JOIN organizations oo ON oo.id = om.org_id
		    WHERE om.user_id = u.id AND om.role IN ('superadmin', 'owner') AND oo.kind = 0
		    ORDER BY om.org_id LIMIT 1)
		WHERE u.id = ? LIMIT 1`, id).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	s.hydrateAdminUserRows(ctx, rows)
	return &rows[0], nil
}

// adminListUsers：GET /api/admin/users?page=&page_size=&scope=&role=&status=&group=&q=
func (s *Server) adminListUsers(c *gin.Context) {
	page := 1
	if n, err := strconv.Atoi(c.Query("page")); err == nil && n > 0 {
		page = n
	}
	pageSize := 30
	if n, err := strconv.Atoi(c.Query("page_size")); err == nil && n > 0 {
		pageSize = min(100, n)
	}
	ctx := c.Request.Context()
	rdb := s.db.WithContext(ctx)

	conds := make([]string, 0, 5)
	args := make([]any, 0, 8)
	switch strings.ToLower(strings.TrimSpace(c.Query("scope"))) {
	case "users":
		conds = append(conds, "(u.role = 'user' OR u.role = '' OR u.role IS NULL)")
	case "admins":
		conds = append(conds, "u.role IN ('superadmin', 'admin', 'support')")
	}
	if role := strings.ToLower(strings.TrimSpace(c.Query("role"))); role != "" && role != "all" {
		if identity.ValidRole(role) {
			conds = append(conds, "u.role = ?")
			args = append(args, role)
		}
	}
	if st := strings.TrimSpace(c.Query("status")); st != "" && st != "all" {
		if parsed, err := strconv.Atoi(st); err == nil && (parsed == 0 || parsed == 1 || parsed == 2) {
			conds = append(conds, "u.status = ?")
			args = append(args, parsed)
		}
	}
	if grp := strings.TrimSpace(c.Query("group")); grp != "" && grp != "all" {
		conds = append(conds, "COALESCE(o.group_name, 'default') = ?")
		args = append(args, grp)
	}
	if kw := strings.TrimSpace(c.Query("q")); kw != "" {
		pat := "%" + escapeSQLLike(strings.ToLower(kw)) + "%"
		if len(kw) >= 4 {
			conds = append(conds, `(LOWER(u.email) LIKE ? ESCAPE '\' OR LOWER(u.display_name) LIKE ? ESCAPE '\' OR LOWER(u.admin_remark) LIKE ? ESCAPE '\' OR LOWER(u.mobile) LIKE ? ESCAPE '\' OR LOWER(COALESCE(u.uid, '')) LIKE ? ESCAPE '\' OR CAST(u.id AS TEXT) = ?)`)
			args = append(args, pat, pat, pat, pat, pat, kw)
		} else {
			conds = append(conds, `(LOWER(u.email) LIKE ? ESCAPE '\' OR LOWER(u.display_name) LIKE ? ESCAPE '\' OR LOWER(u.admin_remark) LIKE ? ESCAPE '\' OR LOWER(u.mobile) LIKE ? ESCAPE '\' OR COALESCE(u.uid, '') = ? OR CAST(u.id AS TEXT) = ?)`)
			args = append(args, pat, pat, pat, pat, kw, kw)
		}
	}

	baseJoin := `
		FROM users u
		LEFT JOIN organizations o ON o.id = (
		    SELECT om.org_id FROM org_members om
		    JOIN organizations oo ON oo.id = om.org_id
		    WHERE om.user_id = u.id AND om.role IN ('superadmin', 'owner') AND oo.kind = 0
		    ORDER BY om.org_id LIMIT 1)`
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int64
	if err := rdb.Raw("SELECT COUNT(*)"+baseJoin+where, args...).Scan(&total).Error; err != nil {
		s.Log().Error("adminListUsers count failed", "err", err)
		fail(c, http.StatusInternalServerError, "query users failed")
		return
	}

	rows := make([]adminUserRow, 0, pageSize)
	pageArgs := append(append([]any{}, args...), pageSize, (page-1)*pageSize)
	if err := rdb.Raw(`
		SELECT u.id, COALESCE(u.uid, '') AS uid, u.email, u.display_name, u.status, u.role, u.admin_remark,
		       u.mobile, u.wechat_id, u.wechat_name, u.pay_enabled, u.model_discounts,
		       u.totp_enabled, u.created_at, u.updated_at,
		       COALESCE(o.id, 0) AS org_id,
		       (SELECT COALESCE(SUM(la.posted_balance), 0) FROM ledger_accounts la
		           WHERE la.org_id = o.id AND la.type = 'user_credit') AS balance,
		       COALESCE(o.group_name, 'default') AS "group",
		       COALESCE(o.inviter_org_id, 0) AS inviter_org_id,
		       (SELECT COUNT(*) FROM organizations oi WHERE oi.inviter_org_id = o.id) AS invited`+
		baseJoin+where+` ORDER BY u.id DESC LIMIT ? OFFSET ?`, pageArgs...).Scan(&rows).Error; err != nil {
		s.Log().Error("adminListUsers scan failed", "err", err)
		fail(c, http.StatusInternalServerError, "query users failed")
		return
	}
	s.hydrateAdminUserRows(ctx, rows)

	c.JSON(http.StatusOK, gin.H{"total": total, "page": page, "page_size": pageSize, "items": rows})
}

// adminGetUser：GET /api/admin/users/:id —— 单用户详情 + 关联操作审计时间线。
func (s *Server) adminGetUser(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	row, err := s.queryAdminUserRowByID(c.Request.Context(), id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "query user failed")
		return
	}
	auditLogs := make([]struct {
		ID        uint64    `json:"id"`
		Action    string    `json:"action"`
		ActorRole string    `json:"actor_role"`
		Detail    string    `json:"detail"`
		CreatedAt time.Time `json:"created_at"`
	}, 0)
	_ = s.db.WithContext(c.Request.Context()).Table("audit_logs").
		Select("id, action, actor_role, detail, created_at").
		Where("target = ? AND action LIKE 'user_%'", strconv.FormatUint(id, 10)).
		Order("id DESC").Limit(30).Scan(&auditLogs).Error

	c.JSON(http.StatusOK, gin.H{
		"user":       row,
		"audit_logs": auditLogs,
	})
}

// adminGetUserWalletDetails：GET /api/admin/users/:id/wallet-details?start_date=&end_date=
// 方案一：单一高并发消费账本 + 流水口径隔离（账户钱包 / 赠额与活动 / 独立佣金账本）。
func (s *Server) adminGetUserWalletDetails(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	ctx := c.Request.Context()
	row, err := s.queryAdminUserRowByID(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "query user failed")
		return
	}

	startUTC, hasStart, endUTC, hasEnd := s.parseFinanceTimeRange(c)
	rdb := s.readOnly().WithContext(ctx)

	type journalRow struct {
		ID        uint64          `gorm:"column:id"`
		Kind      string          `gorm:"column:kind"`
		Delta     decimal.Decimal `gorm:"column:delta"`
		RefType   string          `gorm:"column:ref_type"`
		RefID     string          `gorm:"column:ref_id"`
		Reason    string          `gorm:"column:reason"`
		CreatedAt time.Time       `gorm:"column:created_at"`
	}

	queryEntries := func(accType string, whereExtra string, extraArgs ...any) []journalRow {
		if row.OrgID == 0 {
			return []journalRow{}
		}
		conds := []string{"a.org_id = ?", "a.type = ?"}
		args := []any{row.OrgID, accType}
		if whereExtra != "" {
			conds = append(conds, whereExtra)
			args = append(args, extraArgs...)
		}
		if hasStart {
			conds = append(conds, "j.created_at >= ?")
			args = append(args, startUTC)
		}
		if hasEnd {
			conds = append(conds, "j.created_at < ?")
			args = append(args, endUTC)
		}
		out := make([]journalRow, 0)
		_ = rdb.Table("ledger_journal j").
			Joins("JOIN ledger_accounts a ON a.id = j.account_id").
			Select("j.id, j.kind, j.delta, j.ref_type, j.ref_id, j.reason, j.created_at").
			Where(strings.Join(conds, " AND "), args...).
			Order("j.id DESC").
			Limit(200).
			Scan(&out).Error
		return out
	}

	toItems := func(rows []journalRow) []gin.H {
		items := make([]gin.H, 0, len(rows))
		for _, jr := range rows {
			amt, _ := jr.Delta.Float64()
			items = append(items, gin.H{
				"id":            jr.ID,
				"order_no":      jr.RefID,
				"recharge_type": mapLedgerKindToRechargeType(jr.Kind, jr.RefType, jr.Delta),
				"amount":        amt,
				"created_at":    jr.CreatedAt.UTC().Format(time.RFC3339),
				"remark":        jr.Reason,
				"ref_type":      jr.RefType,
			})
		}
		return items
	}

	sysRows := queryEntries(
		ledger.AccountUserCredit,
		"j.kind IN ('credit', 'grant', 'debit') AND COALESCE(j.ref_type, '') NOT IN ('video', 'task', 'rebalance', 'admin_gift', 'topup_bonus', 'welcome_grant', 'invite_grant', 'redemption', 'redemption_refund')",
	)
	giftRows := queryEntries(
		ledger.AccountUserCredit,
		"COALESCE(j.ref_type, '') IN ?",
		giftLedgerRefTypes,
	)
	commRows := queryEntries(ledger.AccountUserCommission, "")

	periodSpend := decimal.Zero
	if row.OrgID > 0 {
		q := rdb.Table("logs").Select("COALESCE(SUM(cost_usd), 0)").Where("org_id = ?", row.OrgID)
		if hasStart {
			q = q.Where("created_at >= ?", startUTC)
		}
		if hasEnd {
			q = q.Where("created_at < ?", endUTC)
		}
		_ = q.Scan(&periodSpend).Error
	}

	periodRecharge := decimal.Zero
	for _, sr := range sysRows {
		if sr.RefType == "ark_video_consume" || sr.RefType == "ark_video_refund" {
			continue
		}
		periodRecharge = periodRecharge.Add(sr.Delta)
	}
	periodGift := decimal.Zero
	periodRedemption := decimal.Zero
	periodAdminGift := decimal.Zero
	for _, gr := range giftRows {
		periodGift = periodGift.Add(gr.Delta)
		if gr.RefType == "redemption" || gr.RefType == "redemption_refund" {
			periodRedemption = periodRedemption.Add(gr.Delta)
		} else {
			periodAdminGift = periodAdminGift.Add(gr.Delta)
		}
	}
	commEarned := decimal.Zero
	commClawback := decimal.Zero
	commTransfer := decimal.Zero
	for _, cr := range commRows {
		if cr.Delta.IsPositive() {
			commEarned = commEarned.Add(cr.Delta)
		} else if cr.Delta.IsNegative() {
			if strings.Contains(strings.ToLower(cr.RefType), "transfer") {
				commTransfer = commTransfer.Add(cr.Delta.Abs())
			} else {
				commClawback = commClawback.Add(cr.Delta.Abs())
			}
		}
	}

	balF, _ := row.Balance.Float64()
	commBalF, _ := row.CommissionBalance.Float64()
	totSpendF, _ := row.Spend.Float64()
	perSpendF, _ := periodSpend.Float64()
	perRechF, _ := periodRecharge.Float64()
	perGiftF, _ := periodGift.Float64()
	totGiftF, _ := row.GiftReceived.Float64()
	perRedF, _ := periodRedemption.Float64()
	perAdmGiftF, _ := periodAdminGift.Float64()
	commEarnedF, _ := commEarned.Float64()
	commClawF, _ := commClawback.Float64()
	commTransF, _ := commTransfer.Float64()

	c.JSON(http.StatusOK, gin.H{
		"user": row,
		"summary": gin.H{
			"balance":                  balF,
			"commission_balance":       commBalF,
			"total_spend":              totSpendF,
			"period_spend":             perSpendF,
			"period_recharge":          perRechF,
			"period_gift":              perGiftF,
			"total_gift":               totGiftF,
			"period_redemption":        perRedF,
			"period_admin_gift":        perAdmGiftF,
			"period_commission_earned": commEarnedF,
			"period_commission_clawback": commClawF,
			"period_commission_transfer": commTransF,
		},
		"system_entries":     toItems(sysRows),
		"gift_entries":       toItems(giftRows),
		"commission_entries": toItems(commRows),
	})
}

func normalizeModelDiscountsJSON(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}", nil
	}
	var parsed map[string]float64
	if strings.HasPrefix(trimmed, `"`) {
		var inner string
		if err := json.Unmarshal([]byte(trimmed), &inner); err != nil {
			return "", errors.New("invalid model_discounts string")
		}
		inner = strings.TrimSpace(inner)
		if inner == "" || inner == "{}" {
			return "{}", nil
		}
		if err := json.Unmarshal([]byte(inner), &parsed); err != nil {
			return "", errors.New("model_discounts must be a JSON object")
		}
	} else {
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return "", errors.New("model_discounts must be a JSON object")
		}
	}
	clean := make(map[string]float64, len(parsed))
	for k, v := range parsed {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if v <= 0 || v > 2 {
			return "", fmt.Errorf("discount for %s must be within (0, 2]", key)
		}
		clean[key] = v
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// adminUpdateUser：PUT /api/admin/users/:id —— 统一编辑用户信息、账号绑定、支付开关、模型折扣、分组、角色与状态。
func (s *Server) adminUpdateUser(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		Email          *string         `json:"email"`
		DisplayName    *string         `json:"display_name"`
		AdminRemark    *string         `json:"admin_remark"`
		Mobile         *string         `json:"mobile"`
		WechatID       *string         `json:"wechat_id"`
		WechatName     *string         `json:"wechat_name"`
		Password       *string         `json:"password"`
		Status         *int8           `json:"status"`
		Role           *string         `json:"role"`
		Group          *string         `json:"group"`
		PayEnabled     *int8           `json:"pay_enabled"`
		ModelDiscounts json.RawMessage `json:"model_discounts"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx := c.Request.Context()
	var target identity.User
	if err := s.db.WithContext(ctx).First(&target, id).Error; err != nil {
		fail(c, http.StatusNotFound, "user not found")
		return
	}

	actorRole := c.GetString("actor_role")
	var actorID uint64
	if aid, ok := c.Get("actor_id"); ok {
		actorID, _ = aid.(uint64)
	}
	isSelf := actorID != 0 && actorID == id
	isSuper := identity.RoleRank(actorRole) >= identity.RoleRank(identity.PlatRoleSuperadmin)
	if !isSelf && !identity.CanManageUser(actorRole, target.Role) {
		fail(c, http.StatusForbidden, "cannot manage a user of equal or higher role")
		return
	}

	updates := map[string]any{}
	changedFields := make([]string, 0, 8)
	invalidateKeys := false
	invalidateRatios := false

	if req.Email != nil {
		trimmed := strings.TrimSpace(*req.Email)
		if trimmed != "" && !strings.EqualFold(trimmed, target.Email) {
			if isReservedSyntheticEmail(trimmed) {
				fail(c, http.StatusBadRequest, "this email domain is reserved")
				return
			}
			canonical, cerr := identity.CanonicalizeEmail(trimmed)
			if cerr != nil {
				fail(c, http.StatusBadRequest, "invalid email address")
				return
			}
			updates["email"] = trimmed
			updates["email_canonical"] = canonical
			changedFields = append(changedFields, "email")
		}
	}
	if req.DisplayName != nil {
		dn := strings.TrimSpace(*req.DisplayName)
		if len([]rune(dn)) > 128 {
			fail(c, http.StatusBadRequest, "display_name too long (max 128 chars)")
			return
		}
		updates["display_name"] = dn
		changedFields = append(changedFields, "display_name")
	}
	if req.AdminRemark != nil {
		rm := strings.TrimSpace(*req.AdminRemark)
		if len([]rune(rm)) > 500 {
			fail(c, http.StatusBadRequest, "remark too long (max 500 chars)")
			return
		}
		updates["admin_remark"] = rm
		changedFields = append(changedFields, "admin_remark")
	}
	if req.Mobile != nil {
		mb := strings.TrimSpace(*req.Mobile)
		if len([]rune(mb)) > 32 {
			fail(c, http.StatusBadRequest, "mobile too long (max 32 chars)")
			return
		}
		updates["mobile"] = mb
		changedFields = append(changedFields, "mobile")
	}
	if req.WechatID != nil {
		wid := strings.TrimSpace(*req.WechatID)
		if len([]rune(wid)) > 128 {
			fail(c, http.StatusBadRequest, "wechat_id too long (max 128 chars)")
			return
		}
		updates["wechat_id"] = wid
		changedFields = append(changedFields, "wechat_id")
	}
	if req.WechatName != nil {
		wn := strings.TrimSpace(*req.WechatName)
		if len([]rune(wn)) > 128 {
			fail(c, http.StatusBadRequest, "wechat_name too long (max 128 chars)")
			return
		}
		updates["wechat_name"] = wn
		changedFields = append(changedFields, "wechat_name")
	}
	if req.Password != nil && strings.TrimSpace(*req.Password) != "" {
		pw := *req.Password
		if len(pw) < 8 {
			fail(c, http.StatusBadRequest, "password must be at least 8 characters")
			return
		}
		hash, herr := identity.HashPassword(pw)
		if herr != nil {
			fail(c, http.StatusInternalServerError, "hash password failed")
			return
		}
		updates["password_hash"] = hash
		changedFields = append(changedFields, "password")
		invalidateKeys = true
	}
	if req.Status != nil {
		st := *req.Status
		if st != identity.StatusDisabled && st != identity.StatusActive {
			fail(c, http.StatusBadRequest, "status must be 0 or 1")
			return
		}
		if isSelf && st != identity.StatusActive {
			fail(c, http.StatusBadRequest, "cannot disable yourself")
			return
		}
		if st != target.Status {
			updates["status"] = st
			changedFields = append(changedFields, "status")
			invalidateKeys = true
		}
	}
	if req.Role != nil {
		newRole := strings.ToLower(strings.TrimSpace(*req.Role))
		if !identity.ValidRole(newRole) {
			fail(c, http.StatusBadRequest, "invalid role (user|support|admin|superadmin)")
			return
		}
		if newRole != identity.NormalizeRole(target.Role) {
			if !isSuper {
				fail(c, http.StatusForbidden, "superadmin role required to change user role")
				return
			}
			if isSelf {
				fail(c, http.StatusBadRequest, "cannot change your own role")
				return
			}
			updates["role"] = newRole
			changedFields = append(changedFields, "role")
			invalidateKeys = true
		}
	}
	if req.PayEnabled != nil {
		pe := int8(1)
		if *req.PayEnabled == 0 {
			pe = 0
		}
		updates["pay_enabled"] = pe
		changedFields = append(changedFields, "pay_enabled")
	}
	if len(req.ModelDiscounts) > 0 {
		normalized, nerr := normalizeModelDiscountsJSON(req.ModelDiscounts)
		if nerr != nil {
			fail(c, http.StatusBadRequest, nerr.Error())
			return
		}
		updates["model_discounts"] = normalized
		changedFields = append(changedFields, "model_discounts")
		invalidateRatios = true
	}

	var targetGroup *string
	if req.Group != nil {
		grp := cmp.Or(strings.TrimSpace(*req.Group), "default")
		if len([]rune(grp)) > 64 {
			fail(c, http.StatusBadRequest, "group too long (max 64 chars)")
			return
		}
		if !isSuper {
			var curGroup string
			_ = s.db.WithContext(ctx).Raw(`
				SELECT COALESCE(oo.group_name, 'default') FROM org_members om
				JOIN organizations oo ON oo.id = om.org_id
				WHERE om.user_id = ? AND om.role IN ('superadmin', 'owner') AND oo.kind = 0
				ORDER BY om.org_id LIMIT 1`, id).Scan(&curGroup).Error
			if curGroup != "" && grp != curGroup {
				fail(c, http.StatusForbidden, "superadmin role required to change billing group")
				return
			}
		} else {
			targetGroup = &grp
			changedFields = append(changedFields, "group")
			invalidateRatios = true
		}
	}

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(updates) > 0 {
			updates["updated_at"] = s.now().UTC()
			if err := tx.Model(&identity.User{}).Where("id = ?", id).Updates(updates).Error; err != nil {
				return err
			}
		}
		if targetGroup != nil {
			var orgID uint64
			_ = tx.Raw(`
				SELECT om.org_id FROM org_members om
				JOIN organizations oo ON oo.id = om.org_id
				WHERE om.user_id = ? AND om.role IN ('superadmin', 'owner') AND oo.kind = 0
				ORDER BY om.org_id LIMIT 1`, id).Scan(&orgID).Error
			if orgID > 0 {
				if err := tx.Model(&identity.Organization{}).Where("id = ?", orgID).Update("group_name", *targetGroup).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "unique") || strings.Contains(low, "duplicate") {
			fail(c, http.StatusConflict, "email already registered")
			return
		}
		fail(c, http.StatusInternalServerError, "update user failed")
		return
	}
	if invalidateKeys {
		s.invalidateCache(relay.KindAPIKey, "")
	}
	if invalidateRatios {
		s.invalidateCache(relay.KindRatio, "")
	}
	s.writeAudit(c, "user_update", strconv.FormatUint(id, 10), "updated fields="+strings.Join(changedFields, ","))
	row, _ := s.queryAdminUserRowByID(ctx, id)
	c.JSON(http.StatusOK, gin.H{"user": row})
}

// adminDeleteUser：DELETE /api/admin/users/:id —— 删除用户并回收其 API Key 与成员关系（保留账务审计流水）。
func (s *Server) adminDeleteUser(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	ctx := c.Request.Context()
	var target identity.User
	if err := s.db.WithContext(ctx).Select("id, role").First(&target, id).Error; err != nil {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	if identity.NormalizeRole(target.Role) == identity.PlatRoleSuperadmin {
		fail(c, http.StatusForbidden, "cannot delete superadmin account")
		return
	}
	if aid, ok := c.Get("actor_id"); ok {
		if v, _ := aid.(uint64); v != 0 && v == id {
			fail(c, http.StatusBadRequest, "cannot delete yourself")
			return
		}
	}
	if !identity.CanManageUser(c.GetString("actor_role"), target.Role) {
		fail(c, http.StatusForbidden, "cannot delete a user of equal or higher role")
		return
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var personalOrgIDs []uint64
		_ = tx.Raw(`
			SELECT om.org_id FROM org_members om
			JOIN organizations oo ON oo.id = om.org_id
			WHERE om.user_id = ? AND om.role IN ('superadmin', 'owner') AND oo.kind = 0`, id).Scan(&personalOrgIDs).Error
		if len(personalOrgIDs) > 0 {
			if err := tx.Where("org_id IN ?", personalOrgIDs).Delete(&identity.APIKey{}).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("user_id = ?", id).Delete(&identity.APIKey{}).Error; err != nil {
			return err
		}
		if err := tx.Table("org_invitations").Where("inviter_user_id = ? OR invitee_user_id = ?", id, id).Delete(nil).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&identity.OrgMember{}).Error; err != nil {
			return err
		}
		_ = tx.Table("user_kyc").Where("user_id = ?", id).Delete(nil).Error
		res := tx.Where("id = ?", id).Delete(&identity.User{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "delete user failed")
		return
	}
	s.invalidateCache(relay.KindAPIKey, "")
	s.writeAudit(c, "user_delete", strconv.FormatUint(id, 10), "deleted user role="+identity.NormalizeRole(target.Role))
	c.JSON(http.StatusOK, gin.H{"ok": true, "id": id})
}

// adminImpersonateUser：POST /api/admin/users/:id/impersonate —— 为正常状态的普通用户签发 2h 模拟登录会话令牌。
func (s *Server) adminImpersonateUser(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	ctx := c.Request.Context()
	var target identity.User
	if err := s.db.WithContext(ctx).First(&target, id).Error; err != nil {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	normRole := identity.NormalizeRole(target.Role)
	if normRole != identity.PlatRoleUser {
		fail(c, http.StatusForbidden, "can only impersonate normal user accounts")
		return
	}
	if target.Status != identity.StatusActive {
		fail(c, http.StatusBadRequest, "cannot impersonate disabled user")
		return
	}
	if !identity.CanManageUser(c.GetString("actor_role"), target.Role) {
		fail(c, http.StatusForbidden, "cannot impersonate a user of equal or higher role")
		return
	}
	var m identity.OrgMember
	if err := s.db.WithContext(ctx).
		Where("user_id = ? AND role IN ?", target.ID, identity.OwnerRoleValues()).
		Order("id ASC").First(&m).Error; err != nil {
		fail(c, http.StatusInternalServerError, "user has no organization")
		return
	}
	token, claims, err := identity.IssueSessionToken(s.secret, target.ID, m.OrgID, 2*time.Hour, s.now())
	if err != nil {
		fail(c, http.StatusInternalServerError, "token issue failed")
		return
	}
	s.writeAudit(c, "user_impersonate", strconv.FormatUint(target.ID, 10), "issued 2h impersonation token")
	c.JSON(http.StatusOK, gin.H{
		"token":      token,
		"expires_at": claims.Exp,
		"org_id":     m.OrgID,
		"user": gin.H{
			"id":           target.ID,
			"email":        target.Email,
			"display_name": target.DisplayName,
			"role":         normRole,
			"org_id":       m.OrgID,
		},
	})
}

// adminManageUser：POST /api/admin/users/:id/manage {action: ban|unban}
func (s *Server) adminManageUser(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		Action string `json:"action" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "action required")
		return
	}
	var status int8
	switch req.Action {
	case "ban":
		status = identity.StatusDisabled
	case "unban":
		status = identity.StatusActive
	default:
		fail(c, http.StatusBadRequest, "action must be ban or unban")
		return
	}
	// 等级守卫（对标 NewAPI）：不能封禁同级/更高角色（admin 动不了 admin/superadmin）；
	// 也不能封禁自己。root-token(actor_id=0) 视作 superadmin，不受自我保护限制。
	var target identity.User
	if e := s.db.Select("id, role").First(&target, id).Error; e != nil {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	if aid, _ := c.Get("actor_id"); aid != nil {
		if v, _ := aid.(uint64); v != 0 && v == id {
			fail(c, http.StatusBadRequest, "cannot ban yourself")
			return
		}
	}
	if !identity.CanManageUser(c.GetString("actor_role"), target.Role) {
		fail(c, http.StatusForbidden, "cannot manage a user of equal or higher role")
		return
	}
	res := s.db.Model(&identity.User{}).Where("id = ?", id).Update("status", status)
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "update failed")
		return
	}
	if res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	s.writeAudit(c, "user_"+req.Action, strconv.FormatUint(id, 10), "user "+req.Action)
	s.invalidateCache(relay.KindAPIKey, "")
	c.JSON(http.StatusOK, gin.H{"id": id, "status": status})
}

// adminSetUserRemark：POST /api/admin/users/:id/remark {remark} —— 设运营备注（gap P2-B）。
// 等级守卫：不能给同级/更高角色加备注（与 ban 同口径，防越权标注上级）。备注长度上限 500。
func (s *Server) adminSetUserRemark(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		Remark string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "remark required")
		return
	}
	if len([]rune(req.Remark)) > 500 {
		fail(c, http.StatusBadRequest, "remark too long (max 500 chars)")
		return
	}
	var target identity.User
	if e := s.db.Select("id, role").First(&target, id).Error; e != nil {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	if !identity.CanManageUser(c.GetString("actor_role"), target.Role) {
		fail(c, http.StatusForbidden, "cannot annotate a user of equal or higher role")
		return
	}
	if e := s.db.Model(&identity.User{}).Where("id = ?", id).Update("admin_remark", req.Remark).Error; e != nil {
		fail(c, http.StatusInternalServerError, "update failed")
		return
	}
	s.writeAudit(c, "user_remark", strconv.FormatUint(id, 10), "set admin remark")
	c.JSON(http.StatusOK, gin.H{"id": id, "admin_remark": req.Remark})
}

// adminUsageByUser：GET /api/admin/usage/by-user?days=N&limit=M —— 全平台近 N 天按用户聚合用量
// （调用数/成功数/token/费用），按费用降序。运营看「谁在烧钱 / 谁是大客户」。user_id 为空的调用
// （无成员归属）归入 user_id=0 一行。DATE()/时间串比较两库同义（见 usage.go 注释）。
func (s *Server) adminUsageByUser(c *gin.Context) {
	days, _ := strconv.Atoi(c.DefaultQuery("days", "30"))
	if days < 1 || days > 365 {
		days = 30
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if limit < 1 || limit > 1000 {
		limit = 100
	}
	rows := s.usageByUserRows(c, days, limit)
	c.JSON(http.StatusOK, gin.H{"days": days, "items": rows})
}

type usageByUserRow struct {
	UserID           uint64          `json:"user_id"`
	Email            string          `json:"email"`
	Calls            int64           `json:"calls"`
	Succeeded        int64           `json:"succeeded"`
	PromptTokens     int64           `json:"prompt_tokens"`
	CompletionTokens int64           `json:"completion_tokens"`
	CostUSD          decimal.Decimal `json:"cost_usd"`
}

// usageByUserRows：usage-by-user 聚合（JSON 与 CSV 导出共用同一口径，避免两处漂移）。
func (s *Server) usageByUserRows(c *gin.Context, days, limit int) []usageByUserRow {
	since := s.now().UTC().AddDate(0, 0, -days+1).Format("2006-01-02")
	rows := []usageByUserRow{} // 非 nil：空结果序列化为 [] 而非 null（前端按数组消费）
	s.db.WithContext(c.Request.Context()).Raw(`
		SELECT COALESCE(i.user_id, 0) AS user_id,
		       COALESCE(u.email, '') AS email,
		       COUNT(*) AS calls,
		       SUM(CASE WHEN i.status = 'success' THEN 1 ELSE 0 END) AS succeeded,
		       COALESCE(SUM(i.prompt_tokens), 0) AS prompt_tokens,
		       COALESCE(SUM(i.completion_tokens), 0) AS completion_tokens,
		       COALESCE(SUM(i.cost_usd), 0) AS cost_usd
		FROM logs i
		LEFT JOIN users u ON u.id = i.user_id
		WHERE i.created_at >= ?
		GROUP BY COALESCE(i.user_id, 0), COALESCE(u.email, '')
		ORDER BY cost_usd DESC
		LIMIT ?`, since, limit).Scan(&rows)
	return rows
}

// adminUsageByUserExport：GET /api/admin/usage/by-user/export?days=N —— 同上聚合的 CSV 下载（gap P2-B）。
// 与 JSON 同口径（usageByUserRows）。CSV 注入防护：以 =,+,-,@ 起首的字段加前导单引号。
func (s *Server) adminUsageByUserExport(c *gin.Context) {
	money, err := s.newExportMoney(c.Query("display_currency"))
	if err != nil {
		fail(c, 422, err.Error())
		return
	}
	days, _ := strconv.Atoi(c.DefaultQuery("days", "30"))
	if days < 1 || days > 365 {
		days = 30
	}
	rows := s.usageByUserRows(c, days, 1000)
	money.headers(c, "usage_by_user")
	w := csv.NewWriter(c.Writer)
	_ = w.Write(money.costHeader([]string{"user_id", "email", "calls", "succeeded", "prompt_tokens", "completion_tokens", "cost_usd"}))
	for _, r := range rows {
		_ = w.Write(money.costRow([]string{
			strconv.FormatUint(r.UserID, 10), csvSafe(r.Email),
			strconv.FormatInt(r.Calls, 10), strconv.FormatInt(r.Succeeded, 10),
			strconv.FormatInt(r.PromptTokens, 10), strconv.FormatInt(r.CompletionTokens, 10),
			r.CostUSD.String(),
		}, r.CostUSD))
	}
	w.Flush()
	s.writeAudit(c, "usage_export", "", "exported usage-by-user CSV")
}

// csvSafe：防 CSV 公式注入——电子表格会把以 = + - @ 起首的单元格当公式执行。
// 给这类字段加前导单引号（被表格视作文本）。encoding/csv 已处理逗号/引号/换行的转义。
func csvSafe(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// adminSetUserRole：POST /api/admin/users/:id/role {role} —— 授角色（仅 superadmin，0020 RBAC）。
func (s *Server) adminSetUserRole(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		Role string `json:"role" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "role required")
		return
	}
	if !identity.ValidRole(req.Role) {
		fail(c, http.StatusBadRequest, "invalid role (user|support|admin|superadmin)")
		return
	}
	// 自我保护：实名 actor 不能改自己角色（防误降级锁死/自抬权）；root-token(id=0) 不受限。
	if v, ok := c.Get("actor_id"); ok {
		if aid, _ := v.(uint64); aid != 0 && aid == id {
			fail(c, http.StatusBadRequest, "cannot change your own role")
			return
		}
	}
	res := s.db.Model(&identity.User{}).Where("id = ?", id).Update("role", req.Role)
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "update failed")
		return
	}
	if res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	s.writeAudit(c, "user_role_set", strconv.FormatUint(id, 10), "role → "+req.Role)
	c.JSON(http.StatusOK, gin.H{"id": id, "role": req.Role})
}
