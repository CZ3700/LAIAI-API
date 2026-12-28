package identity

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// LockKeyQuotaForOrg locks the key before the caller touches ledger rows.
// The transaction may still settle an old hold after a physical key deletion.
// A revoked key can also owe usage, but a key in another org is never valid.
func LockKeyQuotaForOrg(tx *gorm.DB, orgID, keyID uint64) (bool, error) {
	if tx == nil || tx.Config == nil || tx.Statement == nil || tx.DryRun || orgID == 0 || keyID == 0 {
		return false, ErrKeyInvalid
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return false, ErrKeyInvalid
	}
	// Do not inherit a table or filters from the caller's preceding query.
	tx = tx.Session(&gorm.Session{NewDB: true})
	q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
		Where("id = ? AND org_id = ?", keyID, orgID).Find(&APIKey{})
	if q.Error != nil || q.RowsAffected == 1 {
		return q.RowsAffected == 1, q.Error
	}

	// Only distinguish deletion from an ownership conflict. Never fetch a
	// different organization's key or attempt to update a missing row by ID.
	var exists bool
	if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = ?)", keyID).Scan(&exists).Error; err != nil {
		return false, err
	}
	if exists {
		return false, ErrKeyInvalid
	}
	return false, nil
}
