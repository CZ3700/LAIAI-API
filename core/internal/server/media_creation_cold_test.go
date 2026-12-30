package server

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Hold one real request at the Redis boundary. A second request either
// finishes first or waits until the first reply publishes its spare units.
func TestM02CreationColdPool(t *testing.T) {
	for _, tc := range []struct {
		name, first, next string
		batch             int
	}{
		{"two keys", "a", "b", 3},
		{"key then unkeyed", "a", "", 3},
		{"unkeyed then key", "", "b", 3},
		{"both unkeyed", "", "", 3},
		{"strict", "a", "b", 0},
	} {
		for _, after := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/after_debit=%t", tc.name, after), func(t *testing.T) {
				ark := newMockArk(t)
				r := newMediaRig(t, ark.srv.URL, 3)
				live := testredis.Start(t)
				r.app.srv.relay.ConfigureRates(admission.RatePolicy{LocalBatch: tc.batch}, live)
				paused, release := make(chan struct{}), make(chan struct{})
				var once atomic.Bool
				live.AddHook(creationScriptHook(func(ctx context.Context, cmd redis.Cmder, next redis.ProcessHook) error {
					if after {
						if err := next(ctx, cmd); err != nil {
							return err
						} // EVALSHA can miss
					}
					if once.CompareAndSwap(false, true) {
						close(paused)
						select {
						case <-release:
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					if !after {
						return next(ctx, cmd)
					}
					return nil
				}))
				start := func(key string) <-chan int {
					done := make(chan int, 1)
					go func() { w, _ := createMedia(r, key, mediaBody); done <- w.Code }()
					return done
				}
				beginRateMinute(t)
				first := start(tc.first)
				select {
				case <-paused:
				case code := <-first:
					t.Fatalf("missing script, status=%d", code)
				case <-time.After(3 * time.Second):
					t.Fatal("no Redis request")
				}
				next := start(tc.next)
				var second int
				select {
				case second = <-next:
				case <-time.After(200 * time.Millisecond):
				}
				close(release)
				firstCode := <-first
				if second == 0 {
					if tc.batch == 0 {
						t.Error("strict window waited on a batch")
					}
					second = <-next
				}
				third, _ := createMedia(r, "", mediaBody)
				fourth, _ := createMedia(r, "fourth", mediaBody)
				used, ops := creationUsage(t, live)
				wantOps := 1
				if tc.batch == 0 {
					wantOps = 3
				}
				if firstCode != 202 || second != 202 || third.Code != 202 || fourth.Code != 429 || used != 3 || ops != wantOps || ark.submits.Load() != 3 {
					t.Fatalf("first=%d next=%d third=%d fourth=%d Redis=%d receipts=%d upstream=%d", firstCode, second, third.Code, fourth.Code, used, ops, ark.submits.Load())
				}
			})
		}
	}
}

