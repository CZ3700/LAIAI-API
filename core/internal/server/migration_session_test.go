package server

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/laiai/laiai-next/core/internal/migrate"
	"gorm.io/gorm"
)

func TestPGMigrationSession(t *testing.T) {
	// The statement itself must be executed by the session that holds the
	// lock. Observing a lock on a different session would miss disconnection.
	const ownsLock = `SELECT EXISTS (
		SELECT 1 FROM pg_locks WHERE locktype='advisory' AND granted
			AND pid=pg_backend_pid() AND mode='ExclusiveLock'
	)`
	files := fstest.MapFS{
		"0001_probe.sql": {Data: []byte("CREATE TABLE owner_probe AS " + ownsLock + " AS locked")},
		"0002_again.sql": {Data: []byte("INSERT INTO owner_probe " + ownsLock)},
	}
	for _, slots := range []int{2, 1} {
		name := "same-session"
		if slots == 1 {
			name = "single-slot"
		}
		t.Run(name, func(t *testing.T) {
			db := openIsolatedPGTestDB(t)
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			pool.SetMaxOpenConns(slots)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			ran, err := migrate.Up(db.WithContext(ctx), files)
			if err != nil || !slices.Equal(ran, []string{"0001_probe", "0002_again"}) {
				t.Fatalf("migration with %d slots: ran=%v error=%v", slots, ran, err)
			}
			var held int
			if err := db.Raw("SELECT count(*) FROM owner_probe WHERE locked").Scan(&held).Error; err != nil || held != 2 {
				t.Fatalf("migration statements on lock holder=%d error=%v", held, err)
			}
			if db.Statement.ConnPool != pool || pool.Stats().InUse != 0 {
				t.Fatal("caller pool or active connection changed")
			}
			checkReleased := func() {
				t.Helper()
				var held bool
				if err := db.Raw(ownsLock).Scan(&held).Error; err != nil || held {
					t.Fatalf("still holding lock=%v error=%v", held, err)
				}
			}
			checkReleased()
			bad := fstest.MapFS{
				"0003_repair.sql": {Data: []byte("INSERT INTO owner_probe VALUES (true); SELECT 1/0")},
			}
			if ran, err := migrate.Up(db.WithContext(ctx), bad); err == nil || len(ran) != 0 {
				t.Fatalf("failed file was accepted: %v %v", ran, err)
			}
			checkReleased()
			if err := db.Raw("SELECT count(*) FROM owner_probe").Scan(&held).Error; err != nil || held != 2 {
				t.Fatalf("partial file committed: rows=%d error=%v", held, err)
			}
			if ran, err := migrate.Up(db.WithContext(ctx), files); err != nil || len(ran) != 0 {
				t.Fatalf("unexpected replay: %v %v", ran, err)
			}
			checkReleased()
		})
	}

	t.Run("cancelled", func(t *testing.T) {
		db := openIsolatedPGTestDB(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if ran, err := migrate.Up(db.WithContext(ctx), files); !errors.Is(err, context.Canceled) || len(ran) != 0 {
			t.Fatalf("cancelled migration: %v %v", ran, err)
		}
		var untouched bool
		if err := db.Raw("SELECT to_regclass('schema_migrations') IS NULL").Scan(&untouched).Error; err != nil || !untouched {
			t.Fatalf("created history on cancellation: %v", err)
		}
	})

	t.Run("unlock-not-confirmed", func(t *testing.T) {
		db := openIsolatedPGTestDB(t)
		pool, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		// Only release this private migration session's own advisory locks.
		// The file has committed when cleanup finds the unexpected lock state.
		release := fstest.MapFS{
			"0001_release.sql": {Data: []byte("SELECT pg_advisory_unlock_all()")},
		}
		ran, err := migrate.Up(db.WithContext(t.Context()), release)
		if err == nil || !slices.Equal(ran, []string{"0001_release"}) {
			t.Fatalf("cleanup failed silently: %v %v", ran, err)
		}
		if pool.Stats().OpenConnections != 0 {
			t.Fatal("uncertain session was returned to the pool")
		}
		if ran, err := migrate.Up(db.WithContext(t.Context()), release); err != nil || len(ran) != 0 {
			t.Fatalf("committed file replayed on a fresh session: %v %v", ran, err)
		}
	})

	t.Run("concurrent", func(t *testing.T) {
		dsn := createIsolatedPGSchema(t)
		left, right := openPGTestPool(t, dsn), openPGTestPool(t, dsn)
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		type result struct {
			ran []string
			err error
		}
		start := make(chan struct{})
		results := make(chan result, 2)
		for _, db := range []*gorm.DB{left, right} {
			go func() {
				<-start
				ran, err := migrate.Up(db.WithContext(ctx), files)
				results <- result{ran, err}
			}()
		}
		close(start)
		a, b := <-results, <-results
		if a.err != nil || b.err != nil || min(len(a.ran), len(b.ran)) != 0 || max(len(a.ran), len(b.ran)) != 2 {
			t.Fatalf("two replicas: %v (%v), %v (%v)", a.ran, a.err, b.ran, b.err)
		}
	})
}
