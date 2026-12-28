package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

// PostgreSQL can evaluate a volatile time predicate before waiting for
// a row. Block with a lock only, not a new row version. Releasing that
// lock must not let an expired poll write progress or settle a hold.
func TestM03PollCommitAfterWait(t *testing.T) {
	for _, status := range []string{task.StatusRunning, task.StatusFailed} {
		for _, expires := range []string{"valid", "lease", "deadline"} {
			t.Run(status+"-"+expires, func(t *testing.T) {
				entered, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				var calls atomic.Int32
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.Method == http.MethodPost {
						io.WriteString(w, `{"id":"wait"}`)
						return
					}
					if calls.Add(1) == 1 {
						close(entered)
					}
					select {
					case <-release:
					case <-req.Context().Done():
						return
					}
					fmt.Fprintf(w, `{"id":"wait","status":%q}`, status)
				}))
				t.Cleanup(up.Close)
				r := newMediaRig(t, up.URL, 10)
				id := submitVideoTask(t, r.app, r.key)
				worker := r.other.srv.taskService
				// No renewal can race this deliberately short wait.
				worker.PollLease = time.Minute
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				defer unblock()
				done := make(chan int, 1)
				go func() { done <- worker.PollOnce(ctx) }()
				select {
				case <-entered:
				case <-done:
					t.Fatal("missing poll")
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}

				before := readRun(t, r.db, id)
				if before.LeaseOwner == "" || before.PollCount != 0 {
					t.Fatal("poll did not hold the first lease")
				}
				blockMediaCommit(t, ctx, r.db, "run", id, expires, unblock, done)
				select {
				case n := <-done:
					if n != 1 || calls.Load() != 1 {
						t.Fatalf("claimed %d calls %d", n, calls.Load())
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}

				var current struct {
					Status           string
					Attempts, Events int
					Hold             int8
				}
				err := r.db.Raw(`SELECT t.status,t.poll_attempts AS attempts,h.status AS hold,
      (SELECT count(*) FROM task_events e WHERE e.task_id=t.task_id) AS events
      FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id WHERE t.task_id=?`, id).Take(&current).Error
				if err != nil {
					t.Fatal(err)
				}
				after := readRun(t, r.db, id)
				if expires != "valid" {
					if current.Status != task.StatusQueued || current.Hold != ledger.HoldActive || current.Attempts != 0 || current.Events != 0 || before != after {
						t.Fatalf("late write status=%s hold=%d attempts=%d events=%d revision=%d->%d", current.Status, current.Hold, current.Attempts, current.Events, before.Revision, after.Revision)
					}
					return
				}
				if status == task.StatusFailed {
					assertTerminal(t, r, id, task.StatusFailed)
					if current.Hold != ledger.HoldReleased {
						t.Fatalf("hold=%d", current.Hold)
					}
				} else if current.Status != task.StatusRunning || current.Hold != ledger.HoldActive || current.Attempts != 1 || after.PollCount != 1 || after.LeaseOwner != "" || after.Revision != before.Revision+1 {
					t.Fatalf("missing progress status=%s hold=%d attempts=%d", current.Status, current.Hold, current.Attempts)
				}
			})
		}
	}
}

// Hold exactly one row without changing its version. Confirm a blocked
// writer while the lease is still valid. Check expiry on the database
// clock after the wait. A sleep alone cannot prove the required ordering.
func blockMediaCommit(t *testing.T, ctx context.Context, db *gorm.DB, table, id, boundary string, release func(), done <-chan int) {
	t.Helper()
	var relation, key string
	switch table {
	case "run":
		relation, key = "task_runs", "task_id=?"
	case "delivery":
		relation, key = "task_deliveries", "target_type='customer' AND event_id=?"
	default:
		t.Fatal("unknown lock target")
	}
	target := relation + " WHERE " + key
	expr := "lease_until"
	switch boundary {
	case "bind":
		if table != "run" {
			t.Fatal("expected run")
		}
		expr = "bind_deadline"
		mediaSQL(t, db, "UPDATE task_runs SET bind_deadline=clock_timestamp()+interval '1200 milliseconds' WHERE task_id=?", id)
	case "deadline":
		if table != "run" {
			t.Fatal("expected run")
		}
		expr = "deadline"
		mediaSQL(t, db, "UPDATE task_runs SET bind_deadline=clock_timestamp(), deadline=clock_timestamp()+interval '1200 milliseconds' WHERE task_id=?", id)
	case "lease", "renew":
		ms := 1200
		if boundary == "renew" {
			ms = 2200
		}
		mediaSQL(t, db, "UPDATE "+relation+" SET lease_until=clock_timestamp()+? * interval '1 ms' WHERE "+key, ms, id)
	case "valid":
	default:
		t.Fatal("unknown lease boundary")
	}
	query := "SELECT floor(extract(epoch FROM (" + expr + "-clock_timestamp()))*1000)::bigint FROM " + target
	holdWriterUntil(t, ctx, db, query, id, boundary != "valid", release, done)
}

