package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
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

const (
	defaultMarketplaceSyncOrigin = "https://ai.artsapi.com"
	siteIconSVGSettingPrefix     = "site_icon_svg:"
	v1KeySiteIconsVersions       = "v1_site_icons_versions_json"
	maxMarketplacePayloadBytes   = 16 << 20
	maxSVGPayloadBytes           = 256 << 10
)

var (
	reValidIconSlug   = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	reSVGEventHandler = regexp.MustCompile(`(?i)\bon[a-z]+\s*=`)
)

// SyncMarketplaceRequest configures manual/API model marketplace collection and sync.
type SyncMarketplaceRequest struct {
	SourceURL              string `json:"source_url"`
	SourceFormat           string `json:"source_format"` // auto (default) | marketplace | newapi
	ExcludeSelfDeveloped   *bool  `json:"exclude_self_developed"`
	SyncIcons              *bool  `json:"sync_icons"`
	SyncBillingRules       *bool  `json:"sync_billing_rules"`
	SyncForwardRules       *bool  `json:"sync_forward_rules"`
	OverwriteExisting      *bool  `json:"overwrite_existing"`
	ResetExistingDiscounts *bool  `json:"reset_existing_discounts"`
}

// SyncMarketplaceResult summarizes synchronized brands, SVGs, billing rules, and models.
type SyncMarketplaceResult struct {
	SourceOrigin        string   `json:"source_origin"`
	DetectedFormat      string   `json:"detected_format,omitempty"`
	TotalUpstream       int      `json:"total_upstream"`
	SkippedArtsModels   int      `json:"skipped_arts_models"`
	DeduplicatedModels  int      `json:"deduplicated_models"`
	CreatedModels       int      `json:"created_models"`
	UpdatedModels       int      `json:"updated_models"`
	SyncedProviders     int      `json:"synced_providers"`
	SyncedIcons         int      `json:"synced_icons"`
	CreatedBillingRules int      `json:"created_billing_rules"`
	ReusedBillingRules  int      `json:"reused_billing_rules"`
	TieredModels        int      `json:"tiered_models,omitempty"`
	FallbackLegacy      int      `json:"fallback_legacy,omitempty"`
	MatchedForwardRules int      `json:"matched_forward_rules"`
	SampleModels        []string `json:"sample_models,omitempty"`
}

type upstreamMarketplaceResponse struct {
	Providers    []upstreamMarketplaceProvider `json:"providers"`
	Types        []upstreamMarketplaceType     `json:"types"`
	Models       []upstreamMarketplaceModel    `json:"models"`
	IconVersions map[string]string             `json:"icon_versions"`
}

// Upstream IDs are catalog join keys, never local provider IDs. Keep the
// decimal spelling so negative IDs cannot alias a positive uint64.
type upstreamVendorID string

func (id *upstreamVendorID) UnmarshalJSON(data []byte) error {
	raw := string(data)
	switch raw {
	case "null", "0", "-0":
		*id = ""
		return nil
	}
	var err error
	if strings.HasPrefix(raw, "-") {
		_, err = strconv.ParseInt(raw, 10, 64)
	} else {
		_, err = strconv.ParseUint(raw, 10, 64)
	}
	if err != nil {
		return errors.New("invalid upstream vendor ID")
	}
	*id = upstreamVendorID(raw)
	return nil
}

type upstreamMarketplaceProvider struct {
	ID     upstreamVendorID `json:"id"`
	Logo   string           `json:"logo"`
	Name   string           `json:"name"`
	NameEn string           `json:"name_en"`
}

type upstreamMarketplaceType struct {
	ID     uint64 `json:"id"`
	Logo   string `json:"logo"`
	Name   string `json:"name"`
	NameEn string `json:"name_en"`
}

type upstreamMarketplaceBilling struct {
	BillingType             string          `json:"billing_type"`
	BillingRule             string          `json:"billing_rule"`
	PromptRate              decimal.Decimal `json:"prompt_rate"`
	CompletionRate          decimal.Decimal `json:"completion_rate"`
	CachedRate              decimal.Decimal `json:"cached_rate"`
	ClaudeCacheCreationRate decimal.Decimal `json:"claude_cache_creation_rate"`
	ClaudeCacheReadRate     decimal.Decimal `json:"claude_cache_read_rate"`
	FixedRate               decimal.Decimal `json:"fixed_rate"`
	DurationRate            decimal.Decimal `json:"duration_rate"`
	PricingTiers            json.RawMessage `json:"pricing_tiers"`
	ExtendedConfig          json.RawMessage `json:"extended_config"`
}

type upstreamMarketplaceModel struct {
	ID                    uint64                      `json:"id"`
	Mid                   string                      `json:"mid"`
	Name                  string                      `json:"name"`
	ModelID               string                      `json:"model_id"`
	OriginalID            string                      `json:"original_id"`
	ProviderID            upstreamVendorID            `json:"provider_id"`
	ProviderName          string                      `json:"provider_name"`
	ProviderNameEn        string                      `json:"provider_name_en"`
	ProviderLogo          string                      `json:"provider_logo"`
	TypeID                uint64                      `json:"type_id"`
	TypeName              string                      `json:"type_name"`
	TypeNameEn            string                      `json:"type_name_en"`
	TypeLogo              string                      `json:"type_logo"`
	Logo                  string                      `json:"logo"`
	SortOrder             int                         `json:"sort_order"`
	Description           string                      `json:"description"`
	DescriptionEn         string                      `json:"description_en"`
	ModelDescription      string                      `json:"model_description"`
	FeatureAttributes     json.RawMessage             `json:"feature_attributes"`
	SiteDiscount          decimal.Decimal             `json:"site_discount"`
	SiteDiscountEnabled   *int8                       `json:"site_discount_enabled"`
	BaseSiteDiscount      *decimal.Decimal            `json:"base_site_discount"`
	GlobalDiscount        decimal.Decimal             `json:"global_discount"`
	BaseGlobalDiscount    *decimal.Decimal            `json:"base_global_discount"`
	GlobalDiscountEnabled int8                        `json:"global_discount_enabled"`
	DiscountSchedule      string                      `json:"discount_schedule"`
	Billing               *upstreamMarketplaceBilling `json:"billing"`
	BillingInvalid        bool                        `json:"billing_invalid"`
}

func boolOrDefault(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func parseMarketplaceOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		trimmed = defaultMarketplaceSyncOrigin
	}
	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return "", errors.New("无效的模型广场采集地址，请填写有效的 http(s) URL")
	}
	return strings.ToLower(u.Scheme) + "://" + u.Host, nil
}

func isExcludedArtsProvider(name, nameEn string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	ne := strings.ToLower(strings.TrimSpace(nameEn))
	return strings.Contains(n, "自研") || strings.Contains(n, "arts") || strings.Contains(ne, "arts")
}

