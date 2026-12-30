package v1compat

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ClassificationItem 描述模型厂商或模型分类筛选项（对应 /api/v1/model-providers 与 /api/v1/model-types）。
type ClassificationItem struct {
	ID              uint64 `json:"id"`
	Name            string `json:"name"`
	NameEn          string `json:"name_en,omitempty"`
	Logo            string `json:"logo,omitempty"`
	SortOrder       int    `json:"sort_order"`
	IsActive        int8   `json:"is_active"`
	IsSystem        int8   `json:"is_system"`
	Remark          string `json:"remark,omitempty"`
	DefaultFeatures string `json:"default_features,omitempty"`
	ModelCount      int64  `json:"model_count"`
}

// MarketplaceModel 是 ModelMarketplace.tsx 消费的模型卡片 DTO。
// 严格执行渠道隔离红线：绝不包含 channel_id / channel_name / base_url / provider 采购价信息。
type MarketplaceModel struct {
	ID                    uint64             `json:"id"`
	Mid                   string             `json:"mid"`
	Name                  string             `json:"name"`
	ModelID               string             `json:"model_id"`
	OriginalID            string             `json:"original_id,omitempty"`
	ProviderID            uint64             `json:"provider_id"`
	ProviderName          string             `json:"provider_name"`
	ProviderNameEn        string             `json:"provider_name_en,omitempty"`
	ProviderLogo          string             `json:"provider_logo,omitempty"`
	TypeID                uint64             `json:"type_id"`
	TypeName              string             `json:"type_name"`
	TypeNameEn            string             `json:"type_name_en,omitempty"`
	TypeLogo              string             `json:"type_logo,omitempty"`
	Logo                  string             `json:"logo,omitempty"`
	SortOrder             int                `json:"sort_order"`
	Description           string             `json:"description"`
	DescriptionEn         string             `json:"description_en,omitempty"`
	ModelDescription      string             `json:"model_description,omitempty"`
	ContextLength         int                `json:"context_length,omitempty"`
	FeatureAttributes     string             `json:"feature_attributes,omitempty"`
	FeatureKeys           []string           `json:"feature_keys,omitempty"`
	BindingDiscount       float64            `json:"binding_discount"`
	SiteDiscount          float64            `json:"site_discount"`
	SiteDiscountEnabled   int8               `json:"site_discount_enabled"`
	GlobalDiscount        float64            `json:"global_discount"`
	GlobalDiscountEnabled int8               `json:"global_discount_enabled"`
	BaseSiteDiscount      *float64           `json:"base_site_discount,omitempty"`
	BaseGlobalDiscount    *float64           `json:"base_global_discount,omitempty"`
	ResolutionDiscounts   map[string]float64 `json:"resolution_discounts,omitempty"`
	DiscountSchedule      string             `json:"discount_schedule,omitempty"`
	Billing               any                `json:"billing"`
	BillingInvalid        bool               `json:"billing_invalid"`
	CreatedAt             string             `json:"created_at"`
	Groups                []string           `json:"groups"`
	EffectiveGroupRatios  map[string]float64 `json:"effective_group_ratios,omitempty"`
	VariantCount          int                `json:"variant_count,omitempty"`
	Variants              []MarketplaceModel `json:"variants,omitempty"`
}

// MarketplaceGroup exposes public routing/billing groups and their multiplier in Marketplace responses.
type MarketplaceGroup struct {
	Name        string  `json:"name"`
	DisplayName string  `json:"display_name"`
	Description string  `json:"description,omitempty"`
	Ratio       string  `json:"ratio"`
	RatioNum    float64 `json:"ratio_num"`
	SortOrder   int     `json:"sort_order"`
	IsDefault   bool    `json:"is_default"`
	ModelCount  int     `json:"model_count"`
}

type providerProfile struct {
	ID       uint64
	Name     string
	NameEn   string
	Logo     string
	Aliases  []string
	SortRank int
}

var standardProviderProfiles = []providerProfile{
	{ID: 1, Name: "字节火山", NameEn: "Volcengine", Logo: "volcengine", Aliases: []string{"volcengine", "modelark", "ark", "doubao", "seedance", "seedream", "seed-tts", "seed-audio", "bytedance", "字节", "火山"}, SortRank: 100},
	{ID: 2, Name: "OpenAI", NameEn: "OpenAI", Logo: "openai", Aliases: []string{"openai", "gpt-", "o1", "o3", "o4", "sora", "dall-e", "whisper", "tts-", "text-embedding-3", "text-embedding-ada"}, SortRank: 95},
	{ID: 3, Name: "Anthropic", NameEn: "Anthropic", Logo: "claude", Aliases: []string{"anthropic", "claude"}, SortRank: 90},
	{ID: 4, Name: "Google", NameEn: "Google", Logo: "gemini", Aliases: []string{"google", "gemini", "veo", "imagen", "gemma"}, SortRank: 85},
	{ID: 5, Name: "DeepSeek", NameEn: "DeepSeek", Logo: "deepseek", Aliases: []string{"deepseek"}, SortRank: 80},
	{ID: 6, Name: "阿里百炼", NameEn: "Qwen", Logo: "qwen", Aliases: []string{"ali", "aliyun", "alibabacloud", "bailian", "dashscope", "qwen", "wan", "happywan", "text-embedding-v", "gte-rerank", "百炼", "通义", "阿里"}, SortRank: 75},
	{ID: 7, Name: "快手可灵", NameEn: "Kling", Logo: "kling", Aliases: []string{"kling", "可灵 ai", "可灵", "king"}, SortRank: 70},
	{ID: 8, Name: "MiniMax", NameEn: "MiniMax", Logo: "minimax", Aliases: []string{"minimax", "hailuo", "abab", "海螺"}, SortRank: 65},
	{ID: 9, Name: "Vidu", NameEn: "Vidu", Logo: "vidu", Aliases: []string{"vidu"}, SortRank: 60},
	{ID: 10, Name: "月之暗面", NameEn: "Moonshot", Logo: "kimi", Aliases: []string{"kimi", "moonshot", "月之暗面"}, SortRank: 55},
	{ID: 11, Name: "xAI", NameEn: "xAI", Logo: "grok", Aliases: []string{"xai", "grok"}, SortRank: 50},
	{ID: 12, Name: "智谱 GLM", NameEn: "GLM", Logo: "zai", Aliases: []string{"zhipu", "glm", "chatglm", "cogview", "cogvideo", "zai", "智谱"}, SortRank: 48},
	{ID: 13, Name: "腾讯云", NameEn: "Tencent Cloud", Logo: "tencentcloud", Aliases: []string{"tencent", "qcloud", "hunyuan", "hy-image", "scene-image", "腾讯", "混元"}, SortRank: 46},
	{ID: 14, Name: "即梦AI", NameEn: "Jimeng", Logo: "jimeng", Aliases: []string{"jimeng", "dreamina", "即梦"}, SortRank: 44},
	{ID: 15, Name: "Midjourney", NameEn: "Midjourney", Logo: "midjourney", Aliases: []string{"midjourney", "mj-", "mj_", "niji", "mj "}, SortRank: 42},
	{ID: 16, Name: "MAGI", NameEn: "MAGI", Logo: "magic", Aliases: []string{"magi", "sand.ai"}, SortRank: 40},
	{ID: 17, Name: "Suno", NameEn: "Suno", Logo: "suno", Aliases: []string{"suno", "chirp"}, SortRank: 38},
	{ID: 18, Name: "Flux", NameEn: "Flux", Logo: "flux", Aliases: []string{"flux", "black-forest"}, SortRank: 36},
	{ID: 99, Name: "其他厂商", NameEn: "Other", Logo: "default-model", Aliases: nil, SortRank: 1},
}

