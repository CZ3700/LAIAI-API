//go:build integration

package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

func TestPollDueHint(t *testing.T) {
	var polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			io.WriteString(w, `{"id":"hint"}`)
			return
		}
		polls.Add(1)
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	rig := newMediaRig(t, up.URL, 60)
	worker := rig.other.srv.taskService
	if worker.PollBoundDue(t.Context()) != 0 {
		t.Fatal("no tasks yet")
	}
	id := submitVideoTask(t, rig.app, rig.key)
	for _, tc := range []struct {
		name             string
		phase            string
		wait, lease      int
		expired, unbound bool
		want             bool
	}{
		{name: "future", phase: "bound", wait: 60},
		{name: "bound", phase: "bound", want: true},
		{name: "leased", phase: "bound", lease: 60},
		{name: "stale lease", phase: "running", lease: -1, want: true},
		{name: "expired", phase: "running", expired: true},
		{name: "awaiting cancellation", phase: "cancel_pending", unbound: true},
		{name: "bound cancellation", phase: "cancel_pending"},
		{name: "without reference", phase: "bound", unbound: true},
		{name: "terminal", phase: "terminal"},
		{name: "running", phase: "running", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mediaSQL(t, rig.db, `UPDATE task_runs SET
				phase=?, next_due=now()+make_interval(secs=>?), bind_deadline=now()-interval '1 second',
				lease_until=now()+make_interval(secs=>NULLIF(?::int,0)),
				deadline=CASE WHEN ? THEN now() ELSE now()+interval '1 hour' END
				WHERE task_id=?`, tc.phase, tc.wait, tc.lease, tc.expired, id)
			if tc.unbound {
				mediaSQL(t, rig.db, "UPDATE tasks SET upstream_task_id='' WHERE task_id=?", id)
				defer mediaSQL(t, rig.db, "UPDATE tasks SET upstream_task_id='hint' WHERE task_id=?", id)
			}
			before, calls := readRun(t, rig.db, id), polls.Load()
			got := worker.PollBoundDue(t.Context())
			after := readRun(t, rig.db, id)
			if tc.want {
				if got != 1 || polls.Load() != calls+1 || after.PollCount != before.PollCount+1 {
					t.Fatalf("bound poll: claimed=%d requests=%d progress=%d", got, polls.Load()-calls, after.PollCount-before.PollCount)
				}
			} else if got != 0 || before != after || polls.Load() != calls {
				t.Fatal("early pass must leave ineligible work alone")
			}
		})
	}
	mediaSQL(t, rig.db, "UPDATE task_runs SET phase='bound', lease_until=NULL, next_due=now(), deadline=now()+interval '2 hours' WHERE task_id=?", id)
	t.Run("phase changes before claim", func(t *testing.T) {
		const name = "test:cancel_before_bound_claim"
		var pages, sweeps atomic.Int32
		if err := rig.peer.Callback().Row().After("gorm:row").Register(name, func(tx *gorm.DB) {
			q := tx.Statement.SQL.String()
			if strings.Contains(q, "media_timeout_candidates") {
				sweeps.Add(1)
			}
			if strings.Contains(q, "row_number() OVER (PARTITION BY r.org_id") && pages.Add(1) == 1 {
				mediaSQL(t, rig.db, "UPDATE task_runs SET phase='cancel_pending' WHERE task_id=?", id)
			}
		}); err != nil {
			t.Fatal(err)
		}
		defer rig.peer.Callback().Row().Remove(name)
		before, calls := readRun(t, rig.db, id), polls.Load()
		before.Phase = "cancel_pending"
		if n := worker.PollBoundDue(t.Context()); n != 0 || pages.Load() != 1 || sweeps.Load() != 0 || before != readRun(t, rig.db, id) || polls.Load() != calls {
			t.Fatalf("phase change: claimed=%d pages=%d sweeps=%d requests=%d", n, pages.Load(), sweeps.Load(), polls.Load()-calls)
		}
	})
	mediaSQL(t, rig.db, "UPDATE task_runs SET phase='bound', next_due=now() WHERE task_id=?", id)
	before, calls := readRun(t, rig.db, id), polls.Load()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if worker.PollBoundDue(ctx) != 0 || before != readRun(t, rig.db, id) || polls.Load() != calls {
		t.Error("canceled probe")
	}
	worker.BeginDrain()
	if worker.PollBoundDue(t.Context()) != 0 || before != readRun(t, rig.db, id) || polls.Load() != calls {
		t.Error("draining worker must ignore pending work")
	}
}

