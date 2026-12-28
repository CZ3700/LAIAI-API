package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A POST is never replayed. An expired submitting lease without a confirmed
// response ID is deliberately quarantined for reconciliation, not refunded or
// picked up as a new submission.
const (
	responseLeaseSeconds  = 45
	responseNetworkBudget = 25 * time.Second
	responseFirstPoll     = 3
)

var (
	errResponseLease    = errors.New("relay: response job ownership changed")
	errResponseQuota    = errors.New("relay: background response quota exceeded")
	errResponseUnknown  = errors.New("relay: upstream acceptance unknown")
	errResponseRejected = errors.New("relay: upstream refused response")
)

type responseJob struct {
	RequestID                           string `gorm:"primaryKey"`
	OrgID, APIKeyID                     uint64
	Model                               string
	HoldID                              uint64
	Reference                           *string
	ResponseEnc, Route, Funds           string
	State                               string
	Settled, CancelSent                 bool
	UsageJSON                           string
	StatusCode                          int
	Revision, Epoch                     int64
	Owner                               string
	LeaseUntil, NextPoll                int64
	Retries                             int
	SubmittedAt, ExpiresAt, UpdatedUnix int64
}

func (responseJob) TableName() string { return "relay_response_jobs" }

type responseFunds struct {
	Binding                           *pricing.ModelRuleBinding
	Rule                              *pricing.BillingRule
	Price                             *ModelPrice
	Hold, Ratio, Byok, TimeMultiplier decimal.Decimal
	Tier                              string
	QuotaReserved                     bool
	Tokens                            *admission.TokenReservation `json:",omitempty"`
}

func (j *responseJob) terminal() bool {
	switch j.State {
	case "completed", "cancelled", "incomplete", "failed", "rejected":
		return true
	}
	return false
}
func (j *responseJob) canSettle() bool {
	return j.terminal() && !j.Settled && (j.UsageJSON != "" || j.State == "rejected")
}

func (j *responseJob) binding() (*responseBinding, error) {
	var b responseBinding
	if json.Unmarshal([]byte(j.Route), &b) != nil || b.Registration != j.RequestID || !b.Background || b.Model != j.Model || b.ChannelID == 0 || b.Scope == "" {
		return nil, errBindingConflict
	}
	b.Ready = j.State == "completed" && j.Settled
	return &b, nil
}

// The database is the lease clock on every gateway, including in the CAS
// predicate. A process with a drifting local clock cannot steal a live job.
func responseClock(db *gorm.DB) string {
	if db.Dialector.Name() == "sqlite" {
		return "CAST(strftime('%s','now') AS INTEGER)"
	}
	return "floor(extract(epoch from clock_timestamp()))::bigint"
}
func responseNow(db *gorm.DB) (int64, error) {
	var ts int64
	err := db.Raw("SELECT " + responseClock(db)).Scan(&ts).Error
	return ts, err
}

// All gateways lock the key before its ledger hold. Limited keys acquire
// that lock with the reservation itself. New jobs require a live key row.
func (f *responseFunds) reserveQuota(tx *gorm.DB, key *identity.APIKey, now time.Time) error {
	if f.QuotaReserved {
		ok, err := identity.ReserveKeyQuotaForOrg(tx, key.OrgID, key.ID, f.Hold, now)
		if err == nil && !ok {
			return errResponseQuota
		}
		return err
	}
	exists, err := identity.LockKeyQuotaForOrg(tx, key.OrgID, key.ID)
	if err == nil && !exists {
		return identity.ErrKeyInvalid
	}
	return err
}

