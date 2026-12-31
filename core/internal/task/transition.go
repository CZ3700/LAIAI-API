package task

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type taskEvent struct {
	EventID                               string `gorm:"primaryKey"`
	TaskID                                string
	Revision                              uint64
	Kind, Status, ReasonCode, UsageSource string
}
type taskVendorEvent struct {
	TaskID, DispatchID, EventHash, PayloadHash, ObservedHash, Disposition string
}

func (s *Service) terminalGuard(tx *gorm.DB, t *Task) (*taskRun, error) {
	if t.WorkflowVersion != 2 {
		if parseTaskRequestMeta(t.RequestMetaJSON).Cascade != nil {
			current, err := lockLegacyTask(tx, t)
			if err != nil {
				return nil, err
			}
			if current.RequestMetaJSON != t.RequestMetaJSON {
				return nil, errStaleRun
			}
		}
		return nil, nil
	}
	r, err := lockRun(tx, t, t.owned)
	if err != nil {
		return nil, err
	}
	if t.expiry {
		var expired bool
		err := tx.Raw(`SELECT deadline<=clock_timestamp() OR (?='' AND bind_deadline<=clock_timestamp())
            OR (phase='reserved' AND stage=1 AND lease_until<=clock_timestamp())
            FROM task_runs WHERE task_id=? AND revision=?`, t.UpstreamTaskID, r.TaskID, r.Revision).Scan(&expired).Error
		if err != nil {
			return nil, err
		}
		if !expired {
			return nil, errStaleRun
		}
	}
	return r, nil
}

// Only cancellation immediately following this same synchronous POST may
// revoke its lease without voiding a verified receipt. lockRun still checks
// the tenant, route, credential, remote binding and absolute deadline. The
// dispatch ID is matched under the same transaction in terminalTx below.
func lockCancelledUpload(tx *gorm.DB, t *Task) (*taskRun, error) {
	if !t.isMJUpload() || !t.owned || t.expiry || t.Phase != phaseDispatching || t.UpstreamTaskID != "" || t.run == nil || t.run.LeaseUntil == nil {
		return nil, errStaleRun
	}
	cancelled := *t
	cancelled.Revision++
	r, err := lockRun(tx, &cancelled, false)
	if err != nil {
		return nil, err
	}
	if r.Phase != phaseCancelPending || r.ReasonCode != "cancellation_unconfirmed" || r.LeaseOwner != "" ||
		r.LeaseEpoch != t.run.LeaseEpoch || r.Attempt != t.run.Attempt {
		return nil, errStaleRun
	}
	return r, nil
}

// Match the creation transaction's lock order: update the Key before the
// ledger. A hold, journal, artifact or event failure rolls this change back.
// The task CAS has already selected the sole winner. Pre-reservation
// historical rows have a zero hold snapshot and never adjust Key usage.
func settleTaskHold(tx *gorm.DB, t *Task, status string, cost decimal.Decimal, reason string) error {
	// Legacy imports may carry a ledger hold with no key reservation.
	ledgerOnly := t.WorkflowVersion < 2 && t.APIKeyID == 0
	if t.HoldAmountUSD.IsPositive() && !ledgerOnly {
		exists, err := identity.LockKeyQuotaForOrg(tx, t.OrgID, t.APIKeyID)
		if err != nil {
			return err
		}
		if exists {
			if err := identity.AdjustReservedKeyUsage(tx, t.OrgID, t.APIKeyID, cost.Sub(t.HoldAmountUSD), t.SubmittedAt); err != nil {
				return err
			}
		}
	}
	if status == StatusSucceeded {
		_, err := ledger.SettleHoldExact(tx, t.HoldID, cost, "task", t.TaskID, reason)
		return err
	}
	return ledger.Release(tx, t.HoldID)
}

