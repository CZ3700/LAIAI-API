package dberr

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

func fullUntil(until time.Time) func(context.Context, int32) error {
	return func(_ context.Context, _ int32) error {
		if time.Now().Before(until) {
			return &pgconn.PgError{Code: "53300"}
		}
		return nil
	}
}

func TestAttemptBatchRecovery(t *testing.T) {
	for _, delay := range []time.Duration{0, 2200 * time.Millisecond} {
		t.Run(delay.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				c := &recoveryConnector{open: fullUntil(start.Add(delay))}
				db, pool := recoveryDB(t, c)
				writes := 0
				err := RetryAttemptBatch(db, func(q *gorm.DB) error {
					writes++
					limit, ok := q.Statement.Context.Deadline()
					if !ok {
						t.Fatal("missing write budget")
					}
					if writes < 5 && !limit.Equal(start.Add(2*time.Second)) {
						t.Fatal("extended initial batch")
					}
					if writes == 5 {
						if time.Since(start) < delay || time.Since(start) > delay+250*time.Millisecond {
							t.Fatalf("final acquisition took %v", time.Since(start))
						}
						// After four backoffs the SQL must not receive another two seconds.
						left := time.Until(limit)
						if left < 400*time.Millisecond || left > 1200*time.Millisecond {
							t.Fatalf("remaining budget %v", left)
						}
					}
					return q.Exec("SELECT 1").Error
				})
				want := 1
				if delay != 0 {
					want = 5
				}
				if err != nil || writes != want || c.statements.Load() != 1 {
					t.Fatalf("result=%v calls=%d statements=%d elapsed=%v", err, writes, c.statements.Load(), time.Since(start))
				}
				assertIdlePrimary(t, pool)
			})
		})
	}
}

func TestAttemptBatchBudget(t *testing.T) {
	t.Run("slow query without saturation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			db, pool := recoveryDB(t, &recoveryConnector{})
			calls := 0
			err := RetryAttemptBatch(db, func(q *gorm.DB) error {
				calls++
				<-q.Statement.Context.Done()
				return q.Statement.Context.Err()
			})
			if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 2*time.Second || calls != 1 {
				t.Fatalf("err=%v elapsed=%v calls=%d", err, time.Since(start), calls)
			}
			assertIdlePrimary(t, pool)
		})
	})
	t.Run("slow last statement", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			var probe time.Time
			c := &recoveryConnector{open: func(ctx context.Context, n int32) error {
				if n == 5 {
					probe = time.Now()
				}
				return fullUntil(start.Add(2200*time.Millisecond))(ctx, n)
			}}
			db, pool := recoveryDB(t, c)
			var saved time.Duration
			calls := 0
			err := RetryAttemptBatch(db, func(q *gorm.DB) error {
				calls++
				if calls < 5 {
					return q.Exec("SELECT 1").Error
				}
				saved = time.Since(start) - probe.Sub(start)
				<-q.Statement.Context.Done()
				return q.Statement.Context.Err()
			})
			if !errors.Is(err, context.DeadlineExceeded) || calls != 5 || time.Since(start) != 2*time.Second+saved || time.Since(start) > 4*time.Second {
				t.Fatalf("err=%v calls=%d elapsed=%v outside=%v", err, calls, time.Since(start), saved)
			}
			assertIdlePrimary(t, pool)
		})
	})
	for _, explicit := range []bool{false, true} {
		name := "parent deadline"
		if explicit {
			name = "parent canceled"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				parent, cancel := context.WithTimeout(t.Context(), 2200*time.Millisecond)
				defer cancel()
				expected, wait := context.DeadlineExceeded, 2200*time.Millisecond
				if explicit {
					expected, wait = context.Canceled, 1900*time.Millisecond
					timer := time.AfterFunc(wait, cancel)
					defer timer.Stop()
				}
				c := &recoveryConnector{open: fullUntil(start.Add(10 * time.Second))}
				db, pool := recoveryDB(t, c)
				err := RetryAttemptBatch(db.WithContext(parent), func(q *gorm.DB) error { return q.Exec("SELECT 1").Error })
				if !errors.Is(err, expected) || c.statements.Load() != 0 || time.Since(start) != wait {
					t.Fatalf("cancel err=%v elapsed=%v", err, time.Since(start))
				}
				assertIdlePrimary(t, pool)
			})
		})
	}
}

func TestAttemptBatchNoReplay(t *testing.T) {
	for _, cause := range []error{io.EOF, context.DeadlineExceeded, errors.Join(&pgconn.PgError{Code: "53300"}, io.EOF)} {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			c := &recoveryConnector{open: fullUntil(start.Add(2200 * time.Millisecond)), exec: func(_ int32) error { return cause }}
			db, pool := recoveryDB(t, c)
			err := RetryAttemptBatch(db, func(q *gorm.DB) error { return q.Exec("SELECT 1").Error })
			if err != cause || c.statements.Load() != 1 {
				t.Fatalf("err=%v statements=%d", err, c.statements.Load())
			}
			assertIdlePrimary(t, pool)
		})
	}
}

func TestAttemptBatchSustainedRejection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		c := &recoveryConnector{open: rejectFirst(100)}
		db, pool := recoveryDB(t, c)
		calls := 0
		err := RetryAttemptBatch(db, func(q *gorm.DB) error {
			calls++
			return q.Exec("SELECT 1").Error
		})
		if rejectionCode(err) != "53300" || c.opens.Load() != 12 || calls != 4 || c.statements.Load() != 0 || time.Since(start) > 3600*time.Millisecond {
			t.Fatalf("err=%v opens=%d calls=%d elapsed=%v", err, c.opens.Load(), calls, time.Since(start))
		}
		assertIdlePrimary(t, pool)
	})
}

func TestAttemptBatchCancelDuringLastWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type marker struct{}
		start := time.Now()
		parent, cancel := context.WithCancel(context.WithValue(t.Context(), marker{}, 7))
		defer cancel()
		timer := time.AfterFunc(2500*time.Millisecond, cancel)
		defer timer.Stop()
		c := &recoveryConnector{open: fullUntil(start.Add(2200 * time.Millisecond))}
		db, pool := recoveryDB(t, c)
		calls := 0
		err := RetryAttemptBatch(db.WithContext(parent), func(q *gorm.DB) error {
			calls++
			ctx := q.Statement.Context
			if ctx.Value(marker{}) != 7 {
				t.Fatal("lost parent")
			}
			if calls < 5 {
				return q.Exec("SELECT 1").Error
			}
			<-ctx.Done()
			return ctx.Err()
		})
		if calls != 5 || !errors.Is(err, context.Canceled) || time.Since(start) != 2500*time.Millisecond {
			t.Fatalf("calls=%d err=%v elapsed=%v", calls, err, time.Since(start))
		}
		assertIdlePrimary(t, pool)
	})
}
