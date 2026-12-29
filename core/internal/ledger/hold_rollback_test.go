package ledger

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestUsageReservationRollback(t *testing.T) {
	db := setupDB(t)
	const org = 730
	for round := range 3 {
		err := db.Transaction(func(tx *gorm.DB) error {
			_, _, err := CreateHoldSharded(tx, org, AccountUserCredit, "same", HoldInput{
				IdempotencyKey: "same", Amount: d("2"), RefType: "usage", RefID: "model",
			})
			return err
		})
		if !errors.Is(err, ErrInsufficientBalance) {
			t.Errorf("attempt %d with zero balance returned %v", round+1, err)
		}
		if hint := getOrgShardAccountCached(db, org, AccountUserCredit, 0); hint != 0 {
			t.Errorf("attempt %d published a rolled-back account", round+1)
		}
	}
	var n int64
	if err := db.Model(&Hold{}).Count(&n).Error; err != nil || n != 0 {
		t.Errorf("holds=%d err=%v", n, err)
	}
}

func TestHoldOwnershipChangedAfterCache(t *testing.T) {
	for _, fault := range []string{"org_id=766", "type='user_commission'", "shard=7"} {
		t.Run(fault, func(t *testing.T) {
			db := setupDB(t)
			const org = 765
			a := seedAccount(t, db, org, "10")
			take := func(id string) error {
				return db.Transaction(func(tx *gorm.DB) error {
					h, replay, err := CreateHoldSharded(tx, org, AccountUserCredit, id, HoldInput{IdempotencyKey: id, Amount: d("1"), RefType: "response", RefID: id})
					if err != nil {
						return err
					}
					if replay || h.AccountID != a.ID {
						t.Fatalf("unexpected binding: replay=%v account=%d", replay, h.AccountID)
					}
					return Release(tx, h.ID)
				})
			}
			if err := take("first"); err != nil {
				t.Fatal(err)
			}
			if id := getOrgShardAccountCached(db, org, AccountUserCredit, 0); id != a.ID {
				t.Fatal("expected warm cache")
			}
			if err := db.Exec("UPDATE ledger_accounts SET "+fault+" WHERE id=?", a.ID).Error; err != nil {
				t.Fatal(err)
			}
			if err := take("second"); err == nil || errors.Is(err, ErrInsufficientBalance) {
				t.Errorf("changed account classified as %v", err)
			}
			if id := getOrgShardAccountCached(db, org, AccountUserCredit, 0); id != 0 {
				t.Error("kept stale account after refusal")
			}
			var count int64
			if err := db.Model(&Hold{}).Count(&count).Error; err != nil || count != 1 {
				t.Errorf("unexpected holds %d: %v", count, err)
			}
			var current Account
			if err := db.First(&current, a.ID).Error; err != nil || !current.PostedBalance.Equal(d("10")) || !current.HeldAmount.IsZero() {
				t.Errorf("balance was changed: %v", err)
			}
		})
	}
}

func TestUsageReservationResolvesAccountAfterRollback(t *testing.T) {
	db := setupDB(t)
	const org = 741
	// In SQLite a rolled back ID can be assigned to the next account.
	makeHold := func(tx *gorm.DB) error {
		_, _, err := CreateHoldSharded(tx, org, AccountUserCredit, "first", HoldInput{
			IdempotencyKey: "request", Amount: d("2"), RefType: "usage", RefID: "model",
		})
		return err
	}
	if err := db.Transaction(makeHold); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatal(err)
	}
	seedAccount(t, db, org+1, "8")
	if err := db.Transaction(makeHold); !errors.Is(err, ErrInsufficientBalance) {
		t.Errorf("unexpected reservation: %v", err)
	}
	available, err := OrgAvailable(db, org+1, AccountUserCredit)
	if err != nil || !available.Equal(d("8")) {
		t.Error("unrelated allocation changed")
	}
	var n int64
	if err := db.Model(&Hold{}).Count(&n).Error; err != nil || n != 0 {
		t.Errorf("holds=%d err=%v", n, err)
	}
}