// The transition and both original accounting hooks share one transaction.
// A callback, timeout or previous worker cannot emit a second terminal event.
func (s *Service) terminalTx(tx *gorm.DB, t *Task, r *taskRun, status, source string, result QueryResult) error {
	if r == nil {
		return nil
	}
	if status == StatusSucceeded {
		if t.isMJUpload() {
			if (r.Phase != phaseDispatching && r.Phase != phaseCancelPending) || t.UpstreamTaskID != "" ||
				result.uploadDispatchID == "" || t.run == nil || t.run.LeaseUntil == nil {
				return errStaleRun
			}
			// Synchronous receipts have no remote task ID. Only commit acceptance
			// together with the encrypted products, one journal and terminal event.
			step := stepQuery(tx, r).Where("confirmation='intent' AND upstream_id='' AND dispatch_id=?", result.uploadDispatchID).
				Where("provider=? AND channel_id=? AND channel_config_id=? AND credential_id=?", t.Provider, t.ChannelID, t.ChannelConfigID, t.CredentialID).
				Where("?::timestamptz>clock_timestamp()", *t.run.LeaseUntil)
			if err := requireChange(step.Update("confirmation", "accepted")); err != nil {
				return err
			}
			s.saveDispatchTrace(tx, r, r.Attempt, t.run.observation)
		}
		if err := s.persistArtifacts(tx, t, r, result.Artifacts, "customer"); err != nil {
			return err
		}
	}
	if status == StatusCancelled && r.Stage == 1 && r.Phase == phaseCancelPending && t.terminalReason == "enhancement_cancelled_before_dispatch" && len(result.Artifacts) > 0 {
		if err := s.persistArtifacts(tx, t, r, result.Artifacts, "internal"); err != nil {
			return err
		}
	}
	if t.terminalReason != "remote_unknown" && t.terminalReason != "asset_confirmation_pending" {
		if err := tx.Exec(`UPDATE task_asset_refs SET released_at=clock_timestamp() WHERE task_id=? AND released_at IS NULL`, t.TaskID).Error; err != nil {
			return err
		}
	}
	updates := clearLease()
	updates["retain_until"] = gorm.Expr("clock_timestamp()+interval '24 hours'")
	// Before the first POST, capacity refusal permits a later keyed retry.
	// Release only the key, atomically with the existing hold/quota release;
	// any generation intent or actual media-side effect retains its evidence.
	if t.terminalReason == "admission_limited" && r.IdempotencyKey != nil && r.Phase == phaseReserved && r.Stage == 1 && r.Attempt == 0 {
		effects, err := assetDispatches(tx, t.TaskID)
		if err != nil {
			return err
		}
		if !effects.Unknown && !effects.Accepted {
			updates["idempotency_key"] = gorm.Expr("CASE WHEN NOT EXISTS(SELECT 1 FROM task_steps WHERE task_id=?) THEN NULL ELSE idempotency_key END", t.TaskID)
		}
	}
	if err := advanceRun(tx, r, phaseTerminal, t.terminalReason, updates); err != nil {
		return err
	}
	event := taskEvent{EventID: idgen.NewTaskLogID(), TaskID: r.TaskID, Revision: r.Revision,
		Kind: "terminal", Status: status, ReasonCode: t.terminalReason, UsageSource: source}
	if err := tx.Create(&event).Error; err != nil {
		return err
	}
	if err := s.queueTerminal(tx, t, r, event); err != nil {
		return err
	}
	return acceptReceipt(tx, t.receipt, "applied")
}

