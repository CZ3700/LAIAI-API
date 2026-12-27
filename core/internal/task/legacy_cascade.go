package task

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Version-one cascades have no run revision. Use the original metadata as a
// compare-and-swap token so a late draft cannot erase another worker's intent.
func activeLegacyCascade(db *gorm.DB, t *Task) *gorm.DB {
	return db.Model(&Task{}).Where("id=? AND task_id=? AND upstream_task_id=? AND status IN ?", t.ID, t.TaskID, t.UpstreamTaskID, []string{StatusQueued, StatusRunning})
}

func saveLegacyCascade(db *gorm.DB, t *Task, meta *taskRequestMeta) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	err = requireChange(activeLegacyCascade(db, t).Where("request_meta_json=?", t.RequestMetaJSON).Update("request_meta_json", string(raw)))
	if err == nil {
		t.RequestMetaJSON = string(raw)
	}
	return err
}

func lockLegacyCascade(tx *gorm.DB, t *Task) (*Task, error) {
	var current Task
	err := activeLegacyCascade(tx, t).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errStaleRun
	}
	return &current, err
}

// Register cancellation before the legacy DELETE can block. Once enhancement
// has started the draft ID no longer names the operation being reconciled.
func (s *Service) markLegacyCascadeCancel(ctx context.Context, t *Task) (bool, error) {
	var active bool
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, err := lockLegacyCascade(tx, t)
		if err != nil {
			return err
		}
		meta := parseTaskRequestMeta(current.RequestMetaJSON)
		cm := meta.Cascade
		if cm == nil || cm.SkipS2 {
			return errStaleRun
		}
		active = cm.Stage == 2
		if !cm.S2CancelPending {
			cm.S2CancelPending = true
			if err := saveLegacyCascade(tx, current, meta); err != nil {
				return err
			}
		}
		*t = *current
		return nil
	})
	if err == nil && active {
		t.restoreLegacyPhase()
	}
	return active, err
}

func (cm *cascadeTaskMeta) clearEnhancer() {
	cm.S2ChannelID, cm.S2ConfigID, cm.S2CredentialID = 0, 0, 0
	cm.S2TaskID, cm.S2Provider, cm.S2DispatchID, cm.S2RouteEnc = "", "", "", ""
	cm.S2SubmittedAt = 0
}

// A cancellation can race the HTTP response. Merge it under the task lock
// before recording a definite refusal. Only a proven refusal can allow retry.
func (s *Service) rejectLegacyEnhancement(t *Task, dispatch string, retry bool) {
	var terminal *Task
	var rejected *cascadeTaskMeta
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		current, err := lockLegacyCascade(tx, t)
		if err != nil {
			return err
		}
		meta := parseTaskRequestMeta(current.RequestMetaJSON)
		cm := meta.Cascade
		if cm == nil || cm.Stage != 2 || cm.S2DispatchID != dispatch || cm.S2TaskID != "" || cm.S2Declined {
			return errStaleRun
		}
		if retry && !cm.S2CancelPending && cm.S2ResubmitCount < maxCascadeS2Resubmit {
			cm.S2ResubmitCount++
			cm.Stage = 1
			cm.clearEnhancer()
		} else {
			cm.S2Declined = true
			terminal, rejected = current, cm
		}
		return saveLegacyCascade(tx, current, meta)
	})
	if err != nil {
		if !errors.Is(err, errStaleRun) {
			s.Log.Warn("legacy enhancement refusal pending", "task", t.TaskID)
		}
		return
	}
	if terminal != nil {
		s.settleLegacyDecline(terminal, rejected)
	}
}

func (s *Service) settleLegacyDecline(t *Task, cm *cascadeTaskMeta) {
	if cm.S2CancelPending {
		s.settleCancel(t, "cancelled before enhancement")
		return
	}
	s.settleFailure(t, "cascade enhancement not accepted", false)
}

func (s *Service) legacyEnhancementScope(tx *gorm.DB, t *Task, cm *cascadeTaskMeta) (string, error) {
	if cm.S2RouteEnc != "" {
		raw, err := s.Keyring.Decrypt(cm.S2RouteEnc)
		var snap routeSnapshot
		if err != nil || json.Unmarshal([]byte(raw), &snap) != nil || snap.AccountScope == "" {
			return "", errUnavailable
		}
		return snap.AccountScope, nil
	}
	// Historical tasks predate the snapshot. Only their pinned account can
	// establish a distinct namespace for an otherwise identical receipt.
	target := Task{OrgID: t.OrgID, ChannelID: cm.S2ChannelID, ChannelConfigID: cm.S2ConfigID, CredentialID: cm.S2CredentialID, Model: cm.S2Model}
	return s.legacyScope(tx, &target)
}

