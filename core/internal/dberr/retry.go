package dberr

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const maxRejectedAttempts = 5

// RetryRejected retries only an atomic PostgreSQL write that the server
// explicitly rejected. The callback must not perform any external effects,
// use multiple transactions, or share mutable state between failed attempts.
func RetryRejected(db *gorm.DB, write func() error) error {
	if db.Dialector.Name() != "postgres" {
		return write()
	}
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return write()
	}
	return retryRejected(db.Statement.Context, write, func(upper time.Duration) time.Duration {
		return upper/2 + rand.N(upper/2)
	})
}

// RetryTransaction starts a fresh transaction after rollback. Do not sleep
// while holding a connection or retry one statement inside an aborted tx.
func RetryTransaction(db *gorm.DB, body func(*gorm.DB) error) error {
	return RetryRejected(db, func() error { return db.Transaction(body) })
}

func retryRejected(ctx context.Context, write func() error, delay func(time.Duration) time.Duration) error {
	limits := [maxRejectedAttempts - 1]time.Duration{40 * time.Millisecond, 120 * time.Millisecond, 360 * time.Millisecond, 1080 * time.Millisecond}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := write()
		if err == nil || attempt == len(limits) || !knownRejection(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay(limits[attempt])):
		}
	}
}

func knownRejection(err error) bool {
	switch rejectionCode(err) {
	case "53300", "57P03": // too many connections or server not ready
		return true
	case "40001", "40P01", "55P03": // serialization, deadlock, lock unavailable
		return true
	}
	return false
}

func rejectionCode(err error) string {
	// A connection reset, a lost commit response or a combined error is
	// ambiguous. Do not infer a rollback from error text or one joined cause.
	for ; err != nil; err = errors.Unwrap(err) {
		if pg, ok := err.(*pgconn.PgError); ok && pg != nil {
			return pg.Code
		}
	}
	return ""
}
