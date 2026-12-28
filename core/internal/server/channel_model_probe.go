package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type probedUpstreamModelDTO struct {
	ModelID                string   `json:"model_id"`
	Name                   string   `json:"name"`
	VendorName             string   `json:"vendor_name,omitempty"`
	ProviderID             uint64   `json:"provider_id"`
	ProviderName           string   `json:"provider_name"`
	TypeID                 uint64   `json:"type_id"`
	TypeName               string   `json:"type_name"`
	DefaultFeatures        []string `json:"default_features"`
	SuggestedBillingRuleID uint64   `json:"suggested_billing_rule_id"`
	SuggestedForwardRuleID uint64   `json:"suggested_forward_rule_id"`
	ExistingForwardRuleIDs []uint64 `json:"existing_forward_rule_ids,omitempty"`
	ProtocolConflict       bool     `json:"protocol_conflict"`
	InputUSDPer1M          float64  `json:"input_usd_per_1m,omitempty"`
	OutputUSDPer1M         float64  `json:"output_usd_per_1m,omitempty"`
	FixedUSD               float64  `json:"fixed_usd,omitempty"`
	Exists                 bool     `json:"exists"`
	ExistingMid            string   `json:"existing_mid,omitempty"`
}

func isVolcSeedAudio10(lowerModel, lowerURL string) bool {
	return strings.Contains(lowerModel, "1.0") ||
		strings.Contains(lowerModel, "1-0") ||
		strings.Contains(lowerURL, "openspeech")
}

func (s *Server) matchDefaultRulesForModel(ctx context.Context, modelID, typeName string, billingRules []pricing.BillingRule, forwardRules []forward.ForwardRule) (uint64, uint64) {
	return s.matchRulesForProviderAndType("", typeName, modelID, "", "", billingRules, forwardRules)
}

func (s *Server) matchRulesForProviderAndType(
	providerName string,
	typeName string,
	modelID string,
	targetBaseURL string,
	billingRuleHint string,
	billingRules []pricing.BillingRule,
	forwardRules []forward.ForwardRule,
) (uint64, uint64) {
	lowerModel := strings.ToLower(strings.TrimSpace(modelID))
	lowerProv := strings.ToLower(strings.TrimSpace(providerName))
	lowerURL := strings.ToLower(strings.TrimSpace(targetBaseURL))
	lowerRuleHint := strings.ToLower(strings.TrimSpace(billingRuleHint))

	findBillingByPID := func(pid string) uint64 {
		for _, r := range billingRules {
			if r.IsActive == 1 && r.PID == pid {
				return r.ID
			}
		}
		return 0
	}
	findBillingByType := func(bType string) uint64 {
		for _, r := range billingRules {
			if r.IsActive == 1 && r.BillingType == bType {
				return r.ID
			}
		}
		return 0
	}
	findBillingByRule := func(bRule string) uint64 {
		for _, r := range billingRules {
			if r.IsActive == 1 && r.BillingRule == bRule {
				return r.ID
			}
		}
		return 0
	}
	findFwd := func(eids []string, names []string, category string, keywords ...string) uint64 {
		for _, eid := range eids {
			if eid == "" {
				continue
			}
			for _, r := range forwardRules {
				if r.IsActive == 1 && r.EID == eid {
					return r.ID
				}
			}
		}
		for _, name := range names {
			if name == "" {
				continue
			}
			for _, r := range forwardRules {
				if r.IsActive == 1 && r.Name == name {
					return r.ID
				}
			}
		}
		for _, kw := range keywords {
			kwLower := strings.ToLower(kw)
			for _, r := range forwardRules {
				if r.IsActive != 1 {
					continue
				}
				if category != "" && r.Category != category {
					continue
				}
				hay := strings.ToLower(r.Name + " " + r.RuleType + " " + r.Description)
				if strings.Contains(hay, kwLower) {
					return r.ID
				}
			}
		}
		return 0
	}
	hasAny := func(hay string, needles ...string) bool {
		for _, n := range needles {
			if strings.Contains(hay, n) {
				return true
			}
		}
		return false
	}

	isVolcURL := hasAny(lowerURL, "volces", "byteplus", "ark.")
	isIntlVolcURL := hasAny(lowerURL, "byteplus", "ap-southeast", "intl")
	isDashScopeURL := hasAny(lowerURL, "dashscope", "aliyuncs")
	isAnthropicURL := hasAny(lowerURL, "anthropic")
	isGoogleURL := hasAny(lowerURL, "googleapis", "generativelanguage")

	isVolc := hasAny(lowerProv, "火山", "字节", "volc", "doubao", "ark") || hasAny(lowerModel, "seedance", "seedream", "doubao", "seed-audio", "seed-tts")
	isAli := hasAny(lowerProv, "阿里", "百炼", "qwen", "ali", "dashscope") || hasAny(lowerModel, "qwen", "wan", "happywan", "gte-rerank", "text-embedding-v")
	isKling := hasAny(lowerProv, "可灵", "kling") || strings.Contains(lowerModel, "kling")
	isVidu := hasAny(lowerProv, "vidu") || strings.Contains(lowerModel, "vidu")
	isMiniMax := hasAny(lowerProv, "minimax", "海螺") || hasAny(lowerModel, "minimax", "hailuo", "abab") || strings.Contains(lowerRuleHint, "minimax")
	isJimeng := hasAny(lowerProv, "即梦", "jimeng", "dreamina") || hasAny(lowerModel, "jimeng", "dreamina")
	isTencent := hasAny(lowerProv, "腾讯", "混元", "tencent", "qcloud") || hasAny(lowerModel, "hunyuan", "hy-image", "scene-image")
	isGoogle := hasAny(lowerProv, "google", "gemini") || hasAny(lowerModel, "gemini", "imagen", "veo", "gemma")
	isAnthropic := hasAny(lowerProv, "anthropic", "claude") || strings.Contains(lowerModel, "claude")
	isOpenAI := hasAny(lowerProv, "openai") || hasAny(lowerModel, "gpt-", "dall-e", "tts-", "whisper")

	var bID, fID uint64
	switch typeName {
	case "视频":
		switch {
		case strings.Contains(lowerModel, "seedance"):
			switch {
			case hasAny(lowerModel, "2-5", "2.5"):
				bID = cmp.Or(findBillingByPID("77795"), findBillingByPID("71749"), findBillingByType(pricing.BillingTypeTokens))
			case strings.Contains(lowerModel, "fast"):
				bID = cmp.Or(findBillingByPID("77676"), findBillingByPID("71749"), findBillingByType(pricing.BillingTypeTokens))
			case strings.Contains(lowerModel, "mini"):
				bID = cmp.Or(findBillingByPID("77023"), findBillingByPID("71749"), findBillingByType(pricing.BillingTypeTokens))
			default:
				bID = cmp.Or(findBillingByPID("71749"), findBillingByType(pricing.BillingTypeTokens))
			}
		default:
			bID = findBillingByType(pricing.BillingTypeDuration)
		}
		switch {
		case (isVolc || isVolcURL) && isIntlVolcURL:
			fID = cmp.Or(findFwd([]string{"18143", "13712"}, []string{"火山方舟 视频素材转换(国际版)", "火山方舟 视频生成"}, "视频", "国际版", "火山方舟 视频生成"))
		case isVolc || isVolcURL:
			fID = findFwd([]string{"13712"}, []string{"火山方舟 视频生成"}, "视频", "火山方舟 视频生成")
		case isKling:
			if strings.Contains(lowerModel, "omni") {
				fID = findFwd([]string{"19306"}, []string{"可灵 Omni 视频 3.0（推荐）"}, "视频", "可灵 omni")
			} else {
				fID = findFwd([]string{"15476"}, []string{"可灵视频 3.0（文/图·推荐）"}, "视频", "可灵视频")
			}
		case isVidu:
			fID = findFwd([]string{"17133"}, []string{"Vidu 官方旗舰视频生成"}, "视频", "vidu")
		case isAli || isDashScopeURL:
			fID = findFwd([]string{"12821"}, []string{"阿里百炼 DashScope 视频生成"}, "视频", "dashscope 视频")
		case isMiniMax:
			if strings.Contains(lowerURL, "fal.run") || lowerRuleHint == "fal_ref_video" {
				fID = findFwd([]string{"16877"}, []string{"fal.ai MiniMax H3 Max 参考生视频"}, "视频", "fal.ai")
			} else {
				fID = findFwd([]string{"17885"}, []string{"MiniMax 视频生成"}, "视频", "minimax 视频")
			}
		case isJimeng:
			fID = findFwd([]string{"12043"}, []string{"即梦AI 视频生成"}, "视频", "即梦ai 视频")
		case isTencent:
			fID = findFwd([]string{"14918"}, []string{"腾讯云 VOD AIGC 生视频"}, "视频", "腾讯云 vod aigc 生视频")
		default:
			fID = findFwd([]string{"13327"}, []string{"OpenAI 兼容原生通道 (视频)"}, "视频", "openai 兼容原生通道")
		}

	case "图片":
		bID = cmp.Or(findBillingByPID("79321"), findBillingByType(pricing.BillingTypeRequests))
		switch {
		case isVolc || isVolcURL || strings.Contains(lowerRuleHint, "seedream"):
			fID = findFwd([]string{"17682"}, []string{"火山方舟 图片生成"}, "图片", "火山方舟 图片")
		case isGoogle || isGoogleURL:
			fID = findFwd([]string{"15471"}, []string{"Google Gemini 原生生图"}, "图片", "gemini 原生生图")
		case isAli || isDashScopeURL:
			fID = findFwd([]string{"19709"}, []string{"阿里百炼 DashScope 图片生成"}, "图片", "dashscope 图片")
		case isKling || strings.Contains(lowerModel, "kolors"):
			if strings.Contains(lowerModel, "omni") || strings.Contains(lowerModel, "image-o1") {
				fID = findFwd([]string{"12793"}, []string{"可灵 Omni 图片 (kling-v3-omni/image-o1)"}, "图片", "可灵 omni 图片")
			} else {
				fID = findFwd([]string{"12983"}, []string{"可灵 图片生成"}, "图片", "可灵 图片")
			}
		case isMiniMax:
			fID = findFwd([]string{"15638"}, []string{"MiniMax 图片生成"}, "图片", "minimax 图片")
		case isJimeng:
			fID = findFwd([]string{"16318"}, []string{"即梦AI 图片生成"}, "图片", "即梦ai 图片")
		case isTencent:
			switch {
			case hasAny(lowerModel, "v3.5", "v35"):
				fID = findFwd([]string{"17884"}, []string{"腾讯云 TokenHub 混元生图 3.5"}, "图片", "混元生图 3.5")
			case strings.Contains(lowerModel, "hy-image"):
				fID = findFwd([]string{"11857"}, []string{"腾讯云 TokenHub 混元生图 3.0"}, "图片", "混元生图 3.0")
			case strings.Contains(lowerModel, "scene-image"):
				fID = findFwd([]string{"15316"}, []string{"腾讯云 MPS 场景生图 (同步轮询)"}, "图片", "场景生图")
			default:
				fID = findFwd([]string{"19293"}, []string{"腾讯云 VOD AIGC 生图 (同步轮询)"}, "图片", "vod aigc 生图")
			}
		case isOpenAI:
			fID = findFwd([]string{"18257"}, []string{"GPT 官方图片生成"}, "图片", "gpt 官方图片")
		default:
			fID = findFwd([]string{"19823"}, []string{"OpenAI 兼容原生通道 (图片)"}, "图片", "openai 兼容原生通道")
		}

	case "音频":
		if strings.Contains(lowerModel, "seed-audio") || lowerRuleHint == "volc_audio_gen" {
			if isVolcSeedAudio10(lowerModel, lowerURL) && lowerRuleHint != "volc_audio_gen" {
				bID = cmp.Or(findBillingByPID("77403"), findBillingByPID("78511"), findBillingByType(pricing.BillingTypeDuration))
			} else {
				bID = cmp.Or(findBillingByPID("77404"), findBillingByRule("volc_audio_gen"), findBillingByPID("77403"), findBillingByPID("78511"), findBillingByType(pricing.BillingTypeDuration))
			}
		} else {
			bID = cmp.Or(findBillingByPID("78511"), findBillingByType(pricing.BillingTypeRequests))
		}
		if isVolc || isVolcURL {
			if strings.Contains(lowerModel, "seed-audio") || lowerRuleHint == "volc_audio_gen" {
				if isVolcSeedAudio10(lowerModel, lowerURL) {
					fID = findFwd([]string{"15884"}, []string{"火山音频生成"}, "音频", "火山音频生成")
				} else {
					fID = cmp.Or(
						findFwd([]string{"15885"}, []string{"火山方舟 音频生成 1.5"}, "音频", "音频生成 1.5"),
						findFwd([]string{"15884"}, []string{"火山音频生成"}, "音频", "火山音频生成"),
					)
				}
			} else if hasAny(lowerModel, "tts", "seed-tts") || hasAny(lowerURL, "openspeech", "volces") {
				fID = findFwd([]string{"14370"}, []string{"火山方舟 语音合成"}, "音频", "火山方舟 语音合成")
			}
		}
		if fID == 0 {
			fID = findFwd([]string{"12887"}, []string{"OpenAI 兼容原生通道 (语音)"}, "音频", "openai 兼容原生通道")
		}

	case "向量":
		bID = cmp.Or(findBillingByPID("76487"), findBillingByType(pricing.BillingTypeTokens))
		switch {
		case isVolc || isVolcURL:
			fID = findFwd([]string{"13204"}, []string{"火山方舟 多模态向量"}, "向量", "火山方舟 多模态向量")
		case isAli || isDashScopeURL:
			fID = findFwd([]string{"12407"}, []string{"阿里百炼 DashScope 文本向量 (OpenAI兼容)"}, "向量", "dashscope 文本向量")
		default:
			fID = cmp.Or(findFwd([]string{"18993"}, []string{"OpenAI 兼容原生通道 (向量)"}, "向量", "openai 兼容原生通道"), findFwd(nil, nil, "向量", "向量"))
		}

	case "排序":
		bID = cmp.Or(findBillingByPID("71742"), findBillingByType(pricing.BillingTypeTokens))
		switch {
		case strings.Contains(lowerModel, "gte-rerank"):
			fID = findFwd([]string{"16769"}, []string{"阿里百炼 DashScope 排序 (原生)"}, "排序", "排序 (原生)")
		case isAli || isDashScopeURL:
			fID = findFwd([]string{"19582"}, []string{"阿里百炼 DashScope 排序 (兼容模式)"}, "排序", "排序 (兼容模式)")
		default:
			fID = cmp.Or(findFwd([]string{"18994"}, []string{"OpenAI 兼容原生通道 (排序)"}, "排序", "openai 兼容原生通道"), findFwd(nil, nil, "排序", "排序"))
		}

	case "封装", "媒体工具":
		bID = cmp.Or(findBillingByPID("78242"), findBillingByType(pricing.BillingTypeRequests))
		switch {
		case hasAny(lowerModel, "erase", "subtitle", "字幕"):
			fID = findFwd([]string{"19590"}, []string{"火山 MediaKit 视频字幕擦除"}, "封装", "字幕擦除")
		case hasAny(lowerModel, "remove-image-background", "remove_bg", "背景"):
			fID = findFwd([]string{"12070"}, []string{"火山 MediaKit 图像背景移除"}, "封装", "背景移除")
		case hasAny(lowerModel, "enhance-image", "image_enhance"):
			fID = findFwd([]string{"13366"}, []string{"火山 MediaKit 图像画质增强"}, "封装", "图像画质增强")
		default:
			fID = findFwd([]string{"17799"}, []string{"火山 MediaKit 视频画质增强"}, "封装", "视频画质增强")
		}

	default: // 聊天
		bID = cmp.Or(findBillingByPID("75838"), findBillingByType(pricing.BillingTypeTokens))
		switch {
		case isGoogle || isGoogleURL:
			fID = findFwd([]string{"11574"}, []string{"Google Gemini 格式转换 (聊天)"}, "聊天", "gemini 格式转换")
		case isAnthropic || isAnthropicURL:
			fID = findFwd([]string{"14132"}, []string{"Anthropic 原生转化"}, "聊天", "anthropic 原生转化")
		case isVolcURL || (isVolc && lowerURL == ""):
			fID = findFwd([]string{"16252"}, []string{"火山方舟 聊天"}, "聊天", "火山方舟 聊天")
		case isDashScopeURL || (isAli && lowerURL == ""):
			fID = findFwd([]string{"11659"}, []string{"阿里百炼 DashScope 聊天"}, "聊天", "dashscope 聊天")
		case isMiniMax:
			fID = findFwd([]string{"10721"}, []string{"MiniMax 聊天"}, "聊天", "minimax 聊天")
		default:
			fID = findFwd([]string{"18992"}, []string{"OpenAI 兼容原生通道 (聊天)"}, "聊天", "openai 兼容原生通道")
		}
	}

	if bID == 0 && len(billingRules) > 0 {
		bID = billingRules[0].ID
	}
	if fID == 0 && len(forwardRules) > 0 {
		fID = forwardRules[0].ID
	}
	return bID, fID
}