type typeProfile struct {
	ID              uint64
	Name            string
	NameEn          string
	Logo            string
	Aliases         []string
	SortRank        int
	DefaultFeatures string
}

var standardTypeProfiles = []typeProfile{
	{
		ID: 1, Name: "聊天", NameEn: "Chat", Logo: "", Aliases: []string{"chat", "llm", "text", "reasoning", "聊天", "对话", "文本"}, SortRank: 100,
		DefaultFeatures: `["理解图片","理解音频","理解视频","理解文件","输入-文字输入","输入-语音输入","输入-视频输入","输出-文字输出"]`,
	},
	{
		ID: 2, Name: "视频", NameEn: "Video", Logo: "", Aliases: []string{"video", "视频"}, SortRank: 90,
		DefaultFeatures: `["全能参考生视频","文生视频","图生视频","首尾帧生视频","编辑视频","延长视频","对口型"]`,
	},
	{
		ID: 3, Name: "图片", NameEn: "Image", Logo: "", Aliases: []string{"image", "img", "picture", "图片", "图像"}, SortRank: 80,
		DefaultFeatures: `["文生图","图文生图","多图文生图","蒙版","坐标框","放大图片"]`,
	},
	{
		ID: 4, Name: "音频", NameEn: "Audio", Logo: "", Aliases: []string{"audio", "speech", "tts", "stt", "music", "音频", "语音"}, SortRank: 70,
		DefaultFeatures: `["语音合成","音频生成"]`,
	},
	{
		ID: 5, Name: "向量", NameEn: "Embedding", Logo: "", Aliases: []string{"embed", "vector", "向量", "嵌入"}, SortRank: 60,
		DefaultFeatures: `["文本向量","多模态向量"]`,
	},
	{
		ID: 6, Name: "排序", NameEn: "Rerank", Logo: "", Aliases: []string{"rerank", "排序", "重排"}, SortRank: 50,
		DefaultFeatures: `["文本重排","多模态重排"]`,
	},
	{
		ID: 7, Name: "封装", NameEn: "Encapsulation", Logo: "", Aliases: []string{"encapsulation", "mediakit", "tool", "封装", "画质增强", "字幕擦除", "媒体工具", "media tools", "media"}, SortRank: 40,
		DefaultFeatures: `["视频画质增强","视频字幕擦除","图像画质增强","图像背景移除"]`,
	},
}

// StandardProviders 返回标准厂商列表（供管理端筛选与模型编辑器使用）。
func StandardProviders() []ClassificationItem {
	out := make([]ClassificationItem, 0, len(standardProviderProfiles))
	for _, p := range standardProviderProfiles {
		isSys := int8(1)
		out = append(out, ClassificationItem{
			ID:        p.ID,
			Name:      p.Name,
			NameEn:    p.NameEn,
			Logo:      p.Logo,
			SortOrder: p.SortRank,
			IsActive:  1,
			IsSystem:  isSys,
		})
	}
	return out
}

// StandardModelTypes 返回标准模型模态分类列表（含 tkeapi 二级功能默认属性）。
func StandardModelTypes() []ClassificationItem {
	out := make([]ClassificationItem, 0, len(standardTypeProfiles))
	for _, t := range standardTypeProfiles {
		out = append(out, ClassificationItem{
			ID:              t.ID,
			Name:            t.Name,
			NameEn:          t.NameEn,
			Logo:            t.Logo,
			SortOrder:       t.SortRank,
			IsActive:        1,
			IsSystem:        1,
			DefaultFeatures: t.DefaultFeatures,
		})
	}
	return out
}

// ParseFeatureAttributes 解析模型或类型保存的 JSON 二级功能标签列表。
func ParseFeatureAttributes(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return []string{}
	}
	var list []string
	if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
		return []string{}
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if t := strings.TrimSpace(item); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// InferModelProviderAndType 根据模型名称与上游线索推断官方服务商、模型类型与默认二级功能属性。
func InferModelProviderAndType(rawVendor, rawCategory, model string) (providerID uint64, providerName string, typeID uint64, typeName string, defaultFeatures string) {
	prov := resolveProvider(rawVendor, model)
	tp := resolveTypeByIDOrHint(0, rawCategory, "", "", model)
	return prov.ID, prov.Name, tp.ID, tp.Name, tp.DefaultFeatures
}

func resolveProvider(rawHint, model string) providerProfile {
	combined := strings.ToLower(strings.TrimSpace(rawHint) + " " + strings.TrimSpace(model))
	for _, p := range standardProviderProfiles {
		for _, alias := range p.Aliases {
			if matchesProviderAlias(combined, alias) {
				return p
			}
		}
	}
	return standardProviderProfiles[len(standardProviderProfiles)-1]
}

func matchesProviderAlias(value, alias string) bool {
	switch alias {
	case "tts-":
		// A family prefix like tts-1, not a capability in minimax-tts-1.
		return strings.HasPrefix(value, alias) || strings.Contains(value, "/tts-") || strings.Contains(value, " tts-")
	case "ark", "king", "ali", "wan", "o1", "o3", "o4":
		// Only accept short aliases at word starts (veo3, thinking, quality).
		for {
			before, rest, ok := strings.Cut(value, alias)
			if !ok {
				return false
			}
			if len(before) == 0 || before[len(before)-1] < 'a' || before[len(before)-1] > 'z' {
				return true
			}
			value = rest
		}
	default:
		return strings.Contains(value, alias)
	}
}

