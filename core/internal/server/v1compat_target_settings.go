package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"

	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const v1HAGroup = "high_availability_group"

var errTargetConflict = errors.New("upstream settings changed, reload the channel")

// Only an explicit change to an attached upstream can modify routing. A legacy
// config save (or a stale copy of the metadata) must never re-enable a target.
type v1TargetChange struct {
	ConfigID uint64           `json:"config_id"`
	Before   v1TargetSettings `json:"before"`
	After    v1TargetSettings `json:"after"`
}

type v1TargetSettings struct {
	Priority *int              `json:"priority"`
	Weight   *int              `json:"weight"`
	RPM      *int              `json:"rpm_limit"`
	Status   *int8             `json:"status"`
	Mapping  map[string]string `json:"model_mapping"`
}

func targetSettings(r ChannelSubTargetRow) (v1TargetSettings, error) {
	mapping := map[string]string{}
	if r.ModelMappingJSON != "" {
		if err := json.Unmarshal([]byte(r.ModelMappingJSON), &mapping); err != nil {
			return v1TargetSettings{}, err
		}
	}
	return v1TargetSettings{Priority: r.PriorityOverride, Weight: r.WeightOverride, RPM: &r.RPMLimit, Status: &r.Status, Mapping: mapping}, nil
}

func applyV1TargetChanges(tx *gorm.DB, ch relay.Channel, meta *v1ChannelMeta, changes []v1TargetChange) error {
	if ch.RawProviderType != v1HAGroup && meta.RawProviderType != v1HAGroup {
		if len(changes) > 0 {
			return errChannelConfig
		}
		return nil
	}
	var rows []ChannelSubTargetRow
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("channel_id=? AND status<>?", ch.ID, relationDetached).Find(&rows).Error; err != nil {
		return err
	}
	selected := parseSubChannelIDsJSON(ch.ConfigJSON)
	byID := make(map[uint64]*ChannelSubTargetRow, len(rows))
	for i := range rows {
		byID[rows[i].ConfigID] = &rows[i]
	}
	for _, change := range changes {
		r := byID[change.ConfigID]
		if r == nil || !slices.Contains(selected, change.ConfigID) {
			return errChannelConfig
		}
		delete(byID, change.ConfigID)
		before, err := targetSettings(*r)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(before, change.Before) {
			return errTargetConflict
		}
		v := change.After
		if v.Status == nil || (*v.Status != 0 && *v.Status != 1) || v.Mapping == nil || v.RPM == nil || *v.RPM < 0 || *v.RPM > 100000 ||
			v.Weight != nil && (*v.Weight < 1 || *v.Weight > 2147483647) || v.Priority != nil && (*v.Priority < -2147483648 || *v.Priority > 2147483647) {
			return errChannelConfig
		}
		raw, err := json.Marshal(v.Mapping)
		if err != nil || relay.ValidateModelMapping(string(raw)) != nil {
			return errChannelConfig
		}
		r.PriorityOverride, r.WeightOverride, r.Status, r.RPMLimit, r.ModelMappingJSON = v.Priority, v.Weight, *v.Status, *v.RPM, string(raw)
		if err := tx.Model(r).Select("priority_override", "weight_override", "status", "rpm_limit", "model_mapping_json").Updates(r).Error; err != nil {
			return err
		}
	}
	return projectV1Targets(ch, meta, rows)
}

