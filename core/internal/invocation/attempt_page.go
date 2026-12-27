package invocation

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"
)

// AttemptLog is the complete set of aggregate fields needed for a timeline.
// Do not load request content, credentials or diagnostic fields on this path.
type AttemptLog struct {
	OrgID                    uint64
	RequestID, Model, Status string
	Attempts                 int
}

func LoadAttemptLog(ctx context.Context, db *gorm.DB, org, id uint64) (AttemptLog, error) {
	if org == 0 {
		return AttemptLog{}, gorm.ErrRecordNotFound
	}
	return attemptLog(ctx, db, org, id)
}

// LoadAdminAttemptLog is only for the dedicated, audited platform admin
// route. Subsequent reads are scoped to the organization on this exact row.
func LoadAdminAttemptLog(ctx context.Context, db *gorm.DB, id uint64) (AttemptLog, error) {
	return attemptLog(ctx, db, 0, id)
}

func attemptLog(ctx context.Context, db *gorm.DB, org, id uint64) (AttemptLog, error) {
	var rec AttemptLog
	read := func(q *gorm.DB) error {
		if org != 0 {
			q = q.Where("org_id=?", org)
		}
		return q.Select("org_id,request_id,model,status,attempts").Where("id=?", id).Take(&rec).Error
	}
	db = db.WithContext(ctx)
	err := read(HotTable(db))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = read(ArchiveTable(db))
	}
	return rec, err
}

const attemptPageSize = 128

type AttemptCursor struct {
	Attempt, EventSeq int
}

type AttemptPage struct {
	Rows                           []Attempt
	Expected, Recorded             int64
	HasMore, Complete, SafeToRetry bool
}

// LoadAttemptPage uses a single read-only snapshot for page and coverage.
// The compound key is unique and both indices are positive. The number of
// distinct attempts must reach the aggregate's count with no holes. Within
// each attempt, count must reach its largest sequence. Only the latest event
// of an attempt determines whether that attempt remains unresolved.
func LoadAttemptPage(ctx context.Context, db *gorm.DB, log AttemptLog, after AttemptCursor) (AttemptPage, error) {
	if log.OrgID == 0 || log.RequestID == "" {
		return AttemptPage{}, gorm.ErrRecordNotFound
	}
	var page AttemptPage
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var totals struct {
			Recorded, Attempts, Highest, Slots, Unresolved, Effects int64
		}
		if err := tx.Raw(`WITH events AS (
			SELECT attempt,event_seq,terminal,delivery,effect,committed,
			       row_number() OVER (PARTITION BY attempt ORDER BY event_seq DESC) AS pos
			  FROM invocation_attempts WHERE org_id=? AND request_id=?
		)
		SELECT count(*) AS recorded, count(*) FILTER (WHERE pos=1) AS attempts,
		       coalesce(max(attempt),0) AS highest,
		       coalesce(sum(event_seq) FILTER (WHERE pos=1),0) AS slots,
		       count(*) FILTER (WHERE pos=1 AND terminal NOT IN
		          ('completed','incomplete','failed','truncated','refused','timeout','canceled','cancelled','billing_error')
		           AND NOT (terminal='draft_ready' AND attempt<?)) AS unresolved,
		       count(*) FILTER (WHERE committed OR delivery<>'none' OR effect NOT IN ('not_sent','rejected')) AS effects
		  FROM events`, log.OrgID, log.RequestID, log.Attempts).Scan(&totals).Error; err != nil {
			return err
		}
		page.Recorded = totals.Recorded
		page.Expected = int64(log.Attempts) + totals.Slots - totals.Attempts
		page.Complete = log.Attempts > 0 && totals.Highest == int64(log.Attempts) && totals.Attempts == totals.Highest &&
			totals.Recorded == totals.Slots && totals.Unresolved == 0 && log.Status != "pending" && log.Status != "pending_usage"
		page.SafeToRetry = page.Complete && log.Status == StatusUpstreamError && totals.Effects == 0

		q := tx.Where("org_id=? AND request_id=?", log.OrgID, log.RequestID)
		if after.Attempt > 0 {
			q = q.Where("(attempt,event_seq) > (?,?)", after.Attempt, after.EventSeq)
		}
		if err := q.Order("attempt,event_seq").Limit(attemptPageSize + 1).Find(&page.Rows).Error; err != nil {
			return err
		}
		if len(page.Rows) > attemptPageSize {
			page.HasMore = true
			page.Rows = page.Rows[:attemptPageSize]
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return AttemptPage{}, err
	}
	return page, nil
}
