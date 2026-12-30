package task

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A stage has one remote identity even if its callback and HTTP acknowledgement
// arrive on different gateways. Never erase stage 1 when a cascade advances.
type taskRemoteOwner struct {
	Provider, AccountScope, Operation, UpstreamID string
	TaskID                                        string
	Stage, Attempt                                int
}

// A private conflict carries enough information to validate a vendor-declared
// duplicate. Error text must never contain any other task's identity.
type remoteConflict struct{ owner *Task }

func (*remoteConflict) Error() string { return errRemoteConflict.Error() }
func (*remoteConflict) Unwrap() error { return errRemoteConflict }

func remoteProvider(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "ark", "modelark", "atp_video":
		return "volcengine"
	case "ali", "wan":
		return "dashscope"
	default:
		return name
	}
}

func (s *Service) pinLegacyIdentity(raw, hash string, p mediaPolicy, ch *relay.Channel, credential string) (string, error) {
	m := parseTaskRequestMeta(raw)
	m.RequestHash, m.AccountScope = hash, accountScope(p, ch, credential)
	route, _, err := s.snapshotRoute(ch, nil, m.AccountScope, credential)
	if err != nil {
		return "", errUnavailable
	}
	m.LegacyRouteEnc = route
	b, err := json.Marshal(m)
	return string(b), err
}

// Pre-rollout records have no scope snapshot. Resolve only their original
// credential, with all reads on the binding transaction. An unavailable
// historical account cannot prove that the same remote ID is safe to reuse.
func (s *Service) legacyScope(tx *gorm.DB, t *Task) (string, error) {
	if scope := parseTaskRequestMeta(t.RequestMetaJSON).AccountScope; scope != "" {
		return scope, nil
	}
	legacy := &Service{DB: tx, Keyring: s.Keyring}
	policy, err := legacy.policy(tx.Statement.Context)
	if err != nil {
		return "", err
	}
	ch, err := relay.LoadChannelForID(tx, t.ChannelID)
	if err != nil {
		return "", err
	}
	if t.ChannelConfigID != 0 {
		relay.HydrateChannelConfig(tx, ch, t.ChannelConfigID)
		if ns := policy.AccountScopes[t.ChannelConfigID]; ns != "" {
			return digest("account:" + ns), nil
		}
	}
	id, enc, ok := legacy.credentialForContinuation(tx.Statement.Context, ch, t.OrgID, t.CredentialID, t.Model)
	if !ok || s.Keyring == nil {
		return "", errUnavailable
	}
	key, err := s.openTaskCredential(ch, id, enc)
	if err != nil || key == "" {
		return "", errUnavailable
	}
	return accountScope(policy, ch, key), nil
}

// 一些供应商用整数表示 ID。按十进制原文读取，避免相邻大整数在 float64 中变成同一任务。
func providerScalarID(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", true
	}
	if raw[0] == '"' {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return "", false
		}
		return value, true
	}
	for _, b := range raw {
		if b < '0' || b > '9' {
			return "", false
		}
	}
	return string(raw), true
}

func validRemoteID(id string) bool {
	return strings.TrimSpace(id) != "" && len(id) <= 512 && !strings.ContainsAny(id, "\x00\r\n")
}

// Call only while holding the submitting task's row lock. PostgreSQL serializes
// contenders on the remote primary key (never on a preflight SELECT). The
// second unique key fences a late, different ID for an already observed stage.
func (s *Service) claimRemote(tx *gorm.DB, t *Task, key taskRemoteOwner) error {
	if !validRemoteID(key.UpstreamID) {
		return errRemoteConflict
	}
	key.Provider = remoteProvider(key.Provider)
	if key.Provider == "kling" {
		// Prefixes are local routing metadata, not part of the provider's ID.
		// Historical callbacks may have been stored without a prefix.
		key.UpstreamID = bareKlingID(key.UpstreamID)
		if !validRemoteID(key.UpstreamID) {
			return errRemoteConflict
		}
	}
	pg := tx.Dialector.Name() == "postgres"
	if pg {
		insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&key)
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 0 {
			var current taskRemoteOwner
			err := tx.Where("provider=? AND account_scope=? AND operation=? AND upstream_id=?", key.Provider, key.AccountScope, key.Operation, key.UpstreamID).Take(&current).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errRemoteConflict
			}
			if err != nil {
				return err
			}
			if current.TaskID == key.TaskID && current.Stage == key.Stage && current.Attempt == key.Attempt {
				return nil
			}
			var owner Task
			if current.TaskID != t.TaskID && tx.Where("task_id=? AND upstream_task_id=?", current.TaskID, key.UpstreamID).Take(&owner).Error == nil {
				return &remoteConflict{&owner}
			}
			return errRemoteConflict
		}
	}
	// All post-migration writers already participate in the unique insert.
	// Include older v1 tasks for which no owner row could be backfilled in SQL.
	ids := []string{key.UpstreamID}
	if key.Provider == "kling" {
		ids = append(ids, klingEncodeTaskID(klingActionImage2Video, key.UpstreamID), klingEncodeTaskID(klingActionText2Video, key.UpstreamID))
	}
	q := tx.Where("upstream_task_id IN ? AND id<>?", ids, t.ID)
	if pg {
		q = q.Where("workflow_version=1 AND upstream_task_id<>''")
	}
	var historical []Task
	if err := q.Find(&historical).Error; err != nil {
		return err
	}
	for i := range historical {
		prior := &historical[i]
		if remoteProvider(prior.Provider) != key.Provider {
			continue
		}
		scope, err := s.legacyScope(tx, prior)
		if err != nil {
			return errRemoteConflict
		}
		if scope == key.AccountScope {
			return &remoteConflict{prior}
		}
	}
	return s.checkHistoricalEnhancers(tx, t, key)
}

