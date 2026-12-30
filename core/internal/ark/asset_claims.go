package ark

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type assetClaim struct {
	ID, OrgID                                                              uint64
	Namespace, TargetScope, PluginNS, Source, Kind, ContentHash, AssetType string
	BindingID                                                              int64
	CanDelete                                                              bool
	RemoteID, GroupID, State, DispatchID, ReasonCode                       string
	MappingID                                                              *uint64
	LeaseEpoch                                                             uint64
	LeaseUntil                                                             *time.Time
	LastUsedAt, ExpiresAt, NextDue                                         time.Time
}

type assetConversion struct {
	db       *gorm.DB
	endpoint *assetEndpoint
	opts     ConvertRequestOptions
}

func assetChanged(res *gorm.DB) error {
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errAssetUnavailable
	}
	return nil
}

// Lock the reservation before any claim or reference. A task lease can
// expire while waiting for either row. Recheck the database clock before
// committing, so a late dispatch intent rolls back before external I/O.
func (c *assetConversion) withTaskOwner(ctx context.Context, apply func(*gorm.DB) error) error {
	return c.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := assetChanged(tx.Exec(`SELECT task_id FROM task_runs WHERE task_id=? AND org_id=? AND lease_epoch=?
        AND phase='reserved' AND lease_until>clock_timestamp() AND bind_deadline>clock_timestamp() FOR SHARE`, c.opts.TaskID, c.opts.OrgID, c.opts.TaskEpoch)); err != nil {
			return err
		}
		if err := apply(tx); err != nil {
			return err
		}
		// The shared lock still fences changes to the owner, phase and epoch.
		// The binding deadline is no later than the absolute task deadline.
		return assetChanged(tx.Exec("SELECT task_id FROM task_runs WHERE task_id=? AND lease_until>clock_timestamp() AND bind_deadline>clock_timestamp()", c.opts.TaskID))
	})
}

func ownedAsset(tx *gorm.DB, row *assetClaim) *gorm.DB {
	return tx.Model(&assetClaim{}).Where(`id=(
     WITH held AS MATERIALIZED (
         SELECT id,lease_until FROM asset_claims
         WHERE id=? AND org_id=? AND lease_epoch=? FOR UPDATE
     ) SELECT id FROM held WHERE lease_until>clock_timestamp()
 )`, row.ID, row.OrgID, row.LeaseEpoch)
}

func (c *assetConversion) reference(tx *gorm.DB, row *assetClaim) error {
	if row.Kind == "group" {
		return nil
	}
	if err := assetChanged(tx.Model(&assetClaim{}).Where(`id=? AND org_id=? AND state='ready' AND EXISTS (
		SELECT 1 FROM plugin_assets p WHERE p.id=asset_claims.mapping_id AND p.org_id=asset_claims.org_id
		  AND p.asset_id=asset_claims.remote_id AND p.plugin_ns=asset_claims.plugin_ns AND p.source=asset_claims.source)`, row.ID, c.opts.OrgID).
		Updates(map[string]any{"last_used_at": gorm.Expr("clock_timestamp()"), "expires_at": gorm.Expr("clock_timestamp()+interval '7 days'")})); err != nil {
		return err
	}
	return tx.Exec(`INSERT INTO task_asset_refs(task_id,claim_id) VALUES(?,?) ON CONFLICT(task_id,claim_id) DO NOTHING`, c.opts.TaskID, row.ID).Error
}

