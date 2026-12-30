// Package relay：转发内核 P1（设计 §4.4）。M1 阶段以包形式跑在 core 进程内，
// M2/M3 拆独立二进制（数据面无状态化时）。
package relay

import (
	"encoding/json"
	"errors"
	"maps"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var (
	ErrNoChannel      = errors.New("relay: no active channel serves this model")
	ErrModelNotPriced = errors.New("relay: model has no price configured")
)

type Channel struct {
	routeView             *routeSnapshot
	taskDeployment        *taskDeployment
	hasSubRelations       bool
	credentialUnavailable bool
	inheritedCredential   bool
	inheritedSlot         uint64
	inheritedScope        string
	preferenceProvider    string
	credentialVersion     string
	TargetRPM             int             `gorm:"-" json:"-"`
	ID                    uint64          `gorm:"primaryKey"`
	Name                  string          `gorm:"column:name"`
	Provider              string          `gorm:"column:provider"`
	BaseURL               string          `gorm:"column:base_url"`
	CredentialEnc         string          `gorm:"column:credential_enc"`
	Models                string          `gorm:"column:models"` // 逗号分隔
	Weight                int             `gorm:"column:weight"`
	Priority              int             `gorm:"column:priority"`               // 大者先用（0004）
	MaxConcurrentTasks    int             `gorm:"column:max_concurrent_tasks"`   // 任务并发闸（0006，Seedance 公测 3）
	StrictResponse        int8            `gorm:"column:strict_response"`        // 1=校验上游响应 content-type（0008）
	ModelMapping          string          `gorm:"column:model_mapping"`          // JSON {对外名:上游名}（0009，空=不映射）
	Proxy                 string          `gorm:"column:proxy"`                  // 渠道级出网代理（0019，空=直连）
	ParamOverride         string          `gorm:"column:param_override"`         // JSON 请求体深合并，null 删字段（0033，空=无）
	HeaderOverride        string          `gorm:"column:header_override"`        // JSON 请求头覆盖，{{credential}} 占位（0033，空=无）
	CredentialMode        string          `gorm:"column:credential_mode"`        // random|polling|weighted 选 key（0034）
	Converter             string          `gorm:"column:converter"`              // 格式转换器（0036 advanced_custom，空=按 provider）
	UpstreamPath          string          `gorm:"column:upstream_path"`          // 自定义端点路径，覆盖 adapter 默认（0036，空=默认）
	ModelSyncEnabled      int8            `gorm:"column:model_sync_enabled"`     // opt-in 周期自动检测上游模型（0037，默认关）
	LastSyncAt            *time.Time      `gorm:"column:last_sync_at"`           // 上次自动检测时刻（0037）
	DetectedModels        string          `gorm:"column:detected_models"`        // 上次检测出的上游新增模型 CSV（0037）
	IgnoredModels         string          `gorm:"column:ignored_models"`         // 忽略清单 CSV，detect 不再提示（0037）
	OwnerOrgID            uint64          `gorm:"column:owner_org_id"`           // BYOK 归属 org，0=平台渠道（0044）
	SuggestDisableReason  string          `gorm:"column:suggest_disable_reason"` // 禁用建议原因（0047 B-2，硬故障，空=无建议）
	SuggestDisabledAt     *time.Time      `gorm:"column:suggest_disabled_at"`    // 建议产生时间（成功请求即清）
	Status                int8            `gorm:"column:status"`
	ThinkingToContent     int8            `gorm:"column:thinking_to_content"`
	CategoryID            uint64          `gorm:"column:category_id"`
	UpstreamCostRatio     decimal.Decimal `gorm:"column:upstream_cost_ratio"`
	ConfigCID             string          `gorm:"column:config_cid"`
	SubChannelsJSON       string          `gorm:"column:sub_channels_json"`
	QuotaLimitUSD         decimal.Decimal `gorm:"column:quota_limit_usd"`
	UsedQuotaUSD          decimal.Decimal `gorm:"column:used_quota_usd"`
	Remark                string          `gorm:"column:remark"`
	RawProviderType       string          `gorm:"column:raw_provider_type"`
	PresetID              uint64          `gorm:"column:preset_id"`
	GroupAID              string          `gorm:"column:group_aid"`
	SortOrder             int             `gorm:"column:sort_order"`
	DefaultForwardRuleID  uint64          `gorm:"column:default_forward_rule_id"`
	UserGroupsCSV         string          `gorm:"column:user_groups_csv"`
	ExcludeUserGroupsCSV  string          `gorm:"column:exclude_user_groups_csv"`
	ConfigJSON            string          `gorm:"column:config_json"`

	// Credentials：该渠道的启用 key 列表（非持久列；快照/选择器按需填充，0034 Multi-key）。
	// 空 = 回退 CredentialEnc 单 key（legacy）。调用方只读，绝不原地改。
	Credentials      []ChannelCredential         `gorm:"-"`
	SelectedConfigID uint64                      `gorm:"-"` // HA 命中子渠道时的 channel_configs.id
	SelectedGroup    string                      `gorm:"-"` // 命中的路由分组
	modelRuleMap     map[string]ChannelModelMeta `gorm:"-"` // 来自 channel_models 的按模型规则覆盖
	subTargets       []ChannelSubTargetMeta      `gorm:"-"` // 来自 channel_sub_targets + channel_configs
	compiled         *compiledChannel            `gorm:"-"`
}

type patternMapping struct {
	key    string
	order  int
	prefix string
	re     *regexp.Regexp
	target string
}

type headerOverrideOp struct {
	key        string
	canon      string
	del        bool
	tmpl       string
	hasCredRef bool
}

type compiledChannel struct {
	cloud                cloudTargetConfig
	contextWindows       map[string]contextWindow
	inheritCredentialIDs []uint64
	mappingError         error
	mappingSource        string
	modelSet             map[string]struct{}
	exactMap             map[string]string
	patternMaps          []patternMapping
	rawMapping           map[string]string
	paramOverride        map[string]any
	headerOverrides      []headerOverrideOp
	plainCred            string
	maxConcurrent        int
	streamMaxDuration    time.Duration
	firstByteTimeout     time.Duration
	streamChunkIdle      time.Duration
}

// compile pre-parses Models, ModelMapping, ParamOverride, and HeaderOverride once at snapshot load
// so hot relay requests avoid repeating JSON unmarshals and regex compilations.
func (c *Channel) compile() {
	if c == nil {
		return
	}
	cc := &compiledChannel{
		modelSet: make(map[string]struct{}),
	}
	for item := range strings.SplitSeq(c.Models, ",") {
		if m := strings.TrimSpace(item); m != "" {
			cc.modelSet[m] = struct{}{}
		}
	}
	mapping, err := parseModelMapping(c.ModelMapping)
	cc.mappingSource = c.ModelMapping
	cc.mappingError = err
	if err == nil {
		cc.exactMap, cc.patternMaps, cc.rawMapping = mapping.exactMap, mapping.patternMaps, mapping.rawMapping
	}
	if strings.TrimSpace(c.ParamOverride) != "" {
		var po map[string]any
		if json.Unmarshal([]byte(c.ParamOverride), &po) == nil && len(po) > 0 {
			cc.paramOverride = po
		}
	}
	if strings.TrimSpace(c.HeaderOverride) != "" {
		var ho map[string]any
		if json.Unmarshal([]byte(c.HeaderOverride), &ho) == nil && len(ho) > 0 {
			ops := make([]headerOverrideOp, 0, len(ho))
			for k, v := range ho {
				canon := http.CanonicalHeaderKey(k)
				switch sv := v.(type) {
				case nil:
					ops = append(ops, headerOverrideOp{key: k, canon: canon, del: true})
				case string:
					ops = append(ops, headerOverrideOp{
						key:        k,
						canon:      canon,
						tmpl:       sv,
						hasCredRef: strings.Contains(sv, credentialPlaceholder),
					})
				}
			}
			cc.headerOverrides = ops
		}
	}
	if rawCfg := strings.TrimSpace(c.ConfigJSON); rawCfg != "" && rawCfg != "{}" {
		var grant struct {
			Configs []uint64 `json:"inherit_credential_config_ids"`
		}
		if json.Unmarshal([]byte(rawCfg), &grant) == nil {
			cc.inheritCredentialIDs = grant.Configs
		}
		var windows struct {
			Values map[string]contextWindow `json:"context_windows"`
		}
		if json.Unmarshal([]byte(rawCfg), &windows) == nil {
			cc.contextWindows = windows.Values
		}
		var cfg map[string]any
		if json.Unmarshal([]byte(rawCfg), &cfg) == nil && len(cfg) > 0 {
			cc.cloud = parseCloudTarget(rawCfg, cfg)
			cc.maxConcurrent = parseChannelIntOpt(cfg, "max_concurrent", "max_concurrent_streams", "concurrency_limit")
			cc.streamMaxDuration = parseChannelDurationOpt(cfg, "stream_max_duration", "stream_max_duration_seconds")
			cc.firstByteTimeout = parseChannelDurationOpt(cfg, "first_byte_timeout", "first_byte_timeout_seconds")
			cc.streamChunkIdle = parseChannelDurationOpt(cfg, "stream_chunk_idle_timeout", "stream_chunk_idle_seconds")
		}
	}
	c.compiled = cc
}

func parseChannelIntOpt(cfg map[string]any, keys ...string) int {
	for _, k := range keys {
		v, ok := cfg[k]
		if !ok || v == nil {
			continue
		}
		switch tv := v.(type) {
		case float64:
			if int(tv) > 0 {
				return int(tv)
			}
		case int:
			if tv > 0 {
				return tv
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(tv)); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

func parseChannelDurationOpt(cfg map[string]any, keys ...string) time.Duration {
	for _, k := range keys {
		v, ok := cfg[k]
		if !ok || v == nil {
			continue
		}
		isSecKey := strings.HasSuffix(k, "_seconds")
		switch tv := v.(type) {
		case float64:
			if tv > 0 {
				if isSecKey {
					return time.Duration(tv * float64(time.Second))
				}
				return time.Duration(tv) * time.Second
			}
		case int:
			if tv > 0 {
				return time.Duration(tv) * time.Second
			}
		case string:
			s := strings.TrimSpace(tv)
			if s == "" {
				continue
			}
			if d, err := time.ParseDuration(s); err == nil && d > 0 {
				return d
			}
			if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
				return time.Duration(n) * time.Second
			}
		}
	}
	return 0
}

func (c *Channel) ensureCompiledForConfig() *compiledChannel {
	if c == nil {
		return nil
	}
	if c.compiled != nil {
		return c.compiled
	}
	if strings.TrimSpace(c.ConfigJSON) != "" && strings.TrimSpace(c.ConfigJSON) != "{}" {
		c.compile()
	}
	return c.compiled
}

// EffectiveMaxConcurrent returns the per-channel inflight concurrency limit or fallback.
func (c *Channel) EffectiveMaxConcurrent(fallback int) int {
	if cc := c.ensureCompiledForConfig(); cc != nil && cc.maxConcurrent > 0 {
		return cc.maxConcurrent
	}
	return fallback
}

// EffectiveStreamMaxDuration returns the per-channel max streaming duration or fallback.
func (c *Channel) EffectiveStreamMaxDuration(fallback time.Duration) time.Duration {
	if cc := c.ensureCompiledForConfig(); cc != nil && cc.streamMaxDuration > 0 {
		return cc.streamMaxDuration
	}
	return fallback
}

// EffectiveFirstByteTimeout returns the per-channel first-byte response timeout or fallback.
func (c *Channel) EffectiveFirstByteTimeout(fallback time.Duration) time.Duration {
	if cc := c.ensureCompiledForConfig(); cc != nil && cc.firstByteTimeout > 0 {
		return cc.firstByteTimeout
	}
	return fallback
}

// EffectiveStreamChunkIdleTimeout returns the per-channel SSE chunk idle timeout or fallback.
func (c *Channel) EffectiveStreamChunkIdleTimeout(fallback time.Duration) time.Duration {
	if cc := c.ensureCompiledForConfig(); cc != nil && cc.streamChunkIdle > 0 {
		return cc.streamChunkIdle
	}
	return fallback
}

// upstreamURL：base_url + 端点路径。upstream_path 非空（0036 advanced_custom）覆盖 adapter
// 默认路径（defaultPath 以 / 开头）；否则用默认。自定义路径按原样拼（含 query 也保留）。
func (c *Channel) upstreamURL(defaultPath string) string {
	base := strings.TrimRight(c.BaseURL, "/")
	p := strings.TrimSpace(c.UpstreamPath)
	if p == "" {
		return base + defaultPath
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return base + p
}

// UpstreamModel 返回该渠道上游实际使用的模型名（无映射/解析失败 → 原名）。
// 优先级：channel_models.upstream_model / channel.model_mapping > 快照模型别名 > 原名。
// 计费、调用记录、对外响应一律用对外名；映射只影响上游请求体。
func (c *Channel) UpstreamModel(model string) string {
	v, _ := c.resolvedModel(model)
	return v
}

// Explicit mappings (including identity mappings) win. The bool tells
// callers with no route snapshot whether a catalog fallback is still needed.
func (c *Channel) resolvedModel(model string) (string, bool) {
	if up, ok := c.mappedModel(model); ok {
		return up, true
	}
	if c != nil && c.routeView != nil {
		if b := c.routeView.catalog.bindings[model]; b != nil {
			if alias := strings.TrimSpace(b.ModelAlias); alias != "" {
				return alias, true
			}
		}
		return model, true
	}
	if c != nil && c.taskDeployment != nil && c.taskDeployment.public == model {
		return c.taskDeployment.actual, true
	}
	return model, false
}

// ModelForwardRuleID returns any explicit per-channel per-model forward_rule_id override.
func (c *Channel) ModelForwardRuleID(model string) uint64 {
	if c == nil || len(c.modelRuleMap) == 0 {
		return 0
	}
	if cm, ok := c.modelRuleMap[model]; ok {
		return cm.ForwardRuleID
	}
	return 0
}

// ModelBillingRuleID returns any explicit per-channel per-model billing_rule_id override.
func (c *Channel) ModelBillingRuleID(model string) uint64 {
	if c == nil || len(c.modelRuleMap) == 0 {
		return 0
	}
	if cm, ok := c.modelRuleMap[model]; ok {
		return cm.BillingRuleID
	}
	return 0
}

// MappingPairs 解析 model_mapping（对外名→上游名）；空/非法 → nil。
// 模型同步 diff 用：channels.models 存对外名，上游 /models 返回上游原名，需按此表对齐两轴。
func (c *Channel) MappingPairs() map[string]string {
	if c.compiled != nil && c.compiled.rawMapping != nil {
		return maps.Clone(c.compiled.rawMapping)
	}
	if c.ModelMapping == "" {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(c.ModelMapping), &m); err != nil {
		return nil
	}
	return m
}

// mappedRawBody：embeddings/images 等透传 rawBody 的路径上应用模型映射。
// 返回（可能改写后的 body, 上游模型名）；无映射时零开销原样返回。
func mappedRawBody(ch *Channel, rawBody []byte, model string) ([]byte, string) {
	return mappedBodyWithName(rawBody, model, ch.UpstreamModel(model))
}

func mappedBodyWithName(rawBody []byte, model, up string) ([]byte, string) {
	if up == "" || up == model {
		return rawBody, model
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &m); err != nil || m == nil {
		return rawBody, model
	}
	m["model"], _ = json.Marshal(up)
	b, err := json.Marshal(m)
	if err != nil {
		return rawBody, model
	}
	return b, up
}

func (r *Relay) mappedRawBodyFor(ch *Channel, rawBody []byte, model string) ([]byte, string) {
	return mappedBodyWithName(rawBody, model, r.ResolveUpstreamModel(ch, model))
}

// EnforcesStrictResponse 返回是否启用上游响应校验（默认开；历史/手工行未设值视为开）。
func (c *Channel) EnforcesStrictResponse() bool { return c.StrictResponse != 0 }

// EffectiveUpstreamCostRatio 返回正数进货成本倍率（0/负值兜底 1）。
func (c *Channel) EffectiveUpstreamCostRatio() decimal.Decimal {
	if c != nil && c.UpstreamCostRatio.IsPositive() {
		return c.UpstreamCostRatio
	}
	return decimal.NewFromInt(1)
}

// IsLLMContentType 判断上游响应 content-type 是否为合法的 LLM 响应类型
// （JSON / SSE / AWS event stream）。HTML/纯文本等被判为上游异常（中转站返回首页、网关错误页等）。
// "eventstream"（无连字符）覆盖 Bedrock 的 application/vnd.amazon.eventstream——否则 strict_response
// 默认开时所有流式 Bedrock 请求在 pipeSSE 前被误拒 502（对抗 review high）。
func IsLLMContentType(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "json") || strings.Contains(ct, "event-stream") ||
		strings.Contains(ct, "eventstream")
}

func (Channel) TableName() string { return "channels" }

func (c *Channel) ServesModel(model string) bool {
	if c == nil {
		return false
	}
	if len(c.modelRuleMap) > 0 {
		cm, ok := c.modelRuleMap[model]
		return ok && cm.Enabled == 1
	}
	if c.compiled != nil {
		_, ok := c.compiled.modelSet[model]
		return ok
	}
	for m := range strings.SplitSeq(c.Models, ",") {
		if strings.TrimSpace(m) == model {
			return true
		}
	}
	return false
}

type ModelPrice struct {
	ID                   uint64          `gorm:"primaryKey"`
	Model                string          `gorm:"column:model"`
	InputUSDPer1M        decimal.Decimal `gorm:"column:input_usd_per_1m"`
	OutputUSDPer1M       decimal.Decimal `gorm:"column:output_usd_per_1m"`
	ImageUSD             decimal.Decimal `gorm:"column:image_usd"`                  // 每张图 USD（0007，0=非图像模型）
	CachedInputUSDPer1M  decimal.Decimal `gorm:"column:cached_input_usd_per_1m"`    // 缓存命中输入价（0010，0=按 input 全价）
	PerCallUSD           decimal.Decimal `gorm:"column:per_call_usd"`               // 按次固定价（0027，>0 时 chat/embeddings 忽略 token 按次收）
	TTSPer1KChars        decimal.Decimal `gorm:"column:tts_usd_per_1k_chars"`       // TTS 每千字符 USD（0027）
	TranscriptionPerCall decimal.Decimal `gorm:"column:transcription_usd_per_call"` // 转录每次固定价 USD（0027）
	AudioInputUSDPer1M   decimal.Decimal `gorm:"column:audio_input_usd_per_1m"`     // Realtime 音频输入 token 价（0039，0=未配）
	AudioOutputUSDPer1M  decimal.Decimal `gorm:"column:audio_output_usd_per_1m"`    // Realtime 音频输出 token 价（0039，0=未配）
}

func (ModelPrice) TableName() string { return "model_prices" }

var oneMillion = decimal.NewFromInt(1_000_000)

// cachedInputPrice：缓存命中 token 的单价。未配置（0）则回退 input 全价——
// 向后兼容且永不少收：旧定价行没有缓存价时，缓存 token 仍按正常输入价计。
func (p *ModelPrice) cachedInputPrice() decimal.Decimal {
	if p.CachedInputUSDPer1M.IsPositive() {
		return p.CachedInputUSDPer1M
	}
	return p.InputUSDPer1M
}

// Cost 按 token 量计价（USD）。cachedTokens 是 inputTokens 中命中提示缓存的子集
// （OpenAI prompt_tokens_details.cached_tokens 语义），按折扣价单独计；
// 非缓存输入 = inputTokens - cachedTokens 按全价。修正此前缓存 token 按全价多收的问题。
func (p *ModelPrice) Cost(inputTokens, cachedTokens, outputTokens int64) decimal.Decimal {
	if cachedTokens > inputTokens {
		cachedTokens = inputTokens // 防御：上游异常数据不致算出负的非缓存量
	}
	nonCached := inputTokens - cachedTokens
	in := p.InputUSDPer1M.Mul(decimal.NewFromInt(nonCached)).Div(oneMillion)
	cached := p.cachedInputPrice().Mul(decimal.NewFromInt(cachedTokens)).Div(oneMillion)
	out := p.OutputUSDPer1M.Mul(decimal.NewFromInt(outputTokens)).Div(oneMillion)
	return in.Add(cached).Add(out)
}

// AudioSurcharge：音频 token 的价差补收（USD）。audio 输入/输出是 prompt/completion 的子集，
// 基价 Cost 已把它们按文本 input/output 价计过——这里补齐到 audio 价的差额（audio_price - text_price）。
// audio 比文本贵 ~16×，不补 = 系统性漏收（对抗审计 CONFIRMED，资金红线）。
// 仅当运营配了 audio 价（>0）才补：未配则按文本价（运营定价选择，丝滑不拦截请求，不同于 realtime 的
// fail-closed——chat 音频不是 dominant 成本项，且拦截会破坏"接任何模型即用"）。按次固定价忽略 token。
func (p *ModelPrice) AudioSurcharge(audioIn, audioOut int64) decimal.Decimal {
	if p.PerCallUSD.IsPositive() {
		return decimal.Zero
	}
	s := decimal.Zero
	if p.AudioInputUSDPer1M.IsPositive() && audioIn > 0 {
		delta := p.AudioInputUSDPer1M.Sub(p.InputUSDPer1M)
		s = s.Add(delta.Mul(decimal.NewFromInt(audioIn)).Div(oneMillion))
	}
	if p.AudioOutputUSDPer1M.IsPositive() && audioOut > 0 {
		delta := p.AudioOutputUSDPer1M.Sub(p.OutputUSDPer1M)
		s = s.Add(delta.Mul(decimal.NewFromInt(audioOut)).Div(oneMillion))
	}
	return s
}

// cacheWrite5mExtra/cacheWrite1hExtra：Anthropic 写缓存溢价系数。上游实收 1.25x(5min)/2x(1h)
// 输入价，promptTotal 已按 1.0x 计入 input，这里只补差额（0.25x / 1.0x）。
var (
	cacheWrite5mExtra = decimal.RequireFromString("0.25")
	cacheWrite1hExtra = decimal.NewFromInt(1)
)

// CacheWriteSurcharge：写缓存 token 的溢价补收（USD）。按次固定价模型（PerCallUSD>0）
// 与 ChatCost 同语义忽略 token，不补。无写缓存时恒 0（非 Anthropic 路径零开销）。
func (p *ModelPrice) CacheWriteSurcharge(w5m, w1h int64) decimal.Decimal {
	if (w5m <= 0 && w1h <= 0) || p.PerCallUSD.IsPositive() {
		return decimal.Zero
	}
	extra := cacheWrite5mExtra.Mul(decimal.NewFromInt(w5m)).Add(cacheWrite1hExtra.Mul(decimal.NewFromInt(w1h)))
	return p.InputUSDPer1M.Mul(extra).Div(oneMillion)
}

var oneThousand = decimal.NewFromInt(1000)

// ChatCost：每请求计费。PerCallUSD>0 → 按次固定价（忽略 token，gap P2-F「按次固定价」）；
// 否则回退按 token 的 Cost。chat 与 embeddings 共用（embeddings 传 output=0）。
func (p *ModelPrice) ChatCost(inputTokens, cachedTokens, outputTokens int64) decimal.Decimal {
	if p.PerCallUSD.IsPositive() {
		return p.PerCallUSD
	}
	return p.Cost(inputTokens, cachedTokens, outputTokens)
}

// RealtimeUsage：一轮 response.done 的 token 明细（text/audio 分列，来自上游 usage 事件）。
type RealtimeUsage struct {
	TextInput   int64
	TextOutput  int64
	AudioInput  int64
	AudioOutput int64
	CachedInput int64 // input 中命中缓存的子集（按 cached_input 价折扣）
}

// RealtimeAudioPriced：realtime 模型是否已显式配音频价（in+out 均正）。建连预检 fail-closed 用——
// realtime 音频是 dominant 成本项（占比 ~99%），未配则**绝不放行**（不能按文本价近似，会漏收 10-20×）。
func (p *ModelPrice) RealtimeAudioPriced() bool {
	return p.AudioInputUSDPer1M.IsPositive() && p.AudioOutputUSDPer1M.IsPositive()
}

// RealtimeCost：Realtime 会话按 token 计价（§3.9）。文本走 input/output 价（缓存子集走 cached 价），
// 音频走 audio_input/audio_output 价——**不回退文本价**（对抗 review CONFIRMED：音频比文本贵 10-20×，
// 回退文本价=系统性漏收）。音频价必须由建连预检 RealtimeAudioPriced 保证已配；未配（0）则音频计 0
// （防御性，pre-check 使其不可达），绝不用更便宜的文本价冒充。
func (p *ModelPrice) RealtimeCost(u RealtimeUsage) decimal.Decimal {
	cached := u.CachedInput
	if cached > u.TextInput {
		cached = u.TextInput // 缓存子集不超过文本输入（音频不计缓存）
	}
	nonCachedText := u.TextInput - cached
	textIn := p.InputUSDPer1M.Mul(decimal.NewFromInt(nonCachedText)).Div(oneMillion)
	cachedCost := p.cachedInputPrice().Mul(decimal.NewFromInt(cached)).Div(oneMillion)
	textOut := p.OutputUSDPer1M.Mul(decimal.NewFromInt(u.TextOutput)).Div(oneMillion)
	aIn := p.AudioInputUSDPer1M.Mul(decimal.NewFromInt(u.AudioInput)).Div(oneMillion)
	aOut := p.AudioOutputUSDPer1M.Mul(decimal.NewFromInt(u.AudioOutput)).Div(oneMillion)
	return textIn.Add(cachedCost).Add(textOut).Add(aIn).Add(aOut)
}

// SpeechCost：TTS 按输入字符数计价（tts_usd_per_1k_chars × chars / 1000，gap P2-F）。
func (p *ModelPrice) SpeechCost(chars int64) decimal.Decimal {
	if chars < 0 {
		chars = 0
	}
	return p.TTSPer1KChars.Mul(decimal.NewFromInt(chars)).Div(oneThousand)
}

// ModelGroupRatio：分组×模型的二层倍率（gap P2-F）。命中 (group_name, model) 返回其 ratio，
// 否则回退 1。group_name 空（无分组）直接 1。
func ModelGroupRatio(db *gorm.DB, groupName, model string) decimal.Decimal {
	if groupName == "" {
		return decimal.NewFromInt(1)
	}
	var ratio decimal.Decimal
	err := db.Raw(`SELECT ratio FROM model_group_ratios WHERE group_name = ? AND model = ?`,
		groupName, model).Scan(&ratio).Error
	if err != nil || !ratio.IsPositive() {
		return decimal.NewFromInt(1)
	}
	return ratio
}

// EffectiveRatioForGroup computes final billing ratio for a target routing group:
// group_ratios[effectiveGroup].ratio * model_group_ratios[(effectiveGroup, model)].ratio.
func EffectiveRatioForGroup(db *gorm.DB, orgID uint64, effectiveGroup, model string) decimal.Decimal {
	group := strings.TrimSpace(effectiveGroup)
	if group == "" {
		return EffectiveRatio(db, orgID, model)
	}
	var ratio decimal.Decimal
	err := db.Raw(`SELECT ratio FROM group_ratios WHERE name = ? AND status = 1`, group).Scan(&ratio).Error
	if err != nil {
		// Fallback for minimal SQLite test schemas without status column on group_ratios.
		err = db.Raw(`SELECT ratio FROM group_ratios WHERE name = ?`, group).Scan(&ratio).Error
	}
	base := decimal.NewFromInt(1)
	if err == nil && ratio.IsPositive() {
		base = ratio
	}
	return base.Mul(ModelGroupRatio(db, group, model))
}

// EffectiveRatio：最终计费倍率 = 一层分组倍率 × 二层(分组,模型)倍率（gap P2-F「二层分组倍率」）。
// 取代裸 GroupRatio：hold 与 capture 必须用同一次取值（调用方取一次传两处）。各层查不到/异常回退 1。
func EffectiveRatio(db *gorm.DB, orgID uint64, model string) decimal.Decimal {
	var row struct {
		GroupName string
		Ratio     decimal.Decimal
	}
	err := db.Raw(`SELECT o.group_name AS group_name, COALESCE(gr.ratio, 1) AS ratio
		FROM organizations o LEFT JOIN group_ratios gr ON gr.name = o.group_name
		WHERE o.id = ?`, orgID).Scan(&row).Error
	base := decimal.NewFromInt(1)
	if err == nil && row.Ratio.IsPositive() {
		base = row.Ratio
	}
	return base.Mul(ModelGroupRatio(db, row.GroupName, model))
}

// PickChannelForAttempt 选择服务该模型的活跃渠道（知识库 §3，NewAPI channel_cache.go:96 算法）：
//   - 优先级分层：attempt 0 用最高 priority 层，attempt n 用第 n 层，超出钳到最低层（保证重试永远有渠道可用）
//   - 层内加权随机；**零权重语义**：weight=0 不是"别用我"，全零层均分，混合时低权重平滑
//   - exclude：本次请求已失败的渠道（重试时排除）
//
// health(channelID)∈[0.1,1] 是层内权重乘子（M2 收尾）；nil = 不启用健康分（全 1.0），
// 保持与历史行为完全一致（测试/非 relay 调用方传 nil）。
// M2 后续：abilities 物化索引（渠道规模化后）。
func PickChannelForAttempt(db *gorm.DB, model string, attempt int, exclude map[uint64]bool, health func(uint64) float64) (*Channel, error) {
	var channels []Channel
	if err := db.Where("status = 1").Order("priority DESC, id").Find(&channels).Error; err != nil {
		return nil, err
	}
	return pickFromSnapshot(channels, model, attempt, exclude, health)
}

// pickFromSnapshot：从内存中的 status=1 渠道快照按同款算法选路（WS-2 #1 读瓶颈优化）。
// 与 PickChannelForAttempt 行为逐字等价，但输入已是内存 slice（不查 DB），供 relay 在 3 次
// 重试循环外取一次快照、循环内复用——把每请求 1~3 次全表扫降为命中时 0 次。
// 调用方只读 channels（exclude/健康分都走外部），绝不原地改快照元素。
func pickFromSnapshot(channels []Channel, model string, attempt int, exclude map[uint64]bool, health func(uint64) float64) (*Channel, error) {
	tier, err := tierForAttempt(channels, model, attempt, exclude, 0)
	if err != nil {
		return nil, err
	}
	return weightedPick(tier, health), nil
}

// tierForAttempt：过滤（服务该模型且未被排除）→ priority 分层（降序）→ 取 attempt 对应层
// （超出钳到最低层）。pickFromSnapshot 与策略化选路（policy.go）共用的分层骨架。
//
// orgID（0044 BYOK）：**隔离红线**——BYOK 渠道（owner_org_id>0）只对归属 org 可见，对其他
// org 结构性不存在（谓词在此强制，不依赖调用方）。请求方自有渠道构成**虚拟最高优先层**
// （先用自己的 key），失败经 exclude/attempt 自然回落平台层。orgID=0（task/realtime/测试）
// = 只平台渠道，BYOK 完全不参与。
func tierForAttempt(channels []Channel, model string, attempt int, exclude map[uint64]bool, orgID uint64) ([]*Channel, error) {
	var own []*Channel // 请求方 BYOK 层（虚拟最高优先）
	var tiers [][]*Channel
	var curPriority int
	for i := range channels {
		ch := &channels[i]
		if ch.OwnerOrgID != 0 {
			if orgID != 0 && ch.OwnerOrgID == orgID && !exclude[ch.ID] && ch.ServesModel(model) {
				own = append(own, ch)
			}
			continue // 他人 BYOK：对本请求不存在（红线）
		}
		if exclude[ch.ID] || !ch.ServesModel(model) {
			continue
		}
		if len(tiers) == 0 || ch.Priority != curPriority {
			tiers = append(tiers, nil)
			curPriority = ch.Priority
		}
		tiers[len(tiers)-1] = append(tiers[len(tiers)-1], ch)
	}
	if len(own) > 0 {
		tiers = append([][]*Channel{own}, tiers...)
	}
	if len(tiers) == 0 {
		return nil, ErrNoChannel
	}
	tier := attempt
	if tier >= len(tiers) {
		tier = len(tiers) - 1 // 钳到最低层
	}
	return tiers[tier], nil
}

// weightedPick 层内加权随机：严格按配置的权重比例分配，并乘以健康因子 health(id)∈[0.1,1]。
// 全零权重均分；混合场景下 weight<=0 按最小权重 1 参与，不加入会扭曲 1:3 比例的 100 平滑偏置。
func weightedPick(tier []*Channel, health func(uint64) float64) *Channel {
	if len(tier) == 1 {
		return tier[0] // lone 渠道：无可重分配对象，健康分不参与
	}
	hasPositive := false
	for _, ch := range tier {
		if ch.Weight > 0 {
			hasPositive = true
			break
		}
	}
	weights := make([]float64, len(tier))
	var total float64
	for i, ch := range tier {
		w := float64(ch.Weight)
		if !hasPositive || w <= 0 {
			w = 1.0
		}
		h := 1.0
		if health != nil {
			h = health(ch.ID)
		}
		weights[i] = w * h
		total += weights[i]
	}
	if total <= 0 {
		return tier[len(tier)-1]
	}
	pick := rand.Float64() * total
	for i, ch := range tier {
		pick -= weights[i]
		if pick < 0 {
			return ch
		}
	}
	return tier[len(tier)-1]
}

func GetPrice(db *gorm.DB, model string) (*ModelPrice, error) {
	p := &ModelPrice{}
	if err := db.Where("model = ?", model).First(p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrModelNotPriced
		}
		return nil, err
	}
	return p, nil
}

// EstimateTokens：无 tokenizer 的保守估算（chars/4），仅用于 hold 预冻结；
// capture 永远以上游返回的真实 usage 为准（三档抽取的最后兜底也用它）。
func EstimateTokens(byteLen int) int64 {
	n := int64(byteLen / 4)
	if n < 16 {
		n = 16
	}
	return n
}