// IsTranscriptionModel identifies recognition models before the generic
// speech synthesis and chat defaults are applied during catalog import.
func IsTranscriptionModel(model string) bool {
	m := strings.ToLower(model)
	return strings.Contains(m, "whisper") || strings.Contains(m, "transcri") ||
		strings.Contains(m, "asr") || strings.Contains(m, "语音识别") ||
		strings.Contains(m, "语音转文字") || strings.Contains(m, "录音转文字") || strings.Contains(m, "语音转写")
}

func resolveType(rawCategory, billingType, billingRule, model string) typeProfile {
	combined := strings.ToLower(strings.TrimSpace(rawCategory) + " " + strings.TrimSpace(billingRule) + " " + strings.TrimSpace(model))
	if strings.Contains(combined, "enhance-video") ||
		strings.Contains(combined, "erase-video-subtitle") ||
		strings.Contains(combined, "volc_image_enhance") ||
		strings.Contains(combined, "volc_image_remove_bg") ||
		strings.Contains(combined, "enhance-image") ||
		strings.Contains(combined, "remove-image-background") ||
		strings.Contains(combined, "媒体工具") ||
		strings.Contains(combined, "media tools") ||
		strings.Contains(combined, "封装") {
		return standardTypeProfiles[6]
	}
	if billingType == pricing.BillingTypeDuration ||
		strings.Contains(combined, "video") ||
		strings.Contains(combined, "seedance") ||
		strings.Contains(combined, "kling") ||
		strings.Contains(combined, "vidu") ||
		strings.Contains(combined, "sora") ||
		strings.Contains(combined, "veo") ||
		strings.Contains(combined, "hailuo") ||
		strings.Contains(combined, "wan-") ||
		strings.Contains(combined, "wan2") ||
		strings.Contains(combined, "wan3") ||
		strings.Contains(combined, "happywan") ||
		strings.Contains(combined, "cogvideo") ||
		strings.Contains(combined, "hunyuan-video") ||
		strings.Contains(combined, "magi") {
		return standardTypeProfiles[1]
	}
	if strings.Contains(combined, "image") ||
		strings.Contains(combined, "seedream") ||
		strings.Contains(combined, "dall-e") ||
		strings.Contains(combined, "gpt_billing") ||
		strings.Contains(combined, "per_image") ||
		strings.Contains(combined, "midjourney") ||
		strings.Contains(combined, "flux") ||
		strings.Contains(combined, "imagen") ||
		strings.Contains(combined, "hunyuan-image") ||
		strings.Contains(combined, "hy-image") ||
		strings.Contains(combined, "scene-image") ||
		strings.Contains(combined, "qwen-image") ||
		strings.Contains(combined, "cogview") ||
		strings.Contains(combined, "kolors") ||
		strings.Contains(combined, "jimeng-image") ||
		strings.Contains(combined, "wanx") {
		return standardTypeProfiles[2]
	}
	if strings.Contains(combined, "audio") ||
		strings.Contains(combined, "speech") ||
		strings.Contains(combined, "tts") ||
		IsTranscriptionModel(combined) ||
		strings.Contains(combined, "characters") ||
		strings.Contains(combined, "seed-audio") ||
		strings.Contains(combined, "volc_audio_gen") ||
		strings.Contains(combined, "cosyvoice") ||
		strings.Contains(combined, "minimax-speech") ||
		strings.Contains(combined, "suno") {
		return standardTypeProfiles[3]
	}
	if strings.Contains(combined, "embed") || strings.Contains(combined, "bge-") {
		return standardTypeProfiles[4]
	}
	if strings.Contains(combined, "rerank") {
		return standardTypeProfiles[5]
	}
	return standardTypeProfiles[0]
}

type modelMetaRow struct {
	Model         string `gorm:"column:model;primaryKey"`
	Vendor        string `gorm:"column:vendor"`
	Category      string `gorm:"column:category"`
	Tags          string `gorm:"column:tags"`
	Description   string `gorm:"column:description"`
	ContextLength int    `gorm:"column:context_length"`
	Icon          string `gorm:"column:icon"`
}

func (modelMetaRow) TableName() string { return "model_meta" }

type marketplaceClassRow struct {
	ID        uint64 `gorm:"column:id"`
	Kind      string `gorm:"column:kind"`
	Name      string `gorm:"column:name"`
	NameEn    string `gorm:"column:name_en"`
	Logo      string `gorm:"column:logo"`
	SortOrder int    `gorm:"column:sort_order"`
	IsActive  int8   `gorm:"column:is_active"`
}

func (marketplaceClassRow) TableName() string { return "model_classifications" }

func billingDTOFromRule(rule *pricing.BillingRule) map[string]any {
	if rule == nil {
		return nil
	}
	return map[string]any{
		"billing_type":               rule.BillingType,
		"billing_rule":               rule.BillingRule,
		"pricing_type":               rule.PricingType,
		"prompt_rate":                rule.PromptRate,
		"completion_rate":            rule.CompletionRate,
		"cached_rate":                rule.CachedRate,
		"claude_cache_creation_rate": rule.ClaudeCacheCreationRate,
		"claude_cache_read_rate":     rule.ClaudeCacheReadRate,
		"fixed_rate":                 rule.FixedRate,
		"duration_rate":              rule.DurationRate,
		"pricing_tiers":              cmp.Or(strings.TrimSpace(rule.PricingTiers), "[]"),
		"extended_config":            cmp.Or(strings.TrimSpace(rule.ExtendedConfig), "{}"),
	}
}

func billingDTOFromPrice(p *relay.ModelPrice) map[string]any {
	if p == nil {
		return nil
	}
	fixed := func(rule string, rate decimal.Decimal) map[string]any {
		return map[string]any{
			"billing_type":  pricing.BillingTypeRequests,
			"billing_rule":  rule,
			"pricing_type":  "fixed",
			"fixed_rate":    rate,
			"pricing_tiers": "[]",
		}
	}
	switch {
	case p.PerCallUSD.IsPositive():
		return fixed("fixed", p.PerCallUSD)
	case p.ImageUSD.IsPositive():
		return fixed("per_image", p.ImageUSD)
	case p.TTSPer1KChars.IsPositive():
		// Legacy prices are per 1,000 characters, but the public characters
		// rule uses 10,000. Convert only the display value.
		return fixed("characters", p.TTSPer1KChars.Mul(decimal.NewFromInt(10)))
	case p.TranscriptionPerCall.IsPositive():
		return fixed("fixed", p.TranscriptionPerCall)
	}
	return map[string]any{
		"billing_type":    pricing.BillingTypeTokens,
		"billing_rule":    "standard",
		"pricing_type":    "standard",
		"prompt_rate":     p.InputUSDPer1M,
		"completion_rate": p.OutputUSDPer1M,
		"cached_rate":     p.CachedInputUSDPer1M,
		"pricing_tiers":   "[]",
	}
}

