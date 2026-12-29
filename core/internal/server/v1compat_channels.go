package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	v1SettingChannelProviders = "v1_channel_config_providers_json"
	v1SettingChannelMeta      = "v1_channel_meta_json"
)

type v1BoundChannelSummary struct {
	ID                uint64 `json:"id"`
	Name              string `json:"name"`
	GroupAID          string `json:"group_aid,omitempty"`
	IsHA              bool   `json:"is_ha"`
	Status            int8   `json:"status"`
	EffectivePriority int    `json:"effective_priority"`
	EffectiveWeight   int    `json:"effective_weight"`
}

type v1ChannelConfig struct {
	ID                          uint64                  `json:"id"`
	Name                        string                  `json:"name"`
	ProviderType                string                  `json:"provider_type"`
	BaseURL                     string                  `json:"base_url"`
	APIKeyEnc                   string                  `json:"api_key_enc,omitempty"`
	APIKeyMask                  string                  `json:"api_key"`
	HasAPIKey                   bool                    `json:"has_api_key"`
	Remark                      string                  `json:"remark"`
	YID                         string                  `json:"yid"`
	CategoryID                  *uint64                 `json:"category_id,omitempty"`
	CategoryIDs                 []uint64                `json:"category_ids,omitempty"`
	Status                      int8                    `json:"status"`
	SortOrder                   int                     `json:"sort_order"`
	Priority                    int                     `json:"priority"`
	Weight                      int                     `json:"weight"`
	Rate                        float64                 `json:"rate"`
	UpstreamSystem              string                  `json:"upstream_system,omitempty"`
	UpstreamGroup               string                  `json:"upstream_group,omitempty"`
	UpstreamSyncIntervalMinutes int                     `json:"upstream_sync_interval_minutes"`
	UpstreamSyncRateAdd         float64                 `json:"upstream_sync_rate_add"`
	UpstreamCurrency            string                  `json:"upstream_currency,omitempty"`
	SiteCurrency                string                  `json:"site_currency,omitempty"`
	CurrencyRate                float64                 `json:"currency_rate,omitempty"`
	UpstreamCurrencyRate        float64                 `json:"upstream_currency_rate,omitempty"`
	UpstreamUserID              string                  `json:"upstream_user_id,omitempty"`
	UpstreamAccessToken         string                  `json:"upstream_access_token,omitempty"`
	HasUpstreamAccessToken      bool                    `json:"has_upstream_access_token"`
	UpstreamSyncedAt            *string                 `json:"upstream_synced_at,omitempty"`
	VolcAK                      string                  `json:"volc_ak,omitempty"`
	VolcSK                      string                  `json:"volc_sk,omitempty"`
	HasVolcCredentials          bool                    `json:"has_volc_credentials"`
	UpstreamBalance             *float64                `json:"upstream_balance,omitempty"`
	UpstreamBalanceUpdatedAt    *string                 `json:"upstream_balance_updated_at,omitempty"`
	BoundChannelCount           int                     `json:"bound_channel_count"`
	BoundChannels               []v1BoundChannelSummary `json:"bound_channels"`
	QuotaLimit                  float64                 `json:"quota_limit"`
	DailyQuotaLimit             float64                 `json:"daily_quota_limit"`
	WeeklyQuotaLimit            float64                 `json:"weekly_quota_limit"`
	MonthlyQuotaLimit           float64                 `json:"monthly_quota_limit"`
	DailyResetHour              int                     `json:"daily_reset_hour"`
	DailyResetMinute            int                     `json:"daily_reset_minute"`
	DailyResetCooldownMinutes   int                     `json:"daily_reset_cooldown_minutes"`
	CreatedAt                   string                  `json:"created_at"`
	UpdatedAt                   string                  `json:"updated_at"`
}

type v1ChannelMeta struct {
	RawProviderType   string          `json:"raw_provider_type,omitempty"`
	PresetID          *uint64         `json:"preset_id,omitempty"`
	ModelMids         []string        `json:"model_mids,omitempty"`
	GroupAID          string          `json:"group_aid,omitempty"`
	SortOrder         int             `json:"sort_order,omitempty"`
	UserGroups        []string        `json:"user_groups,omitempty"`
	ExcludeUserGroups []string        `json:"exclude_user_groups,omitempty"`
	Config            json.RawMessage `json:"config,omitempty"`
}

func (s *Server) resolveCanonicalChannelModels(ctx context.Context, raw []string) ([]string, []string) {
	midToModel := map[string]string{}
	extMap := s.loadV1ModelExtMap()
	for modelName, ext := range extMap {
		if ext.Mid != "" {
			midToModel[ext.Mid] = modelName
		}
		midToModel["m-"+strconv.FormatUint(modelNumericID(modelName), 10)] = modelName
	}
	var bindings []pricing.ModelRuleBinding
	if err := s.readOnly().WithContext(ctx).Select("model, mid, uid").Find(&bindings).Error; err == nil {
		for _, b := range bindings {
			if m := strings.TrimSpace(b.Mid); m != "" {
				midToModel[m] = b.Model
			}
			if b.UID > 0 {
				midToModel["m-"+strconv.FormatUint(b.UID, 10)] = b.Model
			}
			midToModel["m-"+strconv.FormatUint(modelNumericID(b.Model), 10)] = b.Model
		}
	}
	var prices []relay.ModelPrice
	if err := s.readOnly().WithContext(ctx).Select("model").Find(&prices).Error; err == nil {
		for _, p := range prices {
			midToModel["m-"+strconv.FormatUint(modelNumericID(p.Model), 10)] = p.Model
		}
	}

	canonical := make([]string, 0, len(raw))
	rawList := make([]string, 0, len(raw))
	seenCanon := make(map[string]struct{}, len(raw))
	seenRaw := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seenRaw[trimmed]; !ok {
			seenRaw[trimmed] = struct{}{}
			rawList = append(rawList, trimmed)
		}
		resolved := trimmed
		if mapped, ok := midToModel[trimmed]; ok && mapped != "" {
			resolved = mapped
		}
		if _, ok := seenCanon[resolved]; !ok {
			seenCanon[resolved] = struct{}{}
			canonical = append(canonical, resolved)
		}
	}
	return canonical, rawList
}

func (s *Server) resolveV1SubChannels(presetID *uint64, rawConfig json.RawMessage) (*v1ChannelConfig, []v1ChannelConfig) {
	all := s.loadV1ChannelConfigs()
	byID := make(map[uint64]v1ChannelConfig, len(all))
	for _, item := range all {
		byID[item.ID] = item
	}

	var parsed struct {
		SubChannels []uint64 `json:"sub_channels"`
	}
	if len(rawConfig) > 0 {
		_ = json.Unmarshal(rawConfig, &parsed)
	}
	subs := make([]v1ChannelConfig, 0, len(parsed.SubChannels))
	seen := make(map[uint64]struct{}, len(parsed.SubChannels))
	for _, sid := range parsed.SubChannels {
		if _, ok := seen[sid]; ok {
			continue
		}
		if cfg, ok := byID[sid]; ok {
			seen[sid] = struct{}{}
			subs = append(subs, cfg)
		}
	}

	var primary *v1ChannelConfig
	if presetID != nil && *presetID > 0 {
		if cfg, ok := byID[*presetID]; ok {
			c := cfg
			primary = &c
		}
	}
	if primary == nil && len(subs) > 0 {
		c := subs[0]
		primary = &c
	}
	return primary, subs
}