func isExcludedArtsModel(m upstreamMarketplaceModel, excludedProvIDs map[upstreamVendorID]bool) bool {
	if excludedProvIDs[m.ProviderID] || isExcludedArtsProvider(m.ProviderName, m.ProviderNameEn) {
		return true
	}
	for _, s := range []string{m.ModelID, m.Name, m.OriginalID} {
		lower := strings.ToLower(strings.TrimSpace(s))
		if strings.HasPrefix(lower, "arts") {
			return true
		}
	}
	return false
}

func isPromoPseudoBrand(name, nameEn string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	ne := strings.ToLower(strings.TrimSpace(nameEn))
	return n == "原版" || n == "特价" || ne == "special offer"
}

func canonicalBrandKey(name, nameEn, logo string) string {
	combined := strings.ToLower(strings.TrimSpace(name + " " + nameEn + " " + logo))
	switch {
	case strings.Contains(combined, "火山") || strings.Contains(combined, "volcengine") || strings.Contains(combined, "doubao") || strings.Contains(combined, "字节") || strings.Contains(combined, "bytedance"):
		return "volcengine"
	case strings.Contains(combined, "阿里") || strings.Contains(combined, "百炼") || strings.Contains(combined, "aliyun") || strings.Contains(combined, "alibabacloud") || strings.Contains(combined, "qwen"):
		return "aliyun"
	case strings.Contains(combined, "可灵") || strings.Contains(combined, "kling") || strings.TrimSpace(strings.ToLower(nameEn)) == "king":
		return "kling"
	case strings.Contains(combined, "月之暗面") || strings.Contains(combined, "kimi") || strings.Contains(combined, "moonshot"):
		return "kimi"
	case strings.Contains(combined, "智谱") || strings.Contains(combined, "glm") || strings.Contains(combined, "zai"):
		return "glm"
	case strings.Contains(combined, "讯飞") || strings.Contains(combined, "spark") || strings.Contains(combined, "iflytek"):
		return "xfyun"
	case strings.Contains(combined, "midjourney") || strings.TrimSpace(strings.ToLower(name)) == "mj":
		return "midjourney"
	case strings.Contains(combined, "腾讯") || strings.Contains(combined, "qcloud") || strings.Contains(combined, "tencent"):
		return "tencent"
	case strings.Contains(combined, "minimax"):
		return "minimax"
	case strings.Contains(combined, "deepseek"):
		return "deepseek"
	case strings.Contains(combined, "即梦") || strings.Contains(combined, "jimeng"):
		return "jimeng"
	case strings.Contains(combined, "vidu"):
		return "vidu"
	case strings.Contains(combined, "magi") || strings.Contains(combined, "magic"):
		return "magi"
	case strings.Contains(combined, "openai"):
		return "openai"
	case strings.Contains(combined, "anthropic") || strings.Contains(combined, "claude"):
		return "anthropic"
	case strings.Contains(combined, "google") || strings.Contains(combined, "gemini"):
		return "google"
	case strings.Contains(combined, "xai") || strings.Contains(combined, "grok"):
		return "xai"
	case strings.Contains(combined, "suno"):
		return "suno"
	case strings.Contains(combined, "flux"):
		return "flux"
	default:
		return strings.ToLower(strings.TrimSpace(cmp.Or(name, nameEn, logo)))
	}
}

func safeIconSlug(raw string) string {
	slug := strings.TrimSpace(raw)
	slug = strings.TrimSuffix(slug, ".svg")
	if !reValidIconSlug.MatchString(slug) {
		return ""
	}
	return slug
}

func sanitizeSVGContent(raw []byte) (string, bool) {
	if len(raw) == 0 || len(raw) > maxSVGPayloadBytes {
		return "", false
	}
	text := strings.TrimSpace(string(raw))
	lower := strings.ToLower(text)
	if !strings.Contains(lower, "<svg") || !strings.Contains(lower, "</svg>") {
		return "", false
	}
	if strings.Contains(lower, "<script") ||
		strings.Contains(lower, "javascript:") ||
		strings.Contains(lower, "vbscript:") ||
		strings.Contains(lower, "<foreignobject") ||
		reSVGEventHandler.MatchString(lower) {
		return "", false
	}
	return text, true
}

func normalizeEmbeddedJSON(raw json.RawMessage, emptyVal string) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return emptyVal
	}
	var asStr string
	if json.Unmarshal(trimmed, &asStr) == nil {
		trimmed = []byte(strings.TrimSpace(asStr))
		if len(trimmed) == 0 {
			return emptyVal
		}
	}
	var anyVal any
	if err := json.Unmarshal(trimmed, &anyVal); err != nil || anyVal == nil {
		return emptyVal
	}
	canon, err := json.Marshal(anyVal)
	if err != nil {
		return emptyVal
	}
	return string(canon)
}

func normalizeFeatureAttributesJSON(raw json.RawMessage) string {
	canon := normalizeEmbeddedJSON(raw, "[]")
	var items []string
	if err := json.Unmarshal([]byte(canon), &items); err != nil || len(items) == 0 {
		return "[]"
	}
	clean := make([]string, 0, len(items))
	for _, item := range items {
		if t := strings.TrimSpace(item); t != "" {
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		return "[]"
	}
	out, _ := json.Marshal(clean)
	return string(out)
}

func trimDecimalStr(d decimal.Decimal) string {
	s := d.String()
	if s == "-0" {
		return "0"
	}
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		if s == "" || s == "-" {
			return "0"
		}
	}
	return s
}