func TestM02CreationPreflightClaim(t *testing.T) {
	for _, resuming := range []bool{false, true} {
		for _, fault := range []string{"policy", "cancel"} {
			t.Run(fmt.Sprintf("%s/resuming=%t", fault, resuming), func(t *testing.T) {
				ark := newMockArk(t)
				r := newMediaRig(t, ark.srv.URL, 3)
				live := testredis.Start(t)
				policy := admission.RatePolicy{LocalBatch: 3}
				for _, app := range []*gin999{r.app, r.other} {
					app.srv.relay.ConfigureRates(policy, live)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var injected atomic.Bool
				// This query runs after the task is claimed and before any
				// local withdrawal or shared admission script.
				if err := r.db.Callback().Query().After("gorm:query").Register("test:creation_policy", func(tx *gorm.DB) {
					if tx.Statement.Table != "ext_settings" || !strings.Contains(fmt.Sprint(tx.Statement.Vars), "model_rate_limit_enabled") || !injected.CompareAndSwap(false, true) {
						return
					}
					if fault == "cancel" {
						cancel()
					} else {
						tx.AddError(io.ErrUnexpectedEOF)
					}
				}); err != nil {
					t.Fatal(err)
				}
				beginRateMinute(t)
				if resuming {
					live.AddHook(dropCreationReply(false))
					w, _ := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "interrupted"})
					if w.Code != 429 {
						t.Fatalf("initial response %d", w.Code)
					}
				}
				req := httptest.NewRequestWithContext(ctx, "POST", mediaPath, strings.NewReader(mediaBody))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+r.key)
				req.Header.Set("Idempotency-Key", "interrupted")
				rec := httptest.NewRecorder()
				r.app.engine.ServeHTTP(rec, req)
				var id string
				if err := r.peer.Raw("SELECT coalesce((SELECT task_id FROM task_runs),'')").Scan(&id).Error; err != nil {
					t.Fatal(err)
				}
				if !injected.Load() || rec.Code != 503 || ark.submits.Load() != 0 {
					t.Fatalf("injected=%v status=%d upstream=%d", injected.Load(), rec.Code, ark.submits.Load())
				}
				if (id != "") != resuming {
					t.Errorf("claim retained=%v want=%v", id != "", resuming)
				}
				wantCreates := 1
				if !resuming {
					if w, _ := createMedia(r, "", mediaBody); w.Code != 202 {
						t.Fatalf("unkeyed seed %d", w.Code)
					}
					offline := redis.NewClient(live.Options())
					_ = offline.Close()
					r.app.srv.relay.ConfigureRates(policy, offline)
					wantCreates = 2
				}
				retry, out := createMedia(r, "interrupted", mediaBody)
				used, ops := creationUsage(t, live)
				if retry.Code != 202 || resuming && out["id"] != id || used != 3 || ops != 1 || int(ark.submits.Load()) != wantCreates {
					t.Fatalf("retry=%d same task=%v Redis=%d receipts=%d upstream=%d", retry.Code, out["id"] == id, used, ops, ark.submits.Load())
				}
			})
		}
	}
}

// Hold all five contenders after the same hot-pool check, before any PG
// window lock. Two can spend the original batch and three need a refill.
func TestM02CreationRefillAfterContention(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 6)
	live := testredis.Start(t)
	r.app.srv.relay.ConfigureRates(admission.RatePolicy{LocalBatch: 3}, live)
	var ready atomic.Int32
	var armed atomic.Bool
	all := make(chan struct{})
	if err := r.db.Callback().Raw().Before("gorm:raw").Register("test:same_hot_grants", func(tx *gorm.DB) {
		if !armed.Load() || !strings.Contains(tx.Statement.SQL.String(), "INSERT INTO task_create_windows") {
			return
		}
		if ready.Add(1) == 5 {
			close(all)
		}
		select {
		case <-all:
		case <-time.After(time.Second):
			tx.AddError(context.DeadlineExceeded)
		}
	}); err != nil {
		t.Fatal(err)
	}
	// Hold the first refill until the last stale local attempt has
	// rolled back. The peers must share the new batch after that.
	var writes atomic.Int32
	attempted := make(chan struct{})
	if err := r.db.Callback().Update().After("gorm:update").Register("test:wait_refill", func(tx *gorm.DB) {
		changes, ok := tx.Statement.Dest.(map[string]any)
		if armed.Load() && ok && tx.Statement.Table == "task_runs" && changes["admitted"] == true && writes.Add(1) == 5 {
			close(attempted)
		}
	}); err != nil {
		t.Fatal(err)
	}
	live.AddHook(creationScriptHook(func(ctx context.Context, cmd redis.Cmder, next redis.ProcessHook) error {
		if armed.Load() {
			select {
			case <-attempted:
			case <-ctx.Done():
				return ctx.Err()
			}
			var used int
			if err := r.peer.WithContext(ctx).Raw("SELECT used FROM task_create_windows FOR UPDATE").Scan(&used).Error; err != nil {
				return err
			}
		}
		return next(ctx, cmd)
	}))
	beginRateMinute(t)
	if w, _ := createMedia(r, "", mediaBody); w.Code != 202 {
		t.Fatalf("seed %d", w.Code)
	}
	armed.Store(true)
	done := make(chan int, 5)
	for i := range 5 {
		go func() { w, _ := createMedia(r, fmt.Sprintf("hot-%d", i), mediaBody); done <- w.Code }()
	}
	for range 5 {
		if code := <-done; code != 202 {
			t.Errorf("contender status=%d", code)
		}
	}
	used, ops := creationUsage(t, live)
	if ready.Load() < 5 || used != 6 || ops != 2 || ark.submits.Load() != 6 {
		t.Fatalf("PG attempts=%d Redis=%d receipts=%d upstream=%d", ready.Load(), used, ops, ark.submits.Load())
	}
}
