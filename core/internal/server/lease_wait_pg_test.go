package server

import (
	"context"
	"testing"
	"time"

	"gorm.io/gorm"
)

// Hold exactly one unchanged row, wait for a blocked backend, then release
// on either side of its time limit. The query returns the remaining window
// in milliseconds using the database clock. Sleeps alone cannot prove order.
func holdWriterUntil(t *testing.T, ctx context.Context, db *gorm.DB, remainingQuery, id string, expire bool, release func(), done <-chan int) {
	t.Helper()
	lock := db.WithContext(ctx).Begin()
	if lock.Error != nil {
		t.Fatal(lock.Error)
	}
	defer lock.Rollback()
	var remaining int64
	if err := lock.Raw(remainingQuery+" FOR UPDATE", id).Row().Scan(&remaining); err != nil || remaining <= 0 {
		t.Fatalf("row lock before expiry: remaining=%d error=%v", remaining, err)
	}
	release()
	const blocked = `SELECT EXISTS(SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`
	for {
		var waiting bool
		if err := lock.Raw(blocked).Row().Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case <-done:
			t.Fatal("writer did not wait for the row")
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	until := func() int64 {
		t.Helper()
		var ms int64
		if err := lock.Raw(remainingQuery, id).Row().Scan(&ms); err != nil {
			t.Fatal(err)
		}
		return ms
	}
	remaining = until()
	if remaining <= 0 {
		t.Fatal("writer reached lock too late")
	}
	if expire {
		select {
		case <-time.After(time.Duration(remaining+10) * time.Millisecond):
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-done:
			t.Fatal("write escaped lock")
		}
		if until() > 0 {
			t.Fatal("released row before expiry")
		}
	}
	if err := lock.Rollback().Error; err != nil {
		t.Fatal(err)
	}
}
