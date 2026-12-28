package task

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	phaseReserved      = "reserved"
	phaseDispatching   = "dispatching"
	phaseConfirming    = "confirming"
	phaseBound         = "bound"
	phaseRunning       = "running"
	phaseMaterializing = "materializing"
	phaseCancelPending = "cancel_pending"
	phaseTerminal      = "terminal"
)

type taskRun struct {
	observation                     *dispatchObservation // sender-local, never serialized
	InitialRequestID                string
	TaskID                          string `gorm:"primaryKey"`
	OrgID, APIKeyID                 uint64
	Model, Action, ParentID         string
	OriginProvider, CascadeBucket   string
	RequestHash                     string
	IdempotencyKey                  *string
	RetainUntil                     *time.Time
	Phase, ReasonCode               string
	Stage, Attempt                  int
	Revision                        uint64
	BindDeadline, Deadline, NextDue time.Time
	LeaseOwner                      string
	LeaseEpoch                      uint64
	LeaseUntil                      *time.Time
	PollCount                       int
	UnknownStatusHash               string
	UnknownStatusCount              int
	Admitted, AssetReuseDisabled    bool
	CallbackEnc, RouteEnc           string
}
type taskStep struct {
	TaskID                                             string `gorm:"primaryKey"`
	Stage                                              int    `gorm:"primaryKey"`
	Attempt                                            int    `gorm:"primaryKey"`
	DispatchID, Provider, AccountScope, Operation      string
	ChannelID, ChannelConfigID, CredentialID           uint64
	RouteVersion, Confirmation, UpstreamID, ObservedID string
}

func requireChange(res *gorm.DB) error {
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errStaleRun
	}
	return nil
}
func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func submissionHash(in SubmitInput) (string, error) {
	// Only client semantics. JSON encoding sorts object keys and preserves array order.
	// Some native APIs encode the action exclusively in the URL. Equivalent
	// aliases of a generic create have no additional action component.
	path := strings.TrimPrefix(in.InboundPath, "/v1/")
	route := ""
	if in.InboundPath == relay.DashScopeVideo && in.dashScopeNative {
		in.Params = dashScopeLegacyParams(in.RawBody)
	}
	if relay.IsDashScopeImage(in.InboundPath) || in.creativeVersion == "mjproxy-v1" {
		route = in.InboundPath
	}
	for _, prefix := range []string{"video_generation", "videos/text2video", "videos/image2video", "/api/v1/tools/", "/api/v1/services/aigc/image2video/", "/ent/v2/", "text-to-video/", "image-to-video/", "omni-video/", "projects/", "v1beta1/projects/", "v1beta/models/"} {
		if strings.HasPrefix(strings.TrimPrefix(path, "/"), strings.TrimPrefix(prefix, "/")) {
			route = strings.TrimPrefix(path, "/")
			break
		}
	}
	projection := []any{in.Model, in.Action, route, in.ParentID, in.Content, in.Params, in.RawBody, uploadIdentity(in.parts)}
	// Keep every pre-existing idempotency digest byte-for-byte stable.
	if in.host != nil {
		projection = append(projection, in.host)
	}
	body, err := json.Marshal(projection)
	if err != nil {
		return "", err
	}
	return digest(string(body)), nil
}

func (t *Task) attachRun(r *taskRun) {
	if r == nil {
		return
	}
	t.run = r
	t.WorkflowVersion = 2
	t.Phase, t.Stage, t.Revision, t.ReasonCode = r.Phase, r.Stage, r.Revision, r.ReasonCode
	if r.Phase != phaseTerminal {
		t.NextPollMS = max(int64(1000), time.Until(r.NextDue).Milliseconds())
	} else {
		t.NextPollMS = 0
	}
}