func (s *Service) sweepVersioned(ctx context.Context) {
	db := s.DB.WithContext(ctx)
	var rows []struct {
		Task
		RunRevision uint64
	}
	err := db.Raw(`/* media_timeout_candidates */
        SELECT t.*,r.revision AS run_revision FROM tasks t JOIN task_runs r USING(task_id)
        WHERE t.workflow_version=2 AND t.status IN ('queued','running') AND r.phase<>'terminal'
          AND (r.deadline<=clock_timestamp() OR (t.upstream_task_id='' AND r.bind_deadline<=clock_timestamp())
              OR (r.phase='reserved' AND r.stage=1 AND r.lease_until<=clock_timestamp()))
        ORDER BY r.deadline,t.task_id LIMIT 100`).Scan(&rows).Error
	if err != nil {
		return
	}
	for i := range rows {
		t := &rows[i].Task
		if s.loadRun(ctx, t) != nil || t.Revision != rows[i].RunRevision {
			continue
		}
		t.expiry, t.terminalReason = true, "remote_unknown"
		if t.Phase == phaseReserved && t.ReasonCode == submitRejected {
			t.terminalReason = submitRejected
		} else if t.Phase == phaseReserved {
			// There is no possible remote creation in this stage. We only
			// return to reserved after an explicit rejection.
			t.terminalReason = "undispatched"
		} else if t.Phase == phaseMaterializing {
			t.terminalReason = "delivery_failed"
		}
		s.settleFailure(t, t.terminalReason, false)
	}
	// A cleanup pause retains idempotency and audit evidence; it must not
	// turn off active deadlines or prevent terminal transitions.
	if cfg, err := s.policy(ctx); err != nil || cfg.PauseWorkflowCleanup {
		return
	}
	// A detached reservation has no hold. Allow takeover up to its bind
	// deadline. The row lock also fences a concurrent attach/asset claimant.
	db.Exec(`WITH expired AS (
        SELECT r.task_id FROM task_runs r WHERE r.phase='reserved' AND r.stage=1
          AND r.bind_deadline<=clock_timestamp() AND r.lease_until<=clock_timestamp()
          AND (r.retain_until IS NULL OR r.retain_until<=clock_timestamp())
          AND NOT EXISTS(SELECT 1 FROM tasks t WHERE t.task_id=r.task_id)
          AND NOT EXISTS(SELECT 1 FROM task_steps s WHERE s.task_id=r.task_id)
          AND NOT EXISTS(SELECT 1 FROM asset_claims c WHERE c.dispatch_task_id=r.task_id AND c.state IN ('dispatching','confirming'))
        ORDER BY r.bind_deadline LIMIT 100 FOR UPDATE OF r SKIP LOCKED
    ) DELETE FROM task_runs r USING expired e WHERE r.task_id=e.task_id`)
	// Erasure is a conditional key release, not a deletion of the job or its audit.
	// Unresolved remote side effects remain protected past the normal retention.
	db.Exec(`WITH eligible AS (
        SELECT r.task_id FROM tasks t JOIN task_runs r USING(task_id)
        WHERE t.workflow_version=2 AND t.status IN ('failed','cancelled','succeeded')
          AND r.phase='terminal' AND r.retain_until<=clock_timestamp() AND r.idempotency_key IS NOT NULL
          AND r.reason_code<>'remote_unknown'
          AND NOT EXISTS(SELECT 1 FROM asset_claims c WHERE c.dispatch_task_id=r.task_id AND c.state IN ('dispatching','confirming'))
          AND NOT EXISTS(SELECT 1 FROM task_steps s WHERE s.task_id=t.task_id AND s.confirmation IN ('intent','unknown'))
          AND NOT EXISTS(SELECT 1 FROM task_vendor_events v WHERE v.task_id=t.task_id AND v.disposition IN ('pending','conflict'))
        ORDER BY r.retain_until,r.task_id LIMIT 100 FOR UPDATE OF t,r SKIP LOCKED
    ) UPDATE task_runs r SET idempotency_key=NULL FROM eligible e WHERE r.task_id=e.task_id
      AND r.phase='terminal' AND r.retain_until<=clock_timestamp()`)
	db.Exec(`DELETE FROM task_create_windows WHERE minute<floor(extract(epoch FROM clock_timestamp())/60)-2`)
}