func isMissingSchemaError(err error) bool {
	if err == nil {
		return false
	}
	if IsMissingTable(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such column") ||
		strings.Contains(msg, "unknown column") ||
		(strings.Contains(msg, "column") && strings.Contains(msg, "does not exist")) ||
		strings.Contains(msg, "42703")
}

func resolveProviderByIDOrHint(id uint64, rawHint, model string) providerProfile {
	if id > 0 {
		for _, p := range standardProviderProfiles {
			if p.ID == id {
				return p
			}
		}
	}
	return resolveProvider(rawHint, model)
}

func resolveTypeByIDOrHint(id uint64, rawCategory, billingType, billingRule, model string) typeProfile {
	if id > 0 {
		for _, t := range standardTypeProfiles {
			if t.ID == id {
				return t
			}
		}
	}
	// Public examples use this category to select an endpoint. Keep explicit
	// metadata and dedicated rules ahead of broad provider and duration hints.
	category := strings.ToLower(strings.TrimSpace(rawCategory))
	for _, t := range standardTypeProfiles {
		if strings.EqualFold(t.NameEn, category) || slices.Contains(t.Aliases, category) {
			return t
		}
	}
	switch billingRule {
	case "volc_enhance_cascade":
		return standardTypeProfiles[6]
	case "characters", "volc_audio_gen":
		return standardTypeProfiles[3]
	case "per_image", "image_resolution", "image_resolution_io", "image_size_pixel", "vidu_image", "volc_seedream_pro", "gpt_billing":
		return standardTypeProfiles[2]
	}
	name := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(name, "rerank") {
		return standardTypeProfiles[5]
	}
	fallback := resolveType(rawCategory, billingType, billingRule, model)
	if fallback.ID == standardTypeProfiles[1].ID && billingType != pricing.BillingTypeDuration &&
		!strings.Contains(name, "video") && !strings.Contains(name, "i2v") &&
		(strings.Contains(name, "-image") || strings.Contains(name, "-img") ||
			strings.Contains(name, "-t2i") || strings.Contains(name, "-i2i")) {
		return standardTypeProfiles[2]
	}
	return fallback
}

type marketplaceDiscountSlot struct {
	Start          string   `json:"start"`
	End            string   `json:"end"`
	SiteDiscount   *float64 `json:"site_discount"`
	GlobalDiscount *float64 `json:"global_discount"`
	Days           []int    `json:"days"`
	AllDay         bool     `json:"all_day"`
}

type marketplaceLimitedDiscount struct {
	Enabled             bool               `json:"enabled"`
	Discount            *float64           `json:"discount"`
	SiteDiscount        *float64           `json:"site_discount"`
	EndAt               string             `json:"end_at"`
	ResolutionDiscounts map[string]float64 `json:"resolution_discounts"`
}

type marketplaceDiscountSchedule struct {
	Enabled bool                        `json:"enabled"`
	EndAt   string                      `json:"end_at"`
	Slots   []marketplaceDiscountSlot   `json:"slots"`
	Limited *marketplaceLimitedDiscount `json:"limited"`
}

func isValidMarketplaceDiscount(v float64) bool {
	return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func parseMarketplaceScheduleEnd(raw string, loc *time.Location) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, trimmed, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func normalizeMarketplaceResolutionKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	allDigits := true
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return s + "p"
	}
	return s
}

func parseMarketplaceClockMinutes(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	parts := strings.Split(trimmed, ":")
	if len(parts) < 2 {
		return 0, false
	}
	h, errH := strconv.Atoi(strings.TrimSpace(parts[0]))
	m, errM := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errH != nil || errM != nil || h < 0 || h > 24 || m < 0 || m >= 60 {
		return 0, false
	}
	return h*60 + m, true
}

func marketplaceWeekdayMatches(days []int, targetDay int) bool {
	if len(days) == 0 {
		return true
	}
	for _, d := range days {
		norm := d
		if norm == 0 {
			norm = 7
		}
		if norm == targetDay {
			return true
		}
	}
	return false
}

func findMatchingMarketplaceSlot(slots []marketplaceDiscountSlot, curMinutes, weekday int) *marketplaceDiscountSlot {
	prevDay := weekday - 1
	if prevDay < 1 {
		prevDay = 7
	}
	for i := range slots {
		s := &slots[i]
		if s.AllDay {
			continue
		}
		startMin, okStart := parseMarketplaceClockMinutes(s.Start)
		endMin, okEnd := parseMarketplaceClockMinutes(s.End)
		if !okStart || !okEnd || startMin == endMin {
			continue
		}
		if startMin > endMin {
			if (curMinutes >= startMin && marketplaceWeekdayMatches(s.Days, weekday)) ||
				(curMinutes < endMin && marketplaceWeekdayMatches(s.Days, prevDay)) {
				return s
			}
		} else if curMinutes >= startMin && curMinutes < endMin && marketplaceWeekdayMatches(s.Days, weekday) {
			return s
		}
	}
	for i := range slots {
		s := &slots[i]
		if !s.AllDay {
			continue
		}
		if marketplaceWeekdayMatches(s.Days, weekday) {
			return s
		}
	}
	return nil
}

