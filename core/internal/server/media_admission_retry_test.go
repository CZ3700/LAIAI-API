package server

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type creationScriptHook func(context.Context, redis.Cmder, redis.ProcessHook) error

func (creationScriptHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (creationScriptHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h creationScriptHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if (cmd.Name() != "eval" && cmd.Name() != "evalsha") || len(cmd.Args()) < 4 || !strings.HasPrefix(fmt.Sprint(cmd.Args()[3]), "laiai:{rate}:v2:op:") {
			return next(ctx, cmd)
		}
		return h(ctx, cmd, next)
	}
}

// Drop just the first creation script, either before the server sees it or
// after Redis actually committed. No synthetic counters or stubbed replies.
func dropCreationReply(before bool) creationScriptHook {
	var dropped atomic.Bool
	return func(ctx context.Context, cmd redis.Cmder, next redis.ProcessHook) error {
		if before && dropped.CompareAndSwap(false, true) {
			return io.ErrUnexpectedEOF
		}
		if err := next(ctx, cmd); err != nil { // includes EVALSHA's cold script cache miss
			return err
		}
		if dropped.CompareAndSwap(false, true) {
			return io.ErrUnexpectedEOF
		}
		return nil
	}
}

// Hide the real transaction outcome from GORM, on either side of COMMIT.
type loseAdmissionCommit struct {
	*sql.DB
	dropped  atomic.Bool
	rollback bool
}
type admissionTx struct {
	*sql.Tx
	pool   *loseAdmissionCommit
	window bool
}

