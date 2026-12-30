package invocation

import (
	"errors"

	"gorm.io/gorm"
)

// RecordTaskTx persists a terminal task and its seven-dimensional daily rollup
// in the caller's transaction. The durable event receipt survives log archival.
// This path deliberately bypasses Record's best-effort in-memory queue.
func (r *Recorder) RecordTaskTx(tx *gorm.DB, eventID string, inv *Invocation) error {
	if tx == nil || inv == nil || eventID == "" || inv.RequestID == "" || inv.OrgID == 0 {
		return errors.New("invocation: missing task identity")
	}
	ins := tx.Exec(`INSERT INTO task_invocation_receipts(event_id,task_id,org_id) VALUES(?,?,?)
        ON CONFLICT DO NOTHING`, eventID, inv.RequestID, inv.OrgID)
	if ins.Error != nil {
		return ins.Error
	}
	if ins.RowsAffected == 0 {
		var n int64
		if err := tx.Table("task_invocation_receipts").Where("event_id=? AND task_id=? AND org_id=?", eventID, inv.RequestID, inv.OrgID).Count(&n).Error; err != nil {
			return err
		}
		if n != 1 {
			return errors.New("invocation: conflicting task receipt")
		}
		return nil
	}
	inv.ActionType = ActionTypeFor(inv.Modality, inv.ActionType)
	// Task URLs, media bodies, vendor errors and callbacks are not log fields.
	inv.RequestContent, inv.ResponseContent, inv.UpstreamReqContent, inv.PendingContent = "", "", "", nil
	if err := tx.Create(inv).Error; err != nil {
		return err
	}
	return UpsertDailyStatRows(tx, AggregateDailyStats([]*Invocation{inv}, r.location()))
}