func (r *Relay) stageResponse(ctx context.Context, key *identity.APIKey, inv *invocation.Invocation, e *protocolEnvelope, funds responseFunds) (*responseJob, error) {
	if r.Keyring == nil || e.targetProfile.RetentionSeconds <= 0 {
		return nil, errBindingConflict
	}
	route, err := json.Marshal(e.target)
	if err != nil {
		return nil, err
	}
	plan, err := json.Marshal(funds)
	if err != nil {
		return nil, err
	}
	j := &responseJob{RequestID: inv.RequestID, OrgID: key.OrgID, APIKeyID: key.ID, Model: inv.Model, State: "submitting", Revision: 1, Epoch: 1, Owner: newRequestID(), Route: string(route), Funds: string(plan)}
	err = r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := responseNow(tx)
		if err != nil {
			return err
		}
		j.SubmittedAt = now
		j.UpdatedUnix = now
		j.ExpiresAt = now + min(int64(e.targetProfile.RetentionSeconds), int64(localResponseRetention/time.Second))
		j.LeaseUntil = now + responseLeaseSeconds
		j.NextPoll = j.LeaseUntil
		if err := funds.reserveQuota(tx, key, time.Unix(now, 0)); err != nil {
			return err
		}
		// Distinct from synchronous usage: the startup sweep must never free
		// a background hold while an external operation may still be active.
		hold, already, err := ledger.CreateHoldSharded(tx, key.OrgID, ledger.AccountUserCredit, inv.RequestID, ledger.HoldInput{
			IdempotencyKey: "response:" + inv.RequestID, Amount: funds.Hold, RefType: "response", RefID: inv.RequestID,
		})
		if err != nil {
			return err
		}
		if already {
			// A prior reservation never authorizes another upstream POST.
			return errBindingConflict
		}
		if err := checkCreditAccount(tx, key.OrgID, hold.AccountID); err != nil {
			return err
		}
		j.HoldID = hold.ID
		if err := tx.Create(j).Error; err != nil {
			return err
		}
		return invocation.BeginResponse(tx, inv)
	})
	return j, err
}

func (r *Relay) findResponse(ctx context.Context, key *identity.APIKey, id string) (*responseJob, error) {
	if !validResponseID(id) {
		return nil, nil
	}
	db := r.DB.WithContext(ctx)
	var job responseJob
	q := db.Where("org_id=? AND api_key_id=? AND reference=? AND expires_at > "+responseClock(db), key.OrgID, key.ID, responseReference(key.OrgID, key.ID, id)).Take(&job)
	if errors.Is(q.Error, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if q.Error != nil {
		return nil, q.Error
	}
	return &job, nil
}

func (j *responseJob) cas(db *gorm.DB) *gorm.DB {
	return db.Model(&responseJob{}).Where("request_id=? AND org_id=? AND api_key_id=? AND revision=? AND epoch=? AND owner=? AND settled=FALSE", j.RequestID, j.OrgID, j.APIKeyID, j.Revision, j.Epoch, j.Owner)
}

// A time predicate on UPDATE can be evaluated before a lock-only wait.
// On PostgreSQL lock the current CAS version first, then check the clock.
// A lost owner cannot commit the observation and a new owner cannot start
// work against a locator that already expired during the wait.
func (j *responseJob) timedCAS(db *gorm.DB, claim bool) *gorm.DB {
	clock := responseClock(db)
	condition := "lease_until > " + clock
	if claim {
		condition = "lease_until <= " + clock + " AND expires_at > " + clock
	}
	if db.Dialector.Name() != "postgres" {
		return j.cas(db).Where(condition)
	}
	held := j.cas(db).Select("request_id, lease_until, expires_at").Clauses(clause.Locking{Strength: "UPDATE"})
	return db.Model(&responseJob{}).Where("request_id=(WITH held AS MATERIALIZED (?) SELECT request_id FROM held WHERE "+condition+")", held)
}

func responseChanged(q *gorm.DB) error {
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		return errResponseLease
	}
	return nil
}

