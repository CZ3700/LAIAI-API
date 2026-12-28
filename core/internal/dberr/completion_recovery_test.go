package dberr

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Use the real database/sql pool but make the boundary between opening a
// connection and executing a statement directly observable.
type recoveryConnector struct {
	open              func(context.Context, int32) error
	exec              func(int32) error
	opens, statements atomic.Int32
}

func (c *recoveryConnector) Connect(ctx context.Context) (driver.Conn, error) {
	n := c.opens.Add(1)
	if c.open != nil {
		if err := c.open(ctx, n); err != nil {
			return nil, err
		}
	}
	return &recoverySession{owner: c}, nil
}

func (*recoveryConnector) Driver() driver.Driver { return nil }

type recoverySession struct {
	driver.Conn
	owner *recoveryConnector
}

func (s *recoverySession) Close() error { return nil }
func (s *recoverySession) ExecContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Result, error) {
	n := s.owner.statements.Add(1)
	if s.owner.exec != nil {
		if err := s.owner.exec(n); err != nil {
			return nil, err
		}
	}
	return driver.RowsAffected(1), nil
}

func recoveryDB(t *testing.T, c *recoveryConnector) (*gorm.DB, *sql.DB) {
	t.Helper()
	pool := sql.OpenDB(c)
	pool.SetMaxIdleConns(0)
	pool.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = pool.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
		DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	return db, pool
}

func rejectFirst(count int32) func(context.Context, int32) error {
	return func(_ context.Context, n int32) error {
		if n <= count {
			return &pgconn.PgError{Code: "53300"}
		}
		return nil
	}
}

func TestCompletionWaitForPrimary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &recoveryConnector{open: rejectFirst(6)}
		db, pool := recoveryDB(t, c)
		callbacks := 0
		err := RetryCompletion(db, func(q *gorm.DB) error {
			callbacks++
			return q.Exec("SELECT 1").Error
		})
		if err != nil || callbacks != 5 || c.opens.Load() != 7 || c.statements.Load() != 1 {
			t.Fatalf("short outage: err=%v writes=%d opens=%d statements=%d", err, callbacks, c.opens.Load(), c.statements.Load())
		}
		if db.Statement.ConnPool != pool || pool.Stats().InUse != 0 || pool.Stats().MaxOpenConnections != 4 {
			t.Fatal("borrowed connection escaped its owner or changed the pool")
		}
	})
}

func TestCompletionWaitDoesNotExtendAdmissionOrReplayQueries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &recoveryConnector{open: rejectFirst(6)}
		db, _ := recoveryDB(t, c)
		err := RetryRejected(db, func() error { return db.Exec("SELECT 1").Error })
		if rejectionCode(err) != "53300" || c.opens.Load() != 5 || c.statements.Load() != 0 {
			t.Fatalf("admission changed: err=%v opens=%d", err, c.opens.Load())
		}
	})
	for _, code := range []string{"53300", "40001", "57P03"} {
		t.Run(code, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &recoveryConnector{exec: func(int32) error { return &pgconn.PgError{Code: code} }}
				db, _ := recoveryDB(t, c)
				err := RetryCompletion(db, func(q *gorm.DB) error { return q.Exec("SELECT 1").Error })
				if rejectionCode(err) != code || c.statements.Load() != 5 || c.opens.Load() != 5 {
					t.Fatalf("too many attempts: %v statements=%d opens=%d", err, c.statements.Load(), c.opens.Load())
				}
			})
		})
	}
}

func TestCompletionWaitNeverRetriesAnUnclearOutcome(t *testing.T) {
	for _, cause := range []error{io.EOF, errors.Join(&pgconn.PgError{Code: "53300"}, io.EOF), context.DeadlineExceeded} {
		synctest.Test(t, func(t *testing.T) {
			c := &recoveryConnector{open: rejectFirst(5), exec: func(int32) error { return cause }}
			db, pool := recoveryDB(t, c)
			err := RetryCompletion(db, func(q *gorm.DB) error { return q.Exec("SELECT 1").Error })
			if !errors.Is(err, cause) || c.statements.Load() != 1 || pool.Stats().InUse != 0 {
				t.Fatalf("final result changed: err=%v SQL=%d", err, c.statements.Load())
			}
		})
	}
}

func TestCompletionWaitBoundAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &recoveryConnector{open: rejectFirst(100)}
		db, pool := recoveryDB(t, c)
		at := time.Now()
		calls := 0
		err := RetryCompletion(db, func(q *gorm.DB) error { calls++; return q.Exec("SELECT 1").Error })
		if rejectionCode(err) != "53300" || c.opens.Load() != 12 || calls != 4 || time.Since(at) > 3600*time.Millisecond || pool.Stats().InUse != 0 {
			t.Fatalf("persistent rejection: err=%v elapsed=%s calls=%d opens=%d", err, time.Since(at), calls, c.opens.Load())
		}
	})
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := &recoveryConnector{open: func(ctx context.Context, n int32) error {
			if n == 5 {
				cancel()
				return nil
			}
			return &pgconn.PgError{Code: "53300"}
		}}
		db, pool := recoveryDB(t, c)
		calls := 0
		err := RetryCompletion(db.WithContext(ctx), func(q *gorm.DB) error { calls++; return q.Exec("SELECT 1").Error })
		if !errors.Is(err, context.Canceled) || calls != 4 || c.statements.Load() != 0 || pool.Stats().InUse != 0 {
			t.Fatalf("write after cancellation: err=%v calls=%d SQL=%d", err, calls, c.statements.Load())
		}
	})
}