func (s *Service) cancelWorkflow(ctx context.Context, t *Task) (*Task, error) {
	// A draft can finish between authorization and the first lock. A newer
	// revision is not proof of cancellation. Re-read it and stop the currently
	// undispatched stage, or durably request cancellation of a live one.
	for retries := 0; t.Phase != phaseCancelPending; retries++ {
		if t.Phase == phaseTerminal {
			return t, nil
		}
		if retries >= 4 {
			return nil, errUnavailable
		}
		var err error
		if t.Phase == phaseReserved && t.UpstreamTaskID == "" {
			// All earlier attempts, if any, were explicitly refused. An accepted
			// attempt or an unresolved intent cannot be in the reserved phase.
			s.settleCancel(t, "cancelled before dispatch")
			err = t.transitionErr
			if err == nil {
				return s.readSubmission(ctx, t.run)
			}
		} else {
			var pending *taskRun
			err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				r, err := lockRun(tx, t, false)
				if err != nil {
					return err
				}
				pending = r
				reason := "cancellation_unconfirmed"
				if r.ReasonCode == "bind_pending" || r.ReasonCode == "upstream_conflict" {
					reason = r.ReasonCode
				}
				return advanceRun(tx, r, phaseCancelPending, reason, clearLease())
			})
			if err == nil {
				t.attachRun(pending)
				break
			}
		}
		if !errors.Is(err, errStaleRun) {
			return nil, err
		}
		t, err = s.readSubmission(ctx, t.run)
		if err != nil {
			return nil, err
		}
	}
	if t.UpstreamTaskID == "" {
		return t, nil
	}
	ch, credID, credential, enc, err := s.continuationChannel(ctx, t)
	if err != nil {
		return t, nil
	}
	fwd, err := s.fixedRoute(t, ch)
	if err != nil {
		return t, nil
	}
	path, auth := "", ""
	if fwd != nil {
		path, auth = fwd.CancelPath, fwd.AuthType
	}
	if path == "" && (t.Provider == "volcengine" || t.Provider == "ark" || t.Provider == "modelark") {
		path = "/api/v3/contents/generations/tasks/${task_id}"
	}
	if path == "" {
		return t, nil
	}
	endpoint, err := forward.JoinUpstreamURL(ch.BaseURL, forward.ExpandUpstreamPath(path, t.UpstreamModel, t.UpstreamTaskID))
	if err != nil {
		return t, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint.String(), nil)
	if err != nil {
		return t, nil
	}
	if auth == "" {
		auth = forward.AuthBearer
	}
	forward.ApplyAuth(req, auth, credential)
	if s.validateDispatchCredential(ctx, ch, t.OrgID, credID, t.dispatchModel(), enc) != nil {
		return t, nil
	}
	slot, err := s.continuationSlot(ctx, t, ch, t.run.Attempt, credID, t.dispatchModel(), enc)
	if err != nil {
		return t, nil
	}
	defer slot.Close()
	slot.sent = true
	resp, err := s.Client.Do(req.WithContext(slot.Context))
	slot.outcome(resp, err)
	if err != nil {
		return t, nil
	}
	defer resp.Body.Close()
	slot.credential.Record(ctx, s.DB, ch, credID, t.dispatchModel(), enc, resp)
	// Only an explicit cancellation response or a completed DELETE (204)
	// confirms the terminal. 202, 404, 503 and transport ambiguity keep polling.
	confirmed, _ := cancellationReceipt(resp, t.UpstreamTaskID)
	if confirmed {
		s.settleCancel(t, "cancelled upstream")
		if t.transitionErr != nil && !errors.Is(t.transitionErr, errStaleRun) {
			return nil, errUnavailable
		}
	}
	return s.readSubmission(ctx, t.run)
}

// Keep confirmation separate from identity. Legacy queued jobs can allow
// local cancellation, but neither workflow may act on another job's receipt.
func cancellationReceipt(resp *http.Response, upstreamID string) (bool, error) {
	switch resp.StatusCode {
	case http.StatusNoContent:
		return true, nil
	case http.StatusOK:
		const limit = 64 << 10
		raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(raw) > limit {
			return false, errRemoteConflict
		}
		ack, err := decodeTaskObject(raw)
		if err != nil {
			return false, errRemoteConflict
		}
		id, ok := receiptTaskID(ack, "")
		if !ok || id != "" && !upstreamTaskIDMatches(upstreamID, id) {
			return false, errRemoteConflict
		}
		status := extractJSONString(ack, "status")
		return status == "cancelled" || status == "canceled", nil
	default:
		return false, nil
	}
}

// Bind a callback URL to the exact dispatch, so a rejected, superseded
// route can never confirm a later dispatch on the same platform task.
func (s *Service) callbackURL(base string, t *Task, sid, dispatchID string) string {
	if t.WorkflowVersion != 2 {
		return BuildSystemCallbackURL(base, t.TaskID, sid, s.CallbackSecret)
	}
	if base == "" || dispatchID == "" || len(s.CallbackSecret) == 0 {
		return ""
	}
	sig := SignVendorCallback(t.TaskID+"."+dispatchID, sid, s.CallbackSecret)
	return strings.TrimRight(base, "/") + "/api/v1/relay/vendor-callback/" + url.PathEscape(t.TaskID) + "?dispatch=" + url.QueryEscape(dispatchID) + "&sig=" + sig
}