// Persist the unique cancel intent before doing I/O. A lost cancel ACK may
// cause a later GET, never a second POST, even after a gateway restart.
func (r *Relay) claimResponse(ctx context.Context, j *responseJob, sendCancel bool) error {
	if r.draining.Load() {
		return errResponseLease
	}
	db := r.DB.WithContext(ctx)
	clock := responseClock(db)
	owner := newRequestID()
	q := j.timedCAS(db, true)
	if sendCancel {
		q = q.Where("cancel_sent=FALSE")
	}
	err := responseChanged(q.Updates(map[string]any{
		"owner": owner, "epoch": j.Epoch + 1, "revision": j.Revision + 1,
		"lease_until":  gorm.Expr(clock+" + ?", responseLeaseSeconds),
		"updated_unix": gorm.Expr(clock), "cancel_sent": j.CancelSent || sendCancel,
	}))
	if err == nil {
		j.Owner = owner
		j.Epoch++
		j.Revision++
		j.CancelSent = j.CancelSent || sendCancel
	}
	return err
}

// An interrupted POST and a crashed submitter share the same fenced
// transition. Keep both reservations and annotate the invocation atomically.
// If this transaction fails, the expired submitting lease can be recovered.
func (j *responseJob) markAcceptanceUnknown(db *gorm.DB, expired bool) error {
	err := db.Transaction(func(tx *gorm.DB) error {
		clock := responseClock(tx)
		var q *gorm.DB
		if expired {
			q = j.cas(tx).Where("lease_until <= " + clock)
		} else {
			q = j.timedCAS(tx, false)
		}
		q = q.Where("state='submitting' AND reference IS NULL").Updates(map[string]any{
			"state": "uncertain", "status_code": http.StatusBadGateway, "revision": j.Revision + 1,
			"lease_until": 0, "owner": "", "updated_unix": gorm.Expr(clock),
		})
		if err := responseChanged(q); err != nil {
			return err
		}
		return invocation.MarkResponseUncertain(tx, j.RequestID, j.OrgID, j.APIKeyID)
	})
	if err == nil {
		j.State, j.Owner, j.StatusCode, j.LeaseUntil = "uncertain", "", http.StatusBadGateway, 0
		j.Revision++
	}
	return err
}

// Store only a verified observation, never a prompt, a returned output item
// or an upstream error body. A separate CAS then settles from this durable
// observation. A crash at either boundary requires at most a GET.
func (r *Relay) observeResponse(ctx context.Context, j *responseJob, res *nativeResponse, status int, dispatchError error) error {
	db := r.DB.WithContext(ctx)
	now, err := responseNow(db)
	if err != nil {
		return err
	}
	next := *j
	next.Revision++
	next.Owner = ""
	next.LeaseUntil = 0
	next.UpdatedUnix = now
	next.NextPoll = now + responseFirstPoll
	switch {
	case errors.Is(dispatchError, errResponseRejected) && j.State == "submitting":
		next.State = "rejected"
		next.StatusCode = status
	case dispatchError != nil || res == nil:
		if j.State == "submitting" {
			return j.markAcceptanceUnknown(db, false)
		}
		next.Retries = min(next.Retries+1, 10)
		next.NextPoll = now + min(int64(responseFirstPoll)<<next.Retries, 60)
	default:
		if !validResponseID(res.ID) || j.terminal() && j.State != res.Status || j.State == "in_progress" && res.Status == "queued" {
			return errBindingConflict
		}
		ref := responseReference(j.OrgID, j.APIKeyID, res.ID)
		if j.Reference == nil {
			if j.State != "submitting" {
				return errBindingConflict
			}
			next.Reference = &ref
			next.ResponseEnc, err = r.Keyring.Encrypt(res.ID)
			if err != nil {
				return err
			}
		} else if *j.Reference != ref {
			return errBindingConflict
		}
		next.State = res.Status
		next.StatusCode = status
		next.Retries = 0
		if next.terminal() {
			u, err := res.usage()
			if err != nil {
				return err
			}
			if u.Present {
				encoded, err := json.Marshal(u)
				if err != nil {
					return err
				}
				next.UsageJSON = string(encoded)
			}
		}
	}
	if next.canSettle() {
		next.NextPoll = now
	}
	q := j.timedCAS(db, false).Updates(map[string]any{
		"reference": next.Reference, "response_enc": next.ResponseEnc, "state": next.State, "owner": "", "lease_until": 0,
		"retries": next.Retries, "status_code": next.StatusCode, "usage_json": next.UsageJSON, "next_poll": next.NextPoll,
		"revision": next.Revision, "updated_unix": now,
	})
	if err := responseChanged(q); err != nil {
		return err
	}
	*j = next
	if j.canSettle() {
		// The live sender owns its measured observation.
		return r.commitResponse(ctx, j)
	}
	return nil
}

