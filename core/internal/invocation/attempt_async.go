package invocation

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AttemptsEnabled reports whether detail storage accepts new observations.
// Critical async events and aggregate receipts do not depend on this flag.
func (r *Recorder) AttemptsEnabled() bool {
	return r != nil && r.attempts.input != nil && !r.attempts.paused.Load() && !r.closing.Load()
}

// ProjectTaskAttemptsTx projects immutable workflow steps in the same commit
// as their terminal event. A missing/expired partition must neither abort the
// workflow nor leak an uncommitted observation to the recorder's async queue.
func (r *Recorder) ProjectTaskAttemptsTx(tx *gorm.DB, inv *Invocation, load func(*gorm.DB) ([]Attempt, error)) {
	enabled := r.AttemptsEnabled()
	// In the caller's transaction GORM uses a savepoint. Bound contention
	// against partition maintenance and restore the caller's lock budget.
	err := tx.Transaction(func(sp *gorm.DB) error {
		var previous string
		if err := sp.Raw("SHOW lock_timeout").Scan(&previous).Error; err != nil {
			return err
		}
		if err := sp.Exec("SET LOCAL lock_timeout = '50ms'").Error; err != nil {
			return err
		}
		rows, err := load(sp)
		if err != nil {
			return err
		}
		// The workflow counter starts over at each stage. Preserve the full
		// attempt count even when detail capture is paused or storage fails.
		inv.Attempts = max(inv.Attempts, len(rows))
		if enabled && len(rows) > 0 {
			if err := sp.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
				return err
			}
		}
		return sp.Exec("SELECT set_config('lock_timeout', ?, true)", previous).Error
	})
	if r == nil || r.attempts.input == nil || r.attempts.paused.Load() {
		return
	}
	if err != nil || !enabled {
		total := r.attempts.dropped.Add(int64(inv.Attempts))
		if err != nil {
			r.log.Warn("async attempt detail unavailable", "dropped", inv.Attempts, "total", total)
		}
	}
}