type probeTargetSpec struct {
	BaseURL      string
	APIKey       string
	ProviderType string
	System       string
}

func (s *Server) resolveProbeTargets(ctx context.Context, req struct {
	ChannelID     uint64   `json:"channel_id"`
	PresetID      *uint64  `json:"preset_id"`
	SubChannelIDs []uint64 `json:"sub_channel_ids"`
	BaseURL       string   `json:"base_url"`
	APIKey        string   `json:"api_key"`
	ProviderType  string   `json:"provider_type"`
}) []probeTargetSpec {
	savedTargets := make([]probeTargetSpec, 0, 4)
	// Raw-key diagnostics must not revive a managed lease or borrow a
	// customer's credential, even if an admin changes the probe URL.
	if req.ChannelID != 0 {
		var selected relay.Channel
		if s.db.WithContext(ctx).Select("converter").Where("id = ? AND owner_org_id = 0", req.ChannelID).Take(&selected).Error != nil ||
			relay.LegacyTextConverter(selected.Converter) || !s.credentialLeases.AllowsUnmanagedAccess(ctx, req.ChannelID, 0) {
			return nil
		}
	}
	allowed := func(configID uint64) bool {
		return s.credentialLeases.AllowsUnmanagedAccess(ctx, req.ChannelID, configID)
	}
	if req.PresetID != nil && *req.PresetID > 0 {
		if !allowed(*req.PresetID) {
			return nil
		}
		var row channelConfigRow
		if err := s.db.WithContext(ctx).First(&row, *req.PresetID).Error; err == nil && strings.TrimSpace(row.BaseURL) != "" {
			savedTargets = append(savedTargets, probeTargetSpec{
				BaseURL:      row.BaseURL,
				APIKey:       s.decryptConfigSecret(row.APIKeyEnc),
				ProviderType: cmp.Or(row.ProviderType, "openai"),
				System:       row.UpstreamSystem,
			})
		}
	}
	if len(req.SubChannelIDs) > 0 {
		var rows []channelConfigRow
		if err := s.db.WithContext(ctx).Where("id IN ?", req.SubChannelIDs).Order("priority DESC, id ASC").Find(&rows).Error; err == nil {
			for _, row := range rows {
				if !allowed(row.ID) {
					return nil
				}
				if strings.TrimSpace(row.BaseURL) != "" {
					savedTargets = append(savedTargets, probeTargetSpec{
						BaseURL:      row.BaseURL,
						APIKey:       s.decryptConfigSecret(row.APIKeyEnc),
						ProviderType: cmp.Or(row.ProviderType, "openai"),
						System:       row.UpstreamSystem,
					})
				}
			}
		}
	}
	if len(savedTargets) == 0 && req.ChannelID > 0 {
		var ch relay.Channel
		if err := s.db.WithContext(ctx).Where("owner_org_id = 0").First(&ch, req.ChannelID).Error; err == nil {
			meta := s.loadV1ChannelMetaMap()[ch.ID]
			presetID := meta.PresetID
			if presetID == nil && ch.PresetID > 0 {
				p := ch.PresetID
				presetID = &p
			}
			rawCfg := meta.Config
			if len(rawCfg) == 0 && strings.TrimSpace(ch.ConfigJSON) != "" && strings.TrimSpace(ch.ConfigJSON) != "{}" {
				rawCfg = json.RawMessage(ch.ConfigJSON)
			}
			primary, subs := s.resolveV1SubChannels(presetID, rawCfg)
			for _, sub := range subs {
				if !allowed(sub.ID) {
					return nil
				}
				if strings.TrimSpace(sub.BaseURL) != "" {
					savedTargets = append(savedTargets, probeTargetSpec{
						BaseURL:      sub.BaseURL,
						APIKey:       s.decryptConfigSecret(sub.APIKeyEnc),
						ProviderType: cmp.Or(sub.ProviderType, ch.Provider),
						System:       sub.UpstreamSystem,
					})
				}
			}
			if len(savedTargets) == 0 && primary != nil && strings.TrimSpace(primary.BaseURL) != "" {
				if !allowed(primary.ID) {
					return nil
				}
				savedTargets = append(savedTargets, probeTargetSpec{
					BaseURL:      primary.BaseURL,
					APIKey:       s.decryptConfigSecret(primary.APIKeyEnc),
					ProviderType: cmp.Or(primary.ProviderType, ch.Provider),
					System:       primary.UpstreamSystem,
				})
			}
			if len(savedTargets) == 0 && strings.TrimSpace(ch.BaseURL) != "" {
				credEnc := ch.CredentialEnc
				if strings.TrimSpace(credEnc) == "" {
					var creds []relay.ChannelCredential
					if err := s.db.WithContext(ctx).
						Where("channel_id = ? AND status = ?", ch.ID, relay.CredentialActive).
						Order("id ASC").Limit(1).Find(&creds).Error; err == nil && len(creds) > 0 {
						credEnc = creds[0].CredentialEnc
					}
				}
				savedTargets = append(savedTargets, probeTargetSpec{
					BaseURL:      ch.BaseURL,
					APIKey:       s.decryptConfigSecret(credEnc),
					ProviderType: ch.Provider,
				})
			}
		}
	}

	customBase := strings.TrimSpace(req.BaseURL)
	customKey := strings.TrimSpace(req.APIKey)
	if !usableChannelKey(customKey) {
		customKey = ""
	}
	if customKey != "" {
		base := customBase
		if base == "" && len(savedTargets) > 0 {
			base = savedTargets[0].BaseURL
		}
		if base != "" {
			return []probeTargetSpec{{
				BaseURL:      base,
				APIKey:       customKey,
				ProviderType: cmp.Or(strings.TrimSpace(req.ProviderType), "openai"),
			}}
		}
	}
	if len(savedTargets) > 0 {
		if customBase != "" && NormalizeNewAPIOrigin(customBase) != NormalizeNewAPIOrigin(savedTargets[0].BaseURL) {
			return nil
		}
		return savedTargets
	}
	if customBase != "" {
		return []probeTargetSpec{{
			BaseURL:      customBase,
			APIKey:       "",
			ProviderType: cmp.Or(strings.TrimSpace(req.ProviderType), "openai"),
		}}
	}
	return nil
}

func detectedModelsSource(detectedURL string) string {
	u := strings.ToLower(strings.TrimSpace(detectedURL))
	switch {
	case strings.HasSuffix(u, "/api/v1"):
		return "/api/v1/models"
	case strings.HasSuffix(u, "/api/v3"):
		return "/api/v3/models"
	case strings.HasSuffix(u, "/v1beta"):
		return "/v1beta/models"
	case strings.HasSuffix(u, "/openai/v1"):
		return "/openai/v1/models"
	case strings.HasSuffix(u, "/v1"):
		return "/v1/models"
	default:
		return "/models"
	}
}

func summarizeProbeFailure(pr *relay.ProbeResult) string {
	if pr == nil {
		return ""
	}
	var authStatus, serverStatus int
	var ssrfBlocked, emptyList bool
	allUnreachable := len(pr.Tried) > 0
	for _, attempt := range pr.Tried {
		if attempt.Status != 0 {
			allUnreachable = false
		}
		switch {
		case (attempt.Status == http.StatusUnauthorized || attempt.Status == http.StatusForbidden) && authStatus == 0:
			authStatus = attempt.Status
		case attempt.Status >= http.StatusInternalServerError && serverStatus == 0:
			serverStatus = attempt.Status
		}
		switch attempt.Note {
		case "ssrf blocked":
			ssrfBlocked = true
		case "empty model list":
			emptyList = true
		}
	}
	switch {
	case ssrfBlocked:
		return "探测失败：目标地址受 SSRF 安全策略拦截（禁止访问私网/本地/元数据地址）"
	case authStatus > 0:
		return fmt.Sprintf("探测失败：上游返回 HTTP %d（API Key 无效、过期或无模型列表权限）", authStatus)
	case emptyList:
		return "探测失败：上游 /models 返回的模型列表为空，请检查令牌分组权限"
	case serverStatus > 0:
		return fmt.Sprintf("探测失败：上游网关返回 HTTP %d 异常，请稍后重试或检查上游状态", serverStatus)
	case allUnreachable:
		return "探测失败：无法连接上游端点（超时或网络不可达），请检查 Base URL 域名与网络连通性"
	case len(pr.Tried) > 0:
		return "未能探测到可用模型列表，请检查 Base URL 域名与 API Key 是否正确"
	default:
		return pr.Message
	}
}