func evaluateMarketplaceDiscount(
	siteDisc, globalDisc float64,
	siteEn, globalEn int8,
	scheduleRaw string,
	now time.Time,
) (effSite, effGlobal float64, effSiteEn int8, baseSite, baseGlobal *float64, resDiscounts map[string]float64, outSchedule string) {
	effSite = siteDisc
	effGlobal = globalDisc
	effSiteEn = siteEn
	outSchedule = scheduleRaw

	// Normalize legacy SiteDiscount=1, SiteDiscountEnabled=1 floor so it never suppresses active GlobalDiscount < 1.
	if globalEn == 1 && effGlobal < 1.0-1e-9 && effSiteEn == 1 && effSite >= 1.0-1e-9 {
		effSiteEn = 0
	}

	trimmed := strings.TrimSpace(scheduleRaw)
	if trimmed == "" || trimmed == "{}" {
		return
	}
	var sched marketplaceDiscountSchedule
	if err := json.Unmarshal([]byte(trimmed), &sched); err != nil {
		return
	}

	cstLoc := time.FixedZone("CST", 8*3600)
	nowCST := now.In(cstLoc)

	if sched.Limited != nil && sched.Limited.Enabled {
		limitedActive := true
		if endRaw := strings.TrimSpace(sched.Limited.EndAt); endRaw != "" {
			endTime, ok := parseMarketplaceScheduleEnd(endRaw, cstLoc)
			if !ok || !nowCST.Before(endTime) {
				limitedActive = false
			}
		}
		if limitedActive && globalEn == 1 {
			bs, bg := effSite, effGlobal
			baseSite, baseGlobal = &bs, &bg
			if len(sched.Limited.ResolutionDiscounts) > 0 {
				resMap := make(map[string]float64, len(sched.Limited.ResolutionDiscounts))
				minRate := 0.0
				foundMin := false
				for k, rate := range sched.Limited.ResolutionDiscounts {
					nk := normalizeMarketplaceResolutionKey(k)
					if nk == "" || !isValidMarketplaceDiscount(rate) {
						continue
					}
					resMap[nk] = rate
					if !foundMin || rate < minRate {
						minRate = rate
						foundMin = true
					}
				}
				if foundMin {
					effGlobal = minRate
				}
				if len(resMap) > 0 {
					resDiscounts = resMap
				}
			} else if sched.Limited.Discount != nil && isValidMarketplaceDiscount(*sched.Limited.Discount) {
				effGlobal = *sched.Limited.Discount
			}
			if effSiteEn == 1 {
				candSite := effSite
				if sched.Limited.SiteDiscount != nil && isValidMarketplaceDiscount(*sched.Limited.SiteDiscount) {
					candSite = *sched.Limited.SiteDiscount
				}
				effSite = min(candSite, effGlobal)
			}
		}
		return
	}

	if sched.Enabled && strings.TrimSpace(sched.EndAt) != "" {
		if endTime, ok := parseMarketplaceScheduleEnd(sched.EndAt, cstLoc); !ok || !nowCST.Before(endTime) {
			outSchedule = ""
			return
		}
	}
	if !sched.Enabled || len(sched.Slots) == 0 || globalEn != 1 {
		return
	}
	wd := int(nowCST.Weekday())
	if wd == 0 {
		wd = 7
	}
	curMin := nowCST.Hour()*60 + nowCST.Minute()
	slot := findMatchingMarketplaceSlot(sched.Slots, curMin, wd)
	if slot == nil {
		return
	}
	bs, bg := effSite, effGlobal
	baseSite, baseGlobal = &bs, &bg
	if effSiteEn == 1 && slot.SiteDiscount != nil && isValidMarketplaceDiscount(*slot.SiteDiscount) {
		effSite = *slot.SiteDiscount
	}
	if slot.GlobalDiscount != nil && isValidMarketplaceDiscount(*slot.GlobalDiscount) {
		effGlobal = *slot.GlobalDiscount
	}
	return
}