func (t *Task) restoreLegacyPhase() {
	if t.Status != StatusQueued && t.Status != StatusRunning {
		return
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	cm := meta.Cascade
	switch {
	case meta.CancelPending:
		t.Phase, t.ReasonCode = phaseCancelPending, "cancellation_unconfirmed"
	case cm != nil && cm.S2CancelPending:
		t.Phase, t.Stage, t.ReasonCode = phaseCancelPending, cm.Stage, "cancellation_unconfirmed"
	case cm != nil && cm.Stage == 2 && cm.S2TaskID == "" && cm.S2DispatchID != "":
		t.Phase, t.Stage, t.ReasonCode = phaseConfirming, 2, "acceptance_unknown"
	case t.UpstreamTaskID == "" && meta.AwaitingCallbackBind:
		t.Phase, t.ReasonCode = phaseConfirming, "acceptance_unknown"
	}
}

func (s *Service) loadRun(ctx context.Context, t *Task) error {
	if t.WorkflowVersion != 2 {
		t.restoreLegacyPhase()
		return nil
	}
	var r taskRun
	if err := s.DB.WithContext(ctx).Where("task_id=? AND org_id=? AND api_key_id=?", t.TaskID, t.OrgID, t.APIKeyID).First(&r).Error; err != nil {
		return err
	}
	t.attachRun(&r)
	return nil
}
func (s *Service) readSubmission(ctx context.Context, r *taskRun) (*Task, error) {
	return readTaskSnapshot(ctx, s, func(view *Service) (*Task, error) {
		return view.submissionView(ctx, r)
	})
}

func (s *Service) submissionView(ctx context.Context, r *taskRun) (*Task, error) {
	t, err := s.taskWithRun(ctx, s.DB.Where("task_id=? AND org_id=? AND api_key_id=? AND workflow_version=2", r.TaskID, r.OrgID, r.APIKeyID))
	if err != nil {
		return nil, err
	}
	if !relay.AllowsVendor(ctx, t.run.OriginProvider) {
		return nil, errIdempotencyConflict
	}
	if t.ReasonCode == "asset_confirmation_pending" {
		return nil, errUnavailable
	}
	if t.ReasonCode == "upstream_conflict" {
		return nil, errRemoteConflict
	}
	if err := s.loadCustomerView(ctx, t, nil); err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Service) deadlines(cfg modelPolicy) (time.Duration, time.Duration) {
	total, bind := s.TaskTimeout, s.CallbackBindTimeout
	if total <= 0 {
		total = defaultTaskTimeout
	}
	if bind <= 0 {
		bind = defaultCallbackBindTimeout
	}
	if cfg.TimeoutSec > 0 {
		total = time.Duration(cfg.TimeoutSec) * time.Second
	}
	if cfg.BindSec > 0 {
		bind = time.Duration(cfg.BindSec) * time.Second
	}
	return total, min(total, bind)
}

func (s *Service) claimSubmission(ctx context.Context, in SubmitInput, p mediaPolicy) (*taskRun, *Task, error) {
	enabled := p.enabled(in.OrgID, in.Model)
	if !enabled && (in.IdempotencyKey == "" || s.DB.Dialector.Name() != "postgres") {
		return nil, nil, nil
	}
	hash, err := submissionHash(in)
	if err != nil {
		return nil, nil, err
	}
	var key *string
	if in.IdempotencyKey != "" {
		h := digest(in.IdempotencyKey)
		key = &h
	}
	total, bind := s.deadlines(p.Models[in.Model])
	db := s.DB.WithContext(ctx)
	// The unique insert is the only ownership election. The loser waits for
	// commit visibility, never selecting a channel or converting an asset.
	if enabled {
		var r taskRun
		_, origin := invocation.WithRequestID(ctx, true)
		res := db.Raw(`INSERT INTO task_runs(task_id,initial_request_id,org_id,api_key_id,model,action,parent_id,request_hash,idempotency_key,
            phase,bind_deadline,deadline,lease_owner,lease_until)
            VALUES(?,?,?,?,?,?,?,?,?, 'reserved',transaction_timestamp()+? * interval '1 ms',
            transaction_timestamp()+? * interval '1 ms',?,clock_timestamp()+interval '3 minutes')
            ON CONFLICT DO NOTHING RETURNING *`,
			idgen.NewTaskLogID(), origin, in.OrgID, in.APIKeyID, in.Model, in.Action, in.ParentID, hash, key,
			bind.Milliseconds(), total.Milliseconds(), randHex(16)).Scan(&r)
		if res.Error != nil {
			return nil, nil, errUnavailable
		}
		if res.RowsAffected == 1 {
			return &r, nil, nil
		}
	}
	timeout := time.NewTimer(8 * time.Second)
	defer timeout.Stop()
	retry := time.NewTicker(20 * time.Millisecond)
	defer retry.Stop()
	for {
		type Reservation taskRun
		var snapshot struct {
			Reservation `gorm:"embedded"`
			Expired     bool
		}
		err := db.Table("task_runs").Select("task_runs.*,lease_until<=clock_timestamp() AS expired").Where("org_id=? AND api_key_id=? AND action=? AND idempotency_key=?", in.OrgID, in.APIKeyID, in.Action, key).Take(&snapshot).Error
		r := taskRun(snapshot.Reservation)
		if errors.Is(err, gorm.ErrRecordNotFound) && !enabled {
			return nil, nil, errIdempotencyDisabled
		}
		if err != nil {
			return nil, nil, errUnavailable
		}
		if r.RequestHash != hash || (r.OriginProvider != "" && !relay.AllowsVendor(ctx, r.OriginProvider)) {
			return nil, nil, errIdempotencyConflict
		}
		if r.Phase != phaseReserved || r.Stage > 1 {
			existing, err := s.readSubmission(ctx, &r)
			if err != nil && !errors.Is(err, errRemoteConflict) && !errors.Is(err, errIdempotencyConflict) {
				err = errUnavailable
			}
			return nil, existing, err
		}
		// An expired generation lease is not permission to repeat an
		// unacknowledged group or upload. Check again under the takeover CAS.
		if r.ReasonCode == "asset_confirmation_pending" || snapshot.Expired {
			effects, err := assetDispatches(db, r.TaskID)
			if err != nil || effects.Unknown {
				return nil, nil, errUnavailable
			}
		}
		// Recover a pre-dispatch process loss on explicit resubmission only.
		// A row coupled to a task already owns a hold and must not be recreated.
		if enabled && snapshot.Expired {
			var taken taskRun
			res := db.Raw(`WITH candidate AS MATERIALIZED (
                SELECT task_id FROM task_runs WHERE task_id=? AND phase='reserved'
                  AND lease_until<=clock_timestamp() AND bind_deadline>clock_timestamp()
                FOR UPDATE SKIP LOCKED
            )
            UPDATE task_runs r SET lease_owner=?,lease_epoch=lease_epoch+1,reason_code='',
                lease_until=clock_timestamp()+interval '3 minutes',revision=revision+1
            FROM candidate w WHERE w.task_id=r.task_id
              AND NOT EXISTS(SELECT 1 FROM tasks t WHERE t.task_id=r.task_id)
              AND NOT EXISTS(SELECT 1 FROM asset_claims c WHERE c.dispatch_task_id=r.task_id AND c.state IN ('dispatching','confirming'))
            RETURNING r.*`, r.TaskID, randHex(16)).Scan(&taken)
			if res.Error != nil {
				return nil, nil, errUnavailable
			}
			if res.RowsAffected == 1 {
				return &taken, nil, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-timeout.C:
			return nil, nil, errUnavailable
		case <-retry.C:
		}
	}
}
func ownedReservation(tx *gorm.DB, r *taskRun) *gorm.DB {
	return lockReservation(tx, r, false)
}

// A late admission must not reserve a rate-limit window or attach a task.
// Cleanup of a detached reservation only needs a live owner, even if the
// binding deadline has already elapsed.
func activeReservation(tx *gorm.DB, r *taskRun) *gorm.DB {
	return lockReservation(tx, r, true)
}

func lockReservation(tx *gorm.DB, r *taskRun, requireBindWindow bool) *gorm.DB {
	return tx.Model(&taskRun{}).Where(`task_id=(
        WITH held AS MATERIALIZED (
            SELECT task_id,lease_until,bind_deadline FROM task_runs
            WHERE task_id=? AND phase=? AND lease_owner=? AND lease_epoch=?
            FOR UPDATE
        ) SELECT task_id FROM held WHERE lease_until>clock_timestamp()
          AND (NOT ? OR bind_deadline>clock_timestamp())
    )`, r.TaskID, phaseReserved, r.LeaseOwner, r.LeaseEpoch, requireBindWindow)
}
func (s *Service) abandonReservation(r *taskRun) {
	if r == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// The owner's row lock fences any concurrent asset dispatch. Preserve
	// the exact task ID and its pinned reuse mode for a safe, keyed resume.
	_ = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current taskRun
		locked := ownedReservation(tx, r).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("NOT EXISTS(SELECT 1 FROM tasks WHERE task_id=?) AND NOT EXISTS(SELECT 1 FROM task_steps WHERE task_id=?)", r.TaskID, r.TaskID)
		if err := locked.Take(&current).Error; err != nil {
			return err
		}
		effects, err := assetDispatches(tx, r.TaskID)
		if err != nil {
			return err
		}
		if effects.Unknown || current.IdempotencyKey != nil && effects.Accepted {
			reason := "asset_retry_pending"
			if effects.Unknown {
				reason = "asset_confirmation_pending"
			}
			return requireChange(ownedReservation(tx, r).Updates(map[string]any{"reason_code": reason, "lease_until": gorm.Expr("clock_timestamp()"), "retain_until": gorm.Expr("clock_timestamp()+interval '24 hours'")}))
		}
		return ownedReservation(tx, r).Delete(&taskRun{}).Error
	})
}