func (s *Server) v1ListChannels(c *gin.Context) {
	ctx := c.Request.Context()
	var channels []relay.Channel
	if err := s.readOnly().WithContext(ctx).Where("owner_org_id = 0").Order("priority DESC, id DESC").Find(&channels).Error; err != nil {
		fail(c, http.StatusInternalServerError, "list channels failed")
		return
	}
	metaMap := s.loadV1ChannelMetaMap()
	if err := loadV1TargetSettings(s.readOnly().WithContext(ctx), channels, metaMap); err != nil {
		fail(c, http.StatusInternalServerError, "list channel targets failed")
		return
	}
	grpMap := s.loadChannelGroupsMap(ctx)
	modelFwdMap, modelBillMap := s.loadChannelModelOverridesMap(ctx)
	out := make([]gin.H, 0, len(channels))
	for _, ch := range channels {
		out = append(out, s.formatV1TkeChannelWithRelations(ch, metaMap[ch.ID], grpMap[ch.ID], modelFwdMap[ch.ID], modelBillMap[ch.ID]))
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (s *Server) formatV1TkeChannel(ch relay.Channel, meta v1ChannelMeta) gin.H {
	ctx := context.Background()
	grpMap := s.loadChannelGroupsMap(ctx)
	modelFwdMap, modelBillMap := s.loadChannelModelOverridesMap(ctx)
	return s.formatV1TkeChannelWithRelations(ch, meta, grpMap[ch.ID], modelFwdMap[ch.ID], modelBillMap[ch.ID])
}

func (s *Server) formatV1TkeChannelWithRelations(ch relay.Channel, meta v1ChannelMeta, groups []string, modelForwardRules, modelBillingRules map[string]uint64) gin.H {
	models := []string{}
	if len(meta.ModelMids) > 0 {
		models = slices.Clone(meta.ModelMids)
	} else {
		for item := range strings.SplitSeq(ch.Models, ",") {
			if m := strings.TrimSpace(item); m != "" {
				models = append(models, m)
			}
		}
	}
	mapping := map[string]string{}
	if strings.TrimSpace(ch.ModelMapping) != "" {
		_ = json.Unmarshal([]byte(ch.ModelMapping), &mapping)
	}
	effGroups := normalizeGroupList(groups)
	if groups == nil && len(effGroups) == 0 {
		effGroups = splitCSVUnique(ch.UserGroupsCSV)
	}
	if groups == nil && len(effGroups) == 0 {
		effGroups = normalizeGroupList(meta.UserGroups)
	}
	if groups == nil && ch.OwnerOrgID == 0 && len(effGroups) == 0 {
		effGroups = []string{"default"}
	}
	effExcludes := normalizeGroupList(meta.ExcludeUserGroups)
	if len(effExcludes) == 0 {
		effExcludes = splitCSVUnique(ch.ExcludeUserGroupsCSV)
	}
	if effExcludes == nil {
		effExcludes = []string{}
	}
	rateF, _ := ch.UpstreamCostRatio.Float64()
	if rateF <= 0 {
		rateF = 1
	}
	aid := cmp.Or(ch.GroupAID, meta.GroupAID, "A"+strconv.FormatUint(ch.ID, 10))
	var cfgVal any = map[string]any{}
	if len(meta.Config) > 0 {
		_ = json.Unmarshal(meta.Config, &cfgVal)
	} else if strings.TrimSpace(ch.ConfigJSON) != "" && strings.TrimSpace(ch.ConfigJSON) != "{}" {
		_ = json.Unmarshal([]byte(ch.ConfigJSON), &cfgVal)
	}
	var catID *uint64
	if ch.CategoryID > 0 {
		v := ch.CategoryID
		catID = &v
	}
	presetID := meta.PresetID
	if presetID == nil && ch.PresetID > 0 {
		p := ch.PresetID
		presetID = &p
	}
	sortOrder := meta.SortOrder
	if sortOrder == 0 && ch.SortOrder != 0 {
		sortOrder = ch.SortOrder
	}
	return gin.H{
		"id":                      ch.ID,
		"name":                    ch.Name,
		"remark":                  ch.Remark,
		"provider_type":           cmp.Or(ch.RawProviderType, meta.RawProviderType, ch.Provider),
		"base_url":                ch.BaseURL,
		"models":                  models,
		"model_mapping":           mapping,
		"groups":                  effGroups,
		"user_groups":             slices.Clone(effGroups),
		"exclude_user_groups":     effExcludes,
		"default_forward_rule_id": ch.DefaultForwardRuleID,
		"model_forward_rules":     cloneStringUintMap(modelForwardRules),
		"model_billing_rules":     cloneStringUintMap(modelBillingRules),
		"group_aid":               aid,
		"preset_id":               presetID,
		"category_id":             catID,
		"sort_order":              sortOrder,
		"priority":                ch.Priority,
		"weight":                  ch.Weight,
		"status":                  ch.Status,
		"thinking_to_content":     ch.ThinkingToContent == 1,
		"quota_limit":             -1,
		"quota_used":              0,
		"daily_quota_limit":       -1,
		"weekly_quota_limit":      -1,
		"monthly_quota_limit":     -1,
		"rate":                    rateF,
		"config":                  cfgVal,
		"created_at":              time.Now().UTC().Format(time.RFC3339),
	}
}

func (s *Server) v1CreateChannel(c *gin.Context) {
	if s.keyring == nil {
		fail(c, http.StatusServiceUnavailable, "LAIAI_DATA_KEYS not configured")
		return
	}
	var req struct {
		Name                 string            `json:"name" binding:"required"`
		Remark               string            `json:"remark"`
		ProviderType         string            `json:"provider_type"`
		BaseURL              string            `json:"base_url"`
		APIKey               string            `json:"api_key"`
		Models               []string          `json:"models"`
		ModelMapping         map[string]string `json:"model_mapping"`
		Priority             int               `json:"priority"`
		Weight               int               `json:"weight"`
		Rate                 float64           `json:"rate"`
		CategoryID           *uint64           `json:"category_id"`
		PresetID             *uint64           `json:"preset_id"`
		SortOrder            int               `json:"sort_order"`
		Groups               []string          `json:"groups"`
		UserGroups           []string          `json:"user_groups"`
		ExcludeUserGroups    []string          `json:"exclude_user_groups"`
		DefaultForwardRuleID uint64            `json:"default_forward_rule_id"`
		ModelForwardRules    map[string]uint64 `json:"model_forward_rules"`
		ModelBillingRules    map[string]uint64 `json:"model_billing_rules"`
		Config               json.RawMessage   `json:"config"`
		TargetChanges        []v1TargetChange  `json:"target_changes"`
		Status               *int8             `json:"status"`
		ThinkingToContent    bool              `json:"thinking_to_content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid channel request")
		return
	}

	provider := mapTkeProviderToRelay(cmp.Or(req.ProviderType, "openai"))
	fwdCheckIDs := make([]uint64, 0, 1+len(req.ModelForwardRules))
	if req.DefaultForwardRuleID > 0 {
		fwdCheckIDs = append(fwdCheckIDs, req.DefaultForwardRuleID)
	}
	for _, fid := range req.ModelForwardRules {
		if fid > 0 {
			fwdCheckIDs = append(fwdCheckIDs, fid)
		}
	}
	if err := s.validateForwardRuleIDs(c.Request.Context(), fwdCheckIDs...); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	billCheckIDs := make([]uint64, 0, len(req.ModelBillingRules))
	for _, bid := range req.ModelBillingRules {
		if bid > 0 {
			billCheckIDs = append(billCheckIDs, bid)
		}
	}
	if err := s.validateBillingRuleIDs(c.Request.Context(), billCheckIDs...); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	key, ok := s.channelKeyEdit(c, &req.APIKey)
	if !ok {
		return
	}
	var credEnc string
	if key != nil {
		credEnc = key.CredentialEnc
	}
	mappingJSON := ""
	if len(req.ModelMapping) > 0 {
		if b, err := json.Marshal(req.ModelMapping); err == nil {
			mappingJSON = string(b)
		}
	}
	if err := relay.ValidateModelMapping(mappingJSON); err != nil {
		fail(c, 400, err.Error())
		return
	}
	var catID uint64
	if req.CategoryID != nil {
		catID = *req.CategoryID
	}
	rateDec := decimal.NewFromInt(1)
	if req.Rate > 0 {
		rateDec = decimal.NewFromFloat(req.Rate)
	}
	status := int8(1)
	if req.Status != nil {
		status = *req.Status
	}
	weight := req.Weight
	if weight <= 0 {
		weight = 1
	}

	canonicalModels, rawModelMids := s.resolveCanonicalChannelModels(c.Request.Context(), req.Models)
	var thinkingToContent int8
	if req.ThinkingToContent {
		thinkingToContent = 1
	}
	effGroups := normalizeGroupList(req.Groups)
	if len(effGroups) == 0 {
		effGroups = normalizeGroupList(req.UserGroups)
	}
	effGroups = s.normalizeChannelInputGroups(c.Request.Context(), effGroups)
	if len(effGroups) == 0 {
		effGroups = []string{"default"}
	}
	effExcludes := normalizeGroupList(req.ExcludeUserGroups)
	cfgJSON := "{}"
	if len(bytes.TrimSpace(req.Config)) > 0 {
		cfgJSON = string(bytes.TrimSpace(req.Config))
	}
	ch := relay.Channel{
		Name:                 strings.TrimSpace(req.Name),
		Remark:               req.Remark,
		Provider:             provider,
		BaseURL:              baseURL,
		CredentialEnc:        credEnc,
		Models:               joinTrim(canonicalModels),
		ModelMapping:         mappingJSON,
		Priority:             req.Priority,
		Weight:               weight,
		MaxConcurrentTasks:   3,
		ThinkingToContent:    thinkingToContent,
		CategoryID:           catID,
		UpstreamCostRatio:    rateDec,
		Status:               status,
		RawProviderType:      strings.TrimSpace(req.ProviderType),
		PresetID:             derefUint64(req.PresetID),
		SortOrder:            req.SortOrder,
		DefaultForwardRuleID: req.DefaultForwardRuleID,
		UserGroupsCSV:        joinTrim(effGroups),
		ExcludeUserGroupsCSV: joinTrim(effExcludes),
		ConfigJSON:           cfgJSON,
	}
	meta := v1ChannelMeta{
		RawProviderType:   strings.TrimSpace(req.ProviderType),
		PresetID:          req.PresetID,
		ModelMids:         rawModelMids,
		SortOrder:         req.SortOrder,
		UserGroups:        effGroups,
		ExcludeUserGroups: effExcludes,
		Config:            req.Config,
	}
	if err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := lockChannelRules(tx, req.DefaultForwardRuleID, req.ModelForwardRules, req.ModelBillingRules); err != nil {
			return err
		}
		primary, subs, err := loadChannelTargets(tx, ch.PresetID, cfgJSON)
		if err != nil {
			return err
		}
		if !unmanagedChannelTargets(tx, primary, subs) {
			return relay.ErrCredentialUnavailable
		}
		if primary != nil {
			ch.BaseURL = cmp.Or(ch.BaseURL, primary.BaseURL)
			ch.CredentialEnc = cmp.Or(ch.CredentialEnc, primary.APIKeyEnc)
			if primary.ProviderType != "" && (req.ProviderType == "" || req.ProviderType == "high_availability_group" || req.ProviderType == "custom") {
				ch.Provider = mapTkeProviderToRelay(primary.ProviderType)
			}
			if req.Rate <= 0 && primary.Rate > 0 {
				ch.UpstreamCostRatio = decimal.NewFromFloat(primary.Rate)
			}
		}
		ch.BaseURL = cmp.Or(ch.BaseURL, relay.DefaultBaseURLFor(ch.Provider), "https://api.openai.com")
		// Unconfigured channels may be saved as drafts. Only an explicitly
		// addressed self-hosted target may dispatch without authentication.
		if primary == nil && key == nil && baseURL != "" {
			switch ch.Provider {
			case "ollama", "vllm", "xinference":
				ch.CredentialEnc, err = s.keyring.Encrypt("")
				if err != nil {
					return err
				}
			}
		}
		if err := tx.Create(&ch).Error; err != nil {
			return err
		}
		if primary == nil && key != nil {
			key.ChannelID = ch.ID
			if err := tx.Create(key).Error; err != nil {
				return err
			}
		}
		aid, aerr := idgen.AllocateChannelAID(tx)
		if aerr != nil || aid == "" {
			aid = "A" + strconv.FormatUint(ch.ID, 10)
		}
		meta.GroupAID = aid
		ch.GroupAID = aid
		if err := tx.Model(&relay.Channel{}).Where("id = ?", ch.ID).Update("group_aid", aid).Error; err != nil {
			return err
		}
		if err := updateV1ChannelMeta(tx, ch.ID, func(current *v1ChannelMeta) { *current = meta }); err != nil {
			return err
		}
		if err := s.patchChannelRelations(tx, &ch, channelPatch{groups: effGroups, models: canonicalModels, mapping: req.ModelMapping, forward: req.ModelForwardRules, billing: req.ModelBillingRules, subs: subs}); err != nil {
			return err
		}
		return applyV1TargetChanges(tx, ch, &meta, req.TargetChanges)
	}); err != nil {
		if errors.Is(err, relay.ErrCredentialUnavailable) {
			fail(c, http.StatusConflict, "managed credential cannot be copied")
			return
		}
		if errors.Is(err, errRuleConflict) || errors.Is(err, errTargetConflict) {
			fail(c, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, errChannelConfig) {
			fail(c, 400, err.Error())
			return
		}
		s.Log().Error("save channel metadata", "channel", ch.ID, "err", err)
		fail(c, http.StatusInternalServerError, "save channel metadata failed")
		return
	}
	s.invalidateSettingsCache()
	s.invalidateCache(relay.KindChannel, "")
	s.invalidateCache(relay.KindForwardRule, "")
	s.invalidateCache(relay.KindBillingRule, "")
	s.writeAudit(c, "v1_channel_create", strconv.FormatUint(ch.ID, 10), "created channel "+ch.Name)
	c.JSON(http.StatusCreated, gin.H{"data": s.formatV1TkeChannelWithRelations(ch, meta, effGroups, req.ModelForwardRules, req.ModelBillingRules)})
}

func (s *Server) v1UpdateChannel(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	var ch relay.Channel
	if err := s.db.WithContext(c.Request.Context()).Where("id = ? AND owner_org_id = 0", id).First(&ch).Error; err != nil {
		fail(c, http.StatusNotFound, "channel not found")
		return
	}
	// The compatibility editor merges presets and subtargets, and has no
	// field for a pinned historical converter. Keep its key pool independent.
	if relay.LegacyTextConverter(ch.Converter) {
		fail(c, http.StatusBadRequest, "update this channel through the dedicated channel API")
		return
	}
	var req struct {
		Name                 *string            `json:"name"`
		Remark               *string            `json:"remark"`
		ProviderType         *string            `json:"provider_type"`
		BaseURL              *string            `json:"base_url"`
		APIKey               *string            `json:"api_key"`
		Models               *[]string          `json:"models"`
		ModelMapping         *map[string]string `json:"model_mapping"`
		Priority             *int               `json:"priority"`
		Weight               *int               `json:"weight"`
		Rate                 *float64           `json:"rate"`
		CategoryID           *uint64            `json:"category_id"`
		PresetID             *uint64            `json:"preset_id"`
		SortOrder            *int               `json:"sort_order"`
		Groups               *[]string          `json:"groups"`
		UserGroups           *[]string          `json:"user_groups"`
		ExcludeUserGroups    *[]string          `json:"exclude_user_groups"`
		DefaultForwardRuleID *uint64            `json:"default_forward_rule_id"`
		ModelForwardRules    *map[string]uint64 `json:"model_forward_rules"`
		ModelBillingRules    *map[string]uint64 `json:"model_billing_rules"`
		Config               json.RawMessage    `json:"config"`
		TargetChanges        []v1TargetChange   `json:"target_changes"`
		ExpectedSubChannels  *[]uint64          `json:"expected_sub_channels"`
		Status               *int8              `json:"status"`
		ThinkingToContent    *bool              `json:"thinking_to_content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}

	updates := map[string]any{}
	if req.Remark != nil {
		updates["remark"] = *req.Remark
	}
	if req.Name != nil {
		updates["name"] = strings.TrimSpace(*req.Name)
	}
	if req.ProviderType != nil {
		updates["provider"] = mapTkeProviderToRelay(*req.ProviderType)
		updates["raw_provider_type"] = strings.TrimSpace(*req.ProviderType)
	}
	if req.BaseURL != nil && strings.TrimSpace(*req.BaseURL) != "" {
		updates["base_url"] = strings.TrimSpace(*req.BaseURL)
	}
	key, ok := s.channelKeyEdit(c, req.APIKey)
	if !ok {
		return
	}
	if key != nil {
		updates["credential_enc"] = key.CredentialEnc
	}

	var fwdCheckIDs []uint64
	if req.DefaultForwardRuleID != nil {
		if *req.DefaultForwardRuleID > 0 {
			fwdCheckIDs = append(fwdCheckIDs, *req.DefaultForwardRuleID)
		}
		updates["default_forward_rule_id"] = *req.DefaultForwardRuleID
	}
	if req.ModelForwardRules != nil {
		for _, fid := range *req.ModelForwardRules {
			if fid > 0 {
				fwdCheckIDs = append(fwdCheckIDs, fid)
			}
		}
	}
	if err := s.validateForwardRuleIDs(c.Request.Context(), fwdCheckIDs...); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	var billCheckIDs []uint64
	if req.ModelBillingRules != nil {
		for _, bid := range *req.ModelBillingRules {
			if bid > 0 {
				billCheckIDs = append(billCheckIDs, bid)
			}
		}
	}
	if err := s.validateBillingRuleIDs(c.Request.Context(), billCheckIDs...); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}

	var canonicalModels []string
	var updatedModelMids []string
	if req.Models != nil {
		canonicalModels, updatedModelMids = s.resolveCanonicalChannelModels(c.Request.Context(), *req.Models)
		updates["models"] = joinTrim(canonicalModels)
	}
	if req.ModelMapping != nil {
		if b, err := json.Marshal(*req.ModelMapping); err == nil {
			if err := relay.ValidateModelMapping(string(b)); err != nil {
				fail(c, 400, err.Error())
				return
			}
			updates["model_mapping"] = string(b)
		}
	}
	if req.Priority != nil {
		updates["priority"] = *req.Priority
	}
	if req.Weight != nil && *req.Weight > 0 {
		updates["weight"] = *req.Weight
	}
	if req.Rate != nil && *req.Rate > 0 {
		updates["upstream_cost_ratio"] = decimal.NewFromFloat(*req.Rate)
	}
	if req.CategoryID != nil {
		updates["category_id"] = *req.CategoryID
	}
	if req.PresetID != nil {
		updates["preset_id"] = *req.PresetID
	}
	if req.SortOrder != nil {
		updates["sort_order"] = *req.SortOrder
	}
	if req.Status != nil {
		updates["status"] = *req.Status
	}
	if req.ThinkingToContent != nil {
		updates["thinking_to_content"] = b2i8(*req.ThinkingToContent)
	}
	var updatedGroups []string
	hasGroupUpdate := req.Groups != nil || req.UserGroups != nil
	if req.Groups != nil {
		updatedGroups = s.normalizeChannelInputGroups(c.Request.Context(), *req.Groups)
	} else if req.UserGroups != nil {
		updatedGroups = s.normalizeChannelInputGroups(c.Request.Context(), *req.UserGroups)
	}
	if hasGroupUpdate {
		updates["user_groups_csv"] = joinTrim(updatedGroups)
	}
	var updatedExcludes []string
	if req.ExcludeUserGroups != nil {
		updatedExcludes = normalizeGroupList(*req.ExcludeUserGroups)
		updates["exclude_user_groups_csv"] = joinTrim(updatedExcludes)
	}
	ctx := c.Request.Context()
	meta := s.loadV1ChannelMetaMap()[id]
	writeMeta := req.Models != nil || req.ProviderType != nil || req.PresetID != nil || req.SortOrder != nil || hasGroupUpdate || req.ExcludeUserGroups != nil || len(req.Config) > 0
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", id).First(&ch).Error; err != nil {
			return err
		}
		if ch.OwnerOrgID != 0 {
			return gorm.ErrRecordNotFound
		}
		if req.ExpectedSubChannels != nil && !slices.Equal(compactUintIDs(*req.ExpectedSubChannels), parseSubChannelIDsJSON(ch.ConfigJSON)) {
			return errTargetConflict
		}
		enabling := req.Status != nil && *req.Status == 1 && ch.Status != 1
		patch := channelPatch{groups: updatedGroups, models: canonicalModels}
		if req.ModelMapping != nil {
			patch.mapping = *req.ModelMapping
		}
		if req.ModelForwardRules != nil {
			patch.forward = *req.ModelForwardRules
		}
		if req.ModelBillingRules != nil {
			patch.billing = *req.ModelBillingRules
		}
		if err := lockChannelRules(tx, derefUint64(req.DefaultForwardRuleID), patch.forward, patch.billing); err != nil {
			return err
		}
		cfg := ch.ConfigJSON
		var hasSubs bool
		if len(req.Config) > 0 {
			var err error
			cfg, hasSubs, err = patchChannelConfig(ch.ConfigJSON, req.Config)
			if err != nil {
				return err
			}
			req.Config = json.RawMessage(cfg)
			updates["config_json"] = cfg
		}
		if hasSubs || req.PresetID != nil {
			preset := ch.PresetID
			if req.PresetID != nil {
				preset = *req.PresetID
			}
			primary, subs, err := loadChannelTargets(tx, preset, cfg)
			if err != nil {
				return err
			}
			if !relay.NewCredentialManager(tx, nil).AllowsUnmanagedAccess(ctx, id, 0) || !unmanagedChannelTargets(tx, primary, subs) {
				return relay.ErrCredentialUnavailable
			}
			if hasSubs {
				patch.subs = subs
			}
			raw := ch.RawProviderType
			if req.ProviderType != nil {
				raw = *req.ProviderType
			}
			if primary != nil && (preset != ch.PresetID || req.PresetID != nil && preset > 0 && raw != "high_availability_group" && (req.BaseURL != nil || req.APIKey != nil || req.ProviderType != nil) || hasSubs && !slices.Equal(parseSubChannelIDsJSON(ch.ConfigJSON), parseSubChannelIDsJSON(cfg))) {
				direct := preset > 0 && raw != "high_availability_group"
				if primary.BaseURL != "" && (direct || updates["base_url"] == nil) {
					updates["base_url"] = primary.BaseURL
				}
				if direct && len(subs) == 0 {
					// A switch to a keyless preset must not keep using the
					// old account at the new provider's endpoint.
					if preset != ch.PresetID || ch.CredentialEnc != primary.APIKeyEnc {
						if err := s.syncPresetKeySlot(tx, id, primary.APIKeyEnc); err != nil {
							return err
						}
					}
					updates["credential_enc"] = primary.APIKeyEnc
				} else if primary.APIKeyEnc != "" && (direct || updates["credential_enc"] == nil) {
					updates["credential_enc"] = primary.APIKeyEnc
				}
				if primary.ProviderType != "" && (direct || raw == "" || raw == "high_availability_group") {
					updates["provider"] = mapTkeProviderToRelay(primary.ProviderType)
				}
			}
		}
		if key != nil && updates["credential_enc"] == key.CredentialEnc {
			// An explicit detachment may supply the new standalone key in
			// the same request. Validate the effective relationship.
			ch.ConfigJSON = cfg
			if req.PresetID != nil {
				ch.PresetID = *req.PresetID
			}
			if err := syncSingleChannelKey(tx, &ch, key); err != nil {
				return err
			}
		}
		if len(updates) > 0 {
			if err := tx.Model(&relay.Channel{}).Where("id=?", id).Updates(updates).Error; err != nil {
				return err
			}
		}
		if writeMeta {
			if err := updateV1ChannelMeta(tx, id, func(current *v1ChannelMeta) {
				if req.Models != nil {
					current.ModelMids = updatedModelMids
				}
				if req.ProviderType != nil {
					current.RawProviderType = strings.TrimSpace(*req.ProviderType)
				}
				if req.PresetID != nil {
					current.PresetID = req.PresetID
				}
				if req.SortOrder != nil {
					current.SortOrder = *req.SortOrder
				}
				if hasGroupUpdate {
					current.UserGroups = updatedGroups
				}
				if req.ExcludeUserGroups != nil {
					current.ExcludeUserGroups = updatedExcludes
				}
				if len(req.Config) > 0 {
					current.Config = req.Config
				}
				meta = *current
			}); err != nil {
				return err
			}

		}
		if err := tx.First(&ch, id).Error; err != nil {
			return err
		}
		if err := s.patchChannelRelations(tx, &ch, patch); err != nil {
			return err
		}
		if err := applyV1TargetChanges(tx, ch, &meta, req.TargetChanges); err != nil {
			return err
		}
		if enabling {
			var active []string
			if err := tx.Model(&relay.ChannelModelMeta{}).Where("channel_id=? AND enabled=1", ch.ID).Pluck("model", &active).Error; err != nil {
				return err
			}
			return promoteChannelModelsToListedTx(tx, &ch, active)
		}
		return nil
	}); err != nil {
		if errors.Is(err, relay.ErrCredentialUnavailable) {
			fail(c, http.StatusConflict, "managed credential cannot be copied")
			return
		}
		if errors.Is(err, errRuleConflict) || errors.Is(err, errTargetConflict) {
			fail(c, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, errChannelConfig) {
			fail(c, 400, err.Error())
			return
		}
		if errors.Is(err, errChannelKeyScope) {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
		s.Log().Error("update channel metadata", "channel", id, "err", err)
		fail(c, 500, "update channel metadata failed")
		return
	}
	if writeMeta {
		s.invalidateSettingsCache()
	}
	s.invalidateCache(relay.KindChannel, "")
	s.invalidateCache(relay.KindForwardRule, "")
	s.invalidateCache(relay.KindBillingRule, "")
	outFwdMap, outBillMap := s.loadChannelModelOverridesMap(ctx)
	c.JSON(http.StatusOK, gin.H{"data": s.formatV1TkeChannelWithRelations(ch, meta, s.loadChannelGroupsMap(ctx)[id], outFwdMap[id], outBillMap[id])})
}

func (s *Server) validateRuleIDsExist(ctx context.Context, table, errMsg string, ids ...uint64) error {
	clean := compactUintIDs(ids)
	if len(clean) == 0 {
		return nil
	}
	var cnt int64
	if err := s.db.WithContext(ctx).Table(table).Where("id IN ?", clean).Count(&cnt).Error; err != nil {
		if isMissingSchemaErr(err) {
			return nil
		}
		return err
	}
	if cnt != int64(len(clean)) {
		return errors.New(errMsg)
	}
	return nil
}

func (s *Server) validateForwardRuleIDs(ctx context.Context, ids ...uint64) error {
	return s.validateRuleIDsExist(ctx, "forward_rules", "referenced forward rule id not found", ids...)
}

func (s *Server) validateBillingRuleIDs(ctx context.Context, ids ...uint64) error {
	return s.validateRuleIDsExist(ctx, "billing_rules", "referenced billing rule id not found", ids...)
}

func (s *Server) v1DeleteChannel(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	if err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var ch relay.Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ? AND owner_org_id = 0", id).Take(&ch).Error; err != nil {
			return err
		}
		if err := relay.EraseCredentialLeases(tx, relay.CredentialTarget{ChannelID: id}); err != nil {
			return err
		}
		if err := tx.Where("channel_id = ?", id).Delete(&relay.ChannelCredential{}).Error; err != nil {
			return err
		}
		if err := tx.Where("channel_id = ?", id).Delete(&relay.ChannelGroupMeta{}).Error; err != nil && !isMissingSchemaErr(err) {
			return err
		}
		if err := tx.Where("channel_id = ?", id).Delete(&relay.ChannelModelMeta{}).Error; err != nil && !isMissingSchemaErr(err) {
			return err
		}
		if err := tx.Where("channel_id = ?", id).Delete(&ChannelSubTargetRow{}).Error; err != nil && !isMissingSchemaErr(err) {
			return err
		}
		if err := tx.Where("owner_org_id = 0").Delete(&relay.Channel{}, id).Error; err != nil {
			return err
		}
		return updateSettingJSON(tx, v1SettingChannelMeta, map[uint64]v1ChannelMeta{}, func(m *map[uint64]v1ChannelMeta) error {
			delete(*m, id)
			return nil
		})
	}); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, http.StatusNotFound, "channel not found")
			return
		}
		if errors.Is(err, relay.ErrCredentialReferenced) {
			fail(c, http.StatusConflict, "detach references to the managed configuration first")
			return
		}
		s.Log().Error("delete channel", "channel", id, "err", err)
		fail(c, http.StatusInternalServerError, "delete channel failed")
		return
	}
	s.invalidateSettingsCache()
	s.invalidateCache(relay.KindChannel, "")
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