func billingRuleFingerprint(r pricing.BillingRule) string {
	bt := strings.ToLower(strings.TrimSpace(r.BillingType))
	if bt == "" {
		bt = pricing.BillingTypeTokens
	}
	br := strings.ToLower(strings.TrimSpace(r.BillingRule))
	if br == "" {
		br = "standard"
	}
	tiers := normalizeEmbeddedJSON(json.RawMessage(r.PricingTiers), "[]")
	extCfg := normalizeEmbeddedJSON(json.RawMessage(r.ExtendedConfig), "{}")
	raw := strings.Join([]string{
		bt,
		br,
		trimDecimalStr(r.PromptRate),
		trimDecimalStr(r.CompletionRate),
		trimDecimalStr(r.CachedRate),
		trimDecimalStr(r.ClaudeCacheCreationRate),
		trimDecimalStr(r.ClaudeCacheReadRate),
		trimDecimalStr(r.FixedRate),
		trimDecimalStr(r.DurationRate),
		tiers,
		extCfg,
	}, "|")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func normalizeUpstreamBillingRule(b *upstreamMarketplaceBilling) (pricing.BillingRule, bool) {
	if b == nil {
		return pricing.BillingRule{}, false
	}
	bt := strings.ToLower(strings.TrimSpace(b.BillingType))
	switch bt {
	case pricing.BillingTypeTokens, pricing.BillingTypeRequests, pricing.BillingTypeDuration:
	default:
		bt = pricing.BillingTypeTokens
	}
	br := strings.TrimSpace(b.BillingRule)
	if br == "" {
		br = "standard"
	}
	pt := "custom"
	if strings.EqualFold(br, "standard") {
		pt = "standard"
	} else if strings.EqualFold(br, "fixed") {
		pt = "fixed"
	} else if strings.EqualFold(br, "tiered") {
		pt = "tiered"
	}
	tiers := normalizeEmbeddedJSON(b.PricingTiers, "[]")
	extCfg := normalizeEmbeddedJSON(b.ExtendedConfig, "{}")
	return pricing.BillingRule{
		BillingType:             bt,
		BillingRule:             br,
		PricingType:             pt,
		PromptRate:              b.PromptRate,
		CompletionRate:          b.CompletionRate,
		CachedRate:              b.CachedRate,
		ClaudeCacheCreationRate: b.ClaudeCacheCreationRate,
		ClaudeCacheReadRate:     b.ClaudeCacheReadRate,
		FixedRate:               b.FixedRate,
		DurationRate:            b.DurationRate,
		PricingTiers:            tiers,
		ExtendedConfig:          extCfg,
		IsActive:                1,
	}, true
}

func mapUpstreamTypeName(name, nameEn string) string {
	n := strings.TrimSpace(name)
	ne := strings.ToLower(strings.TrimSpace(nameEn))
	switch {
	case n == "媒体工具" || strings.Contains(ne, "media"):
		return "封装"
	case n != "":
		return n
	case ne == "video":
		return "视频"
	case ne == "image":
		return "图片"
	case ne == "audio":
		return "音频"
	case ne == "embedding":
		return "向量"
	case ne == "rerank":
		return "排序"
	default:
		return "聊天"
	}
}

func (s *Server) fetchHTTPBytes(ctx context.Context, cl *http.Client, targetURL, accept string, limit int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", cmp.Or(accept, "application/json"))
	req.Header.Set("User-Agent", "LAIAI-Gateway/2.0")
	resp, err := cl.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func (s *Server) fetchMarketplaceSVGs(ctx context.Context, cl *http.Client, origin string, slugs []string) map[string]string {
	out := make(map[string]string, len(slugs))
	if len(slugs) == 0 {
		return out
	}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	sem := make(chan struct{}, 6)
	for _, slug := range slugs {
		if ctx.Err() != nil {
			break
		}
		clean := safeIconSlug(slug)
		if clean == "" {
			continue
		}
		wg.Add(1)
		go func(iconName string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			iconURL := origin + "/assets/icons/lobe/" + url.PathEscape(iconName) + ".svg"
			body, status, err := s.fetchHTTPBytes(reqCtx, cl, iconURL, "image/svg+xml,*/*;q=0.8", maxSVGPayloadBytes+1)
			if err != nil || status < 200 || status >= 300 {
				return
			}
			if sanitized, ok := sanitizeSVGContent(body); ok {
				mu.Lock()
				out[iconName] = sanitized
				mu.Unlock()
			}
		}(clean)
	}
	wg.Wait()
	return out
}

func lobeIconsCandidateDirs() []string {
	return []string{
		filepath.Join("..", "web-react", "public", "assets", "icons", "lobe"),
		filepath.Join("web-react", "public", "assets", "icons", "lobe"),
		filepath.Join("public", "assets", "icons", "lobe"),
	}
}

func writableLobeIconsDiskDir() string {
	for _, dir := range lobeIconsCandidateDirs() {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return ""
}

func (s *Server) persistSyncedSVGs(ctx context.Context, svgs map[string]string, upstreamVersions map[string]string) error {
	if len(svgs) == 0 {
		return nil
	}
	nowVer := s.now().UTC().Format(time.RFC3339)
	diskDir := writableLobeIconsDiskDir()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for slug, content := range svgs {
			row := Setting{Name: siteIconSVGSettingPrefix + slug, Value: content}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "name"}}, UpdateAll: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		var verMap map[string]string
		var existing Setting
		if err := tx.Where("name = ?", v1KeySiteIconsVersions).First(&existing).Error; err == nil && strings.TrimSpace(existing.Value) != "" {
			_ = json.Unmarshal([]byte(existing.Value), &verMap)
		}
		if verMap == nil {
			verMap = make(map[string]string, len(svgs))
		}
		for slug := range svgs {
			ver := nowVer
			if uv := strings.TrimSpace(upstreamVersions[slug]); uv != "" {
				ver = uv
			}
			verMap[slug] = ver
		}
		verBytes, _ := json.Marshal(verMap)
		verRow := Setting{Name: v1KeySiteIconsVersions, Value: string(verBytes)}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "name"}}, UpdateAll: true}).Create(&verRow).Error
	})
	if err != nil {
		return err
	}
	if diskDir != "" && s.upstreamHTTP == nil {
		for slug, content := range svgs {
			if clean := safeIconSlug(slug); clean != "" {
				_ = os.WriteFile(filepath.Join(diskDir, clean+".svg"), []byte(content), 0o644)
			}
		}
	}
	return nil
}

func syncClassificationsTx(tx *gorm.DB, settingKey string, items []v1compat.ClassificationItem) error {
	b, err := json.Marshal(items)
	if err != nil {
		return err
	}
	row := Setting{Name: settingKey, Value: string(b)}
	if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "name"}}, UpdateAll: true}).Create(&row).Error; err != nil {
		return err
	}
	kind := classificationKindForSettingKey(settingKey)
	if kind == "" {
		return nil
	}
	rows := make([]ModelClassificationRow, 0, len(items))
	for _, it := range items {
		rows = append(rows, ModelClassificationRow{
			ID:              it.ID,
			Kind:            kind,
			Name:            it.Name,
			NameEn:          it.NameEn,
			Logo:            it.Logo,
			Remark:          it.Remark,
			DefaultFeatures: it.DefaultFeatures,
			SortOrder:       it.SortOrder,
			IsActive:        it.IsActive,
			IsSystem:        it.IsSystem,
		})
	}
	if len(rows) > 0 {
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "kind"}, {Name: "id"}}, UpdateAll: true}).Create(&rows).Error; err != nil && !isMissingSchemaErr(err) {
			return err
		}
	}
	return nil
}

func makeUniqueRulePID(base string, used map[string]bool) string {
	cand := base
	for idx := 2; used[cand]; idx++ {
		cand = fmt.Sprintf("%s-%d", base, idx)
	}
	used[cand] = true
	return cand
}

