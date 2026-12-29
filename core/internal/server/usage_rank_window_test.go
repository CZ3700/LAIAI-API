package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func TestRelayUsageRankWindows(t *testing.T) {
	testUsageWindows(t, setupRelayServer)
}

func TestPGRelayUsageRankWindows(t *testing.T) {
	if os.Getenv("LAIAI_PG_TEST_DSN") == "" {
		t.Skip("isolated PostgreSQL required")
	}
	testUsageWindows(t, func(t *testing.T) (*gin999, *gorm.DB) {
		db := openIsolatedPGTestDB(t)
		if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
			t.Fatal(err)
		}
		return mediaServer(t, db, "admin"), db
	})
}

// Include both a rollup and its source records. The rank must choose one
// source per local day regardless of the process or database time zone.
func testUsageWindows(t *testing.T, setup func(*testing.T) (*gin999, *gorm.DB)) {
	for _, tc := range []struct {
		zone  string
		day   string
		hours int
	}{
		{"Asia/Shanghai", "2026-12-28", 24},
		{"Asia/Shanghai", "2027-01-01", 24},
		{"America/New_York", "2026-03-08", 23},
		{"America/New_York", "2026-11-01", 25},
		{"UTC", "2026-04-15", 24},
	} {
		t.Run(tc.zone+"/"+tc.day, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			day, err := time.ParseInLocation("2006-01-02", tc.day, loc)
			if err != nil {
				t.Fatal(err)
			}
			next := day.AddDate(0, 0, 1)
			if next.Sub(day) != time.Duration(tc.hours)*time.Hour {
				t.Fatal("calendar fixture")
			}
			srv, db := setup(t)
			now := day.Add(12 * time.Minute)
			srv.srv.now = func() time.Time { return now.UTC() }
			cfg := fmt.Sprintf(`{"site":{"default_timezone":%q}}`, tc.zone)
			if err := db.Exec("INSERT INTO ext_settings(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value", v1FullSettingsKey, cfg).Error; err != nil {
				t.Fatal(err)
			}
			srv.srv.invalidateSettingsCache()
			if srv.srv.siteLocation().String() != tc.zone {
				t.Fatal("fixture zone")
			}

			previous := day.AddDate(0, 0, -1)
			if err := db.Exec(`INSERT INTO usage_daily_stats(stat_date,org_id,user_id,model,cost_usd) VALUES
				(?,1,1,'rank',5),(?,2,2,'rank',128)`, previous.Format("2006-01-02"), tc.day).Error; err != nil {
				t.Fatal(err)
			}
			for i, at := range []time.Time{day.Add(-time.Millisecond), day, day.Add(time.Minute), next} {
				user := []uint64{1, 2, 2, 3}[i]
				row := invocation.Invocation{OrgID: user, UserID: &user, Model: "rank", Status: invocation.StatusSuccess,
					RequestID: fmt.Sprintf("window-%d", i), CreatedAt: at.UTC(),
					CostUSD: decimal.NewFromInt([]int64{64, 3, 4, 256}[i])}
				if err := db.Create(&row).Error; err != nil {
					t.Fatal(err)
				}
			}
			query := func(params string) map[string][]analyticsRankItem {
				t.Helper()
				w := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(w)
				ctx.Request = httptest.NewRequest("GET", "/api/v1/users/analytics?"+params, nil)
				srv.srv.v1AdminUserAnalytics(ctx)
				if w.Code != 200 {
					t.Fatal(w.Code)
				}
				var data map[string]json.RawMessage
				if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
					t.Fatal(err)
				}
				out := map[string][]analyticsRankItem{}
				for _, key := range []string{"daily_consumption_rank", "monthly_consumption_rank", "model_consumption_rank", "model_user_rank"} {
					var values []analyticsRankItem
					if err := json.Unmarshal(data[key], &values); err != nil || values == nil {
						t.Fatalf("missing %s", key)
					}
					out[key] = values
				}
				return out
			}
			check := func(result map[string][]analyticsRankItem, key string, expected ...float64) {
				t.Helper()
				items := result[key]
				if len(items) != len(expected) {
					t.Errorf("%s expected %v, got %v", key, expected, items)
					return
				}
				for i, v := range expected {
					if items[i].Amount != v || (key == "model_consumption_rank" || key == "model_user_rank") && items[i].Name != "rank" {
						t.Errorf("%s[%d] expected %v got %v", key, i, v, items[i])
					}
				}
			}
			today := query("model_range=today&model_user_range=today")
			check(today, "daily_consumption_rank", 7)
			check(today, "model_consumption_rank", 7)
			check(today, "model_user_rank", 1)
			month := query("")
			check(month, "model_user_rank", 2)
			if day.Day() == 1 {
				check(month, "model_consumption_rank", 7)
				check(month, "monthly_consumption_rank", 7)
				past := query("month=" + previous.Format("2006-01"))
				check(past, "model_consumption_rank", 5)
				check(past, "monthly_consumption_rank", 5)
			} else {
				check(month, "model_consumption_rank", 12)
				check(month, "monthly_consumption_rank", 7, 5)
			}
			future := query("month=" + day.AddDate(0, 1, 0).Format("2006-01"))
			check(future, "model_consumption_rank")
			check(future, "monthly_consumption_rank")
			for _, mode := range []string{"30d", "all"} {
				check(query("model_range="+mode), "model_consumption_rank", 12)
			}
		})
	}
}
