package relay

import (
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
	t.Run("batch grants cannot be replayed or spent as an idempotent receipt", func(t *testing.T) {
		a, b := gateway(cli, 3, 5), gateway(cli, 0, 5)
		check := func(r *Relay, id string, want int) {
			t.Helper()
			status, _ := r.TaskCreationWindow(t.Context(), 1, "mixed", 5, id)
			if status != want {
				t.Fatalf("operation %q got %d, want %d", id, status, want)
			}
		}
		check(a, "", 0) // 1 ordinary request plus 2 grants
		check(a, "first", 0)
		check(b, "first", 0)
		check(a, "first", 0)
		check(b, "second", 0)
		check(a, "third", 429)
		offline := redis.NewClient(cli.Options())
		_ = offline.Close()
		a.windows.Redis = offline
		check(a, "third", 503)
		check(a, "", 0)
		check(a, "", 0)
		check(a, "", 429)
		a.windows.Redis = cli
		check(b, "third", 429)
		now = now.Add(time.Minute)
		check(a, "first", 0)
		check(b, "first", 0)
		for _, id := range []string{"2", "third", "4", "5"} {
			check(b, id, 0)
		}
		check(b, "6", 429)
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
