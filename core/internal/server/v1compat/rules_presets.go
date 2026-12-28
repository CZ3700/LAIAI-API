package v1compat

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

//go:embed preset_forward_rules.json
var presetForwardRulesJSON []byte

//go:embed preset_billing_rules.json
var presetBillingRulesJSON []byte

type rawPresetForwardRule struct {
	EID         string `json:"eid"`
	Name        string `json:"name"`
	RuleType    string `json:"rule_type"`
	Category    string `json:"category"`
	Description string `json:"description"`
	ConfigJSON  string `json:"config_json"`
}

type rawPresetBillingRule struct {
	PID                     string          `json:"pid"`
	Name                    string          `json:"name"`
	ProviderID              *uint64         `json:"provider_id"`
	TypeID                  *uint64         `json:"type_id"`
	BillingType             string          `json:"billing_type"`
	PromptRate              decimal.Decimal `json:"prompt_rate"`
	CompletionRate          decimal.Decimal `json:"completion_rate"`
	CachedRate              decimal.Decimal `json:"cached_rate"`
	ClaudeCacheCreationRate decimal.Decimal `json:"claude_cache_creation_rate"`
	ClaudeCacheReadRate     decimal.Decimal `json:"claude_cache_read_rate"`
	FixedRate               decimal.Decimal `json:"fixed_rate"`
	DurationRate            decimal.Decimal `json:"duration_rate"`
	BillingRule             string          `json:"billing_rule"`
	PricingType             string          `json:"pricing_type"`
	PricingTiers            string          `json:"pricing_tiers"`
	ExtendedConfig          string          `json:"extended_config"`
}

var (
	presetsOnce        sync.Once
	parsedForwardRules []forward.ForwardRule
	parsedBillingRules []pricing.BillingRule
	presetsParseErr    error
)

func loadParsedPresets() ([]forward.ForwardRule, []pricing.BillingRule, error) {
	presetsOnce.Do(func() {
		var rawFwd []rawPresetForwardRule
		if err := json.Unmarshal(presetForwardRulesJSON, &rawFwd); err != nil {
			presetsParseErr = fmt.Errorf("parse preset forward rules: %w", err)
			return
		}
		parsedForwardRules = make([]forward.ForwardRule, 0, len(rawFwd))
		for _, r := range rawFwd {
			parsedForwardRules = append(parsedForwardRules, forward.ForwardRule{
				EID:         strings.TrimSpace(r.EID),
				Name:        strings.TrimSpace(r.Name),
				RuleType:    cmp.Or(strings.TrimSpace(r.RuleType), "openai"),
				Category:    cmp.Or(strings.TrimSpace(r.Category), "聊天"),
				Description: truncateRunes(strings.TrimSpace(r.Description), 500),
				ConfigJSON:  cmp.Or(strings.TrimSpace(r.ConfigJSON), "{}"),
				IsActive:    1,
				IsSystem:    1,
			})
		}

		var rawBill []rawPresetBillingRule
		if err := json.Unmarshal(presetBillingRulesJSON, &rawBill); err != nil {
			presetsParseErr = fmt.Errorf("parse preset billing rules: %w", err)
			return
		}
		parsedBillingRules = make([]pricing.BillingRule, 0, len(rawBill))
		for _, r := range rawBill {
			parsedBillingRules = append(parsedBillingRules, pricing.BillingRule{
				PID:                     strings.TrimSpace(r.PID),
				Name:                    strings.TrimSpace(r.Name),
				ProviderID:              r.ProviderID,
				TypeID:                  r.TypeID,
				BillingType:             cmp.Or(strings.TrimSpace(r.BillingType), pricing.BillingTypeTokens),
				BillingRule:             cmp.Or(strings.TrimSpace(r.BillingRule), "standard"),
				PricingType:             cmp.Or(strings.TrimSpace(r.PricingType), "custom"),
				PromptRate:              r.PromptRate,
				CompletionRate:          r.CompletionRate,
				CachedRate:              r.CachedRate,
				ClaudeCacheCreationRate: r.ClaudeCacheCreationRate,
				ClaudeCacheReadRate:     r.ClaudeCacheReadRate,
				FixedRate:               r.FixedRate,
				DurationRate:            r.DurationRate,
				PricingTiers:            cmp.Or(strings.TrimSpace(r.PricingTiers), "[]"),
				ExtendedConfig:          cmp.Or(strings.TrimSpace(r.ExtendedConfig), "{}"),
				IsActive:                1,
				IsSystem:                1,
			})
		}
	})
	return parsedForwardRules, parsedBillingRules, presetsParseErr
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// PresetBillingRuleByPIDOrName 按 PID 或规则名查找内置计价规则出厂默认配置。
func PresetBillingRuleByPIDOrName(pid, name string) (pricing.BillingRule, bool) {
	_, billRules, err := loadParsedPresets()
	if err != nil {
		return pricing.BillingRule{}, false
	}
	cleanPID := strings.TrimSpace(pid)
	cleanName := strings.TrimSpace(name)
	for _, r := range billRules {
		if cleanPID != "" && r.PID == cleanPID {
			return r, true
		}
		if cleanName != "" && r.Name == cleanName {
			return r, true
		}
	}
	return pricing.BillingRule{}, false
}

// ShouldHidePluginGatedForwardRule 对齐 tkeapi forward_rules.rs：仅隐藏未装载 ComfyUI/MediaKit 图像工具插件的规则；
// 火山方舟素材转换（asset_convert）、级联超分（is_cascade）与 MediaKit 视频增强规则已开放接入，默认可见。
func ShouldHidePluginGatedForwardRule(r forward.ForwardRule) bool {
	if r.Name == "ComfyUI" {
		return true
	}
	var cfg struct {
		TargetType string `json:"target_type"`
	}
	if err := json.Unmarshal([]byte(r.ConfigJSON), &cfg); err == nil {
		if cfg.TargetType == "volcengine_media_enhance" && strings.Contains(r.ConfigJSON, "tools-sync/") {
			return true
		}
	}
	return false
}

// EnsurePresetRules 幂等补齐 tkeapi 全量预置转发规则与计费规则（不覆盖用户已修改项）。
func EnsurePresetRules(ctx context.Context, db *gorm.DB) error {
	fwdPresets, billPresets, err := loadParsedPresets()
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ensureForwardRulePresetsTx(tx, fwdPresets); err != nil {
			return err
		}
		return ensureBillingRulePresetsTx(tx, billPresets)
	})
}