type assetEffects struct{ Unknown, Accepted bool }

func assetDispatches(tx *gorm.DB, id string) (assetEffects, error) {
	var effects assetEffects
	err := tx.Raw(`SELECT COALESCE(bool_or(c.state IN ('dispatching','confirming')),false) AS unknown,
        COALESCE(bool_or(c.state IN ('ready','checking')),false) AS accepted
    FROM asset_claims c WHERE c.dispatch_task_id=?`, id).Scan(&effects).Error
	return effects, err
}

func (s *Service) unconfirmedAsset(r *taskRun) bool {
	if r == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	effects, err := assetDispatches(s.DB.WithContext(ctx), r.TaskID)
	return err != nil || effects.Unknown
}

func (s *Service) attachReservation(tx *gorm.DB, t *Task) error {
	if t.run == nil {
		return nil
	}
	if err := requireChange(tx.Exec("UPDATE tasks SET workflow_version=2 WHERE id=? AND workflow_version=1", t.ID)); err != nil {
		return err
	}
	return requireChange(activeReservation(tx, t.run).Where("admitted").Updates(map[string]any{
		"callback_enc":    t.run.CallbackEnc,
		"cascade_bucket":  t.run.CascadeBucket,
		"origin_provider": t.Provider,
	}))
}

// Every transition locks the local task first. The current epoch, revision and
// pinned route are read *after* the lock, never trusted from the worker snapshot.
func lockRun(tx *gorm.DB, t *Task, owner bool) (*taskRun, error) {
	var current Task
	lock := clause.Locking{Strength: "UPDATE"}
	if err := tx.Clauses(lock).Where("task_id=? AND org_id=? AND workflow_version=2", t.TaskID, t.OrgID).First(&current).Error; err != nil {
		return nil, err
	}
	if current.APIKeyID != t.APIKeyID || current.ChannelID != t.ChannelID || current.ChannelConfigID != t.ChannelConfigID ||
		current.CredentialID != t.CredentialID || current.UpstreamTaskID != t.UpstreamTaskID ||
		(current.Status != StatusRunning && current.Status != StatusQueued) {
		return nil, errStaleRun
	}
	var r taskRun
	// First take the run lock in the same order as the parent lock above.
	// PostgreSQL may check a timestamp before waiting for FOR UPDATE even
	// when the blocking transaction doesn't change the row.
	held := tx.Model(&taskRun{}).Clauses(lock).Where("task_id=? AND revision=? AND stage=? AND phase<>?", t.TaskID, t.Revision, t.Stage, phaseTerminal)
	if owner {
		if t.run == nil || t.run.LeaseOwner == "" {
			return nil, errStaleRun
		}
		held = held.Where("lease_owner=? AND lease_epoch=?", t.run.LeaseOwner, t.run.LeaseEpoch)
	}
	q := tx.Table("(WITH held AS MATERIALIZED (?) SELECT * FROM held) AS task_runs", held)
	if !t.expiry {
		q = q.Where("deadline>clock_timestamp()")
	}
	if owner {
		q = q.Where("lease_until>clock_timestamp()")
		if t.Phase == phaseReserved {
			q = q.Where("bind_deadline>clock_timestamp()")
		}
	}
	if err := q.Take(&r).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errStaleRun
		}
		return nil, err
	}
	return &r, nil
}

