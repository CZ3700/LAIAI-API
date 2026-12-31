package task

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

func (s *Service) leaseDuration() time.Duration {
	if s.PollLease > 0 {
		return s.PollLease
	}
	return 30 * time.Second
}

const duePageSize = 256

type pollScan struct {
	cutoff    time.Time
	taskID    string
	boundOnly bool
}

const boundPollPhase = "r.phase IN ('bound','running','materializing')"

// PollBoundDue only advances already-bound jobs between regular scans.
// Recovery, cancellations, staged submissions and cleanup stay on PollOnce.
// The indexed probe fixes a cutoff but grants no lease. Recheck the phase
// both on the tenant page and under the claim lock.
func (s *Service) PollBoundDue(ctx context.Context) int {
	if ctx.Err() != nil || s.draining.Load() {
		return 0
	}
	if s.DB == nil || s.DB.Dialector.Name() != "postgres" {
		return 0
	}
	probe, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	var cutoff time.Time
	res := s.DB.WithContext(probe).Raw(`SELECT statement_timestamp() WHERE EXISTS (
		SELECT 1 FROM task_runs r JOIN tasks t ON t.task_id=r.task_id
		WHERE r.phase <> 'terminal' AND `+boundPollPhase+`
		  AND r.next_due <= statement_timestamp() AND r.deadline > statement_timestamp()
		  AND r.unknown_status_count < ? AND (r.lease_until IS NULL OR r.lease_until <= statement_timestamp())
		  AND t.workflow_version=2 AND t.status IN ('queued','running') AND t.upstream_task_id<>''
	)`, maxUnknownPolls).Scan(&cutoff)
	cancel()
	if res.Error != nil || res.RowsAffected != 1 || cutoff.IsZero() {
		return 0
	}
	return s.scanDue(ctx, pollScan{cutoff: cutoff, boundOnly: true})
}

// pollsOnly is a conservative hint for this scan, never a claim. Any
// active legacy task, non-poll phase, elapsed deadline, old window or
// expiring replay key requires the full maintenance path. Let the next
// wakeup or tick observe changes after this snapshot. The usual page
// and lease queries still recheck the current time and ownership.
func (s *Service) pollsOnly(ctx context.Context) bool {
	var only bool
	res := s.DB.WithContext(ctx).Raw(`/* media_poll_only */
        SELECT NOT EXISTS (
            SELECT 1 FROM tasks WHERE workflow_version=1 AND status IN ('queued','running')
        ) AND NOT EXISTS (
            SELECT 1 FROM task_runs WHERE phase<>'terminal'
              AND (phase NOT IN ('bound','running','materializing')
                   OR bind_deadline<=statement_timestamp() OR deadline<=statement_timestamp())
        ) AND NOT EXISTS (
            SELECT 1 FROM task_runs WHERE phase='terminal' AND idempotency_key IS NOT NULL
              AND retain_until<=statement_timestamp()
        ) AND NOT EXISTS (
            SELECT 1 FROM task_create_windows WHERE minute<floor(extract(epoch FROM statement_timestamp())/60)-2
        )`).Scan(&only)
	return res.Error == nil && res.RowsAffected == 1 && only
}

// A wall clock step can move a new next_due behind this scan's fixed cutoff.
// Only send exclusions when we actually see a previously claimed task.
// Refill from the database so even a full page of repeats cannot hide the tail.
func (s *Service) nextPollPage(ctx context.Context, scan pollScan, claimed map[string]struct{}) ([]string, error) {
	ids, err := s.duePage(ctx, scan, nil)
	if err != nil || len(claimed) == 0 {
		return ids, err
	}
	for _, id := range ids {
		if _, seen := claimed[id]; seen {
			return s.duePage(ctx, scan, slices.Collect(maps.Keys(claimed)))
		}
	}
	return ids, nil
}

