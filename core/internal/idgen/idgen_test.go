package idgen

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestULIDAndLogIDs(t *testing.T) {
	t.Parallel()

	ulidRe := regexp.MustCompile(`^[0-9a-hjkmnpqrstvwxyz]{26}$`)
	base := time.Date(2026, 12, 25, 9, 30, 0, 0, time.UTC)

	prev := NewULIDAt(base)
	if !ulidRe.MatchString(prev) {
		t.Fatalf("invalid ulid format: %q", prev)
	}
	for range 200 {
		next := NewULIDAt(base)
		if !ulidRe.MatchString(next) {
			t.Fatalf("invalid ulid format: %q", next)
		}
		if next <= prev {
			t.Fatalf("expected strictly monotonic ULIDs in same ms: %q <= %q", next, prev)
		}
		prev = next
	}

	logID := NewLogID()
	if !strings.HasPrefix(logID, "log_") || !ulidRe.MatchString(strings.TrimPrefix(logID, "log_")) {
		t.Fatalf("invalid log id: %q", logID)
	}
	taskID := NewTaskLogID()
	if !strings.HasPrefix(taskID, "tsk_") || !ulidRe.MatchString(strings.TrimPrefix(taskID, "tsk_")) {
		t.Fatalf("invalid task id: %q", taskID)
	}
}

func TestOrderNumbers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 25, 9, 31, 42, 0, time.UTC)
	sysRe := regexp.MustCompile(`^T20261225093142R[0-9a-f]{8}$`)
	giftRe := regexp.MustCompile(`^G20261225093142R[0-9a-f]{8}$`)

	for range 20 {
		if got := NewSystemOrderNo(now); !sysRe.MatchString(got) {
			t.Fatalf("unexpected system order no: %q", got)
		}
		if got := NewGiftOrderNo(now); !giftRe.MatchString(got) {
			t.Fatalf("unexpected gift order no: %q", got)
		}
	}
}

func TestAllocateShortIDs(t *testing.T) {
	t.Parallel()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	stmts := []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, uid TEXT UNIQUE)`,
		`CREATE TABLE channels (id INTEGER PRIMARY KEY, group_aid TEXT)`,
		`CREATE TABLE channel_configs (id INTEGER PRIMARY KEY, yid TEXT)`,
		`CREATE TABLE forward_rules (id INTEGER PRIMARY KEY, eid TEXT)`,
		`CREATE TABLE billing_rules (id INTEGER PRIMARY KEY, pid TEXT)`,
		`CREATE TABLE model_rule_bindings (id INTEGER PRIMARY KEY, mid TEXT)`,
		`CREATE TABLE redemption_codes (id INTEGER PRIMARY KEY, activity_id TEXT)`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("exec %s: %v", stmt, err)
		}
	}

	cases := []struct {
		name  string
		alloc func() (string, error)
		re    string
		table string
		col   string
	}{
		{"user_uid", func() (string, error) { return AllocateUserUID(db) }, `^10[0-9]{8}$`, "users", "uid"},
		{"channel_aid", func() (string, error) { return AllocateChannelAID(db) }, `^[1-9][0-9]{3}$`, "channels", "group_aid"},
		{"channel_config_yid", func() (string, error) { return AllocateChannelConfigYID(db) }, `^3[0-9]{4}$`, "channel_configs", "yid"},
		{"forward_eid", func() (string, error) { return AllocateForwardEID(db) }, `^1[0-9]{4}$`, "forward_rules", "eid"},
		{"billing_pid", func() (string, error) { return AllocateBillingPID(db) }, `^6[0-9]{4}$`, "billing_rules", "pid"},
		{"model_mid_listed", func() (string, error) { return AllocateModelMID(db, false) }, `^30[0-9]{4}$`, "model_rule_bindings", "mid"},
		{"model_mid_library", func() (string, error) { return AllocateModelMID(db, true) }, `^32[0-9]{4}$`, "model_rule_bindings", "mid"},
		{"redemption_activity_id", func() (string, error) { return AllocateRedemptionActivityID(db) }, `^[0-9]{4}$`, "redemption_codes", "activity_id"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			re := regexp.MustCompile(tc.re)
			seen := make(map[string]bool, 10)
			for i := range 10 {
				val, err := tc.alloc()
				if err != nil {
					t.Fatalf("alloc %s #%d: %v", tc.name, i, err)
				}
				if !re.MatchString(val) {
					t.Fatalf("alloc %s = %q, want %s", tc.name, val, tc.re)
				}
				if seen[val] {
					t.Fatalf("duplicate %s value: %q", tc.name, val)
				}
				seen[val] = true
				if err := db.Exec("INSERT INTO "+tc.table+" ("+tc.col+") VALUES (?)", val).Error; err != nil {
					t.Fatalf("insert %s.%s=%q: %v", tc.table, tc.col, val, err)
				}
			}
		})
	}
}
