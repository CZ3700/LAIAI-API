package task

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Every Task and taskRun database field must be projected, including future fields.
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

	if err := db.Exec(`CREATE TABLE tasks (
		id INTEGER PRIMARY KEY, workflow_version INTEGER DEFAULT 2, task_id TEXT UNIQUE, org_id INTEGER,
		user_id INTEGER, api_key_id INTEGER, model TEXT, upstream_model TEXT, modality TEXT, action TEXT,
		channel_id INTEGER, provider TEXT, status TEXT, progress INTEGER, fail_reason TEXT,
		upstream_task_id TEXT, result_url TEXT, result_ref TEXT, hold_id INTEGER, credential_id INTEGER,
		est_tokens INTEGER, actual_tokens INTEGER, cost_usd TEXT, upstream_cost_ratio TEXT,
		price_out_usd_per_1m TEXT, price_per_call_usd TEXT, hold_amount_usd TEXT, group_ratio TEXT,
		submitted_at DATETIME, started_at DATETIME, finished_at DATETIME, updated_at DATETIME,
		forward_rule_eid TEXT, billing_rule_pid TEXT, features_json TEXT, request_meta_json TEXT,
		time_multiplier TEXT, billing_detail TEXT, poll_attempts INTEGER, group_name TEXT, channel_config_id INTEGER
	)`).Error; err != nil {
		t.Fatal(err)
	}
	user := uint64(105)
	input := []Task{
		{ID: 101, TaskID: "one", OrgID: 102, UserID: &user, APIKeyID: 103, Model: "local", UpstreamModel: "mapped",
			Modality: "video", Action: "generate", ChannelID: 104, Provider: "cloud", Status: StatusRunning,
			Progress: 31, FailReason: "earlier", UpstreamTaskID: "remote", ResultURL: "result", ResultRef: "internal",
			HoldID: 106, CredentialID: 107, EstTokens: 108, ActualTokens: 109, CostUSD: decimal.New(12345678, -8),
			UpstreamCostRatio: decimal.New(113, -2), PriceOutUSDPer1M: decimal.New(119, -1), PricePerCallUSD: decimal.New(127, -4),
			HoldAmountUSD: decimal.New(131, -5), GroupRatio: decimal.New(97, -2), SubmittedAt: start, StartedAt: &until,
			FinishedAt: &retained, UpdatedAt: start.Add(3 * time.Hour), ForwardRuleEID: "rule", BillingRulePID: "price",
			FeaturesJSON: `{"type":"test"}`, RequestMetaJSON: `{"path":"source"}`, TimeMultiplier: decimal.New(53, -1),
			BillingDetail: "detail", PollAttempts: 7, GroupName: "group", ChannelConfigID: 110},
		{ID: 201, TaskID: "two", Status: StatusQueued, SubmittedAt: start, UpdatedAt: until},
	}
	if err := db.Create(&input).Error; err != nil {
		t.Fatal(err)
	}
	var parents []Task
	tasks := db.Order("task_id").Find(&parents)
	if tasks.Error != nil || len(parents) != len(in) {
		t.Fatalf("task reference read: %v", tasks.Error)
	}
	taskSchema := slices.Clone(tasks.Statement.Schema.DBNames)
	slices.Sort(taskSchema)

	const columns = claimedRunColumns + ", " + claimedTaskColumns
	const from = " FROM task_runs r JOIN tasks picked ON picked.task_id=r.task_id ORDER BY r.task_id"
	t.Run("all_fields", func(t *testing.T) {
		rows, err := db.Raw("SELECT " + columns + from).Rows()
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		if len(cols) != len(schema)+len(taskSchema) {
			t.Fatalf("projected %d columns, want %d + %d", len(cols), len(schema), len(taskSchema))
		}
		cols = slices.Clone(cols)
		runCols, taskCols := cols[:len(schema)], cols[len(schema):]
		slices.Sort(runCols)
		slices.Sort(taskCols)
		if !slices.Equal(schema, runCols) || !slices.Equal(taskSchema, taskCols) {
			t.Fatalf("model and projection differ: runs=%v tasks=%v", runCols, taskCols)
		}
		got, err := readClaimedTasks(rows, len(in))
		if err != nil || len(got) != len(want) {
			t.Fatalf("claims=%d err=%v", len(got), err)
		}
		for i := range got {
			if got[i].TaskID != want[i].TaskID || !reflect.DeepEqual(got[i].run, &want[i]) {
				t.Fatalf("claimed run %d differs from reference", i)
			}
			parents[i].attachRun(&want[i])
			parents[i].owned = true
			if got[i].NextPollMS < 1000 {
				t.Fatalf("missing poll hints in task %d", i)
			}
			// This derived delay is relative to the time of attachment.
			parents[i].NextPollMS = got[i].NextPollMS
			if !reflect.DeepEqual(got[i], parents[i]) {
				t.Fatalf("claimed task %d differs from reference", i)
			}
		}
	})

	// No row may escape if the second row fails to decode or has the wrong parent.
	for _, tc := range []struct{ name, column, invalid string }{
		{"rejected_row", "r.revision", "-1"},
		{"rejected_parent", "picked.id", "-1"},
		{"wrong_task", "picked.task_id", "'one'"},
		{"wrong_version", "picked.workflow_version", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expr := "CASE WHEN r.task_id='two' THEN " + tc.invalid + " ELSE " + tc.column + " END"
			projection := strings.Replace(columns, tc.column, expr, 1)
			rows, err := db.Raw("SELECT " + projection + from).Rows()
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			if batch, err := readClaimedTasks(rows, len(in)); err == nil || batch != nil {
				t.Fatalf("incomplete batch exposed, tasks=%d error=%t", len(batch), err != nil)
			}
		})
	}
}
