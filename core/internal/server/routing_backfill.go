package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ServiceGroup maps extended columns of group_ratios used for routing isolation and tiered billing.
type ServiceGroup struct {
	Name              string          `gorm:"primaryKey;column:name" json:"name"`
	Ratio             decimal.Decimal `gorm:"column:ratio" json:"ratio"`
	DisplayName       string          `gorm:"column:display_name" json:"display_name"`
	Description       string          `gorm:"column:description" json:"description"`
	IsPublic          int8            `gorm:"column:is_public" json:"is_public"`
	Status            int8            `gorm:"column:status" json:"status"`
	SortOrder         int             `gorm:"column:sort_order" json:"sort_order"`
	AllowedLevelsJSON string          `gorm:"column:allowed_levels_json" json:"-"`
	CreatedAt         time.Time       `gorm:"column:created_at;autoCreateTime" json:"created_at"`
	UpdatedAt         time.Time       `gorm:"column:updated_at;autoUpdateTime" json:"updated_at"`
}

func (ServiceGroup) TableName() string { return "group_ratios" }

// ServiceGroupGrant grants a non-public routing group to a specific organization.
type ServiceGroupGrant struct {
	OrgID     uint64    `gorm:"primaryKey;column:org_id" json:"org_id"`
	GroupName string    `gorm:"primaryKey;column:group_name" json:"group_name"`
	CreatedAt time.Time `gorm:"column:created_at;autoCreateTime" json:"created_at"`
}

func (ServiceGroupGrant) TableName() string { return "service_group_grants" }

// ChannelSubTargetRow maps channel_sub_targets associating an HA parent channel to sub-configs.
type ChannelSubTargetRow struct {
	ChannelID        uint64    `gorm:"primaryKey;column:channel_id"`
	ConfigID         uint64    `gorm:"primaryKey;column:config_id"`
	PriorityOverride *int      `gorm:"column:priority_override"`
	WeightOverride   *int      `gorm:"column:weight_override"`
	RPMLimit         int       `gorm:"column:rpm_limit"`
	Status           int8      `gorm:"column:status"`
	ModelMappingJSON string    `gorm:"column:model_mapping_json"`
	CreatedAt        time.Time `gorm:"column:created_at;autoCreateTime"`
	UpdatedAt        time.Time `gorm:"column:updated_at;autoUpdateTime"`
}

func (ChannelSubTargetRow) TableName() string { return "channel_sub_targets" }

// ModelClassificationRow maps model_classifications for normalized provider/type dictionaries.
type ModelClassificationRow struct {
	ID              uint64    `gorm:"primaryKey;column:id"`
	Kind            string    `gorm:"primaryKey;column:kind"`
	Name            string    `gorm:"column:name"`
	NameEn          string    `gorm:"column:name_en"`
	Logo            string    `gorm:"column:logo"`
	Remark          string    `gorm:"column:remark"`
	DefaultFeatures string    `gorm:"column:default_features"`
	SortOrder       int       `gorm:"column:sort_order"`
	IsActive        int8      `gorm:"column:is_active"`
	IsSystem        int8      `gorm:"column:is_system"`
	CreatedAt       time.Time `gorm:"column:created_at;autoCreateTime"`
	UpdatedAt       time.Time `gorm:"column:updated_at;autoUpdateTime"`
}

func (ModelClassificationRow) TableName() string { return "model_classifications" }

// isMissingSchemaErr detects missing tables or columns on minimal unit-test SQLite databases.
func isMissingSchemaErr(err error) bool {
	if err == nil || errors.Is(err, gorm.ErrRecordNotFound) {
		return false
	}
	if v1compat.IsMissingTable(err) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such column") ||
		strings.Contains(msg, "has no column named") ||
		strings.Contains(msg, "unknown column") ||
		(strings.Contains(msg, "column") && strings.Contains(msg, "does not exist")) ||
		strings.Contains(msg, "42703") ||
		strings.Contains(msg, "42p01")
}

// EnableUsageCoalescing activates buffered DB writes for unlimited API key usage deltas.
func (s *Server) EnableUsageCoalescing(window time.Duration) {
	if s != nil && s.relay != nil {
		s.relay.EnableUsageCoalescing(window)
	}
}

// FlushKeyUsage flushes pending buffered API key usage deltas to the database.
func (s *Server) FlushKeyUsage(ctx context.Context) {
	if s != nil && s.relay != nil {
		s.relay.FlushKeyUsage(ctx)
	}
}

// CloseUsageCoalescer flushes buffered key usage and stops the background coalescer worker.
func (s *Server) CloseUsageCoalescer() {
	if s != nil && s.relay != nil {
		s.relay.CloseUsageCoalescer()
	}
}