func (p *loseAdmissionCommit) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &admissionTx{Tx: tx, pool: p}, nil
}
func (tx *admissionTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	if strings.Contains(q, "INSERT INTO task_create_windows") {
		tx.window = true
	}
	return tx.Tx.ExecContext(ctx, q, args...)
}
func (tx *admissionTx) Commit() error {
	drop := tx.window && tx.pool.dropped.CompareAndSwap(false, true)
	if drop && tx.pool.rollback {
		if err := tx.Tx.Rollback(); err != nil {
			return err
		}
		return io.ErrUnexpectedEOF
	}
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	if drop {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func dropAdmissionCommit(t *testing.T, r *mediaRig, rollback bool) {
	t.Helper()
	pool, err := r.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	db := r.db.Session(&gorm.Session{Context: t.Context()})
	db.Statement.ConnPool = &loseAdmissionCommit{DB: pool, rollback: rollback}
	r.app.srv.taskService.DB = db
}

func creationUsage(t *testing.T, cli *redis.Client) (used, receipts int) {
	t.Helper()
	keys, err := cli.Keys(t.Context(), "laiai:{rate}:v2:*").Result()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if strings.Contains(key, "seedance-test") || strings.Contains(key, "retry-private") || strings.Contains(key, "sunset") || strings.Contains(key, "tsk_") {
			t.Fatal("raw creation metadata in Redis key")
		}
		if strings.HasPrefix(key, "laiai:{rate}:v2:op:task:") {
			members, err := cli.SMembers(t.Context(), key).Result()
			if err != nil || len(members) == 0 {
				t.Fatalf("empty creation receipt: %v", err)
			}
			for _, member := range members {
				if !slices.Contains(keys, member) {
					t.Fatal("creation receipt contains non-counter data")
				}
			}
			ttl, err := cli.PTTL(t.Context(), key).Result()
			if err != nil || ttl <= 0 || ttl > 2*time.Minute {
				t.Fatalf("creation receipt TTL=%v err=%v", ttl, err)
			}
		}
		if strings.HasPrefix(key, "laiai:{rate}:v2:op:") {
			receipts++
			continue
		}
		n, err := cli.Get(t.Context(), key).Int()
		if err != nil {
			t.Fatal(err)
		}
		used += n
	}
	return used, receipts
}

func creationMinute(t *testing.T) {
	t.Helper()
	// The HTTP path uses real Redis and PG clocks. Keep this short sequence
	// in one minute without changing either service's clock.
	if left := time.Until(time.Now().Truncate(time.Minute).Add(time.Minute)); left < 2*time.Second {
		select {
		case <-time.After(left):
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
}

func TestM02CreationReceiptRetry(t *testing.T) {
	for _, tc := range []struct {
		name, fault                  string
		firstBatch, nextBatch, limit int
	}{
		{"redis applied", "after", 0, 0, 1},
		{"redis not reached", "before", 0, 0, 1},
		{"pg rolled back", "rollback", 0, 0, 1},
		{"pg committed", "commit", 0, 0, 1},
		{"batch to strict", "after", 3, 0, 3},
		{"strict to batch", "rollback", 0, 3, 3},
		{"batch never reached Redis", "before", 3, 3, 3},
		{"batch reply lost", "after", 3, 3, 3},
		{"batch PG rollback", "rollback", 3, 3, 3},
		{"batch PG commit unknown", "commit", 3, 3, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, tc.limit)
			mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('model_rate_limit_enabled','true'),('model_rate_limit_rpm',?)
                ON CONFLICT(name) DO UPDATE SET value=excluded.value`, fmt.Sprint(tc.limit))
			red := testredis.Start(t)
			r.app.srv.relay.ConfigureRates(admission.RatePolicy{LocalBatch: tc.firstBatch}, red)
			r.other.srv.relay.ConfigureRates(admission.RatePolicy{LocalBatch: tc.nextBatch}, red)
			switch tc.fault {
			case "before", "after":
				red.AddHook(dropCreationReply(tc.fault == "before"))
			case "rollback":
				mediaSQL(t, r.db, "ALTER TABLE task_create_windows ADD CONSTRAINT reject_admission CHECK(false)")
			case "commit":
				dropAdmissionCommit(t, r, false)
			}

			creationMinute(t)
			h := map[string]string{"Idempotency-Key": "retry-private"}
			first, _ := mediaReq(r.app, "POST", mediaPath, r.key, mediaBody, h)
			if tc.fault == "rollback" {
				mediaSQL(t, r.db, "ALTER TABLE task_create_windows DROP CONSTRAINT reject_admission")
			}
			var state struct {
				ID                 string
				Admitted, Released bool
				Effects, Used      int
			}
			if err := r.peer.Raw(`SELECT coalesce((SELECT task_id FROM task_runs),'') AS id,
                coalesce((SELECT admitted FROM task_runs),false) AS admitted,
                coalesce((SELECT lease_until<=clock_timestamp() FROM task_runs),false) AS released,
                (SELECT count(*) FROM tasks) + (SELECT count(*) FROM task_steps) +
                (SELECT count(*) FROM ledger_holds WHERE ref_type='task') AS effects,
                (SELECT coalesce(sum(used),0) FROM task_create_windows) AS used`).Scan(&state).Error; err != nil {
				t.Fatal(err)
			}
			before, ops := creationUsage(t, red)
			t.Logf("first=%d Redis bucket sum=%d receipts=%d PG admitted=%v sum=%d retained=%v effects=%d", first.Code, before, ops, state.Admitted, state.Used, state.ID != "", state.Effects)
			wantOps, wantPG, wantStatus := 1, 0, 503
			if tc.fault == "before" {
				wantOps = 0
			}
			if tc.fault == "commit" {
				wantPG = 2
			}
			if tc.firstBatch > 0 && (tc.fault == "before" || tc.fault == "after") {
				wantStatus = 429
			}
			// Each bucket contains the preallocated group. A replay may
			// confirm the initial unit, but cannot claim the group again.
			debit := 2 * max(1, tc.firstBatch)
			if first.Code != wantStatus || first.Header().Get("Retry-After") == "" || state.ID == "" || !state.Released {
				t.Errorf("uncertain admission must allow immediate takeover of the same task")
			}
			if before != debit*wantOps || ops != wantOps || state.Admitted != (tc.fault == "commit") || state.Used != wantPG {
				t.Errorf("unexpected coordinator or PG debit after injected fault")
			}
			if state.Effects != 0 || ark.submits.Load() != 0 {
				t.Fatalf("task effects before admission confirmation")
			}
			retry, out := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, h)
			after, ops := creationUsage(t, red)
			var pg int
			if err := r.peer.Raw("SELECT coalesce(sum(used),0) FROM task_create_windows").Scan(&pg).Error; err != nil {
				t.Fatal(err)
			}
			t.Logf("retry=%d Redis bucket sum=%d receipts=%d PG sum=%d upstream POSTs=%d", retry.Code, after, ops, pg, ark.submits.Load())
			if retry.Code != 202 || out["id"] != state.ID || after != debit || ops != 1 || pg != 2 || ark.submits.Load() != 1 {
				t.Fatalf("retry must use only the original grant and create exactly once")
			}
			if tc.firstBatch > 0 && tc.fault == "after" {
				for _, app := range []*gin999{r.app, r.other} {
					w, _ := mediaReq(app, "POST", mediaPath, r.key, mediaBody, nil)
					if w.Code != 429 || ark.submits.Load() != 1 {
						t.Fatalf("unknown batch was reissued status=%d creates=%d", w.Code, ark.submits.Load())
					}
				}
			}
		})
	}
}

func TestM02CreationRetryBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name          string
		batch, status int
		pg, rollback  bool
	}{
		{"strict lost Redis receipt", 0, 503, false, false},
		{"batch lost Redis receipt", 3, 429, false, false},
		{"batch committed", 3, 503, true, false},
		{"batch rolled back", 3, 503, true, true},
	} {
		t.Run("concurrent takeover/"+tc.name, func(t *testing.T) {
			ark := newMockArk(t)
			limit := max(1, tc.batch)
			r := newMediaRig(t, ark.srv.URL, limit)
			red := testredis.Start(t)
			if tc.pg {
				dropAdmissionCommit(t, r, tc.rollback)
			} else {
				red.AddHook(dropCreationReply(false))
			}
			nodes := []*gin999{r.app, r.other}
			for _, app := range nodes {
				app.srv.relay.ConfigureRates(admission.RatePolicy{LocalBatch: tc.batch}, red)
			}
			creationMinute(t)
			first, _ := createMedia(r, "retry-private", mediaBody)
			var id string
			if err := r.peer.Raw("SELECT task_id FROM task_runs").Scan(&id).Error; err != nil || first.Code != tc.status || id == "" {
				t.Fatalf("setup status=%d err=%v", first.Code, err)
			}
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := range 8 {
				wg.Go(func() {
					<-start
					w, body := mediaReq(nodes[i%2], "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "retry-private"})
					if w.Code != 202 || body["id"] != id {
						t.Errorf("retry %d status=%d same task=%v", i, w.Code, body["id"] == id)
					}
				})
			}
			close(start)
			wg.Wait()
			if ark.submits.Load() != 1 {
				t.Fatalf("takeover submitted %d tasks", ark.submits.Load())
			}
			// Only the node which received the original batch may still
			// have local grants. An unacknowledged batch has none.
			want := 1
			if tc.pg {
				for _, key := range []string{"", "spare"} {
					if w, _ := createMedia(r, key, mediaBody); w.Code != 202 {
						t.Fatalf("lost original spare grant %q: %d", key, w.Code)
					}
				}
				want = 3
			}
			for i, node := range nodes {
				if status, _ := node.srv.relay.CreationWindow(t.Context(), r.org, "seedance-test", limit); status != 429 {
					t.Fatalf("node %d reissued a grant: %d", i, status)
				}
			}
			var pg int
			if err := r.peer.Raw("SELECT sum(used) FROM task_create_windows").Scan(&pg).Error; err != nil {
				t.Fatal(err)
			}
			used, ops := creationUsage(t, red)
			if used != limit || ops != 1 || pg != want || int(ark.submits.Load()) != want {
				t.Fatalf("used=%d receipts=%d PG=%d upstream=%d want=%d", used, ops, pg, ark.submits.Load(), want)
			}
		})
	}
	t.Run("ingress still charges every attempt", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 1)
		red := testredis.Start(t)
		for _, app := range []*gin999{r.app, r.other} {
			app.srv.relay.ConfigureRates(admission.RatePolicy{}, red)
		}
		r.key = issueControlledKey(t, r.app, r.token, map[string]any{"rpm_limit": 3})
		creationMinute(t)
		mediaSQL(t, r.db, "ALTER TABLE task_create_windows ADD CONSTRAINT reject_admission CHECK(false)")
		first, _ := createMedia(r, "retry-private", mediaBody)
		mediaSQL(t, r.db, "ALTER TABLE task_create_windows DROP CONSTRAINT reject_admission")
		changed, _ := createMedia(r, "retry-private", strings.Replace(mediaBody, "sunset", "night", 1))
		retry, _ := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "retry-private"})
		replay, _ := createMedia(r, "retry-private", mediaBody)
		used, ops := creationUsage(t, red)
		if first.Code != 503 || changed.Code != 409 || retry.Code != 202 || replay.Code != 429 || replay.Header().Get("Retry-After") == "" || used != 4 || ops != 4 || ark.submits.Load() != 1 {
			t.Fatalf("first=%d changed=%d retry=%d replay=%d used=%d receipts=%d upstream=%d", first.Code, changed.Code, retry.Code, replay.Code, used, ops, ark.submits.Load())
		}
	})
	t.Run("unkeyed failure does not bind a future request", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 2)
		red := testredis.Start(t)
		red.AddHook(dropCreationReply(false))
		r.app.srv.relay.ConfigureRates(admission.RatePolicy{}, red)
		creationMinute(t)
		first, _ := createMedia(r, "", mediaBody)
		second, _ := createMedia(r, "", mediaBody)
		used, ops := creationUsage(t, red)
		var runs int
		if err := r.peer.Raw("SELECT count(*) FROM task_runs").Scan(&runs).Error; err != nil {
			t.Fatal(err)
		}
		if first.Code != 503 || second.Code != 202 || used != 2 || ops != 2 || runs != 1 || ark.submits.Load() != 1 {
			t.Fatalf("first=%d second=%d used=%d receipts=%d runs=%d upstream=%d", first.Code, second.Code, used, ops, runs, ark.submits.Load())
		}
	})
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprintf("expired detached intent has no task or ledger effects committed=%t", committed), func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 1)
			red := testredis.Start(t)
			if committed {
				dropAdmissionCommit(t, r, false)
			} else {
				red.AddHook(dropCreationReply(false))
			}
			r.app.srv.relay.ConfigureRates(admission.RatePolicy{}, red)
			creationMinute(t)
			first, _ := createMedia(r, "retry-private", mediaBody)
			expired := r.db.Exec("UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '1 second' WHERE phase='reserved' AND admitted=?", committed)
			if first.Code != 503 || expired.Error != nil || expired.RowsAffected != 1 {
				t.Fatalf("missing detached reservation status=%d rows=%d err=%v", first.Code, expired.RowsAffected, expired.Error)
			}
			r.other.srv.taskService.PollOnce(t.Context())
			fresh, _ := createMedia(r, "retry-private", mediaBody)
			var effects int
			if err := r.db.Raw(`SELECT (SELECT count(*) FROM tasks)+(SELECT count(*) FROM task_runs)+
            (SELECT count(*) FROM task_steps)+(SELECT count(*) FROM ledger_holds WHERE ref_type='task')`).Scan(&effects).Error; err != nil {
				t.Fatal(err)
			}
			if fresh.Code != 429 || fresh.Header().Get("Retry-After") == "" || effects != 0 || ark.submits.Load() != 0 {
				t.Fatalf("fresh request reused a prior receipt or leaked work status=%d effects=%d upstream=%d", fresh.Code, effects, ark.submits.Load())
			}
		})
	}
	t.Run("local window retries the same operation", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 1)
		creationMinute(t)
		mediaSQL(t, r.db, "ALTER TABLE task_create_windows ADD CONSTRAINT reject_admission CHECK(false)")
		first, _ := createMedia(r, "retry-private", mediaBody)
		mediaSQL(t, r.db, "ALTER TABLE task_create_windows DROP CONSTRAINT reject_admission")
		retry, _ := createMedia(r, "retry-private", mediaBody)
		fresh, _ := createMedia(r, "new", mediaBody)
		if first.Code != 503 || retry.Code != 202 || fresh.Code != 429 || ark.submits.Load() != 1 {
			t.Fatalf("local first=%d retry=%d fresh=%d upstream=%d", first.Code, retry.Code, fresh.Code, ark.submits.Load())
		}
	})
}

func TestM02CreationDistinctOperations(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 7)
	sibling := issueControlledKey(t, r.app, r.token, nil)
	other, org := seedUserWithCredit(t, r.app, "different-owner@example.com", "100")
	r.policy["org_ids"] = []uint64{r.org, uint64(org)}
	r.configure(t)
	red := testredis.Start(t)
	for _, app := range []*gin999{r.app, r.other} {
		app.srv.relay.ConfigureRates(admission.RatePolicy{}, red)
	}
	creationMinute(t)
	first, one := createMedia(r, "retry-private", mediaBody)
	id, _ := one["id"].(string)
	if first.Code != 202 || id == "" {
		t.Fatalf("first status=%d", first.Code)
	}
	postMediaEvent(t, r, id, "cgt-1", "succeeded")
	assertTerminal(t, r, id, "succeeded")
	replay, out := createMedia(r, "retry-private", mediaBody)
	if replay.Code != 202 || out["id"] != id || ark.submits.Load() != 1 {
		t.Fatal("retained terminal task must replay")
	}
	mediaSQL(t, r.db, "UPDATE task_runs SET retain_until=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
	r.other.srv.taskService.PollOnce(t.Context())
	seen := map[string]bool{id: true}
	for i, tc := range []struct{ apiKey, key string }{
		{r.key, "retry-private"}, {r.key, "different"}, {sibling, "retry-private"}, {other, "retry-private"},
		{r.key, ""}, {r.key, ""},
	} {
		w, body := mediaReq(r.other, "POST", mediaPath, tc.apiKey, mediaBody, map[string]string{"Idempotency-Key": tc.key})
		next, _ := body["id"].(string)
		if w.Code != 202 || next == "" || seen[next] {
			t.Fatalf("independent task %d status=%d reused=%v", i, w.Code, seen[next])
		}
		seen[next] = true
	}
	edit, _ := mediaReq(r.app, "POST", mediaPath+"/edits", r.key, mediaBody, map[string]string{"Idempotency-Key": "retry-private"})
	used, ops := creationUsage(t, red)
	if edit.Code != 429 || edit.Header().Get("Retry-After") == "" || used != 7 || ops != 7 || ark.submits.Load() != 7 {
		t.Fatalf("independent action status=%d used=%d receipts=%d upstream=%d", edit.Code, used, ops, ark.submits.Load())
	}
}

func TestM02CreationVetoAfterCharge(t *testing.T) {
	for _, mode := range []string{"pg full", "new bucket full"} {
		t.Run(mode, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 2)
			red := testredis.Start(t)
			r.other.srv.relay.ConfigureRates(admission.RatePolicy{}, red)
			setLimit := func(n int) {
				r.policy["models"] = map[string]any{"seedance-test": map[string]any{"create_rpm": n}}
				r.configure(t)
			}
			h := map[string]string{"Idempotency-Key": "retry-private"}
			wantPosts, wantUsed, wantOps := 2, 1, 1
			creationMinute(t)
			if mode == "pg full" {
				// A local-only node filled PG. The shared store has no charges yet.
				for range 2 {
					if w, _ := createMedia(r, "", mediaBody); w.Code != 202 {
						t.Fatalf("local fixture %d", w.Code)
					}
				}
			} else {
				// The first attempt spent the org quota. A peer subsequently
				// enables a platform bucket with no available quota.
				wantPosts, wantUsed, wantOps = 0, 3, 2
				mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('model_rate_limit_enabled','true'),('model_rate_limit_rpm','4')
                    ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
				r.app.srv.relay.ConfigureRates(admission.RatePolicy{}, red)
				setLimit(0)
				red.AddHook(dropCreationReply(false))
				if w, _ := createMedia(r, "retry-private", mediaBody); w.Code != 503 {
					t.Fatalf("missing fault %d", w.Code)
				}
				setLimit(1)
				if !r.other.srv.relay.AllowModelCreateRPM("seedance-test", 1) {
					t.Fatal("could not fill platform bucket")
				}
			}
			for range 2 {
				w, _ := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, h)
				if w.Code != 429 || w.Header().Get("Retry-After") == "" || int(ark.submits.Load()) != wantPosts {
					t.Fatalf("veto=%d upstream=%d", w.Code, ark.submits.Load())
				}
			}
			setLimit(3)
			accepted, _ := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, h)
			used, ops := creationUsage(t, red)
			if accepted.Code != 202 || int(ark.submits.Load()) != wantPosts+1 || used != wantUsed || ops != wantOps {
				t.Fatalf("recovery=%d upstream=%d Redis used=%d want %d receipts=%d want %d", accepted.Code, ark.submits.Load(), used, wantUsed, ops, wantOps)
			}
		})
	}
}
