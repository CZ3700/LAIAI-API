package ark

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/laiai/laiai-next/core/internal/crypto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Delete only mappings for which the platform can prove provenance. Legacy
// objects with missing ownership or external management have no delete rights.
func claimExpiredAsset(db *gorm.DB, hours int) (*assetClaim, error) {
	var row assetClaim
	err := db.Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where(`kind='asset' AND next_due<=clock_timestamp() AND
                ((state='ready' AND expires_at<=clock_timestamp() AND last_used_at<=clock_timestamp()-?*interval '1 hour')
                 OR state='delete_pending' OR (state='deleting' AND lease_until<=clock_timestamp()))
                AND NOT EXISTS(SELECT 1 FROM task_asset_refs ref WHERE ref.claim_id=asset_claims.id AND ref.released_at IS NULL)`, hours).
			Order("next_due,id").Take(&row).Error
		if err != nil {
			return err
		}
		// Recheck after locking. A concurrent acquire might have inserted the
		// reference after this transaction's first statement took its snapshot.
		var refs int64
		if err := tx.Table("task_asset_refs").Where("claim_id=? AND released_at IS NULL", row.ID).Count(&refs).Error; err != nil {
			return err
		}
		if refs > 0 {
			return gorm.ErrRecordNotFound
		}
		if row.MappingID == nil || row.RemoteID == "" {
			return errAssetOwner
		}
		var mapping PluginAsset
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id=? AND org_id=? AND source=? AND asset_id=? AND plugin_ns=?", *row.MappingID, row.OrgID, row.Source, row.RemoteID, row.PluginNS).Take(&mapping).Error; err != nil {
			return errAssetOwner
		}
		if err := tx.Model(&PluginAsset{}).Where("id<>? AND asset_id=? AND plugin_ns=?", *row.MappingID, row.RemoteID, row.PluginNS).Count(&refs).Error; err != nil {
			return err
		}
		if refs > 0 {
			row.CanDelete = false
		}
		row.LeaseEpoch++
		return assetChanged(tx.Model(&assetClaim{}).Where("id=?", row.ID).Updates(map[string]any{
			"state": "deleting", "lease_epoch": row.LeaseEpoch, "lease_until": gorm.Expr("clock_timestamp()+interval '2 minutes'")}))
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

func finishAssetDeletion(db *gorm.DB, row *assetClaim, deleteErr error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		q := ownedAsset(tx, row).Where("state='deleting' AND remote_id=?", row.RemoteID)
		if deleteErr != nil {
			return assetChanged(q.Updates(map[string]any{"state": "delete_pending", "lease_until": nil,
				"reason_code": "delete_unconfirmed", "next_due": gorm.Expr("clock_timestamp()+interval '5 minutes'")}))
		}
		if err := assetChanged(q.Updates(map[string]any{"state": "deleted", "lease_until": nil, "reason_code": ""})); err != nil {
			return err
		}
		return assetChanged(tx.Where("id=? AND org_id=? AND asset_id=? AND plugin_ns=?", *row.MappingID, row.OrgID, row.RemoteID, row.PluginNS).Delete(&PluginAsset{}))
	})
}

func cleanupClaimedAssets(ctx context.Context, db *gorm.DB, kr *crypto.Keyring, hours int, client *http.Client) (int, error) {
	db = db.WithContext(ctx)
	var policy struct{ Value string }
	err := db.Table("ext_settings").Select("value").Where("name='media.workflow'").Take(&policy).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, err
	}
	if err == nil {
		var flags struct {
			Paused bool `json:"pause_asset_cleanup"`
		}
		if json.Unmarshal([]byte(policy.Value), &flags) != nil {
			return 0, errAssetUnavailable
		}
		if flags.Paused {
			return 0, nil
		}
	}
	deleted := 0
	var lastErr error
	for i := 0; i < 200; i++ {
		row, err := claimExpiredAsset(db, hours)
		if err != nil {
			return deleted, err
		}
		if row == nil {
			break
		}
		var deleteErr error
		if row.CanDelete {
			endpoint, err := loadAssetEndpoint(db, client, kr, ConvertRequestOptions{AssetConvert: true, AssetConvertNS: row.PluginNS, AllowPrivateFetch: client != nil})
			if err != nil || !endpoint.canDelete || endpoint.source != row.Source || endpoint.targetScope != row.TargetScope {
				deleteErr = errAssetOwner
			} else {
				paceErr := RunDeleteAssetPaced(ctx, DefaultDeleteAssetGap, func(ctx context.Context) {
					_, deleteErr = endpoint.call(ctx, "DeleteAsset", map[string]any{"Id": row.RemoteID})
				})
				if paceErr != nil {
					deleteErr = paceErr
				}
			}
		}
		if err := finishAssetDeletion(db, row, deleteErr); err != nil {
			return deleted, err
		}
		if deleteErr != nil {
			lastErr = deleteErr
			continue
		}
		deleted++
	}
	return deleted, lastErr
}
