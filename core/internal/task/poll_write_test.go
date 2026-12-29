package task

import (
	"database/sql"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func pollWriteDB(t testing.TB) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: &sql.DB{}}), &gorm.Config{
		DisableAutomaticPing: true, SkipDefaultTransaction: true, DryRun: true, Logger: logger.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// Keep the exact pre-change SQL here. A change in how the dialect numbers
// arguments, or a misplaced expiry check, must fail the comparison.
func originalPollOwner(db *gorm.DB, r *taskRun) *gorm.DB {
	return db.Model(&taskRun{}).Where(`task_id=(
    WITH held AS MATERIALIZED (
      SELECT task_id,lease_until,deadline FROM task_runs
      WHERE task_id=? AND lease_owner=? AND lease_epoch=? AND revision=? AND phase<>'terminal'
      FOR UPDATE
    ) SELECT task_id FROM held
      WHERE lease_until>clock_timestamp() AND deadline>clock_timestamp()
    )`, r.TaskID, r.LeaseOwner, r.LeaseEpoch, r.Revision)
}

func pollWriteValues() map[string]any {
	return map[string]any{
		"phase": phaseRunning, "reason_code": "", "poll_count": 73, "revision": uint64(190),
		"next_due":    gorm.Expr("LEAST(deadline,clock_timestamp()+? * interval '1 ms')", int64(1321)),
		"lease_owner": "", "lease_until": nil,
	}
}

func TestPollRunStatement(t *testing.T) {
	cases := []string{"running", "renewal", "delay", "unknown", "unknown-limit", "recovered", "extra", "renamed"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			db := pollWriteDB(t)
			r := &taskRun{TaskID: "job'?%\u03b1", LeaseOwner: "owner-$1", LeaseEpoch: 61, Revision: 189}
			var calls int
			var observed map[string]any
			if err := db.Callback().Update().Before("gorm:update").Register("test:poll-progress", func(tx *gorm.DB) {
				if tx.Statement.Table == "task_runs" {
					calls++
					observed, _ = tx.Statement.Dest.(map[string]any)
				}
			}); err != nil {
				t.Fatal(err)
			}
			build := func(reference bool) *gorm.DB {
				values := pollWriteValues()
				switch name {
				case "renewal":
					var q *gorm.DB
					if reference {
						q = originalPollOwner(db, r)
					} else {
						q = ownedRun(db, r)
					}
					return q.Update("lease_until", gorm.Expr("clock_timestamp()+? * interval '1 ms'", int64(65100)))
				case "delay":
					values["phase"] = phaseCancelPending
					values["reason_code"] = "delayed\u03b2?$1"
				case "unknown", "unknown-limit":
					values["unknown_status_hash"] = "state"
					values["unknown_status_count"] = 2
					values["reason_code"] = "unknown_status"
					if name == "unknown-limit" {
						values["next_due"] = time.Unix(1944000, 42).UTC()
					}
				case "recovered":
					values["unknown_status_count"] = 0
				case "extra", "renamed":
					values["attempt"] = 123
					if name == "renamed" {
						delete(values, "poll_count")
					}
				}
				if reference {
					return originalPollOwner(db, r).Updates(values)
				}
				return writePollProgress(db, r, values)
			}
			want := build(true)
			expected := observed
			got := build(false)
			if got.Error != nil || want.Error != nil {
				t.Fatalf("statement errors %v/%v", got.Error, want.Error)
			}
			if calls != 2 || observed == nil || !reflect.DeepEqual(expected, observed) {
				t.Fatal("GORM update callback did not see the same changes")
			}
			query := got.Statement.SQL.String()
			if !strings.Contains(query, "FOR UPDATE") || !strings.Contains(query, "deadline>clock_timestamp()") || strings.Contains(query, r.TaskID) || strings.Contains(query, r.LeaseOwner) {
				t.Fatal("missing lock, missing cutoff or interpolated identity")
			}
			if query != want.Statement.SQL.String() {
				t.Fatal("statement differs from the original")
			}
			if !reflect.DeepEqual(got.Statement.Vars, want.Statement.Vars) {
				t.Fatal("bound value or type differs from the original")
			}
			if r.LeaseEpoch != 61 || r.Revision != 189 {
				t.Fatal("input lease changed")
			}
		})
	}
}

func BenchmarkPollRunStatement(b *testing.B) {
	db := pollWriteDB(b)
	r := &taskRun{TaskID: "job", LeaseOwner: "owner", LeaseEpoch: 61, Revision: 189}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		result := writePollProgress(db, r, pollWriteValues())
		if result.Error != nil || result.Statement.SQL.Len() == 0 {
			b.Fatal("no statement")
		}
	}
}
