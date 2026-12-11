package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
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
			bID = cmp.Or(findBillingByPID("77403"), findBillingByPID("78511"), findBillingByType(pricing.BillingTypeDuration))
		} else {
			bID = cmp.Or(findBillingByPID("78511"), findBillingByType(pricing.BillingTypeRequests))
		}
		if isVolc || isVolcURL {
			if strings.Contains(lowerModel, "seed-audio") || lowerRuleHint == "volc_audio_gen" {
				fID = findFwd([]string{"15884"}, []string{"火山音频生成"}, "音频", "火山音频生成")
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
	if req.PresetID != nil && *req.PresetID > 0 {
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
		if err := s.db.WithContext(ctx).First(&ch, req.ChannelID).Error; err == nil {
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
	if isMaskedSecret(customKey) || customKey == "placeholder-key" {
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
		if customBase != "" && (len(savedTargets) == 1 || NormalizeNewAPIOrigin(customBase) != NormalizeNewAPIOrigin(savedTargets[0].BaseURL)) {
			savedTargets[0].BaseURL = customBase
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
		if probeKey == "placeholder-key" {
			probeKey = ""
		}
		pr := s.relay.ProbeChannel(ctx, probeKey, target.BaseURL, mapTkeProviderToRelay(target.ProviderType), s.upstreamHTTP == nil)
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

	_ = v1compat.EnsurePresetRules(ctx, s.db)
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
			InputUSDPer1M  *float64 `json:"input_usd_per_1m"`
			OutputUSDPer1M *float64 `json:"output_usd_per_1m"`
			FixedUSD       *float64 `json:"fixed_usd"`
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

	_ = v1compat.EnsurePresetRules(ctx, s.db)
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
		InputUSDPer1M  *float64
		OutputUSDPer1M *float64
		FixedUSD       *float64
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
			mid = fmt.Sprintf("m-%d", uidVal)
		}
		channelModelUIDs[modelKey] = uidVal
		if upstreamID != modelKey {
			channelUpstreamMap[modelKey] = upstreamID
		}
		if req.ChannelID != nil && *req.ChannelID > 0 && cand.ForwardRuleID > 0 && hasExisting && len(existingFwds) > 0 && !slices.Contains(existingFwds, cand.ForwardRuleID) {
			channelFwdOverrides[modelKey] = cand.ForwardRuleID
		}

		if !hasExisting {
			bID, fID := s.matchRulesForProviderAndType(pName, tName, modelKey, "", "", billingRules, forwardRules)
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
			if cand.InputUSDPer1M != nil && *cand.InputUSDPer1M > 0 {
				p.InputUSDPer1M = decimal.NewFromFloat(*cand.InputUSDPer1M)
			}
			if cand.OutputUSDPer1M != nil && *cand.OutputUSDPer1M > 0 {
				p.OutputUSDPer1M = decimal.NewFromFloat(*cand.OutputUSDPer1M)
			}
			if cand.FixedUSD != nil && *cand.FixedUSD > 0 {
				p.PerCallUSD = decimal.NewFromFloat(*cand.FixedUSD)
			}
			if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, UpdateAll: true}).Create(&p).Error; err != nil {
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
			if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, UpdateAll: true}).Create(&binding).Error; err != nil {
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
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&ch, *req.ChannelID).Error; err != nil {
				return err
			}
			mergedNames := make([]string, 0, 16)
			for item := range strings.SplitSeq(ch.Models, ",") {
				if name := strings.TrimSpace(item); name != "" {
					mergedNames = append(mergedNames, name)
				}
			}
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
			for _, name := range importedNames {
				fwdOverride := channelFwdOverrides[name]
				upName := channelUpstreamMap[name]
				cm := relay.ChannelModelMeta{
					ChannelID:      ch.ID,
					Model:          name,
					ModelUID:       channelModelUIDs[name],
					UpstreamModel:  upName,
					ForwardRuleID:  fwdOverride,
					ResMappingJSON: "{}",
					Enabled:        1,
				}
				var existingCM relay.ChannelModelMeta
				cmErr := tx.Where("channel_id = ? AND model = ?", ch.ID, name).First(&existingCM).Error
				if cmErr == nil {
					upCols := map[string]any{"enabled": 1}
					if fwdOverride > 0 {
						upCols["forward_rule_id"] = fwdOverride
					}
					if upName != "" {
						upCols["upstream_model"] = upName
					}
					if channelModelUIDs[name] > 0 {
						upCols["model_uid"] = channelModelUIDs[name]
					}
					if uerr := tx.Model(&relay.ChannelModelMeta{}).Where("channel_id = ? AND model = ?", ch.ID, name).Updates(upCols).Error; uerr != nil && !isMissingSchemaErr(uerr) {
						return uerr
					}
				} else if !isMissingSchemaErr(cmErr) {
					if cerr := tx.Create(&cm).Error; cerr != nil && !isMissingSchemaErr(cerr) {
						return cerr
					}
				}
			}
			if err := promoteChannelModelsToListedTx(tx, &ch, importedNames); err != nil {
				return err
			}
			return updateV1ChannelMeta(tx, ch.ID, func(meta *v1ChannelMeta) {
				for _, mid := range importedMids {
					if !slices.Contains(meta.ModelMids, mid) {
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
	if err := s.readOnly().WithContext(ctx).First(&ch, id).Error; err != nil {
		fail(c, http.StatusNotFound, "channel not found")
		return
	}
	var req struct {
		Model         string         `json:"model"`
		ForwardRuleID *uint64        `json:"forward_rule_id"`
		SubChannelID  *uint64        `json:"sub_channel_id"`
		Scenario      string         `json:"scenario"`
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
	if req.SubChannelID != nil && *req.SubChannelID > 0 {
		activeSubID = req.SubChannelID
		if subCfg, found := s.findV1ChannelConfig(*req.SubChannelID); found {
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
	targetMid := cmp.Or(ext.Mid, rawInputModel)
	upstreamModel := resolveChannelUpstreamModelWithMeta(meta, &chCopy, activeSubID, targetModel, targetMid)

	_, _, _, typeName, _ := v1compat.InferModelProviderAndType("", "", targetModel)
	if ext.TypeID > 0 {
		for _, tp := range s.listModelTypesData() {
			if tp.ID == ext.TypeID {
				typeName = tp.Name
				break
			}
		}
	}

	var matchedRule gin.H
	entryPath := ""
	if req.ForwardRuleID != nil && *req.ForwardRuleID > 0 {
		var fr forward.ForwardRule
		if err := s.readOnly().WithContext(ctx).First(&fr, *req.ForwardRuleID).Error; err == nil {
			matchedRule = gin.H{
				"id":        fr.ID,
				"eid":       fr.EID,
				"name":      fr.Name,
				"rule_type": fr.RuleType,
				"category":  fr.Category,
			}
			var cfg struct {
				PathAccept []string `json:"path_accept"`
			}
			if json.Unmarshal([]byte(fr.ConfigJSON), &cfg) == nil && len(cfg.PathAccept) > 0 && strings.TrimSpace(cfg.PathAccept[0]) != "" {
				entryPath = cfg.PathAccept[0]
			}
		}
	}

	scenario := cmp.Or(strings.TrimSpace(req.Scenario), "default")
	relPath := "/v1/chat/completions"
	payload := map[string]any{
		"model":      upstreamModel,
		"messages":   []map[string]any{{"role": "user", "content": "ping"}},
		"max_tokens": 16,
	}
	authKind := "bearer"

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
		payload["stream"] = true
	default:
		switch typeName {
		case "向量":
			relPath = "/v1/embeddings"
			payload = map[string]any{"model": upstreamModel, "input": "ping"}
		case "排序":
			relPath = "/v1/rerank"
			payload = map[string]any{"model": upstreamModel, "query": "ping", "documents": []string{"ping pong", "hello"}}
		case "图片":
			relPath = "/v1/images/generations"
			payload = map[string]any{"model": upstreamModel, "prompt": "a minimal geometric cube", "size": "1024x1024", "n": 1}
		case "音频":
			if scenario == "stt" {
				relPath = "/v1/audio/transcriptions"
			} else {
				relPath = "/v1/audio/speech"
				payload = map[string]any{"model": upstreamModel, "input": "ping", "voice": "alloy"}
			}
		case "视频":
			if strings.Contains(strings.ToLower(chCopy.BaseURL), "volces") || strings.Contains(strings.ToLower(upstreamModel), "seedance") {
				relPath = "/api/v3/contents/generations/tasks"
				payload = map[string]any{
					"model":      upstreamModel,
					"content":    []map[string]any{{"type": "text", "text": "calm ocean waves"}},
					"resolution": "480p",
					"duration":   5,
				}
			} else {
				relPath = "/v1/video/generations"
				payload = map[string]any{"model": upstreamModel, "prompt": "calm ocean waves", "resolution": "480p", "duration": 5}
			}
		}
	}
	if len(req.CustomBody) > 0 {
		payload = map[string]any{}
		for k, v := range req.CustomBody {
			payload[k] = v
		}
		if _, exists := payload["model"]; !exists {
			payload["model"] = upstreamModel
		}
	}
	if entryPath == "" {
		entryPath = relPath
	}

	credPlain := s.decryptConfigSecret(chCopy.CredentialEnc)
	if credPlain == "" || credPlain == "placeholder-key" {
		c.JSON(http.StatusOK, gin.H{
			"success":      false,
			"err_msg":      "当前渠道或子渠道未配置有效的上游 API Key",
			"latency":      0,
			"status":       0,
			"entry_path":   entryPath,
			"scenario":     scenario,
			"matched_rule": matchedRule,
			"request_data": payload,
		})
		return
	}

	if scenario == "default" && typeName == "聊天" && len(req.CustomBody) == 0 && s.upstreamHTTP == nil {
		res := s.relay.TestChannel(ctx, &chCopy, upstreamModel)
		targetURL := strings.TrimRight(chCopy.BaseURL, "/") + "/chat/completions"
		bodyJSON, _ := json.Marshal(payload)
		curlCmd := fmt.Sprintf(`curl -X POST %q -H "Content-Type: application/json" -H "Authorization: Bearer sk-****" -d '%s'`, targetURL, string(bodyJSON))
		c.JSON(http.StatusOK, gin.H{
			"success":      res.OK,
			"err_msg":      res.Message,
			"latency":      res.LatencyMs,
			"status":       res.Status,
			"entry_path":   entryPath,
			"scenario":     scenario,
			"matched_rule": matchedRule,
			"request_data": payload,
			"response_data": gin.H{
				"ok":         res.OK,
				"status":     res.Status,
				"latency_ms": res.LatencyMs,
				"message":    res.Message,
			},
			"curl_command": curlCmd,
		})
		return
	}

	baseTrim := strings.TrimRight(chCopy.BaseURL, "/")
	targetURL := baseTrim + relPath
	if strings.HasSuffix(baseTrim, "/v1") && strings.HasPrefix(relPath, "/v1/") {
		targetURL = baseTrim + strings.TrimPrefix(relPath, "/v1")
	} else if strings.HasSuffix(baseTrim, "/v1beta") && strings.HasPrefix(relPath, "/v1beta/") {
		targetURL = baseTrim + strings.TrimPrefix(relPath, "/v1beta")
	} else if strings.HasSuffix(baseTrim, "/api/v3") && strings.HasPrefix(relPath, "/api/v3/") {
		targetURL = baseTrim + strings.TrimPrefix(relPath, "/api/v3")
	}

	bodyBytes, _ := json.Marshal(payload)
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	upReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	switch authKind {
	case "anthropic":
		upReq.Header.Set("x-api-key", credPlain)
		upReq.Header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		upReq.Header.Set("x-goog-api-key", credPlain)
	default:
		upReq.Header.Set("Authorization", "Bearer "+credPlain)
	}
	t0 := time.Now()
	resp, doErr := s.upstreamHTTPClient().Do(upReq)
	latency := time.Since(t0).Milliseconds()
	if doErr != nil {
		c.JSON(http.StatusOK, gin.H{
			"success":      false,
			"err_msg":      "upstream unreachable: " + doErr.Error(),
			"latency":      latency,
			"status":       0,
			"entry_path":   entryPath,
			"scenario":     scenario,
			"matched_rule": matchedRule,
			"request_data": payload,
		})
		return
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	var parsedResp any
	if json.Unmarshal(respBytes, &parsedResp) != nil {
		parsedResp = string(respBytes)
	}
	okResp := resp.StatusCode >= 200 && resp.StatusCode < 300
	errMsg := ""
	if !okResp {
		errMsg = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
		if len(errMsg) > 300 {
			errMsg = errMsg[:300]
		}
	}
	curlCmd := fmt.Sprintf(`curl -X POST %q -H "Content-Type: application/json" -H "Authorization: Bearer sk-****" -d '%s'`, targetURL, string(bodyBytes))
	c.JSON(http.StatusOK, gin.H{
		"success":       okResp,
		"err_msg":       errMsg,
		"latency":       latency,
		"status":        resp.StatusCode,
		"entry_path":    entryPath,
		"scenario":      scenario,
		"matched_rule":  matchedRule,
		"request_data":  payload,
		"response_data": parsedResp,
		"curl_command":  curlCmd,
	})
}