func advanceRun(tx *gorm.DB, r *taskRun, phase, reason string, updates map[string]any) error {
	if updates == nil {
		updates = map[string]any{}
	}
	updates["phase"], updates["reason_code"], updates["revision"] = phase, reason, r.Revision+1
	res := tx.Model(&taskRun{}).Where("task_id=? AND revision=? AND phase<>?", r.TaskID, r.Revision, phaseTerminal).Updates(updates)
	if err := requireChange(res); err != nil {
		return err
	}
	return tx.Where("task_id=?", r.TaskID).Take(r).Error
}

type routeSnapshot struct {
	Forward        *forward.ResolvedForward
	BaseHash       string
	AccountScope   string
	AdapterVersion string
	CredentialHash string
	RouteRevision  uint64 `json:"route_revision,omitempty"`
}

func accountScope(p mediaPolicy, ch *relay.Channel, credential string) string {
	if ns := p.AccountScopes[ch.SelectedConfigID]; ns != "" && ch.SelectedConfigID != 0 {
		return digest("account:" + ns)
	}
	return digest("credential:" + credential)
}
func (s *Service) snapshotRoute(ch *relay.Channel, fwd *forward.ResolvedForward, account, credential string) (string, string, error) {
	snap := routeSnapshot{Forward: fwd, BaseHash: digest(ch.BaseURL), AccountScope: account, AdapterVersion: "media-v2", CredentialHash: digest(credential)}
	// A later worker reconstructs this pinned enhancer without a live route view.
	if ch.Provider == "volcengine_media_enhance" && s.Rec.AttemptsEnabled() {
		snap.RouteRevision = ch.RouteRevision()
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return "", "", err
	}
	enc, err := s.Keyring.Encrypt(string(b))
	return enc, digest(string(b)), err
}
func (s *Service) fixedRoute(t *Task, ch *relay.Channel) (*forward.ResolvedForward, error) {
	if t.run == nil || t.run.RouteEnc == "" {
		return nil, errUnavailable
	}
	raw, err := s.Keyring.Decrypt(t.run.RouteEnc)
	var snap routeSnapshot
	if err != nil || json.Unmarshal([]byte(raw), &snap) != nil || snap.BaseHash != digest(ch.BaseURL) || snap.AdapterVersion != "media-v2" {
		return nil, errUnavailable
	}
	return snap.Forward, nil
}

func (s *Service) beginDispatch(ctx context.Context, t *Task, ch *relay.Channel, credID uint64, credential string, fwd *forward.ResolvedForward, p mediaPolicy, dispatchID string, observation *dispatchObservation) (*taskStep, error) {
	scope := accountScope(p, ch, credential)
	if t.Stage == 2 {
		cm := parseTaskRequestMeta(t.RequestMetaJSON).Cascade
		if cm == nil {
			return nil, errUnavailable
		}
		raw, err := s.Keyring.Decrypt(cm.S2RouteEnc)
		var pin routeSnapshot
		if err != nil || json.Unmarshal([]byte(raw), &pin) != nil || !s.matchesSnapshot(cm.S2RouteEnc, ch, credential) {
			return nil, errUnavailable
		}
		scope = pin.AccountScope
		if observation != nil {
			observation.revision = pin.RouteRevision
		}
	}
	route, version, err := s.snapshotRoute(ch, fwd, scope, credential)
	if err != nil {
		return nil, err
	}
	var run *taskRun
	step := &taskStep{TaskID: t.TaskID, Stage: t.Stage, DispatchID: dispatchID, Provider: ch.Provider,
		AccountScope: scope, Operation: "tasks", ChannelID: ch.ID, ChannelConfigID: ch.SelectedConfigID,
		CredentialID: credID, RouteVersion: version, Confirmation: "intent"}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if t.Stage == 2 {
			if err := lockEnhanceCapacity(tx, ch, t); err != nil {
				return err
			}
		}
		var err error
		run, err = lockRun(tx, t, true)
		if err != nil {
			return err
		}
		if run.Phase != phaseReserved {
			return errStaleRun
		}
		if t.Stage == 2 {
			if err := updateActiveTask(tx, t, map[string]any{"channel_id": ch.ID, "channel_config_id": ch.SelectedConfigID, "credential_id": credID,
				"provider": ch.Provider, "upstream_model": ch.UpstreamModel(t.dispatchModel())}); err != nil {
				return err
			}
		}
		step.Attempt = run.Attempt + 1
		if err := tx.Create(step).Error; err != nil {
			return err
		}
		s.saveDispatchTrace(tx, run, step.Attempt, observation)
		return advanceRun(tx, run, phaseDispatching, "", map[string]any{"attempt": step.Attempt, "route_enc": route, "lease_until": gorm.Expr("clock_timestamp()+interval '3 minutes'")})
	})
	if err != nil {
		return nil, err
	}
	if t.Stage == 2 {
		t.ChannelID, t.ChannelConfigID, t.Provider, t.CredentialID = ch.ID, ch.SelectedConfigID, ch.Provider, credID
		t.UpstreamModel = ch.UpstreamModel(t.dispatchModel())
	}
	run.observation = observation
	t.attachRun(run)
	return step, nil
}
func stepQuery(tx *gorm.DB, r *taskRun) *gorm.DB {
	return tx.Model(&taskStep{}).Where("task_id=? AND stage=? AND attempt=?", r.TaskID, r.Stage, r.Attempt)
}
func clearLease() map[string]any {
	return map[string]any{"lease_owner": "", "lease_until": nil, "next_due": gorm.Expr("clock_timestamp()")}
}
func (s *Service) unconfirmed(t *Task, reason, observed string) (*Task, error) {
	var updated *taskRun
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		r, err := lockRun(tx, t, true)
		if err != nil {
			return err
		}
		if r.Phase != phaseDispatching {
			return errStaleRun
		}
		if err := requireChange(stepQuery(tx, r).Where("confirmation='intent'").Updates(map[string]any{
			"confirmation": "unknown", "observed_id": observed})); err != nil {
			return err
		}
		s.saveDispatchTrace(tx, r, r.Attempt, t.run.observation)
		updated = r
		return advanceRun(tx, r, phaseConfirming, reason, clearLease())
	})
	if err == nil {
		t.attachRun(updated)
		return t, nil
	}
	// The intent is already durable. If a callback won the race return its state.
	if latest, e := s.readSubmission(context.Background(), t.run); e == nil && latest.Phase != phaseDispatching {
		return latest, nil
	}
	t.Phase, t.ReasonCode = phaseConfirming, "acceptance_unknown"
	return t, nil
}

