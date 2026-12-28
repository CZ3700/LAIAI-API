package task

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Every taskRun database field must be projected, including future fields.
// Distinct values catch swaps between otherwise compatible scan targets.
func TestM03ClaimProjection(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	// In-memory test fixture only. The PostgreSQL schema is managed by migrations.
	if err := db.Exec(`CREATE TABLE task_runs (
		task_id TEXT PRIMARY KEY, initial_request_id TEXT, org_id INTEGER, api_key_id INTEGER,
		model TEXT, action TEXT, parent_id TEXT, origin_provider TEXT, cascade_bucket TEXT,
		request_hash TEXT, idempotency_key TEXT, retain_until DATETIME, phase TEXT, reason_code TEXT,
		stage INTEGER, attempt INTEGER, revision INTEGER, bind_deadline DATETIME, deadline DATETIME,
		next_due DATETIME, lease_owner TEXT, lease_epoch INTEGER, lease_until DATETIME,
		poll_count INTEGER, unknown_status_hash TEXT, unknown_status_count INTEGER,
		admitted BOOLEAN, asset_reuse_disabled BOOLEAN, callback_enc TEXT, route_enc TEXT
	)`).Error; err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, time.May, 4, 11, 23, 15, 1000, time.UTC)
	until, retained := start.Add(7*time.Minute), start.Add(2*time.Hour)
	key := "test-claim-key"
	in := []taskRun{
		{TaskID: "one", InitialRequestID: "request", OrgID: 11, APIKeyID: 12, Model: "model", Action: "poll",
			ParentID: "initial", OriginProvider: "cloud", CascadeBucket: "batch", RequestHash: "hash", IdempotencyKey: &key,
			RetainUntil: &retained, Phase: phaseRunning, ReasonCode: "retry", Stage: 2, Attempt: 3, Revision: 4,
			BindDeadline: start, Deadline: start.Add(time.Hour), NextDue: start.Add(time.Minute),
			LeaseOwner: "first", LeaseEpoch: 5, LeaseUntil: &until, PollCount: 6, UnknownStatusHash: "previous",
			UnknownStatusCount: 7, Admitted: true, CallbackEnc: "fixture-callback", RouteEnc: "fixture-route"},
		{TaskID: "two", Phase: phaseBound, AssetReuseDisabled: true, BindDeadline: start, Deadline: retained, NextDue: until},
	}
	if err := db.Create(&in).Error; err != nil {
		t.Fatal(err)
	}
	var want []taskRun
	reference := db.Order("task_id").Find(&want)
	if reference.Error != nil || len(want) != len(in) {
		t.Fatalf("reference read: %v", reference.Error)
	}
	// Compare against the model, independent of the fixture and SELECT list.
	schema := slices.Clone(reference.Statement.Schema.DBNames)
	slices.Sort(schema)

	t.Run("all_fields", func(t *testing.T) {
		rows, err := db.Raw("SELECT " + claimedRunColumns + " FROM task_runs r ORDER BY task_id").Rows()
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		cols = slices.Clone(cols)
		slices.Sort(cols)
		if !slices.Equal(schema, cols) {
			t.Fatalf("projection %v differs from model %v", cols, schema)
		}
		ids, claims, err := readClaimedRuns(rows, len(in))
		if err != nil || len(ids) != len(want) || len(claims) != len(want) {
			t.Fatalf("ids=%d claims=%d err=%v", len(ids), len(claims), err)
		}
		for i, id := range ids {
			if id != want[i].TaskID || !reflect.DeepEqual(claims[id], &want[i]) {
				t.Fatalf("claimed row %d differs from reference", i)
			}
		}
	})
	t.Run("rejected_row", func(t *testing.T) {
		// The second row cannot decode. The earlier row must not escape.
		projection := strings.Replace(claimedRunColumns, "r.revision", "CASE WHEN r.task_id='two' THEN -1 ELSE r.revision END", 1)
		rows, err := db.Raw("SELECT " + projection + " FROM task_runs r ORDER BY task_id").Rows()
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		ids, claims, err := readClaimedRuns(rows, len(in))
		if err == nil || ids != nil || claims != nil {
			t.Fatalf("incomplete batch exposed, ids=%d claims=%d error=%t", len(ids), len(claims), err != nil)
		}
	})
}
