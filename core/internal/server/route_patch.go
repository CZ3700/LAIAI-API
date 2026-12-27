package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// An omitted slice leaves the membership untouched. An explicit empty slice
// detaches every live member. Keep detached rows separate from administrative
// disables (0) so re-adding a member can never enable a disabled one, and so
// an empty set cannot revive legacy CSV/default routes.
const relationDetached = -1

var errChannelConfig = errors.New("invalid channel config or unknown target")

type channelPatch struct {
	groups, models   []string
	mapping          map[string]string
	forward, billing map[string]uint64
	subs             []v1ChannelConfig
}

func patchChannelConfig(previous string, raw json.RawMessage) (string, bool, error) {
	cfg := map[string]json.RawMessage{}
	if previous != "" && previous != "null" && json.Unmarshal([]byte(previous), &cfg) != nil {
		return "", false, errChannelConfig
	}
	var supplied map[string]json.RawMessage
	if json.Unmarshal(raw, &supplied) != nil || supplied == nil {
		return "", false, errChannelConfig
	}
	_, subs := supplied["sub_channels"]
	for name, value := range supplied {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			delete(cfg, name)
		} else {
			cfg[name] = value
		}
	}
	b, err := json.Marshal(cfg)
	return string(b), subs, err
}

// The parent and every referenced preset are read on the same primary
// transaction. Unknown IDs are errors, never an implicit empty member set.
func loadChannelTargets(tx *gorm.DB, preset uint64, raw string) (*v1ChannelConfig, []v1ChannelConfig, error) {
	var cfg struct {
		IDs []uint64 `json:"sub_channels"`
	}
	if raw != "" && json.Unmarshal([]byte(raw), &cfg) != nil {
		return nil, nil, errChannelConfig
	}
	ids := compactUintIDs(cfg.IDs)
	if len(ids) != len(cfg.IDs) {
		return nil, nil, errChannelConfig
	}
	want := append([]uint64(nil), ids...)
	if preset != 0 {
		want = append(want, preset)
	}
	rows := []channelConfigRow{}
	if len(want) > 0 {
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id IN ?", want).Order("id").Find(&rows).Error; err != nil {
			return nil, nil, err
		}
	}
	byID := map[uint64]v1ChannelConfig{}
	for _, row := range rows {
		byID[row.ID] = row.toV1()
	}
	subs := make([]v1ChannelConfig, 0, len(ids))
	for _, id := range ids {
		sub, ok := byID[id]
		if !ok {
			return nil, nil, errChannelConfig
		}
		subs = append(subs, sub)
	}
	if preset > 0 {
		primary, ok := byID[preset]
		if !ok {
			return nil, nil, errChannelConfig
		}
		return &primary, subs, nil
	}
	if len(subs) > 0 {
		return &subs[0], subs, nil
	}
	return nil, subs, nil
}

func (s *Server) patchChannelRelations(tx *gorm.DB, ch *relay.Channel, p channelPatch) error {
	if ch.OwnerOrgID == 0 && p.groups != nil {
		if err := ensureGroupsExistTx(tx, p.groups); err != nil {
			return err
		}
		q := tx.Model(&relay.ChannelGroupMeta{}).Where("channel_id=? AND status=1", ch.ID)
		if len(p.groups) > 0 {
			q = q.Where("group_name NOT IN ?", p.groups)
		}
		if err := q.Update("status", relationDetached).Error; err != nil {
			return err
		}
		rows := make([]relay.ChannelGroupMeta, 0, len(p.groups))
		for _, g := range p.groups {
			rows = append(rows, relay.ChannelGroupMeta{ChannelID: ch.ID, GroupName: g, Status: 1})
		}
		if len(rows) == 0 {
			rows = append(rows, relay.ChannelGroupMeta{ChannelID: ch.ID, GroupName: "default", Status: relationDetached})
		} else if err := tx.Model(&relay.ChannelGroupMeta{}).Where("channel_id=? AND status=? AND group_name IN ?", ch.ID, relationDetached, p.groups).Update("status", 1).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
			return err
		}
	}
	if p.models != nil || p.mapping != nil || p.forward != nil || p.billing != nil {
		if err := patchChannelModels(tx, ch, p); err != nil {
			return err
		}
	}
	if p.subs != nil {
		return s.patchChannelSubs(tx, ch.ID, p.subs)
	}
	return nil
}