const submitRejected = "submit_rejected"

// This specific error is returned only after a durable task has recorded a
// rejection. Pre-dispatch validation errors still belong to the ingress.
var errHostRejected = &UpstreamRejectedError{StatusCode: 400, Message: "invalid_input"}

// Record a definitive refusal before releasing funds. Its observed ID must
// never become an accepted task ID. A transient refund failure is retryable
// by the sweep, without reissuing the request.
func (s *Service) rejectSubmit(t *Task, observedID string, cause *UpstreamRejectedError) error {
	// The adapter has classified a definitive rejection. Its free-form
	// message can contain an entire response body. Neither the public
	// error nor the task record should echo it. Local validation errors
	// (raised before sending) retain their actionable field descriptions.
	message := "invalid_input"
	if t.Provider == "midjourney" && cause.isMJQueueFull() {
		message = mjQueueFull
	}
	if t.Provider == "midjourney" && cause.StatusCode == 400 {
		switch cause.Message {
		case mjSensitiveWords, mjBadInput:
			message = cause.Message
		}
	}
	cause = &UpstreamRejectedError{StatusCode: cause.StatusCode, Message: message}
	t.terminalReason, t.rejectedID = submitRejected, observedID
	if t.WorkflowVersion == 2 {
		err := s.rejectedAttempt(t)
		if errors.Is(err, errStaleRun) {
			// Cancellation can supersede the lease while the POST is in
			// flight. Only reconcile the exact, still-unbound intent.
			latest, readErr := s.readSubmission(context.Background(), t.run)
			if readErr == nil && latest.Phase == phaseCancelPending && latest.UpstreamTaskID == "" &&
				latest.Stage == t.Stage && latest.run.Attempt == t.run.Attempt && latest.run.LeaseEpoch == t.run.LeaseEpoch {
				latest.run.observation = t.run.observation
				t.attachRun(latest.run)
				err = s.rejectedAttempt(t)
			}
		}
		if err != nil {
			return errUnavailable
		}
		t.owned = false
	} else if err := s.recordLegacyRejection(t); err != nil {
		return errUnavailable
	}
	if parseTaskRequestMeta(t.RequestMetaJSON).Host != nil {
		cause = errHostRejected
	}
	s.settleFailure(t, "submit rejected: "+cause.Message, true)
	if t.transitionErr != nil {
		if t.run != nil && errors.Is(t.transitionErr, errStaleRun) {
			latest, err := s.readSubmission(context.Background(), t.run)
			if err == nil && latest.Status == StatusFailed && latest.ReasonCode == submitRejected {
				return cause // The recovery worker already finished this refund.
			}
		}
		return errUnavailable
	}
	return cause
}

func (s *Service) rejectedAttempt(t *Task) error {
	var updated *taskRun
	late := t.terminalReason == submitRejected && t.Phase == phaseCancelPending && t.UpstreamTaskID == ""
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		r, err := lockRun(tx, t, !late)
		if err != nil {
			return err
		}
		if r.Phase != phaseDispatching && !(late && r.Phase == phaseCancelPending) {
			return errStaleRun
		}
		receipt := map[string]any{"confirmation": "rejected"}
		reason := "not_accepted"
		var updates map[string]any
		if t.terminalReason == submitRejected {
			reason = submitRejected
			receipt["observed_id"] = t.rejectedID
			updates = clearLease()
			updates["lease_until"] = gorm.Expr("clock_timestamp()")
		}
		if err := requireChange(stepQuery(tx, r).Where("confirmation='intent'").Updates(receipt)); err != nil {
			return err
		}
		s.saveDispatchTrace(tx, r, r.Attempt, t.run.observation)
		updated = r
		return advanceRun(tx, r, phaseReserved, reason, updates)
	})
	if err == nil {
		t.attachRun(updated)
	}
	return err
}