func ensureForwardRulePresetsTx(tx *gorm.DB, presets []forward.ForwardRule) error {
	var existing []forward.ForwardRule
	if err := tx.Select("id, name, eid, is_system").Find(&existing).Error; err != nil {
		if IsMissingTable(err) {
			return nil
		}
		return fmt.Errorf("load forward rules: %w", err)
	}
	existingByName := make(map[string]forward.ForwardRule, len(existing))
	ownedIDs := make(map[string]bool, len(existing))
	usedEIDs := make(map[string]struct{}, len(existing)+len(presets))
	for _, r := range existing {
		existingByName[r.Name] = r
		if r.EID != "" {
			ownedIDs[r.EID] = true
			usedEIDs[r.EID] = struct{}{}
		}
	}
	nextFallback := 19000
	toInsert := make([]forward.ForwardRule, 0)
	for _, item := range presets {
		// Both names and public IDs belong to the operator once installed.
		// A renamed or edited preset must survive an offline backfill.
		if _, exists := existingByName[item.Name]; exists {
			continue
		}
		eid := item.EID
		if eid == "" {
			eid = allocateUniqueCode(usedEIDs, &nextFallback)
		} else if ownedIDs[eid] {
			continue
		} else if _, taken := usedEIDs[eid]; taken {
			eid = allocateUniqueCode(usedEIDs, &nextFallback)
		}
		usedEIDs[eid] = struct{}{}
		existingByName[item.Name] = item
		row := item
		row.EID = eid
		toInsert = append(toInsert, row)
	}
	if len(toInsert) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&toInsert).Error
}