// Carry tenant turns across refills, even with a single slot. These IDs
// grant no lease. A scan cutoff may be in the future after a clock step.
// Bound it by statement time here (indexable), live time under the lock.
func (s *Service) duePage(ctx context.Context, scan pollScan, excluded []string) ([]string, error) {
	var ids []string
	err := s.DB.WithContext(ctx).Raw(`SELECT r.task_id
            FROM task_runs r JOIN tasks t ON t.task_id=r.task_id
            WHERE t.workflow_version=2 AND t.status IN ('queued','running')
              AND ((r.phase IN ('bound','running','materializing','cancel_pending') AND t.upstream_task_id<>'')
                OR (r.phase='reserved' AND r.stage=2))
              AND (NOT ? OR `+boundPollPhase+`)
              AND r.task_id <> ALL(COALESCE(?::varchar[], '{}'))
              AND r.unknown_status_count<? AND r.next_due<=LEAST(?::timestamptz,statement_timestamp())
              AND r.deadline>clock_timestamp()
              AND (r.lease_until IS NULL OR r.lease_until<=clock_timestamp())
            ORDER BY row_number() OVER (PARTITION BY r.org_id ORDER BY r.next_due,r.task_id),
                     r.next_due,r.task_id
            LIMIT ?`, scan.boundOnly, pollTaskIDs(excluded), maxUnknownPolls, scan.cutoff, duePageSize).Scan(&ids).Error
	return ids, err
}

// Preserve a single statement shape as the number of free slots changes.
// A pgx array stays one bound argument, unlike an IN list expanded by GORM.
// Claim inputs are at most one due page. The array never outlives the query.
func pollTaskIDs(ids []string) pgtype.Array[string] {
	return pgtype.Array[string]{
		Elements: ids,
		Dims:     []pgtype.ArrayDimension{{Length: int32(len(ids)), LowerBound: 1}},
		Valid:    true,
	}
}

// Keep the projection together with the scan targets. This is the whole
// persisted taskRun, not a reduced view of the task's routing and ownership.
const claimedRunColumns = `r.task_id, r.initial_request_id, r.org_id, r.api_key_id,
    r.model, r.action, r.parent_id, r.origin_provider, r.cascade_bucket,
    r.request_hash, r.idempotency_key, r.retain_until, r.phase, r.reason_code,
    r.stage, r.attempt, r.revision, r.bind_deadline, r.deadline, r.next_due,
    r.lease_owner, r.lease_epoch, r.lease_until, r.poll_count, r.unknown_status_hash,
    r.unknown_status_count, r.admitted, r.asset_reuse_disabled, r.callback_enc, r.route_enc`

// The task comes from the locked row, the run from the update that acquired the lease.
const claimedTaskColumns = `picked.workflow_version, picked.id, picked.task_id, picked.org_id, picked.user_id,
    picked.api_key_id, picked.model, picked.upstream_model, picked.modality, picked.action,
    picked.channel_id, picked.provider, picked.status, picked.progress, picked.fail_reason,
    picked.upstream_task_id, picked.result_url, picked.result_ref, picked.hold_id, picked.credential_id,
    picked.est_tokens, picked.actual_tokens, picked.cost_usd, picked.upstream_cost_ratio,
    picked.price_out_usd_per_1m, picked.price_per_call_usd, picked.hold_amount_usd, picked.group_ratio,
    picked.submitted_at, picked.started_at, picked.finished_at, picked.updated_at,
    picked.forward_rule_eid, picked.billing_rule_pid, picked.features_json, picked.request_meta_json,
    picked.time_multiplier, picked.billing_detail, picked.poll_attempts, picked.group_name, picked.channel_config_id`

