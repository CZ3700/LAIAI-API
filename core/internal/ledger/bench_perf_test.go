package ledger

import (
	"fmt"
	"testing"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func TestOrgMetaCacheHitAndShardInvalidation(t *testing.T) {
	db := setupDB(t)
	orgID := uint64(88)
	if err := db.Exec("INSERT INTO organizations(id, credit_shards) VALUES(?, 1)", orgID).Error; err != nil {
		t.Fatalf("seed org: %v", err)
	}
	acc := seedAccount(t, db, orgID, "100")

	if _, _, ok := getOrgMetaCached(db, orgID, AccountUserCredit); ok {
		t.Fatalf("expected initial orgMetaCache miss before hold creation")
	}

	var h1 *Hold
	if err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		h1, _, err = CreateHoldSharded(tx, orgID, AccountUserCredit, "req-1", HoldInput{
			IdempotencyKey: "hold-cache-1",
			AccountID:      acc.ID,
			Amount:         decimal.RequireFromString("1.5"),
			RefType:        "invocation",
			RefID:          "1",
		})
		return err
	}); err != nil {
		t.Fatalf("first hold failed: %v", err)
	}

	n, acc0, ok := getOrgMetaCached(db, orgID, AccountUserCredit)
	if !ok || n != 1 || acc0 != acc.ID {
		t.Fatalf("cached meta after hold = (n=%d, acc0=%d, ok=%v), want (1, %d, true)", n, acc0, ok, acc.ID)
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := SettleHoldExact(tx, h1.ID, decimal.RequireFromString("0.5"), "invocation", "1", "settle 1")
		return err
	}); err != nil {
		t.Fatalf("settle 1 failed: %v", err)
	}

	// Upgrading shard config must immediately invalidate cached shard count.
	if err := SetShardConfig(db, orgID, AccountUserCredit, 4); err != nil {
		t.Fatalf("set shard config: %v", err)
	}
	if _, _, ok := getOrgMetaCached(db, orgID, AccountUserCredit); ok {
		t.Fatal("expected SetShardConfig to invalidate orgMetaCache immediately")
	}

	// New holds after SetShardConfig must resolve updated shard count without drift.
	var h2 *Hold
	if err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		h2, _, err = CreateHoldSharded(tx, orgID, AccountUserCredit, "req-2", HoldInput{
			IdempotencyKey: "hold-cache-2",
			AccountID:      acc.ID,
			Amount:         decimal.RequireFromString("2.0"),
			RefType:        "invocation",
			RefID:          "2",
		})
		return err
	}); err != nil {
		t.Fatalf("second hold failed: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := SettleHoldExact(tx, h2.ID, decimal.RequireFromString("1.0"), "invocation", "2", "settle 2")
		return err
	}); err != nil {
		t.Fatalf("settle 2 failed: %v", err)
	}

	nAfter, _, okAfter := getOrgMetaCached(db, orgID, AccountUserCredit)
	if !okAfter || nAfter != 4 {
		t.Fatalf("cached meta after shard expansion = (n=%d, ok=%v), want (4, true)", nAfter, okAfter)
	}
	if drifts, err := CheckDrift(db); err != nil || len(drifts) != 0 {
		t.Fatalf("drift check: err=%v drifts=%+v", err, drifts)
	}
}

func BenchmarkLedgerHoldAndSettle(b *testing.B) {
	db := setupDB(&testing.T{})
	sqlDB, err := db.DB()
	if err != nil {
		b.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)

	const orgID uint64 = 1
	if err := db.Exec("INSERT INTO organizations(id, credit_shards) VALUES(1, 1)").Error; err != nil {
		b.Fatal(err)
	}
	var acc *Account
	if err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		acc, err = EnsureAccount(tx, orgID, AccountUserCredit)
		if err != nil {
			return err
		}
		_, _, err = Post(tx, PostInput{
			IdempotencyKey: "bench-seed",
			AccountID:      acc.ID,
			Kind:           KindCredit,
			Delta:          decimal.RequireFromString("1000000"),
			RefType:        "bench",
			RefID:          "seed",
			Reason:         "bench seed",
		})
		return err
	}); err != nil {
		b.Fatal(err)
	}

	holdAmt := decimal.RequireFromString("0.01")
	actualAmt := decimal.RequireFromString("0.004")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idem := fmt.Sprintf("bench-hold-%d", i)
		if err := db.Transaction(func(tx *gorm.DB) error {
			h, _, err := CreateHoldSharded(tx, orgID, AccountUserCredit, idem, HoldInput{
				IdempotencyKey: idem,
				AccountID:      acc.ID,
				Amount:         holdAmt,
				RefType:        "invocation",
				RefID:          idem,
			})
			if err != nil {
				return err
			}
			_, err = SettleHoldExact(tx, h.ID, actualAmt, "invocation", idem, "bench settle")
			return err
		}); err != nil {
			b.Fatalf("ledger hold+settle failed at iter %d: %v", i, err)
		}
	}
}