func makeUniqueRuleName(base string, used map[string]bool) string {
	trimmed := truncateText(strings.TrimSpace(base), 120)
	if trimmed == "" {
		trimmed = "同步计费规则"
	}
	cand := trimmed
	for idx := 2; used[cand]; idx++ {
		suffix := fmt.Sprintf(" (%d)", idx)
		cand = truncateText(trimmed, 120-len([]rune(suffix))) + suffix
	}
	used[cand] = true
	return cand
}

func truncateText(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func (s *Server) fetchMarketplaceCatalogPayload(ctx context.Context, cl *http.Client, rawSourceURL, origin, sourceFormat string) (upstreamMarketplaceResponse, string, int, int, error) {
	format := normalizeSyncSourceFormat(sourceFormat)

	fetchMarketplace := func() (upstreamMarketplaceResponse, error) {
		payloadBytes, status, err := s.fetchHTTPBytes(ctx, cl, origin+"/api/v1/marketplace/public", "application/json", maxMarketplacePayloadBytes)
		if err != nil {
			return upstreamMarketplaceResponse{}, fmt.Errorf("采集模型广场失败: %w", err)
		}
		if status < 200 || status >= 300 {
			return upstreamMarketplaceResponse{}, fmt.Errorf("上游模型广场返回 HTTP %d", status)
		}
		var payload upstreamMarketplaceResponse
		if err := json.Unmarshal(payloadBytes, &payload); err != nil {
			return upstreamMarketplaceResponse{}, fmt.Errorf("解析模型广场响应失败: %w", err)
		}
		return payload, nil
	}

	fetchNewAPI := func() (upstreamMarketplaceResponse, int, int, error) {
		payloadBytes, status, err := s.fetchHTTPBytes(ctx, cl, origin+"/api/pricing", "application/json", maxMarketplacePayloadBytes)
		if err != nil {
			return upstreamMarketplaceResponse{}, 0, 0, fmt.Errorf("采集 NewAPI 价格表失败: %w", err)
		}
		if status < 200 || status >= 300 {
			return upstreamMarketplaceResponse{}, 0, 0, fmt.Errorf("上游 /api/pricing 返回 HTTP %d", status)
		}
		quotaPerUnit := s.fetchNewAPIQuotaPerUnit(ctx, cl, origin)
		payload, tieredCount, fallbackLegacyCount, err := convertNewAPIPricingToMarketplace(payloadBytes, quotaPerUnit)
		if err != nil {
			return upstreamMarketplaceResponse{}, 0, 0, fmt.Errorf("解析 /api/pricing 响应失败: %w", err)
		}
		return payload, tieredCount, fallbackLegacyCount, nil
	}

	switch format {
	case marketplaceFormatMarketplace:
		payload, err := fetchMarketplace()
		return payload, marketplaceFormatMarketplace, 0, 0, err
	case marketplaceFormatNewAPI:
		payload, tieredCount, fallbackLegacyCount, err := fetchNewAPI()
		return payload, marketplaceFormatNewAPI, tieredCount, fallbackLegacyCount, err
	default:
		if urlPathHintsNewAPI(rawSourceURL) {
			payload, tieredCount, fallbackLegacyCount, newAPIErr := fetchNewAPI()
			if newAPIErr == nil {
				return payload, marketplaceFormatNewAPI, tieredCount, fallbackLegacyCount, nil
			}
			if mktPayload, mktErr := fetchMarketplace(); mktErr == nil && len(mktPayload.Models) > 0 {
				return mktPayload, marketplaceFormatMarketplace, 0, 0, nil
			}
			return upstreamMarketplaceResponse{}, "", 0, 0, newAPIErr
		}
		mktPayload, mktErr := fetchMarketplace()
		if mktErr == nil && len(mktPayload.Models) > 0 {
			return mktPayload, marketplaceFormatMarketplace, 0, 0, nil
		}
		if newAPIPayload, tieredCount, fallbackLegacyCount, newAPIErr := fetchNewAPI(); newAPIErr == nil {
			return newAPIPayload, marketplaceFormatNewAPI, tieredCount, fallbackLegacyCount, nil
		}
		if mktErr == nil {
			return mktPayload, marketplaceFormatMarketplace, 0, 0, nil
		}
		return upstreamMarketplaceResponse{}, "", 0, 0, mktErr
	}
}

// SyncMarketplaceCatalog collects models, brands, SVG icons, billing rules, and brand forward protocols from a compatible marketplace or NewAPI pricing source.
func (s *Server) SyncMarketplaceCatalog(ctx context.Context, opts SyncMarketplaceRequest) (*SyncMarketplaceResult, error) {
	origin, err := parseMarketplaceOrigin(opts.SourceURL)
	if err != nil {
		return nil, err
	}
	if s.upstreamHTTP == nil {
		if err := s.validateUpstreamTargetURL(origin); err != nil {
			return nil, fmt.Errorf("采集源未通过安全校验: %w", err)
		}
	}

	excludeArts := boolOrDefault(opts.ExcludeSelfDeveloped, true)
	syncIcons := boolOrDefault(opts.SyncIcons, true)
	syncBilling := boolOrDefault(opts.SyncBillingRules, true)
	syncForward := boolOrDefault(opts.SyncForwardRules, true)
	overwrite := boolOrDefault(opts.OverwriteExisting, true)
	resetDiscounts := boolOrDefault(opts.ResetExistingDiscounts, false)

	cl := s.upstreamHTTPClient()
	fetchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	payload, detectedFormat, tieredCount, fallbackLegacyCount, err := s.fetchMarketplaceCatalogPayload(fetchCtx, cl, opts.SourceURL, origin, opts.SourceFormat)
	if err != nil {
		return nil, err
	}

	excludedProvIDs := make(map[upstreamVendorID]bool)
	promoProvIDs := make(map[upstreamVendorID]bool)
	for _, p := range payload.Providers {
		if excludeArts && isExcludedArtsProvider(p.Name, p.NameEn) {
			excludedProvIDs[p.ID] = true
		}
		if isPromoPseudoBrand(p.Name, p.NameEn) {
			promoProvIDs[p.ID] = true
		}
	}

	res := &SyncMarketplaceResult{
		SourceOrigin:   origin,
		DetectedFormat: detectedFormat,
		TotalUpstream:  len(payload.Models),
		TieredModels:   tieredCount,
		FallbackLegacy: fallbackLegacyCount,
	}

	// Filter and deduplicate upstream models cleanly by model_id.
	keptByModelID := make(map[string]upstreamMarketplaceModel, len(payload.Models))
	keptOrder := make([]string, 0, len(payload.Models))
	for _, m := range payload.Models {
		if excludeArts && isExcludedArtsModel(m, excludedProvIDs) {
			res.SkippedArtsModels++
			continue
		}
		modelKey := strings.TrimSpace(m.ModelID)
		if modelKey == "" {
			continue
		}
		if prev, exists := keptByModelID[modelKey]; exists {
			prevPromo := promoProvIDs[prev.ProviderID] || isPromoPseudoBrand(prev.ProviderName, prev.ProviderNameEn)
			curPromo := promoProvIDs[m.ProviderID] || isPromoPseudoBrand(m.ProviderName, m.ProviderNameEn)
			if (prev.BillingInvalid && !m.BillingInvalid) ||
				(prevPromo && !curPromo && !m.BillingInvalid) ||
				(prevPromo == curPromo && !m.BillingInvalid && prev.SortOrder < m.SortOrder) {
				keptByModelID[modelKey] = m
			}
			continue
		}
		keptByModelID[modelKey] = m
		keptOrder = append(keptOrder, modelKey)
	}
	res.DeduplicatedModels = len(keptOrder)
	if len(keptOrder) == 0 {
		return nil, errors.New("未采集到任何有效模型（请检查源站公开广场配置）")
	}

	// Reconcile brands & types with local model classifications.
	providersList := s.listModelProvidersData()
	apiProvidersList := s.listModelAPIProvidersData()
	typesList := s.listModelTypesData()

	findOrUpsertProvider := func(list *[]v1compat.ClassificationItem, name, nameEn, logo string) v1compat.ClassificationItem {
		key := canonicalBrandKey(name, nameEn, logo)
		cleanLogo := safeIconSlug(logo)
		maxID := uint64(0)
		for i := range *list {
			it := &(*list)[i]
			maxID = max(maxID, it.ID)
			if canonicalBrandKey(it.Name, it.NameEn, it.Logo) == key {
				if cleanLogo != "" && it.ID != 99 {
					it.Logo = cleanLogo
				}
				if it.NameEn == "" && strings.TrimSpace(nameEn) != "" {
					it.NameEn = strings.TrimSpace(nameEn)
				}
				if it.IsActive == 0 {
					it.IsActive = 1
				}
				return *it
			}
		}
		if strings.TrimSpace(name) == "" {
			return (*list)[len(*list)-1]
		}
		item := v1compat.ClassificationItem{
			ID:        maxID + 1,
			Name:      strings.TrimSpace(name),
			NameEn:    strings.TrimSpace(nameEn),
			Logo:      cleanLogo,
			SortOrder: 45,
			IsActive:  1,
			IsSystem:  0,
		}
		*list = append(*list, item)
		return item
	}

	syncedBrandKeys := make(map[string]bool)
	upProvMapped := make(map[upstreamVendorID]v1compat.ClassificationItem)
	for _, up := range payload.Providers {
		if excludedProvIDs[up.ID] || promoProvIDs[up.ID] {
			continue
		}
		mapped := findOrUpsertProvider(&providersList, up.Name, up.NameEn, up.Logo)
		_ = findOrUpsertProvider(&apiProvidersList, up.Name, up.NameEn, up.Logo)
		upProvMapped[up.ID] = mapped
		syncedBrandKeys[canonicalBrandKey(mapped.Name, mapped.NameEn, mapped.Logo)] = true
	}

	for _, ut := range payload.Types {
		targetName := mapUpstreamTypeName(ut.Name, ut.NameEn)
		cleanLogo := safeIconSlug(ut.Logo)
		if cleanLogo == "" {
			continue
		}
		for i := range typesList {
			if typesList[i].Name == targetName && typesList[i].Logo == "" {
				typesList[i].Logo = cleanLogo
			}
		}
	}

	typeByName := make(map[string]v1compat.ClassificationItem, len(typesList))
	for _, tp := range typesList {
		typeByName[tp.Name] = tp
	}
	provByID := make(map[uint64]v1compat.ClassificationItem, len(providersList))
	provByCanonical := make(map[string]v1compat.ClassificationItem, len(providersList))
	for _, pv := range providersList {
		provByID[pv.ID] = pv
		provByCanonical[canonicalBrandKey(pv.Name, pv.NameEn, pv.Logo)] = pv
	}

	// Collect SVG icons from kept providers, types, and models (LAIAI marketplace sources only; NewAPI maps to local built-in icons).
	if syncIcons && detectedFormat != marketplaceFormatNewAPI {
		slugSet := make(map[string]bool)
		addSlug := func(raw string) {
			if slug := safeIconSlug(raw); slug != "" {
				if excludeArts && slug == "assemblyai" {
					return
				}
				slugSet[slug] = true
			}
		}
		for _, pv := range upProvMapped {
			addSlug(pv.Logo)
		}
		for _, ut := range payload.Types {
			addSlug(ut.Logo)
		}
		for _, m := range keptByModelID {
			addSlug(m.Logo)
			if !excludedProvIDs[m.ProviderID] && !promoProvIDs[m.ProviderID] {
				addSlug(m.ProviderLogo)
			}
			addSlug(m.TypeLogo)
		}
		for slug := range payload.IconVersions {
			addSlug(slug)
		}
		slugs := make([]string, 0, len(slugSet))
		for slug := range slugSet {
			slugs = append(slugs, slug)
		}
		slices.Sort(slugs)
		svgs := s.fetchMarketplaceSVGs(ctx, cl, origin, slugs)
		if len(svgs) > 0 {
			if err := s.persistSyncedSVGs(ctx, svgs, payload.IconVersions); err != nil {
				return nil, fmt.Errorf("保存 SVG 图标失败: %w", err)
			}
			res.SyncedIcons = len(svgs)
		}
	}

	// Preload billing & forward rules before syncing models.
	var billingRules []pricing.BillingRule
	if err := s.db.WithContext(ctx).Order("sort_order DESC, id DESC").Find(&billingRules).Error; err != nil {
		return nil, fmt.Errorf("读取计费规则失败: %w", err)
	}
	var forwardRules []forward.ForwardRule
	if err := s.db.WithContext(ctx).Order("sort_order DESC, id DESC").Find(&forwardRules).Error; err != nil {
		return nil, fmt.Errorf("读取转发规则失败: %w", err)
	}
	fwdCatByID := make(map[uint64]string, len(forwardRules))
	fwdEIDByID := make(map[uint64]string, len(forwardRules))
	for _, fr := range forwardRules {
		fwdCatByID[fr.ID] = strings.TrimSpace(fr.Category)
		fwdEIDByID[fr.ID] = strings.TrimSpace(fr.EID)
	}

	brByFingerprint := make(map[string]pricing.BillingRule, len(billingRules))
	usedPIDs := make(map[string]bool, len(billingRules))
	usedRuleNames := make(map[string]bool, len(billingRules))
	for _, r := range billingRules {
		usedPIDs[r.PID] = true
		usedRuleNames[r.Name] = true
		fp := billingRuleFingerprint(r)
		if _, exists := brByFingerprint[fp]; !exists {
			brByFingerprint[fp] = r
		}
	}

	var existingBindings []pricing.ModelRuleBinding
	_ = s.db.WithContext(ctx).Find(&existingBindings).Error
	existingBindingMap := make(map[string]pricing.ModelRuleBinding, len(existingBindings))
	for _, b := range existingBindings {
		existingBindingMap[b.Model] = b
	}
	var existingMetas []ModelMeta
	_ = s.db.WithContext(ctx).Find(&existingMetas).Error
	existingMetaMap := make(map[string]ModelMeta, len(existingMetas))
	for _, m := range existingMetas {
		existingMetaMap[m.Model] = m
	}
	var existingPrices []relay.ModelPrice
	_ = s.db.WithContext(ctx).Find(&existingPrices).Error
	existingPriceMap := make(map[string]relay.ModelPrice, len(existingPrices))
	for _, p := range existingPrices {
		existingPriceMap[p.Model] = p
	}

	res.SyncedProviders = len(syncedBrandKeys)

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		activeChannelModels, chErr := loadActivePublicChannelModelsTx(tx)
		if chErr != nil {
			return chErr
		}
		nextUID := s.nextModelUID(ctx, tx)
		newExts := make(map[string]v1ModelExt, len(keptOrder))
		nowMs := s.now().UnixMilli()

		for _, modelKey := range keptOrder {
			m := keptByModelID[modelKey]
			typeName := mapUpstreamTypeName(m.TypeName, m.TypeNameEn)
			tpItem, ok := typeByName[typeName]
			if !ok {
				_, _, infTID, infTName, infDefFeat := v1compat.InferModelProviderAndType("", typeName, modelKey)
				tpItem = v1compat.ClassificationItem{ID: infTID, Name: infTName, DefaultFeatures: infDefFeat}
			}

			var provItem v1compat.ClassificationItem
			if promoProvIDs[m.ProviderID] || isPromoPseudoBrand(m.ProviderName, m.ProviderNameEn) {
				infPID, infPName, _, _, _ := v1compat.InferModelProviderAndType("", typeName, modelKey)
				if ci, found := provByID[infPID]; found {
					provItem = ci
				} else if ci, found := provByCanonical[canonicalBrandKey(infPName, "", "")]; found {
					provItem = ci
				} else {
					provItem = findOrUpsertProvider(&providersList, infPName, "", "")
				}
			} else if mapped, found := upProvMapped[m.ProviderID]; found {
				provItem = mapped
			} else if ci, found := provByCanonical[canonicalBrandKey(m.ProviderName, m.ProviderNameEn, m.ProviderLogo)]; found {
				provItem = ci
			} else {
				infPID, _, _, _, _ := v1compat.InferModelProviderAndType(m.ProviderName, typeName, modelKey)
				provItem = cmp.Or(provByID[infPID], v1compat.ClassificationItem{ID: infPID, Name: cmp.Or(m.ProviderName, "其他厂商")})
			}

			existingB, hasExisting := existingBindingMap[modelKey]
			billingRuleHint := ""
			var billingID uint64
			if syncBilling && !m.BillingInvalid && m.Billing != nil {
				if parsedRule, ok := normalizeUpstreamBillingRule(m.Billing); ok {
					billingRuleHint = parsedRule.BillingRule
					fp := billingRuleFingerprint(parsedRule)
					if matched, exists := brByFingerprint[fp]; exists {
						billingID = matched.ID
						if matched.IsSystem == 0 {
							upd := map[string]any{}
							if matched.ProviderID == nil && provItem.ID > 0 && provItem.ID != 99 {
								pid := provItem.ID
								matched.ProviderID = &pid
								upd["provider_id"] = pid
							}
							if matched.TypeID == nil && tpItem.ID > 0 {
								tid := tpItem.ID
								matched.TypeID = &tid
								upd["type_id"] = tid
							}
							if len(upd) > 0 {
								if err := tx.Model(&pricing.BillingRule{}).Where("id = ?", matched.ID).Updates(upd).Error; err != nil {
									return fmt.Errorf("update synced billing rule classification for %s: %w", modelKey, err)
								}
								brByFingerprint[fp] = matched
							}
						}
						res.ReusedBillingRules++
					} else {
						parsedRule.PID = makeUniqueRulePID("sync-"+fp[:12], usedPIDs)
						parsedRule.Name = makeUniqueRuleName(cmp.Or(provItem.Name, "通用")+" · "+modelKey, usedRuleNames)
						if provItem.ID > 0 && provItem.ID != 99 {
							pid := provItem.ID
							parsedRule.ProviderID = &pid
						}
						if tpItem.ID > 0 {
							tid := tpItem.ID
							parsedRule.TypeID = &tid
						}
						if err := tx.Create(&parsedRule).Error; err != nil {
							return fmt.Errorf("create synced billing rule for %s: %w", modelKey, err)
						}
						brByFingerprint[fp] = parsedRule
						billingRules = append(billingRules, parsedRule)
						billingID = parsedRule.ID
						res.CreatedBillingRules++
					}
				}
			}

			defaultBID, defaultFID := s.matchRulesForProviderAndType(provItem.Name, tpItem.Name, modelKey, "", billingRuleHint, billingRules, forwardRules)
			if billingID == 0 {
				billingID = cmp.Or(existingB.BillingRuleID, defaultBID)
			}

			var fwdIDs []uint64
			if syncForward && defaultFID > 0 {
				fwdIDs = []uint64{defaultFID}
				res.MatchedForwardRules++
			}
			fwdJSON := cmp.Or(existingB.ForwardRuleIDs, "[]")
			if len(fwdIDs) > 0 {
				curIDs := v1compat.ParseRuleIDList(existingB.ForwardRuleIDs)
				shouldHealExisting := hasExisting && len(curIDs) > 0 && !slices.Contains(curIDs, defaultFID)
				if shouldHealExisting {
					for _, cid := range curIDs {
						cat, ok := fwdCatByID[cid]
						eid := fwdEIDByID[cid]
						mismatchedCat := ok && tpItem.Name != "" && cat != "" && cat != tpItem.Name
						legacySeed15 := isSeedAudio15OrNewerModel(modelKey) && (eid == "15884" || eid == "14370" || eid == "12887")
						if ok && !mismatchedCat && !legacySeed15 {
							shouldHealExisting = false
							break
						}
					}
				}
				if !hasExisting || overwrite || len(curIDs) == 0 || shouldHealExisting {
					b, _ := json.Marshal(fwdIDs)
					fwdJSON = string(b)
				}
			}

			featAttr := normalizeFeatureAttributesJSON(m.FeatureAttributes)
			if featAttr == "[]" && tpItem.DefaultFeatures != "" {
				featAttr = cmp.Or(existingB.FeatureAttributes, tpItem.DefaultFeatures, "[]")
			}

			iconSlug := cmp.Or(safeIconSlug(m.Logo), safeIconSlug(m.ProviderLogo), safeIconSlug(provItem.Logo))
			existingMeta := existingMetaMap[modelKey]
			desc := cmp.Or(strings.TrimSpace(m.ModelDescription), strings.TrimSpace(m.Description), existingMeta.Description)
			metaRow := ModelMeta{
				Model:         modelKey,
				Vendor:        cmp.Or(provItem.Name, existingMeta.Vendor),
				Category:      cmp.Or(tpItem.Name, existingMeta.Category),
				Description:   desc,
				ContextLength: existingMeta.ContextLength,
				Icon:          cmp.Or(iconSlug, existingMeta.Icon),
				UpdatedAt:     nowMs,
			}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, UpdateAll: true}).Create(&metaRow).Error; err != nil {
				return fmt.Errorf("upsert model_meta %s: %w", modelKey, err)
			}

			if !hasExisting || overwrite {
				priceRow := existingPriceMap[modelKey]
				priceRow.Model = modelKey
				if m.Billing != nil {
					switch strings.ToLower(strings.TrimSpace(m.Billing.BillingType)) {
					case pricing.BillingTypeTokens:
						if m.Billing.PromptRate.IsPositive() {
							priceRow.InputUSDPer1M = m.Billing.PromptRate
						}
						if m.Billing.CompletionRate.IsPositive() {
							priceRow.OutputUSDPer1M = m.Billing.CompletionRate
						}
						if m.Billing.CachedRate.IsPositive() {
							priceRow.CachedInputUSDPer1M = m.Billing.CachedRate
						}
					case pricing.BillingTypeRequests:
						if m.Billing.FixedRate.IsPositive() {
							priceRow.PerCallUSD = m.Billing.FixedRate
						}
					}
				}
				if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, UpdateAll: true}).Create(&priceRow).Error; err != nil {
					return fmt.Errorf("upsert model_price %s: %w", modelKey, err)
				}
			}

			uidVal := existingB.UID
			if uidVal == 0 {
				uidVal = nextUID
				nextUID++
			}
			midVal := cmp.Or(strings.TrimSpace(existingB.Mid), fmt.Sprintf("m-%d", uidVal))
			origID := cmp.Or(strings.TrimSpace(m.OriginalID), strings.TrimSpace(existingB.OriginalID), modelKey)
			displayName := cmp.Or(strings.TrimSpace(m.Name), strings.TrimSpace(existingB.DisplayName), modelKey)

			// 不同步上游模型折扣与限时/分时折扣计划，统一保留本地自设值（新模型默认原价 1.0 且关闭）。
			globalDisc := existingB.GlobalDiscount
			if !globalDisc.IsPositive() {
				globalDisc = decimal.NewFromInt(1)
			}
			globalEn := existingB.GlobalDiscountEnabled
			siteDisc := existingB.SiteDiscount
			if !siteDisc.IsPositive() {
				siteDisc = decimal.NewFromInt(1)
			}
			siteEn := existingB.SiteDiscountEnabled
			discountSchedule := existingB.DiscountSchedule
			if !hasExisting || resetDiscounts {
				globalDisc = decimal.NewFromInt(1)
				globalEn = 0
				siteDisc = decimal.NewFromInt(1)
				siteEn = 0
				discountSchedule = ""
			}
			preDed := existingB.PreDeduction
			if !hasExisting && !preDed.IsPositive() {
				preDed = decimal.NewFromFloat(0.01)
			}
			finalBillingID := existingB.BillingRuleID
			if !hasExisting || overwrite || finalBillingID == 0 {
				finalBillingID = billingID
			}
			sortOrd := existingB.SortOrder
			if !hasExisting || m.SortOrder != 0 {
				sortOrd = m.SortOrder
			}

			binding := pricing.ModelRuleBinding{
				Model:                 modelKey,
				DisplayName:           displayName,
				ModelAlias:            existingB.ModelAlias,
				BillingRuleID:         finalBillingID,
				ForwardRuleIDs:        fwdJSON,
				PreDeduction:          preDed,
				EnableLogContent:      existingB.EnableLogContent,
				SiteDiscount:          siteDisc,
				SiteDiscountEnabled:   siteEn,
				GlobalDiscount:        globalDisc,
				GlobalDiscountEnabled: globalEn,
				DiscountSchedule:      discountSchedule,
				IsListed:              0,
				IsActive:              1,
				SortOrder:             sortOrd,
				UID:                   uidVal,
				Mid:                   midVal,
				OriginalID:            origID,
				ProviderID:            provItem.ID,
				APIProviderID:         provItem.ID,
				TypeID:                tpItem.ID,
				FeatureAttributes:     featAttr,
				Remark:                existingB.Remark,
				GroupRatiosJSON:       cmp.Or(existingB.GroupRatiosJSON, "{}"),
			}
			if activeChannelModels[modelKey] {
				binding.IsListed = 1
			} else if hasExisting && !overwrite {
				binding.IsListed = existingB.IsListed
			}
			if hasExisting {
				binding.IsActive = existingB.IsActive
			}
			cols := []string{"display_name", "provider_id", "api_provider_id", "type_id", "feature_attributes", "updated_at"}
			if overwrite || existingB.BillingRuleID == 0 {
				cols = append(cols, "billing_rule_id")
			}
			if overwrite || existingB.ForwardRuleIDs == "" || existingB.ForwardRuleIDs == "[]" {
				cols = append(cols, "forward_rule_ids")
			}
			if existingB.UID == 0 {
				cols = append(cols, "uid")
			}
			if existingB.Mid == "" {
				cols = append(cols, "mid")
			}
			if overwrite || existingB.OriginalID == "" {
				cols = append(cols, "original_id")
			}
			if activeChannelModels[modelKey] || overwrite {
				cols = append(cols, "is_listed")
			}
			if m.SortOrder != 0 {
				cols = append(cols, "sort_order")
			}
			if resetDiscounts {
				cols = append(cols, "site_discount", "site_discount_enabled", "global_discount", "global_discount_enabled", "discount_schedule")
			}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model"}}, DoUpdates: clause.AssignmentColumns(cols)}).Create(&binding).Error; err != nil {
				return fmt.Errorf("upsert model binding %s: %w", modelKey, err)
			}

			newExts[modelKey] = v1ModelExt{
				ProviderSet:       true,
				ProviderID:        provItem.ID,
				APIProviderSet:    true,
				APIProviderID:     provItem.ID,
				TypeSet:           true,
				TypeID:            tpItem.ID,
				OriginalID:        origID,
				Mid:               midVal,
				Remark:            binding.Remark,
				FeatureAttributes: featAttr,
				GroupRatios:       binding.GroupRatiosJSON,
			}

			if hasExisting {
				res.UpdatedModels++
			} else {
				res.CreatedModels++
			}
			if len(res.SampleModels) < 8 {
				res.SampleModels = append(res.SampleModels, modelKey)
			}
		}

		if err := syncClassificationsTx(tx, v1KeyModelProviders, providersList); err != nil {
			return err
		}
		if err := syncClassificationsTx(tx, v1KeyModelAPIProviders, apiProvidersList); err != nil {
			return err
		}
		if err := syncClassificationsTx(tx, v1KeyModelTypes, typesList); err != nil {
			return err
		}
		return updateSettingJSON(tx, v1KeyModelExt, map[string]v1ModelExt{}, func(m *map[string]v1ModelExt) error {
			if *m == nil {
				*m = make(map[string]v1ModelExt, len(newExts))
			}
			for k, v := range newExts {
				(*m)[k] = v
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}

	s.invalidateSettingsCache()
	s.invalidateCache(relay.KindPrice, "")
	s.invalidateCache(relay.KindForwardRule, "")
	s.invalidateCache(relay.KindBillingRule, "")
	return res, nil
}

func (s *Server) v1AdminSyncMarketplace(c *gin.Context) {
	var req SyncMarketplaceRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, "invalid marketplace sync request")
			return
		}
	}
	res, err := s.SyncMarketplaceCatalog(c.Request.Context(), req)
	if err != nil {
		s.Log().Warn("marketplace sync failed", "err", err)
		fail(c, http.StatusBadGateway, err.Error())
		return
	}
	s.writeAudit(c, "v1_marketplace_sync", res.SourceOrigin,
		fmt.Sprintf("format=%s created=%d updated=%d tiered=%d skipped_arts=%d icons=%d",
			cmp.Or(res.DetectedFormat, marketplaceFormatMarketplace), res.CreatedModels, res.UpdatedModels, res.TieredModels, res.SkippedArtsModels, res.SyncedIcons))
	formatNote := ""
	if res.DetectedFormat == marketplaceFormatNewAPI {
		formatNote = fmt.Sprintf("（NewAPI 基础价/分档模式，含分档 %d 个，已忽略分组定价）", res.TieredModels)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    res,
		"message": fmt.Sprintf("已采集 %d 个模型至模型仓库%s（新增 %d / 更新 %d，剔除自研 %d 个，待渠道接入后自动投入使用）、品牌 %d 个、图标 %d 个、计费规则 %d/%d",
			res.DeduplicatedModels, formatNote, res.CreatedModels, res.UpdatedModels, res.SkippedArtsModels,
			res.SyncedProviders, res.SyncedIcons, res.CreatedBillingRules, res.CreatedBillingRules+res.ReusedBillingRules),
	})
}

