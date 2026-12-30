package dberr

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"gorm.io/gorm"
)

const (
	completionWaitLimit = 2 * time.Second
	completionProbeGap  = 250 * time.Millisecond
	completionProbes    = 8
)

// No extra pool, background worker or retained connection. During saturation
// only one caller per pool tries to acquire a connection for its last write.
// The permit is returned before running any statement or transaction.
type acquireTurn struct {
	permit chan struct{}
	users  int
}

var recoveryTurns = struct {
	sync.Mutex
	pools map[*sql.DB]*acquireTurn
}{pools: make(map[*sql.DB]*acquireTurn)}

func registerTurn(pool *sql.DB) *acquireTurn {
	recoveryTurns.Lock()
	defer recoveryTurns.Unlock()
	t := recoveryTurns.pools[pool]
	if t == nil {
		t = &acquireTurn{permit: make(chan struct{}, 1)}
		recoveryTurns.pools[pool] = t
	}
	t.users++
	return t
}

func (t *acquireTurn) leave(pool *sql.DB) {
	recoveryTurns.Lock()
	defer recoveryTurns.Unlock()
	t.users--
	if t.users == 0 {
		delete(recoveryTurns.pools, pool)
	}
}

func waitForPrimary(ctx context.Context, pool *sql.DB) (*sql.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, completionWaitLimit)
	defer cancel()
	turn := registerTurn(pool)
	defer turn.leave(pool)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case turn.permit <- struct{}{}:
		defer func() { <-turn.permit }()
	}
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := pool.Conn(ctx)
		if ctx.Err() != nil {
			if conn != nil {
				_ = conn.Close()
			}
			return nil, ctx.Err()
		}
		if err == nil || n == completionProbes || rejectionCode(err) != "53300" {
			return conn, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(completionProbeGap):
		}
	}
}

func completeAfterCapacity(db *gorm.DB, write func(*gorm.DB) error) error {
	pool, ok := db.Statement.ConnPool.(*sql.DB)
	if !ok || pool == nil || db.Config.ConnPool != pool || db.PrepareStmt {
		return write(db)
	}
	ctx := db.Statement.Context
	conn, err := waitForPrimary(ctx, pool)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	// WithContext clones the statement. Never change the shared primary, and
	// never attach the short acquisition timeout to the actual transaction.
	q := db.WithContext(ctx)
	q.Statement.ConnPool = conn
	return write(q)
}
