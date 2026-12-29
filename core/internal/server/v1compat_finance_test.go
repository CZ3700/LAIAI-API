package server

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/shopspring/decimal"
)

func TestV1FinanceDailyStatsUseSiteCalendar(t *testing.T) {
	// At 18:00 UTC on March 31, Shanghai is already in April. The same
	// invocation is still present in the hot table after the rollup.
	for _, tc := range []struct {
		site, display                                   string
		yesterdayRequests, yesterdayCost, yesterdayPaid float64
	}{
		{"Asia/Shanghai", "UTC", 1, 1, 0},
		{"UTC", "Asia/Shanghai", 2, 3, 8},
	} {
		t.Run(tc.site, func(t *testing.T) {
			srv, db := setupRelayServer(t)
			srv.srv.now = func() time.Time { return time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC) }
			token, user, org := registerAdminWithOrg(t, srv, db, "finance-calendar@example.com", "Finance")
			cfg := fmt.Sprintf(`{"site":{"default_timezone":%q,"admin_display_timezone":%q}}`, tc.site, tc.display)
			if err := db.Exec("INSERT INTO ext_settings(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value", v1FullSettingsKey, cfg).Error; err != nil {
				t.Fatal(err)
			}
			srv.srv.invalidateSettingsCache()
			loc := srv.srv.siteLocation()
			if loc.String() != tc.site {
				t.Fatalf("site calendar = %s, want %s", loc, tc.site)
			}
			today := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)
			crossing := time.Date(2026, 3, 31, 18, 0, 0, 0, time.UTC)
			for i, at := range []time.Time{crossing.Add(-4 * time.Hour), crossing, crossing.Add(9 * time.Hour)} {
				row := invocation.Invocation{
					OrgID: org, UserID: &user, APIKeyID: 1, RequestID: fmt.Sprintf("finance-%d", i),
					Model: "calendar", Status: invocation.StatusSuccess, StatusCode: 200, PromptTokens: 7,
					CompletionTokens: 3, CostUSD: decimal.NewFromInt(1 << i), CreatedAt: at,
				}
				if err := db.Create(&row).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Exec(`INSERT INTO topup_orders (order_no, org_id, provider, amount_usd, pay_amount, pay_currency, status, trade_no, created_at, paid_at)
				VALUES ('ORD-TZ', ?, 'stripe', 8, 8, 'USD', 1, 'TR-TZ', ?, ?)`, org, crossing.Unix(), crossing.Unix()).Error; err != nil {
				t.Fatal(err)
			}

			const path = "/api/v1/finance/daily-stats"
			for _, stage := range []string{"before-rollup", "after-rollup"} {
				if stage == "after-rollup" {
					if _, err := invocation.SyncDailyStatsRange(context.Background(), db, loc, today.AddDate(0, 0, -1), today); err != nil {
						t.Fatal(err)
					}
				}
				for _, request := range []struct {
					query string
					days  int
				}{
					{"", 30},
					{"?start_date=2026-03-31&end_date=2026-04-01", 2},
					{"?start_date=2026-04-01&end_date=2026-04-01", 1},
				} {
					query, wantDays := request.query, request.days
					w, data := doWithTimezone(t, srv, http.MethodGet, path+query, token, tc.display)
					if w.Code != http.StatusOK {
						t.Fatalf("%s %s: status %d", stage, query, w.Code)
					}
					rows := data["daily_stats"].([]any)
					if len(rows) != wantDays {
						t.Fatalf("%s %s: daily rows = %d, want %d", stage, query, len(rows), wantDays)
					}
					checkDay := func(row any, date string, requests, cost, paid float64) {
						t.Helper()
						day := row.(map[string]any)
						if day["date"] != date || day["total_requests"] != requests || day["total_tokens"] != 10*requests ||
							day["system_cost_total"] != cost || day["system_recharge_total"] != paid {
							t.Errorf("%s %s: %s requests/cost/paid = %v/%v/%v, want %.0f/%.0f/%.0f", stage, query, date,
								day["total_requests"], day["system_cost_total"], day["system_recharge_total"], requests, cost, paid)
						}
					}
					checkDay(rows[len(rows)-1], "2026-04-01", 3-tc.yesterdayRequests, 7-tc.yesterdayCost, 8-tc.yesterdayPaid)
					wantRequests, wantCost := 3.0, 7.0
					if wantDays > 1 {
						checkDay(rows[len(rows)-2], "2026-03-31", tc.yesterdayRequests, tc.yesterdayCost, tc.yesterdayPaid)
					} else {
						wantRequests -= tc.yesterdayRequests
						wantCost -= tc.yesterdayCost
					}
					models := data["model_stats"].([]any)
					if len(models) != 1 || models[0].(map[string]any)["count"] != wantRequests || models[0].(map[string]any)["total_cost"] != wantCost {
						t.Errorf("%s %s: model totals = %v, want %.0f requests costing %.0f", stage, query, models, wantRequests, wantCost)
					}
				}
			}

			// The same wall-clock filter is an administrator-local timestamp on
			// transaction lists, unlike calendar-date filters in the daily report.
			if err := db.Exec(`INSERT INTO ledger_accounts (org_id, type, shard, posted_balance, held_amount)
				SELECT ?, 'user_credit', 0, 8, 0 WHERE NOT EXISTS
				(SELECT 1 FROM ledger_accounts WHERE org_id = ? AND type = 'user_credit')`, org, org).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Exec(`INSERT INTO ledger_journal (idempotency_key, account_id, kind, delta, balance_after, ref_type, ref_id, reason, created_at)
				SELECT 'credit-tz', id, 'credit', 8, 8, 'topup', 'ORD-TZ', 'online', ? FROM ledger_accounts
				WHERE org_id = ? AND type = 'user_credit' LIMIT 1`, crossing, org).Error; err != nil {
				t.Fatal(err)
			}
			for _, endpoint := range []string{"orders", "recharges"} {
				const filter = "?start_time=2026-03-31T17:59:00&end_time=2026-03-31T18:01:00"
				w, data := doWithTimezone(t, srv, http.MethodGet, "/api/v1/finance/"+endpoint+filter, token, tc.display)
				want := 0.0
				if tc.display == "UTC" {
					want = 1
				}
				if w.Code != http.StatusOK || data["total"] != want {
					t.Errorf("%s in display zone %s: status %d total %v, want %.0f", endpoint, tc.display, w.Code, data["total"], want)
				}
			}
		})
	}
}

