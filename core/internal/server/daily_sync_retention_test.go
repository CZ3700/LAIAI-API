package server

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func TestDailyRecoveryScopes(t *testing.T) {
	_, db := setupRelayServer(t)
	checkDailyRecovery(t, db)
}

func TestPGDailyRecoveryScopes(t *testing.T) {
	if os.Getenv("LAIAI_PG_TEST_DSN") == "" {
		t.Skip("isolated PostgreSQL required")
	}
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	checkDailyRecovery(t, db)
}

// Retention can remove an error after it contributed to a daily rollup.
// New traffic in another group cannot prove those logs are complete.
// Also cover the original (date, org, model) rows carried through 0014.
func checkDailyRecovery(t *testing.T, db *gorm.DB) {
	const model = "daily-scope"
	start := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	for i, tc := range []struct {
		name        string
		oldOrg      uint64
		oldKey      uint64
		oldCount    int64
		oldFailures int64
		sourceCount int64
		sourceKey   uint64
		replace     bool
		writeCount  int64
	}{
		{"other-tenant-same-day-count", 8, 15, 2, 2, 2, 31, false, 1},
		{"other-tenant-fewer-logs", 8, 15, 4, 4, 1, 31, false, 1},
		{"other-key-same-model", 7, 15, 2, 2, 3, 31, false, 1},
		{"same-key-missing-error", 7, 31, 2, 1, 2, 31, false, 0},
		{"same-key-more-successes", 7, 31, 1, 0, 3, 31, true, 1},
		{"legacy-incomplete", 7, 0, 2, 1, 1, 31, false, 0},
		{"legacy-equal-size-missing-error", 7, 0, 2, 1, 2, 31, false, 0},
		{"legacy-complete", 7, 0, 2, 0, 2, 31, true, 1},
		{"legacy-independent-tenant", 8, 0, 1, 1, 2, 31, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			day := start.AddDate(0, 0, i)
			date := day.Format("2006-01-02")
			old := invocation.UsageDailyStat{
				StatDate: date, Model: model, OrgID: tc.oldOrg, APIKeyID: tc.oldKey,
				RequestCount: tc.oldCount, SuccessCount: tc.oldCount - tc.oldFailures,
				FailCount: tc.oldFailures, CostUSD: decimal.NewFromInt(tc.oldCount - tc.oldFailures),
			}
			if tc.oldKey != 0 {
				old.ActionType = invocation.ActionTypeFor(invocation.ModalityChat, "")
			}
			if err := db.Create(&old).Error; err != nil {
				t.Fatal(err)
			}
			for j := range tc.sourceCount {
				row := invocation.Invocation{
					OrgID: 7, APIKeyID: tc.sourceKey, Model: model, Modality: invocation.ModalityChat,
					Status: invocation.StatusSuccess, CostUSD: decimal.NewFromInt(1),
					RequestID: fmt.Sprintf("recover-%d-%d", i, j), CreatedAt: day.Add(time.Hour),
				}
				if err := db.Create(&row).Error; err != nil {
					t.Fatal(err)
				}
			}
			for round := range 2 {
				n, err := invocation.SyncDailyStatsRange(t.Context(), db, time.UTC, day, day.AddDate(0, 0, 1))
				if err != nil {
					t.Fatal(err)
				}
				if n != tc.writeCount {
					t.Errorf("round %d reported %d rows, want %d", round, n, tc.writeCount)
				}
				var rows []invocation.UsageDailyStat
				if err := db.Where("stat_date = ?", date).Find(&rows).Error; err != nil {
					t.Fatal(err)
				}
				var retained, rebuilt int
				for _, row := range rows {
					switch {
					case !tc.replace && row.ID == old.ID && row.RequestCount == old.RequestCount &&
						row.OrgID == old.OrgID && row.APIKeyID == old.APIKeyID && row.ActionType == old.ActionType &&
						row.FailCount == old.FailCount && row.SuccessCount == old.SuccessCount && row.CostUSD.Equal(old.CostUSD):
						retained++
					case row.OrgID == 7 && row.APIKeyID == tc.sourceKey && row.Model == model &&
						row.RequestCount == tc.sourceCount && row.SuccessCount == tc.sourceCount &&
						row.FailCount == 0 && row.ActionType == invocation.ActionTypeFor(invocation.ModalityChat, "") &&
						row.CostUSD.Equal(decimal.NewFromInt(tc.sourceCount)):
						rebuilt++
					default:
						t.Fatalf("unexpected rollup in round %d", round)
					}
				}
				wantOld := 1
				if tc.replace {
					wantOld = 0
				}
				if retained != wantOld || rebuilt != int(tc.writeCount) {
					t.Fatalf("round %d retained=%d rebuilt=%d, want %d/%d", round, retained, rebuilt, wantOld, tc.writeCount)
				}
			}
		})
	}

	for i, mode := range []string{"missing-key", "complete", "lost-cost", "lost-tokens"} {
		t.Run("mixed-"+mode, func(t *testing.T) {
			day := start.AddDate(0, 0, 12+i)
			date := day.Format("2006-01-02")
			legacy := invocation.UsageDailyStat{StatDate: date, OrgID: 9, Model: model, RequestCount: 1, SuccessCount: 1}
			detail := legacy
			detail.APIKeyID = 22
			detail.ActionType = invocation.ActionTypeFor(invocation.ModalityChat, "")
			detail.CostUSD = decimal.RequireFromString("0.00000001")
			detail.PromptTokens = 1
			detail.TotalTokens = 1
			if err := db.Create(&[]invocation.UsageDailyStat{legacy, detail}).Error; err != nil {
				t.Fatal(err)
			}
			for j := range 2 {
				key := uint64(18)
				if j == 1 && mode != "missing-key" {
					key = 22
				}
				row := invocation.Invocation{
					OrgID: 9, APIKeyID: key, Model: model, Modality: invocation.ModalityChat,
					Status: invocation.StatusSuccess, CostUSD: decimal.NewFromInt(2),
					RequestID: fmt.Sprintf("mixed-recover-%d-%d", i, j), CreatedAt: day.Add(time.Hour),
					PromptTokens: 2,
				}
				if mode == "lost-cost" && j == 1 {
					row.CostUSD = decimal.Zero
				}
				if mode == "lost-tokens" && j == 1 {
					row.PromptTokens = 0
				}
				if err := db.Create(&row).Error; err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				n, err := invocation.SyncDailyStatsRange(t.Context(), db, time.UTC, day, day.AddDate(0, 0, 1))
				if err != nil {
					t.Fatal(err)
				}
				var rows []invocation.UsageDailyStat
				if err := db.Where("stat_date = ?", date).Order("api_key_id").Find(&rows).Error; err != nil || len(rows) != 2 {
					t.Fatalf("mixed rows=%d error=%v", len(rows), err)
				}
				if mode == "complete" {
					if n != 2 || rows[0].APIKeyID != 18 || rows[1].APIKeyID != 22 ||
						!rows[0].CostUSD.Add(rows[1].CostUSD).Equal(decimal.NewFromInt(4)) {
						t.Fatal("complete old and new groups did not converge")
					}
				} else if n != 0 || rows[0].APIKeyID != 0 || rows[1].APIKeyID != 22 ||
					!rows[1].CostUSD.Equal(detail.CostUSD) || rows[1].PromptTokens != 1 {
					t.Fatalf("incomplete mixed group was replaced, n=%d", n)
				}
			}
		})
	}
}