func ensureBillingRulePresetsTx(tx *gorm.DB, presets []pricing.BillingRule) error {
	var existing []pricing.BillingRule
	hasClassCols := true
	if err := tx.Select("id, name, pid, is_system, provider_id, type_id").Find(&existing).Error; err != nil {
		if IsMissingTable(err) {
			return nil
		}
		if !isMissingSchemaError(err) {
			return fmt.Errorf("load billing rules: %w", err)
		}
		hasClassCols = false
		if err2 := tx.Select("name, pid").Find(&existing).Error; err2 != nil {
			if IsMissingTable(err2) {
				return nil
			}
			return fmt.Errorf("load billing rules: %w", err2)
		}
	}
	existingByName := make(map[string]pricing.BillingRule, len(existing))
	existingNames := make(map[string]struct{}, len(existing))
	usedPIDs := make(map[string]struct{}, len(existing)+len(presets))
	for _, r := range existing {
		existingByName[r.Name] = r
		existingNames[r.Name] = struct{}{}
		if r.PID != "" {
			usedPIDs[r.PID] = struct{}{}
		}
	}
	nextFallback := 79000
	toInsert := make([]pricing.BillingRule, 0)
	for _, item := range presets {
		if cur, exists := existingByName[item.Name]; exists {
			if hasClassCols && cur.ID > 0 {
				updates := map[string]any{}
				if cur.ProviderID == nil && item.ProviderID != nil {
					updates["provider_id"] = *item.ProviderID
				}
				if cur.TypeID == nil && item.TypeID != nil {
					updates["type_id"] = *item.TypeID
				}
				if len(updates) > 0 {
					if err := tx.Model(&pricing.BillingRule{}).Where("id = ?", cur.ID).Updates(updates).Error; err != nil {
						return err
					}
				}
			}
			continue
		}
		if _, exists := existingNames[item.Name]; exists {
			continue
		}
		pid := item.PID
		if pid == "" {
			pid = allocateUniqueCode(usedPIDs, &nextFallback)
		} else if _, taken := usedPIDs[pid]; taken {
			pid = allocateUniqueCode(usedPIDs, &nextFallback)
		}
		usedPIDs[pid] = struct{}{}
		existingNames[item.Name] = struct{}{}
		row := item
		row.PID = pid
		toInsert = append(toInsert, row)
	}
	if len(toInsert) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&toInsert).Error
}

func allocateUniqueCode(used map[string]struct{}, cursor *int) string {
	for {
		*cursor++
		code := fmt.Sprintf("%d", *cursor)
		if _, exists := used[code]; !exists {
			return code
		}
	}
}

func ptrUint64Copy(v uint64) *uint64 {
	return &v
}

func findClassificationByIDOrName(items []ClassificationItem, targetID uint64, nameHints []string, excludeID uint64) *uint64 {
	for _, it := range items {
		if it.IsActive == 0 || (excludeID > 0 && it.ID == excludeID) {
			continue
		}
		if targetID > 0 && it.ID == targetID {
			return ptrUint64Copy(it.ID)
		}
	}
	for _, hint := range nameHints {
		h := strings.ToLower(strings.TrimSpace(hint))
		if h == "" {
			continue
		}
		for _, it := range items {
			if it.IsActive == 0 || (excludeID > 0 && it.ID == excludeID) {
				continue
			}
			if strings.ToLower(strings.TrimSpace(it.Name)) == h || strings.ToLower(strings.TrimSpace(it.NameEn)) == h {
				return ptrUint64Copy(it.ID)
			}
		}
	}
	return nil
}

func pickHighestBoundID(counts map[uint64]int, items []ClassificationItem, excludeID uint64) *uint64 {
	if len(counts) == 0 {
		return nil
	}
	active := make(map[uint64]bool, len(items))
	for _, it := range items {
		if it.IsActive != 0 && (excludeID == 0 || it.ID != excludeID) {
			active[it.ID] = true
		}
	}
	var bestID uint64
	bestCnt := 0
	for id, cnt := range counts {
		if id == 0 || !active[id] || cnt <= 0 {
			continue
		}
		if cnt > bestCnt || (cnt == bestCnt && (bestID == 0 || id < bestID)) {
			bestID = id
			bestCnt = cnt
		}
	}
	if bestID == 0 {
		return nil
	}
	return ptrUint64Copy(bestID)
}

