package server

import (
	"errors"
	"fmt"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Use the caller's transaction for the entire settlement. Check from a
// second pool only after the first has returned, including on rollback.
func TestPGUsagePosting(t *testing.T) {
	for _, tc := range []struct {
		name, actual, fault string
	}{
		{"partial", "0.125", ""}, {"exact", "1", ""}, {"overage", "3.04", ""},
		{"last_decimal", "5000.00000001", ""}, {"ignored", "3.04", "skip"}, {"rejected", "3.04", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMediaRig(t, "http://127.0.0.1:1", 10)
			var account ledger.Account
			if err := r.peer.Where("org_id=? AND type=? AND shard=0", r.org, ledger.AccountUserCredit).Take(&account).Error; err != nil {
				t.Fatal(err)
			}
			initial := decimal.NewFromInt(5000)
			if !account.PostedBalance.Equal(initial) || !account.HeldAmount.IsZero() {
				t.Fatal("unexpected opening balance")
			}
			one := decimal.NewFromInt(1)
			actual := decimal.RequireFromString(tc.actual)
			captured := decimal.Min(one, actual)
			extra := actual.Sub(captured)
			var h *ledger.Hold
			if err := r.db.Transaction(func(tx *gorm.DB) error {
				var err error
				h, _, err = ledger.CreateHold(tx, ledger.HoldInput{IdempotencyKey: "usage-claim", AccountID: account.ID, Amount: one, RefType: "usage", RefID: "posting-test"})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			captureKey, extraKey := fmt.Sprintf("capture:%d", h.ID), fmt.Sprintf("overage:%d", h.ID)
			settle := func() (decimal.Decimal, error) {
				var over decimal.Decimal
				err := r.db.Transaction(func(tx *gorm.DB) error {
					var err error
					over, err = ledger.SettleHoldExact(tx, h.ID, actual, "usage", "posting-test", "test charge")
					return err
				})
				return over, err
			}
			verify := func(complete bool) {
				t.Helper()
				var a ledger.Account
				var claim ledger.Hold
				var rows []ledger.JournalEntry
				if err := r.peer.First(&a, account.ID).Error; err != nil {
					t.Fatal(err)
				}
				if err := r.peer.First(&claim, h.ID).Error; err != nil {
					t.Fatal(err)
				}
				if err := r.peer.Where("hold_id=? OR idempotency_key IN ?", h.ID, []string{captureKey, extraKey}).Order("id").Find(&rows).Error; err != nil {
					t.Fatal(err)
				}
				if drift, err := ledger.CheckDrift(r.peer); err != nil || len(drift) != 0 {
					t.Fatalf("account drift=%d err=%v", len(drift), err)
				}
				if !complete {
					if !a.PostedBalance.Equal(initial) || !a.HeldAmount.Equal(one) || len(rows) != 0 || claim.Status != ledger.HoldActive || !claim.CapturedAmount.IsZero() {
						t.Fatal("failed posting left a partial charge")
					}
					return
				}
				want := 1
				if extra.IsPositive() {
					want++
				}
				if len(rows) != want || !a.PostedBalance.Equal(initial.Sub(actual)) || !a.HeldAmount.IsZero() ||
					claim.Status != ledger.HoldCaptured || !claim.CapturedAmount.Equal(captured) {
					t.Fatalf("incorrect posted or held balance, journal lines=%d", len(rows))
				}
				c := rows[0]
				if c.AccountID != a.ID || c.IdempotencyKey != captureKey || c.Kind != ledger.KindCapture || c.HoldID == nil || *c.HoldID != h.ID ||
					c.RefType != "usage" || c.RefID != "posting-test" || !c.Delta.Equal(captured.Neg()) || !c.BalanceAfter.Equal(initial.Sub(captured)) {
					t.Fatal("incorrect capture")
				}
				if extra.IsPositive() {
					o := rows[1]
					if o.AccountID != a.ID || o.IdempotencyKey != extraKey || o.Kind != ledger.KindDebit || o.HoldID != nil ||
						o.RefType != "usage_overage" || o.RefID != "posting-test" || !o.Delta.Equal(extra.Neg()) || !o.BalanceAfter.Equal(a.PostedBalance) {
						t.Fatal("incorrect excess debit")
					}
				}
			}
			if tc.fault != "" {
				mediaSQL(t, r.peer, `CREATE FUNCTION filter_excess() RETURNS trigger LANGUAGE plpgsql AS $$
				  BEGIN
				    IF NEW.ref_type='usage_overage' THEN
				      IF TG_ARGV[0]='skip' THEN RETURN NULL; END IF;
				      RAISE EXCEPTION 'excess posting failed';
				    END IF;
				    RETURN NEW;
				  END $$`)
				mediaSQL(t, r.peer, "CREATE TRIGGER filter_excess BEFORE INSERT ON ledger_journal FOR EACH ROW EXECUTE FUNCTION filter_excess('"+tc.fault+"')")
				if _, err := settle(); err == nil {
					t.Error("accepted a missing excess debit")
				}
				verify(false)
				mediaSQL(t, r.peer, "DROP TRIGGER filter_excess ON ledger_journal")
			}
			if over, err := settle(); err != nil || !over.Equal(extra) {
				t.Fatalf("settlement over=%s err=%v", over, err)
			}
			verify(true)
			if _, err := settle(); !errors.Is(err, ledger.ErrHoldNotActive) {
				t.Fatalf("unexpected replay error %v", err)
			}
			verify(true)
		})
	}
}