func mapTkeProviderToRelay(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", "兼容", "custom", "high_availability_group":
		return "openai"
	case "官方":
		return "openai"
	case "火山引擎":
		return "doubao"
	case "阿里云":
		return "dashscope"
	default:
		return strings.ToLower(strings.TrimSpace(p))
	}
}

type channelConfigRow struct {
	ID                          uint64     `gorm:"primaryKey;autoIncrement"`
	Name                        string     `gorm:"column:name"`
	ProviderType                string     `gorm:"column:provider_type"`
	BaseURL                     string     `gorm:"column:base_url"`
	APIKeyEnc                   string     `gorm:"column:api_key_enc"`
	APIKeyMask                  string     `gorm:"column:api_key_mask"`
	Remark                      string     `gorm:"column:remark"`
	YID                         string     `gorm:"column:yid"`
	CategoryID                  *uint64    `gorm:"column:category_id"`
	CategoryIDsJSON             string     `gorm:"column:category_ids_json"`
	Status                      int8       `gorm:"column:status"`
	SortOrder                   int        `gorm:"column:sort_order"`
	Priority                    int        `gorm:"column:priority"`
	Weight                      int        `gorm:"column:weight"`
	Rate                        float64    `gorm:"column:rate"`
	UpstreamSystem              string     `gorm:"column:upstream_system"`
	UpstreamGroup               string     `gorm:"column:upstream_group"`
	UpstreamSyncIntervalMinutes int        `gorm:"column:upstream_sync_interval_minutes"`
	UpstreamSyncRateAdd         float64    `gorm:"column:upstream_sync_rate_add"`
	UpstreamCurrency            string     `gorm:"column:upstream_currency"`
	SiteCurrency                string     `gorm:"column:site_currency"`
	CurrencyRate                float64    `gorm:"column:currency_rate"`
	UpstreamCurrencyRate        float64    `gorm:"column:upstream_currency_rate"`
	UpstreamUserID              string     `gorm:"column:upstream_user_id"`
	UpstreamAccessTokenEnc      string     `gorm:"column:upstream_access_token_enc"`
	UpstreamSyncedAt            *time.Time `gorm:"column:upstream_synced_at"`
	VolcAK                      string     `gorm:"column:volc_ak"`
	VolcSKEnc                   string     `gorm:"column:volc_sk_enc"`
	UpstreamBalance             *float64   `gorm:"column:upstream_balance"`
	UpstreamBalanceUpdatedAt    *time.Time `gorm:"column:upstream_balance_updated_at"`
	QuotaLimit                  float64    `gorm:"column:quota_limit"`
	DailyQuotaLimit             float64    `gorm:"column:daily_quota_limit"`
	WeeklyQuotaLimit            float64    `gorm:"column:weekly_quota_limit"`
	MonthlyQuotaLimit           float64    `gorm:"column:monthly_quota_limit"`
	DailyResetHour              int        `gorm:"column:daily_reset_hour"`
	DailyResetMinute            int        `gorm:"column:daily_reset_minute"`
	DailyResetCooldownMinutes   int        `gorm:"column:daily_reset_cooldown_minutes"`
	CreatedAt                   time.Time  `gorm:"column:created_at"`
	UpdatedAt                   time.Time  `gorm:"column:updated_at"`
}