// BuildPublicMarketplace 实时聚合已上架模型、billing_rules / model_prices 与元数据，
// 生成符合前端 ModelMarketplace.tsx 规范且严格隐藏内部渠道隐私字段的公开清单。
func BuildPublicMarketplace(ctx context.Context, db *gorm.DB) (map[string]any, error) {
	if db == nil {
		return map[string]any{
			"enabled":         true,
			"models":          []MarketplaceModel{},
			"grouped_models":  []MarketplaceModel{},
			"groups":          []MarketplaceGroup{},
			"providers":       []ClassificationItem{},
			"types":           []ClassificationItem{},
			"trending_config": defaultTrendingConfig(),
		}, nil
	}

	var bindings []pricing.ModelRuleBinding
	if err := db.WithContext(ctx).Order("sort_order DESC, model ASC").Find(&bindings).Error; err != nil && !IsMissingTable(err) {
		return nil, fmt.Errorf("load model_rule_bindings: %w", err)
	}

	var rules []pricing.BillingRule
	if err := db.WithContext(ctx).Where("is_active = 1").Find(&rules).Error; err != nil && !IsMissingTable(err) {
		return nil, fmt.Errorf("load billing_rules: %w", err)
	}
	ruleByID := make(map[uint64]pricing.BillingRule, len(rules))
	for _, r := range rules {
		ruleByID[r.ID] = r
	}

	var prices []relay.ModelPrice
	if err := db.WithContext(ctx).Order("model ASC").Find(&prices).Error; err != nil && !IsMissingTable(err) {
		return nil, fmt.Errorf("load model_prices: %w", err)
	}
	priceByModel := make(map[string]relay.ModelPrice, len(prices))
	for _, p := range prices {
		priceByModel[p.Model] = p
	}

	var metas []modelMetaRow
	if err := db.WithContext(ctx).Find(&metas).Error; err != nil && !IsMissingTable(err) {
		return nil, fmt.Errorf("load model_meta: %w", err)
	}
	metaByModel := make(map[string]modelMetaRow, len(metas))
	for _, m := range metas {
		metaByModel[m.Model] = m
	}

	dbProvByID := make(map[uint64]ClassificationItem)
	dbProvByName := make(map[string]ClassificationItem)
	dbTypeByID := make(map[uint64]ClassificationItem)
	var classRows []marketplaceClassRow
	if err := db.WithContext(ctx).Where("is_active = 1 AND kind IN ?", []string{"provider", "type"}).Find(&classRows).Error; err != nil && !IsMissingTable(err) {
		return nil, fmt.Errorf("load model_classifications: %w", err)
	}
	for _, r := range classRows {
		ci := ClassificationItem{
			ID:        r.ID,
			Name:      r.Name,
			NameEn:    r.NameEn,
			Logo:      r.Logo,
			SortOrder: r.SortOrder,
			IsActive:  r.IsActive,
		}
		if r.Kind == "provider" {
			dbProvByID[r.ID] = ci
			if k := strings.ToLower(strings.TrimSpace(r.Name)); k != "" {
				dbProvByName[k] = ci
			}
		} else if r.Kind == "type" {
			dbTypeByID[r.ID] = ci
		}
	}

	iconVersions := map[string]string{}
	var verSetting struct {
		Value string `gorm:"column:value"`
	}
	if err := db.WithContext(ctx).Table("ext_settings").Select("value").Where("name = ?", "v1_site_icons_versions_json").Take(&verSetting).Error; err == nil {
		if strings.TrimSpace(verSetting.Value) != "" {
			_ = json.Unmarshal([]byte(verSetting.Value), &iconVersions)
		}
	}
	if iconVersions == nil {
		iconVersions = map[string]string{}
	}

	// Load active public routing groups without exposing private groups or internal channels.
	type rawGroupRow struct {
		Name        string          `gorm:"column:name"`
		DisplayName string          `gorm:"column:display_name"`
		Description string          `gorm:"column:description"`
		Ratio       decimal.Decimal `gorm:"column:ratio"`
		IsPublic    int8            `gorm:"column:is_public"`
		Status      int8            `gorm:"column:status"`
		SortOrder   int             `gorm:"column:sort_order"`
	}
	var rawGroups []rawGroupRow
	if err := db.WithContext(ctx).Table("group_ratios").
		Select("name, display_name, description, ratio, is_public, status, sort_order").
		Where("status = 1 AND is_public = 1").
		Order("sort_order DESC, name ASC").
		Scan(&rawGroups).Error; err != nil {
		if isMissingSchemaError(err) {
			var legacyGroups []struct {
				Name  string          `gorm:"column:name"`
				Ratio decimal.Decimal `gorm:"column:ratio"`
			}
			if lerr := db.WithContext(ctx).Table("group_ratios").Select("name, ratio").Order("name ASC").Scan(&legacyGroups).Error; lerr == nil {
				for _, lg := range legacyGroups {
					rawGroups = append(rawGroups, rawGroupRow{
						Name: lg.Name, DisplayName: lg.Name, Ratio: lg.Ratio, IsPublic: 1, Status: 1,
					})
				}
			}
		}
	}
	publicGroups := make(map[string]MarketplaceGroup, len(rawGroups)+1)
	publicGroupRatios := make(map[string]decimal.Decimal, len(rawGroups))
	for _, rg := range rawGroups {
		base := rg.Ratio
		if !base.IsPositive() {
			base = decimal.NewFromInt(1)
		}
		publicGroupRatios[rg.Name] = base
		rNum, _ := base.Float64()
		publicGroups[rg.Name] = MarketplaceGroup{
			Name:        rg.Name,
			DisplayName: cmp.Or(strings.TrimSpace(rg.DisplayName), rg.Name),
			Description: rg.Description,
			Ratio:       rg.Ratio.String(),
			RatioNum:    rNum,
			SortOrder:   rg.SortOrder,
			IsDefault:   rg.Name == "default",
		}
	}
	if _, ok := publicGroups["default"]; !ok {
		publicGroups["default"] = MarketplaceGroup{
			Name:        "default",
			DisplayName: "默认分组",
			Description: "平台标准默认路由分组",
			Ratio:       "1",
			RatioNum:    1,
			SortOrder:   100,
			IsDefault:   true,
		}
	}

	// Match relay.groupRatio without a query per model. Only send the combined
	// factor for a published variant's own visible, active groups.
	type groupModel struct{ group, model string }
	groupOverrides := make(map[groupModel]float64)
	if len(publicGroupRatios) > 0 {
		var rows []struct {
			GroupName string
			Model     string
			Ratio     decimal.Decimal
		}
		err := db.WithContext(ctx).Table("model_group_ratios").Select("group_name, model, ratio").
			Where("ratio > 0 AND ratio <> 1").Scan(&rows).Error
		if err != nil && !isMissingSchemaError(err) {
			return nil, fmt.Errorf("load model_group_ratios: %w", err)
		}
		for _, row := range rows {
			if base, public := publicGroupRatios[row.GroupName]; public {
				groupOverrides[groupModel{row.GroupName, row.Model}], _ = base.Mul(row.Ratio).Float64()
			}
		}
	}

	chGroupsByID := make(map[uint64][]string)
	var cgRows []relay.ChannelGroupMeta
	if err := db.WithContext(ctx).Table("channel_groups").Select("channel_id, group_name").Where("status = 1").Find(&cgRows).Error; err == nil {
		for _, cg := range cgRows {
			if g := strings.TrimSpace(cg.GroupName); g != "" {
				chGroupsByID[cg.ChannelID] = append(chGroupsByID[cg.ChannelID], g)
			}
		}
	}

	chModelsByID := make(map[uint64][]string)
	var cmRows []relay.ChannelModelMeta
	if err := db.WithContext(ctx).Table("channel_models").Select("channel_id, model, enabled").Where("enabled = 1").Find(&cmRows).Error; err == nil {
		for _, cm := range cmRows {
			if m := strings.TrimSpace(cm.Model); m != "" {
				chModelsByID[cm.ChannelID] = append(chModelsByID[cm.ChannelID], m)
			}
		}
	}

	// Only check whether active public channels serve a model and which public groups contain it;
	// never expose channel_id / channel_name / base_url / upstream_cost_ratio.
	var channels []relay.Channel
	chErr := db.WithContext(ctx).
		Select("id, provider, models, user_groups_csv, status, owner_org_id").
		Where("status = 1 AND owner_org_id = 0").
		Find(&channels).Error
	if chErr != nil && isMissingSchemaError(chErr) {
		chErr = db.WithContext(ctx).
			Select("id, provider, models, status, owner_org_id").
			Where("status = 1 AND owner_org_id = 0").
			Find(&channels).Error
	}
	if chErr != nil && !IsMissingTable(chErr) {
		return nil, fmt.Errorf("load channels: %w", chErr)
	}
	servedProviderHint := make(map[string]string)
	modelPublicGroupSet := make(map[string]map[string]bool)
	for _, ch := range channels {
		cGroups := chGroupsByID[ch.ID]
		if len(cGroups) == 0 && strings.TrimSpace(ch.UserGroupsCSV) != "" {
			for g := range strings.SplitSeq(ch.UserGroupsCSV, ",") {
				if tg := strings.TrimSpace(g); tg != "" {
					cGroups = append(cGroups, tg)
				}
			}
		}
		if len(cGroups) == 0 {
			cGroups = []string{"default"}
		}
		activePublicForCh := make([]string, 0, len(cGroups))
		for _, g := range cGroups {
			if _, ok := publicGroups[g]; ok {
				activePublicForCh = append(activePublicForCh, g)
			}
		}

		cModels := chModelsByID[ch.ID]
		if len(cModels) == 0 {
			for m := range strings.SplitSeq(ch.Models, ",") {
				if tm := strings.TrimSpace(m); tm != "" {
					cModels = append(cModels, tm)
				}
			}
		}
		for _, m := range cModels {
			if _, exists := servedProviderHint[m]; !exists {
				servedProviderHint[m] = ch.Provider
			}
			if len(activePublicForCh) > 0 {
				gm := modelPublicGroupSet[m]
				if gm == nil {
					gm = make(map[string]bool)
					modelPublicGroupSet[m] = gm
				}
				for _, g := range activePublicForCh {
					gm[g] = true
				}
			}
		}
	}

	bindingByModel := make(map[string]pricing.ModelRuleBinding, len(bindings))
	for _, b := range bindings {
		bindingByModel[b.Model] = b
	}

	seenModels := make(map[string]struct{}, len(bindings)+len(prices))
	orderedNames := make([]string, 0, len(bindings)+len(prices))
	for _, b := range bindings {
		if b.IsActive == 1 && b.IsListed == 1 {
			seenModels[b.Model] = struct{}{}
			orderedNames = append(orderedNames, b.Model)
		} else {
			seenModels[b.Model] = struct{}{}
		}
	}
	for _, p := range prices {
		if _, ok := seenModels[p.Model]; ok {
			continue
		}
		// Unbound legacy model_prices are visible only when backed by an active public channel.
		if _, served := servedProviderHint[p.Model]; served {
			seenModels[p.Model] = struct{}{}
			orderedNames = append(orderedNames, p.Model)
		}
	}

	outModels := make([]MarketplaceModel, 0, len(orderedNames))
	usedProviders := make(map[uint64]ClassificationItem)
	usedTypes := make(map[uint64]ClassificationItem)
	groupModelCount := make(map[string]int)

	now := time.Now()
	nowStr := now.UTC().Format(time.RFC3339)
	for idx, modelName := range orderedNames {
		b, hasBinding := bindingByModel[modelName]
		meta := metaByModel[modelName]

		var billingObj map[string]any
		billingInvalid := false
		// Public rule factor only. Legacy model_prices do not apply it.
		// Keep campaign fields below for older clients.
		bindingDiscount := 1.0
		billingType, billingRuleName := "", ""
		typeIDVal := b.TypeID
		category := meta.Category
		legacyAudioFeature := ""
		if hasBinding && b.BillingRuleID > 0 {
			if rule, ok := ruleByID[b.BillingRuleID]; ok {
				billingObj = billingDTOFromRule(&rule)
				bindingDiscount, _ = b.EffectiveDiscount().Float64()
				billingType = rule.BillingType
				billingRuleName = rule.BillingRule
				if typeIDVal == 0 && rule.TypeID != nil {
					typeIDVal = *rule.TypeID
				}
			} else {
				billingInvalid = true
			}
		} else if p, hasPrice := priceByModel[modelName]; hasPrice {
			billingObj = billingDTOFromPrice(&p)
			billingType, _ = billingObj["billing_type"].(string)
			billingRuleName, _ = billingObj["billing_rule"].(string)
			if billingRuleName == "characters" {
				legacyAudioFeature = "语音合成"
			} else if billingRuleName == "fixed" && !p.PerCallUSD.IsPositive() && p.TranscriptionPerCall.IsPositive() {
				legacyAudioFeature = "语音识别"
			}
			if legacyAudioFeature != "" {
				category = cmp.Or(strings.TrimSpace(category), "audio")
			}
		} else {
			billingInvalid = true
		}

		provHint := cmp.Or(meta.Vendor, servedProviderHint[modelName])
		provIDVal := b.ProviderID
		var provItem ClassificationItem
		if provIDVal > 0 {
			if ci, ok := dbProvByID[provIDVal]; ok {
				provItem = ci
			}
		}
		if provItem.ID == 0 && provHint != "" {
			if ci, ok := dbProvByName[strings.ToLower(strings.TrimSpace(provHint))]; ok {
				provItem = ci
			}
		}
		if provItem.ID == 0 {
			prov := resolveProviderByIDOrHint(provIDVal, provHint, modelName)
			provItem = ClassificationItem{
				ID:        prov.ID,
				Name:      prov.Name,
				NameEn:    prov.NameEn,
				Logo:      prov.Logo,
				SortOrder: prov.SortRank,
				IsActive:  1,
			}
		}

		var typeItem ClassificationItem
		if typeIDVal > 0 {
			if ci, ok := dbTypeByID[typeIDVal]; ok {
				typeItem = ci
			}
		}
		if typeItem.ID == 0 {
			tp := resolveTypeByIDOrHint(typeIDVal, category, billingType, billingRuleName, modelName)
			typeItem = ClassificationItem{
				ID:        tp.ID,
				Name:      tp.Name,
				NameEn:    tp.NameEn,
				Logo:      tp.Logo,
				SortOrder: tp.SortRank,
				IsActive:  1,
			}
		}

		usedProviders[provItem.ID] = provItem
		usedTypes[typeItem.ID] = typeItem

		displayName := modelName
		sortOrder := 0
		siteDisc := 1.0
		siteDiscEn := int8(0)
		globalDisc := 1.0
		globalDiscEn := int8(0)
		discSched := ""
		createdAt := nowStr
		cardID := uint64(idx + 1)
		cardMid := "m-" + strconv.Itoa(idx+1)
		origID := modelName
		featAttrs := ""
		var featKeys []string
		if hasBinding {
			displayName = cmp.Or(strings.TrimSpace(b.DisplayName), modelName)
			sortOrder = b.SortOrder
			if b.UID > 0 {
				cardID = b.UID
			}
			if strings.TrimSpace(b.Mid) != "" {
				cardMid = strings.TrimSpace(b.Mid)
			}
			origID = cmp.Or(strings.TrimSpace(b.OriginalID), modelName)
			featAttrs = b.FeatureAttributes
			featKeys = ParseFeatureAttributes(b.FeatureAttributes)
			if b.SiteDiscount.IsPositive() {
				if v, _ := b.SiteDiscount.Float64(); isValidMarketplaceDiscount(v) {
					siteDisc = v
				}
			}
			siteDiscEn = b.SiteDiscountEnabled
			if b.GlobalDiscount.IsPositive() {
				if v, _ := b.GlobalDiscount.Float64(); isValidMarketplaceDiscount(v) {
					globalDisc = v
				}
			}
			globalDiscEn = b.GlobalDiscountEnabled
			discSched = b.DiscountSchedule
			if !b.CreatedAt.IsZero() {
				createdAt = b.CreatedAt.UTC().Format(time.RFC3339)
			}
		}

		if len(featKeys) == 0 && legacyAudioFeature != "" && strings.EqualFold(typeItem.NameEn, "Audio") {
			featKeys = []string{legacyAudioFeature}
		}

		effSite, effGlobal, effSiteEn, baseSite, baseGlobal, resDiscounts, outSched := evaluateMarketplaceDiscount(
			siteDisc,
			globalDisc,
			siteDiscEn,
			globalDiscEn,
			discSched,
			now,
		)

		cardGroups := make([]string, 0, len(modelPublicGroupSet[modelName])+1)
		for g := range modelPublicGroupSet[modelName] {
			cardGroups = append(cardGroups, g)
			groupModelCount[g]++
		}
		if len(cardGroups) == 0 {
			if _, ok := publicGroups["default"]; ok {
				cardGroups = append(cardGroups, "default")
				groupModelCount["default"]++
			}
		}
		slices.SortFunc(cardGroups, func(a, b string) int {
			if c := cmp.Compare(publicGroups[b].SortOrder, publicGroups[a].SortOrder); c != 0 {
				return c
			}
			return cmp.Compare(a, b)
		})

		var effectiveGroupRatios map[string]float64
		for _, group := range cardGroups {
			if ratio, ok := groupOverrides[groupModel{group, modelName}]; ok {
				if effectiveGroupRatios == nil {
					effectiveGroupRatios = make(map[string]float64)
				}
				effectiveGroupRatios[group] = ratio
			}
		}
		logo := cmp.Or(strings.TrimSpace(meta.Icon), provItem.Logo)
		outModels = append(outModels, MarketplaceModel{
			ID:                    cardID,
			Mid:                   cardMid,
			Name:                  displayName,
			ModelID:               modelName,
			OriginalID:            origID,
			ProviderID:            provItem.ID,
			ProviderName:          provItem.Name,
			ProviderNameEn:        provItem.NameEn,
			ProviderLogo:          provItem.Logo,
			TypeID:                typeItem.ID,
			TypeName:              typeItem.Name,
			TypeNameEn:            typeItem.NameEn,
			TypeLogo:              typeItem.Logo,
			Logo:                  logo,
			SortOrder:             sortOrder,
			Description:           meta.Description,
			ModelDescription:      meta.Description,
			ContextLength:         max(0, meta.ContextLength),
			FeatureAttributes:     featAttrs,
			FeatureKeys:           featKeys,
			BindingDiscount:       bindingDiscount,
			SiteDiscount:          effSite,
			SiteDiscountEnabled:   effSiteEn,
			GlobalDiscount:        effGlobal,
			GlobalDiscountEnabled: globalDiscEn,
			BaseSiteDiscount:      baseSite,
			BaseGlobalDiscount:    baseGlobal,
			ResolutionDiscounts:   resDiscounts,
			DiscountSchedule:      outSched,
			Billing:               billingObj,
			BillingInvalid:        billingInvalid,
			CreatedAt:             createdAt,
			Groups:                cardGroups,
			EffectiveGroupRatios:  effectiveGroupRatios,
		})
	}

	slices.SortFunc(outModels, func(a, b MarketplaceModel) int {
		if c := cmp.Compare(b.SortOrder, a.SortOrder); c != 0 {
			return c
		}
		return cmp.Compare(a.ModelID, b.ModelID)
	})

	providersList := make([]ClassificationItem, 0, len(usedProviders))
	for _, p := range usedProviders {
		providersList = append(providersList, p)
	}
	slices.SortFunc(providersList, func(a, b ClassificationItem) int {
		if c := cmp.Compare(b.SortOrder, a.SortOrder); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	typesList := make([]ClassificationItem, 0, len(usedTypes))
	for _, t := range usedTypes {
		typesList = append(typesList, t)
	}
	slices.SortFunc(typesList, func(a, b ClassificationItem) int {
		if c := cmp.Compare(b.SortOrder, a.SortOrder); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	groupsList := make([]MarketplaceGroup, 0, len(publicGroups))
	for _, g := range publicGroups {
		g.ModelCount = groupModelCount[g.Name]
		groupsList = append(groupsList, g)
	}
	slices.SortFunc(groupsList, func(a, b MarketplaceGroup) int {
		if c := cmp.Compare(b.SortOrder, a.SortOrder); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})

	type familyKey struct {
		orig   string
		typeID uint64
	}
	familyOrder := make([]familyKey, 0, len(outModels))
	familyVariants := make(map[familyKey][]MarketplaceModel, len(outModels))
	for _, m := range outModels {
		fk := familyKey{orig: cmp.Or(m.OriginalID, m.ModelID), typeID: m.TypeID}
		if _, exists := familyVariants[fk]; !exists {
			familyOrder = append(familyOrder, fk)
		}
		familyVariants[fk] = append(familyVariants[fk], m)
	}
	grouped := make([]MarketplaceModel, 0, len(familyOrder))
	for _, fk := range familyOrder {
		variants := familyVariants[fk]
		item := variants[0]
		item.VariantCount = len(variants)
		item.Variants = variants
		if len(variants) > 1 {
			unionMap := make(map[string]bool)
			for _, v := range variants {
				// Only advertise a shared window when all visible variants agree.
				if v.ContextLength != item.ContextLength {
					item.ContextLength = 0
				}
				for _, g := range v.Groups {
					unionMap[g] = true
				}
			}
			union := make([]string, 0, len(unionMap))
			for g := range unionMap {
				union = append(union, g)
			}
			slices.SortFunc(union, func(a, b string) int {
				if c := cmp.Compare(publicGroups[b].SortOrder, publicGroups[a].SortOrder); c != 0 {
					return c
				}
				return cmp.Compare(a, b)
			})
			item.Groups = union
		}
		grouped = append(grouped, item)
	}

	return map[string]any{
		"enabled":         true,
		"models":          outModels,
		"grouped_models":  grouped,
		"groups":          groupsList,
		"providers":       providersList,
		"types":           typesList,
		"total":           len(outModels),
		"group_total":     len(grouped),
		"trending_config": defaultTrendingConfig(),
		"icon_versions":   iconVersions,
	}, nil
}

func defaultTrendingConfig() map[string]any {
	return map[string]any{
		"enabled": false,
		"hero_slides": []map[string]any{
			{
				"id":           "hero-seedance",
				"category":     "视频旗舰 · 火山原生直连",
				"title":        "Seedance 2.0 旗舰视频生成模型",
				"description":  "原生 /api/v3/contents/generations/tasks 接入，按分辨率×时长×有声×参考图实时透明计价，失败全额自动退还预扣。",
				"try_model_id": "",
				"docs_url":     "/docs/quickstart/doc0003",
			},
			{
				"id":           "hero-multimodal",
				"category":     "全栈多协议网关",
				"title":        "OpenAI · Claude · Gemini 统一密钥直连",
				"description":  "一套 Key 通配 /v1/chat/completions、/v1/messages 与 /v1beta/models，支持分时峰谷倍率与 Prompt Cache 计费。",
				"try_model_id": "",
				"docs_url":     "/docs/quickstart/doc0002",
			},
		},
		"quick_tags": []string{"seedance", "claude", "gpt", "gemini", "deepseek"},
		"sections":   []any{},
	}
}

// ParseRuleIDList 解析 model_rule_bindings.forward_rule_ids JSON 数组。
func ParseRuleIDList(raw string) []uint64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []uint64{}
	}
	var ids []uint64
	if err := json.Unmarshal([]byte(trimmed), &ids); err != nil || ids == nil {
		return []uint64{}
	}
	return ids
}
