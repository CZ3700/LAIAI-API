package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// RoutingInspection contains only aggregate counts. It deliberately does not
// expose channel names, groups, models, upstream URLs or stored configuration.
type RoutingInspection struct {
	Channels          int `json:"channels"`
	GroupRows         int `json:"group_rows_to_add"`
	ModelRows         int `json:"model_rows_to_add"`
	TargetRows        int `json:"target_rows_to_add"`
	DisabledModelSets int `json:"all_models_disabled_channels"`
	IgnoredModelNames int `json:"ignored_legacy_model_names"`
	MissingTargets    int `json:"missing_target_references"`
	MissingUIDs       int `json:"missing_binding_uids"`
	MissingMIDs       int `json:"missing_binding_mids"`
	MIDConflicts      int `json:"conflicting_legacy_mids"`
}

func (p RoutingInspection) Blocked() bool {
	return p.MissingTargets > 0 || p.MIDConflicts > 0
}

// InspectRoutingMaintenance never calls migration or backfill code. A rollback
// of a real backfill would still advance PostgreSQL identity sequences.
func InspectRoutingMaintenance(ctx context.Context, db *gorm.DB) (RoutingInspection, error) {
	var report RoutingInspection
	if db == nil || db.Dialector.Name() != "postgres" {
		return report, errors.New("routing checks require PostgreSQL")
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := report.inspectChannels(tx); err != nil {
			return err
		}
		return report.inspectBindings(tx)
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return RoutingInspection{}, err
	}
	return report, nil
}

func (p *RoutingInspection) inspectChannels(db *gorm.DB) error {
	meta, err := routingMaintenanceMeta[uint64, v1ChannelMeta](db, v1SettingChannelMeta)
	if err != nil {
		return err
	}
	groups, err := channelsWithRelations(db, "channel_groups")
	if err != nil {
		return err
	}
	subs, err := channelsWithRelations(db, "channel_sub_targets")
	if err != nil {
		return err
	}
	configs, err := routingIDSet(db, "channel_configs", "id")
	if err != nil {
		return err
	}
	var unresolved int64
	if err := db.Table("channel_sub_targets AS s").
		Joins("LEFT JOIN channel_configs AS c ON c.id = s.config_id").
		Where("c.id IS NULL").Count(&unresolved).Error; err != nil {
		return err
	}
	p.MissingTargets = int(unresolved)
	var models []relay.ChannelModelMeta
	if err := db.Select("channel_id, model, enabled").Find(&models).Error; err != nil {
		return err
	}
	present := make(map[uint64]map[string]bool)
	active := make(map[uint64]bool)
	for _, model := range models {
		if present[model.ChannelID] == nil {
			present[model.ChannelID] = make(map[string]bool)
		}
		present[model.ChannelID][model.Model] = true
		if model.Enabled == 1 {
			active[model.ChannelID] = true
		}
	}
	var channels []relay.Channel
	if err := db.Select("id, owner_org_id, models, user_groups_csv, config_json, sub_channels_json").
		Find(&channels).Error; err != nil {
		return err
	}
	p.Channels = len(channels)
	for _, ch := range channels {
		if ch.OwnerOrgID == 0 && !groups[ch.ID] {
			p.GroupRows += len(legacyChannelGroups(ch, meta[ch.ID]))
		}
		names := legacyChannelModels(ch.Models)
		if rows := present[ch.ID]; len(rows) == 0 {
			p.ModelRows += len(names)
		} else {
			if !active[ch.ID] {
				p.DisabledModelSets++
			}
			for _, name := range names {
				if !rows[name] {
					p.IgnoredModelNames++
				}
			}
		}
		if subs[ch.ID] {
			continue
		}
		ids, err := legacyChannelTargets(ch, meta[ch.ID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if configs[id] {
				p.TargetRows++
			} else {
				p.MissingTargets++
			}
		}
	}
	return nil
}

func (p *RoutingInspection) inspectBindings(db *gorm.DB) error {
	var bindings []pricing.ModelRuleBinding
	if err := db.Select("model, uid, mid").Order("model ASC").Find(&bindings).Error; err != nil || len(bindings) == 0 {
		return err
	}
	ext, err := routingMaintenanceMeta[string, v1ModelExt](db, v1KeyModelExt)
	if err != nil {
		return err
	}
	reserved := make(map[string]bool)
	for _, b := range bindings {
		if b.UID == 0 {
			p.MissingUIDs++
		}
		if mid := strings.TrimSpace(b.Mid); mid != "" {
			reserved[mid] = true
		}
	}
	for _, b := range bindings {
		if strings.TrimSpace(b.Mid) != "" {
			continue
		}
		p.MissingMIDs++
		mid := strings.TrimSpace(ext[b.Model].Mid)
		if mid == "" || strings.HasPrefix(mid, "m-") {
			continue // Automatically generated MIDs avoid all reserved IDs.
		}
		if reserved[mid] {
			p.MIDConflicts++
		}
		reserved[mid] = true
	}
	return nil
}