func (s *Service) duplicateTask(t *Task, id string, marked bool, cause error) *Task {
	var collision *remoteConflict
	if !marked || !errors.As(cause, &collision) {
		return nil
	}
	previous := collision.owner
	if previous == nil || previous.TaskID == t.TaskID || previous.OrgID != t.OrgID || previous.APIKeyID != t.APIKeyID {
		return nil
	}
	hash := func(t *Task) string {
		meta := parseTaskRequestMeta(t.RequestMetaJSON)
		if meta.CreatedWithKey {
			return ""
		}
		if t.run == nil {
			return meta.RequestHash
		}
		if t.run.IdempotencyKey != nil {
			return ""
		}
		return t.run.RequestHash
	}
	request := hash(t)
	if request == "" {
		return nil
	}
	// The conflict transaction has ended. Do not combine the row from
	// that transaction with the current run or an unrelated submission.
	ctx := context.Background()
	owner, err := readTaskSnapshot(ctx, s, func(view *Service) (*Task, error) {
		q := view.DB.Where("id=? AND task_id=? AND org_id=? AND api_key_id=?", previous.ID, previous.TaskID, t.OrgID, t.APIKeyID)
		owner, err := view.taskWithRun(ctx, q)
		if err != nil {
			return nil, err
		}
		if owner.Model != t.Model || owner.Action != t.Action || owner.UpstreamTaskID != id ||
			owner.Status == StatusFailed || owner.Status == StatusCancelled || request != hash(owner) {
			return nil, errRemoteConflict
		}
		if err := view.loadCustomerView(ctx, owner, nil); err != nil {
			return nil, err
		}
		return owner, nil
	})
	if err != nil {
		return nil
	}
	return owner
}

// A legacy refusal must outlive a failed refund, even when the vendor
// supplied no ID. The pointer distinguishes an omitted ID in a definitive
// refusal from an ordinary unbound submission. Never displace a verified
// owner awaiting local backfill.
func (s *Service) recordLegacyRejection(t *Task) error {
	var updated string
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		current, err := lockLegacyTask(tx, t)
		if err != nil {
			return err
		}
		if current.WorkflowVersion == 2 || current.UpstreamTaskID != "" || current.RequestMetaJSON != t.RequestMetaJSON {
			return errStaleRun
		}
		if tx.Dialector.Name() == "postgres" {
			var owners int64
			if err := tx.Model(&taskRemoteOwner{}).Where("task_id=? AND stage=1", t.TaskID).Count(&owners).Error; err != nil {
				return err
			}
			if owners != 0 {
				return errRemoteConflict
			}
		}
		m := parseTaskRequestMeta(current.RequestMetaJSON)
		m.RejectedSubmissionID = &t.rejectedID
		if err := saveLegacyTaskMeta(tx, current, m); err != nil {
			return err
		}
		updated = current.RequestMetaJSON
		return nil
	})
	if err == nil {
		t.RequestMetaJSON = updated
	}
	return err
}

