package identity

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestQuotaCalendarReconcileReservation(t *testing.T) {
	for _, edge := range quotaEdges() {
		for _, cost := range []int64{0, 2, 7} {
			t.Run(edge.name+"/"+decimal.NewFromInt(cost).String(), func(t *testing.T) {
				db, k := calendarKey(t)
				old := edge.at.Add(-time.Nanosecond)
				reserve := func(at time.Time, amount int64) {
					t.Helper()
					ok, err := ReserveKeyQuotaForOrg(db, k.OrgID, k.ID, decimal.NewFromInt(amount), at)
					if err != nil || !ok {
						t.Fatal("reserve", amount, err)
					}
				}
				reserve(old, 5)
				reserve(edge.at, 3)
				_, err := ReserveKeyQuotaForOrg(db, k.OrgID, k.ID, decimal.NewFromInt(1), old)
				if !errors.Is(err, ErrQuotaPeriodAdvanced) {
					t.Fatalf("stale admission: %v", err)
				}
				delta := decimal.NewFromInt(cost - 5)
				if err := AdjustReservedKeyUsage(db, k.OrgID+1, k.ID, delta, old); !errors.Is(err, ErrKeyInvalid) {
					t.Fatalf("wrong organization accepted: %v", err)
				}
				expectCalendar(t, db, k.ID, edge.at, 8, 3, edge.week, edge.month)
				if err := AdjustReservedKeyUsage(db, k.OrgID, k.ID, delta, old); err != nil {
					t.Fatal(err)
				}
				remaining := func(before int64) int64 {
					if before == 8 {
						return 3 + cost
					}
					return 3
				}
				expectCalendar(t, db, k.ID, edge.at, 3+cost, 3, remaining(edge.week), remaining(edge.month))
			})
		}
	}
}

func TestQuotaCalendarIgnoredUpdate(t *testing.T) {
	db, k := calendarKey(t)
	at := quotaEdges()[0].at
	one := decimal.NewFromInt(1)
	ok, err := ReserveKeyQuotaForOrg(db, k.OrgID, k.ID, one, at)
	if err != nil || !ok {
		t.Fatal("initial reservation", err)
	}
	if err := db.Exec(`CREATE TRIGGER ignore_quota_delta BEFORE UPDATE OF used_amount ON api_keys BEGIN SELECT RAISE(IGNORE); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := AdjustReservedKeyUsage(db, k.OrgID, k.ID, one.Neg(), at); !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("silent non-update was confirmed: %v", err)
	}
	expectCalendar(t, db, k.ID, at, 1, 1, 1, 1)
}

func TestQuotaCalendarMergeOrder(t *testing.T) {
	// Fold the same events in different orders, including already merged
	// chunks like those returned to the queue after an interrupted flush.
	rng := rand.New(rand.NewPCG(17, 41))
	for _, edge := range quotaEdges() {
		t.Run(edge.name, func(t *testing.T) {
			list := []usageWindow{}
			var all, daily, weekly, monthly int64
			d, w, m := QuotaPeriodKeys(edge.at, nil)
			for i := 0; i < 90; i++ {
				at := edge.at.AddDate(0, 0, -i/3)
				amount := int64(i + 1)
				list = append(list, newUsageWindow(at, decimal.NewFromInt(amount)))
				all += amount
				dd, ww, mm := QuotaPeriodKeys(at, nil)
				if d == dd {
					daily += amount
				}
				if w == ww {
					weekly += amount
				}
				if m == mm {
					monthly += amount
				}
			}
			for range 40 {
				items := append([]usageWindow(nil), list...)
				for len(items) > 1 {
					end := len(items) - 1
					i := rng.IntN(len(items))
					items[i], items[end] = items[end], items[i]
					j := rng.IntN(end)
					items[j] = items[j].merge(items[end])
					items = items[:end]
				}
				sum := items[0]
				p := sum.periods()
				if !sum.day.Equal(edge.at) || !sum.total.Equal(decimal.NewFromInt(all)) ||
					!p.daily.Equal(decimal.NewFromInt(daily)) || !p.weekly.Equal(decimal.NewFromInt(weekly)) || !p.monthly.Equal(decimal.NewFromInt(monthly)) {
					t.Fatalf("order changed usage: %s %s %s %s %s", sum.day, sum.total, p.daily, p.weekly, p.monthly)
				}
			}
		})
	}
}

func TestQuotaCalendarRequeueAcrossMonth(t *testing.T) {
	db, k := calendarKey(t)
	at := time.Date(2026, 6, 30, 23, 59, 59, 0, defaultCSTZone)
	c := NewKeyUsageCoalescer(db, time.Hour, func() time.Time { return at })
	defer c.Close()
	c.Record(k.ID, decimal.NewFromInt(5))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Flush(ctx); err == nil {
		t.Fatal("canceled flush reported success")
	}
	at = at.Add(time.Second)
	c.Record(k.ID, decimal.NewFromInt(3))
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	expectCalendar(t, db, k.ID, at, 8, 3, 8, 3)
}
