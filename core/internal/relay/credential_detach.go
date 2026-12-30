package relay

import (
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only the host channel is being deleted. Preserve a separately managed
// preset and its encrypted source, and leave it under the original lease.
// All changes run inside the caller's deletion transaction.
func detachChannelCredentials(tx *gorm.DB, target CredentialTarget) error {
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
		Where("id = ? AND owner_org_id = ?", target.ChannelID, target.OwnerOrgID).Take(&Channel{}).Error; err != nil {
		return err
	}
	scope := func() *gorm.DB {
		return tx.Model(&credentialLease{}).Where("live_channel_id = ? AND owner_org_id = ?", target.ChannelID, target.OwnerOrgID)
	}
	var slots []credentialLease
	if err := scope().Where("config_id > 0").Order("config_id").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&slots).Error; err != nil {
		return err
	}
	for _, slot := range slots {
		if err := slot.detachConfig(tx); err != nil {
			return err
		}
	}
	// Ordinary channel and child-key material has no independent owner.
	return scope().Delete(&credentialLease{}).Error
}

func (slot credentialLease) detachConfig(tx *gorm.DB) error {
	var source struct{ APIKeyEnc string }
	err := tx.Table("channel_configs").Clauses(clause.Locking{Strength: "UPDATE"}).Select("api_key_enc").
		Where("id = ?", slot.ConfigID).Take(&source).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && slot.State == "revoked" {
		return nil
	}
	if err != nil {
		return err
	}
	if slot.OwnerOrgID != 0 || source.APIKeyEnc != slot.CredentialEnc {
		return ErrCredentialReferenced
	}
	if err := slot.requireUnreferencedConfig(tx); err != nil {
		return err
	}
	if err := tx.Table("channel_configs").Where("id = ?", slot.ConfigID).Update("status", 0).Error; err != nil {
		return err
	}
	state := "paused"
	if slot.State == "revoked" {
		state = "revoked"
	}
	res := slot.query(tx.Model(&credentialLease{})).Where("version = ? AND live_channel_id = ?", slot.Version, slot.ChannelID).
		Updates(map[string]any{"live_channel_id": nil, "state": state, "version": gorm.Expr("version + 1"), "lease_owner": "", "lease_until": 0, "refresh_at": 0})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrCredentialConflict
	}
	return nil
}

func (slot credentialLease) requireUnreferencedConfig(tx *gorm.DB) error {
	now, err := NewCredentialManager(tx, nil).clock(tx)
	if err != nil {
		return err
	}
	checks := []struct {
		table, where string
		args         []any
	}{
		{"channel_sub_targets", "config_id = ? AND channel_id <> ?", []any{slot.ConfigID, slot.ChannelID}},
		{"channels", "preset_id = ? AND id <> ?", []any{slot.ConfigID, slot.ChannelID}},
		{"tasks", "channel_config_id = ? AND (status NOT IN ('succeeded','failed','cancelled','canceled') OR (status = 'succeeded' AND result_ref <> ''))", []any{slot.ConfigID}},
		{"adapter_bindings", "config_id = ? AND digest <> ''", []any{slot.ConfigID}},
		{"adapter_references", "config_id = ? AND expires_at > ?", []any{slot.ConfigID, now}},
		{"upstream_asset_bindings", "channel_config_id = ?", []any{slot.ConfigID}},
	}
	for _, check := range checks {
		if tx.Dialector.Name() == "sqlite" && !tx.Migrator().HasTable(check.table) {
			continue
		}
		var refs int64
		if err := tx.Table(check.table).Where(check.where, check.args...).Count(&refs).Error; err != nil {
			return err
		}
		if refs != 0 {
			return ErrCredentialReferenced
		}
	}
	return nil
}
