package dberr

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
)

const completionPlugin = "laiai:completion-reserve"

// CompletionReserve belongs to one existing primary pool. It is installed
// during startup, before the first recorder or request is started.
type CompletionReserve struct {
	pool   *sql.DB
	stop   context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	conn   *sql.Conn
	opened time.Time

	ready atomic.Bool
	used  atomic.Uint64
	busy  atomic.Uint64
}

func (*CompletionReserve) Name() string { return completionPlugin }

func (r *CompletionReserve) Initialize(db *gorm.DB) error {
	if r.pool == nil || db.Statement.ConnPool != r.pool {
		return errors.New("completion reserve: wrong primary pool")
	}
	return nil
}

func EnableCompletionReserve(db *gorm.DB) (*CompletionReserve, error) {
	pool, ok := db.Statement.ConnPool.(*sql.DB)
	if !ok || db.Dialector.Name() != "postgres" || db.PrepareStmt || pool.Stats().MaxOpenConnections < 4 {
		return nil, errors.New("completion reserve requires a primary PostgreSQL pool with at least four slots")
	}
	ctx, stop := context.WithCancel(context.Background())
	r := &CompletionReserve{pool: pool, stop: stop, done: make(chan struct{})}
	if err := r.refresh(ctx); err != nil {
		stop()
		return nil, err
	}
	if err := db.Use(r); err != nil {
		stop()
		r.discard()
		return nil, err
	}
	go r.maintain(ctx)
	return r, nil
}

func (r *CompletionReserve) Close() {
	r.stop()
	<-r.done
}

func (r *CompletionReserve) discard() {
	r.ready.Store(false)
	if r.conn != nil {
		_ = r.conn.Close()
		r.conn = nil
	}
}

func (r *CompletionReserve) maintain(ctx context.Context) {
	defer close(r.done)
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			r.mu.Lock()
			r.discard()
			r.mu.Unlock()
			return
		case <-ticker.C:
			_ = r.refresh(ctx)
		}
	}
}

// Return a reserved slot periodically so database/sql can enforce the pool
// lifetime. Never open a second reserve or interrupt a running transaction.
func (r *CompletionReserve) refresh(parent context.Context) error {
	if !r.mu.TryLock() {
		return nil
	}
	defer r.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	if r.conn != nil {
		if time.Since(r.opened) < 5*time.Minute && r.conn.PingContext(ctx) == nil {
			return nil
		}
		r.discard()
	}
	conn, err := r.pool.Conn(ctx)
	if err != nil {
		return err
	}
	if err = conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		return err
	}
	r.conn, r.opened = conn, time.Now()
	r.ready.Store(true)
	return nil
}

func completionReserve(db *gorm.DB) *CompletionReserve {
	if db == nil || db.Config == nil || db.Statement == nil {
		return nil
	}
	r, _ := db.Plugins[completionPlugin].(*CompletionReserve)
	if r == nil || db.Statement.ConnPool != r.pool {
		return nil
	}
	return r
}

type ReserveStats struct {
	Enabled bool   `json:"enabled"`
	Ready   bool   `json:"ready"`
	Used    uint64 `json:"used"`
	Busy    uint64 `json:"busy"`
}

func CompletionStats(db *gorm.DB) ReserveStats {
	if r := completionReserve(db); r != nil {
		return ReserveStats{Enabled: true, Ready: r.ready.Load(), Used: r.used.Load(), Busy: r.busy.Load()}
	}
	return ReserveStats{}
}

// If already in use, keep the normal retry path instead of queuing behind
// another request. WithContext clones the statement before binding the conn.
func (r *CompletionReserve) try(db *gorm.DB, write func(*gorm.DB) error) (bool, error) {
	if !r.mu.TryLock() {
		r.busy.Add(1)
		return false, nil
	}
	defer r.mu.Unlock()
	if r.conn == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(db.Statement.Context, 2*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return true, err
	}
	q := db.WithContext(ctx)
	q.Statement.ConnPool = r.conn
	r.used.Add(1)
	err := write(q)
	if errors.Is(err, sql.ErrConnDone) || errors.Is(err, driver.ErrBadConn) {
		r.discard()
	}
	return true, err
}

// RetryCompletion is reserved for post-dispatch bookkeeping or releasing a
// hold. It shares RetryRejected's original attempt count and backoff budget.
// Only a preceding explicit connection rejection permits a different slot.
// Acquiring a connection for the last attempt has a separate bounded wait.
func RetryCompletion(db *gorm.DB, write func(*gorm.DB) error) error {
	return retryCompletion(db, write, func() error { return completeAfterCapacity(db, write) })
}

// RetryAttemptBatch is only for the recorder's queued, single-statement
// attempt insert. Ordinary opens, backoff and SQL share two seconds. After
// four rejected calls, only a final 53300 permits a separately bounded
// primary acquisition. Preserve the unspent time, never reset the budget.
func RetryAttemptBatch(db *gorm.DB, write func(*gorm.DB) error) error {
	ctx, cancel := context.WithTimeout(db.Statement.Context, 2*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	return retryCompletion(db.WithContext(ctx), write, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		deadline, _ := ctx.Deadline()
		left := time.Until(deadline)
		if left <= 0 {
			return context.DeadlineExceeded
		}
		// Only our internal batch clock may pause. The original context
		// remains authoritative during both acquisition and the last write.
		return completeAfterCapacity(db, func(q *gorm.DB) error {
			last, stop := context.WithTimeout(q.Statement.Context, left)
			defer stop()
			if err := last.Err(); err != nil {
				return err
			}
			return write(q.WithContext(last))
		})
	})
}

func retryCompletion(db *gorm.DB, write func(*gorm.DB) error, afterCapacity func() error) error {
	r := completionReserve(db)
	var full bool
	var attempt int
	return RetryRejected(db, func() error {
		attempt++
		if full && r != nil {
			if used, err := r.try(db, write); used {
				full = rejectionCode(err) == "53300"
				return err
			}
		}
		if full && attempt == maxRejectedAttempts {
			return afterCapacity()
		}
		err := write(db)
		full = rejectionCode(err) == "53300"
		return err
	})
}

func RetryCompletionTransaction(db *gorm.DB, body func(*gorm.DB) error) error {
	return RetryCompletion(db, func(q *gorm.DB) error { return q.Transaction(body) })
}