// A dispatching lease can expire, but its POST may have reached the provider.
// Only an undispatched reservation or a known remote ID can be taken over.
func (c *assetConversion) acquire(ctx context.Context, kind, groupID, content, assetType string) (*assetClaim, error) {
	p, o := c.endpoint, c.opts
	for {
		var row assetClaim
		var wait, unknown bool
		err := c.withTaskOwner(ctx, func(tx *gorm.DB) error {
			created := tx.Raw(`INSERT INTO asset_claims(org_id,namespace,target_scope,plugin_ns,source,kind,content_hash,asset_type,
                    binding_id,can_delete,group_id,state,lease_until)
                VALUES(?,?,?,?,?,?,?,?,?,?,?,'reserved',clock_timestamp()+interval '3 minutes')
                ON CONFLICT DO NOTHING RETURNING *`, o.OrgID, p.namespace, p.targetScope, p.ns, p.source, kind, content, assetType, p.bindingID, p.canDelete, groupID).Scan(&row)
			if created.Error != nil || created.RowsAffected == 1 {
				return created.Error
			}
			var expired bool
			found := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(`org_id=? AND namespace=? AND source=? AND kind=? AND content_hash=?
                    AND state NOT IN ('deleted','rejected')`, o.OrgID, p.namespace, p.source, kind, content).Take(&row)
			if errors.Is(found.Error, gorm.ErrRecordNotFound) {
				wait = true
				return nil
			}
			if found.Error != nil {
				return found.Error
			}
			switch row.State {
			case "ready":
				return c.reference(tx, &row)
			case "confirming":
				return errAssetUnknown
			case "delete_pending", "deleting":
				return errAssetUnavailable
			}
			if err := tx.Raw("SELECT lease_until IS NULL OR lease_until<=clock_timestamp() FROM asset_claims WHERE id=?", row.ID).Scan(&expired).Error; err != nil {
				return err
			}
			if !expired {
				wait = true
				return nil
			}
			if row.State == "dispatching" {
				unknown = true
				return assetChanged(tx.Model(&assetClaim{}).Where("id=? AND state='dispatching'", row.ID).
					Updates(map[string]any{"state": "confirming", "reason_code": "acceptance_unknown", "lease_until": nil}))
			}
			if row.State != "reserved" && row.State != "checking" {
				return errAssetUnavailable
			}
			row.LeaseEpoch++
			return assetChanged(tx.Model(&assetClaim{}).Where("id=?", row.ID).Updates(map[string]any{
				"lease_epoch": row.LeaseEpoch, "lease_until": gorm.Expr("clock_timestamp()+interval '3 minutes'")}))
		})
		if err != nil {
			return nil, err
		}
		if unknown {
			return nil, errAssetUnknown
		}
		if !wait {
			return &row, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
}

func (c *assetConversion) dispatch(ctx context.Context, row *assetClaim, t MediaConvertTarget) error {
	row.DispatchID = idgen.NewTaskLogID()
	err := c.withTaskOwner(ctx, func(tx *gorm.DB) error {
		// Persist the task that owns this POST alongside the intent. Shared
		// consumers acquire a ready reference without inheriting this intent.
		return assetChanged(ownedAsset(tx, row).Where("state='reserved'").
			Updates(map[string]any{"state": "dispatching", "dispatch_id": row.DispatchID, "dispatch_task_id": c.opts.TaskID}))
	})
	if err != nil {
		return err
	}
	id, sendErr := c.endpoint.create(ctx, row.Kind, row.GroupID, t, c.opts.AssetModeration)
	// The caller may have disconnected. Persist receipt or uncertainty with
	// a short detached transaction and never retry a POST on missing evidence.
	backfill, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	state, reason := "checking", ""
	if sendErr != nil {
		state, reason = "confirming", "acceptance_unknown"
		if errors.Is(sendErr, errAssetRejected) {
			state, reason = "rejected", "provider_rejected"
		}
	} else if row.Kind == "group" {
		state = "ready"
	}
	updates := map[string]any{"remote_id": id, "state": state, "reason_code": reason}
	if state != "checking" {
		updates["lease_until"] = nil
	}
	res := ownedAsset(c.db.WithContext(backfill), row).Where("state='dispatching' AND dispatch_id=? AND dispatch_task_id=?", row.DispatchID, c.opts.TaskID).Updates(updates)
	if err := assetChanged(res); err != nil {
		return errAssetUnknown
	}
	row.RemoteID, row.State = id, state
	return sendErr
}

func (c *assetConversion) convertOne(ctx context.Context, t MediaConvertTarget, group string) (string, error) {
	signature, err := conversionFingerprint(ctx, t, c.opts.AllowPrivateFetch)
	if err != nil {
		return "", err
	}
	if c.opts.DisableReuse {
		signature = hashParts(signature, c.opts.TaskID)
	}
	row, err := c.acquire(ctx, "asset", group, signature, t.AssetType)
	if err != nil {
		return "", err
	}
	if row.State == "ready" {
		return row.RemoteID, nil
	}
	if row.State == "reserved" {
		if err := c.dispatch(ctx, row, t); err != nil {
			return "", err
		}
	}
	if row.State != "checking" || row.RemoteID == "" {
		return "", errAssetUnknown
	}
	if err := c.endpoint.ready(ctx, row.RemoteID, c.opts.PollInterval); err != nil {
		backfill, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		updates := map[string]any{"lease_until": nil, "reason_code": "checking_pending"}
		if errors.Is(err, errAssetRejected) {
			updates["state"] = "rejected"
			updates["reason_code"] = "rejected"
		}
		_ = ownedAsset(c.db.WithContext(backfill), row).Where("state='checking'").Updates(updates).Error
		return "", err
	}
	err = c.withTaskOwner(ctx, func(tx *gorm.DB) error {
		if err := assetChanged(ownedAsset(tx, row).Where("state='checking' AND remote_id=?", row.RemoteID).
			Updates(map[string]any{"state": "ready", "lease_until": nil, "reason_code": ""})); err != nil {
			return err
		}
		mapping := PluginAsset{OrgID: c.opts.OrgID, UserID: c.opts.UserID, AssetType: strings.ToLower(t.AssetType),
			Source: row.Source, Status: "approved", FileName: "relay-" + strings.ToLower(t.AssetType),
			AssetID: row.RemoteID, GroupID: row.GroupID, ContentHash: signature, PluginNS: row.PluginNS, Category: "转换素材", StorageProvider: "tos"}
		if err := tx.Create(&mapping).Error; err != nil {
			return err
		}
		if err := assetChanged(tx.Model(&assetClaim{}).Where("id=?", row.ID).Update("mapping_id", mapping.ID)); err != nil {
			return err
		}
		return c.reference(tx, row)
	})
	return row.RemoteID, err
}

func (c *assetConversion) existing(ctx context.Context, ref string) error {
	return c.withTaskOwner(ctx, func(tx *gorm.DB) error {
		var row assetClaim
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("org_id=? AND namespace=? AND kind='asset' AND state='ready' AND remote_id=?",
			c.opts.OrgID, c.endpoint.namespace, NormalizeArkAssetID(ref)).Take(&row).Error
		if err != nil {
			return errAssetOwner
		}
		return c.reference(tx, &row)
	})
}

func convertClaimedAssets(ctx context.Context, db *gorm.DB, httpClient *http.Client, kr *crypto.Keyring, opts ConvertRequestOptions, targets []MediaConvertTarget, body map[string]any) ([]string, error) {
	if opts.TaskID == "" || opts.TaskEpoch == 0 || opts.OrgID == 0 || opts.DispatchScope == "" {
		return nil, errAssetOwner
	}
	assets := forward.AssetReferences(body)
	if len(targets) == 0 && len(assets) == 0 {
		return nil, nil
	}
	endpoint, err := loadAssetEndpoint(db.WithContext(ctx), httpClient, kr, opts)
	if err != nil {
		return nil, err
	}
	c := assetConversion{db: db, endpoint: endpoint, opts: opts}
	for _, ref := range assets {
		if err := c.existing(ctx, ref); err != nil {
			return nil, err
		}
	}
	if len(targets) == 0 {
		return nil, nil
	}
	group, err := c.acquire(ctx, "group", "", hashParts("group"), "group")
	if err != nil {
		return nil, err
	}
	if group.State == "reserved" {
		if err := c.dispatch(ctx, group, MediaConvertTarget{}); err != nil {
			return nil, err
		}
	}
	if group.State != "ready" || group.RemoteID == "" {
		return nil, errAssetUnknown
	}
	// A failed sibling must not cancel an in-flight receipt or a readiness
	// write. Only apply results to the body after all independent items finish.
	ids := make([]string, len(targets))
	var workers errgroup.Group
	workers.SetLimit(8)
	for i, tgt := range targets {
		workers.Go(func() error {
			id, err := c.convertOne(ctx, tgt, group.RemoteID)
			if err == nil {
				ids[i] = id
			}
			return err
		})
	}
	if err := workers.Wait(); err != nil {
		if errors.Is(err, errAssetRejected) || errors.Is(err, errAssetUnknown) {
			return nil, err
		}
		return nil, errAssetUnavailable
	}
	for i, tgt := range targets {
		applyConvertedAssetToTarget(body, tgt, ids[i])
	}
	return []string{fmt.Sprintf("converted=%d", len(ids))}, nil
}

// ManagedAsset reports whether mutation must stay on the claimed-asset
// cleanup path. API-proxy deletions must not bypass the reference lease.
func ManagedAsset(db *gorm.DB, pluginNS, kind, remote string) (bool, error) {
	if db.Dialector.Name() != "postgres" {
		return false, nil
	}
	var held bool
	err := db.Raw(`SELECT EXISTS (SELECT 1 FROM asset_claims WHERE plugin_ns=? AND kind=? AND remote_id=?
		AND state NOT IN ('deleted','rejected'))`, pluginNS, kind, NormalizeArkAssetID(remote)).Scan(&held).Error
	return held, err
}