func TestM03RenewAfterWait(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			io.WriteString(w, `{"id":"slow"}`)
			return
		}
		if calls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-req.Context().Done():
		case <-release:
			io.WriteString(w, `{"id":"slow","status":"running"}`)
		}
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 10)
	id := submitVideoTask(t, r.app, r.key)
	worker := r.other.srv.taskService
	worker.PollLease = 3 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	defer unblock()
	done := make(chan int, 1)
	go func() { done <- worker.PollOnce(ctx) }()
	select {
	case <-entered:
	case <-done:
		t.Fatal("missing poll")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	before := readRun(t, r.db, id)
	blockMediaCommit(t, ctx, r.db, "run", id, "renew", func() {}, done)
	// Losing the lease must cancel the still-blocked HTTP operation.
	select {
	case n := <-done:
		if n != 1 || calls.Load() != 1 {
			t.Fatalf("claims %d calls %d", n, calls.Load())
		}
	case <-time.After(2 * time.Second):
		unblock()
		select {
		case <-done:
		case <-ctx.Done():
		}
		t.Fatal("late renewal retained HTTP ownership")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var expired bool
	if err := r.db.Raw("SELECT lease_until<=clock_timestamp() FROM task_runs WHERE task_id=?", id).Row().Scan(&expired); err != nil || !expired || before != readRun(t, r.db, id) {
		t.Fatalf("late renewal mutated run: expired=%t err=%v", expired, err)
	}
}

func TestM05DeliveryAfterWait(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var calls atomic.Int32
	seen := make(chan string, 3)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		select {
		case seen <- req.Header.Get("X-Event-ID"):
		default:
		}
		if calls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
			w.WriteHeader(204)
		case <-req.Context().Done():
		}
	}))
	t.Cleanup(hook.Close)
	ark := newMockArk(t)
	ark.queryState.Store(`{"id":"cgt-1","status":"running"}`)
	r := newMediaRig(t, ark.srv.URL, 10)
	setupMediaProvider(t, r, "volcengine")
	w, out := createMedia(r, "delivery-wait", strings.TrimSuffix(mediaBody, "}")+fmt.Sprintf(`,"callback_url":%q}`, hook.URL+"/hook"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("create status=%d", w.Code)
	}
	id := out["id"].(string)
	worker := r.other.srv.taskService
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	defer unblock()
	if n := worker.PollOnce(ctx); n != 1 {
		t.Fatalf("claimed %d polls", n)
	}
	done := make(chan int, 1)
	go func() { done <- worker.DeliverOnce(ctx, 1) }()
	select {
	case <-entered:
	case n := <-done:
		t.Fatalf("missing progress send: %d", n)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	event := <-seen
	if event == "" {
		t.Fatal("progress has no event id")
	}
	blockMediaCommit(t, ctx, r.db, "delivery", event, "lease", unblock, done)
	select {
	case n := <-done:
		if n != 1 {
			t.Fatalf("claimed %d", n)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check := func(want string, n int) {
		t.Helper()
		var state string
		var attempt int
		if err := r.db.Raw("SELECT status,attempt FROM task_deliveries WHERE task_id=? AND event_id=? AND target_type='customer'", id, event).Row().Scan(&state, &attempt); err != nil {
			t.Fatal(err)
		}
		if state != want || attempt != n {
			t.Fatalf("delivery status=%s attempt=%d, want %s attempt=%d", state, attempt, want, n)
		}
	}
	check("sending", 1)
	if r.app.srv.taskService.DeliverOnce(ctx, 1) != 1 || calls.Load() != 2 {
		t.Fatal("expired delivery not reclaimed")
	}
	if next := <-seen; next != event {
		t.Fatal("delivery recovery must preserve the same event id")
	}
	check("acknowledged", 2)
}

func TestM02AdmissionAfterWait(t *testing.T) {
	for _, boundary := range []string{"valid", "lease", "bind"} {
		t.Run(boundary, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 10)
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			var writes atomic.Int32
			const hook = "test:before_media_admission_update"
			if err := r.db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
				changes, ok := tx.Statement.Dest.(map[string]any)
				if !ok || tx.Statement.Table != "task_runs" || changes["admitted"] != true || writes.Add(1) != 1 {
					return
				}
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					tx.AddError(ctx.Err())
				}
			}); err != nil {
				t.Fatal(err)
			}
			done := make(chan int, 1)
			go func() { w, _ := createMedia(r, "one-owner", mediaBody); done <- w.Code }()
			select {
			case <-entered:
			case code := <-done:
				t.Fatalf("admission not reached, status %d", code)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			var id string
			if err := r.peer.Raw("SELECT task_id FROM task_runs WHERE phase='reserved' AND NOT admitted").Row().Scan(&id); err != nil {
				t.Fatal(err)
			}
			blockMediaCommit(t, ctx, r.peer, "run", id, boundary, unblock, done)
			select {
			case code := <-done:
				if boundary == "valid" {
					if code != http.StatusAccepted || ark.submits.Load() != 1 {
						t.Fatalf("admission status=%d submits=%d", code, ark.submits.Load())
					}
					return
				}
				if code < 400 || ark.submits.Load() != 0 {
					t.Fatalf("late admission allowed a submission: %d, calls=%d", code, ark.submits.Load())
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			var admitted bool
			var windows, tasks, holds int
			if err := r.peer.Raw(`SELECT EXISTS (SELECT FROM task_runs WHERE task_id=? AND admitted),
  (SELECT coalesce(sum(used),0) FROM task_create_windows),
  (SELECT count(*) FROM tasks),(SELECT count(*) FROM ledger_holds)`, id).Row().Scan(&admitted, &windows, &tasks, &holds); err != nil {
				t.Fatal(err)
			}
			if admitted || windows != 0 || tasks != 0 || holds != 0 {
				t.Fatalf("late admission recorded admitted=%t windows=%d tasks=%d holds=%d", admitted, windows, tasks, holds)
			}
		})
	}
}

// Both updates and the optional customer event must commit together.
// Reject one write at a time, including a trigger that suppresses a row
// without returning a database error.
func TestM03ProgressWrite(t *testing.T) {
	for _, mode := range []string{"plain", "callback", "task", "run", "delivery"} {
		t.Run(mode, func(t *testing.T) {
			var reads atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodPost {
					io.WriteString(w, `{"id":"progress"}`)
					return
				}
				reads.Add(1)
				io.WriteString(w, `{"id":"progress","status":"running"}`)
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 10)
			id := submitVideoTask(t, r.app, r.key)
			if mode == "callback" || mode == "delivery" {
				// Opaque marker only. This test never starts a delivery worker.
				mediaSQL(t, r.db, "UPDATE task_runs SET callback_enc='fixture' WHERE task_id=?", id)
			}
			mediaSQL(t, r.db, "UPDATE tasks SET updated_at='2001-01-01' WHERE task_id=?", id)
			mediaSQL(t, r.db, `CREATE FUNCTION refuse_progress() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					IF TG_TABLE_NAME='task_deliveries' THEN RAISE EXCEPTION 'delivery rejected'; END IF;
					RETURN NULL;
				END $$`)
			switch mode {
			case "task":
				mediaSQL(t, r.db, `CREATE TRIGGER reject_progress BEFORE UPDATE OF poll_attempts ON tasks
					FOR EACH ROW EXECUTE FUNCTION refuse_progress()`)
			case "run":
				mediaSQL(t, r.db, `CREATE TRIGGER reject_progress BEFORE UPDATE OF poll_count ON task_runs
					FOR EACH ROW EXECUTE FUNCTION refuse_progress()`)
			case "delivery":
				mediaSQL(t, r.db, `CREATE TRIGGER reject_progress BEFORE INSERT ON task_deliveries
					FOR EACH ROW EXECUTE FUNCTION refuse_progress()`)
			}
			type snapshot struct {
				Status                    string
				Attempts, Events, Pending int
				Started                   *time.Time
				Updated                   time.Time
			}
			observe := func() snapshot {
				t.Helper()
				var got snapshot
				err := r.db.Raw(`SELECT status,poll_attempts AS attempts,started_at AS started,updated_at AS updated,
					(SELECT count(*) FROM task_events WHERE task_id=t.task_id AND kind='progress') AS events,
					(SELECT count(*) FROM task_deliveries WHERE task_id=t.task_id AND status='pending'
					     AND target_type='customer') AS pending FROM tasks t WHERE task_id=?`, id).Take(&got).Error
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			before, initial := readRun(t, r.db, id), observe()
			var started time.Time
			for i := 1; i <= 2; i++ {
				mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
				if n := r.other.srv.taskService.PollOnce(t.Context()); n != 1 || int(reads.Load()) != i {
					t.Fatalf("round=%d claimed=%d reads=%d", i, n, reads.Load())
				}
				after, row := readRun(t, r.db, id), observe()
				if mode != "plain" && mode != "callback" {
					if row.Status != initial.Status || row.Attempts != initial.Attempts || row.Started != nil ||
						!row.Updated.Equal(initial.Updated) || row.Events != 0 || row.Pending != 0 ||
						after.PollCount != before.PollCount || after.Revision != before.Revision ||
						after.Phase != before.Phase || after.LeaseOwner == "" {
						t.Fatal("partial progress after rejected write")
					}
					return
				}
				want := 0
				if mode == "callback" {
					want = 1
				}
				if row.Status != task.StatusRunning || row.Started == nil || !row.Updated.After(initial.Updated) ||
					row.Attempts != i || row.Events != want || row.Pending != want || after.Phase != "running" ||
					after.PollCount != i || after.Revision != before.Revision+uint64(i) || after.LeaseOwner != "" {
					t.Fatalf("round=%d incomplete progress or repeated callback", i)
				}
				if i == 1 {
					started = *row.Started
				} else if !row.Started.Equal(started) {
					t.Fatal("second progress changed the first start time")
				}
			}
		})
	}
}