func (s *Server) v1ProbeChannelModels(c *gin.Context) {
	ctx := c.Request.Context()
	var req struct {
		ChannelID     uint64   `json:"channel_id"`
		PresetID      *uint64  `json:"preset_id"`
		SubChannelIDs []uint64 `json:"sub_channel_ids"`
		BaseURL       string   `json:"base_url"`
		APIKey        string   `json:"api_key"`
		ProviderType  string   `json:"provider_type"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid probe request")
		return
	}
	targets := s.resolveProbeTargets(ctx, req)
	if len(targets) == 0 {
		fail(c, http.StatusBadRequest, "请先选择上游渠道或填写端点基础地址 (Base URL)")
		return
	}

	discoveredOrder := make([]string, 0, 64)
	vendorHints := map[string]string{}
	seen := map[string]bool{}
	detectedURL := ""
	var sources []string
	var lastErr string

	for _, target := range targets {
		if relay.IsMetadataURL(target.BaseURL) {
			lastErr = "禁止探测内网元数据地址"
			continue
		}
		probeKey := strings.TrimSpace(target.APIKey)
		if !usableChannelKey(probeKey) {
			probeKey = ""
		}
		provider := mapTkeProviderToRelay(target.ProviderType)
		// A saved New API gateway declares its OpenAI model discovery
		// endpoint in the preset. This is local to discovery, not routing.
		if provider == "newapi" && strings.EqualFold(strings.TrimSpace(target.System), "newapi") {
			provider = "openai"
		}
		pr := s.relay.ProbeChannel(ctx, probeKey, target.BaseURL, provider, s.upstreamHTTP == nil)
		if pr != nil && pr.OK && len(pr.Models) > 0 {
			if detectedURL == "" {
				detectedURL = pr.DetectedBaseURL + "/models"
			}
			sources = append(sources, detectedModelsSource(pr.DetectedBaseURL))
			for _, m := range pr.Models {
				m = strings.TrimSpace(m)
				if m == "" {
					continue
				}
				if !seen[m] {
					seen[m] = true
					discoveredOrder = append(discoveredOrder, m)
				}
				if owner := strings.TrimSpace(pr.ModelOwners[m]); owner != "" && vendorHints[m] == "" {
					vendorHints[m] = owner
				}
			}
		} else if pr != nil {
			if msg := summarizeProbeFailure(pr); msg != "" {
				lastErr = msg
			}
		}
	}

	if len(discoveredOrder) == 0 {
		c.JSON(http.StatusOK, gin.H{
			"success":        false,
			"message":        cmp.Or(lastErr, "未能通过 /v1/models 探测到可用模型，请检查 Base URL 与该渠道 API Key 权限"),
			"data":           []probedUpstreamModelDTO{},
			"total":          0,
			"new_count":      0,
			"existing_count": 0,
		})
		return
	}

	var billingRules []pricing.BillingRule
	_ = s.readOnly().WithContext(ctx).Order("sort_order DESC, id DESC").Find(&billingRules).Error
	var forwardRules []forward.ForwardRule
	_ = s.readOnly().WithContext(ctx).Order("sort_order DESC, id DESC").Find(&forwardRules).Error

	var channelDefaultRuleID uint64
	if req.ChannelID > 0 {
		var chMeta relay.Channel
		if err := s.readOnly().WithContext(ctx).Select("id, default_forward_rule_id").Where("id = ?", req.ChannelID).First(&chMeta).Error; err == nil {
			channelDefaultRuleID = chMeta.DefaultForwardRuleID
		}
	}
	primaryTargetURL := ""
	if len(targets) > 0 {
		primaryTargetURL = targets[0].BaseURL
	}

	existingMap := map[string]string{}
	existingFwdMap := map[string][]uint64{}
	existingBillMap := map[string]uint64{}
	extMap := s.loadV1ModelExtMap()
	var bindings []pricing.ModelRuleBinding
	_ = s.readOnly().WithContext(ctx).Select("model, mid, billing_rule_id, forward_rule_ids").Find(&bindings).Error
	for _, b := range bindings {
		mid := cmp.Or(b.Mid, extMap[b.Model].Mid, "m-"+strconv.FormatUint(modelNumericID(b.Model), 10))
		existingMap[b.Model] = mid
		existingBillMap[b.Model] = b.BillingRuleID
		existingFwdMap[b.Model] = v1compat.ParseRuleIDList(b.ForwardRuleIDs)
	}
	var prices []relay.ModelPrice
	_ = s.readOnly().WithContext(ctx).Select("model").Find(&prices).Error
	for _, p := range prices {
		if _, ok := existingMap[p.Model]; !ok {
			mid := cmp.Or(extMap[p.Model].Mid, "m-"+strconv.FormatUint(modelNumericID(p.Model), 10))
			existingMap[p.Model] = mid
		}
	}

	providersList := s.listModelProvidersData()
	typesList := s.listModelTypesData()
	provByName := make(map[string]v1compat.ClassificationItem, len(providersList))
	for _, pv := range providersList {
		if pv.IsActive == 1 {
			provByName[strings.ToLower(strings.TrimSpace(pv.Name))] = pv
		}
	}
	typeByName := make(map[string]v1compat.ClassificationItem, len(typesList))
	for _, tp := range typesList {
		if tp.IsActive == 1 {
			typeByName[strings.ToLower(strings.TrimSpace(tp.Name))] = tp
		}
	}
	probeChannelHint := ""
	switch lowerPT := strings.ToLower(strings.TrimSpace(req.ProviderType)); lowerPT {
	case "", "openai", "custom", "兼容", "newapi", "high_availability_group":
	default:
		probeChannelHint = req.ProviderType
	}

	items := make([]probedUpstreamModelDTO, 0, len(discoveredOrder))
	var newCount, existingCount int
	for _, m := range discoveredOrder {
		vName := vendorHints[m]
		pID, pName, tID, tName, defFeatJSON := v1compat.InferModelProviderAndType(vName, "", m)
		if pID == 99 && probeChannelHint != "" {
			infID, infName, _, _, _ := v1compat.InferModelProviderAndType(probeChannelHint, "", m)
			if infID != 99 {
				pID, pName = infID, infName
			} else if pv, ok := provByName[strings.ToLower(strings.TrimSpace(probeChannelHint))]; ok {
				pID, pName = pv.ID, pv.Name
			}
		}
		if pv, ok := provByName[strings.ToLower(strings.TrimSpace(pName))]; ok {
			pID, pName = pv.ID, pv.Name
		} else if pv, ok := provByName[strings.ToLower(strings.TrimSpace(vName))]; ok {
			pID, pName = pv.ID, pv.Name
		}
		if tp, ok := typeByName[strings.ToLower(strings.TrimSpace(tName))]; ok {
			tID, tName = tp.ID, tp.Name
			if tp.DefaultFeatures != "" {
				defFeatJSON = tp.DefaultFeatures
			}
		}
		bID, fID := s.matchRulesForProviderAndType(cmp.Or(vName, pName), tName, m, primaryTargetURL, "", billingRules, forwardRules)
		if channelDefaultRuleID > 0 {
			fID = channelDefaultRuleID
		}
		existingMid, exists := existingMap[m]
		if existingBillMap[m] > 0 {
			bID = existingBillMap[m]
		}
		existingFwds := existingFwdMap[m]
		if len(existingFwds) > 0 && fID == 0 {
			fID = existingFwds[0]
		}
		conflict := exists && fID > 0 && len(existingFwds) > 0 && !slices.Contains(existingFwds, fID)
		if exists {
			existingCount++
		} else {
			newCount++
		}
		items = append(items, probedUpstreamModelDTO{
			ModelID:                m,
			Name:                   m,
			VendorName:             cmp.Or(vName, pName),
			ProviderID:             pID,
			ProviderName:           pName,
			TypeID:                 tID,
			TypeName:               tName,
			DefaultFeatures:        v1compat.ParseFeatureAttributes(defFeatJSON),
			SuggestedBillingRuleID: bID,
			SuggestedForwardRuleID: fID,
			ExistingForwardRuleIDs: existingFwds,
			ProtocolConflict:       conflict,
			Exists:                 exists,
			ExistingMid:            existingMid,
		})
	}

	slices.Sort(sources)
	sources = slices.Compact(sources)
	c.JSON(http.StatusOK, gin.H{
		"success":           true,
		"detected_base_url": detectedURL,
		"source":            strings.Join(sources, " + "),
		"total":             len(items),
		"new_count":         newCount,
		"existing_count":    existingCount,
		"data":              items,
	})
}

func (s *Server) v1ImportProbedModels(c *gin.Context) {
	ctx := c.Request.Context()
	var req struct {
		ChannelID *uint64  `json:"channel_id"`
		ModelIDs  []string `json:"model_ids"`
		Models    []struct {
			ModelID        string   `json:"model_id"`
			TargetModelID  string   `json:"target_model_id"`
			OriginalID     string   `json:"original_id"`
			ModelAlias     string   `json:"model_alias"`
			Name           string   `json:"name"`
			VendorName     string   `json:"vendor_name"`
			ProviderID     uint64   `json:"provider_id"`
			APIProviderID  uint64   `json:"api_provider_id"`
			TypeID         uint64   `json:"type_id"`
			Features       []string `json:"features"`
			BillingRuleID  uint64   `json:"billing_rule_id"`
			ForwardRuleID  uint64   `json:"forward_rule_id"`
			InputUSDPer1M  *decimal.Decimal `json:"input_usd_per_1m"`
			OutputUSDPer1M *decimal.Decimal `json:"output_usd_per_1m"`
			FixedUSD       *decimal.Decimal `json:"fixed_usd"`
		} `json:"models"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid import request")
		return
	}
	if len(req.Models) == 0 && len(req.ModelIDs) == 0 {
		fail(c, http.StatusBadRequest, "请选择至少一个模型")
		return
	}

	var billingRules []pricing.BillingRule
	_ = s.readOnly().WithContext(ctx).Order("sort_order DESC, id DESC").Find(&billingRules).Error
	var forwardRules []forward.ForwardRule
	_ = s.readOnly().WithContext(ctx).Order("sort_order DESC, id DESC").Find(&forwardRules).Error

	typesList := s.listModelTypesData()
	typeByID := make(map[uint64]v1compat.ClassificationItem, len(typesList))
	for _, tp := range typesList {
		typeByID[tp.ID] = tp
	}
	providersList := s.listModelProvidersData()
	provByID := make(map[uint64]v1compat.ClassificationItem, len(providersList))
	for _, pv := range providersList {
		provByID[pv.ID] = pv
	}

	type candidate struct {
		ModelID        string
		TargetModelID  string
		OriginalID     string
		ModelAlias     string
		Name           string
		VendorName     string
		ProviderID     uint64
		APIProviderID  uint64
		TypeID         uint64
		Features       []string
		BillingRuleID  uint64
		ForwardRuleID  uint64
		InputUSDPer1M  *decimal.Decimal
		OutputUSDPer1M *decimal.Decimal
		FixedUSD       *decimal.Decimal
	}
	var cands []candidate
	seen := map[string]bool{}
	for _, m := range req.Models {
		id := strings.TrimSpace(m.ModelID)
		targetID := cmp.Or(strings.TrimSpace(m.TargetModelID), id)
		if targetID == "" || seen[targetID] {
			continue
		}
		seen[targetID] = true
		cands = append(cands, candidate{
			ModelID: cmp.Or(id, targetID), TargetModelID: targetID,
			OriginalID: strings.TrimSpace(m.OriginalID), ModelAlias: strings.TrimSpace(m.ModelAlias),
			Name: cmp.Or(strings.TrimSpace(m.Name), targetID), VendorName: m.VendorName,
			ProviderID: m.ProviderID, APIProviderID: m.APIProviderID, TypeID: m.TypeID,
			Features: m.Features, BillingRuleID: m.BillingRuleID, ForwardRuleID: m.ForwardRuleID,
			InputUSDPer1M: m.InputUSDPer1M, OutputUSDPer1M: m.OutputUSDPer1M, FixedUSD: m.FixedUSD,
		})
	}
	for _, mid := range req.ModelIDs {
		id := strings.TrimSpace(mid)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		cands = append(cands, candidate{ModelID: id, TargetModelID: id, Name: id})
	}

	extMap := s.loadV1ModelExtMap()
	newExts := map[string]v1ModelExt{}
	ensureMids := map[string]string{}
	results := make([]gin.H, 0, len(cands))
	importedCount := 0
	var importedMids []string
	var importedNames []string
	channelFwdOverrides := map[string]uint64{}
	channelUpstreamMap := map[string]string{}
	channelModelUIDs := map[string]uint64{}
	nextUID := s.nextModelUID(ctx, s.db)

	importBaseURL := ""
	isOpenAIAggregatorChannel := false
	var openAIChatRuleID uint64
	if req.ChannelID != nil && *req.ChannelID > 0 {
		var importCh relay.Channel
		if err := s.db.WithContext(ctx).Where("owner_org_id=0").First(&importCh, *req.ChannelID).Error; err == nil {
			importBaseURL = strings.TrimSpace(importCh.BaseURL)
			chProv := strings.ToLower(strings.TrimSpace(importCh.Provider))
			presetType := ""
			presetSys := ""
			if importMeta, ok := s.loadV1ChannelMetaMap()[importCh.ID]; ok {
				presetType = strings.ToLower(strings.TrimSpace(importMeta.RawProviderType))
				if importMeta.PresetID != nil && *importMeta.PresetID > 0 {
					if cfg, ok2 := s.findV1ChannelConfig(*importMeta.PresetID); ok2 {
						if importBaseURL == "" {
							importBaseURL = strings.TrimSpace(cfg.BaseURL)
						}
						if presetType == "" {
							presetType = strings.ToLower(strings.TrimSpace(cfg.ProviderType))
						}
						presetSys = strings.ToLower(strings.TrimSpace(cfg.UpstreamSystem))
					}
				}
			}
			lowerImportBase := strings.ToLower(importBaseURL)
			isVendorHost := strings.Contains(lowerImportBase, "anthropic") ||
				strings.Contains(lowerImportBase, "googleapis") ||
				strings.Contains(lowerImportBase, "generativelanguage") ||
				strings.Contains(lowerImportBase, "volces") ||
				strings.Contains(lowerImportBase, "dashscope")
			isCompatType := func(v string) bool {
				switch v {
				case "openai", "newapi", "oneapi", "custom", "compatible", "兼容":
					return true
				default:
					return false
				}
			}
			if !isVendorHost && (isCompatType(chProv) || isCompatType(presetType) || isCompatType(presetSys)) {
				isOpenAIAggregatorChannel = true
			}
		}
		for _, fr := range forwardRules {
			if fr.IsActive == 1 && (fr.EID == "18992" || fr.Name == "OpenAI 兼容原生通道 (聊天)") {
				openAIChatRuleID = fr.ID
				break
			}
		}
	}

	for _, cand := range cands {
		modelKey := cmp.Or(cand.TargetModelID, cand.ModelID)
		upstreamID := cmp.Or(cand.ModelID, modelKey)

		var existingB pricing.ModelRuleBinding
		hasExisting := s.db.WithContext(ctx).Where("model = ?", modelKey).First(&existingB).Error == nil
		var existingFwds []uint64
		if hasExisting {
			existingFwds = v1compat.ParseRuleIDList(existingB.ForwardRuleIDs)
		}
		infProvID, infProvName, infTypeID, infTypeName, infDefFeat := v1compat.InferModelProviderAndType(cand.VendorName, "", modelKey)
		pID := cand.ProviderID
		if pID == 0 {
			pID = infProvID
		}
		pName := cmp.Or(provByID[pID].Name, infProvName)
		tID := cand.TypeID
		if tID == 0 {
			tID = infTypeID
		}
		tName := cmp.Or(typeByID[tID].Name, infTypeName, "聊天")
		numID := modelNumericID(modelKey)
		var uidVal uint64
		var mid string
		if hasExisting {
			uidVal = existingB.UID
			mid = cmp.Or(existingB.Mid, extMap[modelKey].Mid, "m-"+strconv.FormatUint(numID, 10))
		} else {
			uidVal = nextUID
			nextUID++
			if alloc, aerr := idgen.AllocateModelMID(s.db.WithContext(ctx), false); aerr == nil && alloc != "" {
				mid = alloc
			} else {
				mid = fmt.Sprintf("m-%d", uidVal)
			}
		}
		channelModelUIDs[modelKey] = uidVal
		if upstreamID != modelKey {
			channelUpstreamMap[modelKey] = upstreamID
		}
		if cand.ForwardRuleID > 0 && hasExisting && len(existingFwds) > 0 && existingFwds[0] != cand.ForwardRuleID {
			channelFwdOverrides[modelKey] = cand.ForwardRuleID
		} else if req.ChannelID != nil && *req.ChannelID > 0 && cand.ForwardRuleID == 0 && isOpenAIAggregatorChannel && tName == "聊天" && openAIChatRuleID > 0 && hasExisting && len(existingFwds) > 0 && existingFwds[0] != openAIChatRuleID {
			channelFwdOverrides[modelKey] = openAIChatRuleID
		}

		if !hasExisting {
			bID, fID := s.matchRulesForProviderAndType(pName, tName, modelKey, importBaseURL, "", billingRules, forwardRules)
			if isOpenAIAggregatorChannel && tName == "聊天" && openAIChatRuleID > 0 {
				fID = openAIChatRuleID
			}
			if cand.BillingRuleID > 0 {
				bID = cand.BillingRuleID
			}
			if cand.ForwardRuleID > 0 {
				fID = cand.ForwardRuleID
			}
			fwdJSON := "[]"
			if fID > 0 {
				fwdJSON = fmt.Sprintf("[%d]", fID)
			}
			feats := cand.Features
			if len(feats) == 0 {
				defRaw := cmp.Or(typeByID[tID].DefaultFeatures, infDefFeat)
				feats = v1compat.ParseFeatureAttributes(defRaw)
			}
			featBytes, _ := json.Marshal(feats)
			apiProvID := cand.APIProviderID
			if apiProvID == 0 {
				apiProvID = pID
			}
			origID := cmp.Or(cand.OriginalID, upstreamID)
			alias := cand.ModelAlias
			if alias == "" && upstreamID != modelKey {
				alias = upstreamID
			}

			p := relay.ModelPrice{Model: modelKey}
			var columns []string
			if cand.InputUSDPer1M != nil && cand.InputUSDPer1M.IsPositive() {
				p.InputUSDPer1M = *cand.InputUSDPer1M
				columns = append(columns, "input_usd_per_1m")
			}
			if cand.OutputUSDPer1M != nil && cand.OutputUSDPer1M.IsPositive() {
				p.OutputUSDPer1M = *cand.OutputUSDPer1M
				columns = append(columns, "output_usd_per_1m")
			}
			if cand.FixedUSD != nil && cand.FixedUSD.IsPositive() {
				p.PerCallUSD = *cand.FixedUSD
				columns = append(columns, "per_call_usd")
			}
			if err := upsertPriceColumns(s.db.WithContext(ctx), &p, columns); err != nil {
				fail(c, http.StatusInternalServerError, "save model price failed")
				return
			}
			meta := ModelMeta{
				Model:     modelKey,
				Vendor:    cmp.Or(cand.VendorName, pName),
				Category:  tName,
				Icon:      provByID[pID].Logo,
				UpdatedAt: s.now().UnixMilli(),
			}
			if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, UpdateAll: true}).Create(&meta).Error; err != nil {
				fail(c, http.StatusInternalServerError, "save model meta failed")
				return
			}
			binding := pricing.ModelRuleBinding{
				Model:               modelKey,
				DisplayName:         cand.Name,
				ModelAlias:          alias,
				BillingRuleID:       bID,
				ForwardRuleIDs:      fwdJSON,
				PreDeduction:        decimal.NewFromFloat(0.01),
				SiteDiscount:        decimal.NewFromInt(1),
				SiteDiscountEnabled: 0,
				GlobalDiscount:      decimal.NewFromInt(1),
				IsListed:            1,
				IsActive:            1,
				UID:                 uidVal,
				Mid:                 mid,
				OriginalID:          origID,
				ProviderID:          pID,
				APIProviderID:       apiProvID,
				TypeID:              tID,
				FeatureAttributes:   string(featBytes),
				GroupRatiosJSON:     "{}",
			}
			if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, DoNothing: true}).Create(&binding).Error; err != nil {
				fail(c, http.StatusInternalServerError, "save model binding failed")
				return
			}

			newExts[modelKey] = v1ModelExt{
				ProviderID:        pID,
				APIProviderID:     apiProvID,
				TypeID:            tID,
				OriginalID:        origID,
				Mid:               mid,
				FeatureAttributes: string(featBytes),
				GroupRatios:       "{}",
			}
			importedCount++
		} else {
			if len(existingFwds) == 0 && cand.ForwardRuleID > 0 {
				if fwdBytes, err := json.Marshal([]uint64{cand.ForwardRuleID}); err == nil {
					_ = s.db.WithContext(ctx).Model(&pricing.ModelRuleBinding{}).
						Where("model = ?", modelKey).
						Update("forward_rule_ids", string(fwdBytes)).Error
				}
			}
			if extMap[modelKey].Mid == "" {
				ensureMids[modelKey] = mid
			}
		}

		importedMids = append(importedMids, mid)
		importedNames = append(importedNames, modelKey)
		results = append(results, gin.H{
			"id":              cmp.Or(uidVal, numID),
			"mid":             mid,
			"model_id":        modelKey,
			"upstream_model":  upstreamID,
			"name":            cmp.Or(existingB.DisplayName, cand.Name),
			"provider_id":     pID,
			"type_id":         tID,
			"type_name":       tName,
			"forward_rule_id": channelFwdOverrides[modelKey],
			"is_new":          !hasExisting,
		})
	}

	if len(newExts) > 0 || len(ensureMids) > 0 {
		if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return updateSettingJSON(tx, v1KeyModelExt, map[string]v1ModelExt{}, func(m *map[string]v1ModelExt) error {
				if *m == nil {
					*m = make(map[string]v1ModelExt)
				}
				for k, v := range newExts {
					(*m)[k] = v
				}
				for k, mid := range ensureMids {
					ext := (*m)[k]
					if ext.Mid == "" {
						ext.Mid = mid
						(*m)[k] = ext
					}
				}
				return nil
			})
		}); err != nil {
			s.Log().Error("save imported model extensions", "err", err)
			fail(c, http.StatusInternalServerError, "save model extensions failed")
			return
		}
		s.invalidateSettingsCache()
	}

	if req.ChannelID != nil && *req.ChannelID > 0 {
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var ch relay.Channel
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_org_id=0").First(&ch, *req.ChannelID).Error; err != nil {
				return err
			}
			mergedNames, err := channelModelsForEdit(tx, &ch)
			if err != nil {
				return err
			}
			staleCSV := joinTrim(mergedNames) != ch.Models
			originalCount := len(mergedNames)
			for _, name := range importedNames {
				if !slices.Contains(mergedNames, name) {
					mergedNames = append(mergedNames, name)
				}
			}
			chUpdates := map[string]any{"models": joinTrim(mergedNames)}
			if len(channelUpstreamMap) > 0 {
				mapping := map[string]string{}
				if strings.TrimSpace(ch.ModelMapping) != "" {
					_ = json.Unmarshal([]byte(ch.ModelMapping), &mapping)
				}
				for k, v := range channelUpstreamMap {
					mapping[k] = v
				}
				if b, merr := json.Marshal(mapping); merr == nil {
					chUpdates["model_mapping"] = string(b)
				}
			}
			if err := tx.Model(&ch).Updates(chUpdates).Error; err != nil {
				return err
			}
			// Normalize the entire membership on first import, including
			// legacy models. Only the imported members get new overrides.
			if err := patchChannelModels(tx, &ch, channelPatch{models: mergedNames}); err != nil {
				return err
			}
			for _, name := range importedNames {
				upCols := map[string]any{}
				if fid := channelFwdOverrides[name]; fid > 0 {
					upCols["forward_rule_id"] = fid
				}
				if target := channelUpstreamMap[name]; target != "" {
					upCols["upstream_model"] = target
				}
				if uid := channelModelUIDs[name]; uid > 0 {
					upCols["model_uid"] = uid
				}
				if len(upCols) > 0 {
					if err := tx.Model(&relay.ChannelModelMeta{}).Where("channel_id=? AND model=? AND enabled=1", ch.ID, name).Updates(upCols).Error; err != nil {
						return err
					}
				}
			}
			return updateV1ChannelMeta(tx, ch.ID, func(meta *v1ChannelMeta) {
				if staleCSV || len(meta.ModelMids) == 0 {
					meta.ModelMids = slices.Clone(mergedNames[:originalCount])
				}
				for i, mid := range importedMids {
					if !slices.Contains(meta.ModelMids, mid) && !slices.Contains(meta.ModelMids, importedNames[i]) {
						meta.ModelMids = append(meta.ModelMids, mid)
					}
				}
			})
		})
		if err != nil {
			s.Log().Error("link imported models to channel", "channel", *req.ChannelID, "err", err)
			fail(c, http.StatusInternalServerError, "link imported channel models failed")
			return
		}
		s.invalidateSettingsCache()
	}

	s.writeAudit(c, "v1_models_import_probed", strconv.Itoa(importedCount), "imported probed upstream models")
	s.invalidateCache(relay.KindPrice, "")
	s.invalidateCache(relay.KindForwardRule, "")
	s.invalidateCache(relay.KindBillingRule, "")
	s.invalidateCache(relay.KindChannel, "")

	c.JSON(http.StatusOK, gin.H{
		"success":        true,
		"imported_count": importedCount,
		"total_count":    len(results),
		"models":         results,
	})
}