// Incremental edits start from the same membership as dispatch. The CSV
// supplies order and, only before normalization, the full legacy set. Keep
// manually disabled names on the form without reattaching removed rows.
func channelModelsForEdit(tx *gorm.DB, ch *relay.Channel) ([]string, error) {
	var rows []relay.ChannelModelMeta
	if err := tx.Select("model,enabled").Where("channel_id=?", ch.ID).Order("model").Find(&rows).Error; err != nil {
		return nil, err
	}
	status := make(map[string]int8, len(rows))
	for _, row := range rows {
		status[row.Model] = row.Enabled
	}
	names := make([]string, 0, len(rows))
	seen := map[string]bool{}
	for item := range strings.SplitSeq(ch.Models, ",") {
		name := strings.TrimSpace(item)
		if name == "" || seen[name] {
			continue
		}
		state, known := status[name]
		if len(rows) > 0 && (!known || state == relationDetached) {
			continue
		}
		names = append(names, name)
		seen[name] = true
	}
	for _, row := range rows {
		if row.Enabled == 1 && !seen[row.Model] {
			names = append(names, row.Model)
		}
	}
	return names, nil
}

func patchChannelModels(tx *gorm.DB, ch *relay.Channel, p channelPatch) error {
	if p.models != nil {
		q := tx.Model(&relay.ChannelModelMeta{}).Where("channel_id=? AND enabled=1", ch.ID)
		if len(p.models) > 0 {
			q = q.Where("model NOT IN ?", p.models)
		}
		if err := q.Update("enabled", relationDetached).Error; err != nil {
			return err
		}
	}
	models := p.models
	if models == nil {
		models = sortedKeys(csvSet(ch.Models))
	}
	var existing []relay.ChannelModelMeta
	if err := tx.Where("channel_id=?", ch.ID).Find(&existing).Error; err != nil {
		return err
	}
	rows := map[string]relay.ChannelModelMeta{}
	for _, row := range existing {
		rows[row.Model] = row
		// Mapping replacement also covers detached rows. Clearing a mapping
		// while the model is detached must survive a later re-attachment.
		if p.mapping != nil && row.UpstreamModel != p.mapping[row.Model] {
			if err := tx.Model(&relay.ChannelModelMeta{}).Where("channel_id=? AND model=?", ch.ID, row.Model).Update("upstream_model", p.mapping[row.Model]).Error; err != nil {
				return err
			}
		}
	}
	if p.models == nil && len(existing) > 0 {
		models = nil
		for _, row := range existing {
			if row.Enabled == 1 {
				models = append(models, row.Model)
			}
		}
	}
	if len(models) == 0 {
		return nil
	}
	var bindings []pricing.ModelRuleBinding
	if err := tx.Select("model,uid").Where("model IN ?", models).Find(&bindings).Error; err != nil && !isMissingSchemaErr(err) {
		return err
	}
	uids := map[string]uint64{}
	for _, b := range bindings {
		uids[b.Model] = b.UID
	}
	mapping := p.mapping
	if mapping == nil {
		mapping = ch.MappingPairs()
	}
	newRows := make([]relay.ChannelModelMeta, 0)
	var promote []string
	for _, m := range models {
		row, present := rows[m]
		if !present {
			newRows = append(newRows, relay.ChannelModelMeta{ChannelID: ch.ID, Model: m, ModelUID: uids[m], Enabled: 1, ResMappingJSON: "{}", UpstreamModel: strings.TrimSpace(mapping[m]), ForwardRuleID: p.forward[m], BillingRuleID: p.billing[m]})
			if p.models != nil {
				promote = append(promote, m)
			}
			continue
		}
		up := map[string]any{}
		if row.Enabled == relationDetached && p.models != nil {
			up["enabled"] = 1
			promote = append(promote, m)
		}
		if p.forward != nil && row.ForwardRuleID != p.forward[m] {
			up["forward_rule_id"] = p.forward[m]
		}
		if p.billing != nil && row.BillingRuleID != p.billing[m] {
			up["billing_rule_id"] = p.billing[m]
		}
		if len(up) > 0 {
			if err := tx.Model(&relay.ChannelModelMeta{}).Where("channel_id=? AND model=?", ch.ID, m).Updates(up).Error; err != nil {
				return err
			}
		}
	}
	if len(newRows) > 0 {
		if err := tx.Create(&newRows).Error; err != nil {
			return err
		}
	}
	return promoteChannelModelsToListedTx(tx, ch, promote)
}

