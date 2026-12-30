package server

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func reserveUsageFixture(db *gorm.DB, id string, amt decimal.Decimal) (*ledger.Hold, bool, error) {
	var h *ledger.Hold
	var replay bool
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		h, replay, err = ledger.CreateHoldSharded(tx, 1001, ledger.AccountUserCredit, id, ledger.HoldInput{
			IdempotencyKey: id, RefType: "usage", RefID: "embedding", Amount: amt,
		})
		return err
	})
	return h, replay, err
}

func warmUsageFixture(t *testing.T) *usageFixture {
	t.Helper()
	f := usageAccount(t)
	h, replay, err := reserveUsageFixture(f.db, "prime", decimal.NewFromInt(1))
	if err != nil || replay || h == nil {
		t.Fatalf("prime: %v", err)
	}
	if err = f.db.Transaction(func(tx *gorm.DB) error { return ledger.Release(tx, h.ID) }); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestR14PGReserveUsage(t *testing.T) {
	f := warmUsageFixture(t)
	amount := decimal.RequireFromString("0.1234567800000000")
	rec := &measureHoldTrace{Interface: logger.Discard}
	db := f.db.Session(&gorm.Session{Logger: rec})
	h, replay, err := reserveUsageFixture(db, "reserve-one", amount)
	if err != nil || h == nil || h.ID == 0 || h.AccountID != f.account || replay || !h.Amount.Equal(amount) || h.Status != ledger.HoldActive {
		t.Fatalf("first hold %+v replay=%v err=%v", h, replay, err)
	}
	if reads := rec.n.Load(); reads != 1 {
		t.Errorf("warm reservation issued %d statements, expected 1", reads)
	}
	again, replay, err := reserveUsageFixture(f.db, "reserve-one", amount)
	if err != nil || !replay || again == nil || again.ID != h.ID {
		t.Fatalf("wrong replay: %+v err=%v", again, err)
	}
	if _, _, err := reserveUsageFixture(f.db, "too-large", decimal.NewFromInt(1000000)); !errors.Is(err, ledger.ErrInsufficientBalance) {
		t.Errorf("overdraft: %v", err)
	}
	f.verify(t)
	if err := settleUsageForTest(f.db, h.ID, amount, "usage"); err != nil {
		t.Fatal(err)
	}
	again, replay, err = reserveUsageFixture(f.db, "reserve-one", amount)
	if err != nil || !replay || again == nil || again.ID != h.ID || again.Status != ledger.HoldCaptured {
		t.Errorf("lost captured replay: %v", err)
	}
	f.verify(t)
}

func TestR14PGReserveUsageBoundary(t *testing.T) {
	f := warmUsageFixture(t)
	for _, tc := range []struct {
		ref, amount string
		statements  int64
	}{
		{"usage", "0.00000001", 1},
		{"usage", "0.123456785", 2},
		{"realtime", "0.125", 1},
		{"realtime", "0.00000001", 1},
		{"realtime", "0.123456785", 2},
		{"response", "0.125", 2},
	} {
		t.Run(tc.ref+"-"+tc.amount, func(t *testing.T) {
			amt := decimal.RequireFromString(tc.amount)
			rec := &measureHoldTrace{Interface: logger.Discard}
			db := f.db.Session(&gorm.Session{Logger: rec})
			var h *ledger.Hold
			err := db.Transaction(func(tx *gorm.DB) error {
				var replay bool
				var err error
				h, replay, err = ledger.CreateHoldSharded(tx, 1001, ledger.AccountUserCredit, "boundary", ledger.HoldInput{
					IdempotencyKey: t.Name(), RefType: tc.ref, RefID: "boundary", Amount: amt,
				})
				if err == nil && (h == nil || h.ID == 0 || replay || h.AccountID != f.account) {
					return errors.New("unexpected reservation")
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if n := rec.n.Load(); n != tc.statements {
				t.Errorf("got %d statements, want %d", n, tc.statements)
			}
			var saved ledger.Hold
			if err := f.db.First(&saved, h.ID).Error; err != nil {
				t.Fatal(err)
			}
			if saved.AccountID != f.account || saved.IdempotencyKey != t.Name() || saved.RefType != tc.ref ||
				saved.RefID != "boundary" || saved.Status != ledger.HoldActive || !saved.Amount.Equal(amt.Round(8)) {
				t.Fatal("persisted reservation does not match the request")
			}
			_, held, err := ledger.OrgBalances(f.db, 1001, ledger.AccountUserCredit)
			if err != nil || !held.Equal(amt.Round(8)) {
				t.Fatalf("held=%v err=%v", held, err)
			}
			f.verify(t)
			if err := f.db.Transaction(func(tx *gorm.DB) error { return ledger.Release(tx, h.ID) }); err != nil {
				t.Fatal(err)
			}
			f.verify(t)
		})
	}
}

func TestR14PGReserveUsageRace(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		t.Run(fmt.Sprintf("duplicate=%t", duplicate), func(t *testing.T) {
			f := warmUsageFixture(t)
			const workers = 16
			half := decimal.NewFromInt(500000)
			var accepted, replays, declined atomic.Int32
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range workers {
				wg.Go(func() {
					<-start
					id := "race"
					if !duplicate {
						id = fmt.Sprintf("race-%d", i)
					}
					h, replay, err := reserveUsageFixture(f.db, id, half)
					switch {
					case !duplicate && errors.Is(err, ledger.ErrInsufficientBalance):
						declined.Add(1)
					case err != nil || h == nil || h.ID == 0 || h.AccountID != f.account || !h.Amount.Equal(half):
						t.Errorf("reservation result: %+v err=%v", h, err)
					case replay:
						replays.Add(1)
					default:
						accepted.Add(1)
					}
				})
			}
			close(start)
			wg.Wait()
			counts := [3]int32{accepted.Load(), replays.Load(), declined.Load()}
			want := [3]int32{2, 0, workers - 2}
			if duplicate {
				want = [3]int32{1, workers - 1, 0}
			}
			if counts != want {
				t.Errorf("first/replayed/declined %v want %v", counts, want)
			}
			var open int64
			if err := f.db.Table("ledger_holds").Where("status=?", ledger.HoldActive).Count(&open).Error; err != nil || open != int64(want[0]) {
				t.Errorf("active %d err=%v", open, err)
			}
			f.verify(t)
		})
	}
}

func TestR14PGReserveUsageAbort(t *testing.T) {
	f := warmUsageFixture(t)
	mediaSQL(t, f.db, `CREATE FUNCTION skip_balance() RETURNS TRIGGER LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$`)
	mediaSQL(t, f.db, `CREATE TRIGGER skip_balance BEFORE UPDATE OF held_amount ON ledger_accounts FOR EACH ROW EXECUTE FUNCTION skip_balance()`)
	if h, _, err := reserveUsageFixture(f.db, "aborted", decimal.NewFromInt(1)); err == nil || h != nil {
		t.Fatal("missing account update treated as successful")
	}
	f.verify(t)
	mediaSQL(t, f.db, `DROP TRIGGER skip_balance ON ledger_accounts`)
	if h, replay, err := reserveUsageFixture(f.db, "aborted", decimal.NewFromInt(1)); err != nil || h == nil || replay {
		t.Fatalf("orphan hold after rollback: replay=%t err=%v", replay, err)
	}
	f.verify(t)
}
