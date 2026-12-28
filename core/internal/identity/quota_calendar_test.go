package identity

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type calendarEdge struct {
	name        string
	at          time.Time
	week, month int64
}

func quotaEdges() []calendarEdge {
	// Values are for 5 before midnight and 3 at or after it. Weeks begin Sunday.
	return []calendarEdge{
		{"day", time.Date(2026, 6, 3, 0, 0, 0, 0, defaultCSTZone), 8, 8},
		{"week", time.Date(2026, 6, 7, 0, 0, 0, 0, defaultCSTZone), 3, 8},
		{"month", time.Date(2026, 7, 1, 0, 0, 0, 0, defaultCSTZone), 8, 3},
		{"year", time.Date(2027, 1, 1, 0, 0, 0, 0, defaultCSTZone), 3, 3},
	}
}

func calendarKey(t *testing.T) (*gorm.DB, *APIKey) {
	t.Helper()
	db := setupDB(t)
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	if err := db.Exec("INSERT INTO organizations (id, slug, name, kind, status) VALUES (1,'calendar','calendar',0,1)").Error; err != nil {
		t.Fatal(err)
	}
	_, k, err := IssueKey(db, IssueKeyInput{OrgID: 1, Name: "calendar"})
	if err != nil {
		t.Fatal(err)
	}
	return db, k
}

func expectCalendar(t *testing.T, db *gorm.DB, id uint64, at time.Time, all, day, week, month int64) {
	t.Helper()
	var k APIKey
	if err := db.Take(&k, id).Error; err != nil {
		t.Fatal(err)
	}
	d, w, m := QuotaPeriodKeys(at, nil)
	if k.LastResetDay != d || k.LastResetWeek != w || k.LastResetMonth != m ||
		!k.UsedAmount.Equal(decimal.NewFromInt(all)) || !k.DailyQuotaUsed.Equal(decimal.NewFromInt(day)) ||
		!k.WeeklyQuotaUsed.Equal(decimal.NewFromInt(week)) || !k.MonthlyQuotaUsed.Equal(decimal.NewFromInt(month)) {
		t.Fatalf("got %s %s %s and %s/%s/%s/%s; want %s %s %s and %d/%d/%d/%d", k.LastResetDay, k.LastResetWeek, k.LastResetMonth, k.UsedAmount, k.DailyQuotaUsed, k.WeeklyQuotaUsed, k.MonthlyQuotaUsed, d, w, m, all, day, week, month)
	}
}

func TestQuotaCalendarLateAdmission(t *testing.T) {
	for _, edge := range quotaEdges() {
		t.Run(edge.name, func(t *testing.T) {
			db, k := calendarKey(t)
			ok, err := ReserveKeyQuotaForOrg(db, k.OrgID, k.ID, decimal.NewFromInt(3), edge.at)
			if !ok || err != nil {
				t.Fatal("initial reservation", err)
			}
			ok, err = ReserveKeyQuotaForOrg(db, k.OrgID, k.ID, decimal.NewFromInt(5), edge.at.Add(-time.Nanosecond))
			if ok || err == nil {
				t.Errorf("stale reservation was not distinguished from an ordinary refusal, ok=%t err=%v", ok, err)
			}
			expectCalendar(t, db, k.ID, edge.at, 3, 3, 3, 3)
		})
	}
}

func TestQuotaCalendarSingleAndCoalesced(t *testing.T) {
	for _, edge := range quotaEdges() {
		for _, mode := range []string{"single", "coalesced"} {
			for _, order := range []string{"earlier-first", "later-first"} {
				t.Run(edge.name+"/"+mode+"/"+order, func(t *testing.T) {
					db, k := calendarKey(t)
					at := edge.at
					c := NewKeyUsageCoalescer(db, time.Hour, func() time.Time { return at })
					defer c.Close()
					writes := [2]int64{5, 3}
					if order == "later-first" {
						writes = [2]int64{3, 5}
					}
					for _, amount := range writes {
						at = edge.at
						if amount == 5 {
							at = edge.at.Add(-time.Nanosecond)
						}
						delta := decimal.NewFromInt(amount)
						if mode == "single" {
							if err := RecordUnlimitedKeyUsage(db, k.ID, delta, at); err != nil {
								t.Fatal(err)
							}
						} else {
							c.Record(k.ID, delta)
						}
					}
					// No subsequent event is allowed to move existing usage to flush day.
					at = edge.at.AddDate(0, 0, 2)
					if err := c.Flush(t.Context()); err != nil {
						t.Fatal(err)
					}
					expectCalendar(t, db, k.ID, edge.at, 8, 3, edge.week, edge.month)
				})
			}
		}
	}
}