func TestV1FinanceDailyStatsAtSiteMidnightAcrossDST(t *testing.T) {
	// An administrator in California still sees yesterday when New York's
	// report has advanced to a new day. The preceding day may be 23 or 25 h.
	for _, date := range []string{"2026-03-09", "2026-11-02"} {
		t.Run(date, func(t *testing.T) {
			srv, db := setupRelayServer(t)
			const cfg = `{"site":{"default_timezone":"America/New_York"}}`
			if err := db.Exec("INSERT INTO ext_settings(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value", v1FullSettingsKey, cfg).Error; err != nil {
				t.Fatal(err)
			}
			srv.srv.invalidateSettingsCache()
			loc := srv.srv.siteLocation()
			today, err := time.ParseInLocation(time.DateOnly, date, loc)
			if err != nil || loc.String() != "America/New_York" {
				t.Fatalf("site calendar = %s, date error = %v", loc, err)
			}
			yesterday := today.AddDate(0, 0, -1)
			srv.srv.now = func() time.Time { return today.Add(2 * time.Minute).UTC() }
			token, user, org := registerAdminWithOrg(t, srv, db, "finance-dst@example.com", "Finance")
			for i, at := range []time.Time{yesterday, today.Add(-time.Minute), today} {
				row := invocation.Invocation{
					OrgID: org, UserID: &user, RequestID: fmt.Sprintf("dst-%d", i),
					Model: "calendar", Status: invocation.StatusSuccess, StatusCode: 200, CreatedAt: at.UTC(),
				}
				if err := db.Create(&row).Error; err != nil {
					t.Fatal(err)
				}
			}
			for _, stage := range []string{"before-rollup", "after-rollup"} {
				if stage == "after-rollup" {
					if _, err := invocation.SyncDailyStatsRange(context.Background(), db, loc, yesterday, today); err != nil {
						t.Fatal(err)
					}
				}
				w, data := doWithTimezone(t, srv, http.MethodGet, "/api/v1/finance/daily-stats", token, "America/Los_Angeles")
				if w.Code != http.StatusOK {
					t.Fatalf("%s: status %d", stage, w.Code)
				}
				rows := data["daily_stats"].([]any)
				if len(rows) != 30 {
					t.Fatalf("%s: dates = %d, want 30", stage, len(rows))
				}
				prev, last := rows[28].(map[string]any), rows[29].(map[string]any)
				if prev["date"] != yesterday.Format(time.DateOnly) || prev["total_requests"] != float64(2) ||
					last["date"] != date || last["total_requests"] != float64(1) {
					t.Errorf("%s: got %v=%v, %v=%v at site midnight", stage, prev["date"], prev["total_requests"], last["date"], last["total_requests"])
				}
			}
		})
	}
}