func inferProviderNameByRuleKeywords(ruleName, billingRule string) string {
	lower := strings.ToLower(strings.TrimSpace(ruleName))
	br := strings.ToLower(strings.TrimSpace(billingRule))
	switch {
	case strings.Contains(lower, "anthropic") || strings.Contains(lower, "claude"):
		return "Anthropic"
	case strings.Contains(lower, "seedance") || strings.Contains(lower, "seedream") ||
		strings.Contains(lower, "doubao") || strings.Contains(lower, "火山") ||
		strings.Contains(lower, "mediakit") || strings.Contains(lower, "volc"):
		return "字节火山"
	case strings.Contains(lower, "qwen") || strings.Contains(lower, "happywan") ||
		strings.Contains(lower, "wan2") || strings.Contains(lower, "wan3") ||
		strings.Contains(lower, "wanx") || strings.Contains(lower, "阿里") ||
		strings.Contains(lower, "百炼") || strings.Contains(lower, "通义"):
		return "阿里百炼"
	case strings.Contains(lower, "kling") || strings.Contains(lower, "可灵"):
		return "快手可灵"
	case strings.Contains(lower, "minimax") || strings.Contains(lower, "hailuo") || strings.Contains(lower, "海螺"):
		return "MiniMax"
	case strings.Contains(lower, "vidu"):
		return "Vidu"
	case strings.Contains(lower, "kimi") || strings.Contains(lower, "月之暗面") || strings.Contains(lower, "moonshot"):
		return "月之暗面"
	case strings.Contains(lower, "deepseek"):
		return "DeepSeek"
	case strings.Contains(lower, "glm") || strings.Contains(lower, "智谱"):
		return "智谱 GLM"
	case strings.Contains(lower, "hy-") || strings.Contains(lower, "hy3") || strings.Contains(lower, "hy4") ||
		strings.Contains(lower, "混元") || strings.Contains(lower, "腾讯"):
		return "腾讯云"
	case strings.Contains(lower, "jimeng") || strings.Contains(lower, "即梦"):
		return "即梦AI"
	case strings.Contains(lower, "mj-") || strings.Contains(lower, "midjourney"):
		return "Midjourney"
	case strings.Contains(lower, "magi"):
		return "MAGI"
	case strings.Contains(lower, "openai") || strings.Contains(lower, "gpt") ||
		strings.Contains(lower, "dall-e") || strings.Contains(lower, "o1-") ||
		strings.Contains(lower, "o3-") || strings.Contains(lower, "o4-"):
		return "OpenAI"
	case strings.Contains(lower, "gemini") || strings.Contains(lower, "veo") ||
		strings.Contains(lower, "imagen") || strings.Contains(lower, "google"):
		return "Google"
	case strings.Contains(lower, "grok") || strings.Contains(lower, "xai"):
		return "xAI"
	case strings.Contains(lower, "suno"):
		return "Suno"
	case strings.Contains(lower, "flux"):
		return "Flux"
	}
	switch br {
	case "seedance2.0", "seedance1.5pro", "seedance1.0", "volcengine", "doubao_chat", "volc_seedream_pro", "volc_enhance_cascade", "volc_audio_gen":
		return "字节火山"
	case "gpt_billing":
		return "OpenAI"
	case "claude":
		return "Anthropic"
	case "kling_video", "kling4_video":
		return "快手可灵"
	case "minimax_h3", "fal_ref_video":
		return "MiniMax"
	case "vidu_video", "vidu_image":
		return "Vidu"
	case "kimi_chat":
		return "月之暗面"
	case "glm_5_3":
		return "智谱 GLM"
	}
	return ""
}

