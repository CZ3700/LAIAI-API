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
	}
	var n int64
	if err := db.Model(&Hold{}).Count(&n).Error; err != nil || n != 0 {
		t.Errorf("holds=%d err=%v", n, err)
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