func resolveChannelUpstreamModelWithMeta(meta v1ChannelMeta, ch *relay.Channel, subID *uint64, targetModel, targetMid string) string {
	if len(meta.Config) > 0 {
		var cfg struct {
			HAModelMapping map[string]map[string]string `json:"ha_model_mapping"`
		}
		if json.Unmarshal(meta.Config, &cfg) == nil && subID != nil && *subID > 0 {
			if subMap := cfg.HAModelMapping[strconv.FormatUint(*subID, 10)]; subMap != nil {
				if mapped := cmp.Or(strings.TrimSpace(subMap[targetMid]), strings.TrimSpace(subMap[targetModel])); mapped != "" {
					return mapped
				}
			}
		}
	}
	return ch.UpstreamModel(targetModel)
}

func categoryProbeEndpoint(category string) string {
	switch strings.TrimSpace(category) {
	case "图片":
		return "/v1/images/generations"
	case "视频", "封装":
		return "/v1/video/generations"
	case "音频":
		return "/v1/audio/speech"
	case "向量":
		return "/v1/embeddings"
	case "排序":
		return "/v1/rerank"
	default:
		return "/v1/chat/completions"
	}
}

func deepMergeProbeMap(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		if subPatch, ok := v.(map[string]any); ok {
			if subBase, ok2 := out[k].(map[string]any); ok2 {
				out[k] = deepMergeProbeMap(subBase, subPatch)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func isVolcengineArkVideoProbe(category, upstreamModel, scenario, baseURL string, fwd *forward.ResolvedForward) bool {
	if category != "视频" && category != "封装" {
		return false
	}
	switch scenario {
	case "anthropic_messages", "gemini_native", "openai_responses", "stt":
		return false
	}
	lowerBase := strings.ToLower(baseURL)
	lowerModel := strings.ToLower(upstreamModel)
	targetType := ""
	if fwd != nil {
		targetType = strings.ToLower(strings.TrimSpace(fwd.TargetType))
	}
	return strings.Contains(lowerBase, "volces") ||
		strings.Contains(lowerModel, "seedance") ||
		strings.Contains(targetType, "volc") ||
		strings.Contains(targetType, "ark")
}

func probeCustomBodyWithoutBlankResolution(base, patch map[string]any) map[string]any {
	if len(patch) == 0 {
		return nil
	}
	baseRes, _ := base["resolution"].(string)
	if strings.TrimSpace(baseRes) == "" {
		return patch
	}
	rawRes, hasRes := patch["resolution"]
	if !hasRes {
		return patch
	}
	if resStr, ok := rawRes.(string); ok && strings.TrimSpace(resStr) == "" {
		cleaned := make(map[string]any, len(patch)-1)
		for k, v := range patch {
			if k == "resolution" {
				continue
			}
			cleaned[k] = v
		}
		return cleaned
	}
	return patch
}

func buildAndMergeProbePayload(category, upstreamModel, scenario, baseURL string, fwd *forward.ResolvedForward, customBody map[string]any) (relPath, authKind string, payload map[string]any) {
	relPath, authKind, payload = buildProbePayloadAndRoute(category, upstreamModel, scenario, baseURL, fwd)
	cleanedCustom := probeCustomBodyWithoutBlankResolution(payload, customBody)
	if isVolcengineArkVideoProbe(category, upstreamModel, scenario, baseURL, fwd) {
		const tinyPNGDataURI = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII="
		res := "480p"
		switch scenario {
		case "video_720p":
			res = "720p"
		case "video_1080p":
			res = "1080p"
		}
		base := map[string]any{
			"model":      upstreamModel,
			"prompt":     "calm ocean waves",
			"resolution": res,
			"duration":   5,
		}
		if scenario == "video_i2v" {
			base["image_url"] = tinyPNGDataURI
		}
		merged := deepMergeProbeMap(base, cleanedCustom)
		if _, exists := merged["model"]; !exists {
			merged["model"] = upstreamModel
		}
		payload = forward.BuildVolcengineVideoBody(upstreamModel, merged)
		if _, exists := payload["model"]; !exists {
			payload["model"] = upstreamModel
		}
		return relPath, authKind, payload
	}
	if len(cleanedCustom) > 0 {
		payload = deepMergeProbeMap(payload, cleanedCustom)
		if _, exists := payload["model"]; !exists && scenario != "gemini_native" {
			payload["model"] = upstreamModel
		}
	}
	return relPath, authKind, payload
}

func buildProbePayloadAndRoute(category, upstreamModel, scenario, baseURL string, fwd *forward.ResolvedForward) (relPath, authKind string, payload map[string]any) {
	relPath = categoryProbeEndpoint(category)
	authKind = "bearer"
	if fwd != nil && strings.TrimSpace(fwd.AuthType) != "" {
		at := strings.ToLower(strings.TrimSpace(fwd.AuthType))
		switch {
		case strings.Contains(at, "anthropic") || at == "x-api-key":
			authKind = "anthropic"
		case strings.Contains(at, "gemini") || strings.Contains(at, "google") || at == "x-goog-api-key":
			authKind = "gemini"
		case at == "volcengine_tts":
			authKind = "volcengine_tts"
		case at == "key":
			authKind = "key"
		case at == "token":
			authKind = "token"
		}
	}

	const tinyPNGDataURI = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII="
	lowerBase := strings.ToLower(baseURL)
	lowerModel := strings.ToLower(upstreamModel)
	targetType := ""
	if fwd != nil {
		targetType = strings.ToLower(strings.TrimSpace(fwd.TargetType))
	}

	switch scenario {
	case "anthropic_messages":
		relPath = "/v1/messages"
		authKind = "anthropic"
		payload = map[string]any{
			"model":      upstreamModel,
			"max_tokens": 16,
			"messages":   []map[string]any{{"role": "user", "content": "ping"}},
		}
	case "gemini_native":
		relPath = "/v1beta/models/" + upstreamModel + ":generateContent"
		authKind = "gemini"
		payload = map[string]any{
			"contents": []map[string]any{{"role": "user", "parts": []map[string]any{{"text": "ping"}}}},
		}
	case "openai_responses":
		relPath = "/v1/responses"
		payload = map[string]any{
			"model": upstreamModel,
			"input": "ping",
		}
	case "stream":
		relPath = "/v1/chat/completions"
		payload = map[string]any{
			"model":      upstreamModel,
			"messages":   []map[string]any{{"role": "user", "content": "ping"}},
			"max_tokens": 32,
			"stream":     true,
		}
	case "image_i2i":
		relPath = "/v1/images/generations"
		payload = map[string]any{
			"model":  upstreamModel,
			"prompt": "keep layout and enhance clarity",
			"image":  tinyPNGDataURI,
			"size":   "1024x1024",
			"n":      1,
		}
	case "stt":
		relPath = "/v1/audio/transcriptions"
		payload = map[string]any{
			"model":           upstreamModel,
			"response_format": "json",
			"language":        "zh",
		}
	default:
		switch category {
		case "向量":
			relPath = "/v1/embeddings"
			payload = map[string]any{"model": upstreamModel, "input": "ping"}
		case "排序":
			relPath = "/v1/rerank"
			payload = map[string]any{"model": upstreamModel, "query": "ping", "documents": []string{"ping pong", "hello"}}
		case "图片":
			switch targetType {
			case "dashscope_image":
				relPath = "/api/v1/services/aigc/multimodal-generation/generation"
				payload = map[string]any{
					"model":      upstreamModel,
					"input":      map[string]any{"prompt": "a minimal geometric cube"},
					"parameters": map[string]any{"size": "1024*1024", "n": 1},
				}
			case "gemini_image":
				relPath = "/v1beta/models/" + upstreamModel + ":generateContent"
				authKind = "gemini"
				payload = map[string]any{
					"contents":         []map[string]any{{"role": "user", "parts": []map[string]any{{"text": "a minimal geometric cube"}}}},
					"generationConfig": map[string]any{"responseModalities": []string{"TEXT", "IMAGE"}},
				}
			default:
				relPath = "/v1/images/generations"
				payload = map[string]any{"model": upstreamModel, "prompt": "a minimal geometric cube", "size": "1024x1024", "n": 1}
			}
		case "音频":
			if targetType == "volcengine_ark_audio" || (strings.Contains(lowerModel, "seed-audio") && !isVolcSeedAudio10(lowerModel, lowerBase)) {
				relPath = "/api/v3/contents/generations"
				authKind = "bearer"
				payload = map[string]any{
					"model": upstreamModel,
					"content": []map[string]any{
						{
							"type": "text",
							"text": "女声清晰自然地说道：欢迎体验音频生成。时长约 5 秒，无背景音乐。",
						},
					},
					"output_format": "wav",
					"audio_config": map[string]any{
						"sample_rate": 44100,
					},
					"watermark": false,
				}
			} else if targetType == "volcengine_audio_gen" {
				relPath = "/api/v3/tts/create"
				payload = map[string]any{
					"model":       upstreamModel,
					"text_prompt": "欢迎使用模型拨测",
					"audio_config": map[string]any{
						"format":        "mp3",
						"sample_rate":   44100,
						"speech_rate":   0,
						"loudness_rate": 0,
						"pitch_rate":    0,
					},
				}
			} else {
				relPath = "/v1/audio/speech"
				payload = map[string]any{"model": upstreamModel, "input": "ping", "voice": "alloy"}
			}
		case "视频", "封装":
			res := "480p"
			switch scenario {
			case "video_720p":
				res = "720p"
			case "video_1080p":
				res = "1080p"
			}
			isArk := strings.Contains(lowerBase, "volces") || strings.Contains(lowerModel, "seedance") || strings.Contains(targetType, "volc") || strings.Contains(targetType, "ark")
			if isArk {
				relPath = "/api/v3/contents/generations/tasks"
				content := []map[string]any{{"type": "text", "text": "calm ocean waves"}}
				if scenario == "video_i2v" {
					content = append(content, map[string]any{"type": "image_url", "image_url": map[string]any{"url": tinyPNGDataURI}})
				}
				payload = map[string]any{
					"model":                   upstreamModel,
					"content":                 content,
					"resolution":              res,
					"duration":                5,
					"execution_expires_after": 3600,
				}
			} else {
				relPath = "/v1/video/generations"
				payload = map[string]any{
					"model":      upstreamModel,
					"prompt":     "calm ocean waves",
					"resolution": res,
					"duration":   5,
				}
				if scenario == "video_i2v" {
					payload["image_url"] = tinyPNGDataURI
				}
			}
		default:
			relPath = "/v1/chat/completions"
			payload = map[string]any{
				"model":      upstreamModel,
				"messages":   []map[string]any{{"role": "user", "content": "ping"}},
				"max_tokens": 16,
			}
		}
	}

	if fwd != nil && strings.TrimSpace(fwd.UpstreamPath) != "" &&
		scenario != "anthropic_messages" && scenario != "gemini_native" && scenario != "openai_responses" && scenario != "stt" {
		up := strings.ReplaceAll(strings.TrimSpace(fwd.UpstreamPath), "${model}", upstreamModel)
		if strings.HasPrefix(up, "/") {
			relPath = up
		}
	}
	return relPath, authKind, payload
}

func unpackProbeSSEResponse(raw string) (map[string]any, bool) {
	lines := strings.Split(raw, "\n")
	var acc strings.Builder
	var lastUsage any
	chunkCount := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(data), &obj) != nil {
			continue
		}
		chunkCount++
		if u, ok := obj["usage"]; ok && u != nil {
			lastUsage = u
		}
		// OpenAI Chat Completions delta
		if choices, ok := obj["choices"].([]any); ok && len(choices) > 0 {
			if c0, ok := choices[0].(map[string]any); ok {
				if delta, ok := c0["delta"].(map[string]any); ok {
					if content, ok := delta["content"].(string); ok {
						acc.WriteString(content)
					}
					if reasoning, ok := delta["reasoning_content"].(string); ok && acc.Len() == 0 {
						acc.WriteString(reasoning)
					}
				}
			}
		}
		// Anthropic Messages SSE delta
		if delta, ok := obj["delta"].(map[string]any); ok {
			if txt, ok := delta["text"].(string); ok {
				acc.WriteString(txt)
			}
		}
		// OpenAI Responses API delta
		if deltaStr, ok := obj["delta"].(string); ok {
			acc.WriteString(deltaStr)
		}
		// Gemini SSE candidates
		if cands, ok := obj["candidates"].([]any); ok && len(cands) > 0 {
			if c0, ok := cands[0].(map[string]any); ok {
				if content, ok := c0["content"].(map[string]any); ok {
					if parts, ok := content["parts"].([]any); ok && len(parts) > 0 {
						if p0, ok := parts[0].(map[string]any); ok {
							if txt, ok := p0["text"].(string); ok {
								acc.WriteString(txt)
							}
						}
					}
				}
			}
		}
	}
	if chunkCount == 0 {
		return nil, false
	}
	out := map[string]any{
		"status":      "success",
		"stream":      true,
		"text":        acc.String(),
		"chunk_count": chunkCount,
	}
	if lastUsage != nil {
		out["usage"] = lastUsage
	}
	return out, true
}

func isAsyncProbeCategory(typeName string) bool {
	switch strings.TrimSpace(typeName) {
	case "视频", "图片", "音频", "封装":
		return true
	default:
		return false
	}
}

func probeIsDashscopeAsync(targetType, relPath string) bool {
	tt := strings.ToLower(strings.TrimSpace(targetType))
	if tt == "dashscope" || tt == "dashscope_image" {
		return true
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(relPath)), "/api/v1/services/aigc/")
}