func acceptReceipt(tx *gorm.DB, e *taskVendorEvent, disposition string) error {
	if e == nil {
		return nil
	}
	return requireChange(tx.Model(&taskVendorEvent{}).
		Where("task_id=? AND dispatch_id=? AND event_hash=? AND payload_hash=? AND disposition='pending'", e.TaskID, e.DispatchID, e.EventHash, e.PayloadHash).
		Update("disposition", disposition))
}
func vendorReceipt(t *Task, dispatch string, body map[string]any) *taskVendorEvent {
	b, _ := json.Marshal(body)
	payload := digest(string(b))
	eventHash := payload
	if id := extractJSONString(body, "event_id"); id != "" {
		eventHash = digest("event:" + id)
	}
	return &taskVendorEvent{TaskID: t.TaskID, DispatchID: dispatch, EventHash: eventHash, PayloadHash: payload, ObservedHash: digest(extractCallbackUpstreamID(body)), Disposition: "pending"}
}

var errCallbackPayload = errors.New("unrecognized callback")

// The route was sealed by the exact dispatch. Only run the local parser
// here: no credentials, plugins, network I/O or nested service reads.
func (s *Service) validateBindingReceipt(r *taskRun, step *taskStep, raw []byte, remote string) error {
	encoded, err := s.Keyring.Decrypt(r.RouteEnc)
	var route routeSnapshot
	if err != nil || digest(encoded) != step.RouteVersion || json.Unmarshal([]byte(encoded), &route) != nil || route.AdapterVersion != "media-v2" || route.AccountScope != step.AccountScope {
		return errUnavailable
	}
	ad, err := adaptorForTask(step.Provider, route.Forward)
	if err != nil {
		return errUnavailable
	}
	if _, err := parseCallbackResult(ad, raw, remote); err != nil {
		return errCallbackPayload
	}
	return nil
}

