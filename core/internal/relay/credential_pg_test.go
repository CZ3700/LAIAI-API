package relay

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/dbopen"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Each gateway has its own connection pool and singleflight group. The
// election may coordinate only through the isolated PostgreSQL schema.
func credentialTestPools(t *testing.T) (*gorm.DB, *gorm.DB) {
	t.Helper()
	dsn := os.Getenv("LAIAI_PG_TEST_DSN")
	if dsn == "" {
		t.Skip("LAIAI_PG_TEST_DSN not set")
	}
	open := func(dsn string) *gorm.DB {
		t.Helper()
		db, err := dbopen.Open(dsn, &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatal("cannot open isolated PostgreSQL test connection")
		}
		pool, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pool.Close() })
		return db
	}
	admin := open(dsn)
	schema := fmt.Sprintf("laiai_lease_test_%d_%d", os.Getpid(), time.Now().UnixNano())
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error })
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	dsn += sep + "search_path=" + schema
	first, second := open(dsn), open(dsn)
	if _, err := migrate.Up(first, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	return first, second
}

func TestPGCredentialRefreshLease(t *testing.T) {
	first, second := credentialTestPools(t)
	kr, err := crypto.NewKeyring("test:"+base64.StdEncoding.EncodeToString(make([]byte, 32)), "test")
	if err != nil {
		t.Fatal(err)
	}
	a, b := NewCredentialManager(first, kr), NewCredentialManager(second, kr)
	clock := &atomic.Int64{}
	clock.Store(1950000000)
	a.now = func() time.Time { return time.Unix(clock.Load(), 0) }
	b.now = a.now
	exerciseLeaseElection(t, a, b, clock)
}
