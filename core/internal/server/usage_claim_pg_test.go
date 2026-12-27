package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type measureHoldTrace struct {
	logger.Interface
	n atomic.Int64
}

func (l *measureHoldTrace) Trace(context.Context, time.Time, func() (string, int64), error) {
	l.n.Add(1)
}

type usageFixture struct {
	db      *gorm.DB
	account uint64
	seq     int
}

func usageAccount(t *testing.T) *usageFixture {
	t.Helper()
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	f := &usageFixture{db: db}
	err := db.Transaction(func(tx *gorm.DB) error {
		account, err := ledger.EnsureAccount(tx, 1001, ledger.AccountUserCredit)
		if err != nil {
			return err
		}
		f.account = account.ID
		_, _, err = ledger.Post(tx, ledger.PostInput{AccountID: f.account, Kind: ledger.KindCredit, Delta: decimal.NewFromInt(1000000), IdempotencyKey: "usage-proof-credit", RefType: "proof"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *usageFixture) newHold(t *testing.T, ref string) uint64 {
	t.Helper()
	f.seq++
	var id uint64
	err := f.db.Transaction(func(tx *gorm.DB) error {
		h, _, e := ledger.CreateHold(tx, ledger.HoldInput{AccountID: f.account, Amount: decimal.NewFromInt(1), IdempotencyKey: fmt.Sprintf("usage-proof-%d", f.seq), RefType: ref, RefID: "embedding"})
		if e == nil {
			id = h.ID
		}
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *usageFixture) verify(t *testing.T) {
	t.Helper()
	if d, err := ledger.CheckDrift(f.db); err != nil || len(d) > 0 {
		t.Fatalf("drift %+v, %v", d, err)
	}
}

func settleUsageForTest(db *gorm.DB, id uint64, v decimal.Decimal, kind string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		_, err := ledger.SettleHoldExact(tx, id, v, kind, "embedding", "usage-probe")
		return err
	})
}

func TestR14PostgresUsageClaim(t *testing.T) {
	f := usageAccount(t)
	amt := decimal.RequireFromString("0.12345678")
	id := f.newHold(t, "usage")
	rec := &measureHoldTrace{Interface: logger.Discard}
	db := f.db.Session(&gorm.Session{Logger: rec})
	if err := settleUsageForTest(db, id, amt, "usage"); err != nil {
		t.Fatal(err)
	}
	if n := rec.n.Load(); n != 1 {
		t.Errorf("settlement issued %d statements, expected 1", n)
	}
	if err := settleUsageForTest(f.db, id, amt, "usage"); !errors.Is(err, ledger.ErrHoldNotActive) {
		t.Fatalf("replay: %v", err)
	}
	if err := settleUsageForTest(f.db, id+999999, amt, "usage"); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("missing: %v", err)
	}
	var hold ledger.Hold
	if f.db.First(&hold, id).Error != nil || !hold.CapturedAmount.Equal(amt) || hold.Status != ledger.HoldCaptured {
		t.Fatal(hold)
	}
	var row ledger.JournalEntry
	if f.db.Where("hold_id=?", id).First(&row).Error != nil || row.AccountID != f.account || !row.Delta.Equal(amt.Neg()) || row.Kind != ledger.KindCapture ||
		row.RefType != "usage" || row.RefID != "embedding" || row.Reason != "usage-probe" || row.IdempotencyKey != fmt.Sprintf("capture:%d", id) || !row.BalanceAfter.Equal(decimal.NewFromInt(1000000).Sub(amt)) {
		t.Fatal(row)
	}
	for _, ref := range []string{"usage", "task"} {
		for _, price := range []string{"-1", "0", "0.00000001", "0.99", "1", "1.01", "2.5"} {
			id := f.newHold(t, ref)
			v := decimal.RequireFromString(price)
			var over decimal.Decimal
			err := f.db.Transaction(func(tx *gorm.DB) error {
				var e error
				over, e = ledger.SettleHoldExact(tx, id, v, ref, "embedding", "test")
				return e
			})
			if v.IsNegative() {
				if !errors.Is(err, ledger.ErrInvalidInput) {
					t.Fatal("negative", err)
				}
				if err := f.db.Transaction(func(tx *gorm.DB) error { return ledger.Release(tx, id) }); err != nil {
					t.Fatal(err)
				}
			} else if err != nil || !over.Equal(decimal.Max(decimal.Zero, v.Sub(decimal.NewFromInt(1)))) {
				t.Fatalf("ref=%s price=%s over=%s err=%v", ref, price, over, err)
			}
		}
	}
	abort := errors.New("abort after journal")
	id = f.newHold(t, "usage")
	if e := f.db.Transaction(func(tx *gorm.DB) error {
		if _, e := ledger.SettleHoldExact(tx, id, amt, "usage", "embedding", "abort"); e != nil {
			return e
		}
		return abort
	}); !errors.Is(e, abort) {
		t.Fatal(e)
	}
	if e := settleUsageForTest(f.db, id, amt, "usage"); e != nil {
		t.Fatal(e)
	}
	f.verify(t)
}

func TestR14UsagePGConcurrentClaim(t *testing.T) {
	f := usageAccount(t)
	v := decimal.RequireFromString("0.4")
	for iter := range 8 {
		id := f.newHold(t, "usage")
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make(chan error, 16)
		for n := range 16 {
			wg.Go(func() {
				<-start
				if iter%2 == 1 && n%2 == 0 {
					errs <- f.db.Transaction(func(tx *gorm.DB) error { return ledger.Release(tx, id) })
					return
				}
				errs <- settleUsageForTest(f.db, id, v, "usage")
			})
		}
		close(start)
		wg.Wait()
		close(errs)
		wins := 0
		for e := range errs {
			if e == nil {
				wins++
			} else if !errors.Is(e, ledger.ErrHoldNotActive) {
				t.Fatal(e)
			}
		}
		if wins != 1 {
			t.Fatal(wins)
		}
		var holds ledger.Hold
		if e := f.db.First(&holds, id).Error; e != nil {
			t.Fatal(e)
		}
		var journals int64
		if e := f.db.Model(&ledger.JournalEntry{}).Where("hold_id=?", id).Count(&journals).Error; e != nil {
			t.Fatal(e)
		}
		if (holds.Status == ledger.HoldCaptured && journals != 1) || (holds.Status == ledger.HoldReleased && journals != 0) || holds.Status == ledger.HoldActive {
			t.Fatal(holds.Status, journals)
		}
		f.verify(t)
	}
}

func TestR14UsagePGClaimAbortAndFallback(t *testing.T) {
	f := usageAccount(t)
	if err := f.db.Exec("ALTER TABLE ledger_journal ADD CONSTRAINT reject_usage_fixture CHECK (reason <> 'forced-error')").Error; err != nil {
		t.Fatal(err)
	}
	v := decimal.New(12345678, -8)
	for _, kind := range []string{"usage", "task"} {
		id := f.newHold(t, kind)
		err := f.db.Transaction(func(tx *gorm.DB) error {
			_, e := ledger.SettleHoldExact(tx, id, v, kind, "embedding", "forced-error")
			return e
		})
		if err == nil || !strings.Contains(err.Error(), "reject_usage_fixture") {
			t.Fatalf("missing injected journal rollback: %v", err)
		}
		var h ledger.Hold
		var count int64
		if err := f.db.First(&h, id).Error; err != nil || h.Status != ledger.HoldActive || !h.CapturedAmount.IsZero() {
			t.Fatalf("hold changed on rollback: %v %+v", err, h)
		}
		if err := f.db.Model(&ledger.JournalEntry{}).Where("hold_id=?", id).Count(&count).Error; err != nil || count != 0 {
			t.Fatal(err, count)
		}
		f.verify(t)
		// The original path allows a different caller tag, but the capture uses
		// the hold's actual metadata. The fast predicate must not overwrite it.
		if err := f.db.Transaction(func(tx *gorm.DB) error {
			_, e := ledger.SettleHoldExact(tx, id, v, "usage", "unmatched", "fallback")
			return e
		}); err != nil {
			t.Fatal(err)
		}
		var cap ledger.JournalEntry
		if e := f.db.Where("hold_id=?", id).First(&cap).Error; e != nil || cap.RefType != kind || cap.RefID != "embedding" || !cap.Delta.Equal(v.Neg()) {
			t.Fatalf("%+v %v", cap, e)
		}
	}
	for _, example := range []struct {
		value    string
		expected int64
	}{
		{"0.9", 1}, {"0.123456789", 4}, {"1.00", 1}, {"0.000000001", 4},
	} {
		id := f.newHold(t, "usage")
		rec := &measureHoldTrace{Interface: logger.Discard}
		db := f.db.Session(&gorm.Session{Logger: rec})
		aborted := errors.New("rollback test")
		if err := db.Transaction(func(tx *gorm.DB) error {
			if _, e := ledger.SettleHoldExact(tx, id, decimal.RequireFromString(example.value), "usage", "embedding", "scale"); e != nil {
				return e
			}
			return aborted
		}); !errors.Is(err, aborted) {
			t.Fatal(err)
		}
		if n := rec.n.Load(); n != example.expected {
			t.Errorf("scale %s statements %d, expected %d", example.value, n, example.expected)
		}
		if err := f.db.Transaction(func(tx *gorm.DB) error { return ledger.Release(tx, id) }); err != nil {
			t.Fatal(err)
		}
	}
	f.verify(t)
}

func TestR14UsagePGIncompleteWrite(t *testing.T) {
	f := usageAccount(t)
	v := decimal.RequireFromString("0.12345678")
	// A BEFORE trigger can legitimately suppress an individual row write
	// without a statement error. A successful claim alone is never enough.
	if err := f.db.Exec(`CREATE FUNCTION skip_fixture_entry() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RETURN NULL; END $$`).Error; err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ table, event, match string }{
		{"ledger_accounts", "UPDATE", "invariant violation"},
		{"ledger_journal", "INSERT", "missing journal"},
	} {
		id := f.newHold(t, "usage")
		if err := f.db.Exec("CREATE TRIGGER skip_row BEFORE " + tt.event + " ON " + tt.table + " FOR EACH ROW EXECUTE FUNCTION skip_fixture_entry()").Error; err != nil {
			t.Fatal(err)
		}
		err := settleUsageForTest(f.db, id, v, "usage")
		if err == nil || !strings.Contains(err.Error(), tt.match) {
			t.Fatalf("%s suppressed write was not detected: %v", tt.table, err)
		}
		if err := f.db.Exec("DROP TRIGGER skip_row ON " + tt.table).Error; err != nil {
			t.Fatal(err)
		}
		var count int64
		if err := f.db.Model(&ledger.JournalEntry{}).Where("hold_id=?", id).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("unexpected journal count %d: %v", count, err)
		}
		var hold ledger.Hold
		if err := f.db.First(&hold, id).Error; err != nil || hold.Status != ledger.HoldActive || !hold.CapturedAmount.IsZero() {
			t.Fatalf("partial claim persisted: %+v, %v", hold, err)
		}
		f.verify(t)
		if err := settleUsageForTest(f.db, id, v, "usage"); err != nil {
			t.Fatal(err)
		}
	}
	f.verify(t)
}

func TestR14UsagePGSingleAccountContention(t *testing.T) {
	f := usageAccount(t)
	const n = 48
	ids := make([]uint64, n)
	for i := range ids {
		ids[i] = f.newHold(t, "usage")
	}
	start := make(chan struct{})
	results := make(chan error, n)
	amount := decimal.RequireFromString("0.00000001")
	for _, id := range ids {
		go func() {
			<-start
			results <- settleUsageForTest(f.db, id, amount, "usage")
		}()
	}
	close(start)
	for range n {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	var entries []ledger.JournalEntry
	if err := f.db.Where("account_id=? AND kind=?", f.account, ledger.KindCapture).Order("id").Find(&entries).Error; err != nil || len(entries) != n {
		t.Fatalf("capture count %d: %v", len(entries), err)
	}
	remaining := decimal.NewFromInt(1000000)
	seen := map[uint64]bool{}
	for _, entry := range entries {
		remaining = remaining.Sub(amount)
		if entry.HoldID == nil || seen[*entry.HoldID] || !entry.Delta.Equal(amount.Neg()) || !entry.BalanceAfter.Equal(remaining) || entry.IdempotencyKey != fmt.Sprintf("capture:%d", *entry.HoldID) {
			t.Fatalf("bad capture order %+v", entry)
		}
		seen[*entry.HoldID] = true
	}
	for _, id := range ids {
		if !seen[id] {
			t.Fatalf("missing hold %d", id)
		}
	}
	f.verify(t)
}
