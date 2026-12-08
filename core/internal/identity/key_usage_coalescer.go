package identity

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	coalescerShards    = 16
	coalescerBatchSize = 200
)

type coalescerShard struct {
	mu      sync.Mutex
	pending map[uint64]decimal.Decimal
	_       [24]byte
}

// KeyUsageCoalescer batches unlimited-key usage increments across sharded accumulators
// and flushes deterministic key-ordered updates to api_keys.
type KeyUsageCoalescer struct {
	db     *gorm.DB
	window time.Duration
	now    func() time.Time
	shards [coalescerShards]coalescerShard

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}

	FlushOps atomic.Int64
}

// NewKeyUsageCoalescer starts a background coalescer flushing every window duration.
func NewKeyUsageCoalescer(db *gorm.DB, window time.Duration, now func() time.Time) *KeyUsageCoalescer {
	window = cmp.Or(window, 200*time.Millisecond)
	if now == nil {
		now = time.Now
	}
	c := &KeyUsageCoalescer{
		db:     db,
		window: window,
		now:    now,
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	for i := range c.shards {
		c.shards[i].pending = make(map[uint64]decimal.Decimal)
	}
	go c.run()
	return c
}

// Record queues an unlimited-key usage delta for the next coalesced flush.
func (c *KeyUsageCoalescer) Record(keyID uint64, delta decimal.Decimal) {
	if c == nil || keyID == 0 || !delta.IsPositive() {
		return
	}
	sh := &c.shards[keyID%coalescerShards]
	sh.mu.Lock()
	sh.pending[keyID] = sh.pending[keyID].Add(delta)
	sh.mu.Unlock()
}

func (c *KeyUsageCoalescer) requeue(keyID uint64, delta decimal.Decimal) {
	sh := &c.shards[keyID%coalescerShards]
	sh.mu.Lock()
	sh.pending[keyID] = sh.pending[keyID].Add(delta)
	sh.mu.Unlock()
}

func (c *KeyUsageCoalescer) run() {
	defer close(c.doneCh)
	ticker := time.NewTicker(c.window)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopCh:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.Flush(ctx)
			cancel()
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.Flush(ctx)
			cancel()
		}
	}
}

// Flush immediately drains all buffered usage deltas into api_keys in sorted key order.
func (c *KeyUsageCoalescer) Flush(ctx context.Context) error {
	if c == nil || c.db == nil {
		return nil
	}
	var batch map[uint64]decimal.Decimal
	for i := range c.shards {
		sh := &c.shards[i]
		sh.mu.Lock()
		if len(sh.pending) > 0 {
			if batch == nil {
				batch = make(map[uint64]decimal.Decimal, len(sh.pending))
			}
			for id, d := range sh.pending {
				batch[id] = batch[id].Add(d)
			}
			sh.pending = make(map[uint64]decimal.Decimal)
		}
		sh.mu.Unlock()
	}
	if len(batch) == 0 {
		return nil
	}

	ids := make([]uint64, 0, len(batch))
	for id, d := range batch {
		if d.IsPositive() {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)

	now := c.now().UTC()
	var errs []error
	db := c.db.WithContext(ctx)

	if db.Dialector.Name() == "postgres" && len(ids) >= 2 {
		day, week, month := QuotaPeriodKeys(now, defaultCSTZone)
		for start := 0; start < len(ids); start += coalescerBatchSize {
			end := min(start+coalescerBatchSize, len(ids))
			chunk := ids[start:end]
			if err := flushKeyUsageBatchPostgres(db, chunk, batch, day, week, month); err == nil {
				c.FlushOps.Add(int64(len(chunk)))
				continue
			}
			// Fallback cleanly to sequential per-key updates if batch SQL fails.
			for _, id := range chunk {
				delta := batch[id]
				if err := RecordUnlimitedKeyUsage(db, id, delta, now); err != nil {
					errs = append(errs, err)
					c.requeue(id, delta)
					continue
				}
				c.FlushOps.Add(1)
			}
		}
		return errors.Join(errs...)
	}

	for _, id := range ids {
		delta := batch[id]
		if !delta.IsPositive() {
			continue
		}
		if err := RecordUnlimitedKeyUsage(db, id, delta, now); err != nil {
			errs = append(errs, err)
			c.requeue(id, delta)
			continue
		}
		c.FlushOps.Add(1)
	}
	return errors.Join(errs...)
}

func flushKeyUsageBatchPostgres(db *gorm.DB, ids []uint64, deltas map[uint64]decimal.Decimal, day, week, month string) error {
	if len(ids) == 0 {
		return nil
	}
	var values strings.Builder
	args := make([]any, 0, 6+len(ids)*2)
	args = append(args, day, week, month, day, week, month)
	for i, id := range ids {
		if i > 0 {
			values.WriteByte(',')
		}
		values.WriteString("(CAST(? AS BIGINT), CAST(? AS NUMERIC(20,8)))")
		args = append(args, id, deltas[id])
	}
	sqlText := `UPDATE api_keys AS k
		 SET used_amount = k.used_amount + v.delta,
		     daily_quota_used = CASE WHEN k.last_reset_day = ? THEN k.daily_quota_used + v.delta ELSE v.delta END,
		     weekly_quota_used = CASE WHEN k.last_reset_week = ? THEN k.weekly_quota_used + v.delta ELSE v.delta END,
		     monthly_quota_used = CASE WHEN k.last_reset_month = ? THEN k.monthly_quota_used + v.delta ELSE v.delta END,
		     last_reset_day = ?,
		     last_reset_week = ?,
		     last_reset_month = ?,
		     last_used_at = CURRENT_TIMESTAMP,
		     updated_at = CURRENT_TIMESTAMP
		 FROM (VALUES ` + values.String() + `) AS v(id, delta)
		 WHERE k.id = v.id`
	return db.Exec(sqlText, args...).Error
}

// Close stops the background flusher and waits for final flush completion.
func (c *KeyUsageCoalescer) Close() {
	if c == nil {
		return
	}
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
	<-c.doneCh
}
