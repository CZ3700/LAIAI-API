//go:build integration

package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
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
	if worker.HasDuePoll(t.Context()) {
		t.Fatal("no tasks yet")
	}
	id := submitVideoTask(t, rig.app, rig.key)
	for _, tc := range []struct {
		name        string
		phase       string
		wait, lease int
		expired     bool
		want        bool
	}{
		{name: "future", phase: "bound", wait: 60},
		{name: "bound", phase: "bound", want: true},
		{name: "leased", phase: "bound", lease: 60},
		{name: "stale lease", phase: "running", lease: -1, want: true},
		{name: "expired", phase: "running", expired: true},
		{name: "terminal", phase: "terminal"},
		{name: "running", phase: "running", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mediaSQL(t, rig.db, `UPDATE task_runs SET
				phase=?, next_due=now()+make_interval(secs=>?), bind_deadline=now()-interval '1 second',
				lease_until=now()+make_interval(secs=>NULLIF(?::int,0)),
				deadline=CASE WHEN ? THEN now() ELSE now()+interval '1 hour' END
				WHERE task_id=?`, tc.phase, tc.wait, tc.lease, tc.expired, id)
			before := readRun(t, rig.db, id)
			if got := worker.HasDuePoll(t.Context()); got != tc.want {
				t.Errorf("hint=%v, want %v", got, tc.want)
			}
			if before != readRun(t, rig.db, id) || polls.Load() != 0 {
				t.Fatal("hint must not claim or poll")
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if worker.HasDuePoll(ctx) {
		t.Error("canceled probe")
	}
	mediaSQL(t, rig.db, `UPDATE task_runs SET phase='bound', lease_until=NULL, deadline=now()+interval '2 hours',
        next_due=now()+interval '1 hour' WHERE task_id=?`, id)
	if n := worker.PollOnce(t.Context()); n != 0 || polls.Load() != 0 {
		t.Fatal("a stale hint bypassed the due check")
	}
	mediaSQL(t, rig.db, "UPDATE task_runs SET next_due=now() WHERE task_id=?", id)
	worker.BeginDrain()
	if worker.HasDuePoll(t.Context()) {
		t.Error("draining worker must ignore pending work")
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
