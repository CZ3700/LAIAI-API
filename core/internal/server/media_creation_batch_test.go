package server

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

func TestM02CreationBatchContention(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 5)
	red := testredis.Start(t)
	gate := r.app.srv.relay
	gate.ConfigureRates(admission.RatePolicy{LocalBatch: 3}, red)

	// Competing requests use the two remaining local units after the
	// availability check but before the transaction's final withdrawal.
	var armed atomic.Bool
	var admissions atomic.Int32
	if err := r.db.Callback().Update().After("gorm:update").Register("test:drain_creation_grants", func(tx *gorm.DB) {
		changes, ok := tx.Statement.Dest.(map[string]any)
		if !armed.Load() || !ok || tx.Statement.Table != "task_runs" || changes["admitted"] != true || admissions.Add(1) != 1 {
			return
		}
		for range 2 {
			if code, _ := gate.CreationWindow(t.Context(), r.org, "seedance-test", 5); code != 0 {
				t.Errorf("competing grant %d", code)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	var checked atomic.Bool
	red.AddHook(creationScriptHook(func(ctx context.Context, cmd redis.Cmder, next redis.ProcessHook) error {
		if !armed.Load() {
			return next(ctx, cmd)
		}
		var id string
		err := r.peer.Raw(`SELECT r.task_id FROM task_runs r CROSS JOIN task_create_windows w
            WHERE r.phase='reserved' AND NOT r.admitted FOR UPDATE OF r,w NOWAIT`).Scan(&id).Error
		if err != nil || id == "" || admissions.Load() != 1 {
			t.Errorf("Redis before PG rollback or under lock: admitted updates=%d visible=%v err=%v", admissions.Load(), id != "", err)
		}
		checked.Store(true)
		return next(ctx, cmd)
	}))
	beginRateMinute(t)
	if w, _ := createMedia(r, "", mediaBody); w.Code != 202 {
		t.Fatalf("unkeyed seed %d", w.Code)
	}
	armed.Store(true)
	w, _ := createMedia(r, "contended", mediaBody)
	var pg int
	if err := r.peer.Raw("SELECT sum(used) FROM task_create_windows").Scan(&pg).Error; err != nil {
		t.Fatal(err)
	}
	used, ops := creationUsage(t, red)
	if w.Code != 202 || admissions.Load() != 2 || !checked.Load() || pg != 2 || used != 4 || ops != 2 || ark.submits.Load() != 2 {
		t.Fatalf("status=%d admission writes=%d unlocked=%v PG=%d Redis=%d receipts=%d upstream=%d", w.Code, admissions.Load(), checked.Load(), pg, used, ops, ark.submits.Load())
	}
}

// The two nodes have independent grant pools and PG connections, but one
// Redis budget. A lost commit must neither duplicate nor strand a known grant.
func TestM02CreationSharedBatch(t *testing.T) {
	for _, scenario := range []string{
		"unkeyed then healthy keyed",
		"keyed then offline unkeyed",
		"local commit acknowledged only by PG",
		"local rollback verified in PG",
		"local PG veto before debit",
		"changed cap then restore",
		"remote receipt before PG veto",
	} {
		t.Run(scenario, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 3)
			live := testredis.Start(t)
			offline := redis.NewClient(live.Options())
			_ = offline.Close()
			connect := func(app *gin999, client *redis.Client) {
				app.srv.relay.ConfigureRates(admission.RatePolicy{LocalBatch: 3}, client)
			}
			connect(r.app, live)
			connect(r.other, live)
			request := func(app *gin999, key string, want int) string {
				t.Helper()
				h := map[string]string{}
				if key != "" {
					h["Idempotency-Key"] = key
				}
				w, body := mediaReq(app, "POST", mediaPath, r.key, mediaBody, h)
				id, _ := body["id"].(string)
				if w.Code != want || (want == 202 && id == "") || (want != 202 && w.Header().Get("Retry-After") == "") {
					t.Fatalf("key %q status=%d want=%d creates=%d", key, w.Code, want, ark.submits.Load())
				}
				return id
			}
			beginRateMinute(t)
			switch scenario {
			case "changed cap then restore":
				request(r.app, "", 202)
				connect(r.app, offline)
				r.policy["models"] = map[string]any{"seedance-test": map[string]any{"create_rpm": 5}}
				r.configure(t)
				request(r.app, "changed-cap", 429)
				r.policy["models"] = map[string]any{"seedance-test": map[string]any{"create_rpm": 3}}
				r.configure(t)
				request(r.app, "second", 202)
			case "remote receipt before PG veto":
				mediaSQL(t, r.db, "ALTER TABLE task_create_windows ADD CONSTRAINT fail_pg CHECK(false)")
				request(r.app, "first", 503)
				mediaSQL(t, r.db, "ALTER TABLE task_create_windows DROP CONSTRAINT fail_pg")
				connect(r.app, offline)
				// A takeover cannot use a fresh grant to confirm an earlier
				// Redis attempt, even when this node has two units left.
				request(r.app, "first", 429)
				connect(r.app, live)
				request(r.app, "first", 202)
				connect(r.app, offline)
				request(r.app, "", 202)
			case "keyed then offline unkeyed":
				request(r.app, "first", 202)
				connect(r.app, offline)
				request(r.app, "", 202)
			default:
				request(r.app, "", 202)
				if scenario == "unkeyed then healthy keyed" {
					request(r.app, "second", 202)
				} else {
					connect(r.app, offline)
					if scenario == "local PG veto before debit" {
						mediaSQL(t, r.db, "ALTER TABLE task_runs ADD CONSTRAINT fail_pg CHECK(NOT admitted) NOT VALID")
					} else {
						dropAdmissionCommit(t, r, scenario == "local rollback verified in PG")
					}
					request(r.app, "second", 503)
					if scenario == "local PG veto before debit" {
						mediaSQL(t, r.db, "ALTER TABLE task_runs DROP CONSTRAINT fail_pg")
					}
					if scenario == "local commit acknowledged only by PG" {
						connect(r.other, offline)
						request(r.other, "second", 202)
						connect(r.other, live)
					} else {
						request(r.app, "second", 202)
					}
				}
			}
			pending := func() int {
				t.Helper()
				var n int
				if err := r.peer.Raw("SELECT count(*) FROM task_runs WHERE NOT admitted").Scan(&n).Error; err != nil {
					t.Fatal(err)
				}
				return n
			}
			// Both rejections are 429. A definitive first refusal has
			// no receipt, whereas an offline operation may have committed.
			before := pending()
			request(r.other, "peer", 429)
			if n := pending(); n != before {
				t.Fatalf("known refusal retained a new claim: before=%d after=%d", before, n)
			}
			connect(r.app, offline)
			third := request(r.app, "third", 202)
			if id := request(r.other, "third", 202); id != third {
				t.Fatal("peer did not read back local admission")
			}
			request(r.app, "fourth", 429)
			// Probe the remaining local stock separately: PG alone must not
			// be the reason a duplicate refund fails to create a fourth job.
			if status, _ := r.app.srv.relay.CreationWindow(t.Context(), r.org, "seedance-test", 3); status != 429 {
				t.Fatalf("spurious local refund: status=%d", status)
			}
			connect(r.app, live)
			request(r.app, "fourth", 429)
			if n := pending(); n != before+1 {
				t.Fatalf("lost uncertain claim on reconnect: before=%d after=%d", before, n)
			}
			used, ops := creationUsage(t, live)
			var pg int
			if err := r.peer.Raw("SELECT coalesce(sum(used),0) FROM task_create_windows").Scan(&pg).Error; err != nil {
				t.Fatal(err)
			}
			if pg != 3 || used != 3 || ops != 1 || ark.submits.Load() != 3 {
				t.Fatalf("PG=%d Redis=%d receipts=%d creates=%d", pg, used, ops, ark.submits.Load())
			}
		})
	}
}

// Twelve distinct requests race for the last two units of a joint batch.
// At least one winner must be keyed, even if the unkeyed contender wins.
func TestM02CreationBatchOfflineRace(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 5)
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('model_rate_limit_enabled','true'),('model_rate_limit_rpm','3')
		ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	live := testredis.Start(t)
	offline := redis.NewClient(live.Options())
	_ = offline.Close()
	policy := admission.RatePolicy{LocalBatch: 7}
	gate := r.app.srv.relay
	gate.ConfigureRates(policy, live)
	beginRateMinute(t)
	if w, _ := createMedia(r, "", mediaBody); w.Code != 202 {
		t.Fatalf("seed status %d", w.Code)
	}
	gate.ConfigureRates(policy, offline)
	var wg sync.WaitGroup
	var accepted atomic.Int32
	start := make(chan struct{})
	for i := range 12 {
		wg.Go(func() {
			key := ""
			if i > 0 {
				key = fmt.Sprintf("mixed-%d", i)
			}
			<-start
			w, _ := createMedia(r, key, mediaBody)
			if w.Code == 202 {
				accepted.Add(1)
			} else if w.Code != 429 || w.Header().Get("Retry-After") == "" {
				t.Errorf("request %d status=%d", i, w.Code)
			}
		})
	}
	close(start)
	wg.Wait()
	gate.ConfigureRates(policy, live)
	if code, _ := gate.CreationWindow(t.Context(), r.org, "seedance-test", 5); code != 429 {
		t.Fatalf("extra grant on reconnect: %d", code)
	}
	var pg int
	if err := r.peer.Raw("SELECT sum(used) FROM task_create_windows").Scan(&pg).Error; err != nil {
		t.Fatal(err)
	}
	used, ops := creationUsage(t, live)
	if accepted.Load() != 2 || ark.submits.Load() != 3 || used != 6 || ops != 1 || pg != 6 {
		t.Fatalf("offline accepted=%d upstream=%d Redis=%d receipts=%d PG=%d", accepted.Load(), ark.submits.Load(), used, ops, pg)
	}
}