// A duplicate may read the winner only after the binding transaction has
// checked its exact remote identity and rolled back the losing write.
func (s *Service) accepted(t *Task, step *taskStep, upstreamID, detail string, duplicate bool) (*Task, error) {
	var updated *taskRun
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		r, err := lockRun(tx, t, true)
		if err != nil {
			return err
		}
		if r.Phase != phaseDispatching && r.Phase != phaseConfirming {
			return errStaleRun
		}
		s.saveDispatchTrace(tx, r, r.Attempt, t.run.observation)
		updated = r
		return s.bindStep(tx, t, r, upstreamID, detail)
	})
	if err == nil {
		if updated.ReasonCode != "bind_pending" {
			t.UpstreamTaskID, t.BillingDetail = upstreamID, detail
		}
		t.attachRun(updated)
		s.Wake()
		return t, nil
	}
	if errors.Is(err, errStaleRun) {
		if latest, e := s.readSubmission(context.Background(), t.run); e == nil {
			// A signed callback can advance the entire cascade while this
			// POST is in flight. Only the matching, immutable step can attest
			// to the draft ID. The current task may already hold a final ID.
			if latest.Stage != step.Stage || latest.run.Attempt != step.Attempt {
				var original taskStep
				err := s.DB.Where("task_id=? AND stage=? AND attempt=? AND dispatch_id=? AND confirmation='accepted'",
					t.TaskID, step.Stage, step.Attempt, step.DispatchID).Take(&original).Error
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, errUnavailable
				}
				if err != nil || original.UpstreamID != upstreamID {
					return nil, errRemoteConflict
				}
				return latest, nil
			}
			if latest.UpstreamTaskID == upstreamID {
				return latest, nil
			}
			// A concurrent cancel revokes the active lease but must not discard
			// the acknowledgement of this exact POST. Record its remote ID on
			// the new cancellation revision and keep waiting for a real outcome.
			if latest.Phase == phaseCancelPending && latest.UpstreamTaskID == "" && latest.run.LeaseEpoch == t.run.LeaseEpoch {
				latest.run.observation = t.run.observation
				if bindErr := s.bindCancelledDispatch(latest, step, upstreamID, detail); bindErr == nil {
					s.Wake()
					return latest, nil
				} else if errors.Is(bindErr, errRemoteConflict) {
					return nil, errRemoteConflict
				}
			} else if latest.UpstreamTaskID != "" {
				return nil, errRemoteConflict
			}
		}
	}
	if errors.Is(err, errRemoteConflict) {
		if original := s.duplicateTask(t, upstreamID, duplicate, err); original != nil {
			if err := s.rejectedAttempt(t); err != nil {
				return nil, errUnavailable
			}
			s.settleFailure(t, "duplicate upstream request", false)
			return original, nil
		}
		_, _ = s.unconfirmed(t, "upstream_conflict", upstreamID)
		return nil, errRemoteConflict
	}
	// A separate transaction keeps the verified receipt if the task update was
	// rejected by the DB. Workers only bind that receipt, they never POST again.
	return s.unconfirmed(t, "bind_pending", upstreamID)
}
func (s *Service) bindCancelledDispatch(t *Task, step *taskStep, id, detail string) error {
	var bound *taskRun
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		r, err := lockRun(tx, t, false)
		if err != nil {
			return err
		}
		if r.Phase != phaseCancelPending || r.LeaseEpoch != t.run.LeaseEpoch ||
			r.Stage != step.Stage || r.Attempt != step.Attempt ||
			step.ChannelID != t.ChannelID || step.ChannelConfigID != t.ChannelConfigID ||
			step.CredentialID != t.CredentialID || step.Provider != t.Provider {
			return errStaleRun
		}
		var current taskStep
		if err := stepQuery(tx, r).Clauses(clause.Locking{Strength: "UPDATE"}).Where("dispatch_id=?", step.DispatchID).Take(&current).Error; err != nil {
			return err
		}
		s.saveDispatchTrace(tx, r, r.Attempt, t.run.observation)
		bound = r
		return s.bindStep(tx, t, r, id, detail)
	})
	if err == nil {
		if bound.ReasonCode != "bind_pending" {
			t.UpstreamTaskID, t.BillingDetail = id, detail
		}
		t.attachRun(bound)
	}
	return err
}
func remoteStepOwner(step *taskStep, id string) taskRemoteOwner {
	return taskRemoteOwner{Provider: step.Provider, AccountScope: step.AccountScope, Operation: step.Operation, UpstreamID: id, TaskID: step.TaskID, Stage: step.Stage, Attempt: step.Attempt}
}

