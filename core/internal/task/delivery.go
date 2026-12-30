package task

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

type transactionalNotifier interface {
	EnqueueTaskTx(*gorm.DB, string, uint64, string, map[string]any) ([]string, error)
}

type taskDelivery struct {
	EventID, TaskID, TargetType, TargetID, Status, ResultClass string
	Attempt                                                    int
	LeaseEpoch                                                 uint64
}

func (s *Service) WorkerReady() bool {
	if s == nil {
		return false
	}
	_, ok := s.Notify.(transactionalNotifier)
	return ok && s.DB != nil && s.Keyring != nil && s.Client != nil && s.Rec != nil && s.Forward != nil && s.AssetConverter != nil && len(s.CallbackSecret) > 0
}

func ensureDelivery(tx *gorm.DB, e taskEvent, kind, id, status string) error {
	row := taskDelivery{EventID: e.EventID, TaskID: e.TaskID, TargetType: kind, TargetID: id, Status: status}
	return tx.Create(&row).Error
}

func (s *Service) queueTerminal(tx *gorm.DB, t *Task, r *taskRun, event taskEvent) error {
	var final Task
	if err := tx.Where("id=? AND org_id=? AND workflow_version=2", t.ID, t.OrgID).First(&final).Error; err != nil {
		return err
	}
	if final.FinishedAt == nil {
		return errStaleRun
	}
	status, code, brief, notifyEvent := invocation.StatusUpstreamError, 502, "task failed", eventTaskFailed
	if event.ReasonCode == submitRejected && final.Status == StatusFailed && parseTaskRequestMeta(final.RequestMetaJSON).Host != nil {
		code, brief = http.StatusBadRequest, "invalid_input"
	}
	if final.Status == StatusSucceeded {
		status, code, brief, notifyEvent = invocation.StatusSuccess, 200, "", eventTaskCompleted
	}
	if final.Status == StatusCancelled {
		code, brief = 499, "task cancelled"
	}
	inv := &invocation.Invocation{
		RequestID: final.TaskID, OrgID: final.OrgID, UserID: final.UserID, APIKeyID: final.APIKeyID,
		Model: final.Model, Modality: final.Modality, ChannelID: final.ChannelID, Provider: final.Provider,
		ChannelConfigID: final.ChannelConfigID, GroupName: final.GroupName,
		Status: status, StatusCode: code, ErrorBrief: brief, Attempts: r.Attempt,
		CompletionTokens: final.ActualTokens, CostUSD: final.CostUSD, UsageSource: event.UsageSource,
		ForwardRuleEID: final.ForwardRuleEID, BillingRulePID: final.BillingRulePID,
		UpstreamCostRatio: final.UpstreamCostRatio, BillingDetail: final.BillingDetail,
		DurationMs: max(0, int(final.FinishedAt.Sub(final.SubmittedAt).Milliseconds())),
		CreatedAt:  *final.FinishedAt,
	}
	if r.Stage > 1 || r.Attempt > 0 {
		s.Rec.ProjectTaskAttemptsTx(tx, inv, func(sp *gorm.DB) ([]invocation.Attempt, error) {
			return terminalAttempts(sp, r, &final, event)
		})
	}
	if err := s.Rec.RecordTaskTx(tx, event.EventID, inv); err != nil {
		return err
	}
	if err := ensureDelivery(tx, event, "invocation", final.TaskID, "acknowledged"); err != nil {
		return err
	}
	notify, ok := s.Notify.(transactionalNotifier)
	if !ok {
		return errors.New("task: transactional notifications unavailable")
	}
	ids, err := notify.EnqueueTaskTx(tx, event.EventID, final.OrgID, notifyEvent, map[string]any{
		"task_id": final.TaskID, "model": final.Model, "status": final.Status, "cost_usd": final.CostUSD.StringFixed(8),
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := ensureDelivery(tx, event, "notification", id, "acknowledged"); err != nil {
			return err
		}
	}
	if r.CallbackEnc == "" {
		return nil
	}
	// A client that has not yet received progress now needs only the terminal.
	if err := tx.Model(&taskDelivery{}).Where("task_id=? AND target_type='customer' AND status='pending'", t.TaskID).
		Updates(map[string]any{"status": "skipped", "result_class": "superseded"}).Error; err != nil {
		return err
	}
	return ensureDelivery(tx, event, "customer", digest(r.CallbackEnc), "pending")
}

func queueProgress(tx *gorm.DB, r *taskRun, revision uint64) error {
	if r.CallbackEnc == "" {
		return nil
	}
	event := taskEvent{EventID: idgen.NewTaskLogID(), TaskID: r.TaskID, Revision: revision, Kind: "progress", Status: StatusRunning}
	if err := tx.Create(&event).Error; err != nil {
		return err
	}
	return ensureDelivery(tx, event, "customer", digest(r.CallbackEnc), "pending")
}

// Claim one item at a time. A concurrent terminal cannot overtake in-flight
// progress. An expired sending lease is recovered with the same event ID.
func (s *Service) claimDelivery(ctx context.Context) (*taskDelivery, error) {
	if s.draining.Load() {
		return nil, nil
	}
	var d taskDelivery
	res := s.DB.WithContext(ctx).Raw(`WITH candidate AS (
        SELECT d.event_id,d.target_id FROM task_deliveries d JOIN task_events e USING(event_id)
        WHERE d.target_type='customer' AND e.version=2 AND d.expires_at>clock_timestamp()
          AND ((d.status='pending' AND d.next_due<=clock_timestamp()) OR (d.status='sending' AND d.lease_until<=clock_timestamp()))
          AND NOT EXISTS (SELECT 1 FROM task_deliveries other WHERE other.task_id=d.task_id
             AND other.target_type='customer' AND other.target_id=d.target_id AND other.event_id<>d.event_id AND other.status='sending')
        ORDER BY d.next_due,d.event_id LIMIT 1 FOR UPDATE OF d SKIP LOCKED
    )
    UPDATE task_deliveries d SET status='sending',lease_epoch=d.lease_epoch+1,
        lease_until=clock_timestamp()+interval '45 seconds',attempt=d.attempt+1
    FROM candidate c WHERE d.event_id=c.event_id AND d.target_id=c.target_id AND d.target_type='customer'
    RETURNING d.*`).Scan(&d)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	return &d, nil
}

// DeliverOnce owns only HTTP delivery. Local invocation and notification
// outbox receipts are durably written in the terminal transaction.
func (s *Service) DeliverOnce(ctx context.Context, batch int) int {
	if s == nil || s.draining.Load() || s.DB == nil || s.DB.Dialector.Name() != "postgres" {
		return 0
	}
	if cfg, err := s.policy(ctx); err != nil || cfg.PauseDelivery {
		return 0
	}
	db := s.DB.WithContext(ctx)
	db.Model(&taskDelivery{}).Where("target_type='customer' AND expires_at<=clock_timestamp() AND (status='pending' OR (status='sending' AND lease_until<=clock_timestamp()))").
		Updates(map[string]any{"status": "review", "result_class": "expired", "lease_until": nil})
	count := 0
	for ctx.Err() == nil && count < batch {
		item, err := s.claimDelivery(ctx)
		if err != nil || item == nil {
			break
		}
		count++
		status, reason, delay := s.deliverCustomer(ctx, item)
		if status == "" {
			// Lost ownership during preparation. Leave any successor's state alone.
			break
		}
		updates := map[string]any{"status": status, "result_class": reason, "lease_until": nil}
		if status == "pending" {
			updates["next_due"] = gorm.Expr("clock_timestamp()+? * interval '1 ms'", delay.Milliseconds())
		}
		// A late HTTP result cannot acknowledge an expired delivery. Lock the
		// exact attempt first, then check its time window on the database clock.
		res := db.Model(&taskDelivery{}).Where(`(event_id,target_type,target_id) IN (
            WITH held AS MATERIALIZED (
                SELECT event_id,target_type,target_id,lease_until FROM task_deliveries
                WHERE event_id=? AND target_type='customer' AND target_id=? AND lease_epoch=? AND status='sending'
                FOR UPDATE
            ) SELECT event_id,target_type,target_id FROM held WHERE lease_until>clock_timestamp()
        )`, item.EventID, item.TargetID, item.LeaseEpoch).Updates(updates)
		if requireChange(res) != nil {
			break
		}
	}
	return count
}

func scheduleRetry(attempt int, reason string, after time.Duration) (string, string, time.Duration) {
	steps := [...]int{2, 10, 60, 300, 900}
	if attempt < 1 || attempt > len(steps) {
		return "review", reason, 0
	}
	delay := time.Duration(steps[attempt-1]) * time.Second
	return "pending", reason, max(after, delay+time.Duration(rand.Int64N(int64(delay/4))))
}

type deliveryWindow struct {
	Phase, CallbackEnc string
	Expired            bool
	RemainingMS        int64 `gorm:"column:remaining_ms"`
}

// Authorize only the current attempt. Keep the same run-before-delivery
// ordering as terminal transitions. The row locks end with the SELECT, before
// any network I/O. Waiting for a lock must not extend the allowed send window.
func deliveryBeforeSend(db *gorm.DB, item *taskDelivery, t *Task) (deliveryWindow, bool, error) {
	var window deliveryWindow
	check := db.Raw(`WITH held AS MATERIALIZED (
        SELECT r.phase,r.callback_enc,d.lease_until,d.expires_at
        FROM task_runs r JOIN task_deliveries d USING(task_id)
        WHERE r.task_id=? AND r.org_id=? AND r.api_key_id=?
          AND d.event_id=? AND d.target_type='customer' AND d.target_id=?
          AND d.status='sending' AND d.lease_epoch=? AND d.attempt=?
        FOR SHARE OF r FOR UPDATE OF d
    )
    SELECT phase,callback_enc,expires_at<=clock_timestamp() AS expired,
           floor(extract(epoch FROM (LEAST(lease_until,expires_at)-statement_timestamp()))*1000)::bigint AS remaining_ms
    FROM held WHERE lease_until>clock_timestamp()`,
		t.TaskID, t.OrgID, t.APIKeyID, item.EventID, item.TargetID, item.LeaseEpoch, item.Attempt).Scan(&window)
	return window, check.RowsAffected == 1, check.Error
}

func (s *Service) deliverCustomer(ctx context.Context, item *taskDelivery) (string, string, time.Duration) {
	var e taskEvent
	db := s.DB.WithContext(ctx)
	t, err := readTaskSnapshot(ctx, s, func(view *Service) (*Task, error) {
		if err := view.DB.Where("event_id=? AND task_id=?", item.EventID, item.TaskID).Take(&e).Error; err != nil {
			return nil, err
		}
		t, err := view.taskWithRun(ctx, view.DB.Where("task_id=? AND workflow_version=2", item.TaskID))
		if err != nil {
			return nil, err
		}
		if t.Status == e.Status && digest(t.run.CallbackEnc) == item.TargetID {
			if err := view.loadCustomerView(ctx, t, nil); err != nil {
				return nil, err
			}
		}
		return t, nil
	})
	if err != nil {
		return scheduleRetry(item.Attempt, "store", 0)
	}
	if e.Kind == "progress" && t.Phase == phaseTerminal {
		return "skipped", "superseded", 0
	}
	if t.Status != e.Status || digest(t.run.CallbackEnc) != item.TargetID {
		return "review", "target_changed", 0
	}
	target, err := s.Keyring.Decrypt(t.run.CallbackEnc)
	if err != nil {
		return scheduleRetry(item.Attempt, "keyring", 0)
	}
	if err := relay.ValidateAdvancedUpstreamURL(target, relay.AllowPrivateFromDB(s.DB)); err != nil {
		return "review", "blocked_address", 0
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	payload, err := json.Marshal(buildClientCallbackPayload(t, meta))
	if err != nil {
		return "review", "payload", 0
	}
	reqCtx, cancel := context.WithTimeout(ctx, clientCallbackTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return "review", "invalid_target", 0
	}
	event := map[string]string{StatusRunning: "task.running", StatusSucceeded: eventTaskCompleted, StatusFailed: eventTaskFailed, StatusCancelled: "task.cancelled"}[t.Status]
	ts := fmt.Sprint(s.Now().Unix())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "laiai-callback/1")
	req.Header.Set("X-Task-Id", t.TaskID)
	req.Header.Set("X-Event", event)
	req.Header.Set("X-Event-ID", item.EventID)
	req.Header.Set("X-LAIAI-Timestamp", ts)
	if meta.SafetyIdentifier != "" {
		req.Header.Set("X-Safety-Identifier", meta.SafetyIdentifier)
	}
	var setting struct{ Secret string }
	if err := db.Table("organizations").Select("notify_webhook_secret_enc AS secret").Where("id=?", t.OrgID).Take(&setting).Error; err != nil {
		return scheduleRetry(item.Attempt, "store", 0)
	}
	if setting.Secret != "" {
		secret, err := s.Keyring.Decrypt(setting.Secret)
		if err != nil || secret == "" {
			return scheduleRetry(item.Attempt, "keyring", 0)
		}
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write([]byte(ts + "."))
		_, _ = mac.Write(payload)
		req.Header.Set("X-LAIAI-Signature", "t="+ts+",v1="+hex.EncodeToString(mac.Sum(nil)))
	}
	client := *s.callbackHTTPClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	// Signing can outlast the lease. An empty result abandons this attempt.
	// Receivers must still deduplicate by event ID if an ACK was lost.
	started := time.Now()
	latest, owned, err := deliveryBeforeSend(db.WithContext(reqCtx), item, t)
	if err != nil {
		return scheduleRetry(item.Attempt, "store", 0)
	}
	if !owned {
		return "", "", 0
	}
	if latest.Expired {
		return "review", "expired", 0
	}
	if e.Kind == "progress" && latest.Phase == phaseTerminal {
		return "skipped", "superseded", 0
	}
	if digest(latest.CallbackEnc) != item.TargetID {
		return "review", "target_changed", 0
	}
	// Use a local monotonic duration, not a comparison between wall clocks.
	// Include the trip to the database in the time budget.
	sendCtx, stop := context.WithDeadline(reqCtx, started.Add(time.Duration(latest.RemainingMS)*time.Millisecond))
	defer stop()
	if sendCtx.Err() != nil {
		return "", "", 0
	}
	resp, err := client.Do(req.WithContext(sendCtx))
	if err != nil {
		return scheduleRetry(item.Attempt, "network", 0)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	code := resp.StatusCode
	if code >= 200 && code < 300 {
		return "acknowledged", "2xx", 0
	}
	if code == 408 || code == 429 || code >= 500 {
		return scheduleRetry(item.Attempt, "retryable_http", retryAfter(resp.Header))
	}
	return "review", "rejected_http", 0
}

// ReplayDelivery requeues an operator-reviewed item without minting a new ID.
func (s *Service) ReplayDelivery(ctx context.Context, orgID uint64, eventID string) error {
	return ReplayDeliveryTx(s.DB.WithContext(ctx), orgID, eventID)
}

// ReplayDeliveryTx permits the administration handler to include its audit in
// the same transaction. Only a reviewed, non-progress item may be retried when
// a later terminal superseded the original delivery.
func ReplayDeliveryTx(tx *gorm.DB, orgID uint64, eventID string) error {
	if orgID == 0 || eventID == "" {
		return gorm.ErrRecordNotFound
	}
	res := tx.Model(&taskDelivery{}).
		Where(`event_id=? AND target_type='customer' AND status='review' AND EXISTS(
		  SELECT 1 FROM task_runs r JOIN task_events e ON e.task_id=r.task_id
		  WHERE r.org_id=? AND r.task_id=task_deliveries.task_id AND e.event_id=task_deliveries.event_id
		    AND (r.phase<>'terminal' OR e.kind='terminal'))`, eventID, orgID).
		Updates(map[string]any{"status": "pending", "next_due": gorm.Expr("clock_timestamp()"), "attempt": 0, "expires_at": gorm.Expr("clock_timestamp()+interval '24 hours'")})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
