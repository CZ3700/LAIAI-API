package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

// A different worker can recover a delivery while the first worker prepares
// the callback. Check the receiver as well as the row: rejecting a stale ACK
// alone cannot undo an HTTP request already issued by the previous owner.
func TestM05DeliveryBeforeSend(t *testing.T) {
	for _, state := range []string{"running", "failed"} {
		for _, mode := range []string{"valid", "lease", "reclaimed", "retention", "before-claim"} {
			t.Run(state+"-"+mode, func(t *testing.T) {
				checkDeliveryBeforeSend(t, state, mode)
			})
		}
	}
}

func checkDeliveryBeforeSend(t *testing.T, state, mode string) {
	ctx, cancel := context.WithTimeout(t.Context(), 16*time.Second)
	defer cancel()
	var requests atomic.Int32
	var receivedID atomic.Value
	var eventID string
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.Header.Get("X-Event-ID") != receivedID.Load() {
			t.Error("callback changed method or event ID")
		}
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(receiver.Close)
	ark := newMockArk(t)
	ark.queryState.Store(fmt.Sprintf(`{"id":"cgt-1","status":%q}`, state))
	r := newMediaRig(t, ark.srv.URL, 10)
	setupMediaProvider(t, r, "volcengine")
	w, result := createMedia(r, "before-send", strings.TrimSuffix(mediaBody, "}")+fmt.Sprintf(`,"callback_url":%q}`, receiver.URL+"/hook"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("create status=%d", w.Code)
	}
	id := result["id"].(string)
	worker, peer := r.other.srv.taskService, r.app.srv.taskService
	if n := worker.PollOnce(ctx); n != 1 {
		t.Fatalf("claimed %d tasks", n)
	}
	const customer = " FROM task_deliveries WHERE target_type='customer' AND task_id=?"
	if err := r.db.Raw("SELECT event_id"+customer+" AND status='pending'", id).Row().Scan(&eventID); err != nil || eventID == "" {
		t.Fatalf("pending callback: %v", err)
	}
	receivedID.Store(eventID)
	var kind string
	wantKind := "progress"
	if state == "failed" {
		wantKind = "terminal"
	}
	if err := r.db.Raw("SELECT kind FROM task_events WHERE event_id=?", eventID).Row().Scan(&kind); err != nil || kind != wantKind {
		t.Fatalf("event kind=%s err=%v", kind, err)
	}

	if mode == "before-claim" {
		// Expire a pending item immediately after the batch's cleanup. No
		// sender may claim it. The next cleanup moves it into review.
		updates := worker.DB.Callback().Update()
		const step = "test:expire-after-sweep"
		var swept atomic.Bool
		if err := updates.After("gorm:commit_or_rollback_transaction").Register(step, func(q *gorm.DB) {
			if strings.Contains(q.Statement.SQL.String(), "expires_at<=clock_timestamp()") && swept.CompareAndSwap(false, true) {
				res := r.db.Exec("UPDATE task_deliveries SET expires_at=clock_timestamp()-interval '1 second' WHERE event_id=? AND target_type='customer' AND status='pending'", eventID)
				if res.Error != nil || res.RowsAffected != 1 {
					t.Fatalf("expire after cleanup: %v", res.Error)
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := updates.Remove(step); err != nil {
				t.Error(err)
			}
		}()
		picked := worker.DeliverOnce(ctx, 1)
		if !swept.Load() {
			t.Fatal("missed cleanup barrier")
		}
		again := peer.DeliverOnce(ctx, 1)
		var reviews int
		if err := r.db.Raw("SELECT count(*)"+customer+" AND event_id=? AND attempt=0 AND status='review' AND result_class='expired'", id, eventID).Row().Scan(&reviews); err != nil {
			t.Fatal(err)
		}
		if picked != 0 || again != 0 || requests.Load() != 0 || reviews != 1 {
			t.Fatalf("expired before claim: claims=%d/%d HTTP=%d reviews=%d", picked, again, requests.Load(), reviews)
		}
		return
	}
	// Pause the worker at the real signing settings lookup. Its peer uses a
	// separate pool and must be able to complete the same event independently.
	ready, release := make(chan struct{}), make(chan struct{})
	var paused atomic.Bool
	callbacks := worker.DB.Callback().Query()
	const hook = "test:delivery-before-send"
	if err := callbacks.After("gorm:query").Register(hook, func(q *gorm.DB) {
		if strings.Contains(q.Statement.SQL.String(), "notify_webhook_secret_enc AS secret") && paused.CompareAndSwap(false, true) {
			close(ready)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	unblock := sync.OnceFunc(func() { close(release) })
	defer func() {
		unblock()
		group.Wait()
		if err := callbacks.Remove(hook); err != nil {
			t.Error(err)
		}
	}()
	done := make(chan int, 1)
	group.Go(func() { done <- worker.DeliverOnce(ctx, 1) })
	select {
	case <-ready:
	case count := <-done:
		t.Fatalf("delivery missed preparation barrier: count=%d", count)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if requests.Load() != 0 {
		t.Fatal("HTTP before preparation")
	}
	const active = " WHERE event_id=? AND target_type='customer' AND status='sending' AND attempt=1 AND lease_until>clock_timestamp()"
	switch mode {
	case "lease", "reclaimed":
		res := r.db.Exec("UPDATE task_deliveries SET lease_until=clock_timestamp()-interval '1 second'"+active, eventID)
		if res.Error != nil || res.RowsAffected != 1 {
			t.Fatalf("expire sending lease: %v", res.Error)
		}
		if mode == "reclaimed" && (peer.DeliverOnce(ctx, 1) != 1 || requests.Load() != 1) {
			t.Fatal("peer failed to recover the event")
		}
	case "retention":
		res := r.db.Exec("UPDATE task_deliveries SET expires_at=clock_timestamp()-interval '1 second'"+active, eventID)
		if res.Error != nil || res.RowsAffected != 1 {
			t.Fatalf("expire retention: %v", res.Error)
		}
	}
	unblock()
	select {
	case count := <-done:
		if count != 1 {
			t.Fatalf("claimed %d deliveries", count)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if mode == "lease" {
		if requests.Load() != 0 {
			t.Errorf("expired worker sent %d requests", requests.Load())
		}
		if peer.DeliverOnce(ctx, 1) != 1 {
			t.Fatal("peer did not reclaim expired delivery")
		}
	}
	want, status, attempts := int32(1), "acknowledged", 1
	if mode == "lease" || mode == "reclaimed" {
		attempts = 2
	}
	if mode == "retention" {
		want, status = 0, "review"
	}
	var got, reason string
	var count int
	if err := r.db.Raw("SELECT status,attempt,result_class"+customer+" AND event_id=?", id, eventID).Row().Scan(&got, &count, &reason); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != want || got != status || count != attempts || (mode == "retention" && reason != "expired") {
		t.Fatalf("HTTP=%d status=%s attempt=%d class=%s, want HTTP=%d status=%s attempt=%d", requests.Load(), got, count, reason, want, status, attempts)
	}
}