// InferBillingRuleClassification infers official provider_id and type_id for a billing rule.
func InferBillingRuleClassification(
	r pricing.BillingRule,
	boundProvCounts map[uint64]int,
	boundTypeCounts map[uint64]int,
	providers []ClassificationItem,
	types []ClassificationItem,
) (provID *uint64, typeID *uint64) {
	if preset, ok := PresetBillingRuleByPIDOrName(r.PID, r.Name); ok {
		var pID, tID *uint64
		if preset.ProviderID != nil {
			sp := resolveProvider("", "")
			_ = sp
			for _, item := range StandardProviders() {
				if item.ID == *preset.ProviderID {
					pID = findClassificationByIDOrName(providers, item.ID, []string{item.Name, item.NameEn}, 99)
					break
				}
			}
			if pID == nil {
				pID = findClassificationByIDOrName(providers, *preset.ProviderID, nil, 99)
			}
		}
		if preset.TypeID != nil {
			for _, item := range StandardModelTypes() {
				if item.ID == *preset.TypeID {
					tID = findClassificationByIDOrName(types, item.ID, []string{item.Name, item.NameEn}, 0)
					break
				}
			}
			if tID == nil {
				tID = findClassificationByIDOrName(types, *preset.TypeID, nil, 0)
			}
		}
		return pID, tID
	}

	// 1. Resolve provider_id.
	if prefix, modelPart, hasSep := strings.Cut(r.Name, " · "); hasSep {
		cleanPrefix := strings.TrimSpace(prefix)
		if cleanPrefix != "" && !strings.Contains(cleanPrefix, "通用") {
			provID = findClassificationByIDOrName(providers, 0, []string{cleanPrefix}, 99)
			if provID == nil {
				if prof := resolveProvider(cleanPrefix, strings.TrimSpace(modelPart)); prof.ID > 0 && prof.ID != 99 {
					provID = findClassificationByIDOrName(providers, prof.ID, []string{prof.Name, prof.NameEn}, 99)
				}
			}
		}
	}
	if provID == nil && len(boundProvCounts) > 0 {
		provID = pickHighestBoundID(boundProvCounts, providers, 99)
	}
	if provID == nil {
		if brandName := inferProviderNameByRuleKeywords(r.Name, r.BillingRule); brandName != "" {
			provID = findClassificationByIDOrName(providers, 0, []string{brandName}, 99)
			if provID == nil {
				if prof := resolveProvider(brandName, ""); prof.ID > 0 && prof.ID != 99 {
					provID = findClassificationByIDOrName(providers, prof.ID, []string{prof.Name, prof.NameEn}, 99)
				}
			}
		}
	}

	// 2. Resolve type_id.
	lowerName := strings.ToLower(strings.TrimSpace(r.Name))
	br := strings.ToLower(strings.TrimSpace(r.BillingRule))
	bt := strings.ToLower(strings.TrimSpace(r.BillingType))

	var typeNameHint string
	switch {
	case strings.Contains(lowerName, "rerank") || strings.Contains(r.Name, "排序") || strings.Contains(r.Name, "重排"):
		typeNameHint = "排序"
	case strings.Contains(lowerName, "embedding") || strings.Contains(r.Name, "向量"):
		typeNameHint = "向量"
	case strings.Contains(lowerName, "mediakit") || strings.Contains(r.Name, "级联封装") ||
		strings.Contains(r.Name, "画质增强") || strings.Contains(r.Name, "背景移除") ||
		strings.Contains(r.Name, "字幕擦除") || br == "volc_enhance_cascade":
		typeNameHint = "封装"
	}
	if typeNameHint != "" {
		typeID = findClassificationByIDOrName(types, 0, []string{typeNameHint}, 0)
	}
	if typeID == nil && len(boundTypeCounts) > 0 {
		typeID = pickHighestBoundID(boundTypeCounts, types, 0)
	}
	if typeID == nil {
		switch {
		case br == "characters" || br == "volc_audio_gen" ||
			strings.Contains(lowerName, "tts") || strings.Contains(lowerName, "audio") ||
			strings.Contains(r.Name, "语音") || strings.Contains(r.Name, "音频") ||
			strings.Contains(lowerName, "suno"):
			typeNameHint = "音频"
		case br == "seedance2.0" || br == "seedance1.5pro" || br == "seedance1.0" ||
			br == "video_resolution" || br == "minimax_h3" || br == "video_seconds_io" ||
			br == "video_seconds_ref" || br == "fal_ref_video" || br == "video_quality" ||
			br == "kling_video" || br == "kling4_video" || br == "vidu_video" ||
			bt == pricing.BillingTypeDuration ||
			strings.Contains(r.Name, "视频") || strings.Contains(lowerName, "video") ||
			strings.Contains(lowerName, "seedance") || strings.Contains(lowerName, "kling") ||
			strings.Contains(lowerName, "viduq") || strings.Contains(lowerName, "jimeng"):
			typeNameHint = "视频"
		case br == "per_image" || br == "image_resolution" || br == "image_resolution_io" ||
			br == "image_size_pixel" || br == "vidu_image" || br == "volc_seedream_pro" ||
			br == "gpt_billing" ||
			strings.Contains(r.Name, "图片") || strings.Contains(r.Name, "图像") ||
			strings.Contains(lowerName, "image") || strings.Contains(lowerName, "seedream") ||
			strings.Contains(lowerName, "mj-") || strings.Contains(lowerName, "flux"):
			typeNameHint = "图片"
		case bt == pricing.BillingTypeRequests:
			if strings.Contains(r.Name, "单次请求") {
				typeNameHint = "聊天"
			} else {
				typeNameHint = "图片"
			}
		default:
			typeNameHint = "聊天"
		}
		typeID = findClassificationByIDOrName(types, 0, []string{typeNameHint}, 0)
	}
	return provID, typeID
}
