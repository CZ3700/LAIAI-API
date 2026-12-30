package server

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func TestPGUsageConcurrentAccountOpen(t *testing.T) {
	f := usageAccount(t)
	const workers = 8
	ready := make(chan struct{}, workers)
	proceed := make(chan struct{})
	name := "test:concurrent_account_open"
	if err := f.db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "ledger_accounts" {
			ready <- struct{}{}
			<-proceed
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer f.db.Callback().Create().Remove(name)
	rows := make([]uint64, workers)
	failures := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			failures[i] = f.db.Transaction(func(tx *gorm.DB) error {
				a, err := ledger.EnsureAccount(tx, 130, ledger.AccountUserCredit)
				if err == nil {
					rows[i] = a.ID
				}
				return err
			})
		})
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for range workers {
		select {
		case <-ready:
		case <-timer.C:
			close(proceed)
			wg.Wait()
			t.Fatal("concurrent writers did not reach the same creation boundary")
		}
	}
	close(proceed)
	wg.Wait()
	for i, err := range failures {
		if err != nil || rows[i] == 0 || rows[i] != rows[0] {
			t.Fatalf("inconsistent account %v errors %v", rows, failures)
		}
	}
	var n int64
	if err := f.db.Model(&ledger.Account{}).Where("org_id=?", 130).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("new accounts=%d err=%v", n, err)
	}
}

// An account created by the first request can disappear on rollback.
// A different pool may then fund the same shard under another row ID.
func TestPGUsageReservationAfterRollback(t *testing.T) {
	for _, shards := range []int{1, 2} {
		t.Run(fmt.Sprintf("shards=%d", shards), func(t *testing.T) {
			dsn := createIsolatedPGSchema(t)
			db, peer := openPGTestPool(t, dsn), openPGTestPool(t, dsn)
			if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
				t.Fatal(err)
			}
			const org = 120
			mediaSQL(t, db, `INSERT INTO organizations(id,slug,name,credit_shards) VALUES(120,'usage-cache','Usage',?)`, shards)
			hold := func(key string) (*ledger.Hold, bool, error) {
				t.Helper()
				var row *ledger.Hold
				var replay bool
				err := db.Transaction(func(tx *gorm.DB) error {
					var err error
					row, replay, err = ledger.CreateHoldSharded(tx, org, ledger.AccountUserCredit, "fixed", ledger.HoldInput{
						IdempotencyKey: key, Amount: decimal.NewFromInt(5), RefType: "usage", RefID: "model",
					})
					return err
				})
				return row, replay, err
			}
			for i := 0; i < 3; i++ {
				h, replay, err := hold("empty")
				if !errors.Is(err, ledger.ErrInsufficientBalance) || replay || h != nil {
					t.Errorf("unfunded attempt %d got hold=%v replay=%t err=%v", i+1, h != nil, replay, err)
				}
			}
			var count int64
			if err := peer.Model(&ledger.Hold{}).Count(&count).Error; err != nil || count != 0 {
				t.Errorf("unexpected holds=%d error=%v", count, err)
			}
			var account uint64
			err := peer.Transaction(func(tx *gorm.DB) error {
				a, err := ledger.EnsureAccount(tx, org, ledger.AccountUserCredit)
				if err != nil {
					return err
				}
				account = a.ID
				_, _, err = ledger.Post(tx, ledger.PostInput{AccountID: account, IdempotencyKey: "peer-credit", Kind: ledger.KindCredit, Delta: decimal.NewFromInt(10)})
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			h, replay, err := hold("funded")
			if err != nil || h == nil || h.AccountID != account || replay {
				t.Fatalf("new reservation misbound after credit; replay=%t err=%v", replay, err)
			}
			h2, replay, err := hold("funded")
			if err != nil || !replay || h2 == nil || h2.ID != h.ID || h2.AccountID != account {
				t.Fatal("wrong replay")
			}
			available, err := ledger.OrgAvailable(peer, org, ledger.AccountUserCredit)
			if err != nil || !available.Equal(decimal.NewFromInt(5)) {
				t.Fatal("reservation not applied exactly once")
			}
			if err := db.Transaction(func(tx *gorm.DB) error {
				_, err := ledger.SettleHoldExact(tx, h.ID, decimal.NewFromInt(2), "usage", "model", "fixture")
				return err
			}); err != nil {
				t.Fatal(err)
			}
			posted, held, err := ledger.OrgBalances(peer, org, ledger.AccountUserCredit)
			if err != nil || !posted.Equal(decimal.NewFromInt(8)) || !held.IsZero() {
				t.Fatal("settlement mismatch")
			}
			if d, err := ledger.CheckDrift(peer); err != nil || len(d) > 0 {
				t.Fatalf("drift=%d err=%v", len(d), err)
			}
		})
	}
}