// Pre-migration enhancements kept their ID in private metadata. Include them
// until the first successful read installs an authoritative owner row.
func (s *Service) checkHistoricalEnhancers(tx *gorm.DB, t *Task, key taskRemoteOwner) error {
	if key.Provider != "volcengine_media_enhance" || tx.Dialector.Name() != "postgres" {
		return nil
	}
	var rows []Task
	err := tx.Select("id,task_id,org_id,request_meta_json").
		Where(`workflow_version=1 AND id<>? AND request_meta_json LIKE '%"s2_task_id"%'
     AND NOT EXISTS (SELECT 1 FROM task_remote_owners b WHERE b.task_id=tasks.task_id AND b.stage=2)`, t.ID).Find(&rows).Error
	if err != nil {
		return err
	}
	for i := range rows {
		cm := parseTaskRequestMeta(rows[i].RequestMetaJSON).Cascade
		if cm == nil || cm.S2TaskID != key.UpstreamID {
			continue
		}
		scope, err := s.legacyEnhancementScope(tx, &rows[i], cm)
		if err != nil || scope == key.AccountScope {
			return errRemoteConflict
		}
	}
	return nil
}

// The owner insert and the local ID are one transaction, with a savepoint
// around the latter. Recovery writes only the recorded ID, never another POST.
func (s *Service) bindLegacyEnhancement(ctx context.Context, t *Task, meta *taskRequestMeta, id string) error {
	var saved *Task
	var observed *taskRequestMeta
	var pending, conflict bool
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := lockLegacyCascade(tx, t)
		if err != nil {
			return err
		}
		fresh := parseTaskRequestMeta(row.RequestMetaJSON)
		cm := fresh.Cascade
		if cm == nil || cm.Stage != 2 || cm.S2Declined || cm.S2DispatchID != meta.Cascade.S2DispatchID || cm.S2ChannelID != meta.Cascade.S2ChannelID {
			return errStaleRun
		}
		if cm.S2TaskID != "" {
			if id != "" && cm.S2TaskID != id {
				return errRemoteConflict
			}
			id = cm.S2TaskID
		}
		scope, err := s.legacyEnhancementScope(tx, row, cm)
		if err != nil {
			return err
		}
		if cm.S2Provider == "" {
			cm.S2Provider = "volcengine_media_enhance"
		}
		if id == "" {
			if tx.Dialector.Name() != "postgres" {
				return errUnavailable
			}
			var owner taskRemoteOwner
			if err := tx.Where("task_id=? AND stage=2 AND account_scope=? AND provider=?", row.TaskID, scope, cm.S2Provider).Take(&owner).Error; err != nil {
				return err
			}
			id = owner.UpstreamID
		}
		key := taskRemoteOwner{Provider: cm.S2Provider, AccountScope: scope, Operation: "tasks", UpstreamID: id, TaskID: row.TaskID, Stage: 2, Attempt: cm.S2ResubmitCount + 1}
		// A historical collision is found after the unique insert. Roll
		// back just the attempted claim, then preserve a private fingerprint.
		err = tx.Transaction(func(inner *gorm.DB) error { return s.claimRemote(inner, row, key) })
		if errors.Is(err, errRemoteConflict) {
			fresh.ConflictHash = digest(id)
			if err := saveLegacyCascade(tx, row, fresh); err != nil {
				return err
			}
			saved, observed, conflict = row, fresh, true
			return nil
		}
		if err != nil {
			return err
		}
		if cm.S2DispatchID == "" {
			cm.S2DispatchID = randHex(16)
		}
		cm.S2TaskID = id
		if err := tx.Transaction(func(inner *gorm.DB) error { return saveLegacyCascade(inner, row, fresh) }); err != nil {
			pending = true
			return nil
		}
		saved, observed = row, fresh
		return nil
	})
	if err != nil {
		return err
	}
	if pending {
		return errUnavailable
	}
	*t = *saved
	*meta.Cascade = *observed.Cascade
	if conflict {
		return errRemoteConflict
	}
	return nil
}

func (s *Service) startLegacyEnhancement(ctx context.Context, t *Task, meta *taskRequestMeta, ch *relay.Channel, credID uint64, credential string) error {
	cfg, err := s.policy(ctx)
	if err != nil {
		return err
	}
	cm := meta.Cascade
	cm.S2RouteEnc, _, err = s.snapshotRoute(ch, buildCascadeS2Forward(cm), accountScope(cfg, ch, credential), credential)
	if err != nil {
		return err
	}
	cm.Stage, cm.S2DispatchID, cm.S2SubmittedAt = 2, randHex(16), s.Now().Unix()
	cm.S2ChannelID, cm.S2ConfigID, cm.S2CredentialID, cm.S2Provider = ch.ID, ch.SelectedConfigID, credID, ch.Provider
	return saveLegacyCascade(s.DB.WithContext(ctx), t, meta)
}
