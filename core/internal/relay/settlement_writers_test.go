package relay

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSettlementWriters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var writers settlementWriters
		var entered, finished atomic.Int32
		var wg sync.WaitGroup
		stop := make(chan struct{})
		var release sync.Once
		unblock := func() { release.Do(func() { close(stop) }) }
		defer unblock()
		first := func() error {
			entered.Add(1)
			<-stop
			finished.Add(1)
			return nil
		}
		for range settlementConcurrency {
			wg.Go(func() {
				if err := writers.run(t.Context(), 17, first); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		if entered.Load() != settlementConcurrency {
			t.Fatal("initial writers did not start")
		}

		// Waiters for one account must leave another account and a second
		// relay free to settle even if every permit for the first is busy.
		var other settlementWriters
		sentinel := errors.New("write error")
		for _, tc := range []struct {
			w  *settlementWriters
			id uint64
		}{{&writers, 19}, {&other, 17}} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			err := tc.w.run(ctx, tc.id, func() error { return sentinel })
			cancel()
			if !errors.Is(err, sentinel) {
				t.Fatalf("independent write: %v", err)
			}
		}

		expired, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		late := make(chan error, 1)
		wg.Go(func() { late <- writers.run(expired, 17, func() error { return sentinel }) })
		wg.Go(func() {
			if err := writers.run(t.Context(), 17, first); err != nil {
				t.Error(err)
			}
		})
		synctest.Wait()
		if entered.Load() != settlementConcurrency {
			t.Error("more writers than slots")
		}
		if err := <-late; !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("expired waiter: %v", err)
		}
		if entered.Load() != settlementConcurrency {
			t.Error("expired waiter released another writer's slot")
		}
		unblock()
		wg.Wait()
		if entered.Load() != settlementConcurrency+1 || entered.Load() != finished.Load() {
			t.Fatal("waiting write lost or duplicated")
		}
		if len(writers.active) != 0 || len(other.active) != 0 {
			t.Fatal("queue retained after last release")
		}
	})
}

func TestSettlementWritersExit(t *testing.T) {
	var writers settlementWriters
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := writers.run(ctx, 1, func() error { t.Error("canceled write ran"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if recover() != "fixture" {
				t.Fatal("write panic did not propagate")
			}
		}()
		_ = writers.run(t.Context(), 1, func() error { panic("fixture") })
	}()
	if len(writers.active) != 0 {
		t.Fatal("queue retained after cancellation or panic")
	}
	var wg sync.WaitGroup
	var calls atomic.Int32
	for i := range 512 {
		wg.Go(func() {
			err := writers.run(t.Context(), uint64(1+i%7), func() error { calls.Add(1); return nil })
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 512 || len(writers.active) != 0 {
		t.Fatalf("completed %d retained %d", calls.Load(), len(writers.active))
	}
}