func (s *Server) loadLobeIconBytes(ctx context.Context, slug string) ([]byte, bool) {
	clean := safeIconSlug(slug)
	if clean == "" {
		return nil, false
	}
	if s.db != nil {
		var row Setting
		if err := s.readOnly().WithContext(ctx).Select("value").Where("name = ?", siteIconSVGSettingPrefix+clean).Take(&row).Error; err == nil {
			if sanitized, ok := sanitizeSVGContent([]byte(row.Value)); ok {
				return []byte(sanitized), true
			}
		}
	}
	for _, dir := range lobeIconsCandidateDirs() {
		raw, err := os.ReadFile(filepath.Join(dir, clean+".svg"))
		if err == nil {
			if sanitized, ok := sanitizeSVGContent(raw); ok {
				return []byte(sanitized), true
			}
		}
	}
	return nil, false
}

func (s *Server) handleServeLobeIcon(c *gin.Context) {
	file := strings.TrimSpace(c.Param("file"))
	slug := strings.TrimSuffix(file, ".svg")
	if slug == "" {
		c.Status(http.StatusNotFound)
		return
	}
	data, ok := s.loadLobeIconBytes(c.Request.Context(), slug)
	if !ok && slug != "default-model" {
		data, ok = s.loadLobeIconBytes(c.Request.Context(), "default-model")
	}
	if !ok {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", "public, max-age=86400")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	c.Data(http.StatusOK, "image/svg+xml; charset=utf-8", data)
}

func (s *Server) v1SiteIconsPublic(c *gin.Context) {
	ctx := c.Request.Context()
	page := 1
	if p, err := strconv.Atoi(strings.TrimSpace(c.Query("page"))); err == nil && p > 0 {
		page = p
	}
	size := 60
	if sz, err := strconv.Atoi(strings.TrimSpace(c.Query("size"))); err == nil && sz > 0 {
		size = min(sz, 200)
	}
	q := strings.ToLower(strings.TrimSpace(c.Query("q")))

	verMap := map[string]string{}
	if s.db != nil {
		if raw := s.getSetting(v1KeySiteIconsVersions); strings.TrimSpace(raw) != "" {
			_ = json.Unmarshal([]byte(raw), &verMap)
		}
	}

	type siteIconDTO struct {
		ID        int    `json:"id"`
		Name      string `json:"name"`
		Title     string `json:"title"`
		FilePath  string `json:"file_path"`
		Source    string `json:"source"`
		Category  string `json:"category"`
		UpdatedAt string `json:"updated_at,omitempty"`
	}

	slugsMap := make(map[string]string)
	if s.db != nil {
		var rows []Setting
		if err := s.readOnly().WithContext(ctx).Select("name").Where("name LIKE ?", siteIconSVGSettingPrefix+"%").Find(&rows).Error; err == nil {
			for _, r := range rows {
				if slug := safeIconSlug(strings.TrimPrefix(r.Name, siteIconSVGSettingPrefix)); slug != "" {
					slugsMap[slug] = "marketplace"
				}
			}
		}
	}
	for _, dir := range lobeIconsCandidateDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".svg") {
				continue
			}
			if slug := safeIconSlug(strings.TrimSuffix(ent.Name(), ".svg")); slug != "" {
				if _, exists := slugsMap[slug]; !exists {
					slugsMap[slug] = "builtin"
				}
			}
		}
	}

	items := make([]siteIconDTO, 0, len(slugsMap))
	names := make([]string, 0, len(slugsMap))
	for slug := range slugsMap {
		if q == "" || strings.Contains(strings.ToLower(slug), q) {
			names = append(names, slug)
		}
	}
	slices.Sort(names)
	for i, slug := range names {
		items = append(items, siteIconDTO{
			ID:        i + 1,
			Name:      slug,
			Title:     slug,
			FilePath:  "/assets/icons/lobe/" + slug + ".svg",
			Source:    slugsMap[slug],
			Category:  "lobe",
			UpdatedAt: verMap[slug],
		})
	}
	total := len(items)
	if total == 0 || page-1 > (total-1)/size {
		items = []siteIconDTO{}
	} else {
		start := (page - 1) * size
		end := min(start+size, total)
		items = items[start:end]
	}
	c.JSON(http.StatusOK, gin.H{
		"data":  items,
		"total": total,
		"page":  page,
		"size":  size,
	})
}
