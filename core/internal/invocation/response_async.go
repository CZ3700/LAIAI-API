package invocation

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// BeginResponse records one pending invocation in the same transaction as the
// hold. It is not a successful or billable call at this point.
func BeginResponse(tx *gorm.DB, inv *Invocation) error {
	pending := *inv
	pending.ActionType = ActionTypeFor(pending.Modality, "")
	pending.Status = "pending"
	pending.StatusCode = 202
	pending.FinishReason = "submitted"
	return tx.Create(&pending).Error
}

// The archiver locks hot rows before moving them. Match its lock and follow a
// completed move into the cold table without changing the log ID or owner.
func pendingResponse(tx *gorm.DB, requestID string, orgID, keyID uint64) (*gorm.DB, *Invocation, error) {
	for _, table := range []string{(Invocation{}).TableName(), (InvocationArchive{}).TableName()} {
		owner := func() *gorm.DB {
			return tx.Table(table).Where("request_id=? AND org_id=? AND api_key_id=? AND status='pending'", requestID, orgID, keyID)
		}
		var row Invocation
		err := owner().Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id,org_id,api_key_id,user_id,model,modality,channel_id,action_type,created_at").Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		return owner().Where("id=?", row.ID), &row, nil
	}
	return nil, nil, gorm.ErrRecordNotFound
}

// FinishResponse runs only under the response job's settlement CAS. Keeping the
// daily rollup here avoids counting each status poll as a new generation.
func (r *Recorder) FinishResponse(tx *gorm.DB, inv *Invocation) error {
	pending, row, err := pendingResponse(tx, inv.RequestID, inv.OrgID, inv.APIKeyID)
	if err != nil {
		return err
	}
	row.Status, row.StatusCode, row.FinishReason = inv.Status, inv.StatusCode, inv.FinishReason
	row.PromptTokens, row.CompletionTokens, row.CachedTokens, row.ReasoningTokens = inv.PromptTokens, inv.CompletionTokens, inv.CachedTokens, inv.ReasoningTokens
	row.DurationMs, row.CostUSD, row.UsageSource = inv.DurationMs, inv.CostUSD, inv.UsageSource
	row.ErrorBrief, row.ResponseContent, row.BillingDetail = inv.ErrorBrief, inv.ResponseContent, inv.BillingDetail
	result := pending.Select("status", "status_code", "finish_reason", "prompt_tokens", "completion_tokens", "cached_tokens", "reasoning_tokens", "duration_ms", "cost_usd", "usage_source", "error_brief", "response_content", "billing_detail").Updates(row)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("invocation: response was already finalized")
	}
	var location *time.Location
	if r != nil {
		location = r.location()
	}
	return UpsertDailyStatRows(tx, AggregateDailyStats([]*Invocation{row}, location))
}

const ResponseAcceptanceUnknown = "response_acceptance_unknown"

// MarkResponseUncertain annotates the one original pending invocation. Never
// finalize it or increment the billing rollup until acceptance is reconciled.
func MarkResponseUncertain(tx *gorm.DB, requestID string, orgID, keyID uint64) error {
	pending, _, err := pendingResponse(tx, requestID, orgID, keyID)
	if err != nil {
		return err
	}
	q := pending.Updates(map[string]any{
		"status_code":         502,
		"finish_reason":       "acceptance_unknown",
		"upstream_error_code": ResponseAcceptanceUnknown,
		"error_brief":         "background response acceptance unknown, do not resubmit",
	})
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		return errors.New("invocation: pending response missing")
	}
	return nil
}
