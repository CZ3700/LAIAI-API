package server

import (
	"os"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Commit a credit via a second pool exactly between the account read and the SUMs.
// Both snapshots are clean. Combining the two gives a spurious one-unit drift.
func TestPGUsageDriftConcurrentCredit(t *testing.T) {
	dsn := createIsolatedPGSchema(t)
	db, peer := openPGTestPool(t, dsn), openPGTestPool(t, dsn)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	var id uint64
	if err := db.Transaction(func(tx *gorm.DB) error {
		a, err := ledger.EnsureAccount(tx, 1040, ledger.AccountUserCredit)
		if err != nil {
			return err
		}
		id = a.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var done bool
	var postErr error
	const name = "test:commit_after_account_scan"
	if err := db.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
		if done || tx.Statement.Table != "ledger_accounts" {
			return
		}
		done = true
		postErr = peer.Transaction(func(tx *gorm.DB) error {
			_, _, err := ledger.Post(tx, ledger.PostInput{AccountID: id, Kind: ledger.KindCredit, Delta: decimal.NewFromInt(1), IdempotencyKey: "concurrent-drift-credit"})
			return err
		})
	}); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Query().Remove(name)
	drifts, err := ledger.CheckDrift(db)
	if err != nil || !done || postErr != nil || len(drifts) != 0 {
		t.Fatalf("snapshot drifts=%d err=%v concurrent commit=%t err=%v", len(drifts), err, done, postErr)
	}
	var a ledger.Account
	if err := db.First(&a, id).Error; err != nil || !a.PostedBalance.Equal(decimal.NewFromInt(1)) {
		t.Fatalf("credit not visible after snapshot: %+v err=%v", a, err)
	}
	if d, err := ledger.CheckDrift(peer); err != nil || len(d) != 0 {
		t.Fatalf("fresh snapshot drifts=%+v err=%v", d, err)
	}
}

func TestPGUsageDriftMissingAccount(t *testing.T) {
	f := usageAccount(t)
	f.newHold(t, "task")
	// Simulate a pre-existing reservation referencing a rolled-back account.
	h := ledger.Hold{AccountID: f.account + 100, Amount: decimal.NewFromInt(3), IdempotencyKey: "missing-usage", RefType: "usage", RefID: "fixture"}
	if err := f.db.Create(&h).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Transaction(func(tx *gorm.DB) error { return ledger.Release(tx, h.ID) }); err == nil {
		t.Fatal("orphan was released")
	}
	f.newHold(t, "usage")
	for _, want := range []int{1, 0} {
		if n, err := ledger.SweepStuckHolds(f.db, "usage", time.Now().Add(time.Hour), 1); err != nil || n != want {
			t.Fatalf("released=%d want=%d err=%v", n, want, err)
		}
	}
	for range 2 {
		d, err := ledger.CheckDrift(f.db)
		if err != nil || len(d) != 1 || !d[0].MissingAccount || d[0].AccountID != h.AccountID || !d[0].HeldDerived.Equal(h.Amount) {
			t.Fatalf("missing account drifts=%+v err=%v", d, err)
		}
	}
	var count int64
	if err := f.db.Model(&ledger.Hold{}).Where("id=? AND status=?", h.ID, ledger.HoldActive).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("orphan evidence lost: count=%d err=%v", count, err)
	}
	if err := f.db.Model(&ledger.Account{}).Where("id=?", h.AccountID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("account synthesized: count=%d err=%v", count, err)
	}
}