func (s *Service) registerReceipt(ctx context.Context, t *Task, receipt *taskVendorEvent, remote string, raw []byte) (bool, error) {
	var process, conflict, pendingBind bool
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Always lock in task -> run -> step -> receipt order.
		var current Task
		lock := clause.Locking{Strength: "UPDATE"}
		if err := tx.Clauses(lock).Where("id=? AND org_id=? AND workflow_version=2", t.ID, t.OrgID).Take(&current).Error; err != nil {
			return err
		}
		var r taskRun
		if err := tx.Clauses(lock).Where("task_id=?", t.TaskID).Take(&r).Error; err != nil {
			return err
		}
		if r.Stage > 1 {
			var prior taskVendorEvent
			err := tx.Where("task_id=? AND dispatch_id=? AND event_hash=?", t.TaskID, receipt.DispatchID, receipt.EventHash).Take(&prior).Error
			if err == nil && prior.PayloadHash == receipt.PayloadHash && prior.Disposition == "applied" {
				return nil
			}
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			var old taskStep
			err = tx.Where("task_id=? AND dispatch_id=? AND stage<?", t.TaskID, receipt.DispatchID, r.Stage).Take(&old).Error
			if err == nil {
				receipt.Disposition = "late"
				if !upstreamTaskIDMatches(old.UpstreamID, remote) || prior.EventHash != "" && prior.PayloadHash != receipt.PayloadHash {
					conflict = true
					receipt.Disposition = "conflict"
					receipt.EventHash = digest("conflicting:" + receipt.PayloadHash)
				}
				return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(receipt).Error
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		var step taskStep
		if err := stepQuery(tx, &r).Clauses(lock).Take(&step).Error; err != nil {
			return err
		}
		*t = current
		t.attachRun(&r)
		var expired bool
		if err := tx.Raw("SELECT clock_timestamp()>=?", r.Deadline).Scan(&expired).Error; err != nil {
			return err
		}
		switch {
		case step.DispatchID != receipt.DispatchID || step.ChannelID != t.ChannelID || step.ChannelConfigID != t.ChannelConfigID ||
			step.CredentialID != t.CredentialID || step.Provider != t.Provider || step.Confirmation == "rejected" ||
			(t.UpstreamTaskID != "" && !upstreamTaskIDMatches(t.UpstreamTaskID, remote)):
			receipt.Disposition = "conflict"
			conflict = true
		case r.Phase == phaseTerminal || expired:
			receipt.Disposition = "late"
		case t.UpstreamTaskID == "":
			if remote == "" || r.Phase != phaseDispatching && r.Phase != phaseConfirming && r.Phase != phaseCancelPending {
				return errRemoteConflict
			}
			if err := s.validateBindingReceipt(&r, &step, raw, remote); err != nil {
				return err
			}
			err := tx.Transaction(func(inner *gorm.DB) error {
				return s.bindStep(inner, t, &r, remote, t.BillingDetail)
			})
			if errors.Is(err, errRemoteConflict) {
				conflict = true
				receipt.Disposition = "conflict"
				break
			}
			if err != nil {
				return err
			}
			if r.ReasonCode == "bind_pending" {
				pendingBind = true
				break
			}
			t.UpstreamTaskID = remote
			t.attachRun(&r)
		}
		ins := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(receipt)
		if ins.Error != nil {
			return ins.Error
		}
		if ins.RowsAffected == 0 {
			var prior taskVendorEvent
			if err := tx.Where("task_id=? AND dispatch_id=? AND event_hash=?", receipt.TaskID, receipt.DispatchID, receipt.EventHash).Take(&prior).Error; err != nil {
				return err
			}
			if prior.PayloadHash != receipt.PayloadHash {
				conflict = true
				receipt.Disposition = "conflict"
				receipt.EventHash = digest("conflicting:" + receipt.PayloadHash)
				return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(receipt).Error
			}
			if prior.Disposition != "pending" {
				return nil
			}
			if receipt.Disposition != "pending" {
				return acceptReceipt(tx, receipt, receipt.Disposition)
			}
		}
		process = receipt.Disposition == "pending"
		return nil
	})
	if err != nil {
		return false, err
	}
	if conflict {
		return false, errRemoteConflict
	}
	if pendingBind {
		return false, errUnavailable
	}
	if process {
		t.receipt = receipt
	}
	return process, nil
}

func (s *Service) progressReceipt(ctx context.Context, t *Task, result QueryResult) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r, err := lockRun(tx, t, false)
		if err != nil {
			return err
		}
		phase := r.Phase
		running := t.Status == StatusQueued && result.Status == StatusRunning
		if running {
			if err := requireChange(tx.Model(&Task{}).Where("id=? AND status=?", t.ID, StatusQueued).Updates(map[string]any{
				"status": StatusRunning, "started_at": gorm.Expr("clock_timestamp()"),
			})); err != nil {
				return err
			}
			if phase == phaseBound {
				phase = phaseRunning
			}
		}
		if result.Status == StatusSucceeded && phase != phaseCancelPending {
			phase = phaseMaterializing
		}
		if running || phase != r.Phase || result.UnknownStatusHash != "" || r.UnknownStatusCount != 0 {
			updates := clearLease()
			// Progress events must preserve Retry-After. Resume a suspended run
			// once its status is known, or fetch a completed artifact immediately.
			resume := r.UnknownStatusCount >= maxUnknownPolls && result.Status != ""
			if r.PollCount > 0 && result.Status != StatusSucceeded && !resume {
				delete(updates, "next_due")
			}
			reason := noteVendorStatus(updates, r, result, false, "")
			if err := advanceRun(tx, r, phase, reason, updates); err != nil {
				return err
			}
		}
		if running {
			if err := queueProgress(tx, r, r.Revision); err != nil {
				return err
			}
		}
		return acceptReceipt(tx, t.receipt, "applied")
	})
}

