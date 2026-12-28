package dberr

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

func assertIdlePrimary(t *testing.T, pool *sql.DB) {
	t.Helper()
	recoveryTurns.Lock()
	defer recoveryTurns.Unlock()
	if recoveryTurns.pools[pool] != nil || pool.Stats().InUse != 0 {
		t.Fatal("a connection or recovery turn is still held")
	}
}

func TestPrimaryAcquisitionScopedToPool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		unblock := make(chan struct{})
		slow := &recoveryConnector{open: func(ctx context.Context, n int32) error {
			select {
			case <-unblock:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
		_, first := recoveryDB(t, slow)
		_, other := recoveryDB(t, &recoveryConnector{})
		acquire := func(ctx context.Context, pool *sql.DB) error {
			conn, err := waitForPrimary(ctx, pool)
			if err == nil {
				return conn.Close()
			}
			return err
		}
		done := make(chan error, 2)
		go func() { done <- acquire(t.Context(), first) }()
		synctest.Wait()
		go func() { done <- acquire(t.Context(), first) }()
		synctest.Wait()
		at := time.Now()
		if err := acquire(t.Context(), other); err != nil || time.Since(at) != 0 {
			t.Fatal("another database stalled", err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if err := acquire(ctx, first); !errors.Is(err, context.DeadlineExceeded) || time.Since(at) != 100*time.Millisecond {
			t.Fatal("waiter outlived its deadline", err)
		}
		if slow.opens.Load() != 1 {
			t.Fatal("concurrent connection probes")
		}
		close(unblock)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if slow.opens.Load() != 2 {
			t.Fatal("waiting caller never acquired a connection")
		}
		assertIdlePrimary(t, first)
		assertIdlePrimary(t, other)
	})
}

func TestPrimaryAcquisitionDoesNotHoldPermitAcrossWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, pool := recoveryDB(t, &recoveryConnector{})
		at := time.Now()
		err := completeAfterCapacity(db, func(q *gorm.DB) error {
			if _, ok := q.Statement.ConnPool.(*sql.Conn); !ok {
				t.Fatal("no session binding")
			}
			conn, err := waitForPrimary(t.Context(), pool)
			if err != nil {
				return err
			}
			defer conn.Close()
			if pool.Stats().InUse != 2 {
				t.Fatal("shared a single connection")
			}
			time.Sleep(3 * time.Second)
			return q.Exec("SELECT 1").Error
		})
		if err != nil || time.Since(at) != 3*time.Second {
			t.Fatal("acquisition cap changed SQL context", err)
		}
		assertIdlePrimary(t, pool)
	})
}

func TestPrimaryAcquisitionPropagatesOtherErrors(t *testing.T) {
	for _, cause := range []error{io.EOF, &pgconn.PgError{Code: "57P03"}, errors.Join(io.EOF, &pgconn.PgError{Code: "53300"})} {
		synctest.Test(t, func(t *testing.T) {
			c := &recoveryConnector{open: func(context.Context, int32) error { return cause }}
			db, pool := recoveryDB(t, c)
			err := completeAfterCapacity(db, func(*gorm.DB) error { t.Fatal("write without a connection"); return nil })
			if !errors.Is(err, cause) || c.opens.Load() != 1 {
				t.Fatal("incorrect probe replay", err)
			}
			assertIdlePrimary(t, pool)
		})
	}
}

func TestPrimaryAcquisitionHardDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &recoveryConnector{open: func(ctx context.Context, _ int32) error { <-ctx.Done(); return ctx.Err() }}
		db, pool := recoveryDB(t, c)
		at := time.Now()
		err := completeAfterCapacity(db, func(*gorm.DB) error { t.Fatal("unexpected write"); return nil })
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(at) != 2*time.Second || c.opens.Load() != 1 {
			t.Fatal("connection acquisition not bounded", err)
		}
		assertIdlePrimary(t, pool)
	})
}