func (channelConfigRow) TableName() string { return "channel_configs" }

func (r channelConfigRow) toV1() v1ChannelConfig {
	var catIDs []uint64
	if strings.TrimSpace(r.CategoryIDsJSON) != "" {
		_ = json.Unmarshal([]byte(r.CategoryIDsJSON), &catIDs)
	}
	if catIDs == nil {
		catIDs = []uint64{}
	}
	hasAPIKey := strings.TrimSpace(r.APIKeyEnc) != ""
	mask := ""
	if hasAPIKey {
		mask = cmp.Or(r.APIKeyMask, "••••••••")
	}
	hasAccessTok := strings.TrimSpace(r.UpstreamAccessTokenEnc) != ""
	accessTokMask := ""
	if hasAccessTok {
		accessTokMask = "••••••••"
	}
	hasVolc := strings.TrimSpace(r.VolcAK) != "" && strings.TrimSpace(r.VolcSKEnc) != ""
	volcSKMask := ""
	if strings.TrimSpace(r.VolcSKEnc) != "" {
		volcSKMask = "••••••••"
	}
	var syncedAtStr *string
	if r.UpstreamSyncedAt != nil {
		s := r.UpstreamSyncedAt.UTC().Format(time.RFC3339)
		syncedAtStr = &s
	}
	var balUpdatedStr *string
	if r.UpstreamBalanceUpdatedAt != nil {
		s := r.UpstreamBalanceUpdatedAt.UTC().Format(time.RFC3339)
		balUpdatedStr = &s
	}
	upCurrRate := r.UpstreamCurrencyRate
	if upCurrRate <= 0 {
		upCurrRate = r.CurrencyRate
	}
	if upCurrRate <= 0 {
		upCurrRate = defaultUpstreamCurrencyRate
	}
	w := r.Weight
	if w <= 0 {
		w = 1
	}
	return v1ChannelConfig{
		ID:                          r.ID,
		Name:                        r.Name,
		ProviderType:                r.ProviderType,
		BaseURL:                     r.BaseURL,
		APIKeyEnc:                   r.APIKeyEnc,
		APIKeyMask:                  mask,
		HasAPIKey:                   hasAPIKey,
		Remark:                      r.Remark,
		YID:                         cmp.Or(r.YID, "Y"+strconv.FormatUint(1000+r.ID, 10)),
		CategoryID:                  r.CategoryID,
		CategoryIDs:                 catIDs,
		Status:                      r.Status,
		SortOrder:                   r.SortOrder,
		Priority:                    r.Priority,
		Weight:                      w,
		Rate:                        r.Rate,
		UpstreamSystem:              r.UpstreamSystem,
		UpstreamGroup:               r.UpstreamGroup,
		UpstreamSyncIntervalMinutes: r.UpstreamSyncIntervalMinutes,
		UpstreamSyncRateAdd:         r.UpstreamSyncRateAdd,
		UpstreamCurrency:            r.UpstreamCurrency,
		SiteCurrency:                cmp.Or(r.SiteCurrency, "USD"),
		CurrencyRate:                upCurrRate,
		UpstreamCurrencyRate:        upCurrRate,
		UpstreamUserID:              r.UpstreamUserID,
		UpstreamAccessToken:         accessTokMask,
		HasUpstreamAccessToken:      hasAccessTok,
		UpstreamSyncedAt:            syncedAtStr,
		VolcAK:                      r.VolcAK,
		VolcSK:                      volcSKMask,
		HasVolcCredentials:          hasVolc,
		UpstreamBalance:             r.UpstreamBalance,
		UpstreamBalanceUpdatedAt:    balUpdatedStr,
		BoundChannels:               []v1BoundChannelSummary{},
		QuotaLimit:                  r.QuotaLimit,
		DailyQuotaLimit:             r.DailyQuotaLimit,
		WeeklyQuotaLimit:            r.WeeklyQuotaLimit,
		MonthlyQuotaLimit:           r.MonthlyQuotaLimit,
		DailyResetHour:              r.DailyResetHour,
		DailyResetMinute:            r.DailyResetMinute,
		DailyResetCooldownMinutes:   r.DailyResetCooldownMinutes,
		CreatedAt:                   r.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:                   r.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func (s *Server) loadV1ChannelConfigs() []v1ChannelConfig {
	var rows []channelConfigRow
	if err := s.db.Order("sort_order ASC, id DESC").Find(&rows).Error; err != nil {
		return []v1ChannelConfig{}
	}
	out := make([]v1ChannelConfig, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.toV1())
	}
	return out
}

func (s *Server) findV1ChannelConfig(id uint64) (v1ChannelConfig, bool) {
	if id == 0 {
		return v1ChannelConfig{}, false
	}
	var row channelConfigRow
	if err := s.db.First(&row, id).Error; err != nil {
		return v1ChannelConfig{}, false
	}
	return row.toV1(), true
}

func (s *Server) v1ListChannelConfigs(c *gin.Context) {
	list := s.loadV1ChannelConfigs()
	boundMap := s.collectBoundChannelsByConfigID(c.Request.Context())
	for i := range list {
		list[i].APIKeyEnc = ""
		if b := boundMap[list[i].ID]; len(b) > 0 {
			list[i].BoundChannels = b
			list[i].BoundChannelCount = len(b)
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": list})
}

func (s *Server) v1CreateChannelConfig(c *gin.Context) {
	var req struct {
		Name                        string   `json:"name" binding:"required"`
		ProviderType                string   `json:"provider_type"`
		BaseURL                     string   `json:"base_url"`
		APIKey                      string   `json:"api_key"`
		Remark                      string   `json:"remark"`
		YID                         string   `json:"yid"`
		CategoryID                  *uint64  `json:"category_id"`
		CategoryIDs                 []uint64 `json:"category_ids"`
		Status                      *int8    `json:"status"`
		SortOrder                   int      `json:"sort_order"`
		Priority                    int      `json:"priority"`
		Weight                      int      `json:"weight"`
		Rate                        float64  `json:"rate"`
		UpstreamSystem              string   `json:"upstream_system"`
		UpstreamGroup               string   `json:"upstream_group"`
		UpstreamSyncIntervalMinutes int      `json:"upstream_sync_interval_minutes"`
		UpstreamSyncRateAdd         float64  `json:"upstream_sync_rate_add"`
		UpstreamCurrency            string   `json:"upstream_currency"`
		SiteCurrency                string   `json:"site_currency"`
		CurrencyRate                float64  `json:"currency_rate"`
		UpstreamCurrencyRate        float64  `json:"upstream_currency_rate"`
		UpstreamUserID              string   `json:"upstream_user_id"`
		UpstreamAccessToken         string   `json:"upstream_access_token"`
		VolcAK                      string   `json:"volc_ak"`
		VolcSK                      string   `json:"volc_sk"`
		QuotaLimit                  float64  `json:"quota_limit"`
		DailyQuotaLimit             float64  `json:"daily_quota_limit"`
		WeeklyQuotaLimit            float64  `json:"weekly_quota_limit"`
		MonthlyQuotaLimit           float64  `json:"monthly_quota_limit"`
		DailyResetHour              int      `json:"daily_reset_hour"`
		DailyResetMinute            int      `json:"daily_reset_minute"`
		DailyResetCooldownMinutes   int      `json:"daily_reset_cooldown_minutes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "name is required")
		return
	}
	encryptSecret := func(raw string) string {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || isMaskedSecret(trimmed) {
			return ""
		}
		if s.keyring != nil {
			if ciph, err := s.keyring.Encrypt(trimmed); err == nil {
				return ciph
			}
		}
		return trimmed
	}
	key, ok := s.channelKeyEdit(c, &req.APIKey)
	if !ok {
		return
	}
	var enc string
	if key != nil {
		enc = key.CredentialEnc
	}
	accessTokEnc := encryptSecret(req.UpstreamAccessToken)
	volcSKEnc := encryptSecret(req.VolcSK)

	catIDsJSON := "[]"
	if len(req.CategoryIDs) > 0 {
		if b, err := json.Marshal(req.CategoryIDs); err == nil {
			catIDsJSON = string(b)
		}
	}
	now := s.now().UTC()
	status := int8(1)
	if req.Status != nil {
		status = *req.Status
	}
	rate := req.Rate
	if rate <= 0 {
		rate = 1
	}
	weight := req.Weight
	if weight <= 0 {
		weight = 1
	}
	upCurrRate := req.UpstreamCurrencyRate
	if upCurrRate <= 0 {
		upCurrRate = req.CurrencyRate
	}
	if upCurrRate <= 0 {
		upCurrRate = defaultUpstreamCurrencyRate
	}
	row := channelConfigRow{
		Name:                        strings.TrimSpace(req.Name),
		ProviderType:                cmp.Or(strings.TrimSpace(req.ProviderType), "兼容"),
		BaseURL:                     strings.TrimSpace(req.BaseURL),
		APIKeyEnc:                   enc,
		APIKeyMask:                  "••••••••",
		Remark:                      req.Remark,
		YID:                         strings.TrimSpace(req.YID),
		CategoryID:                  req.CategoryID,
		CategoryIDsJSON:             catIDsJSON,
		Status:                      status,
		SortOrder:                   req.SortOrder,
		Priority:                    req.Priority,
		Weight:                      weight,
		Rate:                        rate,
		UpstreamSystem:              strings.TrimSpace(req.UpstreamSystem),
		UpstreamGroup:               strings.TrimSpace(req.UpstreamGroup),
		UpstreamSyncIntervalMinutes: max(0, req.UpstreamSyncIntervalMinutes),
		UpstreamSyncRateAdd:         max(0, req.UpstreamSyncRateAdd),
		UpstreamCurrency:            strings.TrimSpace(req.UpstreamCurrency),
		SiteCurrency:                cmp.Or(strings.TrimSpace(req.SiteCurrency), "USD"),
		CurrencyRate:                upCurrRate,
		UpstreamCurrencyRate:        upCurrRate,
		UpstreamUserID:              strings.TrimSpace(req.UpstreamUserID),
		UpstreamAccessTokenEnc:      accessTokEnc,
		VolcAK:                      strings.TrimSpace(req.VolcAK),
		VolcSKEnc:                   volcSKEnc,
		QuotaLimit:                  cmp.Or(req.QuotaLimit, -1),
		DailyQuotaLimit:             cmp.Or(req.DailyQuotaLimit, -1),
		WeeklyQuotaLimit:            cmp.Or(req.WeeklyQuotaLimit, -1),
		MonthlyQuotaLimit:           cmp.Or(req.MonthlyQuotaLimit, -1),
		DailyResetHour:              req.DailyResetHour,
		DailyResetMinute:            req.DailyResetMinute,
		DailyResetCooldownMinutes:   req.DailyResetCooldownMinutes,
		CreatedAt:                   now,
		UpdatedAt:                   now,
	}
	ctx := c.Request.Context()
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		fail(c, http.StatusInternalServerError, "save channel config failed")
		return
	}
	if row.YID == "" {
		yid, yerr := idgen.AllocateChannelConfigYID(s.db.WithContext(ctx))
		if yerr != nil || yid == "" {
			yid = "Y" + strconv.FormatUint(1000+row.ID, 10)
		}
		row.YID = yid
		_ = s.db.WithContext(ctx).Model(&row).Update("yid", row.YID).Error
	}
	if strings.EqualFold(row.UpstreamSystem, "newapi") && row.UpstreamGroup != "" {
		if syncedRow, _, err := s.syncSingleChannelConfigRate(ctx, row.ID, "save"); err == nil && syncedRow != nil {
			row = *syncedRow
		}
	}
	item := row.toV1()
	item.APIKeyEnc = ""
	c.JSON(http.StatusCreated, gin.H{"data": item})
}

func (s *Server) v1UpdateChannelConfig(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	var req map[string]any
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx := c.Request.Context()
	var row channelConfigRow
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, http.StatusNotFound, "channel config not found")
			return
		}
		fail(c, http.StatusInternalServerError, "load channel config failed")
		return
	}
	updates := map[string]any{"updated_at": s.now().UTC()}
	if v, ok := req["name"].(string); ok && strings.TrimSpace(v) != "" {
		updates["name"] = strings.TrimSpace(v)
	}
	if v, ok := req["provider_type"].(string); ok {
		updates["provider_type"] = strings.TrimSpace(v)
	}
	if v, ok := req["base_url"].(string); ok {
		updates["base_url"] = strings.TrimSpace(v)
	}
	if v, ok := req["api_key"].(string); ok {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			updates["api_key_enc"] = ""
		} else if key, ok := s.channelKeyEdit(c, &trimmed); !ok {
			return
		} else if key != nil {
			updates["api_key_enc"] = key.CredentialEnc
		}
	}
	if v, ok := req["remark"].(string); ok {
		updates["remark"] = v
	}
	if v, ok := req["rate"]; ok {
		if f, ok := parseFlexibleNumber(v); ok && f > 0 {
			updates["rate"] = f
		}
	}
	if v, ok := req["status"]; ok {
		if f, ok := parseFlexibleNumber(v); ok {
			updates["status"] = int8(f)
		}
	}
	if v, ok := req["sort_order"]; ok {
		if f, ok := parseFlexibleNumber(v); ok {
			updates["sort_order"] = int(f)
		}
	}
	if v, ok := req["priority"]; ok {
		if f, ok := parseFlexibleNumber(v); ok {
			updates["priority"] = int(f)
		}
	}
	if v, ok := req["weight"]; ok {
		if f, ok := parseFlexibleNumber(v); ok && f > 0 {
			updates["weight"] = int(f)
		}
	}
	if rawCat, exists := req["category_id"]; exists {
		if rawCat == nil {
			updates["category_id"] = nil
		} else if f, ok := parseFlexibleNumber(rawCat); ok && f > 0 {
			catVal := uint64(f)
			updates["category_id"] = &catVal
		}
	}
	if rawCats, exists := req["category_ids"]; exists {
		if b, err := json.Marshal(rawCats); err == nil {
			updates["category_ids_json"] = string(b)
		}
	}
	if v, ok := req["upstream_system"].(string); ok {
		updates["upstream_system"] = strings.TrimSpace(v)
	}
	if v, ok := req["upstream_group"].(string); ok {
		updates["upstream_group"] = strings.TrimSpace(v)
	}
	if v, ok := req["upstream_sync_interval_minutes"]; ok {
		if f, ok := parseFlexibleNumber(v); ok {
			updates["upstream_sync_interval_minutes"] = max(0, int(f))
		}
	}
	if v, ok := req["upstream_sync_rate_add"]; ok {
		if f, ok := parseFlexibleNumber(v); ok {
			updates["upstream_sync_rate_add"] = max(0, f)
		}
	}
	if v, ok := req["upstream_currency"].(string); ok {
		updates["upstream_currency"] = strings.TrimSpace(v)
	}
	if v, ok := req["site_currency"].(string); ok {
		updates["site_currency"] = strings.TrimSpace(v)
	}
	if v, ok := req["currency_rate"]; ok {
		if f, ok := parseFlexibleNumber(v); ok && f > 0 {
			updates["currency_rate"] = f
		}
	}
	if v, ok := req["upstream_currency_rate"]; ok {
		if f, ok := parseFlexibleNumber(v); ok && f > 0 {
			updates["upstream_currency_rate"] = f
			updates["currency_rate"] = f
		}
	}
	if v, ok := req["upstream_user_id"].(string); ok {
		updates["upstream_user_id"] = strings.TrimSpace(v)
	}
	if v, ok := req["upstream_access_token"].(string); ok {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			updates["upstream_access_token_enc"] = ""
		} else if !isMaskedSecret(trimmed) && s.keyring != nil {
			if ciph, err := s.keyring.Encrypt(trimmed); err == nil {
				updates["upstream_access_token_enc"] = ciph
			}
		}
	}
	if v, ok := req["volc_ak"].(string); ok {
		updates["volc_ak"] = strings.TrimSpace(v)
	}
	if v, ok := req["volc_sk"].(string); ok {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			updates["volc_sk_enc"] = ""
		} else if !isMaskedSecret(trimmed) && s.keyring != nil {
			if ciph, err := s.keyring.Encrypt(trimmed); err == nil {
				updates["volc_sk_enc"] = ciph
			}
		}
	}
	if err := s.updateChannelConfig(s.db.WithContext(ctx), id, updates); err != nil {
		if errors.Is(err, relay.ErrCredentialUnavailable) {
			fail(c, http.StatusConflict, "use credential rotation")
			return
		}
		if errors.Is(err, errChannelKeyScope) {
			fail(c, http.StatusConflict, err.Error())
			return
		}
		fail(c, http.StatusInternalServerError, "update channel config failed")
		return
	}
	_ = s.db.WithContext(ctx).First(&row, id).Error
	if strings.EqualFold(row.UpstreamSystem, "newapi") && row.UpstreamGroup != "" {
		if syncedRow, _, err := s.syncSingleChannelConfigRate(ctx, row.ID, "save"); err == nil && syncedRow != nil {
			row = *syncedRow
		}
	}
	s.invalidateCache(relay.KindChannel, "")
	out := row.toV1()
	out.APIKeyEnc = ""
	c.JSON(http.StatusOK, gin.H{"data": out})
}

// updateChannelConfig updates only explicitly supplied fields. The normalized
// preset_id is authoritative after the offline backfill. Read-only metadata
// and historical JSON cannot resurrect a removed relationship.
func (s *Server) updateChannelConfig(db *gorm.DB, id uint64, up map[string]any) error {
	return db.Transaction(func(tx *gorm.DB) error {
		mgr := relay.NewCredentialManager(tx, nil)
		if _, changed := up["api_key_enc"]; changed {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Take(&channelConfigRow{}, id).Error; err != nil {
				return err
			}
			if !mgr.AllowsUnmanagedAccess(tx.Statement.Context, 0, id) {
				return relay.ErrCredentialUnavailable
			}
		}
		res := tx.Model(&channelConfigRow{}).Where("id=?", id).Updates(up)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		fields := map[string]any{}
		if base, ok := up["base_url"]; ok {
			fields["base_url"] = base
		}
		if enc, ok := up["api_key_enc"]; ok {
			fields["credential_enc"] = enc
		}
		if provider, ok := up["provider_type"].(string); ok && provider != "" {
			fields["provider"] = mapTkeProviderToRelay(provider)
			fields["raw_provider_type"] = provider
		}
		if rate, ok := up["rate"].(float64); ok && rate > 0 {
			fields["upstream_cost_ratio"] = decimal.NewFromFloat(rate)
		}
		if len(fields) == 0 {
			return nil
		}
		parents := tx.Model(&relay.Channel{}).Where("owner_org_id=0 AND preset_id=? AND (raw_provider_type IS NULL OR raw_provider_type<>?)", id, "high_availability_group")
		if enc, changed := fields["credential_enc"].(string); changed {
			var ids []uint64
			if err := parents.Session(&gorm.Session{}).Clauses(clause.Locking{Strength: "UPDATE"}).Order("id").Pluck("id", &ids).Error; err != nil {
				return err
			}
			for _, cid := range ids {
				if !mgr.AllowsUnmanagedAccess(tx.Statement.Context, cid, id) {
					return relay.ErrCredentialUnavailable
				}
				if err := s.syncPresetKeySlot(tx, cid, enc); err != nil {
					return err
				}
			}
			parents = parents.Where("id IN ?", ids)
		}
		return parents.Updates(fields).Error
	})
}

func (s *Server) v1DeleteChannelConfig(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := relay.EraseCredentialLeases(tx, relay.CredentialTarget{ConfigID: id}); err != nil {
			return err
		}
		res := tx.Delete(&channelConfigRow{}, id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "channel config not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "delete channel config failed")
		return
	}
	_ = s.db.WithContext(ctx).Where("config_id = ?", id).Delete(&channelConfigSyncLogRow{}).Error
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

func (s *Server) v1CopyChannelConfig(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	_ = c.ShouldBindJSON(&req)
	ctx := c.Request.Context()
	var src channelConfigRow
	if err := s.db.WithContext(ctx).First(&src, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, http.StatusNotFound, "channel config not found")
			return
		}
		fail(c, http.StatusInternalServerError, "load channel config failed")
		return
	}
	now := s.now().UTC()
	copyRow := src
	copyRow.ID = 0
	copyRow.Name = cmp.Or(strings.TrimSpace(req.Name), src.Name+" (副本)")
	copyRow.YID = ""
	copyRow.CreatedAt = now
	copyRow.UpdatedAt = now
	if err := s.db.WithContext(ctx).Create(&copyRow).Error; err != nil {
		fail(c, http.StatusInternalServerError, "copy channel config failed")
		return
	}
	yid, yerr := idgen.AllocateChannelConfigYID(s.db.WithContext(ctx))
	if yerr != nil || yid == "" {
		yid = "Y" + strconv.FormatUint(1000+copyRow.ID, 10)
	}
	copyRow.YID = yid
	_ = s.db.WithContext(ctx).Model(&copyRow).Update("yid", copyRow.YID).Error
	out := copyRow.toV1()
	out.APIKeyEnc = ""
	c.JSON(http.StatusCreated, gin.H{"data": out})
}

func defaultChannelConfigProviders() []forward.ChannelCategory {
	names := [...]string{"兼容", "官方", "火山引擎", "阿里云", "newapi"}
	list := make([]forward.ChannelCategory, len(names))
	for i, name := range names {
		list[i] = forward.ChannelCategory{ID: uint64(i + 1), Name: name, SortOrder: i + 1, IsActive: 1}
	}
	return list
}

func (s *Server) v1ChannelConfigProviders(c *gin.Context) {
	var providers []forward.ChannelCategory
	if raw := strings.TrimSpace(s.getSetting(v1SettingChannelProviders)); raw != "" {
		if err := json.Unmarshal([]byte(raw), &providers); err != nil {
			fail(c, http.StatusInternalServerError, "read channel providers failed")
			return
		}
	}
	if providers == nil {
		providers = defaultChannelConfigProviders()
	}
	slices.SortFunc(providers, func(a, b forward.ChannelCategory) int {
		return cmp.Or(cmp.Compare(a.SortOrder, b.SortOrder), cmp.Compare(a.ID, b.ID))
	})
	c.JSON(http.StatusOK, providers)
}

func (s *Server) v1SaveChannelConfigProvider(c *gin.Context) {
	create := c.Request.Method == http.MethodPost
	remove := c.Request.Method == http.MethodDelete
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if !create && (err != nil || id == 0) {
		fail(c, http.StatusBadRequest, "invalid provider id")
		return
	}
	var req struct {
		Name      string `json:"name" binding:"required"`
		SortOrder int    `json:"sort_order"`
		IsActive  int8   `json:"is_active" binding:"oneof=0 1"`
	}
	if !remove {
		if c.ShouldBindJSON(&req) != nil || strings.TrimSpace(req.Name) == "" || len([]rune(strings.TrimSpace(req.Name))) > 64 {
			fail(c, http.StatusBadRequest, "invalid provider name or status")
			return
		}
	}
	item := forward.ChannelCategory{Name: strings.TrimSpace(req.Name), SortOrder: req.SortOrder, IsActive: req.IsActive}
	duplicate := errors.New("provider name already exists")
	inUse := errors.New("provider is in use")
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		return updateSettingJSON(tx, v1SettingChannelProviders, []forward.ChannelCategory(nil), func(list *[]forward.ChannelCategory) error {
			// Only a missing setting inherits the presets. An explicitly saved [] stays empty.
			if *list == nil {
				*list = defaultChannelConfigProviders()
			}
			index := -1
			var maxID uint64
			for i, existing := range *list {
				if !create && existing.ID == id {
					index = i
				} else if !remove && strings.EqualFold(existing.Name, item.Name) {
					return duplicate
				}
				maxID = max(maxID, existing.ID)
			}
			now := s.now()
			if create {
				item.ID = maxID + 1
				item.CreatedAt = now
				item.UpdatedAt = now
				*list = append(*list, item)
				return nil
			}
			if index < 0 {
				return gorm.ErrRecordNotFound
			}
			current := (*list)[index]
			// channel_configs references the provider by name, not its display order or ID.
			if remove || current.Name != item.Name {
				var count int64
				if err := tx.Table("channel_configs").Where("provider_type = ?", current.Name).Count(&count).Error; err != nil {
					return err
				}
				if count != 0 {
					return inUse
				}
			}
			if remove {
				item = current
				*list = slices.Delete(*list, index, index+1)
				return nil
			}
			item.ID = id
			item.CreatedAt = current.CreatedAt
			item.UpdatedAt = now
			(*list)[index] = item
			return nil
		})
	})
	if err != nil {
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			fail(c, http.StatusNotFound, "provider not found")
		case errors.Is(err, duplicate), errors.Is(err, inUse):
			fail(c, http.StatusConflict, err.Error())
		default:
			s.Log().Error("save channel provider", "err", err)
			fail(c, http.StatusInternalServerError, "save channel provider failed")
		}
		return
	}
	s.invalidateSettingsCache()
	s.writeAudit(c, "v1_channel_provider_"+strings.ToLower(c.Request.Method), strconv.FormatUint(item.ID, 10), item.Name)
	if create {
		c.JSON(http.StatusCreated, item)
		return
	}
	c.JSON(http.StatusOK, item)
}

func (s *Server) v1ListUpstreams(c *gin.Context) {
	var rows []relay.Channel
	_ = s.readOnly().WithContext(c.Request.Context()).Where("owner_org_id = 0").Order("id DESC").Find(&rows).Error
	out := make([]gin.H, 0, len(rows))
	for _, ch := range rows {
		out = append(out, gin.H{"id": ch.ID, "name": ch.Name, "type": ch.Provider, "base_url": ch.BaseURL, "status": ch.Status})
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) normalizeChannelInputGroups(ctx context.Context, raw []string) []string {
	cleaned := normalizeGroupList(raw)
	if len(cleaned) == 0 {
		return cleaned
	}
	needNumeric := false
	for _, g := range cleaned {
		if _, err := strconv.Atoi(g); err == nil {
			needNumeric = true
			break
		}
	}
	if !needNumeric {
		return cleaned
	}
	groups, err := s.listServiceGroupsWithFallback(ctx)
	if err != nil || len(groups) == 0 {
		return cleaned
	}
	slices.SortFunc(groups, func(a, b ServiceGroup) int {
		return cmp.Compare(a.Name, b.Name)
	})
	knownNames := make(map[string]bool, len(groups))
	for _, g := range groups {
		knownNames[g.Name] = true
	}
	out := make([]string, 0, len(cleaned))
	for _, g := range cleaned {
		if knownNames[g] {
			out = append(out, g)
			continue
		}
		if idx, err := strconv.Atoi(g); err == nil && idx >= 1 && idx <= len(groups) {
			out = append(out, groups[idx-1].Name)
			continue
		}
		out = append(out, g)
	}
	return normalizeGroupList(out)
}

func (s *Server) v1ListUserLevels(c *gin.Context) {
	ctx := c.Request.Context()
	groups, err := s.listServiceGroupsWithFallback(ctx)
	if err != nil {
		var rows []GroupRatio
		_ = s.readOnly().WithContext(ctx).Order("name ASC").Find(&rows).Error
		for _, r := range rows {
			groups = append(groups, ServiceGroup{Name: r.Name, Ratio: r.Ratio, DisplayName: r.Name, IsPublic: 1, Status: 1})
		}
	}
	slices.SortFunc(groups, func(a, b ServiceGroup) int {
		return cmp.Compare(a.Name, b.Name)
	})
	out := make([]gin.H, 0, len(groups))
	for i, g := range groups {
		disc, _ := g.Ratio.Float64()
		out = append(out, gin.H{
			"id":                     i + 1,
			"name":                   cmp.Or(strings.TrimSpace(g.DisplayName), g.Name),
			"group_key":              g.Name,
			"description":            g.Description,
			"is_public":              g.IsPublic,
			"status":                 g.Status,
			"discount":               disc,
			"is_default":             map[bool]int{true: 1, false: 0}[g.Name == "default"],
			"allow_view_log_details": 1,
		})
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (s *Server) v1UpdateUserLevel(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Server) loadV1ChannelMetaMap() map[uint64]v1ChannelMeta {
	raw := s.getSetting(v1SettingChannelMeta)
	if strings.TrimSpace(raw) == "" {
		return map[uint64]v1ChannelMeta{}
	}
	out := map[uint64]v1ChannelMeta{}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		return map[uint64]v1ChannelMeta{}
	}
	return out
}

func updateV1ChannelMeta(tx *gorm.DB, id uint64, update func(*v1ChannelMeta)) error {
	return updateSettingJSON(tx, v1SettingChannelMeta, map[uint64]v1ChannelMeta{}, func(m *map[uint64]v1ChannelMeta) error {
		if *m == nil {
			*m = make(map[uint64]v1ChannelMeta)
		}
		meta := (*m)[id]
		update(&meta)
		(*m)[id] = meta
		return nil
	})
}

func (s *Server) upsertRawSetting(name, val string) error {
	err := s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&Setting{Name: name, Value: val}).Error
	if err == nil {
		s.invalidateSettingsCache()
	}
	return err
}

func (s *Server) v1SimulateChannelBilling(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)

	var ch relay.Channel
	if err := rdb.First(&ch, id).Error; err != nil {
		fail(c, http.StatusNotFound, "channel not found")
		return
	}

	var req struct {
		Model              string   `json:"model"`
		SubChannelID       *uint64  `json:"sub_channel_id"`
		UserLevelID        *uint64  `json:"user_level_id"`
		UserID             string   `json:"user_id"`
		CustomDiscount     *float64 `json:"custom_discount"`
		CustomUpstreamRate *float64 `json:"custom_upstream_rate"`
		SimulatedTime      string   `json:"simulated_time"`
		MockUserBalance    *float64 `json:"mock_user_balance"`
		Usage              struct {
			PromptTokens      int64 `json:"prompt_tokens"`
			CompletionTokens  int64 `json:"completion_tokens"`
			CachedTokens      int64 `json:"cached_tokens"`
			CacheWriteTokens  int64 `json:"cache_write_tokens"`
			AudioTokens       int64 `json:"audio_tokens"`
			AudioCachedTokens int64 `json:"audio_cached_tokens"`
			ImageTokens       int64 `json:"image_tokens"`
			OutputImageTokens int64 `json:"output_image_tokens"`
		} `json:"usage"`
		Features struct {
			WebSearch       int64    `json:"web_search"`
			Resolution      string   `json:"resolution"`
			DurationSeconds *float64 `json:"duration_seconds"`
			ImageCount      *int64   `json:"image_count"`
			Size            string   `json:"size"`
			Quality         string   `json:"quality"`
			HasVideo        *bool    `json:"has_video"`
			TextCharacters  *int64   `json:"text_characters"`
		} `json:"features"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid simulate request")
		return
	}

	reqModel := strings.TrimSpace(req.Model)
	if reqModel != "" {
		if resolved, _ := s.resolveCanonicalChannelModels(ctx, []string{reqModel}); len(resolved) > 0 {
			reqModel = resolved[0]
		}
	}
	if reqModel == "" {
		for item := range strings.SplitSeq(ch.Models, ",") {
			if m := strings.TrimSpace(item); m != "" {
				reqModel = m
				break
			}
		}
	}
	if reqModel == "" {
		fail(c, http.StatusBadRequest, "model is required for billing simulation")
		return
	}

	metaMap := s.loadV1ChannelMetaMap()
	meta := metaMap[ch.ID]
	primary, subs, targetErr := s.v1ProbeTargets(rdb, &ch, meta, req.SubChannelID)
	if targetErr != nil {
		fail(c, http.StatusBadRequest, "channel upstream unavailable")
		return
	}

	subOptions := make([]gin.H, 0, len(subs))
	for _, sub := range subs {
		r := sub.Rate
		if r <= 0 {
			r = 1
		}
		subOptions = append(subOptions, gin.H{
			"id":            sub.ID,
			"name":          sub.Name,
			"rate":          r,
			"status":        sub.Status,
			"provider_type": sub.ProviderType,
		})
	}

	upstreamName := "自定义上游"
	upstreamRateDec := ch.UpstreamCostRatio
	if !upstreamRateDec.IsPositive() {
		upstreamRateDec = decimal.NewFromInt(1)
	}
	if primary != nil {
		if len(subs) > 0 {
			upstreamName = "HA子渠道: " + primary.Name
		} else {
			upstreamName = "上游预设: " + primary.Name
		}
		if primary.Rate > 0 {
			upstreamRateDec = decimal.NewFromFloat(primary.Rate)
		}
	}
	if req.CustomUpstreamRate != nil && *req.CustomUpstreamRate >= 0 {
		upstreamName += " (手动指定倍率)"
		upstreamRateDec = decimal.NewFromFloat(*req.CustomUpstreamRate)
	}

	var binding pricing.ModelRuleBinding
	hasBinding := rdb.Where("model = ?", reqModel).First(&binding).Error == nil
	resolvedModel := ch.UpstreamModel(reqModel)
	mappingHit := resolvedModel != reqModel
	mappingSource := "无映射(直通模型名)"
	if mappingHit {
		if len(subs) > 0 {
			mappingSource = "高可用子渠道模型映射(精确匹配)"
		} else {
			mappingSource = "渠道模型映射(精确匹配)"
		}
	}

	if !hasBinding && resolvedModel != reqModel {
		hasBinding = rdb.Where("model = ?", resolvedModel).First(&binding).Error == nil
	}

	var rule *pricing.BillingRule
	var cmOverride relay.ChannelModelMeta
	if err := rdb.Table("channel_models").Select("billing_rule_id").
		Where("channel_id = ? AND model = ? AND enabled = 1 AND billing_rule_id > 0", ch.ID, reqModel).
		First(&cmOverride).Error; err == nil && cmOverride.BillingRuleID > 0 {
		var r pricing.BillingRule
		if rdb.Where("id = ?", cmOverride.BillingRuleID).First(&r).Error == nil {
			rule = &r
		}
	}
	if rule == nil && hasBinding && binding.BillingRuleID > 0 {
		var r pricing.BillingRule
		if rdb.Where("id = ?", binding.BillingRuleID).First(&r).Error == nil {
			rule = &r
		}
	}

	levelDisc := decimal.NewFromInt(1)
	identityDesc := "默认标准用户 (1.0x)"
	var resolvedBalanceDec *decimal.Decimal
	if rawUID := strings.TrimSpace(req.UserID); rawUID != "" {
		var u identity.User
		var uErr error
		if numUID, perr := strconv.ParseUint(rawUID, 10, 64); perr == nil && numUID > 0 {
			uErr = rdb.Where("id = ?", numUID).First(&u).Error
		} else {
			low := strings.ToLower(rawUID)
			uErr = rdb.Where("email_canonical = ? OR LOWER(display_name) = ?", low, low).First(&u).Error
		}
		if uErr == nil && u.ID > 0 {
			grpName := "default"
			var gr GroupRatio
			if rdb.Where("name = ?", grpName).First(&gr).Error == nil && gr.Ratio.IsPositive() {
				levelDisc = gr.Ratio
			}
			var bal decimal.Decimal
			if rdb.Model(&ledger.Account{}).Where("type = ? AND owner_id = ?", ledger.AccountUserCredit, u.ID).
				Select("COALESCE(SUM(posted_balance), 0)").Scan(&bal).Error == nil {
				resolvedBalanceDec = &bal
			}
			identityDesc = fmt.Sprintf("真实用户 %s (分组: %s, 折扣: %sx)", cmp.Or(u.DisplayName, u.Email, rawUID), grpName, levelDisc.String())
		}
	} else if req.UserLevelID != nil && *req.UserLevelID > 0 {
		groups, gerr := s.listServiceGroupsWithFallback(ctx)
		if gerr != nil {
			var ratios []GroupRatio
			_ = rdb.Order("name ASC").Find(&ratios).Error
			for _, r := range ratios {
				groups = append(groups, ServiceGroup{Name: r.Name, DisplayName: r.Name, Ratio: r.Ratio})
			}
		}
		slices.SortFunc(groups, func(a, b ServiceGroup) int { return cmp.Compare(a.Name, b.Name) })
		idx := int(*req.UserLevelID) - 1
		if idx >= 0 && idx < len(groups) && groups[idx].Ratio.IsPositive() {
			levelDisc = groups[idx].Ratio
			identityDesc = fmt.Sprintf("用户等级: %s (折扣: %sx)", cmp.Or(groups[idx].DisplayName, groups[idx].Name), levelDisc.String())
		}
	}
	if req.CustomDiscount != nil && *req.CustomDiscount >= 0 {
		levelDisc = decimal.NewFromFloat(*req.CustomDiscount)
		identityDesc += fmt.Sprintf(" [手动折率: %sx]", levelDisc.String())
	}

	modelDisc := decimal.NewFromInt(1)
	if hasBinding {
		modelDisc = binding.EffectiveDiscount()
	}
	effectiveDisc := levelDisc.Mul(modelDisc)
	floorClamped := false
	floorRate := decimal.Zero
	if hasBinding && binding.SiteDiscountEnabled == 1 && binding.SiteDiscount.IsPositive() {
		floorRate = binding.SiteDiscount
		if effectiveDisc.LessThan(floorRate) {
			effectiveDisc = floorRate
			floorClamped = true
		}
	}

	cstLoc := time.FixedZone("CST", 8*3600)
	simTime := s.now().In(cstLoc)
	if rawT := strings.TrimSpace(req.SimulatedTime); rawT != "" {
		for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "15:04:05", "15:04"} {
			if parsed, err := time.ParseInLocation(layout, rawT, cstLoc); err == nil {
				if layout == "15:04:05" || layout == "15:04" {
					simTime = time.Date(simTime.Year(), simTime.Month(), simTime.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), 0, cstLoc)
				} else {
					simTime = parsed.In(cstLoc)
				}
				break
			}
		}
	}
	timeMult := pricing.ResolveTimeMultiplierAt(rule, simTime, cstLoc)

	ut := pricing.UsageTokens{
		Prompt:            req.Usage.PromptTokens,
		Completion:        req.Usage.CompletionTokens,
		Total:             req.Usage.PromptTokens + req.Usage.CompletionTokens,
		HasTotalTokens:    true,
		Cached:            req.Usage.CachedTokens,
		CacheWrite:        req.Usage.CacheWriteTokens,
		CacheCreation:     req.Usage.CacheWriteTokens,
		AudioTokens:       req.Usage.AudioTokens,
		AudioCachedTokens: req.Usage.AudioCachedTokens,
		ImageTokens:       req.Usage.ImageTokens,
		OutputImageTokens: req.Usage.OutputImageTokens,
		WebSearch:         req.Features.WebSearch,
	}
	cascadeMul := 1.0
	cascadeNote := ""
	if s.forwardResolver != nil {
		if fwd, ferr := s.forwardResolver.ResolveForModel(ctx, s.db, reqModel, "视频", "/v1/video/generations"); ferr == nil && fwd != nil && fwd.IsCascade {
			cascadeMul = fwd.LookupResMul(req.Features.Resolution)
			ut.Completion = int64(float64(ut.Completion) * cascadeMul)
			ut.Total = ut.Prompt + ut.Completion
			cascadeNote = fmt.Sprintf("级联超分 %s 倍率 %.2fx (rule=%s)", cmp.Or(req.Features.Resolution, "720p"), cascadeMul, fwd.EID)
		}
	}
	featNoTime := pricing.ExtractedFeatures{
		HasAudio:   req.Usage.AudioTokens > 0 || req.Features.TextCharacters != nil,
		Resolution: req.Features.Resolution,
		Size:       cmp.Or(req.Features.Size, req.Features.Resolution),
		Quality:    req.Features.Quality,
		ImageCount: req.Features.ImageCount,
		WebSearch:  func() *int64 { v := req.Features.WebSearch; return &v }(),
	}
	if req.Features.HasVideo != nil && *req.Features.HasVideo {
		featNoTime.HasVideo = true
	}
	if req.Features.DurationSeconds != nil {
		d := decimal.NewFromFloat(*req.Features.DurationSeconds)
		featNoTime.DurationSeconds = &d
		featNoTime.HasVideo = true
	}
	if req.Features.TextCharacters != nil {
		featNoTime.TextCharacters = req.Features.TextCharacters
	}
	featWithTime := featNoTime
	featWithTime.TimeMultiplier = &timeMult

	baseCostDec, _ := pricing.ComputeCostRaw(rule, ut, decimal.NewFromInt(1), featNoTime)
	baseCostDec = pricing.RoundMoney(baseCostDec)
	actualCostDec, billDetail := pricing.ComputeCost(rule, ut, effectiveDisc, featWithTime)

	isVideoModel := featNoTime.HasVideo
	if !isVideoModel && hasBinding && binding.TypeID > 0 {
		for _, tp := range s.listModelTypesData() {
			if tp.ID == binding.TypeID && (strings.Contains(tp.Name, "视频") || strings.Contains(tp.Name, "封装")) {
				isVideoModel = true
				break
			}
		}
	}
	preDeductDec := actualCostDec
	preDeductBySecond := false
	if hasBinding && binding.PreDeduction.IsPositive() {
		unitPre := binding.PreDeduction
		if isVideoModel {
			dur := decimal.NewFromInt(5)
			if featNoTime.DurationSeconds != nil && featNoTime.DurationSeconds.IsPositive() {
				dur = *featNoTime.DurationSeconds
				if dur.LessThan(decimal.NewFromInt(1)) {
					dur = decimal.NewFromInt(1)
				}
			}
			unitPre = pricing.RoundMoney(unitPre.Mul(dur))
			preDeductBySecond = true
		}
		if unitPre.GreaterThan(preDeductDec) {
			preDeductDec = pricing.RoundMoney(unitPre)
		}
	}
	refundDec := decimal.Zero
	addDeductDec := decimal.Zero
	if preDeductDec.GreaterThan(actualCostDec) {
		refundDec = pricing.RoundMoney(preDeductDec.Sub(actualCostDec))
	} else if actualCostDec.GreaterThan(preDeductDec) {
		addDeductDec = pricing.RoundMoney(actualCostDec.Sub(preDeductDec))
	}

	upstreamCostDec := pricing.RoundMoney(baseCostDec.Mul(upstreamRateDec))
	grossProfitDec := actualCostDec.Sub(upstreamCostDec)
	marginPctDec := decimal.Zero
	if actualCostDec.IsPositive() {
		marginPctDec = grossProfitDec.Div(actualCostDec).Mul(decimal.NewFromInt(100))
	} else if upstreamCostDec.IsPositive() {
		marginPctDec = decimal.NewFromInt(-100)
	}

	baseF, _ := baseCostDec.Float64()
	preF, _ := preDeductDec.Float64()
	actF, _ := actualCostDec.Float64()
	refundF, _ := refundDec.Float64()
	addF, _ := addDeductDec.Float64()
	upRateF, _ := upstreamRateDec.Float64()
	upCostF, _ := upstreamCostDec.Float64()
	profitF, _ := grossProfitDec.Float64()
	marginF, _ := marginPctDec.Float64()
	discF, _ := effectiveDisc.Float64()
	timeMultF, _ := timeMult.Float64()
	chRateF, _ := ch.UpstreamCostRatio.Float64()

	effectiveBalDec := decimal.NewFromFloat(10.0)
	if resolvedBalanceDec != nil {
		effectiveBalDec = *resolvedBalanceDec
	}
	if req.MockUserBalance != nil {
		effectiveBalDec = decimal.NewFromFloat(*req.MockUserBalance)
	}
	effBalF, _ := effectiveBalDec.Float64()
	preBalancePass := !effectiveBalDec.LessThan(preDeductDec)

	var warningMsg string
	if ch.Status == 0 {
		warningMsg = "当前渠道处于禁用状态，线上调用将被拦截；此处仅演算理论计费。"
	} else if !preBalancePass {
		warningMsg = fmt.Sprintf("钱包余额 ($%.4f) 低于预扣冻结 ($%.6f)，线上将被余额不足拦截。", effBalF, preF)
	}

	ruleInfo := gin.H{
		"rule_name":           "系统默认兜底规则",
		"pricing_type":        "standard",
		"billing_type":        "tokens",
		"is_default_fallback": true,
		"rates":               gin.H{},
	}
	if rule != nil {
		pF, _ := rule.PromptRate.Float64()
		cF, _ := rule.CompletionRate.Float64()
		fixF, _ := rule.FixedRate.Float64()
		cacheF, _ := rule.CachedRate.Float64()
		cacheWF, _ := rule.ClaudeCacheCreationRate.Float64()
		durF, _ := rule.DurationRate.Float64()
		ruleInfo = gin.H{
			"rule_id":             rule.ID,
			"rule_name":           rule.Name,
			"pricing_type":        rule.PricingType,
			"billing_type":        rule.BillingType,
			"billing_rule":        rule.BillingRule,
			"is_default_fallback": false,
			"rates": gin.H{
				"prompt_rate":      pF,
				"completion_rate":  cF,
				"fixed_rate":       fixF,
				"cached_rate":      cacheF,
				"cache_write_rate": cacheWF,
				"duration_rate":    durF,
			},
		}
	}

	isLoss := grossProfitDec.IsNegative()
	var marginWarning string
	if isLoss {
		marginWarning = fmt.Sprintf("当前终端收费 $%.6f 低于上游采购成本 $%.6f，单次调用亏损 $%.6f（毛利率 %.2f%%），建议调整渠道倍率或模型保底限价。", actF, upCostF, upCostF-actF, marginF)
	}
	floorStatus := "pass"
	floorDesc := fmt.Sprintf("有效折扣率 %.4fx 未低于保底限价。", discF)
	if floorClamped {
		floorStatus = "warn"
		floorDesc = fmt.Sprintf("触发模型站点保底折扣限价，强制夹紧至 %sx。", floorRate.String())
	}
	marginStatus := "pass"
	if isLoss {
		marginStatus = "danger"
	}
	preTitle := "请求预冻结检查"
	if preDeductBySecond {
		preTitle = "请求预冻结检查 (视频按秒动态预扣)"
	}
	preStatus := "pass"
	preDesc := fmt.Sprintf("余额 $%.4f 覆盖预扣冻结 $%.6f，放行进入上游转发。", effBalF, preF)
	if !preBalancePass {
		preStatus = "danger"
		preDesc = fmt.Sprintf("余额 $%.4f 低于预扣冻结 $%.6f，线上将触发余额不足拦截。", effBalF, preF)
	}

	trace := []gin.H{
		{
			"step":        1,
			"stage":       "routing",
			"title":       "模型路由与名称映射",
			"formula":     fmt.Sprintf("%s -> %s", reqModel, resolvedModel),
			"description": mappingSource,
			"status":      "normal",
		},
		{
			"step":        2,
			"stage":       "pre_deduct",
			"title":       preTitle,
			"formula":     fmt.Sprintf("预扣冻结: %.6f USD", preF),
			"description": preDesc,
			"value":       preF,
			"status":      preStatus,
		},
		{
			"step":        3,
			"stage":       "base_cost",
			"title":       "基础计费规则原价",
			"formula":     fmt.Sprintf("基础原价 = %.6f USD", baseF),
			"description": fmt.Sprintf("依据计费规则 %s 按 1.0x 原价核算。", ruleInfo["rule_name"]),
			"value":       baseF,
			"status":      "pass",
		},
		{
			"step":        4,
			"stage":       "discount",
			"title":       "分组与模型折扣折算",
			"formula":     fmt.Sprintf("有效折扣率 = %.4fx", discF),
			"description": identityDesc,
			"value":       discF,
			"status":      "normal",
		},
		{
			"step":        5,
			"stage":       "channel_rate_and_floor",
			"title":       "折扣保底防倒贴校验",
			"formula":     fmt.Sprintf("最终折扣倍率 = %.4fx", discF),
			"description": floorDesc,
			"value":       discF,
			"status":      floorStatus,
		},
		{
			"step":        6,
			"stage":       "time_multiplier",
			"title":       "峰谷时段倍率核算",
			"formula":     fmt.Sprintf("时段倍率 = %.4fx", timeMultF),
			"description": fmt.Sprintf("按东八区时刻 %s 匹配时段乘数。", simTime.Format("15:04:05")),
			"value":       timeMultF,
			"status":      "normal",
		},
		{
			"step":        7,
			"stage":       "settlement",
			"title":       "终态账本结算退补",
			"formula":     fmt.Sprintf("实扣 %.6f USD (退还 %.6f / 补扣 %.6f)", actF, refundF, addF),
			"description": billDetail,
			"value":       actF,
			"status":      "pass",
		},
		{
			"step":        8,
			"stage":       "cost_and_margin",
			"title":       "上游采购成本与平台毛利",
			"formula":     fmt.Sprintf("毛利 %+.6f USD (%.2f%%)", profitF, marginF),
			"description": fmt.Sprintf("%s · 采购倍率 %.4fx", upstreamName, upRateF),
			"value":       profitF,
			"status":      marginStatus,
		},
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"channel_info": gin.H{
			"channel_id":    ch.ID,
			"channel_name":  ch.Name,
			"channel_rate":  chRateF,
			"provider_type": cmp.Or(meta.RawProviderType, ch.Provider),
			"group_aid":     cmp.Or(meta.GroupAID, "A"+strconv.FormatUint(ch.ID, 10)),
			"status":        ch.Status,
			"is_disabled":   ch.Status == 0,
		},
		"available_sub_channels": subOptions,
		"routing": gin.H{
			"requested_model":   reqModel,
			"resolved_model":    resolvedModel,
			"model_mapping_hit": mappingHit,
			"mapping_source":    mappingSource,
			"cascade_res_mul":   cascadeMul,
			"cascade_note":      cascadeNote,
		},
		"billing_rule":   ruleInfo,
		"pipeline_trace": trace,
		"settlement": gin.H{
			"pre_deducted":        preF,
			"actual_cost":         actF,
			"refund_amount":       refundF,
			"additional_deduct":   addF,
			"billing_detail_text": billDetail,
		},
		"cost_and_margin": gin.H{
			"upstream_name":   upstreamName,
			"upstream_rate":   upRateF,
			"upstream_cost":   upCostF,
			"gross_profit":    profitF,
			"margin_percent":  marginF,
			"is_loss_making":  isLoss,
			"warning_message": marginWarning,
		},
		"warning": warningMsg,
	})
}