func applyProbeAuthHeaders(req *http.Request, authKind, credPlain, targetType, relPath string, isPost bool) {
	switch authKind {
	case "anthropic":
		req.Header.Set("x-api-key", credPlain)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		req.Header.Set("x-goog-api-key", credPlain)
	case "volcengine_tts":
		req.Header.Set("X-Api-Key", credPlain)
	case "key":
		req.Header.Set("Authorization", "Key "+credPlain)
	case "token":
		req.Header.Set("Authorization", "Token "+credPlain)
	default:
		req.Header.Set("Authorization", "Bearer "+credPlain)
	}
	if isPost && probeIsDashscopeAsync(targetType, relPath) {
		req.Header.Set("X-DashScope-Async", "enable")
	}
}

func formatProbeCurlHeaders(authKind, targetType, relPath string) string {
	var authHdr string
	switch authKind {
	case "anthropic":
		authHdr = `-H "x-api-key: sk-****" -H "anthropic-version: 2023-06-01"`
	case "gemini":
		authHdr = `-H "x-goog-api-key: sk-****"`
	case "volcengine_tts":
		authHdr = `-H "X-Api-Key: sk-****"`
	case "key":
		authHdr = `-H "Authorization: Key sk-****"`
	case "token":
		authHdr = `-H "Authorization: Token sk-****"`
	default:
		authHdr = `-H "Authorization: Bearer sk-****"`
	}
	if probeIsDashscopeAsync(targetType, relPath) {
		authHdr += ` -H "X-DashScope-Async: enable"`
	}
	return authHdr
}

func isSyncResponseID(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(low, "chatcmpl-") ||
		strings.HasPrefix(low, "cmpl-") ||
		strings.HasPrefix(low, "msg_") ||
		strings.HasPrefix(low, "resp_") ||
		strings.HasPrefix(low, "cg-")
}

func extractProbeTaskID(v any) string {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	hasAsyncHint := normalizeProbeTaskStatus(extractProbeTaskStatus(m)) == "running"
	findKey := func(obj map[string]any) string {
		for _, k := range []string{"task_id", "taskId", "job_id", "id"} {
			if s, ok := obj[k].(string); ok {
				s = strings.TrimSpace(s)
				if s == "" {
					continue
				}
				if k == "id" && !hasAsyncHint && isSyncResponseID(s) {
					continue
				}
				return s
			}
		}
		return ""
	}
	if s := findKey(m); s != "" {
		return s
	}
	for _, nested := range []string{"data", "output", "result"} {
		if sub, ok := m[nested].(map[string]any); ok {
			if s := findKey(sub); s != "" {
				return s
			}
		}
	}
	return ""
}

func joinProbeBaseAndPath(baseTrim, relPath string) string {
	targetURL := baseTrim + relPath
	if strings.HasSuffix(baseTrim, "/v1") && strings.HasPrefix(relPath, "/v1/") {
		targetURL = baseTrim + strings.TrimPrefix(relPath, "/v1")
	} else if strings.HasSuffix(baseTrim, "/v1beta") && strings.HasPrefix(relPath, "/v1beta/") {
		targetURL = baseTrim + strings.TrimPrefix(relPath, "/v1beta")
	} else if strings.HasSuffix(baseTrim, "/api/v3") && strings.HasPrefix(relPath, "/api/v3/") {
		targetURL = baseTrim + strings.TrimPrefix(relPath, "/api/v3")
	}
	return targetURL
}

var (
	probeRequestTimeout      = 120 * time.Second
	probeMediaRequestTimeout = 300 * time.Second
	probeArkAudio15Timeout   = 600 * time.Second
	probePollTimeout         = 300 * time.Second
	probePollPerReqTimeout   = 30 * time.Second
	probePollInitialDelay    = 4 * time.Second
	probePollRetryDelay      = 2 * time.Second
)

func extractProbeTaskStatus(v any) string {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	checkMap := func(obj map[string]any) string {
		for _, k := range []string{"status", "task_status", "state", "task_state"} {
			if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.ToLower(strings.TrimSpace(s))
			}
		}
		return ""
	}
	if s := checkMap(m); s != "" {
		return s
	}
	for _, nested := range []string{"data", "output", "result"} {
		if sub, ok := m[nested].(map[string]any); ok {
			if s := checkMap(sub); s != "" {
				return s
			}
		}
	}
	return ""
}

func normalizeProbeTaskStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "succeeded", "success", "completed", "done", "finished":
		return "succeeded"
	case "failed", "error", "cancelled", "canceled", "expired", "timeout":
		return "failed"
	case "queued", "pending", "submitted", "running", "processing", "in_progress", "created",
		"waiting", "initializing", "starting", "submitting", "in_queue":
		return "running"
	default:
		return ""
	}
}

func probeHasTerminalMediaPayload(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return false
	}
	if ct, ok := m["content_type"].(string); ok {
		lowCT := strings.ToLower(strings.TrimSpace(ct))
		if strings.HasPrefix(lowCT, "audio/") || strings.HasPrefix(lowCT, "image/") || strings.HasPrefix(lowCT, "video/") {
			return true
		}
	}
	hasNonEmptyURL := func(obj map[string]any, keys ...string) bool {
		for _, k := range keys {
			if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
				return true
			}
		}
		return false
	}
	hasNonEmptySlice := func(obj map[string]any, keys ...string) bool {
		for _, k := range keys {
			if arr, ok := obj[k].([]any); ok && len(arr) > 0 {
				return true
			}
		}
		return false
	}
	if hasNonEmptyURL(m, "video_url", "image_url", "audio_url", "audio", "url") {
		return true
	}
	if hasNonEmptySlice(m, "images", "audios", "clips", "candidates") {
		return true
	}
	if c, ok := m["content"].(map[string]any); ok {
		if hasNonEmptyURL(c, "video_url", "image_url", "audio_url") ||
			hasNonEmptySlice(c, "audios", "subtitles") {
			return true
		}
	}
	if out, ok := m["output"].(map[string]any); ok {
		if hasNonEmptyURL(out, "video_url", "image_url", "audio_url", "audio") ||
			hasNonEmptySlice(out, "results", "choices") {
			return true
		}
	}
	if dataMap, ok := m["data"].(map[string]any); ok {
		if hasNonEmptyURL(dataMap, "video_url", "image_url", "audio_url", "audio") {
			return true
		}
		if tr, ok := dataMap["task_result"].(map[string]any); ok {
			if hasNonEmptySlice(tr, "videos", "images", "audios") {
				return true
			}
		}
	}
	if arr, ok := m["data"].([]any); ok && len(arr) > 0 {
		if first, ok := arr[0].(map[string]any); ok {
			if _, hasURL := first["url"]; hasURL {
				return true
			}
			if _, hasB64 := first["b64_json"]; hasB64 {
				return true
			}
		}
	}
	return false
}

func resolveProbePollPath(relPath, upstreamModel, taskID string, fwd *forward.ResolvedForward) string {
	if fwd != nil && strings.TrimSpace(fwd.PollPath) != "" {
		return forward.ExpandUpstreamPath(strings.TrimSpace(fwd.PollPath), upstreamModel, taskID)
	}
	lowRel := strings.ToLower(strings.TrimSpace(relPath))
	switch {
	case strings.Contains(lowRel, "/api/v3/contents/generations/tasks"):
		return "/api/v3/contents/generations/tasks/" + taskID
	case strings.Contains(lowRel, "/api/v1/services/"):
		return "/api/v1/tasks/" + taskID
	case strings.Contains(lowRel, "/ent/v2/"):
		return "/ent/v2/tasks/" + taskID + "/creations"
	default:
		return strings.TrimRight(relPath, "/") + "/" + taskID
	}
}