func normalizeGroupList(groups []string) []string {
	out := make([]string, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		trimmed := strings.TrimSpace(g)
		if trimmed == "" || strings.EqualFold(trimmed, "auto") {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func splitCSVUnique(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return nil
	}
	parts := make([]string, 0, 4)
	for item := range strings.SplitSeq(csv, ",") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return normalizeGroupList(parts)
}

func parseSubChannelIDsJSON(raw string) []uint64 {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var obj struct {
		SubChannels []uint64 `json:"sub_channels"`
	}
	if err := json.Unmarshal([]byte(raw), &obj); err == nil && len(obj.SubChannels) > 0 {
		return compactUintIDs(obj.SubChannels)
	}
	var arr []uint64
	if err := json.Unmarshal([]byte(raw), &arr); err == nil && len(arr) > 0 {
		return compactUintIDs(arr)
	}
	return nil
}

func compactUintIDs(ids []uint64) []uint64 {
	if len(ids) == 0 {
		return nil
	}
	out := make([]uint64, 0, len(ids))
	seen := make(map[uint64]struct{}, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func ensureGroupsExistTx(tx *gorm.DB, groups []string) error {
	cleaned := normalizeGroupList(groups)
	if len(cleaned) == 0 {
		return nil
	}
	for _, name := range cleaned {
		disp := name
		desc := ""
		sortOrd := 0
		if name == "default" {
			disp = "默认分组"
			desc = "平台标准默认路由分组"
			sortOrd = 100
		}
		row := ServiceGroup{
			Name:              name,
			Ratio:             decimal.NewFromInt(1),
			DisplayName:       disp,
			Description:       desc,
			IsPublic:          1,
			Status:            1,
			SortOrder:         sortOrd,
			AllowedLevelsJSON: "[]",
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			if isMissingSchemaErr(err) {
				// Fallback for ultra-minimal group_ratios test schemas having only (name, ratio).
				if err2 := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&GroupRatio{
					Name:  name,
					Ratio: decimal.NewFromInt(1),
				}).Error; err2 != nil && !isMissingSchemaErr(err2) {
					return err2
				}
				continue
			}
			return err
		}
	}
	return nil
}

// loadActivePublicChannelModelsTx returns the set of models currently configured on active public channels.
func loadActivePublicChannelModelsTx(tx *gorm.DB) (map[string]bool, error) {
	out := make(map[string]bool)
	if tx == nil {
		return out, nil
	}
	var channels []relay.Channel
	if err := tx.Select("id, models").Where("status = 1 AND owner_org_id = 0").Find(&channels).Error; err != nil {
		if isMissingSchemaErr(err) {
			return out, nil
		}
		return nil, fmt.Errorf("load active public channels: %w", err)
	}
	if len(channels) == 0 {
		return out, nil
	}
	chIDs := make([]uint64, 0, len(channels))
	for _, ch := range channels {
		chIDs = append(chIDs, ch.ID)
	}
	cmByChannel := make(map[uint64][]string, len(channels))
	var cmRows []relay.ChannelModelMeta
	if err := tx.Table("channel_models").Select("channel_id, model").Where("enabled = 1 AND channel_id IN ?", chIDs).Find(&cmRows).Error; err == nil {
		for _, cm := range cmRows {
			if m := strings.TrimSpace(cm.Model); m != "" {
				cmByChannel[cm.ChannelID] = append(cmByChannel[cm.ChannelID], m)
			}
		}
	}
	for _, ch := range channels {
		models := cmByChannel[ch.ID]
		if len(models) == 0 {
			models = splitCSVUnique(ch.Models)
		}
		for _, m := range models {
			out[m] = true
		}
	}
	return out, nil
}

// promoteChannelModelsToListedTx promotes unlisted repository models into active production once an enabled public channel serves them.
func promoteChannelModelsToListedTx(tx *gorm.DB, ch *relay.Channel, models []string) error {
	if tx == nil || ch == nil || ch.OwnerOrgID != 0 || ch.Status != 1 || len(models) == 0 {
		return nil
	}
	cleaned := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, m := range models {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		cleaned = append(cleaned, m)
	}
	if len(cleaned) == 0 {
		return nil
	}
	if err := tx.Model(&pricing.ModelRuleBinding{}).
		Where("model IN ? AND is_listed = 0", cleaned).
		Updates(map[string]any{"is_listed": 1, "is_active": 1}).Error; err != nil && !isMissingSchemaErr(err) {
		return fmt.Errorf("promote channel models to listed: %w", err)
	}
	return nil
}

// syncChannelNormalizedRelations replaces normalized channel_groups, channel_models, and channel_sub_targets for ch.
func (s *Server) syncChannelNormalizedRelations(
	ctx context.Context,
	tx *gorm.DB,
	ch *relay.Channel,
	groups []string,
	models []string,
	modelMapping map[string]string,
	modelForwardRules map[string]uint64,
	modelBillingRules map[string]uint64,
	subChannelIDs []uint64,
) error {
	if tx == nil || ch == nil || ch.ID == 0 {
		return nil
	}

	cleanedGroups := normalizeGroupList(groups)
	if ch.OwnerOrgID == 0 && len(cleanedGroups) == 0 {
		cleanedGroups = []string{"default"}
	}
	if ch.OwnerOrgID == 0 {
		if err := ensureGroupsExistTx(tx, cleanedGroups); err != nil {
			return fmt.Errorf("ensure channel groups: %w", err)
		}
		if err := tx.Where("channel_id = ?", ch.ID).Delete(&relay.ChannelGroupMeta{}).Error; err != nil {
			if !isMissingSchemaErr(err) {
				return fmt.Errorf("clear channel_groups: %w", err)
			}
		} else if len(cleanedGroups) > 0 {
			rows := make([]relay.ChannelGroupMeta, 0, len(cleanedGroups))
			for _, g := range cleanedGroups {
				rows = append(rows, relay.ChannelGroupMeta{
					ChannelID: ch.ID,
					GroupName: g,
					Status:    1,
				})
			}
			if err := tx.Create(&rows).Error; err != nil && !isMissingSchemaErr(err) {
				return fmt.Errorf("insert channel_groups: %w", err)
			}
		}
	}

	if err := tx.Where("channel_id = ?", ch.ID).Delete(&relay.ChannelModelMeta{}).Error; err != nil {
		if !isMissingSchemaErr(err) {
			return fmt.Errorf("clear channel_models: %w", err)
		}
	} else if len(models) > 0 {
		uidByModel := make(map[string]uint64, len(models))
		var bindings []pricing.ModelRuleBinding
		if err := tx.Select("model, uid").Where("model IN ?", models).Find(&bindings).Error; err == nil {
			for _, b := range bindings {
				if b.UID > 0 {
					uidByModel[b.Model] = b.UID
				}
			}
		}
		rows := make([]relay.ChannelModelMeta, 0, len(models))
		seenM := make(map[string]struct{}, len(models))
		for _, m := range models {
			m = strings.TrimSpace(m)
			if m == "" {
				continue
			}
			if _, ok := seenM[m]; ok {
				continue
			}
			seenM[m] = struct{}{}
			var fwdID, billID uint64
			if modelForwardRules != nil {
				fwdID = modelForwardRules[m]
			}
			if modelBillingRules != nil {
				billID = modelBillingRules[m]
			}
			rows = append(rows, relay.ChannelModelMeta{
				ChannelID:      ch.ID,
				Model:          m,
				ModelUID:       uidByModel[m],
				UpstreamModel:  strings.TrimSpace(modelMapping[m]),
				ForwardRuleID:  fwdID,
				BillingRuleID:  billID,
				ResMappingJSON: "{}",
				Enabled:        1,
			})
		}
		if len(rows) > 0 {
			if err := tx.Create(&rows).Error; err != nil && !isMissingSchemaErr(err) {
				return fmt.Errorf("insert channel_models: %w", err)
			}
		}
	}

	if err := promoteChannelModelsToListedTx(tx, ch, models); err != nil {
		return err
	}

	if err := tx.Where("channel_id = ?", ch.ID).Delete(&ChannelSubTargetRow{}).Error; err != nil {
		if !isMissingSchemaErr(err) {
			return fmt.Errorf("clear channel_sub_targets: %w", err)
		}
	} else {
		cleanSubs := compactUintIDs(subChannelIDs)
		if len(cleanSubs) > 0 {
			var existingIDs []uint64
			if err := tx.Table("channel_configs").Where("id IN ?", cleanSubs).Pluck("id", &existingIDs).Error; err != nil {
				if !isMissingSchemaErr(err) {
					return fmt.Errorf("check sub target configs: %w", err)
				}
			} else if len(existingIDs) > 0 {
				validSet := make(map[uint64]bool, len(existingIDs))
				for _, id := range existingIDs {
					validSet[id] = true
				}
				rows := make([]ChannelSubTargetRow, 0, len(cleanSubs))
				for _, sid := range cleanSubs {
					if !validSet[sid] {
						continue
					}
					rows = append(rows, ChannelSubTargetRow{
						ChannelID:        ch.ID,
						ConfigID:         sid,
						RPMLimit:         0,
						Status:           1,
						ModelMappingJSON: "{}",
					})
				}
				if len(rows) > 0 {
					if err := tx.Create(&rows).Error; err != nil && !isMissingSchemaErr(err) {
						return fmt.Errorf("insert channel_sub_targets: %w", err)
					}
				}
			}
		}
	}
	return nil
}

func (s *Server) nextModelUID(ctx context.Context, tx *gorm.DB) uint64 {
	var maxUID uint64
	if err := tx.WithContext(ctx).Table("model_rule_bindings").Select("COALESCE(MAX(uid), 0)").Scan(&maxUID).Error; err != nil {
		return 1
	}
	return maxUID + 1
}

// EnsureRoutingNormalizedBackfill idempotently populates normalized routing/group/model tables from legacy settings and columns.
func (s *Server) EnsureRoutingNormalizedBackfill(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	db := s.db.WithContext(ctx)
	changed := false

	// 1. Seed default service group and refresh empty display metadata.
	if err := ensureGroupsExistTx(db, []string{"default"}); err != nil {
		return err
	}
	_ = db.Model(&ServiceGroup{}).
		Where("name = ? AND display_name = ''", "default").
		Updates(map[string]any{
			"display_name": "默认分组",
			"description":  "平台标准默认路由分组",
			"is_public":    1,
			"status":       1,
			"sort_order":   100,
		}).Error

	// 2. Backfill channels extended columns, channel_groups, channel_models, and channel_sub_targets.
	metaMap := s.loadV1ChannelMetaMap()
	var channels []relay.Channel
	if err := db.Order("id ASC").Find(&channels).Error; err != nil {
		if !isMissingSchemaErr(err) {
			return fmt.Errorf("load channels for backfill: %w", err)
		}
	} else if len(channels) > 0 {
		existingGroups := make(map[uint64]int)
		var grpCounts []struct {
			ChannelID uint64 `gorm:"column:channel_id"`
			Cnt       int    `gorm:"column:cnt"`
		}
		groupsTableOK := true
		if err := db.Table("channel_groups").Select("channel_id, COUNT(*) AS cnt").Group("channel_id").Scan(&grpCounts).Error; err != nil {
			if isMissingSchemaErr(err) {
				groupsTableOK = false
			} else {
				return fmt.Errorf("count channel_groups: %w", err)
			}
		} else {
			for _, row := range grpCounts {
				existingGroups[row.ChannelID] = row.Cnt
			}
		}

		existingSubTargets := make(map[uint64]int)
		var subCounts []struct {
			ChannelID uint64 `gorm:"column:channel_id"`
			Cnt       int    `gorm:"column:cnt"`
		}
		subTargetsTableOK := true
		if err := db.Table("channel_sub_targets").Select("channel_id, COUNT(*) AS cnt").Group("channel_id").Scan(&subCounts).Error; err != nil {
			if isMissingSchemaErr(err) {
				subTargetsTableOK = false
			} else {
				return fmt.Errorf("count channel_sub_targets: %w", err)
			}
		} else {
			for _, row := range subCounts {
				existingSubTargets[row.ChannelID] = row.Cnt
			}
		}

		existingModelUID := make(map[string]uint64)
		var bindingUIDs []pricing.ModelRuleBinding
		if err := db.Select("model, uid").Find(&bindingUIDs).Error; err == nil {
			for _, b := range bindingUIDs {
				if b.UID > 0 {
					existingModelUID[b.Model] = b.UID
				}
			}
		}

		var validCfgIDs map[uint64]bool
		if subTargetsTableOK {
			var cfgIDs []uint64
			if err := db.Table("channel_configs").Pluck("id", &cfgIDs).Error; err == nil && len(cfgIDs) > 0 {
				validCfgIDs = make(map[uint64]bool, len(cfgIDs))
				for _, cid := range cfgIDs {
					validCfgIDs[cid] = true
				}
			}
		}

		for _, ch := range channels {
			meta, hasMeta := metaMap[ch.ID]
			chUpdates := map[string]any{}
			if hasMeta {
				if ch.RawProviderType == "" && strings.TrimSpace(meta.RawProviderType) != "" {
					chUpdates["raw_provider_type"] = strings.TrimSpace(meta.RawProviderType)
				}
				if ch.PresetID == 0 && meta.PresetID != nil && *meta.PresetID > 0 {
					chUpdates["preset_id"] = *meta.PresetID
				}
				if ch.GroupAID == "" && strings.TrimSpace(meta.GroupAID) != "" {
					chUpdates["group_aid"] = strings.TrimSpace(meta.GroupAID)
				}
				if ch.SortOrder == 0 && meta.SortOrder != 0 {
					chUpdates["sort_order"] = meta.SortOrder
				}
				if ch.UserGroupsCSV == "" && len(meta.UserGroups) > 0 {
					chUpdates["user_groups_csv"] = joinTrim(normalizeGroupList(meta.UserGroups))
				}
				if ch.ExcludeUserGroupsCSV == "" && len(meta.ExcludeUserGroups) > 0 {
					chUpdates["exclude_user_groups_csv"] = joinTrim(normalizeGroupList(meta.ExcludeUserGroups))
				}
				if (strings.TrimSpace(ch.ConfigJSON) == "" || strings.TrimSpace(ch.ConfigJSON) == "{}") && len(meta.Config) > 0 && string(meta.Config) != "{}" {
					chUpdates["config_json"] = string(meta.Config)
				}
			}
			if len(chUpdates) > 0 {
				if err := db.Model(&relay.Channel{}).Where("id = ?", ch.ID).Updates(chUpdates).Error; err != nil && !isMissingSchemaErr(err) {
					return fmt.Errorf("backfill channel %d metadata: %w", ch.ID, err)
				}
				changed = true
			}

			// Channel groups backfill.
			if groupsTableOK && ch.OwnerOrgID == 0 && existingGroups[ch.ID] == 0 {
				groups := normalizeGroupList(meta.UserGroups)
				if len(groups) == 0 {
					groups = splitCSVUnique(ch.UserGroupsCSV)
				}
				if len(groups) == 0 {
					groups = []string{"default"}
				}
				if err := ensureGroupsExistTx(db, groups); err != nil {
					return err
				}
				rows := make([]relay.ChannelGroupMeta, 0, len(groups))
				for _, g := range groups {
					rows = append(rows, relay.ChannelGroupMeta{ChannelID: ch.ID, GroupName: g, Status: 1})
				}
				if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil && !isMissingSchemaErr(err) {
					return fmt.Errorf("backfill channel_groups for %d: %w", ch.ID, err)
				}
				changed = true
			}

			// Channel models backfill (idempotent ON CONFLICT DO NOTHING).
			var models []string
			for item := range strings.SplitSeq(ch.Models, ",") {
				if m := strings.TrimSpace(item); m != "" {
					models = append(models, m)
				}
			}
			models = slices.Compact(func(in []string) []string {
				out := make([]string, 0, len(in))
				seen := make(map[string]struct{}, len(in))
				for _, v := range in {
					if _, ok := seen[v]; !ok {
						seen[v] = struct{}{}
						out = append(out, v)
					}
				}
				return out
			}(models))
			if len(models) > 0 {
				mapping := map[string]string{}
				if strings.TrimSpace(ch.ModelMapping) != "" {
					_ = json.Unmarshal([]byte(ch.ModelMapping), &mapping)
				}
				rows := make([]relay.ChannelModelMeta, 0, len(models))
				for _, m := range models {
					rows = append(rows, relay.ChannelModelMeta{
						ChannelID:      ch.ID,
						Model:          m,
						ModelUID:       existingModelUID[m],
						UpstreamModel:  strings.TrimSpace(mapping[m]),
						ResMappingJSON: "{}",
						Enabled:        1,
					})
				}
				if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil && !isMissingSchemaErr(err) {
					return fmt.Errorf("backfill channel_models for %d: %w", ch.ID, err)
				}
			}

			// Channel sub-targets backfill.
			if subTargetsTableOK && existingSubTargets[ch.ID] == 0 && len(validCfgIDs) > 0 {
				subIDs := parseSubChannelIDsJSON(ch.ConfigJSON)
				if len(subIDs) == 0 && len(meta.Config) > 0 {
					subIDs = parseSubChannelIDsJSON(string(meta.Config))
				}
				if len(subIDs) == 0 && strings.TrimSpace(ch.SubChannelsJSON) != "" {
					subIDs = parseSubChannelIDsJSON(ch.SubChannelsJSON)
				}
				if len(subIDs) > 0 {
					rows := make([]ChannelSubTargetRow, 0, len(subIDs))
					for _, sid := range subIDs {
						if !validCfgIDs[sid] {
							continue
						}
						rows = append(rows, ChannelSubTargetRow{
							ChannelID:        ch.ID,
							ConfigID:         sid,
							Status:           1,
							ModelMappingJSON: "{}",
						})
					}
					if len(rows) > 0 {
						if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil && !isMissingSchemaErr(err) {
							return fmt.Errorf("backfill channel_sub_targets for %d: %w", ch.ID, err)
						}
						changed = true
					}
				}
			}
		}
	}

	// 3. Backfill model_classifications from settings JSON or built-in defaults.
	classKinds := []struct {
		kind  string
		items []v1compat.ClassificationItem
	}{
		{"provider", s.loadClassifications(v1KeyModelProviders, v1compat.StandardProviders())},
		{"api_provider", s.loadClassifications(v1KeyModelAPIProviders, v1compat.StandardProviders())},
		{"type", s.loadClassifications(v1KeyModelTypes, v1compat.StandardModelTypes())},
	}
	for _, spec := range classKinds {
		var count int64
		if err := db.Model(&ModelClassificationRow{}).Where("kind = ?", spec.kind).Count(&count).Error; err != nil {
			if isMissingSchemaErr(err) {
				break
			}
			return fmt.Errorf("count model_classifications %s: %w", spec.kind, err)
		}
		if count > 0 || len(spec.items) == 0 {
			continue
		}
		rows := make([]ModelClassificationRow, 0, len(spec.items))
		for _, it := range spec.items {
			rows = append(rows, ModelClassificationRow{
				ID:              it.ID,
				Kind:            spec.kind,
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
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil && !isMissingSchemaErr(err) {
			return fmt.Errorf("backfill model_classifications %s: %w", spec.kind, err)
		}
		changed = true
	}

	// 4. Backfill normalized columns on model_rule_bindings (uid, mid, original_id, classifications, metadata).
	var bindings []pricing.ModelRuleBinding
	if err := db.Order("model ASC").Find(&bindings).Error; err != nil {
		if !isMissingSchemaErr(err) {
			return fmt.Errorf("load model_rule_bindings for backfill: %w", err)
		}
	} else if len(bindings) > 0 {
		extMap := s.loadV1ModelExtMap()
		var metas []ModelMeta
		metaByModel := map[string]ModelMeta{}
		if err := db.Find(&metas).Error; err == nil {
			for _, m := range metas {
				metaByModel[m.Model] = m
			}
		}
		_, validProv := activeClassifications(s.listModelProvidersData())
		_, validAPIProv := activeClassifications(s.listModelAPIProvidersData())
		_, validType := activeClassifications(s.listModelTypesData())

		var maxUID uint64
		for _, b := range bindings {
			if b.UID > maxUID {
				maxUID = b.UID
			}
		}
		nextUID := maxUID + 1
		usedUIDs := make(map[uint64]bool, len(bindings))
		for _, b := range bindings {
			if b.UID > 0 {
				usedUIDs[b.UID] = true
			}
		}

		for _, b := range bindings {
			ext := extMap[b.Model]
			meta := metaByModel[b.Model]
			pid, apid, tid, _ := resolveModelClassificationIDs(ext, meta, b.Model, validProv, validAPIProv, validType)

			up := map[string]any{}
			uidVal := b.UID
			if uidVal == 0 {
				for usedUIDs[nextUID] || nextUID == 0 {
					nextUID++
				}
				uidVal = nextUID
				usedUIDs[uidVal] = true
				nextUID++
				up["uid"] = uidVal
			}
			if strings.TrimSpace(b.Mid) == "" {
				mid := strings.TrimSpace(ext.Mid)
				if mid == "" || strings.HasPrefix(mid, "m-") {
					mid = fmt.Sprintf("m-%d", uidVal)
				}
				up["mid"] = mid
			}
			if strings.TrimSpace(b.OriginalID) == "" {
				up["original_id"] = cmp.Or(strings.TrimSpace(ext.OriginalID), b.Model)
			}
			if b.ProviderID == 0 && pid > 0 {
				up["provider_id"] = pid
			}
			if b.APIProviderID == 0 && apid > 0 {
				up["api_provider_id"] = apid
			}
			if b.TypeID == 0 && tid > 0 {
				up["type_id"] = tid
			}
			if strings.TrimSpace(b.FeatureAttributes) == "" || strings.TrimSpace(b.FeatureAttributes) == "[]" {
				if strings.TrimSpace(ext.FeatureAttributes) != "" {
					up["feature_attributes"] = ext.FeatureAttributes
				}
			}
			if strings.TrimSpace(b.Remark) == "" && strings.TrimSpace(ext.Remark) != "" {
				up["remark"] = ext.Remark
			}
			if strings.TrimSpace(b.GroupRatiosJSON) == "" || strings.TrimSpace(b.GroupRatiosJSON) == "{}" {
				if strings.TrimSpace(ext.GroupRatios) != "" {
					up["group_ratios_json"] = ext.GroupRatios
				}
			}
			if len(up) > 0 {
				if err := db.Model(&pricing.ModelRuleBinding{}).Where("model = ?", b.Model).Updates(up).Error; err != nil {
					if errors.Is(err, gorm.ErrDuplicatedKey) {
						// Mid conflict safeguard: fall back cleanly to model-unique mid.
						if _, hasMid := up["mid"]; hasMid {
							up["mid"] = fmt.Sprintf("m-%d-%d", uidVal, modelNumericID(b.Model))
							_ = db.Model(&pricing.ModelRuleBinding{}).Where("model = ?", b.Model).Updates(up).Error
						}
					} else if !isMissingSchemaErr(err) {
						return fmt.Errorf("backfill model_rule_bindings %s: %w", b.Model, err)
					}
				} else {
					changed = true
				}
			}
		}

		// Sync missing model_uid on channel_models if empty.
		if len(bindings) > 0 {
			uidMap := make(map[string]uint64, len(bindings))
			var refreshed []pricing.ModelRuleBinding
			if err := db.Select("model, uid").Find(&refreshed).Error; err == nil {
				for _, b := range refreshed {
					if b.UID > 0 {
						uidMap[b.Model] = b.UID
					}
				}
			}
			var cmRows []relay.ChannelModelMeta
			if err := db.Where("model_uid = 0").Find(&cmRows).Error; err == nil {
				for _, cm := range cmRows {
					if uid := uidMap[cm.Model]; uid > 0 {
						_ = db.Model(&relay.ChannelModelMeta{}).
							Where("channel_id = ? AND model = ?", cm.ChannelID, cm.Model).
							Update("model_uid", uid).Error
					}
				}
			}
		}
	}

	if changed {
		s.invalidateCache(relay.KindChannel, "")
	}
	if err := s.EnsureBillingRulesClassificationBackfill(ctx); err != nil {
		return err
	}
	return nil
}

// EnsureForwardRulePresetsAndMigrations idempotently ensures preset forward/billing rules exist
// and runs Seed-Audio 1.5+ forward rule migrations even if earlier billing backfills already ran.
func (s *Server) EnsureForwardRulePresetsAndMigrations(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	if err := v1compat.EnsurePresetRules(ctx, s.db); err != nil && !v1compat.IsMissingTable(err) {
		return fmt.Errorf("ensure preset rules: %w", err)
	}
	if err := s.backfillSeedAudio15ForwardRule(ctx, s.db); err != nil && !v1compat.IsMissingTable(err) {
		return err
	}
	return nil
}

// EnsureBillingRulesClassificationBackfill idempotently ensures billing_rules provider_id/type_id columns exist and backfills unclassified rules once.
func (s *Server) EnsureBillingRulesClassificationBackfill(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	db := s.db.WithContext(ctx)
	if db.Dialector.Name() == "postgres" {
		_ = db.Exec(`ALTER TABLE billing_rules ADD COLUMN IF NOT EXISTS provider_id BIGINT DEFAULT NULL`).Error
		_ = db.Exec(`ALTER TABLE billing_rules ADD COLUMN IF NOT EXISTS type_id BIGINT DEFAULT NULL`).Error
		_ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_billing_rules_provider_type ON billing_rules (provider_id, type_id)`).Error
	} else {
		var probe []pricing.BillingRule
		if err := db.Select("provider_id, type_id").Limit(1).Find(&probe).Error; err != nil && isMissingSchemaErr(err) {
			_ = db.Exec(`ALTER TABLE billing_rules ADD COLUMN provider_id INTEGER DEFAULT NULL`).Error
			_ = db.Exec(`ALTER TABLE billing_rules ADD COLUMN type_id INTEGER DEFAULT NULL`).Error
		}
	}

	if err := s.EnsureForwardRulePresetsAndMigrations(ctx); err != nil {
		return err
	}
	if s.getSetting("v1_billing_rules_class_backfill_v1") == "1" {
		return nil
	}

	var rules []pricing.BillingRule
	if err := db.Order("id ASC").Find(&rules).Error; err != nil {
		if isMissingSchemaErr(err) {
			return nil
		}
		return fmt.Errorf("load billing_rules for backfill: %w", err)
	}

	boundProv := map[uint64]map[uint64]int{}
	boundType := map[uint64]map[uint64]int{}
	var bindings []pricing.ModelRuleBinding
	if err := db.Select("billing_rule_id, provider_id, type_id").Where("billing_rule_id > 0").Find(&bindings).Error; err == nil {
		for _, b := range bindings {
			if b.ProviderID > 0 {
				if boundProv[b.BillingRuleID] == nil {
					boundProv[b.BillingRuleID] = map[uint64]int{}
				}
				boundProv[b.BillingRuleID][b.ProviderID]++
			}
			if b.TypeID > 0 {
				if boundType[b.BillingRuleID] == nil {
					boundType[b.BillingRuleID] = map[uint64]int{}
				}
				boundType[b.BillingRuleID][b.TypeID]++
			}
		}
	}

	providers := s.listModelProvidersData()
	types := s.listModelTypesData()
	updatedAny := false
	for _, r := range rules {
		if r.ProviderID != nil && r.TypeID != nil {
			continue
		}
		infProv, infType := v1compat.InferBillingRuleClassification(r, boundProv[r.ID], boundType[r.ID], providers, types)
		updates := map[string]any{}
		if r.ProviderID == nil && infProv != nil {
			updates["provider_id"] = *infProv
		}
		if r.TypeID == nil && infType != nil {
			updates["type_id"] = *infType
		}
		if len(updates) == 0 {
			continue
		}
		if err := db.Model(&pricing.BillingRule{}).Where("id = ?", r.ID).Updates(updates).Error; err != nil {
			return fmt.Errorf("backfill billing rule %d classifications: %w", r.ID, err)
		}
		updatedAny = true
	}

	if err := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "name"}}, UpdateAll: true}).
		Create(&Setting{Name: "v1_billing_rules_class_backfill_v1", Value: "1"}).Error; err == nil {
		s.invalidateSettingsCache()
	}
	if updatedAny {
		s.invalidateCache(relay.KindBillingRule, "")
	}
	return nil
}

func isSeedAudio15OrNewerModel(model string) bool {
	low := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(low, "seed-audio") &&
		!strings.Contains(low, "1.0") &&
		!strings.Contains(low, "1-0")
}

// backfillSeedAudio15ForwardRule upgrades seed-audio-1.5+ bindings & non-openspeech channel_models
// from legacy/mismatched default rules (15884/14370/12887 or non-audio categories) to Ark 1.5 EID 15885 idempotently.
func (s *Server) backfillSeedAudio15ForwardRule(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return nil
	}
	const markerKey = "v1_seed_audio_15_fwd_backfill_v3"
	if s.getSetting(markerKey) == "1" {
		return nil
	}

	var allRules []forward.ForwardRule
	if err := db.WithContext(ctx).Select("id, eid, name, category").Find(&allRules).Error; err != nil {
		if isMissingSchemaErr(err) {
			return nil
		}
		return fmt.Errorf("load forward rules for seed-audio backfill: %w", err)
	}
	frByID := make(map[uint64]forward.ForwardRule, len(allRules))
	var r15 forward.ForwardRule
	for _, fr := range allRules {
		frByID[fr.ID] = fr
		if fr.EID == "15885" || (r15.ID == 0 && fr.Name == "火山方舟 音频生成 1.5") {
			r15 = fr
		}
	}
	if r15.ID == 0 {
		return nil
	}

	var allBilling []pricing.BillingRule
	if err := db.WithContext(ctx).Select("id, pid, name, billing_rule").Find(&allBilling).Error; err != nil && !isMissingSchemaErr(err) {
		return fmt.Errorf("load billing rules for seed-audio backfill: %w", err)
	}
	brByID := make(map[uint64]pricing.BillingRule, len(allBilling))
	var br15 pricing.BillingRule
	for _, br := range allBilling {
		brByID[br.ID] = br
		if br.PID == "77404" || (br15.ID == 0 && br.Name == "Doubao-音频生成-1.5") {
			br15 = br
		}
	}

	shouldUpgradeSeedAudio15BillingID := func(bid uint64) bool {
		if br15.ID == 0 || bid == br15.ID {
			return false
		}
		if bid == 0 {
			return true
		}
		br, ok := brByID[bid]
		if !ok {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(br.BillingRule), "volc_audio_gen") {
			return false
		}
		switch br.PID {
		case "77403", "78511", "79321":
			return true
		}
		return false
	}

	shouldUpgradeSeedAudio15RuleID := func(fid uint64) bool {
		if fid == r15.ID {
			return false
		}
		fr, ok := frByID[fid]
		if !ok {
			return true
		}
		if strings.TrimSpace(fr.Category) != "音频" {
			return true
		}
		switch fr.EID {
		case "15884", "14370", "12887":
			return true
		}
		switch fr.Name {
		case "火山音频生成", "火山方舟 语音合成", "OpenAI 兼容原生通道 (语音)":
			return true
		}
		return false
	}

	updated := false
	var bindings []pricing.ModelRuleBinding
	if err := db.WithContext(ctx).Where("LOWER(model) LIKE ?", "%seed-audio%").Find(&bindings).Error; err != nil && !isMissingSchemaErr(err) {
		return fmt.Errorf("load seed-audio bindings for backfill: %w", err)
	} else {
		for _, b := range bindings {
			if !isSeedAudio15OrNewerModel(b.Model) {
				continue
			}
			ids := v1compat.ParseRuleIDList(b.ForwardRuleIDs)
			needFwdUpgrade := len(ids) == 0
			if !needFwdUpgrade && !slices.Contains(ids, r15.ID) {
				needFwdUpgrade = true
				for _, fid := range ids {
					if !shouldUpgradeSeedAudio15RuleID(fid) {
						needFwdUpgrade = false
						break
					}
				}
			}
			needBillUpgrade := shouldUpgradeSeedAudio15BillingID(b.BillingRuleID)
			if !needFwdUpgrade && !needBillUpgrade {
				continue
			}
			up := map[string]any{}
			if needFwdUpgrade {
				up["forward_rule_ids"] = fmt.Sprintf("[%d]", r15.ID)
			}
			if needBillUpgrade {
				up["billing_rule_id"] = br15.ID
			}
			if err := db.WithContext(ctx).Model(&pricing.ModelRuleBinding{}).Where("model = ?", b.Model).Updates(up).Error; err != nil {
				return fmt.Errorf("upgrade binding %s to seed-audio 1.5 rules: %w", b.Model, err)
			}
			updated = true
		}
	}

	var cmRows []relay.ChannelModelMeta
	if err := db.WithContext(ctx).Table("channel_models").
		Where("forward_rule_id > 0 AND LOWER(model) LIKE ?", "%seed-audio%").
		Find(&cmRows).Error; err == nil && len(cmRows) > 0 {
		chIDs := make([]uint64, 0, len(cmRows))
		for _, cm := range cmRows {
			if isSeedAudio15OrNewerModel(cm.Model) && shouldUpgradeSeedAudio15RuleID(cm.ForwardRuleID) {
				chIDs = append(chIDs, cm.ChannelID)
			}
		}
		baseByCh := make(map[uint64]string, len(chIDs))
		if len(chIDs) > 0 {
			var chs []relay.Channel
			if err := db.WithContext(ctx).Select("id, base_url").Where("id IN ?", chIDs).Find(&chs).Error; err == nil {
				for _, ch := range chs {
					baseByCh[ch.ID] = strings.ToLower(strings.TrimSpace(ch.BaseURL))
				}
			}
		}
		for _, cm := range cmRows {
			if !isSeedAudio15OrNewerModel(cm.Model) || !shouldUpgradeSeedAudio15RuleID(cm.ForwardRuleID) {
				continue
			}
			if strings.Contains(baseByCh[cm.ChannelID], "openspeech") {
				continue
			}
			if uerr := db.WithContext(ctx).Table("channel_models").
				Where("channel_id = ? AND model = ?", cm.ChannelID, cm.Model).
				Update("forward_rule_id", r15.ID).Error; uerr == nil {
				updated = true
			}
		}
	}

	if err := db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "name"}}, UpdateAll: true}).
		Create(&Setting{Name: markerKey, Value: "1"}).Error; err == nil {
		s.invalidateSettingsCache()
	}
	if updated {
		s.invalidateCache(relay.KindForwardRule, "")
		s.invalidateCache(relay.KindBillingRule, "")
		s.invalidateCache(relay.KindChannel, "")
	}
	return nil
}

// loadChannelGroupsMap loads channel_id -> group names map with CSV fallback for legacy rows.
func (s *Server) loadChannelGroupsMap(ctx context.Context) map[uint64][]string {
	out := map[uint64][]string{}
	var rows []relay.ChannelGroupMeta
	if err := s.readOnly().WithContext(ctx).Where("status = 1").Find(&rows).Error; err == nil {
		for _, r := range rows {
			if g := strings.TrimSpace(r.GroupName); g != "" {
				out[r.ChannelID] = append(out[r.ChannelID], g)
			}
		}
		for cid, list := range out {
			out[cid] = normalizeGroupList(list)
		}
	}
	return out
}

// loadChannelModelOverridesMap loads per-channel per-model forward_rule_id and billing_rule_id overrides in one query.
func (s *Server) loadChannelModelOverridesMap(ctx context.Context) (fwdMap, billMap map[uint64]map[string]uint64) {
	fwdMap = map[uint64]map[string]uint64{}
	billMap = map[uint64]map[string]uint64{}
	var rows []relay.ChannelModelMeta
	if err := s.readOnly().WithContext(ctx).
		Where("enabled = 1 AND (forward_rule_id > 0 OR billing_rule_id > 0)").
		Find(&rows).Error; err != nil {
		return fwdMap, billMap
	}
	for _, r := range rows {
		if r.ForwardRuleID > 0 {
			fm := fwdMap[r.ChannelID]
			if fm == nil {
				fm = map[string]uint64{}
				fwdMap[r.ChannelID] = fm
			}
			fm[r.Model] = r.ForwardRuleID
		}
		if r.BillingRuleID > 0 {
			bm := billMap[r.ChannelID]
			if bm == nil {
				bm = map[string]uint64{}
				billMap[r.ChannelID] = bm
			}
			bm[r.Model] = r.BillingRuleID
		}
	}
	return fwdMap, billMap
}

func cloneStringUintMap(in map[string]uint64) map[string]uint64 {
	if len(in) == 0 {
		return map[string]uint64{}
	}
	return maps.Clone(in)
}