// A peer can release a lease and schedule its next retry after the database
// clock moved back. Model a pre-step cutoff without changing any host clock.
func TestPollPeerBackoff(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			io.WriteString(w, `{"id":"peer"}`)
			return
		}
		calls.Add(1)
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	rig := newMediaRig(t, up.URL, 60)
	id := submitVideoTask(t, rig.app, rig.key)
	for _, tc := range []struct {
		name         string
		delayAtPage  int
		delayAtClaim int
	}{
		{name: "page", delayAtPage: 30},
		{name: "claim", delayAtClaim: 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mediaSQL(t, rig.db, "UPDATE task_runs SET next_due=now() WHERE task_id=?", id)
			before, requests := readRun(t, rig.db, id), calls.Load()
			var probes, pages atomic.Int32
			const hook = "test:stale_poll_cutoff"
			const pageSQL = "row_number() OVER (PARTITION BY r.org_id"
			setDue := func(delay int) {
				mediaSQL(t, rig.db, "UPDATE task_runs SET next_due=now()+make_interval(secs=>?) WHERE task_id=?", delay, id)
			}
			rows := rig.peer.Callback().Row()
			if err := rows.Before("gorm:row").Register(hook, func(tx *gorm.DB) {
				q := tx.Statement.SQL.String()
				const probe = "SELECT statement_timestamp() WHERE EXISTS"
				if strings.HasPrefix(q, probe) {
					probes.Add(1)
					tx.Statement.SQL.Reset()
					const stale = "SELECT statement_timestamp()+interval '1 minute' WHERE EXISTS"
					tx.Statement.SQL.WriteString(strings.Replace(q, probe, stale, 1))
				}
				if tc.delayAtPage > 0 && strings.Contains(q, pageSQL) {
					setDue(tc.delayAtPage)
				}
			}); err != nil {
				t.Fatal(err)
			}
			defer rows.Remove(hook)
			if err := rows.After("gorm:row").Register(hook+":release", func(tx *gorm.DB) {
				if strings.Contains(tx.Statement.SQL.String(), pageSQL) {
					pages.Add(1)
					// Isolate the two checks. In the page case the task is due
					// again by claim time, but must not have entered this page.
					setDue(tc.delayAtClaim)
				}
			}); err != nil {
				t.Fatal(err)
			}
			defer rows.Remove(hook + ":release")
			n := rig.other.srv.taskService.PollBoundDue(t.Context())
			exercised := probes.Load() == 1 && pages.Load() == 1
			unchanged := before == readRun(t, rig.db, id) && requests == calls.Load()
			if !exercised || n != 0 || !unchanged {
				t.Fatalf("stale cutoff: probes=%d pages=%d claimed=%d calls=%d",
					probes.Load(), pages.Load(), n, calls.Load()-requests)
			}
		})
	}
}

// A clock step can put a freshly scheduled next_due before the scan's
// original cutoff. Reproduce that result without changing any system clock.
func TestPollScanClockStep(t *testing.T) {
	const jobs = 520 // More than two full pages, including the slow tail.
	for _, tc := range []struct {
		name  string
		early bool
	}{
		{name: "regular"},
		{name: "early", early: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					io.WriteString(w, `{"id":"seed"}`)
					return
				}
				calls.Add(1)
				io.WriteString(w, `{"status":"running"}`)
			}))
			t.Cleanup(up.Close)
			rig := newMediaRig(t, up.URL, 60)
			seedBoundPolls(t, rig, jobs)
			worker := rig.other.srv.taskService
			poll := worker.PollOnce
			if tc.early {
				poll = worker.PollBoundDue
			}
			mediaSQL(t, rig.db, `CREATE FUNCTION simulate_clock_step() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					IF NEW.poll_count=1 THEN NEW.next_due:=now()-interval '1 minute';
					ELSE NEW.next_due:=now()+interval '1 hour'; END IF;
					RETURN NEW;
				END $$`)
			mediaSQL(t, rig.db, `CREATE TRIGGER clock_step BEFORE UPDATE OF poll_count ON task_runs
				FOR EACH ROW EXECUTE FUNCTION simulate_clock_step()`)
			mediaSQL(t, rig.db, "UPDATE task_runs SET next_due=clock_timestamp()")
			for pass := 1; pass <= 2; pass++ {
				n := poll(t.Context())
				var progressed int64
				err := rig.db.Table("task_runs").Where("poll_count=? AND lease_owner='' AND lease_until IS NULL", pass).Count(&progressed).Error
				if err != nil || n != jobs || progressed != jobs || calls.Load() != int32(pass*jobs) {
					t.Fatalf("pass=%d claimed=%d progressed=%d requests=%d error=%v", pass, n, progressed, calls.Load(), err)
				}
			}
		})
	}
}