func (s *Service) handleWorkflowCallback(c *gin.Context, t *Task, raw []byte, body map[string]any) {
	ctx := c.Request.Context()
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	dispatch := c.Query("dispatch")
	if dispatch == "" || !VerifyVendorCallbackSig(t.TaskID+"."+dispatch, meta.SafetyIdentifier, s.CallbackSecret, c.Query("sig")) {
		taskErr(c, 403, "invalid callback signature")
		return
	}
	if challenge, ok := isChallengePayload(body); ok {
		c.JSON(200, gin.H{"challenge": challenge})
		return
	}
	bodySID, headerSID := extractJSONString(body, "safety_identifier"), strings.TrimSpace(c.GetHeader("X-Safety-Identifier"))
	if t.Provider == "midjourney" && !normalizeMJIdentity(raw, body, "") {
		taskErr(c, http.StatusBadRequest, "invalid upstream task id")
		return
	}
	remote, valid := receiptTaskID(body, t.Provider)
	if !valid {
		taskErr(c, http.StatusBadRequest, "invalid upstream task id")
		return
	}
	if t.UpstreamTaskID == "" {
		remote = callbackTaskID(meta, remote)
	}
	if meta.SafetyIdentifier != "" {
		for _, sid := range []string{bodySID, headerSID} {
			if sid != "" && subtle.ConstantTimeCompare([]byte(sid), []byte(meta.SafetyIdentifier)) != 1 {
				taskErr(c, 403, "safety_identifier mismatch")
				return
			}
		}
		if t.UpstreamTaskID == "" && bodySID == "" && headerSID == "" {
			taskErr(c, 403, "safety_identifier required")
			return
		}
	}
	if remote == "" {
		taskErr(c, 400, "upstream task id required")
		return
	}
	receipt := vendorReceipt(t, dispatch, body)
	process, err := s.registerReceipt(ctx, t, receipt, remote, raw)
	if errors.Is(err, errCallbackPayload) {
		taskErr(c, 400, errCallbackPayload.Error())
		return
	}
	if errors.Is(err, errRemoteConflict) {
		taskErr(c, 409, errRemoteConflict.Error())
		return
	}
	if err != nil {
		denyUnavailable(c)
		return
	}
	if !process {
		c.JSON(200, gin.H{"status": "ok"})
		return
	}
	ch := &relay.Channel{}
	if err := s.DB.WithContext(ctx).First(ch, t.ChannelID).Error; err != nil {
		denyUnavailable(c)
		return
	}
	if t.ChannelConfigID != 0 {
		relay.HydrateChannelConfig(s.DB.WithContext(ctx), ch, t.ChannelConfigID)
	}
	if !taskTargetMatches(t, ch) {
		denyUnavailable(c)
		return
	}
	fwd, err := s.fixedRoute(t, ch)
	if err != nil {
		denyUnavailable(c)
		return
	}
	ch = ch.ForTaskContinuation(t.dispatchModel(), t.UpstreamModel)
	ad, err := s.taskAdaptor(ctx, ch, fwd, t.OrgID, t.APIKeyID, t.dispatchModel(), t.TaskID, t)
	if err != nil {
		denyUnavailable(c)
		return
	}
	result, err := parseCallbackResult(ad, raw, t.UpstreamTaskID)
	if err != nil {
		taskErr(c, 400, "unrecognized callback")
		return
	}
	result = result.normalized()
	switch result.Status {
	case StatusSucceeded:
		handled, applyErr := s.applySuccess(ctx, t, result)
		err = applyErr
		if !handled {
			err = s.progressReceipt(ctx, t, result)
		}
	case StatusFailed:
		s.settleFailure(t, result.FailReason, true)
	case StatusCancelled:
		s.settleCancel(t, "cancelled upstream")
	default:
		err = s.progressReceipt(ctx, t, result)
	}
	if err != nil || t.transitionErr != nil {
		// A concurrent winner can already have committed the terminal. Record
		// the late receipt before acknowledging. Other failures are retryable.
		if errors.Is(err, errStaleRun) || errors.Is(t.transitionErr, errStaleRun) {
			if process, retryErr := s.registerReceipt(ctx, t, receipt, remote, raw); retryErr == nil && !process {
				c.JSON(200, gin.H{"status": "ok"})
				return
			}
		}
		denyUnavailable(c)
		return
	}
	s.Wake()
	c.JSON(200, gin.H{"status": "ok"})
}
