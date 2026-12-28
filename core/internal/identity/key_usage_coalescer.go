package identity

import (
	"cmp"
	"context"
	"errors"
	"slices"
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
	writer *usageWriter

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
	if db != nil && db.Dialector.Name() == "postgres" {
		c.writer = newUsageWriter()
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
			if err := c.Flush(ctx); err != nil && c.writer != nil {
				if ctx.Err() == nil {
					// One final guarded confirmation inside the same shutdown budget.
					err = c.Flush(ctx)
				}
				c.writer.drainFailed.Store(err != nil)
			}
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
	if w := c.writer; w != nil {
		select {
		case w.serial <- struct{}{}:
			defer func() { <-w.serial }()
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if w.pending != nil {
			if err := c.confirmUsage(c.db.WithContext(ctx)); err != nil {
				return err
			}
		}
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
				// Each key belongs to exactly one shard.
				batch[id] = d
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
	db := c.db.WithContext(ctx)
	if c.writer != nil {
		return c.writePostgresUsage(db, ids, batch, now)
	}
	var errs []error

	for _, id := range ids {
		delta := batch[id]
		if err := RecordUnlimitedKeyUsage(db, id, delta, now); err != nil {
			errs = append(errs, err)
			c.requeue(id, delta)
			continue
		}
		c.FlushOps.Add(1)
	}
	return errors.Join(errs...)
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
