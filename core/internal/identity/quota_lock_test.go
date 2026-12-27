package identity

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestLockKeyQuotaForOrg(t *testing.T) {
	db := keyPurgeDB(t)
	if locked, err := LockKeyQuotaForOrg(db, 10, 1); locked || !errors.Is(err, ErrKeyInvalid) {
		t.Errorf("no transaction: locked=%t err=%v", locked, err)
	}

	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	for _, tc := range []struct {
		name     string
		q        *gorm.DB
		org, key uint64
		locked   bool
		err      error
	}{
		{"nil", nil, 10, 1, false, ErrKeyInvalid},
		{"dry run", tx.Session(&gorm.Session{DryRun: true}), 10, 1, false, ErrKeyInvalid},
		{"empty org", tx, 0, 1, false, ErrKeyInvalid},
		{"empty key", tx, 10, 0, false, ErrKeyInvalid},
		{"active", tx, 10, 2, true, nil},
		{"revoked", tx, 10, 1, true, nil},
		{"deleted", tx, 10, 99, false, nil},
		{"other tenant", tx, 10, 3, false, ErrKeyInvalid},
		{"prior query", tx.Table("wrong_table").Where("id=99"), 10, 2, true, nil},
	} {
		if locked, err := LockKeyQuotaForOrg(tc.q, tc.org, tc.key); locked != tc.locked || !errors.Is(err, tc.err) {
			t.Errorf("%s: locked=%t err=%v", tc.name, locked, err)
		}
	}
}