func (s *Server) patchChannelSubs(tx *gorm.DB, id uint64, subs []v1ChannelConfig) error {
	var current []ChannelSubTargetRow
	if err := tx.Where("channel_id=?", id).Find(&current).Error; err != nil {
		return err
	}
	keep := map[uint64]bool{}
	keys := map[string]bool{}
	for _, sub := range subs {
		keep[sub.ID] = true
		keys[sub.APIKeyEnc] = true
	}
	var removed []uint64
	for _, old := range current {
		if !keep[old.ConfigID] && old.Status == 1 {
			removed = append(removed, old.ConfigID)
		}
	}
	if len(removed) > 0 {
		if err := tx.Model(&ChannelSubTargetRow{}).Where("channel_id=? AND config_id IN ?", id, removed).Update("status", relationDetached).Error; err != nil {
			return err
		}
		var oldKeys []string
		if err := tx.Table("channel_configs").Where("id IN ?", removed).Pluck("api_key_enc", &oldKeys).Error; err != nil {
			return err
		}
		for _, enc := range oldKeys {
			if enc == "" || keys[enc] {
				continue
			}
			if err := tx.Model(&relay.ChannelCredential{}).Where("channel_id=? AND credential_enc=? AND status=?", id, enc, relay.CredentialActive).Updates(map[string]any{"status": relay.CredentialDisabled, "disabled_reason": "sub_target_detached"}).Error; err != nil {
				return err
			}
		}
	}
	var credentials []relay.ChannelCredential
	if err := tx.Where("channel_id=?", id).Find(&credentials).Error; err != nil {
		return err
	}
	known := map[string]relay.ChannelCredential{}
	for _, c := range credentials {
		known[c.CredentialEnc] = c
	}
	for _, sub := range subs {
		row := ChannelSubTargetRow{ChannelID: id, ConfigID: sub.ID, Status: 1, ModelMappingJSON: "{}"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		if err := tx.Model(&ChannelSubTargetRow{}).Where("channel_id=? AND config_id=? AND status=?", id, sub.ID, relationDetached).Update("status", 1).Error; err != nil {
			return err
		}
		if strings.TrimSpace(sub.APIKeyEnc) == "" {
			continue
		}
		if old, ok := known[sub.APIKeyEnc]; ok {
			if old.Status == relay.CredentialDisabled && old.DisabledReason == "sub_target_detached" && sub.Status == 1 {
				if err := tx.Model(&relay.ChannelCredential{}).Where("id=? AND status=? AND disabled_reason=?", old.ID, relay.CredentialDisabled, "sub_target_detached").Updates(map[string]any{"status": relay.CredentialActive, "disabled_reason": ""}).Error; err != nil {
					return err
				}
			}
			continue
		}
		fp := "cfg-" + strconv.FormatUint(sub.ID, 10)
		if s.keyring != nil {
			if plain, err := s.keyring.Decrypt(sub.APIKeyEnc); err == nil && plain != "" {
				fp = relay.CredentialFingerprint(plain)
			}
		}
		cred := relay.ChannelCredential{ChannelID: id, CredentialEnc: sub.APIKeyEnc, Fingerprint: fp, Status: relay.CredentialActive, ModeWeight: 1}
		if sub.Status != 1 {
			cred.Status = relay.CredentialDisabled
		}
		if err := tx.Create(&cred).Error; err != nil {
			return err
		}
		known[sub.APIKeyEnc] = cred
	}
	return nil
}