// Fetch the authoritative settings for all groups in one query. The UI edits
// aliases by platform model, while the relay stores one map per upstream.
func loadV1TargetSettings(db *gorm.DB, channels []relay.Channel, metas map[uint64]v1ChannelMeta) error {
	var ids []uint64
	for _, ch := range channels {
		if ch.RawProviderType == v1HAGroup || metas[ch.ID].RawProviderType == v1HAGroup {
			ids = append(ids, ch.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var rows []ChannelSubTargetRow
	if err := db.Where("channel_id IN ? AND status<>?", ids, relationDetached).Find(&rows).Error; err != nil {
		return err
	}
	grouped := make(map[uint64][]ChannelSubTargetRow, len(ids))
	for _, r := range rows {
		grouped[r.ChannelID] = append(grouped[r.ChannelID], r)
	}
	for _, ch := range channels {
		if ch.RawProviderType != v1HAGroup && metas[ch.ID].RawProviderType != v1HAGroup {
			continue
		}
		meta := metas[ch.ID]
		if err := projectV1Targets(ch, &meta, grouped[ch.ID]); err != nil {
			return err
		}
		metas[ch.ID] = meta
	}
	return nil
}

func projectV1Targets(ch relay.Channel, meta *v1ChannelMeta, rows []ChannelSubTargetRow) error {
	raw := ch.ConfigJSON
	if raw == "" || raw == "{}" {
		raw = string(meta.Config)
	}
	var config map[string]json.RawMessage
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &config)
	}
	selected := parseSubChannelIDsJSON(raw)
	if config == nil {
		if len(selected) == 0 {
			return nil
		}
		ids, _ := json.Marshal(selected)
		config = map[string]json.RawMessage{"sub_channels": ids}
	}
	overrides := map[string]map[string]int{}
	aliases := map[string]map[string]string{}
	for _, r := range rows {
		if !slices.Contains(selected, r.ConfigID) {
			continue
		}
		id := strconv.FormatUint(r.ConfigID, 10)
		o := map[string]int{}
		if r.PriorityOverride != nil {
			o["priority"] = *r.PriorityOverride
		}
		if r.WeightOverride != nil {
			o["weight"] = *r.WeightOverride
		}
		if r.RPMLimit > 0 {
			o["rpm_limit"] = r.RPMLimit
		}
		if r.Status != 1 {
			o["status"] = 0
		}
		if len(o) > 0 {
			overrides[id] = o
		}
		settings, err := targetSettings(r)
		if err != nil {
			return err
		}
		for model, value := range settings.Mapping {
			if aliases[model] == nil {
				aliases[model] = map[string]string{}
			}
			aliases[model][id] = value
		}
	}
	config["upstream_overrides"], _ = json.Marshal(overrides)
	config["ha_model_mapping"], _ = json.Marshal(aliases)
	var err error
	meta.Config, err = json.Marshal(config)
	return err
}

// Use the same members and per-target aliases as the relay for both the
// billing preview and the explicit channel test. A preview is deterministic
// among ties; production requests still use weighted selection.
func (s *Server) v1ProbeTargets(db *gorm.DB, ch *relay.Channel, meta v1ChannelMeta, requested *uint64) (*v1ChannelConfig, []v1ChannelConfig, error) {
	raw := meta.Config
	if ch.ConfigJSON != "" && ch.ConfigJSON != "{}" {
		raw = json.RawMessage(ch.ConfigJSON)
	}
	primary, subs := s.resolveV1SubChannels(meta.PresetID, raw)
	want := derefUint64(requested)
	if len(subs) == 0 && ch.RawProviderType != v1HAGroup && meta.RawProviderType != v1HAGroup {
		if want != 0 && (primary == nil || primary.ID != want) {
			return nil, nil, errChannelConfig
		}
		return primary, nil, nil
	}
	var rows []ChannelSubTargetRow
	if err := db.Where("channel_id=? AND status<>?", ch.ID, relationDetached).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	byID := make(map[uint64]ChannelSubTargetRow, len(rows))
	for _, row := range rows {
		byID[row.ConfigID] = row
	}
	for i := range subs {
		sub := &subs[i]
		row := byID[sub.ID]
		if row.Status != 1 {
			sub.Status = 0
		}
		if row.PriorityOverride != nil {
			sub.Priority = *row.PriorityOverride
		}
	}
	slices.SortStableFunc(subs, func(a, b v1ChannelConfig) int {
		if (a.Status == 1) != (b.Status == 1) {
			if a.Status == 1 {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Priority, a.Priority)
	})
	for i := range subs {
		sub := &subs[i]
		if sub.Status != 1 || want != 0 && sub.ID != want {
			continue
		}
		row := byID[sub.ID]
		v, err := targetSettings(row)
		if err != nil {
			return nil, nil, err
		}
		if len(v.Mapping) > 0 {
			merged := ch.MappingPairs()
			if merged == nil {
				merged = map[string]string{}
			}
			maps.Copy(merged, v.Mapping)
			encoded, err := json.Marshal(merged)
			if err != nil {
				return nil, nil, err
			}
			ch.ModelMapping = string(encoded)
		}
		return sub, subs, nil
	}
	return nil, subs, errChannelConfig
}