func (f *responseFunds) cost(u usage) (decimal.Decimal, string, error) {
	cw5m, cw1h := u.CacheWrites()
	if f.Rule != nil {
		actual, reason := computeBillingRuleActual(f.Binding, f.Rule, u, cw5m, cw1h, u.AudioIn(), f.Ratio, f.Byok, f.TimeMultiplier, f.Tier)
		return actual, reason, nil
	}
	if f.Price == nil {
		return decimal.Zero, "", errBindingConflict
	}
	actual := f.Price.ChatCost(u.PromptTokens, u.Cached(), u.CompletionTokens).
		Add(f.Price.CacheWriteSurcharge(cw5m, cw1h)).
		Add(f.Price.AudioSurcharge(u.AudioIn(), u.AudioOut())).Mul(f.Ratio).Mul(f.Byok).Round(8)
	return actual, fmt.Sprintf("model=%s in=%d cached=%d out=%d ×%s", f.Price.Model, u.PromptTokens, u.Cached(), u.CompletionTokens, f.Ratio), nil
}

// Shard account IDs are cached. Confirm ownership of the row actually
// reserved by the ledger before committing a new charge or accepting a replay.
func checkCreditAccount(tx *gorm.DB, orgID, accountID uint64) error {
	err := tx.Select("id").Where("id = ? AND org_id = ? AND type = ?", accountID, orgID, ledger.AccountUserCredit).
		Take(&ledger.Account{}).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		ledger.InvalidateOrgMetaCache(tx, orgID)
	}
	return err
}

// A terminal observation can outlive its original key. Match the immutable
// reservation and lock its owner in the same transaction as the settlement.
func (j *responseJob) lockResponseHold(tx *gorm.DB, amount decimal.Decimal) (*ledger.Hold, error) {
	lock := clause.Locking{Strength: "UPDATE"}
	var h ledger.Hold
	if err := tx.Clauses(lock).
		Where("id = ? AND idempotency_key = ? AND ref_type = ? AND ref_id = ?", j.HoldID, "response:"+j.RequestID, "response", j.RequestID).
		Take(&h).Error; err != nil {
		return nil, err
	}
	if !h.Amount.Round(8).Equal(amount.Round(8)) {
		return nil, errBindingConflict
	}
	if err := checkCreditAccount(tx.Clauses(lock), j.OrgID, h.AccountID); err != nil {
		return nil, err
	}
	return &h, nil
}

// settleResponse resumes a durable observation without a network request.
// A crashed observer may have lost its buffered detail. Replay the same event
// key, never replacing a richer measurement which was already persisted.
func (r *Relay) settleResponse(ctx context.Context, j *responseJob) error {
	if err := r.commitResponse(ctx, j); err != nil {
		return err
	}
	a := invocation.Attempt{
		RequestID: j.RequestID, OrgID: j.OrgID, Attempt: 1, EventSeq: int(j.Epoch),
		Protocol: "responses", Operation: "responses", AdapterVersion: "native-v1",
		Terminal: j.State, Effect: "accepted", Delivery: "none", StatusCode: j.StatusCode,
		CreatedAt: time.Unix(j.UpdatedUnix, 0).UTC(),
	}
	if b, err := j.binding(); err == nil {
		a.ChannelID, a.ConfigID = b.ChannelID, b.ConfigID
	}
	// A prior cancel intent can be followed by an ordinary GET. In that
	// case the job cannot prove the last verb, so keep the generic operation.
	if j.Epoch > 1 && !j.CancelSent {
		a.Operation = "task_poll"
	}
	switch j.State {
	case "cancelled":
		a.Terminal = "canceled"
	case "rejected":
		a.Terminal, a.Effect, a.ErrorFamily = "failed", "rejected", "rejected"
	case "failed":
		a.ErrorFamily = "upstream"
	}
	var u usage
	if j.UsageJSON != "" && json.Unmarshal([]byte(j.UsageJSON), &u) == nil {
		a.OutputTokens, a.UsagePresent = u.CompletionTokens, true
	}
	r.Rec.RecordAttempt(a)
	return nil
}

