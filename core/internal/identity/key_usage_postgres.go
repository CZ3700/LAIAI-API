package identity

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// A single cursor works because Flush serializes statements for this writer.
// Record never waits for the cursor, a connection or a previous flush.
type usageWriter struct {
	id          string
	serial      chan struct{}
	sequence    int64
	pending     *usageStatement
	unconfirmed atomic.Int64
	failures    atomic.Uint64
	drainFailed atomic.Bool
}

func newUsageWriter() *usageWriter {
	var id [16]byte
	rand.Read(id[:])
	return &usageWriter{id: hex.EncodeToString(id[:]), serial: make(chan struct{}, 1)}
}

type usageStatement struct {
	query string
	args  []any
	count int
}

type UsageWriteStats struct {
	Unconfirmed int64  `json:"unconfirmed_keys"`
	Failures    uint64 `json:"write_failures"`
	DrainFailed bool   `json:"drain_failed"`
}

func (c *KeyUsageCoalescer) WriteStats() (UsageWriteStats, bool) {
	if c == nil || c.writer == nil {
		return UsageWriteStats{}, false
	}
	w := c.writer
	return UsageWriteStats{Unconfirmed: w.unconfirmed.Load(), Failures: w.failures.Load(), DrainFailed: w.drainFailed.Load()}, true
}

func (c *KeyUsageCoalescer) writePostgresUsage(db *gorm.DB, ids []uint64, batch map[uint64]usageWindow) error {
	write := func(chunk []uint64) error {
		w := c.writer
		w.sequence++
		w.pending = usageUpdate(w.id, w.sequence, chunk, batch)
		err := c.confirmUsage(db)
		// Only an explicit data or constraint refusal of the very first
		// execution permits isolating keys. A lost reply never takes this path.
		if err != nil && refusedUsageData(err) {
			w.pending = nil
			w.unconfirmed.Store(0)
		}
		return err
	}
	requeue := func(rest []uint64) {
		for _, id := range rest {
			c.enqueue(id, batch[id])
		}
	}
	var errs []error
	for start := 0; start < len(ids); {
		end := min(start+coalescerBatchSize, len(ids))
		err := write(ids[start:end])
		if err == nil {
			start = end
			continue
		}
		if c.writer.pending != nil {
			// Only the current chunk may already have committed. It owns its
			// values until confirmed, so put back only keys never attempted.
			requeue(ids[end:])
			return errors.Join(append(errs, err)...)
		}
		if end == start+1 {
			errs = append(errs, err)
			requeue(ids[start:end])
			start = end
			continue
		}
		for i := start; i < end; i++ {
			if err := write(ids[i : i+1]); err != nil {
				errs = append(errs, err)
				if c.writer.pending != nil {
					requeue(ids[i+1:])
					return errors.Join(errs...)
				}
				requeue(ids[i : i+1])
			}
		}
		start = end
	}
	return errors.Join(errs...)
}

func refusedUsageData(err error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if pg, ok := err.(*pgconn.PgError); ok && pg != nil {
			return len(pg.Code) == 5 && (pg.Code[:2] == "22" || pg.Code[:2] == "23")
		}
	}
	return false
}

func (c *KeyUsageCoalescer) confirmUsage(db *gorm.DB) error {
	w := c.writer
	s := w.pending
	if err := db.Exec(s.query, s.args...).Error; err != nil {
		w.failures.Add(1)
		w.unconfirmed.Store(int64(s.count))
		return err
	}
	c.FlushOps.Add(int64(s.count))
	w.pending = nil
	w.unconfirmed.Store(0)
	return nil
}

// Advance the cursor and add usage atomically, even for a one-key chunk.
// Retransmitting this statement after a lost reply has no effect if it already
// committed. A late writer cannot roll another writer's period back.
func usageUpdate(writer string, seq int64, ids []uint64, deltas map[uint64]usageWindow) *usageStatement {
	values, args := usageValues(writer, seq, ids, deltas)
	q := `WITH advanced AS (
	    INSERT INTO key_usage_checkpoints AS previous (writer_id,last_sequence) VALUES (?,?)
	    ON CONFLICT (writer_id) DO UPDATE
	        SET last_sequence=EXCLUDED.last_sequence, written_at=CURRENT_TIMESTAMP
	        WHERE previous.last_sequence < EXCLUDED.last_sequence
	    RETURNING 1
	), increments(id,delta,day_delta,week_delta,month_delta,d,w,m) AS (` + values + `)
	UPDATE api_keys AS k
	SET used_amount=k.used_amount+v.delta,
	    daily_quota_used=CASE
	        WHEN k.last_reset_day>v.d THEN k.daily_quota_used
	        WHEN k.last_reset_day=v.d THEN k.daily_quota_used+v.day_delta ELSE v.day_delta END,
	    weekly_quota_used=CASE
	        WHEN k.last_reset_week>v.w THEN k.weekly_quota_used
	        WHEN k.last_reset_week=v.w THEN k.weekly_quota_used+v.week_delta ELSE v.week_delta END,
	    monthly_quota_used=CASE
	        WHEN k.last_reset_month>v.m THEN k.monthly_quota_used
	        WHEN k.last_reset_month=v.m THEN k.monthly_quota_used+v.month_delta ELSE v.month_delta END,
	    last_reset_day=GREATEST(k.last_reset_day,v.d),
	    last_reset_week=GREATEST(k.last_reset_week,v.w),
	    last_reset_month=GREATEST(k.last_reset_month,v.m),
	    last_used_at=CURRENT_TIMESTAMP, updated_at=CURRENT_TIMESTAMP
	FROM increments AS v
	WHERE k.id=v.id AND EXISTS (SELECT 1 FROM advanced)`
	return &usageStatement{query: q, args: args, count: len(ids)}
}

// Same-day batches retain two bind parameters per key. Across a boundary
// send the exact periods per key, still using one source row per target.
func usageValues(writer string, seq int64, ids []uint64, deltas map[uint64]usageWindow) (string, []any) {
	first := deltas[ids[0]].day
	mixed := false
	for _, id := range ids {
		if d := deltas[id]; d.day != first || d.split != nil {
			mixed = true
			break
		}
	}
	var values strings.Builder
	values.WriteString("VALUES ")
	count := 5 + 2*len(ids)
	if mixed {
		count = 2 + 8*len(ids)
	}
	args := make([]any, 0, count)
	args = append(args, writer, seq)
	if !mixed {
		day, week, month := QuotaPeriodKeys(first, defaultCSTZone)
		args = append(args, day, week, month)
	}
	for i, id := range ids {
		if i > 0 {
			values.WriteByte(',')
		}
		d := deltas[id]
		values.WriteString("(CAST(? AS BIGINT),CAST(? AS NUMERIC(20,8))")
		args = append(args, id, d.total)
		if mixed {
			values.WriteString(",CAST(? AS NUMERIC(20,8)),CAST(? AS NUMERIC(20,8)),CAST(? AS NUMERIC(20,8)),CAST(? AS text),CAST(? AS text),CAST(? AS text)")
			p := d.periods()
			day, week, month := QuotaPeriodKeys(d.day, defaultCSTZone)
			args = append(args, p.daily, p.weekly, p.monthly, day, week, month)
		}
		values.WriteByte(')')
	}
	if mixed {
		return values.String(), args
	}
	return `SELECT id,delta,delta,delta,delta,CAST(? AS text),CAST(? AS text),CAST(? AS text)
		FROM (` + values.String() + `) AS amounts(id,delta)`, args
}
