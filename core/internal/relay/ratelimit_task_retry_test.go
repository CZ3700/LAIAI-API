package relay

import (
	"context"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/redis/go-redis/v9"
)

func TestR10TaskCreationWindow(t *testing.T) {
	now := time.Unix(1_700_000_040, 0)
	cli := testredis.Start(t)
	gateway := func(shared *redis.Client, batch, rpm int) *Relay {
		policyAt := now
		r := &Relay{Now: func() time.Time { return policyAt }, rateEnabled: rpm > 0, rateRPM: rpm, ratePolAt: policyAt}
		r.windows.Now = func() time.Time { return now }
		r.ConfigureRates(admission.RatePolicy{LocalBatch: batch}, shared)
		return r
	}
	// R10 shares spare units, but only the original script reply grants them.
	t.Run("only the first reply issues local grants", func(t *testing.T) {
		a, b := gateway(cli, 3, 3), gateway(cli, 3, 3)
		check := func(r *Relay, id string, want int) {
			t.Helper()
			status, _ := r.TaskCreationWindow(t.Context(), 1, "mixed", 3, id)
			if status != want {
				t.Fatalf("operation %q got %d, want %d", id, status, want)
			}
		}
		check(a, "first", 0)
		check(b, "first", 0)
		check(a, "first", 0)
		check(b, "", 429)
		offline := redis.NewClient(cli.Options())
		_ = offline.Close()
		a.windows.Redis = offline
		check(a, "", 0)
		check(a, "", 0)
		check(a, "", 429)
		check(a, "third", 429)
		a.windows.Redis = cli
		check(a, "first", 0)
		check(a, "", 429)
		now = now.Add(time.Minute)
		check(b, "first", 0)
		check(a, "first", 0)
		check(a, "", 429)
		check(b, "", 0)
		now = now.Add(time.Minute)
		b.windows.Redis = offline
		check(b, "", 429) // the unused grant belonged to the preceding minute
	})
	t.Run("batch falls back to one when a complete group will not fit", func(t *testing.T) {
		a, b := gateway(cli, 3, 5), gateway(cli, 3, 5)
		for i, tc := range []struct {
			node *Relay
			id   string
			want int
		}{
			{a, "first", 0}, {b, "second", 0}, {b, "third", 0},
			{b, "fourth", 429}, {a, "", 0}, {a, "", 0}, {a, "", 429},
		} {
			if code, _ := tc.node.TaskCreationWindow(t.Context(), 1, "partial", 5, tc.id); code != tc.want {
				t.Errorf("request %d got %d, want %d", i, code, tc.want)
			}
		}
	})
	t.Run("a late batch reply cannot create next-minute credit", func(t *testing.T) {
		a := gateway(cli, 3, 3)
		start := now
		before, err := cli.DBSize(t.Context()).Result()
		if err != nil {
			t.Fatal(err)
		}
		a.windows.Now = func() time.Time {
			// Move forward only after the script created its counters.
			n, err := cli.DBSize(t.Context()).Result()
			if err != nil {
				t.Fatal(err)
			}
			if n > before {
				now = start.Add(time.Minute)
			}
			return now
		}
		if code, _ := a.TaskCreationWindow(t.Context(), 1, "late", 3, "late-reply"); code != 429 {
			t.Fatalf("expired batch status=%d", code)
		}
		offline := redis.NewClient(cli.Options())
		_ = offline.Close()
		a.windows.Redis = offline
		if code, _ := a.CreationWindow(t.Context(), 1, "late", 3); code != 429 {
			t.Fatalf("late split issued credit in a new minute: %d", code)
		}
	})
	t.Run("replay adds one newly enabled bucket without issuing grants", func(t *testing.T) {
		a, b := gateway(cli, 3, 0), gateway(cli, 3, 3)
		if code, _ := a.TaskCreationWindow(t.Context(), 1, "added", 3, "same"); code != 0 {
			t.Fatalf("initial platform debit %d", code)
		}
		if code, _ := b.TaskCreationWindow(t.Context(), 1, "added", 3, "same"); code != 0 {
			t.Fatalf("new org bucket %d", code)
		}
		if code, _ := b.CreationWindow(t.Context(), 1, "added", 3); code != 429 {
			t.Fatalf("peer minted a joint grant during replay %d", code)
		}
		strict := gateway(cli, 0, 3)
		for _, want := range []int{0, 0, 429} {
			if code, _ := strict.ModelWindow(t.Context(), 1, "added"); code != want {
				t.Fatalf("new bucket got %d, want %d", code, want)
			}
		}
	})
	t.Run("grants follow the limiting bucket and exact policy", func(t *testing.T) {
		a := gateway(cli, 3, 2)
		if code, _ := a.TaskCreationWindow(t.Context(), 1, "bounds", 4, "first"); code != 0 {
			t.Fatalf("initial joint debit %d", code)
		}
		offline := redis.NewClient(cli.Options())
		_ = offline.Close()
		a.windows.Redis = offline
		for _, tc := range []struct{ org, limit, want int }{
			{1, 3, 429}, {2, 4, 429}, {1, 4, 0}, {1, 4, 429},
		} {
			if code, _ := a.CreationWindow(t.Context(), uint64(tc.org), "bounds", tc.limit); code != tc.want {
				t.Errorf("org %d limit %d got %d, want %d", tc.org, tc.limit, code, tc.want)
			}
		}
	})
	t.Run("pending local grant and refund expire with the original minute", func(t *testing.T) {
		a := gateway(cli, 3, 3)
		if code, _ := a.CreationWindow(t.Context(), 1, "rollover", 3); code != 0 {
			t.Fatalf("initial batch %d", code)
		}
		rates, ok := a.PlanCreationRates(1, "rollover", 3)
		if !ok {
			t.Fatal("missing production policy")
		}
		first, second := rates.LocalGrant(), rates.LocalGrant()
		if first == nil || second == nil {
			t.Fatal("missing local grants")
		}
		grant := first.Take()
		if grant == nil {
			t.Fatal("missing withdrawal")
		}
		now = now.Add(time.Minute)
		if second.Take() != nil {
			t.Fatal("spent an expired local grant")
		}
		if err := grant.Settle(t.Context(), 0, true); err != nil {
			t.Fatal(err)
		}
		if rates.LocalGrant() != nil {
			t.Fatal("restored an expired local grant")
		}
		if code, uncertain := rates.Reserve(t.Context(), "fresh-minute"); code != 0 || uncertain {
			t.Fatalf("next minute refused status=%d uncertain=%v", code, uncertain)
		}
		for _, want := range []int{0, 0, 429} {
			if code, _ := a.CreationWindow(t.Context(), 1, "rollover", 3); code != want {
				t.Fatalf("new minute got %d want %d", code, want)
			}
		}
	})
	t.Run("a canceled request is not capacity exhaustion", func(t *testing.T) {
		r := gateway(cli, 3, 3)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		for _, id := range []string{"", "canceled"} {
			if code, _ := r.TaskCreationWindow(ctx, 1, "cancel", 3, id); code != 503 {
				t.Errorf("preflight status=%d, want 503", code)
			}
		}
	})
	t.Run("an old random receipt cannot be attributed to a claim", func(t *testing.T) {
		r := gateway(cli, 0, 1)
		if code, _ := r.CreationWindow(t.Context(), 1, "legacy", 1); code != 0 {
			t.Fatalf("legacy debit %d", code)
		}
		for _, want := range []int{429, 0} {
			code, _ := r.TaskCreationWindow(t.Context(), 1, "legacy", 1, "resumed")
			if code != want {
				t.Fatalf("resumed in minute %d got %d, want %d", now.Unix()/60, code, want)
			}
			now = now.Add(time.Minute)
		}
	})
	for _, shared := range []bool{true, false} {
		name := "local"
		var client *redis.Client
		if shared {
			name, client = "shared", cli
		}
		t.Run(name+" policy changes between submissions", func(t *testing.T) {
			r := gateway(client, 0, 1)
			create := func(model string, rpm, limit int, id string, want int) {
				t.Helper()
				r.rateEnabled, r.rateRPM = rpm > 0, rpm
				code, _ := r.TaskCreationWindow(t.Context(), 1, model, limit, id)
				if code != want {
					t.Errorf("%s org=%d model=%d status=%d want=%d", model, rpm, limit, code, want)
				}
			}
			create("remove-org", 1, 1, "a", 0)
			create("remove-org", 0, 1, "a", 0)
			create("remove-org", 0, 1, "b", 429)
			create("add-org", 0, 1, "c", 0)
			create("add-org", 1, 1, "c", 0)
			create("add-org", 1, 0, "d", 429)
			create("add-model", 1, 0, "e", 0)
			create("add-model", 1, 1, "e", 0)
			create("add-model", 0, 1, "f", 429)
			create("toggle-model", 1, 1, "g", 0)
			create("toggle-model", 1, 0, "g", 0)
			create("toggle-model", 0, 0, "g", 0)
			create("toggle-model", 0, 1, "h", 429)
			create("toggle-model", 1, 1, "g", 0)
			create("toggle-model", 1, 0, "i", 429)
			create("atomic-denial", 1, 0, "j", 0)
			create("atomic-denial", 1, 1, "k", 429)
			create("atomic-denial", 0, 1, "l", 0)
		})
	}
}