func extractProbeExplicitPollEndpoint(v any) string {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	check := func(obj map[string]any) string {
		for _, k := range []string{"status_url", "poll_url"} {
			if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		if urls, ok := obj["urls"].(map[string]any); ok {
			if s, ok := urls["get"].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	if s := check(m); s != "" {
		return s
	}
	if sub, ok := m["data"].(map[string]any); ok {
		return check(sub)
	}
	return ""
}

func resolveProbePollURL(baseTrim, relPath, upstreamModel, taskID string, initResp any, fwd *forward.ResolvedForward) (string, string) {
	if explicit := extractProbeExplicitPollEndpoint(initResp); explicit != "" {
		if strings.HasPrefix(explicit, "/") {
			return joinProbeBaseAndPath(baseTrim, explicit), explicit
		}
		if baseParsed, err1 := url.Parse(baseTrim); err1 == nil {
			if expParsed, err2 := url.Parse(explicit); err2 == nil &&
				expParsed.Scheme != "" && expParsed.Host != "" &&
				strings.EqualFold(expParsed.Scheme, baseParsed.Scheme) &&
				strings.EqualFold(expParsed.Host, baseParsed.Host) {
				return explicit, expParsed.RequestURI()
			}
		}
	}
	pollPath := resolveProbePollPath(relPath, upstreamModel, taskID, fwd)
	return joinProbeBaseAndPath(baseTrim, pollPath), pollPath
}

func (s *Server) pollProbeAsyncTask(
	ctx context.Context,
	pollURL, authKind, credPlain, targetType string,
) (finalResp any, terminalStatus string, attempts int, errMsg string) {
	deadline := time.Now().Add(probePollTimeout)
	const maxConsecutiveErrors = 5
	consecutiveErrs := 0

	for time.Now().Before(deadline) {
		attempts++
		wait := probePollRetryDelay
		if attempts <= 2 {
			wait = probePollInitialDelay
		} else if attempts == 3 && probePollInitialDelay > probePollRetryDelay {
			wait = (probePollInitialDelay + probePollRetryDelay) / 2
		}
		if rem := time.Until(deadline); rem < wait {
			wait = rem
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return finalResp, "cancelled", attempts, "轮询已取消"
			case <-timer.C:
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx, probePollPerReqTimeout)
		pReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, pollURL, nil)
		if err != nil {
			cancel()
			return finalResp, "error", attempts, err.Error()
		}
		applyProbeAuthHeaders(pReq, authKind, credPlain, targetType, pollURL, false)
		resp, doErr := s.upstreamHTTPClientWithTimeout(0).Do(pReq)
		if doErr != nil {
			cancel()
			consecutiveErrs++
			if consecutiveErrs >= maxConsecutiveErrors {
				return finalResp, "error", attempts, "轮询连续失败: " + doErr.Error()
			}
			continue
		}
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		resp.Body.Close()
		cancel()

		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			return finalResp, "error", attempts, fmt.Sprintf("轮询返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
		}
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
			consecutiveErrs++
			if consecutiveErrs >= maxConsecutiveErrors {
				return finalResp, "error", attempts, fmt.Sprintf("轮询连续返回 HTTP %d", resp.StatusCode)
			}
			continue
		}

		consecutiveErrs = 0
		var parsed any
		if json.Unmarshal(bodyBytes, &parsed) != nil {
			parsed = gin.H{"raw": strings.TrimSpace(string(bodyBytes))}
		}
		finalResp = parsed

		norm := normalizeProbeTaskStatus(extractProbeTaskStatus(parsed))
		if norm == "succeeded" || (norm == "" && probeHasTerminalMediaPayload(parsed)) {
			return finalResp, "succeeded", attempts, ""
		}
		if norm == "failed" {
			msg := "异步任务执行失败"
			if m, ok := parsed.(map[string]any); ok {
				if eObj, ok := m["error"].(map[string]any); ok {
					if em, ok := eObj["message"].(string); ok && strings.TrimSpace(em) != "" {
						msg = em
					}
				} else if em, ok := m["message"].(string); ok && strings.TrimSpace(em) != "" {
					msg = em
				}
			}
			return finalResp, "failed", attempts, msg
		}
	}

	return finalResp, "timeout", attempts, fmt.Sprintf("轮询超时 (%ds)，任务仍在后台执行", int(probePollTimeout.Seconds()))
}

func (s *Server) v1TestChannel(c *gin.Context) {
	if s.relay == nil {
		fail(c, http.StatusServiceUnavailable, "relay not configured")
		return
	}
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	var ch relay.Channel
	if err := s.db.WithContext(ctx).Where("owner_org_id = 0").First(&ch, id).Error; err != nil {
		fail(c, http.StatusNotFound, "channel not found")
		return
	}
	if relay.LegacyTextConverter(ch.Converter) {
		fail(c, http.StatusBadRequest, "legacy text channels require a complete Chat request")
		return
	}
	var req struct {
		Model         string         `json:"model"`
		ForwardRuleID *uint64        `json:"forward_rule_id"`
		SubChannelID  *uint64        `json:"sub_channel_id"`
		Scenario      string         `json:"scenario"`
		EntryPath     string         `json:"entry_path"`
		CustomBody    map[string]any `json:"custom_body"`
	}
	_ = c.ShouldBindJSON(&req)

	rawInputModel := strings.TrimSpace(req.Model)
	targetModel := rawInputModel
	if targetModel != "" {
		if resolved, _ := s.resolveCanonicalChannelModels(ctx, []string{targetModel}); len(resolved) > 0 {
			targetModel = resolved[0]
		}
	}
	if targetModel == "" {
		for item := range strings.SplitSeq(ch.Models, ",") {
			if m := strings.TrimSpace(item); m != "" {
				targetModel = m
				break
			}
		}
	}
	if targetModel == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"err_msg": "channel has no models configured",
			"latency": 0,
		})
		return
	}

	meta := s.loadV1ChannelMetaMap()[ch.ID]
	chCopy := ch
	var activeSubID *uint64
	upstreamSource := "渠道直连配置"
	if req.SubChannelID != nil && *req.SubChannelID > 0 {
		activeSubID = req.SubChannelID
		if subCfg, found := s.findV1ChannelConfig(*req.SubChannelID); found {
			upstreamSource = "高可用子渠道: " + subCfg.Name
			if subCfg.BaseURL != "" {
				chCopy.BaseURL = subCfg.BaseURL
			}
			if subCfg.APIKeyEnc != "" {
				chCopy.CredentialEnc = subCfg.APIKeyEnc
			}
			if subCfg.ProviderType != "" {
				chCopy.Provider = mapTkeProviderToRelay(subCfg.ProviderType)
			}
		}
	} else if primary, _ := s.resolveV1SubChannels(meta.PresetID, meta.Config); primary != nil {
		pID := primary.ID
		activeSubID = &pID
		isDirectPreset := meta.PresetID != nil && *meta.PresetID > 0 && meta.RawProviderType != "high_availability_group"
		if isDirectPreset {
			upstreamSource = "上游配置预设: " + primary.Name
		} else {
			upstreamSource = "高可用首项子渠道: " + primary.Name
		}
		if primary.BaseURL != "" && (isDirectPreset || chCopy.BaseURL == "" || chCopy.BaseURL == "https://api.openai.com") {
			chCopy.BaseURL = primary.BaseURL
		}
		if primary.APIKeyEnc != "" {
			chCopy.CredentialEnc = primary.APIKeyEnc
		}
		if isDirectPreset && primary.ProviderType != "" {
			chCopy.Provider = mapTkeProviderToRelay(primary.ProviderType)
		}
	}

	ext := s.loadV1ModelExtMap()[targetModel]
	var binding pricing.ModelRuleBinding
	_ = s.db.WithContext(ctx).Where("model = ?", targetModel).First(&binding).Error
	captureEnabled := binding.IsActive == 1 && binding.EnableLogContent == 1
	targetMid := cmp.Or(binding.Mid, ext.Mid, rawInputModel)
	upstreamModel := resolveChannelUpstreamModelWithMeta(meta, &chCopy, activeSubID, targetModel, targetMid)

	_, _, _, typeName, _ := v1compat.InferModelProviderAndType("", "", targetModel)
	resolvedTypeID := cmp.Or(binding.TypeID, ext.TypeID)
	if resolvedTypeID > 0 {
		for _, tp := range s.listModelTypesData() {
			if tp.ID == resolvedTypeID {
				typeName = tp.Name
				break
			}
		}
	}

	scenario := cmp.Or(strings.TrimSpace(req.Scenario), "default")
	var explicitRule *forward.ForwardRule
	if req.ForwardRuleID != nil && *req.ForwardRuleID > 0 {
		var fr forward.ForwardRule
		if err := s.readOnly().WithContext(ctx).First(&fr, *req.ForwardRuleID).Error; err == nil {
			explicitRule = &fr
			if strings.TrimSpace(fr.Category) != "" {
				typeName = strings.TrimSpace(fr.Category)
			}
		}
	}

	entryPath := strings.TrimSpace(req.EntryPath)
	if entryPath == "" {
		switch scenario {
		case "anthropic_messages":
			entryPath = "/v1/messages"
		case "gemini_native":
			entryPath = "/v1beta/models/${model}:generateContent"
		case "openai_responses":
			entryPath = "/v1/responses"
		case "stt":
			entryPath = "/v1/audio/transcriptions"
		default:
			entryPath = categoryProbeEndpoint(typeName)
		}
	}

	var resolvedFwd *forward.ResolvedForward
	if explicitRule != nil {
		if parsed, perr := forward.ParseForwardConfig(
			explicitRule.ConfigJSON,
			categoryProbeEndpoint(typeName),
			entryPath,
			explicitRule.EID,
			explicitRule.ID,
			explicitRule.Name,
			upstreamModel,
		); perr == nil {
			resolvedFwd = &parsed
		}
	} else if s.forwardResolver != nil {
		var chModelFwdID uint64
		var cm relay.ChannelModelMeta
		if err := s.readOnly().WithContext(ctx).Select("forward_rule_id").
			Where("channel_id = ? AND model = ? AND enabled = 1", ch.ID, targetModel).
			First(&cm).Error; err == nil {
			chModelFwdID = cm.ForwardRuleID
		}
		if fwd, ferr := s.forwardResolver.ResolveForChannelModel(ctx, s.db, chModelFwdID, chCopy.DefaultForwardRuleID, targetModel, typeName, entryPath); ferr == nil && fwd != nil {
			resolvedFwd = fwd
		}
	}
	if resolvedFwd == nil && (typeName == "视频" || typeName == "封装") {
		resolvedFwd = forward.InferVideoForwardFromBaseURL(chCopy.BaseURL)
	}

	relPath, authKind, payload := buildAndMergeProbePayload(typeName, upstreamModel, scenario, chCopy.BaseURL, resolvedFwd, req.CustomBody)

	var matchedRule gin.H
	var cascadePreflight gin.H
	if resolvedFwd != nil {
		ruleCat := typeName
		if explicitRule != nil && explicitRule.Category != "" {
			ruleCat = explicitRule.Category
		}
		matchedRule = gin.H{
			"id":             resolvedFwd.RuleID,
			"eid":            resolvedFwd.EID,
			"name":           resolvedFwd.RuleName,
			"category":       ruleCat,
			"target_type":    cmp.Or(resolvedFwd.TargetType, chCopy.Provider, "openai"),
			"upstream_path":  cmp.Or(resolvedFwd.UpstreamPath, relPath),
			"auth_type":      cmp.Or(resolvedFwd.AuthType, authKind),
			"is_cascade":     resolvedFwd.IsCascade,
			"cascade_engine": resolvedFwd.CascadeEngine,
			"asset_convert":  resolvedFwd.AssetConvert,
			"fast_response":  resolvedFwd.FastResponse,
		}
		if resolvedFwd.IsCascade {
			cascadePreflight = gin.H{
				"engine":      cmp.Or(resolvedFwd.CascadeEngine, "cascade"),
				"ready":       true,
				"message":     fmt.Sprintf("已命中级联规则 %s，支持多分辨率超分与倍率换算", cmp.Or(resolvedFwd.EID, resolvedFwd.RuleName)),
				"crop_480p":   resolvedFwd.Crop480p,
				"crop_timing": cmp.Or(resolvedFwd.CropTiming, "before_enhance"),
			}
		}
	} else {
		matchedRule = gin.H{
			"target_type":   cmp.Or(chCopy.Provider, "openai"),
			"upstream_path": relPath,
			"auth_type":     authKind,
			"category":      typeName,
		}
	}

	baseTrim := strings.TrimRight(chCopy.BaseURL, "/")
	targetURL := joinProbeBaseAndPath(baseTrim, relPath)

	mappingDesc := "未配置模型重命名映射，直通上游模型名"
	if upstreamModel != targetModel {
		mappingDesc = fmt.Sprintf("命中渠道映射：%s ➞ %s", targetModel, upstreamModel)
	}
	ruleDesc := fmt.Sprintf("默认协议 %s · 鉴权 %s · 路径 %s", cmp.Or(chCopy.Provider, "openai"), authKind, relPath)
	if resolvedFwd != nil && resolvedFwd.RuleName != "" {
		ruleDesc = fmt.Sprintf("命中规则 [%s] %s (%s / %s) · %s ➞ %s",
			resolvedFwd.EID, resolvedFwd.RuleName, cmp.Or(resolvedFwd.TargetType, "openai"), cmp.Or(resolvedFwd.AuthType, authKind), entryPath, relPath)
	}
	traceSteps := []gin.H{
		{
			"step":   1,
			"stage":  "channel_route",
			"title":  "渠道与上游节点解析",
			"detail": fmt.Sprintf("%s · BaseURL: %s", upstreamSource, baseTrim),
			"status": "pass",
		},
		{
			"step":   2,
			"stage":  "model_mapping",
			"title":  "模型类型与别名映射",
			"detail": fmt.Sprintf("分类: %s · %s", typeName, mappingDesc),
			"status": "pass",
		},
		{
			"step":   3,
			"stage":  "forward_rule",
			"title":  "转发协议与路径重写",
			"detail": ruleDesc,
			"status": "pass",
		},
		{
			"step":   4,
			"stage":  "request_build",
			"title":  "场景报文组装",
			"detail": fmt.Sprintf("场景: %s · 目标端点: %s", scenario, targetURL),
			"status": "pass",
		},
	}

	targetType := ""
	if resolvedFwd != nil {
		targetType = strings.TrimSpace(resolvedFwd.TargetType)
	}

	bodyBytes, _ := json.Marshal(payload)
	buildCurl := func() string {
		authHdr := formatProbeCurlHeaders(authKind, targetType, relPath)
		return fmt.Sprintf(`curl -X POST %q -H "Content-Type: application/json" %s -d '%s'`, targetURL, authHdr, string(bodyBytes))
	}

	var configID uint64
	if activeSubID != nil {
		configID = *activeSubID
	}
	if !s.credentialLeases.AllowsUnmanagedAccess(ctx, ch.ID, configID) {
		fail(c, http.StatusConflict, "请使用托管凭据的独立测试入口")
		return
	}
	credPlain := s.decryptConfigSecret(chCopy.CredentialEnc)
	if !usableChannelKey(credPlain) {
		traceSteps = append(traceSteps, gin.H{
			"step":   5,
			"stage":  "upstream_response",
			"title":  "上游凭证校验失败",
			"detail": "当前渠道或子渠道未配置有效的上游 API Key",
			"status": "error",
		})
		c.JSON(http.StatusOK, gin.H{
			"success":           false,
			"err_msg":           "当前渠道或子渠道未配置有效的上游 API Key",
			"latency":           0,
			"status":            0,
			"entry_path":        entryPath,
			"upstream_url":      targetURL,
			"upstream_model":    upstreamModel,
			"category":          typeName,
			"scenario":          scenario,
			"matched_rule":      matchedRule,
			"cascade_preflight": cascadePreflight,
			"trace_steps":       traceSteps,
			"request_data":      payload,
			"curl_command":      buildCurl(),
		})
		return
	}

	initialTimeout := probeRequestTimeout
	if strings.EqualFold(targetType, "volcengine_ark_audio") {
		initialTimeout = probeArkAudio15Timeout
	} else if isAsyncProbeCategory(typeName) {
		initialTimeout = probeMediaRequestTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, initialTimeout)
	defer cancel()
	upReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	applyProbeAuthHeaders(upReq, authKind, credPlain, targetType, relPath, true)
	t0 := time.Now()
	resp, doErr := s.upstreamHTTPClientWithTimeout(0).Do(upReq)
	frtMs := time.Since(t0).Milliseconds()
	latency := frtMs
	if doErr != nil {
		traceSteps = append(traceSteps, gin.H{
			"step":   5,
			"stage":  "upstream_response",
			"title":  "上游网络请求异常",
			"detail": fmt.Sprintf("耗时 %dms · %s", latency, doErr.Error()),
			"status": "error",
		})
		usage, feat, usageSrc := extractProbeUsageAndFeatures(typeName, scenario, payload, nil, false)
		costUSD, billPID, billDetail := s.computeProbeCost(ctx, &ch, targetModel, &binding, usage, feat, false)
		reqJSON, _ := json.Marshal(payload)
		errJSON, _ := json.Marshal(gin.H{
			"_upstream_status": 0,
			"_upstream_error":  gin.H{"connection_error": doErr.Error()},
		})
		probeContent := buildProbeInvocationContent(captureEnabled, reqJSON, bodyBytes, errJSON, usage, false, billDetail)
		invID, logID := s.recordProbeInvocation(c, &chCopy, activeSubID, targetModel, typeName, scenario, authKind, resolvedFwd, billPID, costUSD, usage, usageSrc, 0, scenario == "stream", 1, int(frtMs), int(latency), "", "probe_network_error", false, probeContent)
		traceSteps = append(traceSteps, gin.H{
			"step":   6,
			"stage":  "billing_log",
			"title":  "统一计费与使用日志入库",
			"detail": fmt.Sprintf("费用 $%s (%s) · 日志 %s", costUSD.String(), billDetail, cmp.Or(logID, "未写入")),
			"status": "normal",
		})
		c.JSON(http.StatusOK, gin.H{
			"success":           false,
			"err_msg":           "upstream unreachable: " + doErr.Error(),
			"latency":           latency,
			"status":            0,
			"entry_path":        entryPath,
			"upstream_url":      targetURL,
			"upstream_model":    upstreamModel,
			"category":          typeName,
			"scenario":          scenario,
			"matched_rule":      matchedRule,
			"cascade_preflight": cascadePreflight,
			"log_id":            logID,
			"invocation_id":     invID,
			"cost_usd":          costUSD.StringFixed(6),
			"billing_rule_pid":  billPID,
			"billing_detail":    billDetail,
			"trace_steps":       traceSteps,
			"request_data":      payload,
			"response_data": gin.H{
				"_upstream_status": 0,
				"_upstream_error":  gin.H{"connection_error": doErr.Error()},
			},
			"curl_command": buildCurl(),
		})
		return
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	rawText := string(respBytes)
	okResp := resp.StatusCode >= 200 && resp.StatusCode < 300
	var parsedResp any
	isStreamResp := scenario == "stream"
	if okResp {
		ctLower := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
		isBinaryMedia := strings.HasPrefix(ctLower, "audio/") ||
			strings.HasPrefix(ctLower, "image/") ||
			strings.HasPrefix(ctLower, "video/") ||
			strings.HasPrefix(ctLower, "application/octet-stream")
		isSSE := strings.Contains(ctLower, "text/event-stream") ||
			strings.Contains(rawText, "\ndata:") || strings.HasPrefix(strings.TrimSpace(rawText), "data:")
		if isSSE {
			if sseObj, ok := unpackProbeSSEResponse(rawText); ok {
				parsedResp = sseObj
				isStreamResp = true
			}
		} else if isBinaryMedia {
			parsedResp = gin.H{
				"status":       "success",
				"content_type": ctLower,
				"bytes":        len(respBytes),
			}
		}
		if parsedResp == nil {
			if json.Unmarshal(respBytes, &parsedResp) != nil {
				preview := rawText
				if len(preview) > 500 {
					preview = preview[:500]
				}
				parsedResp = gin.H{"status": "success", "raw": preview}
			}
		}
	} else {
		var errBody any
		if json.Unmarshal(respBytes, &errBody) != nil {
			errBody = gin.H{"raw_error": strings.TrimSpace(rawText)}
		}
		parsedResp = gin.H{
			"_upstream_status": resp.StatusCode,
			"_upstream_error":  errBody,
		}
	}

	errMsg := ""
	respTraceDetail := fmt.Sprintf("HTTP %d · 耗时 %dms", resp.StatusCode, latency)
	respTraceStatus := "pass"
	taskID := ""
	isAsyncCat := isAsyncProbeCategory(typeName)
	if !okResp {
		respTraceStatus = "error"
		errMsg = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(rawText))
		if len(errMsg) > 300 {
			errMsg = truncateRunes(errMsg, 300)
		}
		respTraceDetail = fmt.Sprintf("HTTP %d 失败 · 耗时 %dms", resp.StatusCode, latency)
	} else if tid := extractProbeTaskID(parsedResp); tid != "" && isAsyncCat {
		taskID = tid
		respTraceDetail = fmt.Sprintf("HTTP %d · 耗时 %dms · 异步任务 ID: %s", resp.StatusCode, latency, taskID)
	} else if sseMap, ok := parsedResp.(map[string]any); ok && sseMap["stream"] == true {
		respTraceDetail = fmt.Sprintf("HTTP %d · 耗时 %dms · SSE 流式聚合 %v 帧", resp.StatusCode, latency, sseMap["chunk_count"])
	}
	traceSteps = append(traceSteps, gin.H{
		"step":   5,
		"stage":  "upstream_response",
		"title":  "上游响应与解包",
		"detail": respTraceDetail,
		"status": respTraceStatus,
	})

	// Align with tkeapi: for async video/image/audio tasks returning a task_id without terminal media payload,
	// poll upstream until terminal state so the final result & billing usage are captured.
	pollAttempts := 0
	initStatus := normalizeProbeTaskStatus(extractProbeTaskStatus(parsedResp))
	shouldPoll := okResp && taskID != "" && isAsyncCat &&
		initStatus != "succeeded" && initStatus != "failed" && !probeHasTerminalMediaPayload(parsedResp)
	if shouldPoll {
		pollURL, pollDisplayPath := resolveProbePollURL(baseTrim, relPath, upstreamModel, taskID, parsedResp, resolvedFwd)
		polledResp, termStatus, attempts, pollErr := s.pollProbeAsyncTask(ctx, pollURL, authKind, credPlain, targetType)
		pollAttempts = attempts
		latency = time.Since(t0).Milliseconds()
		if polledResp != nil {
			parsedResp = polledResp
		}
		switch termStatus {
		case "succeeded":
			traceSteps = append(traceSteps, gin.H{
				"step":   6,
				"stage":  "task_poll",
				"title":  "异步任务轮询终态",
				"detail": fmt.Sprintf("任务 %s 执行成功 · 轮询 %d 次 · 总耗时 %dms · 轮询路径 %s", taskID, attempts, latency, pollDisplayPath),
				"status": "pass",
			})
		case "failed":
			okResp = false
			errMsg = cmp.Or(pollErr, "异步任务执行失败")
			traceSteps = append(traceSteps, gin.H{
				"step":   6,
				"stage":  "task_poll",
				"title":  "异步任务轮询终态",
				"detail": fmt.Sprintf("任务 %s 失败 (%s) · 轮询 %d 次 · 总耗时 %dms", taskID, errMsg, attempts, latency),
				"status": "error",
			})
		case "error", "cancelled":
			okResp = false
			errMsg = cmp.Or(pollErr, "异步任务轮询失败")
			traceSteps = append(traceSteps, gin.H{
				"step":   6,
				"stage":  "task_poll",
				"title":  "异步任务轮询异常",
				"detail": fmt.Sprintf("任务 %s 轮询异常 (%s) · 轮询 %d 次 · 总耗时 %dms", taskID, errMsg, attempts, latency),
				"status": "error",
			})
		default:
			traceSteps = append(traceSteps, gin.H{
				"step":   6,
				"stage":  "task_poll",
				"title":  "异步任务轮询状态",
				"detail": fmt.Sprintf("任务 %s 结束态=%s (%s) · 轮询 %d 次 · 总耗时 %dms", taskID, termStatus, pollErr, attempts, latency),
				"status": "warn",
			})
		}
	}

	usage, feat, usageSrc := extractProbeUsageAndFeatures(typeName, scenario, payload, parsedResp, okResp)
	costUSD, billPID, billDetail := s.computeProbeCost(ctx, &ch, targetModel, &binding, usage, feat, okResp)
	upstreamReqID := cmp.Or(taskID, extractProbeResponseID(parsedResp), strings.TrimSpace(resp.Header.Get("X-Request-Id")))
	errBrief := ""
	if !okResp {
		errBrief = fmt.Sprintf("http_%d", resp.StatusCode)
	}
	reqJSON, _ := json.Marshal(payload)
	respJSON, _ := json.Marshal(parsedResp)
	probeContent := buildProbeInvocationContent(captureEnabled, reqJSON, bodyBytes, respJSON, usage, okResp, billDetail)
	invID, logID := s.recordProbeInvocation(
		c, &chCopy, activeSubID, targetModel, typeName, scenario, authKind, resolvedFwd,
		billPID, costUSD, usage, usageSrc, resp.StatusCode, isStreamResp,
		1+pollAttempts, int(frtMs), int(latency), upstreamReqID, errBrief, okResp, probeContent,
	)
	traceSteps = append(traceSteps, gin.H{
		"step":   len(traceSteps) + 1,
		"stage":  "billing_log",
		"title":  "统一计费与使用日志入库",
		"detail": fmt.Sprintf("实计费用 $%s (%s) · 使用日志 %s", costUSD.StringFixed(6), cmp.Or(billPID, "默认价目"), cmp.Or(logID, "未写入")),
		"status": map[bool]string{true: "pass", false: "normal"}[okResp],
	})

	c.JSON(http.StatusOK, gin.H{
		"success":           okResp,
		"err_msg":           errMsg,
		"latency":           latency,
		"status":            resp.StatusCode,
		"entry_path":        entryPath,
		"upstream_url":      targetURL,
		"upstream_model":    upstreamModel,
		"category":          typeName,
		"scenario":          scenario,
		"matched_rule":      matchedRule,
		"cascade_preflight": cascadePreflight,
		"task_id":           taskID,
		"log_id":            logID,
		"invocation_id":     invID,
		"cost_usd":          costUSD.StringFixed(6),
		"billing_rule_pid":  billPID,
		"billing_detail":    billDetail,
		"usage": gin.H{
			"prompt_tokens":     usage.Prompt,
			"completion_tokens": usage.Completion,
			"cached_tokens":     usage.Cached,
			"reasoning_tokens":  usage.ReasoningTokens,
			"total_tokens":      usage.Total,
		},
		"trace_steps":   traceSteps,
		"request_data":  payload,
		"response_data": parsedResp,
		"curl_command":  buildCurl(),
	})
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func extractProbeResponseID(v any) string {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	for _, k := range []string{"request_id", "id", "task_id", "taskId"} {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func probeAnyInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, true
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

func probeAnyFloat64(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case int:
		return float64(x), true
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return f, true
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

func modalityForProbeCategory(typeName, scenario string) string {
	if strings.TrimSpace(scenario) == "stt" {
		return invocation.ModalityAudioSTT
	}
	switch strings.TrimSpace(typeName) {
	case "图片":
		return invocation.ModalityImage
	case "视频", "封装":
		return invocation.ModalityVideo
	case "音频":
		return invocation.ModalityAudioSpeech
	case "向量":
		return invocation.ModalityEmbeddings
	case "排序":
		return invocation.ModalityRerank
	default:
		return invocation.ModalityChat
	}
}

func protocolForProbeScenario(scenario, authKind string, fwd *forward.ResolvedForward) string {
	switch strings.TrimSpace(scenario) {
	case "anthropic_messages":
		return "anthropic"
	case "gemini_native":
		return "gemini"
	case "openai_responses":
		return "responses"
	}
	if authKind == "anthropic" {
		return "anthropic"
	}
	if authKind == "gemini" {
		return "gemini"
	}
	if fwd != nil && strings.TrimSpace(fwd.TargetType) != "" {
		return strings.TrimSpace(fwd.TargetType)
	}
	return "openai"
}

func extractProbeUsageAndFeatures(typeName, scenario string, payload map[string]any, finalResp any, okResp bool) (pricing.UsageTokens, pricing.ExtractedFeatures, string) {
	var ut pricing.UsageTokens
	var feat pricing.ExtractedFeatures
	hasUpstreamUsage := false

	applyUsageMap := func(u map[string]any) {
		if u == nil {
			return
		}
		for _, k := range []string{"prompt_tokens", "input_tokens", "promptTokenCount"} {
			if n, ok := probeAnyInt64(u[k]); ok && n > 0 {
				ut.Prompt = n
				hasUpstreamUsage = true
				break
			}
		}
		for _, k := range []string{"completion_tokens", "output_tokens", "candidatesTokenCount"} {
			if n, ok := probeAnyInt64(u[k]); ok && n > 0 {
				ut.Completion = n
				hasUpstreamUsage = true
				break
			}
		}
		for _, k := range []string{"total_tokens", "totalTokenCount"} {
			if n, ok := probeAnyInt64(u[k]); ok && n > 0 {
				ut.Total = n
				ut.HasTotalTokens = true
				hasUpstreamUsage = true
				break
			}
		}
		if n, ok := probeAnyInt64(u["cache_read_input_tokens"]); ok && n > 0 {
			ut.Cached = n
		} else if n, ok := probeAnyInt64(u["cachedContentTokenCount"]); ok && n > 0 {
			ut.Cached = n
		} else if det, ok := u["prompt_tokens_details"].(map[string]any); ok {
			if n, ok := probeAnyInt64(det["cached_tokens"]); ok && n > 0 {
				ut.Cached = n
			}
			if n, ok := probeAnyInt64(det["audio_tokens"]); ok && n > 0 {
				ut.AudioTokens = n
			}
		}
		if n, ok := probeAnyInt64(u["cache_creation_input_tokens"]); ok && n > 0 {
			ut.CacheWrite = n
			ut.CacheCreation = n
		}
		if n, ok := probeAnyInt64(u["reasoning_tokens"]); ok && n > 0 {
			ut.ReasoningTokens = n
		} else if det, ok := u["completion_tokens_details"].(map[string]any); ok {
			if n, ok := probeAnyInt64(det["reasoning_tokens"]); ok && n > 0 {
				ut.ReasoningTokens = n
			}
		}
		if n, ok := probeAnyInt64(u["audio_tokens"]); ok && n > 0 && ut.AudioTokens == 0 {
			ut.AudioTokens = n
		}
		if n, ok := probeAnyInt64(u["image_count"]); ok && n > 0 {
			imgN := n
			feat.ImageCount = &imgN
		}
	}

	var respMap map[string]any
	if m, ok := finalResp.(map[string]any); ok {
		respMap = m
		if u, ok := m["usage"].(map[string]any); ok {
			applyUsageMap(u)
		} else if out, ok := m["output"].(map[string]any); ok {
			if u, ok := out["usage"].(map[string]any); ok {
				applyUsageMap(u)
			}
		}
		if u, ok := m["usageMetadata"].(map[string]any); ok {
			applyUsageMap(u)
		}
	}
	if ut.Total == 0 && (ut.Prompt > 0 || ut.Completion > 0) {
		ut.Total = ut.Prompt + ut.Completion
		ut.HasTotalTokens = true
	}

	if typeName == "视频" || typeName == "封装" {
		feat.HasVideo = true
	}
	if typeName == "音频" {
		var textBuilder strings.Builder
		for _, k := range []string{"input", "text_prompt", "text"} {
			if s, ok := payload[k].(string); ok && strings.TrimSpace(s) != "" {
				textBuilder.WriteString(strings.TrimSpace(s))
				break
			}
		}
		hasRefAudio := false
		hasRefImage := false
		hasRefVideo := false
		if arr, ok := payload["content"].([]any); ok {
			for _, item := range arr {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				tp, _ := m["type"].(string)
				role, _ := m["role"].(string)
				switch strings.ToLower(strings.TrimSpace(role)) {
				case "dubbing_video":
					feat.Version = "dubbing"
					hasRefVideo = true
				case "separate_audio":
					feat.Version = "separate"
					hasRefAudio = true
				case "reference_video":
					hasRefVideo = true
				case "reference_audio":
					hasRefAudio = true
				case "reference_image":
					hasRefImage = true
				default:
					switch strings.ToLower(strings.TrimSpace(tp)) {
					case "video_url":
						hasRefVideo = true
					case "audio_url":
						hasRefAudio = true
					case "image_url":
						hasRefImage = true
					case "text":
						if txt, ok := m["text"].(string); ok && strings.TrimSpace(txt) != "" {
							textBuilder.WriteString(strings.TrimSpace(txt))
						}
					}
				}
			}
		} else if arr, ok := payload["content"].([]map[string]any); ok {
			for _, m := range arr {
				tp, _ := m["type"].(string)
				role, _ := m["role"].(string)
				switch strings.ToLower(strings.TrimSpace(role)) {
				case "dubbing_video":
					feat.Version = "dubbing"
					hasRefVideo = true
				case "separate_audio":
					feat.Version = "separate"
					hasRefAudio = true
				case "reference_video":
					hasRefVideo = true
				case "reference_audio":
					hasRefAudio = true
				case "reference_image":
					hasRefImage = true
				default:
					switch strings.ToLower(strings.TrimSpace(tp)) {
					case "video_url":
						hasRefVideo = true
					case "audio_url":
						hasRefAudio = true
					case "image_url":
						hasRefImage = true
					case "text":
						if txt, ok := m["text"].(string); ok && strings.TrimSpace(txt) != "" {
							textBuilder.WriteString(strings.TrimSpace(txt))
						}
					}
				}
			}
		}
		if _, hasDub := payload["dubbing_config"].(map[string]any); hasDub {
			feat.Version = "dubbing"
			hasRefVideo = true
		}
		if refs, ok := payload["references"].([]any); ok && len(refs) > 0 {
			for _, item := range refs {
				if rm, ok := item.(map[string]any); ok {
					if _, hasI := rm["image_url"]; hasI {
						hasRefImage = true
					} else if _, hasID := rm["image_data"]; hasID {
						hasRefImage = true
					} else {
						hasRefAudio = true
					}
				}
			}
		}
		if arr, ok := payload["audio_urls"].([]any); ok && len(arr) > 0 {
			hasRefAudio = true
		}
		if arr, ok := payload["video_urls"].([]any); ok && len(arr) > 0 {
			hasRefVideo = true
		}
		feat.HasVideo = feat.HasVideo || hasRefVideo
		feat.HasAudio = hasRefAudio
		feat.HasImageRef = hasRefImage
		if feat.Version == "" {
			switch {
			case feat.HasVideo:
				feat.Version = "ref_video"
			case feat.HasAudio || feat.HasImageRef:
				feat.Version = "ref_no_video"
			default:
				feat.Version = "text"
			}
		}
		if textBuilder.Len() > 0 {
			chars := int64(len([]rune(textBuilder.String())))
			feat.TextCharacters = &chars
		}
	}

	findDuration := func() (float64, bool) {
		candidates := []map[string]any{respMap}
		if respMap != nil {
			for _, nested := range []string{"output", "data", "usage", "result"} {
				if sub, ok := respMap[nested].(map[string]any); ok {
					candidates = append(candidates, sub)
				}
			}
		}
		for _, obj := range candidates {
			if obj == nil {
				continue
			}
			for _, k := range []string{"duration_ms", "final_duration_ms"} {
				if f, ok := probeAnyFloat64(obj[k]); ok && f > 0 {
					hasUpstreamUsage = true
					return math.Ceil(f / 1000.0), true
				}
			}
			for _, k := range []string{"original_duration", "duration", "duration_seconds", "video_duration", "audio_duration"} {
				if f, ok := probeAnyFloat64(obj[k]); ok && f > 0 {
					hasUpstreamUsage = true
					return f, true
				}
			}
		}
		for _, k := range []string{"duration", "duration_seconds"} {
			if f, ok := probeAnyFloat64(payload[k]); ok && f > 0 {
				return f, true
			}
		}
		return 0, false
	}
	if dur, ok := findDuration(); ok && (typeName == "视频" || typeName == "封装" || typeName == "音频") {
		d := decimal.NewFromFloat(dur)
		feat.DurationSeconds = &d
	}

	if res, ok := payload["resolution"].(string); ok && strings.TrimSpace(res) != "" {
		feat.Resolution = strings.TrimSpace(res)
	}
	if size, ok := payload["size"].(string); ok && strings.TrimSpace(size) != "" {
		feat.Size = strings.TrimSpace(size)
	} else if params, ok := payload["parameters"].(map[string]any); ok {
		if size, ok := params["size"].(string); ok && strings.TrimSpace(size) != "" {
			feat.Size = strings.TrimSpace(size)
		}
	}
	if q, ok := payload["quality"].(string); ok && strings.TrimSpace(q) != "" {
		feat.Quality = strings.TrimSpace(q)
	}

	if typeName == "图片" && feat.ImageCount == nil {
		var imgN int64
		if respMap != nil {
			if arr, ok := respMap["data"].([]any); ok && len(arr) > 0 {
				imgN = int64(len(arr))
				hasUpstreamUsage = true
			} else if out, ok := respMap["output"].(map[string]any); ok {
				if arr, ok := out["results"].([]any); ok && len(arr) > 0 {
					imgN = int64(len(arr))
					hasUpstreamUsage = true
				}
			} else if arr, ok := respMap["images"].([]any); ok && len(arr) > 0 {
				imgN = int64(len(arr))
				hasUpstreamUsage = true
			} else if dataMap, ok := respMap["data"].(map[string]any); ok {
				if tr, ok := dataMap["task_result"].(map[string]any); ok {
					if arr, ok := tr["images"].([]any); ok && len(arr) > 0 {
						imgN = int64(len(arr))
						hasUpstreamUsage = true
					}
				}
			}
		}
		if imgN == 0 {
			if n, ok := probeAnyInt64(payload["n"]); ok && n > 0 {
				imgN = n
			} else if params, ok := payload["parameters"].(map[string]any); ok {
				if n, ok := probeAnyInt64(params["n"]); ok && n > 0 {
					imgN = n
				}
			}
		}
		if imgN == 0 && okResp {
			imgN = 1
		}
		if imgN > 0 {
			feat.ImageCount = &imgN
		}
	}

	usageSrc := invocation.UsageSourceEstimated
	if hasUpstreamUsage {
		usageSrc = invocation.UsageSourceUpstream
	}
	return ut, feat, usageSrc
}

func (s *Server) computeProbeCost(
	ctx context.Context,
	ch *relay.Channel,
	modelName string,
	binding *pricing.ModelRuleBinding,
	usage pricing.UsageTokens,
	feat pricing.ExtractedFeatures,
	okResp bool,
) (decimal.Decimal, string, string) {
	var rule *pricing.BillingRule
	var modelPrice *relay.ModelPrice
	if s.db != nil {
		rdb := s.readOnly().WithContext(ctx)
		if ch != nil && ch.ID > 0 {
			var cm relay.ChannelModelMeta
			if err := rdb.Table("channel_models").Select("billing_rule_id").
				Where("channel_id = ? AND model = ? AND enabled = 1 AND billing_rule_id > 0", ch.ID, modelName).
				First(&cm).Error; err == nil && cm.BillingRuleID > 0 {
				var r pricing.BillingRule
				if rdb.Where("id = ?", cm.BillingRuleID).First(&r).Error == nil {
					rule = &r
				}
			}
		}
		if rule == nil && binding != nil && binding.BillingRuleID > 0 {
			var r pricing.BillingRule
			if rdb.Where("id = ?", binding.BillingRuleID).First(&r).Error == nil {
				rule = &r
			}
		}
		if rule == nil {
			var mp relay.ModelPrice
			if rdb.Where("model = ?", modelName).First(&mp).Error == nil {
				modelPrice = &mp
			}
		}
	}

	rulePID := ""
	if rule != nil {
		rulePID = rule.PID
	}
	if !okResp {
		return decimal.Zero, rulePID, "拨测失败不计费"
	}

	effectiveDisc := decimal.NewFromInt(1)
	if binding != nil && binding.Model != "" {
		effectiveDisc = binding.EffectiveDiscount()
		if binding.SiteDiscountEnabled == 1 && binding.SiteDiscount.IsPositive() && effectiveDisc.LessThan(binding.SiteDiscount) {
			effectiveDisc = binding.SiteDiscount
		}
	}
	srcLabel := pricing.DiscountSourceLabel(binding, decimal.NewFromInt(1), decimal.NewFromInt(1))
	unit := pricing.CurrencyUnit(s.db)

	if rule != nil {
		cstLoc := time.FixedZone("CST", 8*3600)
		timeMult := pricing.ResolveTimeMultiplierAt(rule, s.now().In(cstLoc), cstLoc)
		featWithTime := feat
		featWithTime.TimeMultiplier = &timeMult
		costUSD, detail := pricing.ComputeCost(rule, usage, effectiveDisc, featWithTime)
		return costUSD, rule.PID, pricing.FormatBillingDetail(detail, effectiveDisc, srcLabel, decimal.Zero, costUSD, unit)
	}

	if modelPrice != nil {
		oneMil := decimal.NewFromInt(1_000_000)
		var cost decimal.Decimal
		var rawFormula string
		useFallbackToken := false
		switch {
		case feat.ImageCount != nil && *feat.ImageCount > 0 && modelPrice.ImageUSD.IsPositive():
			cost = modelPrice.ImageUSD.Mul(decimal.NewFromInt(*feat.ImageCount))
			rawFormula = fmt.Sprintf("按张计费 -> (%d张 * %s单价 * %s倍率)", *feat.ImageCount, modelPrice.ImageUSD.String(), effectiveDisc.StringFixed(2))
		case modelPrice.PerCallUSD.IsPositive():
			cost = modelPrice.PerCallUSD
			rawFormula = fmt.Sprintf("按次计费 -> (1次 * %s单价 * %s倍率)", modelPrice.PerCallUSD.String(), effectiveDisc.StringFixed(2))
		case feat.TextCharacters != nil && *feat.TextCharacters > 0 && modelPrice.TTSPer1KChars.IsPositive():
			cost = decimal.NewFromInt(*feat.TextCharacters).Div(decimal.NewFromInt(1000)).Mul(modelPrice.TTSPer1KChars)
			rawFormula = fmt.Sprintf("语音计费 -> (%d字符 * %s/千字符 * %s倍率)", *feat.TextCharacters, modelPrice.TTSPer1KChars.String(), effectiveDisc.StringFixed(2))
		default:
			billablePrompt := max(0, usage.Prompt-usage.Cached)
			cost = decimal.NewFromInt(billablePrompt).Div(oneMil).Mul(modelPrice.InputUSDPer1M).
				Add(decimal.NewFromInt(usage.Completion).Div(oneMil).Mul(modelPrice.OutputUSDPer1M))
			if usage.Cached > 0 {
				cp := modelPrice.CachedInputUSDPer1M
				if !cp.IsPositive() {
					cp = modelPrice.InputUSDPer1M
				}
				cost = cost.Add(decimal.NewFromInt(usage.Cached).Div(oneMil).Mul(cp))
			}
			useFallbackToken = true
		}
		cost = pricing.RoundMoney(cost.Mul(effectiveDisc))
		if useFallbackToken {
			return cost, "", pricing.FormatFallbackTokenDetail(
				usage.Prompt, usage.Cached, usage.Completion, 0, 0, 0, 0,
				modelPrice.InputUSDPer1M, modelPrice.CachedInputUSDPer1M, modelPrice.OutputUSDPer1M,
				effectiveDisc, srcLabel, decimal.Zero, cost, unit,
			)
		}
		return cost, "", pricing.FormatBillingDetail(rawFormula, effectiveDisc, srcLabel, decimal.Zero, cost, unit)
	}

	return decimal.Zero, "", "未配置计费规则或价目，按 0 计费"
}

func buildProbeInvocationContent(enableLog bool, reqJSON, upstreamReqBytes, respBytes []byte, usage pricing.UsageTokens, okResp bool, billDetail string) *invocation.InvocationContent {
	usageJSON := invocation.ExtractUsageJSON(string(respBytes), false)
	if usageJSON == "" && okResp && (usage.Prompt > 0 || usage.Completion > 0 || usage.Total > 0) {
		uMap := map[string]any{
			"prompt_tokens":     usage.Prompt,
			"completion_tokens": usage.Completion,
			"total_tokens":      max(usage.Total, usage.Prompt+usage.Completion),
		}
		if usage.Cached > 0 {
			uMap["prompt_tokens_details"] = map[string]any{"cached_tokens": usage.Cached}
		}
		if usage.ReasoningTokens > 0 {
			uMap["completion_tokens_details"] = map[string]any{"reasoning_tokens": usage.ReasoningTokens}
		}
		if b, err := json.Marshal(map[string]any{"usage": uMap}); err == nil {
			usageJSON = string(b)
		}
	}
	if enableLog {
		respOut := invocation.EnsureUsageInJSON(invocation.SanitizeLogContent(string(respBytes), invocation.DefaultMaxLogContentBytes), usageJSON)
		return &invocation.InvocationContent{
			RequestContent:     invocation.SanitizeLogContent(string(reqJSON), invocation.DefaultMaxLogContentBytes),
			UpstreamReqContent: invocation.SanitizeLogContent(string(upstreamReqBytes), invocation.DefaultMaxLogContentBytes),
			ResponseContent:    respOut,
			BillingDetail:      billDetail,
		}
	}
	respOut := usageJSON
	if respOut == "" && billDetail == "" {
		return nil
	}
	return &invocation.InvocationContent{
		ResponseContent: respOut,
		BillingDetail:   billDetail,
	}
}

func newProbeRequestID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

func (s *Server) recordProbeInvocation(
	c *gin.Context,
	ch *relay.Channel,
	subChannelID *uint64,
	modelName, typeName, scenario, authKind string,
	fwd *forward.ResolvedForward,
	billingRulePID string,
	costUSD decimal.Decimal,
	usage pricing.UsageTokens,
	usageSrc string,
	statusCode int,
	isStream bool,
	attempts, frtMs, durationMs int,
	upstreamReqID, errBrief string,
	okResp bool,
	content *invocation.InvocationContent,
) (uint64, string) {
	if s.db == nil || ch == nil {
		return 0, ""
	}
	modality := modalityForProbeCategory(typeName, scenario)
	prefix := "probe_"
	if isAsyncProbeCategory(typeName) {
		prefix = "tsk_probe_"
	}
	logID := newProbeRequestID(prefix)

	var orgID uint64
	if cl, ok := optionalClaims(c); ok && cl.OrgID > 0 {
		orgID = cl.OrgID
	} else if ch.OwnerOrgID > 0 {
		orgID = ch.OwnerOrgID
	}
	var userIDPtr *uint64
	if _, _, uid, ok := s.resolveAdmin(c); ok && uid > 0 {
		u := uid
		userIDPtr = &u
	}
	var cfgID uint64
	if subChannelID != nil {
		cfgID = *subChannelID
	}
	var fwdEID string
	if fwd != nil {
		fwdEID = fwd.EID
	}
	upstreamRatio := ch.UpstreamCostRatio
	if !upstreamRatio.IsPositive() {
		upstreamRatio = decimal.NewFromInt(1)
	}
	status := invocation.StatusSuccess
	if !okResp {
		status = invocation.StatusUpstreamError
	}

	inv := invocation.Invocation{
		OrgID:             orgID,
		UserID:            userIDPtr,
		APIKeyID:          0,
		RequestID:         logID,
		Model:             modelName,
		Modality:          modality,
		ChannelID:         ch.ID,
		Provider:          cmp.Or(ch.Provider, "openai"),
		Status:            status,
		StatusCode:        statusCode,
		IsStream:          isStream,
		Attempts:          max(1, attempts),
		PromptTokens:      usage.Prompt,
		CompletionTokens:  usage.Completion,
		CostUSD:           costUSD,
		UsageSource:       usageSrc,
		FRTMs:             frtMs,
		DurationMs:        durationMs,
		UpstreamRequestID: invocation.DiagnosticRequestID(upstreamReqID),
		ErrorBrief:        truncateRunes(errBrief, 200),
		FinishReason:      "channel_probe",
		Protocol:          protocolForProbeScenario(scenario, authKind, fwd),
		CachedTokens:      usage.Cached,
		ReasoningTokens:   usage.ReasoningTokens,
		ClientIP:          c.ClientIP(),
		UserAgent:         "channel-probe",
		ForwardRuleEID:    fwdEID,
		BillingRulePID:    billingRulePID,
		UpstreamCostRatio: upstreamRatio,
		GroupName:         "channel_probe",
		ChannelConfigID:   cfgID,
		CreatedAt:         s.now().UTC(),
	}
	// Publish metadata and sealed content in one row, just like the relay.
	// A second write after a successful clear could resurrect a probe body.
	if content != nil {
		inv.BillingDetail = content.BillingDetail
		inv.ResponseContent = invocation.ExtractUsageJSON(content.ResponseContent, false)
	}
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if content != nil && (content.RequestContent != "" || content.UpstreamReqContent != "") && relay.DiagnosticCaptureEnabled(tx, modelName) {
			inv.RequestContent = invocation.SealDiagnostic(s.keyring, inv.OrgID, inv.RequestID, "request", content.RequestContent, inv.CreatedAt)
			inv.UpstreamReqContent = invocation.SealDiagnostic(s.keyring, inv.OrgID, inv.RequestID, "upstream", content.UpstreamReqContent, inv.CreatedAt)
			if sealed := invocation.SealDiagnostic(s.keyring, inv.OrgID, inv.RequestID, "response", content.ResponseContent, inv.CreatedAt); sealed != "" {
				inv.ResponseContent = sealed
			}
		}
		return tx.Create(&inv).Error
	})
	if err != nil {
		s.Log().Warn("record probe invocation failed", "model", modelName)
		return 0, ""
	}
	return inv.ID, inv.RequestID
}
