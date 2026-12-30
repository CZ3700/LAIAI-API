package server

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/laiai/laiai-next/core/internal/dberr"
	"gorm.io/gorm"
)

func TestR14CompletionReserve(t *testing.T) {
	db := openPGTestPool(t, createIsolatedPGSchema(t))
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(3)
	if _, err := dberr.EnableCompletionReserve(db); err == nil {
		t.Fatal("accepted small pool")
	}
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(0)
	pre := pool.Stats()
	reserve, err := dberr.EnableCompletionReserve(db)
	if err != nil {
		t.Fatal(err)
	}
	defer reserve.Close()
	if _, err := dberr.EnableCompletionReserve(db); err == nil {
		t.Fatal("multiple reservations on one pool")
	}
	if s := pool.Stats(); s.InUse != pre.InUse+1 || s.MaxOpenConnections != pre.MaxOpenConnections {
		t.Fatalf("unexpected pool usage: %+v", s)
	}
	mediaSQL(t, db, "CREATE TABLE completed(id integer PRIMARY KEY)")
	busy := &pgconn.PgError{Code: "53300"}
	t.Run("transaction", func(t *testing.T) {
		count := 0
		err := dberr.RetryCompletionTransaction(db, func(tx *gorm.DB) error {
			count++
			if count == 1 {
				return busy
			}
			deadline, bounded := tx.Statement.Context.Deadline()
			if !bounded || time.Until(deadline) > 2*time.Second {
				t.Error("unbounded spare write")
			}
			return tx.Exec("INSERT INTO completed(id) VALUES (1)").Error
		})
		if err != nil || count != 2 {
			t.Fatalf("transaction attempts %d, %v", count, err)
		}
		var n int
		if err := db.Raw("SELECT count(*) FROM completed").Row().Scan(&n); err != nil || n != 1 {
			t.Fatalf("wrong number of committed rows %d: %v", n, err)
		}
	})
	t.Run("only_on_capacity", func(t *testing.T) {
		for _, tc := range []struct {
			err   error
			calls int
			spare bool
		}{
			{busy, 2, true}, {&pgconn.PgError{Code: "40001"}, 2, false},
			{errors.Join(busy, io.ErrUnexpectedEOF), 1, false}, {io.ErrUnexpectedEOF, 1, false},
		} {
			n := 0
			var used bool
			e := dberr.RetryCompletion(db, func(q *gorm.DB) error {
				n++
				_, used = q.Statement.ConnPool.(*sql.Conn)
				if n == 1 {
					if used {
						t.Fatal("used reserve before primary")
					}
					return tc.err
				}
				return nil
			})
			if n != tc.calls || used != tc.spare || (e != nil) != (tc.calls == 1) {
				t.Fatalf("calls=%d spare=%t err=%v", n, used, e)
			}
		}
	})
	t.Run("lost_ack", func(t *testing.T) {
		n := 0
		err := dberr.RetryCompletion(db, func(q *gorm.DB) error {
			n++
			if n == 1 {
				return busy
			}
			if err := q.Exec("INSERT INTO completed(id) VALUES (2)").Error; err != nil {
				return err
			}
			return io.ErrUnexpectedEOF
		})
		if err != io.ErrUnexpectedEOF || n != 2 {
			t.Fatalf("ambiguous write replayed: %d, %v", n, err)
		}
	})
	t.Run("nested", func(t *testing.T) {
		n := 0
		e := db.Transaction(func(tx *gorm.DB) error {
			return dberr.RetryCompletion(tx, func(q *gorm.DB) error {
				n++
				if q != tx {
					t.Fatal("switched inside transaction")
				}
				return busy
			})
		})
		if n != 1 || e != busy {
			t.Fatalf("nested write replayed: %d %v", n, e)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		count := 0
		e := dberr.RetryCompletion(db.WithContext(ctx), func(*gorm.DB) error { count++; cancel(); return busy })
		if count != 1 || !errors.Is(e, context.Canceled) {
			t.Fatalf("canceled write retried: %d %v", count, e)
		}
	})
	t.Run("exclusive", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		ready, release := make(chan struct{}), make(chan struct{}, 1)
		defer close(release)
		done := make(chan error, 1)
		go func() {
			done <- dberr.RetryCompletion(db.WithContext(ctx), func(q *gorm.DB) error {
				if _, used := q.Statement.ConnPool.(*sql.Conn); !used {
					return busy
				}
				close(ready)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
					return nil
				}
			})
		}()
		select {
		case <-ready:
		case err := <-done:
			t.Fatalf("no spare: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		n := 0
		err := dberr.RetryCompletion(db, func(q *gorm.DB) error {
			n++
			if _, ok := q.Statement.ConnPool.(*sql.Conn); ok {
				t.Error("shared a busy reserve")
			}
			if n == 1 {
				return busy
			}
			return nil
		})
		if err != nil || n != 2 {
			t.Fatalf("busy fallback: %d %v", n, err)
		}
		release <- struct{}{}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
	stat := dberr.CompletionStats(db)
	if !stat.Enabled || !stat.Ready || stat.Used != 4 || stat.Busy != 1 {
		t.Fatalf("incorrect counters: %+v", stat)
	}
	reserve.Close()
	if s := pool.Stats(); s.InUse != pre.InUse || dberr.CompletionStats(db).Ready {
		t.Fatalf("did not return spare: %+v", s)
	}
}