// bindLegacy is the only v1 binding write, including callbacks. Lock and
// re-read first so an early callback cannot be overwritten by a late POST.
func (s *Service) bindLegacy(ctx context.Context, t *Task, id, detail string, callback bool) error {
	var current Task
	var pending bool
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND task_id=?", t.ID, t.TaskID).Take(&current).Error; err != nil {
			return err
		}
		meta := parseTaskRequestMeta(current.RequestMetaJSON)
		if meta.RejectedSubmissionID != nil || meta.ConflictHash != "" || current.WorkflowVersion == 2 || current.ChannelID != t.ChannelID || current.ChannelConfigID != t.ChannelConfigID || current.CredentialID != t.CredentialID || current.Provider != t.Provider {
			return errRemoteConflict
		}
		if current.UpstreamTaskID != "" {
			if !upstreamTaskIDMatches(current.UpstreamTaskID, id) {
				return errRemoteConflict
			}
			return nil
		}
		if current.Status != StatusQueued && current.Status != StatusRunning {
			return errStaleRun
		}
		scope, err := s.legacyScope(tx, &current)
		if err != nil {
			return err
		}
		key := taskRemoteOwner{Provider: t.Provider, AccountScope: scope, Operation: "tasks", UpstreamID: id, TaskID: t.TaskID, Stage: 1, Attempt: 1}
		if err := s.claimRemote(tx, &current, key); err != nil {
			return err
		}
		meta.AccountScope, meta.AwaitingCallbackBind = scope, false
		if callback {
			meta.CallbackBoundAt = s.Now().Unix()
		}
		raw, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		updates := map[string]any{"upstream_task_id": id, "request_meta_json": string(raw)}
		if !callback {
			updates["billing_detail"] = clipReason(detail, 500)
		}
		err = tx.Transaction(func(inner *gorm.DB) error {
			return requireChange(inner.Model(&Task{}).Where("id=? AND upstream_task_id='' AND status IN ?", t.ID, []string{StatusQueued, StatusRunning}).Updates(updates))
		})
		if err != nil {
			// Commit the verified ID to its owner even when the legacy column
			// could not be updated. The worker retries only this local write.
			pending = true
			return nil
		}
		current.UpstreamTaskID, current.RequestMetaJSON = id, string(raw)
		if !callback {
			current.BillingDetail = detail
		}
		return nil
	})
	if err != nil {
		return err
	}
	*t = current
	if pending {
		return errUnavailable
	}
	return nil
}

func (s *Service) finishLegacyCreate(t *Task, id, detail string, duplicate bool) (*Task, error) {
	err := s.bindLegacy(context.Background(), t, id, detail, false)
	if err == nil {
		s.Wake()
		return t, nil
	}
	if !errors.Is(err, errRemoteConflict) {
		s.markAwaitingCallbackBind(t, "bind_pending")
		t.Phase = phaseConfirming
		return t, nil
	}
	if original := s.duplicateTask(t, id, duplicate, err); original != nil {
		// Release this request's hold and quota together, and only while its own
		// placeholder is still unbound. The original task remains authoritative.
		if err := s.DB.Transaction(func(tx *gorm.DB) error {
			if err := requireChange(tx.Where("id=? AND upstream_task_id='' AND status=?", t.ID, StatusQueued).Delete(&Task{})); err != nil {
				return err
			}
			exists, err := identity.LockKeyQuotaForOrg(tx, t.OrgID, t.APIKeyID)
			if err != nil {
				return err
			}
			if exists {
				if err := identity.AdjustReservedKeyUsage(tx, t.OrgID, t.APIKeyID, t.HoldAmountUSD.Neg(), t.SubmittedAt); err != nil {
					return err
				}
			}
			return ledger.Release(tx, t.HoldID)
		}); err != nil {
			return nil, errUnavailable
		}
		return original, nil
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	meta.ConflictHash = digest(id)
	encoded, _ := json.Marshal(meta)
	// A racing, authenticated callback may have completed this task already.
	// Never settle the callback's task as failed on a conflicting late POST.
	if res := s.DB.Model(&Task{}).Where("id=? AND upstream_task_id='' AND status=?", t.ID, StatusQueued).Update("request_meta_json", string(encoded)); res.Error == nil && res.RowsAffected == 1 {
		s.settleFailure(t, errRemoteConflict.Error(), false)
	}
	return nil, errRemoteConflict
}

func (s *Service) recoverLegacyBindings(ctx context.Context) {
	var rows []struct {
		Task
		ObservedID string
	}
	if err := s.DB.WithContext(ctx).Raw(`SELECT t.*, b.upstream_id AS observed_id FROM tasks t
   JOIN task_remote_owners b ON b.task_id=t.task_id AND b.stage=1
   WHERE t.workflow_version=1 AND t.status IN ('queued','running') AND t.upstream_task_id=''
   ORDER BY t.updated_at,t.id LIMIT 100`).Scan(&rows).Error; err != nil {
		return
	}
	for i := range rows {
		row := &rows[i]
		id := callbackTaskID(parseTaskRequestMeta(row.RequestMetaJSON), row.ObservedID)
		if err := s.bindLegacy(ctx, &row.Task, id, row.BillingDetail, false); err != nil && s.Log != nil {
			s.Log.Warn("legacy media receipt pending", "task", row.TaskID)
		}
	}
}
