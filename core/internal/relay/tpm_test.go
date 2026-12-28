package relay

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/redis/go-redis/v9"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestReserveAndReconcileTPM(t *testing.T) {
	ctx := context.Background()
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%t", shared), func(t *testing.T) {
			r := &Relay{Now: time.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), rateEnabled: true, rateTPM: 150, ratePolAt: time.Now()}
			if shared {
				r.windows.Redis = testredis.Start(t)
			}
			take := func(id uint64, limit int, model string, units int64, want int) *admission.Receipt {
				t.Helper()
				ticket, code := r.reserveTokens(ctx, newRequestID(), &identity.APIKey{ID: id, OrgID: 10, TPMLimit: limit}, model, units)
				if code != want {
					t.Fatalf("%d %s got %d want %d", id, model, code, want)
				}
				return ticket
			}
			a := take(1, 100, "gpt-5", 60, 0)
			take(1, 100, "gpt-5", 50, 429)
			if err := a.Settle(ctx, 20, true); err != nil {
				t.Fatal(err)
			}
			b := take(1, 100, "gpt-5", 80, 0)
			if err := b.Settle(ctx, 0, true); err != nil {
				t.Fatal(err)
			}
			take(1, 100, "gpt-5", 80, 0)
			take(2, 100, "gpt-5", 60, 429)
			take(2, 100, "other-model", 100, 0)
		})
	}
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := db.DB()
	defer raw.Close()
	if err := db.Exec(`CREATE TABLE ext_settings(name TEXT PRIMARY KEY,value TEXT NOT NULL)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO ext_settings (name,value) VALUES ('model_rate_limit_enabled','true'),('model_rate_limit_rpm','60'),('model_rate_limit_tpm','120')`).Error; err != nil {
		t.Fatal(err)
	}
	r := &Relay{Now: time.Now, DB: db}
	key := &identity.APIKey{ID: 5, OrgID: 2}
	a, code := r.reserveTokens(ctx, "sql-1", key, "sonnet", 100)
	if code != 0 {
		t.Fatal(code)
	}
	if _, code := r.reserveTokens(ctx, "sql-2", key, "sonnet", 30); code != 429 {
		t.Fatal(code)
	}
	if err := a.Settle(ctx, 80, true); err != nil {
		t.Fatal(err)
	}
	if _, code := r.reserveTokens(ctx, "sql-3", key, "sonnet", 40); code != 0 {
		t.Fatal(code)
	}
}