// A row rejected after an upstream poll must not advance its parent,
// hold back its neighbours, replay an HTTP request or lose an outbox row.
func TestPollProgressIsolation(t *testing.T) {
	const jobs = 16
	var submitted, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprintf(w, `{"id":"progress-%d"}`, submitted.Add(1))
			return
		}
		polls.Add(1)
		w.Header().Set("Retry-After", "60")
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	rig := newMediaRig(t, up.URL, 60)
	ids := make([]string, jobs)
	for i := range ids {
		ids[i] = submitVideoTask(t, rig.app, rig.key)
	}
	mediaSQL(t, rig.db, `UPDATE task_runs SET callback_enc='fixture' WHERE task_id=?`, ids[1])
	mediaSQL(t, rig.db, `UPDATE tasks SET updated_at='2001-01-01'`)
	mediaSQL(t, rig.db, `CREATE FUNCTION reject_progress_row() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.poll_count<>OLD.poll_count AND EXISTS (
				SELECT 1 FROM tasks WHERE task_id=NEW.task_id AND upstream_task_id='progress-1'
			) THEN RETURN NULL; END IF;
			RETURN NEW;
		END $$`)
	mediaSQL(t, rig.db, `CREATE TRIGGER reject_one BEFORE UPDATE OF poll_count ON task_runs
		FOR EACH ROW EXECUTE FUNCTION reject_progress_row()`)
	worker := rig.other.srv.taskService
	worker.PollConcurrency = jobs
	mediaSQL(t, rig.db, `UPDATE task_runs SET next_due=clock_timestamp()`)
	if claims := worker.PollOnce(t.Context()); claims != jobs || polls.Load() != jobs {
		t.Fatalf("claims=%d, polls=%d", claims, polls.Load())
	}
	var got struct{ Untouched, Advanced, Events, Writes int }
	if err := rig.db.Raw(`SELECT
		count(*) FILTER (WHERE t.task_id=? AND t.poll_attempts=0 AND t.status='queued'
			AND t.started_at IS NULL AND t.updated_at='2001-01-01' AND r.poll_count=0 AND r.phase='bound') untouched,
		count(*) FILTER (WHERE t.task_id<>? AND t.poll_attempts=1 AND t.status='running'
			AND t.started_at IS NOT NULL AND t.updated_at>'2001-01-01' AND r.poll_count=1 AND r.phase='running'
			AND r.lease_owner='' AND r.lease_until IS NULL AND r.next_due >= t.started_at + interval '60 seconds'
			AND t.xmin=r.xmin) advanced,
		(SELECT count(*) FROM task_events WHERE kind='progress' AND task_id=?) events,
		count(DISTINCT t.xmin::text) writes
		FROM tasks t JOIN task_runs r USING(task_id)`, ids[0], ids[0], ids[1]).Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Untouched != 1 || got.Advanced != jobs-1 || got.Events != 1 || got.Writes != jobs {
		t.Fatalf("progress isolation: %+v", got)
	}
}

// Expiry applies to sessions only. A task pinned by an adapter must never
// be polled through a native channel, even if the pin predates this worker.
func TestPollReferenceOwnership(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	store := relay.NewExtensionStore(db)
	ctx := t.Context()
	if store.AcceptsBuiltinTask(ctx, 1, 2, "pinned") {
		t.Fatal("missing reference table must fail closed")
	}
	mediaSQL(t, db, `CREATE TABLE adapter_references (
		org_id bigint, api_key_id bigint, ref_kind text, ref_hash text, expires_at bigint,
		PRIMARY KEY (org_id,api_key_id,ref_kind,ref_hash))`)
	if !store.AcceptsBuiltinTask(ctx, 1, 2, "pinned") {
		t.Fatal("unclaimed task blocked")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	failedDB := db.WithContext(ctx)
	failedDB.AddError(context.Canceled)
	if store.AcceptsBuiltinTask(cancelled, 1, 2, "unknown") ||
		relay.NewExtensionStore(failedDB).AcceptsBuiltinTask(ctx, 1, 2, "unknown") {
		t.Fatal("indeterminate ownership must fail closed")
	}
	hash := func(id string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(id))) }
	mediaSQL(t, db, `INSERT INTO adapter_references VALUES (1,2,'task',?,1),(1,2,'session',?,1)`,
		hash("pinned"), hash("session"))
	for _, tc := range []struct {
		name     string
		org, key uint64
		id       string
		accept   bool
	}{
		{name: "pinned after first check", org: 1, key: 2, id: "pinned"},
		{name: "other organization", org: 2, key: 2, id: "pinned", accept: true},
		{name: "other key", org: 1, key: 3, id: "pinned", accept: true},
		{name: "other kind", org: 1, key: 2, id: "session", accept: true},
		{name: "other task", org: 1, key: 2, id: "unrelated", accept: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := store.AcceptsBuiltinTask(t.Context(), tc.org, tc.key, tc.id); got != tc.accept {
				t.Fatalf("accepted native routing=%v, want %v", got, tc.accept)
			}
		})
	}
}
