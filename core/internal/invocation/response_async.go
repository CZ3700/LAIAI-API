package invocation

import (
	"errors"
	"time"

	"gorm.io/gorm"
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

// FinishResponse runs only under the response job's settlement CAS. Keeping the
// daily rollup here avoids counting each status poll as a new generation.
func (r *Recorder) FinishResponse(tx *gorm.DB, inv *Invocation) error {
	var row Invocation
	if err := tx.Where("request_id=? AND org_id=? AND api_key_id=? AND status='pending'", inv.RequestID, inv.OrgID, inv.APIKeyID).Take(&row).Error; err != nil {
		return err
	}
	row.Status, row.StatusCode, row.FinishReason = inv.Status, inv.StatusCode, inv.FinishReason
	row.PromptTokens, row.CompletionTokens, row.CachedTokens, row.ReasoningTokens = inv.PromptTokens, inv.CompletionTokens, inv.CachedTokens, inv.ReasoningTokens
	row.DurationMs, row.CostUSD, row.UsageSource = inv.DurationMs, inv.CostUSD, inv.UsageSource
	row.ErrorBrief, row.ResponseContent, row.BillingDetail = inv.ErrorBrief, inv.ResponseContent, inv.BillingDetail
	result := tx.Model(&row).Where("status='pending'").Select("status", "status_code", "finish_reason", "prompt_tokens", "completion_tokens", "cached_tokens", "reasoning_tokens", "duration_ms", "cost_usd", "usage_source", "error_brief", "response_content", "billing_detail").Updates(&row)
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
	return UpsertDailyStatRows(tx, AggregateDailyStats([]*Invocation{&row}, location))
}

const ResponseAcceptanceUnknown = "response_acceptance_unknown"

// MarkResponseUncertain annotates the one original pending invocation. Never
// finalize it or increment the billing rollup until acceptance is reconciled.
func MarkResponseUncertain(tx *gorm.DB, requestID string, orgID, keyID uint64) error {
	q := tx.Model(&Invocation{}).Where("request_id=? AND org_id=? AND api_key_id=? AND status='pending'", requestID, orgID, keyID).Updates(map[string]any{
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
