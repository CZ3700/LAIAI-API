package ledger

import (
	"testing"

	"gorm.io/gorm"
)

func TestPostRequiresJournal(t *testing.T) {
	for _, tc := range []struct {
		kind, amount string
	}{{KindCredit, "2"}, {KindDebit, "-2"}} {
		t.Run(tc.kind, func(t *testing.T) {
			db := setupDB(t)
			a := seedAccount(t, db, 57, "10")
			if err := db.Exec(`CREATE TRIGGER ignore_post BEFORE INSERT ON ledger_journal
               WHEN NEW.ref_type='receipt_test' BEGIN SELECT RAISE(IGNORE); END`).Error; err != nil {
				t.Fatal(err)
			}
			input := PostInput{AccountID: a.ID, Kind: tc.kind, Delta: d(tc.amount), IdempotencyKey: "isolated-post", RefType: "receipt_test"}
			post := func(replay bool) error {
				return db.Transaction(func(tx *gorm.DB) error {
					entry, already, err := Post(tx, input)
					if err == nil && (already != replay || entry == nil || entry.ID == 0 || !entry.Delta.Equal(input.Delta)) {
						t.Error("incomplete posting receipt")
					}
					return err
				})
			}
			if post(false) == nil {
				t.Error("posting accepted without a journal")
			}
			check := func(n int64) {
				t.Helper()
				var rows int64
				if err := db.Model(&JournalEntry{}).Where("idempotency_key=?", input.IdempotencyKey).Count(&rows).Error; err != nil || rows != n {
					t.Fatalf("journal count=%d want=%d err=%v", rows, n, err)
				}
				want := d("10")
				if n == 1 {
					want = want.Add(input.Delta)
				}
				if !reload(t, db, a.ID).PostedBalance.Equal(want) {
					t.Fatal("posted balance changed without a matching journal")
				}
				if drift, err := CheckDrift(db); err != nil || len(drift) != 0 {
					t.Fatalf("account drift=%d err=%v", len(drift), err)
				}
			}
			check(0)
			if err := db.Exec("DROP TRIGGER ignore_post").Error; err != nil {
				t.Fatal(err)
			}
			for _, replay := range []bool{false, true} {
				if err := post(replay); err != nil {
					t.Fatal(err)
				}
				check(1)
			}
		})
	}
}
