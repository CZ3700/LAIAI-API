package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

func TestE07DispatchDenials(t *testing.T) {
	var r Relay
	r.CountersOnly(true)
	snapshot := func() map[string]int64 {
		t.Helper()
		c, ok := r.Metrics()["dispatch_denials"].(map[string]int64)
		if !ok {
			t.Fatal("missing dispatch denial counts")
		}
		return c
	}
	initial := snapshot()
	if len(initial) != 13 {
		t.Fatal("unexpected denial dimensions")
	}
	initial["caller-supplied"] = 42
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:30201/private-path", nil)
	for _, drain := range []bool{true, false} {
		r.draining.Store(drain)
		b := new(retryBudget)
		b.start(t.Context(), time.Minute, 1)
		allowed, _ := r.admitAttempt(t.Context(), &identity.APIKey{OrgID: 1}, &Channel{ID: 1}, attemptCredential{}, b, nil, req.Clone(t.Context()), "private-request", "interactive")
		if allowed || b.calls != 0 || b.status != 503 {
			t.Fatal("expected local rejection")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			var b retryBudget
			b.start(t.Context(), time.Minute, 1)
			if ok, _ := b.take(ctx, &r, nil, req); ok || b.calls != 0 {
				t.Error("canceled request was accepted")
			}
		})
	}
	_ = snapshot()
	wg.Wait()
	if ok, _ := r.retryTokens(t.Context(), poolID(req), retryCool, time.Minute); !ok {
		t.Fatal("setting cooldown")
	}
	check := func(status int) {
		t.Helper()
		var b retryBudget
		b.start(t.Context(), time.Minute, 1)
		if ok, _ := b.take(t.Context(), &r, nil, req); ok || b.calls != 0 || b.status != status {
			t.Errorf("unexpected pool outcome %d", b.status)
		}
	}
	check(429)
	r.invRedis = testredis.Start(t)
	if err := r.invRedis.Close(); err != nil {
		t.Fatal(err)
	}
	check(503)
	got := snapshot()
	want := map[string]int64{
		"dispatch_lease": 1, "source_unavailable": 1, "dispatch_budget": 32,
		"pool_cooldown": 1, "first_pool_unavailable": 1,
		"chat_no_candidate": 0, "circuit_open": 0, "circuit_unavailable": 0,
		"grant_changed": 0, "credential": 0, "token_window": 0, "request_window": 0, "retry_unavailable": 0,
	}
	if len(got) != len(want) {
		t.Fatal("unbounded denial dimensions")
	}
	for k, v := range want {
		if value, ok := got[k]; !ok || value != v {
			t.Errorf("counter %s=%d want %d", k, value, v)
		}
	}
	if len(r.metrics.view()) != 0 || r.metrics.active.Load() != 0 {
		t.Error("a local denial counted as a physical attempt")
	}
}
