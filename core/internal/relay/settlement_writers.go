package relay

import (
	"context"
	"sync"

	"github.com/laiai/laiai-next/core/internal/dberr"
	"golang.org/x/sync/semaphore"
	"gorm.io/gorm"
)

// PostgreSQL serializes debits on the account row. Keep excess synchronous
// writers out of the pool so shorter-lived realtime settlements can proceed.
// The limit is per account and per relay. Row locks still protect the ledger.
const settlementConcurrency = 2

func (r *Relay) commitUsage(ctx context.Context, accountID uint64, settle func(*gorm.DB) error) error {
	commit := func() error {
		return dberr.RetryCompletionTransaction(r.DB.WithContext(ctx), settle)
	}
	if r.DB.Dialector.Name() != "postgres" || accountID == 0 {
		return commit()
	}
	return r.usageWriters.run(ctx, accountID, commit)
}

type settlementWriters struct {
	mu     sync.Mutex
	active map[uint64]*settlementQueue
}

type settlementQueue struct {
	gate *semaphore.Weighted
	refs int
}

func (w *settlementWriters) run(ctx context.Context, id uint64, write func() error) error {
	w.mu.Lock()
	q := w.active[id]
	if q == nil {
		if w.active == nil {
			w.active = make(map[uint64]*settlementQueue)
		}
		q = &settlementQueue{gate: semaphore.NewWeighted(settlementConcurrency)}
		w.active[id] = q
	}
	// Count waiters too. A new arrival must not bypass an existing queue.
	q.refs++
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		q.refs--
		if q.refs == 0 {
			delete(w.active, id)
		}
		w.mu.Unlock()
	}()
	if err := q.gate.Acquire(ctx, 1); err != nil {
		return err
	}
	defer q.gate.Release(1)
	return write()
}
