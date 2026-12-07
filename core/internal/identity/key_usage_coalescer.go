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

// KeyUsageCoalescer batches unlimited-key usage increments in memory and flushes
// deterministic key-ordered updates to api_keys, eliminating pre-request lock contention.
type KeyUsageCoalescer struct {
	db      *gorm.DB
	window  time.Duration
	now     func() time.Time
	mu      sync.Mutex
	pending map[uint64]decimal.Decimal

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
		db:      db,
		window:  window,
		now:     now,
		pending: make(map[uint64]decimal.Decimal),
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	go c.run()
	return c
}

// Record queues an unlimited-key usage delta for the next coalesced flush.
func (c *KeyUsageCoalescer) Record(keyID uint64, delta decimal.Decimal) {
	if c == nil || keyID == 0 || !delta.IsPositive() {
		return
	}
	c.mu.Lock()
	c.pending[keyID] = c.pending[keyID].Add(delta)
	c.mu.Unlock()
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
	c.mu.Lock()
	if len(c.pending) == 0 {
		c.mu.Unlock()
		return nil
	}
	batch := c.pending
	c.pending = make(map[uint64]decimal.Decimal)
	c.mu.Unlock()

	ids := make([]uint64, 0, len(batch))
	for id := range batch {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	now := c.now().UTC()
	var errs []error
	db := c.db.WithContext(ctx)
	for _, id := range ids {
		delta := batch[id]
		if !delta.IsPositive() {
			continue
		}
		if err := RecordUnlimitedKeyUsage(db, id, delta, now); err != nil {
			errs = append(errs, err)
			c.mu.Lock()
			c.pending[id] = c.pending[id].Add(delta)
			c.mu.Unlock()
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
