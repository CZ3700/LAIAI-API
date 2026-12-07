package task

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func openCascadeTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("unwrap sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	stmts := []string{
		`CREATE TABLE organizations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			slug TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL DEFAULT '',
			credit_shards INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE TABLE ledger_accounts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			org_id INTEGER NOT NULL,
			type TEXT NOT NULL,
			shard INTEGER NOT NULL DEFAULT 0,
			posted_balance NUMERIC NOT NULL DEFAULT 0,
			held_amount NUMERIC NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(org_id, type, shard)
		)`,
		`CREATE TABLE ledger_journal (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			idempotency_key TEXT NOT NULL UNIQUE,
			account_id INTEGER NOT NULL,
			kind TEXT NOT NULL,
			delta NUMERIC NOT NULL,
			balance_after NUMERIC NOT NULL,
			hold_id INTEGER,
			ref_type TEXT NOT NULL DEFAULT '',
			ref_id TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE ledger_holds (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			idempotency_key TEXT NOT NULL UNIQUE,
			account_id INTEGER NOT NULL,
			amount NUMERIC NOT NULL,
			captured_amount NUMERIC NOT NULL DEFAULT 0,
			status INTEGER NOT NULL DEFAULT 0,
			ref_type TEXT NOT NULL DEFAULT '',
			ref_id TEXT NOT NULL DEFAULT '',
			expires_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE api_keys (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			org_id INTEGER NOT NULL,
			user_id INTEGER,
			name TEXT NOT NULL DEFAULT '',
			prefix TEXT NOT NULL DEFAULT '',
			kid TEXT NOT NULL DEFAULT '',
			key_hash TEXT NOT NULL UNIQUE,
			scopes TEXT NOT NULL DEFAULT '',
			status INTEGER NOT NULL DEFAULT 1,
			expires_at DATETIME,
			quota_limit NUMERIC NOT NULL DEFAULT 0,
			used_amount NUMERIC NOT NULL DEFAULT 0,
			daily_quota_limit NUMERIC NOT NULL DEFAULT -1,
			daily_quota_used NUMERIC NOT NULL DEFAULT 0,
			weekly_quota_limit NUMERIC NOT NULL DEFAULT -1,
			weekly_quota_used NUMERIC NOT NULL DEFAULT 0,
			monthly_quota_limit NUMERIC NOT NULL DEFAULT -1,
			monthly_quota_used NUMERIC NOT NULL DEFAULT 0,
			last_reset_day TEXT NOT NULL DEFAULT '',
			last_reset_week TEXT NOT NULL DEFAULT '',
			last_reset_month TEXT NOT NULL DEFAULT '',
			model_limits TEXT NOT NULL DEFAULT '',
			allow_ips TEXT NOT NULL DEFAULT '',
			rps_limit INTEGER NOT NULL DEFAULT 0,
			rpm_limit INTEGER NOT NULL DEFAULT 0,
			tpm_limit INTEGER NOT NULL DEFAULT 0,
			route_policy TEXT NOT NULL DEFAULT '',
			group_name TEXT NOT NULL DEFAULT '',
			last_used_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id TEXT NOT NULL UNIQUE,
			org_id INTEGER NOT NULL,
			user_id INTEGER,
			api_key_id INTEGER NOT NULL DEFAULT 0,
			model TEXT NOT NULL,
			upstream_model TEXT NOT NULL DEFAULT '',
			modality TEXT NOT NULL DEFAULT 'video',
			action TEXT NOT NULL DEFAULT 'generate',
			channel_id INTEGER NOT NULL DEFAULT 0,
			provider TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'queued',
			progress INTEGER NOT NULL DEFAULT 0,
			fail_reason TEXT NOT NULL DEFAULT '',
			upstream_task_id TEXT NOT NULL DEFAULT '',
			result_url TEXT NOT NULL DEFAULT '',
			result_ref TEXT NOT NULL DEFAULT '',
			hold_id INTEGER NOT NULL DEFAULT 0,
			credential_id INTEGER NOT NULL DEFAULT 0,
			est_tokens INTEGER NOT NULL DEFAULT 0,
			actual_tokens INTEGER NOT NULL DEFAULT 0,
			cost_usd NUMERIC NOT NULL DEFAULT 0,
			upstream_cost_ratio NUMERIC NOT NULL DEFAULT 1,
			price_out_usd_per_1m NUMERIC NOT NULL DEFAULT 0,
			price_per_call_usd NUMERIC NOT NULL DEFAULT 0,
			hold_amount_usd NUMERIC NOT NULL DEFAULT 0,
			group_ratio NUMERIC NOT NULL DEFAULT 1,
			submitted_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			started_at DATETIME,
			finished_at DATETIME,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			forward_rule_eid TEXT NOT NULL DEFAULT '',
			billing_rule_pid TEXT NOT NULL DEFAULT '',
			features_json TEXT NOT NULL DEFAULT '{}',
			request_meta_json TEXT NOT NULL DEFAULT '{}',
			time_multiplier NUMERIC NOT NULL DEFAULT 1,
			billing_detail TEXT NOT NULL DEFAULT '',
			poll_attempts INTEGER NOT NULL DEFAULT 0,
			group_name TEXT NOT NULL DEFAULT '',
			channel_config_id INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE invocations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			org_id INTEGER NOT NULL,
			user_id INTEGER,
			api_key_id INTEGER NOT NULL DEFAULT 0,
			request_id TEXT NOT NULL UNIQUE,
			model TEXT NOT NULL,
			modality TEXT NOT NULL DEFAULT '',
			channel_id INTEGER NOT NULL DEFAULT 0,
			provider TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			status_code INTEGER NOT NULL DEFAULT 0,
			is_stream BOOLEAN NOT NULL DEFAULT 0,
			attempts INTEGER NOT NULL DEFAULT 0,
			prompt_tokens INTEGER NOT NULL DEFAULT 0,
			completion_tokens INTEGER NOT NULL DEFAULT 0,
			cost_usd NUMERIC NOT NULL DEFAULT 0,
			usage_source TEXT NOT NULL DEFAULT '',
			frt_ms INTEGER NOT NULL DEFAULT 0,
			duration_ms INTEGER NOT NULL DEFAULT 0,
			upstream_request_id TEXT NOT NULL DEFAULT '',
			error_brief TEXT NOT NULL DEFAULT '',
			payload_object_key TEXT NOT NULL DEFAULT '',
			finish_reason TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT '',
			cached_tokens INTEGER NOT NULL DEFAULT 0,
			reasoning_tokens INTEGER NOT NULL DEFAULT 0,
			upstream_error_code TEXT NOT NULL DEFAULT '',
			client_ip TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT '',
			referer TEXT NOT NULL DEFAULT '',
			forward_rule_eid TEXT NOT NULL DEFAULT '',
			billing_rule_pid TEXT NOT NULL DEFAULT '',
			upstream_cost_ratio NUMERIC NOT NULL DEFAULT 1,
			group_name TEXT NOT NULL DEFAULT '',
			channel_config_id INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("exec ddl failed: %v\nsql: %s", err, stmt)
		}
	}
	return db
}

// TestTencentCascadeFailClosedAndReleasesHold verifies that unsupported Tencent
// MPS cascade enhancement rejects stage-2 submission upfront (while allowing draft
// S1-only runs) and settles stage-2 tasks as failed with full hold and key quota refund.
func TestTencentCascadeFailClosedAndReleasesHold(t *testing.T) {
	t.Parallel()

	db := openCascadeTestDB(t)
	if err := db.Exec(`INSERT INTO organizations (id, slug, name, credit_shards) VALUES (1, 'org-1', 'Org 1', 1)`).Error; err != nil {
		t.Fatalf("seed org: %v", err)
	}
	if err := db.Exec(`INSERT INTO api_keys (id, org_id, name, prefix, key_hash, status, quota_limit, used_amount) VALUES (1, 1, 'k1', 'sk-laiai-', 'hash-1', 1, 100, 0)`).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}

	acc, err := ledger.EnsureAccount(db, 1, ledger.AccountUserCredit)
	if err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	if _, _, err := ledger.Post(db, ledger.PostInput{
		IdempotencyKey: "topup:ord-tc-1",
		AccountID:      acc.ID,
		Kind:           ledger.KindCredit,
		Delta:          decimal.NewFromInt(10),
		RefType:        "topup",
		RefID:          "ord-tc-1",
		Reason:         "test topup",
	}); err != nil {
		t.Fatalf("credit topup: %v", err)
	}

	holdAmt := decimal.RequireFromString("2.5")
	hold, _, err := ledger.CreateHold(db, ledger.HoldInput{
		IdempotencyKey: "task:task-tc-1",
		AccountID:      acc.ID,
		Amount:         holdAmt,
		RefType:        "task",
		RefID:          "task-tc-1",
	})
	if err != nil {
		t.Fatalf("create hold: %v", err)
	}
	if !identity.ReserveKeyQuota(db, 1, holdAmt) {
		t.Fatal("reserve key quota failed")
	}

	kr, err := crypto.NewKeyring("k1:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "k1")
	if err != nil {
		t.Fatalf("new keyring: %v", err)
	}
	svc := NewService(db, kr, slog.New(slog.NewTextHandler(io.Discard, nil)))

	fwd := &forward.ResolvedForward{
		IsCascade:     true,
		CascadeEngine: "tencent",
	}
	bRule := &pricing.BillingRule{PID: "rule-cascade"}

	// Stage 1: prepareCascadeSubmit must fail closed when stage 2 enhancement is active.
	_, _, err = svc.prepareCascadeSubmit(context.Background(), fwd, bRule, SubmitInput{
		OrgID:  1,
		Model:  "seedance-cascade",
		Params: map[string]any{"resolution": "1080p"},
	})
	if err == nil || !strings.Contains(err.Error(), "Tencent MPS cascade enhancement is unavailable") {
		t.Fatalf("expected Tencent MPS unavailable error on !skipS2, got: %v", err)
	}

	// Draft skips stage 2 enhancement and should be allowed cleanly.
	prepDraft, _, err := svc.prepareCascadeSubmit(context.Background(), fwd, bRule, SubmitInput{
		OrgID:  1,
		Model:  "seedance-cascade",
		Params: map[string]any{"resolution": "1080p", "draft": true},
	})
	if err != nil {
		t.Fatalf("expected draft=true cascade submit to succeed, got: %v", err)
	}
	if prepDraft == nil || !prepDraft.Meta.SkipS2 {
		t.Fatalf("expected SkipS2=true for draft cascade submit, got: %+v", prepDraft)
	}

	// Stage 2: pollCascadeTask with engine=tencent must settle StatusFailed and release hold + quota.
	metaJSON := `{"resolution":"1080p","cascade":{"stage":2,"engine":"tencent","target_resolution":"1080p","base_resolution":"720p","res_mul":1.5}}`
	tk := &Task{
		TaskID:          "task-tc-1",
		OrgID:           1,
		APIKeyID:        1,
		Model:           "seedance-cascade",
		ChannelID:       1,
		Provider:        "volcengine",
		Status:          StatusRunning,
		HoldID:          hold.ID,
		HoldAmountUSD:   holdAmt,
		RequestMetaJSON: metaJSON,
	}
	if err := db.Create(tk).Error; err != nil {
		t.Fatalf("insert stage-2 task: %v", err)
	}

	meta := parseTaskRequestMeta(tk.RequestMetaJSON)
	svc.pollCascadeTask(context.Background(), tk, &relay.Channel{ID: 1, Provider: "volcengine"}, fwd, meta)

	var reloaded Task
	if err := db.First(&reloaded, tk.ID).Error; err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if reloaded.Status != StatusFailed {
		t.Fatalf("task status = %q, want %q", reloaded.Status, StatusFailed)
	}
	if !strings.Contains(reloaded.FailReason, "Tencent MPS cascade enhancement is unavailable") {
		t.Fatalf("task fail_reason = %q, want Tencent MPS unavailable message", reloaded.FailReason)
	}

	posted, held, err := ledger.OrgBalances(db, 1, ledger.AccountUserCredit)
	if err != nil {
		t.Fatalf("org balances: %v", err)
	}
	if !posted.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("posted balance = %s, want 10", posted.String())
	}
	if !held.IsZero() {
		t.Fatalf("held balance = %s, want 0 after release", held.String())
	}

	var usedAmount decimal.Decimal
	if err := db.Raw(`SELECT used_amount FROM api_keys WHERE id = 1`).Scan(&usedAmount).Error; err != nil {
		t.Fatalf("query api_keys.used_amount: %v", err)
	}
	if !usedAmount.IsZero() {
		t.Fatalf("api_keys.used_amount = %s, want 0 after refund", usedAmount.String())
	}
}
