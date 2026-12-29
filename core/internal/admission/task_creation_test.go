package admission

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/testredis"
)

func TestR10LocalGrantAcrossBoundary(t *testing.T) {
	// Step the clock forward after the caller samples the window, before
	// it takes the grant mutex. Cover both the fast hit and a waiter.
	for _, seconds := range []int64{1, 60} {
		for _, waiting := range []bool{false, true} {
			t.Run(fmt.Sprintf("%ds/waiting=%v", seconds, waiting), func(t *testing.T) {
				end := time.Unix(1_700_000_040, 0)
				before := end.Add(-time.Nanosecond)
				w := &Windows{Redis: testredis.Start(t), Policy: RatePolicy{LocalBatch: 3}, Now: func() time.Time { return before }}
				limits := []Limit{{"org", 3, seconds}}
				r, code := w.Reserve(t.Context(), "first", limits, 1, false)
				if code != 0 {
					t.Fatalf("setup %d", code)
				}
				at := before
				w.Now = func() time.Time { v := at; at = end; return v }
				if waiting {
					release, held, _ := w.beginRefill(t.Context(), t.Context(), r, true)
					if release != nil {
						release()
					}
					if held {
						t.Fatal("waiter granted a previous-window unit")
					}
				} else {
					if _, code = w.Reserve(t.Context(), "second", limits, 1, false); code == 0 {
						t.Fatal("fast path granted a previous-window unit")
					}
				}
				// Neither route can consume or refill the fresh window.
				if n, err := w.Redis.Exists(t.Context(), rateCounterKey("org", end.Unix()/seconds)).Result(); err != nil || n != 0 {
					t.Fatalf("fresh window already charged %d %v", n, err)
				}
			})
		}
	}
}

func TestR10CreationRefillLastUnit(t *testing.T) {
	now := time.Unix(1_700_000_040, 0)
	w := &Windows{Redis: testredis.Start(t), Policy: RatePolicy{LocalBatch: 3}, Now: func() time.Time { return now }}
	rules := []Limit{{"tenant", 3, 60}, {"model", 3, 60}}
	for _, id := range []string{"first", "second"} {
		if _, code := w.Reserve(t.Context(), id, rules, 1, false); code != 0 {
			t.Fatal(code)
		}
	}
	offers := make(chan *TaskGrant, 12)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 12 {
		wg.Go(func() {
			<-start
			local, code, uncertain := w.AcquireTaskCreation(t.Context(), fmt.Sprint(i), rules, true)
			if local != nil && code == 0 && !uncertain {
				offers <- local
			} else if local != nil || code != 429 || uncertain {
				t.Errorf("local=%t status=%d uncertain=%v", local != nil, code, uncertain)
			}
		})
	}
	close(start)
	wg.Wait()
	if len(offers) != 1 {
		t.Fatalf("offered the last local unit to %d requests", len(offers))
	}
	last := <-offers
	if last.Take() == nil {
		t.Fatal("missing final unit")
	}
	last.Refund(t.Context())
	last.Refund(t.Context())
	if last.Take() != nil {
		t.Fatal("spent the original grant again after refund")
	}
	pending, code, uncertain := w.AcquireTaskCreation(t.Context(), "pending", rules, true)
	if pending == nil || code != 0 || uncertain {
		t.Fatal("missing pending local hold")
	}
	pending.Refund(t.Context()) // PG vetoed the request before the final step
	if pending.Take() != nil {
		t.Fatal("spent a released pending grant")
	}
	held, status, unknown := w.AcquireTaskCreation(t.Context(), "next", rules, true)
	if held == nil || status != 0 || unknown {
		t.Fatal("known rollback did not restore its credit")
	}
	if w.LocalTaskCreationGrant(rules) != nil {
		t.Fatal("duplicate refund")
	}
	old := now
	now = now.Add(time.Minute)
	if held.Take() != nil {
		t.Fatal("spent a stale hold")
	}
	held.Refund(t.Context())
	// Verify even the old pool was not credited after its expiry.
	now = old
	if w.LocalTaskCreationGrant(rules) != nil {
		t.Fatal("restored expired credit")
	}
	now = old.Add(time.Minute)
	for i, want := range []int{0, 0, 0, 429} {
		if _, code := w.Reserve(t.Context(), fmt.Sprintf("new-%d", i), rules, 1, false); code != want {
			t.Fatalf("next window %d got %d want %d", i, code, want)
		}
	}
}

func TestR10CreationRefillCanceled(t *testing.T) {
	now := time.Unix(1_700_000_040, 0)
	w := &Windows{Redis: testredis.Start(t), Policy: RatePolicy{LocalBatch: 3}, Now: func() time.Time { return now }}
	rules := []Limit{{"model", 3, 60}}
	scope := grantScope([]string{rateCounterKey("model", now.Unix()/60)}, rules)
	release := w.lockRefill(t.Context(), scope)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		local, code, uncertain := w.AcquireTaskCreation(ctx, "canceled", rules, true)
		if local != nil || uncertain {
			t.Errorf("debit before leaving the queue")
		}
		done <- code
	}()
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		w.mu.Lock()
		waiting := w.refills[scope].users == 2
		w.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no waiter")
		}
		time.Sleep(time.Millisecond)
	}
	// A different model must not share this queue.
	if _, code := w.Reserve(t.Context(), "unrelated", []Limit{{"other", 3, 60}}, 1, false); code != 0 {
		t.Fatalf("unrelated status=%d", code)
	}
	cancel()
	select {
	case code := <-done:
		if code != 503 {
			t.Errorf("canceled status=%d", code)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("ignored cancellation")
	}
	release()
	if len(w.refills) != 0 {
		t.Fatalf("retained %d idle gates", len(w.refills))
	}
	if n, err := w.Redis.Exists(t.Context(), rateCounterKey("model", now.Unix()/60)).Result(); err != nil || n != 0 {
		t.Fatalf("canceled debit count=%d err=%v", n, err)
	}
}