func readClaimedTasks(rows *sql.Rows, limit int) ([]Task, error) {
	defer rows.Close()
	tasks := make([]Task, 0, limit)
	for rows.Next() {
		r := new(taskRun)
		tasks = append(tasks, Task{})
		t := &tasks[len(tasks)-1]
		err := rows.Scan(&r.TaskID, &r.InitialRequestID, &r.OrgID, &r.APIKeyID,
			&r.Model, &r.Action, &r.ParentID, &r.OriginProvider, &r.CascadeBucket,
			&r.RequestHash, &r.IdempotencyKey, &r.RetainUntil, &r.Phase, &r.ReasonCode,
			&r.Stage, &r.Attempt, &r.Revision, &r.BindDeadline, &r.Deadline, &r.NextDue,
			&r.LeaseOwner, &r.LeaseEpoch, &r.LeaseUntil, &r.PollCount, &r.UnknownStatusHash,
			&r.UnknownStatusCount, &r.Admitted, &r.AssetReuseDisabled, &r.CallbackEnc, &r.RouteEnc,
			&t.WorkflowVersion, &t.ID, &t.TaskID, &t.OrgID, &t.UserID,
			&t.APIKeyID, &t.Model, &t.UpstreamModel, &t.Modality, &t.Action,
			&t.ChannelID, &t.Provider, &t.Status, &t.Progress, &t.FailReason,
			&t.UpstreamTaskID, &t.ResultURL, &t.ResultRef, &t.HoldID, &t.CredentialID,
			&t.EstTokens, &t.ActualTokens, &t.CostUSD, &t.UpstreamCostRatio,
			&t.PriceOutUSDPer1M, &t.PricePerCallUSD, &t.HoldAmountUSD, &t.GroupRatio,
			&t.SubmittedAt, &t.StartedAt, &t.FinishedAt, &t.UpdatedAt,
			&t.ForwardRuleEID, &t.BillingRulePID, &t.FeaturesJSON, &t.RequestMetaJSON,
			&t.TimeMultiplier, &t.BillingDetail, &t.PollAttempts, &t.GroupName, &t.ChannelConfigID)
		if err != nil {
			return nil, err
		}
		if r.TaskID != t.TaskID || t.WorkflowVersion != 2 {
			return nil, errStaleRun
		}
		t.attachRun(r)
		t.owned = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return tasks, nil
}

// Lock the parent and its run without waiting. A renewal might hold only
// the run, in which case a free sibling must still proceed. Recheck live
// eligibility on UPDATE, since a due page conveys no ownership.
func (s *Service) claimDue(ctx context.Context, candidates []string, scan pollScan) ([]Task, error) {
	if len(candidates) == 0 || s.draining.Load() || s.DB.DryRun {
		return nil, nil
	}
	var rows []Task
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		claimed, err := tx.Statement.ConnPool.QueryContext(ctx, `WITH picked AS MATERIALIZED (
            SELECT t.* FROM tasks t
            JOIN task_runs s ON s.task_id=t.task_id
            WHERE t.task_id=ANY($1::varchar[]) AND t.workflow_version=2 AND t.status IN ('queued','running')
            ORDER BY t.task_id FOR UPDATE OF t,s SKIP LOCKED
        )
        UPDATE task_runs r SET lease_owner=$2,lease_epoch=r.lease_epoch+1,
            lease_until=clock_timestamp()+$3 * interval '1 ms'
        FROM picked WHERE picked.task_id=r.task_id
            AND ((picked.upstream_task_id<>'' AND r.phase IN ('bound','running','materializing','cancel_pending')) OR (r.stage=2 AND r.phase='reserved'))
            AND (r.lease_until IS NULL OR r.lease_until<=clock_timestamp())
            AND (r.next_due<=LEAST($4::timestamptz,clock_timestamp()) OR r.task_id=$5)
            AND (NOT $7 OR `+boundPollPhase+`)
            AND r.unknown_status_count<$6 AND r.deadline>clock_timestamp()
        RETURNING `+claimedRunColumns+", "+claimedTaskColumns,
			pollTaskIDs(candidates), randHex(16), s.leaseDuration().Milliseconds(),
			scan.cutoff, scan.taskID, maxUnknownPolls, scan.boundOnly,
		)
		if err != nil {
			return err
		}
		rows, err = readClaimedTasks(claimed, len(candidates))
		return err
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Service) pollDue(ctx context.Context, id string) int {
	var cutoff time.Time
	if err := s.DB.WithContext(ctx).Raw("SELECT clock_timestamp()").Scan(&cutoff).Error; err != nil {
		return 0
	}
	return s.scanDue(ctx, pollScan{cutoff: cutoff, taskID: id})
}

func (s *Service) scanDue(ctx context.Context, scan pollScan) int {
	// The cutoff was just read from PostgreSQL. Start tracking elapsed time
	// here so time spent waiting to claim a page is counted exactly once.
	clock := pollClock{base: scan.cutoff, started: time.Now()}
	slots := s.PollConcurrency
	if slots <= 0 {
		slots = 16
	}
	var page []string
	if scan.taskID != "" {
		slots = 1
		page = []string{scan.taskID}
	}
	total, busy, pageStart := 0, 0, -1
	more := scan.taskID == ""
	claimed := make(map[string]struct{})
	finished := make(chan struct{}, slots)
	for ctx.Err() == nil && !s.draining.Load() {
		if len(page) == 0 {
			// A page entirely locked by peers must not spin until they finish.
			if !more || total == pageStart {
				break
			}
			pageStart = total
			var err error
			page, err = s.nextPollPage(ctx, scan, claimed)
			if err != nil || len(page) == 0 {
				if err != nil && ctx.Err() == nil {
					s.Log.Warn("task due scan failed")
				}
				break
			}
			more = len(page) == duePageSize
		}
		busy = waitForPollSlots(finished, busy)
		n := min(slots-busy, len(page))
		rows, err := s.claimDue(ctx, page[:n], scan)
		page = page[n:]
		if err != nil {
			if ctx.Err() == nil {
				s.Log.Warn("task lease claim failed")
			}
			break
		}
		total += len(rows)
		busy += len(rows)
		var reads *pollReads
		if len(rows) > 1 {
			reads = &pollReads{}
		}
		for i := range rows {
			if more {
				claimed[rows[i].TaskID] = struct{}{}
			}
			go func() {
				s.pollLeased(ctx, &rows[i], reads, clock)
				finished <- struct{}{}
			}()
		}
	}
	// The caller must never sweep, resume legacy work or exit while a
	// worker from this scan could still own a renewal or a database write.
	for range busy {
		<-finished
	}
	return total
}

// Refill once half the slots are free or the coalescing window ends.
// Drain any completions already waiting before the next claim.
func waitForPollSlots(finished <-chan struct{}, busy int) int {
	if busy > 0 && busy == cap(finished) {
		<-finished
		busy--
		if busy > cap(finished)/2 {
			timer := time.NewTimer(2 * time.Millisecond)
			defer timer.Stop()
		batch:
			for busy > cap(finished)/2 {
				select {
				case <-finished:
					busy--
				case <-timer.C:
					break batch
				}
			}
		}
	}
	// Only this scanner receives completions. Include those already queued
	// when the timer fires, the batch fills or the next page arrives.
	for range len(finished) {
		<-finished
		busy--
	}
	return busy
}

// A WHERE time predicate alone can be evaluated before a row-lock wait.
// Keep the clock check outside the materialized lock acquisition, including
// on lease renewal. A peer that only locks the row need not change its version.
func ownedRun(db *gorm.DB, r *taskRun) *gorm.DB {
	return db.Model(&taskRun{}).Where(`task_id=(
    WITH held AS MATERIALIZED (
      SELECT task_id,lease_until,deadline FROM task_runs
      WHERE task_id=? AND lease_owner=? AND lease_epoch=? AND revision=? AND phase<>'terminal'
      FOR UPDATE
    ) SELECT task_id FROM held
      WHERE lease_until>clock_timestamp() AND deadline>clock_timestamp()
    )`, r.TaskID, r.LeaseOwner, r.LeaseEpoch, r.Revision)
}

// A lower bound on database time. A backward step must not shorten a lease
// renewal or turn a fresh Retry-After into an immediately eligible poll.
type pollClock struct {
	base, started time.Time
}

func (c pollClock) now() time.Time {
	return c.base.Add(time.Since(c.started))
}

func (s *Service) pollLeased(parent context.Context, t *Task, reads *pollReads, clock pollClock) {
	if t.run.LeaseUntil == nil {
		return
	}
	// A later database grant can raise this bound. Capture it once, before
	// either renewal or enhanced dispatch can replace the original lease.
	granted := t.run.LeaseUntil.Add(-s.leaseDuration().Truncate(time.Millisecond))
	if granted.After(clock.now()) {
		clock = pollClock{base: granted, started: time.Now()}
	}
	if t.Stage == 2 && t.Phase == phaseReserved {
		if t.ReasonCode == submitRejected {
			// A known rejection authorizes only retrying the refund.
			t.terminalReason = submitRejected
			s.settleFailure(t, submitRejected, false)
			return
		}
		s.runEnhancement(parent, t, clock)
		return
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	// Fast polls end before renewal, so only start a goroutine when due.
	// A change of ownership invalidates the immutable lease and cancels HTTP.
	lease := *t.run
	interval := max(time.Millisecond, s.leaseDuration()/3)
	renewal := time.AfterFunc(interval, func() {
		defer close(done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		for ctx.Err() == nil {
			res := ownedRun(s.DB.WithContext(ctx), &lease).
				Update("lease_until", gorm.Expr(
					"GREATEST(lease_until,GREATEST(clock_timestamp(),?::timestamptz)+? * interval '1 ms')",
					clock.now(), s.leaseDuration().Milliseconds()))
			if requireChange(res) != nil {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
	defer func() {
		cancel()
		if !renewal.Stop() {
			<-done
		}
	}()
	result, after, reason := s.readRemote(ctx, t, reads)
	if ctx.Err() != nil {
		return
	}
	switch result.Status {
	case StatusSucceeded:
		if handled, err := s.applySuccess(ctx, t, result); handled {
			if err != nil && !errors.Is(err, errStaleRun) {
				s.Log.Warn("task completion unavailable", "task", t.TaskID)
			}
			return
		}
		reason = "artifact_pending"
	case StatusFailed:
		if t.Provider == xaiProvider {
			t.terminalReason = result.FailReason
			s.settleTerminalRelease(t, StatusFailed, result.FailReason, true, 502, result)
			return
		}
		s.settleFailure(t, result.FailReason, true)
		return
	case StatusCancelled:
		s.settleCancel(t, "cancelled upstream")
		return
	}
	if err := s.finishPoll(ctx, t, clock.now(), result, after, reason); err != nil && !errors.Is(err, errStaleRun) && ctx.Err() == nil {
		s.Log.Warn("task poll progress commit failed", "task", t.TaskID)
	}
}

func (s *Service) continuationChannel(ctx context.Context, t *Task) (*relay.Channel, uint64, string, string, error) {
	ch, err := s.loadPollChannel(ctx, t, nil)
	if err != nil {
		return nil, 0, "", "", errUnavailable
	}
	id, credential, enc, err := s.taskCredential(ctx, t, ch)
	if err != nil {
		return nil, 0, "", "", errUnavailable
	}
	return ch, id, credential, enc, nil
}

func (s *Service) loadPollChannel(ctx context.Context, t *Task, reads *pollReads) (*relay.Channel, error) {
	ch, err := reads.channel(ctx, t, func() (*relay.Channel, error) {
		return relay.LoadChannelForID(s.DB.WithContext(ctx), t.ChannelID)
	})
	if err != nil {
		return nil, errUnavailable
	}
	if t.ChannelConfigID != 0 {
		relay.HydrateChannelConfig(s.DB.WithContext(ctx), ch, t.ChannelConfigID)
	}
	if !taskTargetMatches(t, ch) {
		return nil, errUnavailable
	}
	return ch.ForTaskContinuation(t.dispatchModel(), t.UpstreamModel), nil
}

func (s *Service) readRemote(ctx context.Context, t *Task, reads *pollReads) (QueryResult, time.Duration, string) {
	ch, err := s.loadPollChannel(ctx, t, reads)
	if err != nil {
		return QueryResult{}, 0, "credential_unavailable"
	}
	route, reason := s.resolvePollRoute(ctx, t, ch)
	if reason != "" {
		return QueryResult{}, 0, reason
	}
	ad := route.adapter
	ctx, err = s.authorizeVeo(ctx, ad, route.id, route.credential)
	if err != nil {
		return QueryResult{}, 0, "credential_unavailable"
	}
	if _, ok := ad.(midjourneyTask); ok {
		ad = midjourneyTask{mode: mjMode(parseTaskRequestMeta(t.RequestMetaJSON).InboundPath)}
	}
	req, err := buildTaskQueryRequest(ctx, ad, ch, route.forward, route.credential, t.UpstreamTaskID)
	if err != nil {
		return QueryResult{}, 0, "query_invalid"
	}
	if route.direct == nil && s.validateDispatchCredential(ctx, ch, t.OrgID, route.id, t.dispatchModel(), route.enc) != nil {
		return QueryResult{}, 0, "credential_unavailable"
	}
	slot, err := s.checkedContinuationSlot(ctx, t, ch, t.run.PollCount, func(slot *dispatchSlot) error {
		if route.direct != nil {
			return route.direct.Validate(slot.Context, &slot.credential)
		}
		if usesNativeTask(ch.Provider, ch.Converter) && !s.acceptsNativeTask(slot.Context, t.OrgID, t.APIKeyID, t.TaskID) {
			return relay.ErrAdapterUnavailable
		}
		return slot.credential.Validate(slot.Context, s.DB, ch, t.OrgID, route.id, t.dispatchModel(), route.enc)
	})
	if err != nil {
		return QueryResult{}, 0, "dispatch_unavailable"
	}
	defer slot.Close()
	slot.sent = true
	resp, err := s.adapterClient(ad).Do(req.WithContext(slot.Context))
	if err != nil {
		slot.outcome(nil, err)
		return QueryResult{}, 0, "query_unavailable"
	}
	defer resp.Body.Close()
	slot.credential.Record(ctx, s.DB, ch, route.id, t.dispatchModel(), route.enc, resp)
	after := retryAfter(resp.Header)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		slot.outcome(resp, nil)
		return QueryResult{}, after, "query_unavailable"
	}
	result, err := parseTaskQuery(ad, resp, t.UpstreamTaskID)
	slot.outcome(resp, err)
	if err != nil {
		return QueryResult{}, after, "query_unrecognized"
	}
	return result.normalized(), after, ""
}

func retryAfter(h http.Header) time.Duration {
	raw := strings.TrimSpace(h.Get("Retry-After"))
	if n, err := strconv.ParseInt(raw, 10, 32); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	if next, err := http.ParseTime(raw); err == nil {
		return max(0, time.Until(next))
	}
	return 0
}

func pollDelay(r *taskRun, after time.Duration) time.Duration {
	base := time.Second
	if r.Phase == phaseRunning {
		base = 2 * time.Second
	}
	backoff := min(30*time.Second, base<<min(r.PollCount/3, 5))
	return max(after, backoff+time.Duration(rand.Int64N(int64(backoff/4))))
}

// Unknown dialects must not silently look like progress. Cap consecutive
// automatic reads, retain the hash for diagnostics, and continue accepting
// signed callbacks until the original deadline.
const maxUnknownPolls = 3

func noteVendorStatus(updates map[string]any, r *taskRun, result QueryResult, poll bool, reason string) string {
	if result.UnknownStatusHash != "" {
		updates["unknown_status_hash"] = result.UnknownStatusHash
		if poll {
			updates["unknown_status_count"] = r.UnknownStatusCount + 1
			if r.UnknownStatusCount+1 >= maxUnknownPolls {
				updates["next_due"] = r.Deadline
			}
		}
		return "unknown_status"
	}
	if result.Status != "" && r.UnknownStatusCount != 0 {
		updates["unknown_status_count"] = 0
	}
	return reason
}

func (s *Service) finishPoll(ctx context.Context, t *Task, observed time.Time, result QueryResult, after time.Duration, reason string) error {
	r := t.run
	phase := r.Phase
	running := result.Status == StatusRunning && t.Status == StatusQueued
	if phase != phaseCancelPending {
		if result.Status == StatusRunning {
			phase = phaseRunning
		}
		if reason == "artifact_pending" {
			phase = phaseMaterializing
		}
	}
	delay := pollDelay(r, after)
	if s.simpleRunningPoll(t, result, reason) {
		return s.writeRunningPoll(ctx, t, delay, observed)
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{"poll_attempts": gorm.Expr("poll_attempts+1")}
		if t.Provider == xaiProvider && result.VendorProgress > 0 && result.VendorProgress < 100 {
			updates["progress"] = gorm.Expr("GREATEST(progress,?)", result.VendorProgress)
		}
		if running {
			updates["status"] = StatusRunning
			updates["started_at"] = gorm.Expr("clock_timestamp()")
		}
		res := tx.Model(&Task{}).Where("id=? AND workflow_version=2 AND status=? AND channel_id=? AND upstream_task_id=?", t.ID, t.Status, t.ChannelID, t.UpstreamTaskID).Updates(updates)
		if err := requireChange(res); err != nil {
			return err
		}
		progress := map[string]any{
			"phase": phase, "reason_code": reason, "poll_count": r.PollCount + 1, "revision": r.Revision + 1,
			"next_due":    gorm.Expr("LEAST(deadline,GREATEST(clock_timestamp(),?::timestamptz)+? * interval '1 ms')", observed, delay.Milliseconds()),
			"lease_owner": "", "lease_until": nil,
		}
		progress["reason_code"] = noteVendorStatus(progress, r, result, true, reason)
		if err := requireChange(ownedRun(tx, r).Updates(progress)); err != nil {
			return err
		}
		if running {
			return queueProgress(tx, r, r.Revision+1)
		}
		return nil
	})
}