func TestR10AdmissionWindows(t *testing.T) {
	ctx := context.Background()
	cli := testredis.Start(t)
	now := time.Unix(1_700_000_040, 0)
	nodes := [2]*Relay{{}, {}}
	for _, r := range nodes {
		r.Now = func() time.Time { return now }
		r.windows.Now = r.Now
		r.ConfigureRates(admission.RatePolicy{ProviderRPM: map[string]int{"openai": 12}}, cli)
	}
	// Count real transport entries after winning the dispatch window, not just
	// attempted increments. Target 99 is shared by both parent channels.
	var upstream atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { upstream.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	ch := &Channel{ID: 1, Provider: "openai", SelectedConfigID: 99, TargetRPM: 7}
	other := &Channel{ID: 2, Provider: "openai", SelectedConfigID: 99, TargetRPM: 7}
	var group sync.WaitGroup
	for i := range 100 {
		group.Go(func() {
			r := nodes[i%2]
			_, status := r.DispatchWindow(ctx, []*Channel{ch, other}[i%2], fmt.Sprintf("req%d", i), 1)
			if status == 429 {
				return
			}
			if status != 0 {
				t.Errorf("window status=%d", status)
				return
			}
			resp, err := server.Client().Get(server.URL)
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
		})
	}
	group.Wait()
	if n := upstream.Load(); n != 7 {
		t.Fatalf("100 calls dispatched=%d want 7", n)
	}
	other.SelectedConfigID = 100
	for i := range 6 {
		_, code := nodes[i%2].DispatchWindow(ctx, other, fmt.Sprintf("other%d", i), 1)
		if (i < 5 && code != 0) || (i == 5 && code != 429) {
			t.Fatalf("sibling %d provider window status=%d", i, code)
		}
	}
	now = now.Add(time.Minute)
	if _, code := nodes[1].DispatchWindow(ctx, other, "next", 2); code != 0 {
		t.Fatalf("new window %d", code)
	}

	// Original window, idempotent settlement, explicit zero vs missing.
	limits := []admission.Limit{{Scope: "test:key", Max: 1000, Seconds: 60}, {Scope: "test:model", Max: 1000, Seconds: 60}}
	reserve := func(r *Relay, id string, n int64, want int) *admission.Receipt {
		t.Helper()
		rec, code := r.windows.Reserve(ctx, id, limits, n, true)
		if code != want {
			t.Fatalf("%s %d want %d", id, code, want)
		}
		return rec
	}
	a := reserve(nodes[0], "a", 600, 0)
	reserve(nodes[1], "b", 600, 429)
	if err := a.Settle(ctx, 350, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Settle(ctx, 0, true); err != nil {
		t.Fatal(err)
	}
	c := reserve(nodes[1], "c", 600, 0)
	reserve(nodes[1], "over", 51, 429)
	now = now.Add(time.Minute)
	z := reserve(nodes[1], "z", 900, 0)
	if err := c.Settle(ctx, 0, true); err != nil {
		t.Fatal(err)
	}
	reserve(nodes[0], "cross", 101, 429)
	if err := z.Settle(ctx, 0, true); err != nil {
		t.Fatal(err)
	}
	u := reserve(nodes[0], "explicit-zero", 1000, 0)
	if err := u.Settle(ctx, 0, false); err != nil {
		t.Fatal(err)
	}
	reserve(nodes[0], "unknown", 1, 429)
}

func TestR10RedisDegraded(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_700_000_040, 0)
	live := testredis.Start(t)
	offline := redis.NewClient(live.Options())
	_ = offline.Close()
	ch := &Channel{ID: 71, Provider: "openai", SelectedConfigID: 101, TargetRPM: 3}
	r := &Relay{Now: func() time.Time { return now }}
	r.windows.Now = r.Now
	r.ConfigureRates(admission.RatePolicy{}, offline)
	check := func(i, want int) {
		t.Helper()
		_, code := r.DispatchWindow(ctx, ch, fmt.Sprint(i), 1)
		if code != want {
			t.Fatalf("dispatch %d got %d want %d", i, code, want)
		}
	}
	check(1, 503)
	r.ConfigureRates(admission.RatePolicy{LocalBatch: 3}, live)
	check(2, 0)
	r.windows.Redis = offline
	check(3, 0)
	check(4, 0)
	check(5, 429)
	r.windows.Redis = live
	check(6, 429)
	now = now.Add(time.Minute)
	check(7, 0)
	r.windows.Redis = offline
	now = now.Add(time.Minute)
	check(8, 429)
}

func TestR10StrictOutbound(t *testing.T) {
	for _, tc := range []struct {
		path, body string
		want       int64
	}{
		{"/chat/completions", `{"max_tokens":5,"n":2,"best_of":3}`, 15},
		{"/responses", `{"max_output_tokens":8}`, 8},
		{"/messages", `{"max_tokens":80,"thinking":{"budget_tokens":40}}`, 80},
		{"/models/g:generateContent", `{"generationConfig":{"maxOutputTokens":50,"candidateCount":2,"thinkingConfig":{"thinkingBudget":10}}}`, 120},
		{"/models/g:generateContent", `{"generationConfig":{"maxOutputTokens":50}}`, -1},
		{"/chat/completions", `{"max_tokens":1.5}`, -1},
		{"/chat/completions", `{"max_tokens":6,"max_completion_tokens":1}`, -1},
		{"/chat/completions", `{"max_tokens":6,"max_tokens":1}`, -1},
		{"/chat/completions", `{"max_tokens":8,"messages":[{"image_url":"https://example.test/"}]}`, -1},
		{"/embeddings", `{"input":"test"}`, 0},
		{"/audio/speech", `{"input":"test"}`, -1},
	} {
		req, err := http.NewRequest("POST", "http://example.test"+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		n, ok := boundedTokens(&Channel{ID: 1, Provider: "openai"}, req)
		if ok != (tc.want >= 0) || ok && n != int64(len(tc.body))+32+tc.want {
			t.Errorf("bound for %s %s = %d %v, want %d", tc.path, tc.body, n, ok, tc.want)
		}
	}
}