func (s *Service) bindStep(tx *gorm.DB, t *Task, r *taskRun, id, detail string) error {
	var step taskStep
	if err := stepQuery(tx, r).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&step).Error; err != nil {
		return err
	}
	if step.ObservedID != "" && step.ObservedID != id || r.ReasonCode == "upstream_conflict" {
		return errRemoteConflict
	}
	if err := s.claimRemote(tx, t, remoteStepOwner(&step, id)); err != nil {
		return err
	}
	// The owner must survive a transient backfill failure. Keep the receipt
	// and the cancellation state in this same transaction. A worker can then
	// recover without another POST, even after the serving process exits.
	phase, reason := phaseBound, ""
	if r.Phase == phaseCancelPending {
		phase, reason = phaseCancelPending, "cancellation_unconfirmed"
	}
	err := tx.Transaction(func(inner *gorm.DB) error {
		if err := requireChange(stepQuery(inner, r).Where("upstream_id='' AND confirmation IN ('intent','unknown')").Updates(map[string]any{"confirmation": "accepted", "upstream_id": id, "observed_id": id})); err != nil {
			return err
		}
		return requireChange(inner.Model(&Task{}).Where("id=? AND workflow_version=2 AND upstream_task_id='' AND channel_id=? AND status IN ?", t.ID, t.ChannelID, []string{StatusQueued, StatusRunning}).Updates(map[string]any{"upstream_task_id": id, "billing_detail": clipReason(detail, 500)}))
	})
	if errors.Is(err, errStaleRun) {
		return err
	}
	if err != nil {
		if err := requireChange(stepQuery(tx, r).Where("confirmation IN ('intent','unknown') AND upstream_id=''").Updates(map[string]any{"confirmation": "unknown", "observed_id": id})); err != nil {
			return err
		}
		reason = "bind_pending"
		if phase != phaseCancelPending {
			phase = phaseConfirming
		}
	}
	return advanceRun(tx, r, phase, reason, clearLease())
}

// No redirects or implicit retries on creation. In particular an HTTP 5xx
// without an explicit negative acknowledgement is not evidence of rejection.
func (s *Service) createRequest(req *http.Request, ch *relay.Channel, t *Task, ad Adaptor, enc string, dispatch relay.CredentialDispatch) (*http.Response, error) {
	client := *s.adapterClient(ad)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req.GetBody = nil
	resp, err := client.Do(req)
	if resp != nil {
		accountLimited := dispatch.Record(req.Context(), s.DB, ch, t.CredentialID, t.dispatchModel(), enc, resp)
		if ext, ok := ad.(*extensionTask); ok && resp.StatusCode == http.StatusTooManyRequests && ext.call.ErrorCategory(resp.StatusCode) == "rate_limit" {
			authority, _ := s.routeAuthority()
			ext.retryAfter = authority.RecordAdapterThrottle(req.Context(), req, ch, t.CredentialID, t.UpstreamModel, resp, accountLimited)
		}
	}
	return resp, err
}

func (s *Service) recoverDispatches(ctx context.Context) {
	db := s.DB.WithContext(ctx)
	var candidates []Task
	err := db.Raw(`SELECT t.* FROM tasks t JOIN task_runs r USING(task_id)
      WHERE t.workflow_version=2 AND t.status IN ('queued','running') AND r.next_due<=clock_timestamp()
      AND (r.lease_until IS NULL OR r.lease_until<=clock_timestamp())
      AND (r.phase='dispatching' OR (r.phase IN ('confirming','cancel_pending') AND r.reason_code='bind_pending'))
      ORDER BY r.next_due,r.task_id LIMIT 50`).Scan(&candidates).Error
	if err != nil {
		return
	}
	for i := range candidates {
		t := &candidates[i]
		if s.loadRun(ctx, t) != nil {
			continue
		}
		_ = db.Transaction(func(tx *gorm.DB) error {
			r, err := lockRun(tx, t, false)
			if err != nil {
				return err
			}
			var step taskStep
			if err := stepQuery(tx, r).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&step).Error; err != nil {
				return err
			}
			if r.Phase == phaseDispatching {
				res := stepQuery(tx, r).Where("confirmation='intent' AND EXISTS (SELECT 1 FROM task_runs WHERE task_id=? AND lease_until<=clock_timestamp())", r.TaskID).Update("confirmation", "unknown")
				if err := requireChange(res); err != nil {
					return err
				}
				return advanceRun(tx, r, phaseConfirming, "acceptance_unknown", clearLease())
			}
			if (r.Phase == phaseConfirming || r.Phase == phaseCancelPending) && r.ReasonCode == "bind_pending" && step.ObservedID != "" {
				return s.bindStep(tx, t, r, step.ObservedID, t.BillingDetail)
			}
			return nil
		})
	}
}

func (s *Service) adapterClient(ad Adaptor) *http.Client {
	if isolated, ok := ad.(interface{ AdapterClient() *http.Client }); ok {
		return isolated.AdapterClient()
	}
	return s.Client
}

// Repeated or conflicting receipts leave remote acceptance unresolved.
func explicitlyDeclined(resp *http.Response) bool {
	values := resp.Header.Values("X-Task-Accepted")
	return len(values) == 1 && values[0] == "false"
}

func retryUnsupported(ad Adaptor) bool {
	plugin, ok := ad.(interface{ DisableCreateReplay() bool })
	return ok && plugin.DisableCreateReplay()
}

