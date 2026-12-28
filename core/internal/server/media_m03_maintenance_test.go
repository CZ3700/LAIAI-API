package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

// Observe the real sweep and lease page on a separate connection. The
// optional lookahead is a scheduling hint only. Failures must leave both
// recovery and active jobs serviceable on this same scan.
func TestM03PollMaintenance(t *testing.T) {
	var sent, sweeps, pages atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			io.WriteString(w, `{"id":"maintenance"}`)
			return
		}
		sent.Add(1)
		io.WriteString(w, `{"id":"maintenance","status":"running"}`)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 10)
	id := submitVideoTask(t, r.app, r.key)
	worker := r.other.srv.taskService
	const name = "test:maintenance_scan"
	if err := r.peer.Callback().Row().After("gorm:row").Register(name, func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		if strings.Contains(q, "media_timeout_candidates") {
			sweeps.Add(1)
		}
		if strings.Contains(q, "row_number() OVER (PARTITION BY r.org_id") {
			pages.Add(1)
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer r.peer.Callback().Row().Remove(name)
	check := func(t *testing.T, full bool, n int) {
		t.Helper()
		sweeps.Store(0)
		pages.Store(0)
		before := sent.Load()
		got := worker.PollOnce(t.Context())
		if got != n || sent.Load()-before != int32(n) || pages.Load() != 1 || (sweeps.Load() == 1) != full || sweeps.Load() > 1 {
			t.Fatalf("full=%t want=%d got=%d sent=%d pages=%d sweeps=%d", full, n, got, sent.Load()-before, pages.Load(), sweeps.Load())
		}
	}
	deferDue := func() {
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()+interval '1 hour' WHERE task_id=?", id)
	}
	makeDue := func(t *testing.T) {
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
	}
	deferDue()
	t.Run("quiet", func(t *testing.T) { check(t, false, 0) })
	t.Run("ordinary-poll", func(t *testing.T) { makeDue(t); check(t, false, 1) })
	deferDue()
	for _, phase := range []string{"dispatching", "confirming", "cancel_pending", "reserved", "materializing", "bound", "running"} {
		t.Run(phase, func(t *testing.T) {
			mediaSQL(t, r.db, "UPDATE task_runs SET phase=?, lease_until=clock_timestamp()+interval '1 minute' WHERE task_id=?", phase, id)
			check(t, phase != "bound" && phase != "running" && phase != "materializing", 0)
		})
	}
	mediaSQL(t, r.db, "UPDATE task_runs SET phase='running',lease_until=NULL WHERE task_id=?", id)
	t.Run("historical", func(t *testing.T) {
		mediaSQL(t, r.db, "INSERT INTO tasks(task_id,org_id,model,status,workflow_version) VALUES('legacy-scan',?,'old-model','queued',1)", r.org)
		check(t, true, 0)
		mediaSQL(t, r.db, "UPDATE tasks SET status='failed' WHERE task_id='legacy-scan'")
		check(t, false, 0)
	})
	t.Run("windows", func(t *testing.T) {
		mediaSQL(t, r.db, "INSERT INTO task_create_windows(bucket,minute,used) VALUES ('retired',1,1),('current',floor(extract(epoch FROM clock_timestamp())/60),1)")
		check(t, true, 0)
		var rows []string
		if err := r.db.Table("task_create_windows").Where("bucket IN ('current','retired')").Pluck("bucket", &rows).Error; err != nil || len(rows) != 1 || rows[0] != "current" {
			t.Fatalf("windows=%v err=%v", rows, err)
		}
		check(t, false, 0)
	})
	t.Run("unavailable-lookahead", func(t *testing.T) {
		mediaSQL(t, r.db, "ALTER TABLE task_create_windows RENAME TO hidden_create_windows")
		defer mediaSQL(t, r.db, "ALTER TABLE hidden_create_windows RENAME TO task_create_windows")
		makeDue(t)
		check(t, true, 1)
	})
	deferDue()
	t.Run("elapsed-bind-deadline", func(t *testing.T) {
		mediaSQL(t, r.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '1 minute' WHERE task_id=?", id)
		check(t, true, 0)
		if got := readRun(t, r.db, id); got.Phase != "running" {
			t.Fatalf("bound job expired: %+v", got)
		}
	})
	t.Run("overdue", func(t *testing.T) {
		mediaSQL(t, r.db, "UPDATE task_runs SET deadline=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
		check(t, true, 0)
		assertTerminal(t, r, id, task.StatusFailed)
	})
	t.Run("retained-terminal", func(t *testing.T) {
		mediaSQL(t, r.db, "UPDATE task_runs SET idempotency_key='test-cleanup', retain_until=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
		check(t, true, 0)
		var held bool
		if err := r.db.Raw("SELECT idempotency_key IS NOT NULL FROM task_runs WHERE task_id=? AND reason_code='remote_unknown'", id).Scan(&held).Error; err != nil || !held {
			t.Fatal("unknown remote outcome lost protection", err)
		}
		// Model a second terminal state in this isolated fixture. Only an
		// unambiguous outcome is eligible for release.
		mediaSQL(t, r.db, "UPDATE task_runs SET reason_code='cancelled' WHERE task_id=?", id)
		check(t, true, 0)
		var released bool
		if err := r.db.Raw("SELECT idempotency_key IS NULL FROM task_runs WHERE task_id=?", id).Scan(&released).Error; err != nil || !released {
			t.Fatal("key cleanup missed", err)
		}
		check(t, false, 0)
	})
}
