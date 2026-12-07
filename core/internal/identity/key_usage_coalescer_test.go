package identity

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestUnlimitedKeyUsageCoalescerConcurrency(t *testing.T) {
	db := setupDB(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)

	if err := db.Exec(`INSERT INTO organizations (id, slug, name, kind, status) VALUES (1, 'coalesce-org', 'Coalesce Org', 0, 1)`).Error; err != nil {
		t.Fatal(err)
	}
	_, key, err := IssueKey(db, IssueKeyInput{
		OrgID: 1,
		Name:  "unlimited-key",
	})
	if err != nil {
		t.Fatalf("IssueKey: %v", err)
	}

	fixedNow := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	coalescer := NewKeyUsageCoalescer(db, 10*time.Millisecond, func() time.Time { return fixedNow })
	defer coalescer.Close()

	const workers = 50
	const perWorkerOps = 20
	delta := decimal.RequireFromString("0.0125")

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for range perWorkerOps {
				coalescer.Record(key.ID, delta)
			}
		}()
	}
	wg.Wait()

	if err := coalescer.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	var refreshed APIKey
	if err := db.Where("id = ?", key.ID).Take(&refreshed).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}

	want := delta.Mul(decimal.NewFromInt(workers * perWorkerOps))
	if !refreshed.UsedAmount.Equal(want) {
		t.Fatalf("used_amount = %s, want %s", refreshed.UsedAmount.String(), want.String())
	}
	if !refreshed.DailyQuotaUsed.Equal(want) {
		t.Fatalf("daily_quota_used = %s, want %s", refreshed.DailyQuotaUsed.String(), want.String())
	}
	if !refreshed.WeeklyQuotaUsed.Equal(want) {
		t.Fatalf("weekly_quota_used = %s, want %s", refreshed.WeeklyQuotaUsed.String(), want.String())
	}
	if !refreshed.MonthlyQuotaUsed.Equal(want) {
		t.Fatalf("monthly_quota_used = %s, want %s", refreshed.MonthlyQuotaUsed.String(), want.String())
	}
}