func (s *Service) prepareClaim(ctx context.Context, in SubmitInput) (mediaPolicy, *taskRun, *Task, error) {
	p, err := s.loadPolicy(ctx, &in)
	if err != nil {
		return p, nil, nil, err
	}
	cfg := p.Models[in.Model]
	if !cfg.valid() {
		return p, nil, nil, errUnavailable
	}
	r, previous, err := s.claimSubmission(ctx, in, p)
	if err != nil || previous != nil {
		return p, nil, previous, err
	}
	if in.requireWorkflow && r == nil {
		return p, nil, nil, errUnsupportedAction
	}
	if r != nil && !r.Admitted {
		r.AssetReuseDisabled = p.DisableAssetReuse
	}
	if keepClaim, err := s.checkCreateWindow(ctx, in, r, cfg.CreateRPM); err != nil {
		if keepClaim {
			s.releaseAdmissionLease(r)
		} else {
			s.abandonReservation(r)
		}
		return p, nil, nil, err
	}
	return p, r, nil, nil
}

func (s *Service) dispatchCreate(ctx context.Context, t *Task, ch *relay.Channel, ad Adaptor, fwd *forward.ResolvedForward,
	req *http.Request, policy mediaPolicy, credentialID uint64, credential, enc, detail, dispatchID string, attempt int) (*Task, error, bool) {
	observation := s.observeDispatch(t, ch, ad, dispatchID)
	if err := s.validateDispatchCredential(ctx, ch, t.OrgID, credentialID, t.dispatchModel(), enc); err != nil {
		return nil, err, true
	}
	slot, err := s.acquireDispatch(ctx, ch, t, attempt, "media")
	if err != nil {
		return nil, err, true
	}
	defer slot.Close()
	step, err := s.beginDispatch(slot.Context, t, ch, credentialID, credential, fwd, policy, dispatchID, observation)
	if errors.Is(err, ErrConcurrencyLimit) {
		return nil, err, false
	}
	if err != nil {
		return nil, errUnavailable, false
	}
	if !s.canSend(slot.Context, ch, t) || slot.credential.Validate(slot.Context, s.DB, ch, t.OrgID, credentialID, t.dispatchModel(), enc) != nil {
		if err := s.rejectedAttempt(t); err == nil {
			s.abortSubmit(t, "authorization changed before dispatch")
		}
		return nil, errUnavailable, false
	}
	slot.sent = true
	resp, err := s.createRequest(req.WithContext(observation.dispatch(slot.Context)), ch, t, ad, enc, slot.credential)
	if err != nil {
		slot.outcome(nil, err)
		out, e := s.unconfirmed(t, "acceptance_unknown", "")
		return out, e, false
	}
	if mj, ok := ad.(midjourneyTask); ok && mj.uploads > 0 {
		out, err := s.finishMJUpload(slot, t, resp, mj.uploads, step.DispatchID)
		return out, err, false
	}
	if _, ok := ad.(sunoTask); ok && relay.VendorFamily(ctx) == "sunoapi" {
		ad = sunoTask{ack: &t.nativeAck}
	}
	id, duplicate, err := observation.readReceipt(ad, resp)
	slot.outcome(resp, err)
	if err != nil || id == "" {
		var rejected *UpstreamRejectedError
		if errors.As(err, &rejected) {
			return nil, s.rejectSubmit(t, id, rejected), false
		}
		// A trusted parameter rejection is terminal. Only an explicit
		// negative acknowledgement permits failover after a POST.
		if retryDeclined(resp, err) {
			if err := s.rejectedAttempt(t); err != nil {
				return nil, errUnavailable, false
			}
			if ext, ok := ad.(*extensionTask); ok && ext.retryAfter > 0 {
				return nil, &taskThrottle{wait: ext.retryAfter}, true
			}
			return nil, errors.New("upstream declined dispatch"), true
		}
		out, e := s.unconfirmed(t, "acceptance_unknown", "")
		return out, e, false
	}
	out, e := s.accepted(t, step, id, detail, duplicate)
	return out, e, false
}

// Only an adapter parsing a documented vendor marker can attest that this
// POST reused a previous creation. The wire header itself is never trusted.
func parseCreateResponse(ad Adaptor, resp *http.Response) (string, bool, error) {
	resp.Header.Del("X-Internal-MJ-Duplicate")
	checked, err := checkDeclineBody(resp, ad)
	if err != nil {
		return "", false, err
	}
	id, err := ad.ParseSubmit(checked)
	if !consistentCreateHeader(resp, err) {
		return "", false, errReceiptConflict
	}
	if err != nil && id != "" {
		// Vidu's typed "failed" response contains a rejection receipt ID.
		// Retain it for reconciliation only. It cannot be polled or replayed.
		_, vidu := ad.(viduTask)
		_, rejected := errors.AsType[*UpstreamRejectedError](err)
		if !vidu || !rejected || resp.StatusCode < 200 || resp.StatusCode >= 300 || !validRemoteID(id) {
			return "", false, errReceiptConflict
		}
	}
	if err == nil && !validRemoteID(id) {
		err = ErrMissingUpstreamTaskID
	}
	_, mj := ad.(midjourneyTask)
	return id, mj && resp.Header.Get("X-Internal-MJ-Duplicate") == "1", err
}

func (s *Service) unknownLegacyCreate(t *Task, transportErr, parseErr error) (*Task, error) {
	_, reason := isAmbiguousArkSubmitErr(transportErr, parseErr)
	if reason == "" {
		reason = "acceptance_unknown"
	}
	s.markAwaitingCallbackBind(t, reason)
	if t.UpstreamTaskID == "" {
		t.Phase, t.ReasonCode = phaseConfirming, "acceptance_unknown"
	}
	return t, nil
}
