package server

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Pause a writer exactly before the rollup INSERT. A second pool must never
// see a committed log and repair it just before that same delta is added.
func TestPGRecorderDailyVisibility(t *testing.T) {
	dsn := createIsolatedPGSchema(t)
	writer, reader := openPGTestPool(t, dsn), openPGTestPool(t, dsn)
	if _, err := migrate.Up(writer, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	signal, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	var gate sync.Once
	if err := writer.Callback().Create().Before("gorm:create").Register("test:pause_rollup", func(tx *gorm.DB) {
		if tx.Statement.Table == "usage_daily_stats" {
			gate.Do(func() { close(signal); <-resume })
		}
	}); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	rec := invocation.NewRecorder(writer, slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec.SetLocation(func() *time.Location { return time.UTC })
	defer rec.Close()
	defer release()
	rec.Record(&invocation.Invocation{RequestID: "one-committed-event", OrgID: 19, APIKeyID: 31, Model: "stat-visibility", CreatedAt: day.Add(time.Hour), Status: invocation.StatusSuccess, PromptTokens: 11, CompletionTokens: 2, CostUSD: decimal.RequireFromString("0.00000063")})
	select {
	case <-signal:
	case <-time.After(10 * time.Second):
		t.Fatal("writer never reached daily summary")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var count int64
	if err := reader.WithContext(ctx).Model(&invocation.Invocation{}).Where("request_id=?", "one-committed-event").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	written, err := invocation.SyncDailyStatsRange(ctx, reader, time.UTC, day, day.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	release()
	rec.Close()
	if count != 0 || written != 0 {
		t.Errorf("premature visibility logs=%d repair=%d", count, written)
	}
	if rec.Dropped() != 0 {
		t.Fatalf("dropped=%d", rec.Dropped())
	}
	for i := range 2 {
		var got invocation.UsageDailyStat
		if err := reader.Where("org_id = ? AND stat_date=?", 19, "2026-11-26").Take(&got).Error; err != nil {
			t.Fatal(err)
		}
		if got.RequestCount != 1 || got.SuccessCount != 1 || got.TotalTokens != 13 || got.CostUSD.StringFixed(8) != "0.00000063" {
			t.Errorf("round %d duplicate usage n=%d tokens=%d", i, got.RequestCount, got.TotalTokens)
		}
		if _, err := invocation.SyncDailyStatsRange(t.Context(), reader, time.UTC, day, day.AddDate(0, 0, 1)); err != nil {
			t.Fatal(err)
		}
	}
}

// Broken reporting must not lose successful call metadata. After the
// reporting schema recovers, rebuilding twice must still leave one event.
func TestPGRecorderDailyRepairAfterWriteFailure(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	cases := []struct{ name, disable, restore string }{
		{"unavailable", "ALTER TABLE usage_daily_stats RENAME TO offline_daily", "ALTER TABLE offline_daily RENAME TO usage_daily_stats"},
		{"rejected", "ALTER TABLE usage_daily_stats ADD CONSTRAINT daily_test_failure CHECK (org_id<>21)", "ALTER TABLE usage_daily_stats DROP CONSTRAINT daily_test_failure"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			org := uint64(20 + i)
			mediaSQL(t, db, tc.disable)
			rec := invocation.NewRecorder(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
			rec.Record(&invocation.Invocation{OrgID: org, RequestID: fmt.Sprintf("rebuild-%d", i), Model: "report-recovery", Status: invocation.StatusSuccess, CreatedAt: day.Add(3 * time.Hour)})
			rec.Close()
			mediaSQL(t, db, tc.restore)
			var n int64
			if err := db.Model(&invocation.Invocation{}).Where("org_id=?", org).Count(&n).Error; err != nil || n != 1 || rec.Dropped() != 0 {
				t.Fatalf("logs=%d dropped=%d err=%v", n, rec.Dropped(), err)
			}
			for range 2 {
				if _, err := invocation.SyncDailyStatsRange(t.Context(), db, time.UTC, day, day.AddDate(0, 0, 1)); err != nil {
					t.Fatal(err)
				}
				var stat invocation.UsageDailyStat
				if err := db.Where("org_id=?", org).Take(&stat).Error; err != nil || stat.RequestCount != 1 {
					t.Fatalf("report count=%d err=%v", stat.RequestCount, err)
				}
			}
		})
	}
}