func (r *Relay) commitResponse(ctx context.Context, j *responseJob) error {
	var f responseFunds
	if !j.canSettle() || json.Unmarshal([]byte(j.Funds), &f) != nil {
		return errBindingConflict
	}
	var u usage
	actual := decimal.Zero
	inv := &invocation.Invocation{OrgID: j.OrgID, APIKeyID: j.APIKeyID, RequestID: j.RequestID, Status: invocation.StatusUpstreamError, StatusCode: j.StatusCode, FinishReason: j.State}
	var detail string
	if j.State != "rejected" {
		if json.Unmarshal([]byte(j.UsageJSON), &u) != nil {
			return errBindingConflict
		}
		u.Present = true
		var err error
		actual, detail, err = f.cost(u)
		if err != nil {
			return err
		}
		inv.PromptTokens, inv.CompletionTokens, inv.CostUSD = u.PromptTokens, u.CompletionTokens, actual
		inv.UsageSource = invocation.UsageSourceUpstream
		inv.CachedTokens, inv.ReasoningTokens = u.Cached(), u.CompletionTokensDetails.ReasoningTokens
		inv.ResponseContent = buildUsageOnlyJSON(u)
		inv.BillingDetail = pricing.FormatBillingDetail(detail, f.Ratio.Mul(f.Binding.EffectiveDiscount()).Mul(f.Byok), pricing.DiscountSourceLabel(f.Binding, f.Ratio, f.Byok), f.Hold, actual, pricing.CurrencyUnit(r.DB))
	}
	if j.State == "completed" {
		inv.Status = invocation.StatusSuccess
	} else {
		inv.ErrorBrief = "background response " + j.State
	}
	err := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := responseNow(tx)
		if err != nil {
			return err
		}
		inv.DurationMs = int(max(int64(0), now-j.SubmittedAt) * 1000)
		q := j.cas(tx).Where("state=? AND lease_until=0 AND hold_id=?", j.State, j.HoldID).
			Updates(map[string]any{"settled": true, "revision": j.Revision + 1, "updated_unix": now})
		if err := responseChanged(q); err != nil {
			return err
		}
		exists, err := identity.LockKeyQuotaForOrg(tx, j.OrgID, j.APIKeyID)
		if err != nil {
			return err
		}
		hold, err := j.lockResponseHold(tx, f.Hold)
		if err != nil {
			return err
		}
		if j.State == "rejected" {
			if err := ledger.Release(tx, hold.ID); err != nil {
				return err
			}
		} else {
			if _, err := ledger.SettleHoldExact(tx, hold.ID, actual, "response", j.RequestID, detail); err != nil {
				return err
			}
		}
		if exists {
			if f.QuotaReserved {
				// Refund exactly the stored reservation, even when the original
				// estimate carried more precision than NUMERIC(20,8).
				err = identity.AdjustReservedKeyUsage(tx, j.OrgID, j.APIKeyID, actual.Sub(hold.Amount), time.Unix(j.SubmittedAt, 0))
			} else {
				err = identity.RecordUnlimitedKeyUsage(tx, j.APIKeyID, actual, time.Unix(now, 0))
			}
			if err != nil {
				return err
			}
		}
		return r.Rec.FinishResponse(tx, inv)
	})
	if err != nil {
		return err
	}
	j.Settled = true
	j.Revision++
	if err := r.windows.ReconcileReservation(ctx, f.Tokens, u.PromptTokens+u.CompletionTokens); err != nil {
		r.Log.Warn("background token reconciliation uncertain", "request_id", j.RequestID)
	}
	return nil
}
