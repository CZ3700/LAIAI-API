package identity

import (
	"time"

	"github.com/shopspring/decimal"
)

// Only the latest daily, weekly and monthly buckets can still be active.
// Keep the historical total as well. The normal same-day case needs only
// one decimal addition and never allocates a separate breakdown.
type usageWindow struct {
	day   time.Time
	total decimal.Decimal
	split *usagePeriods
}

type usagePeriods struct {
	daily, weekly, monthly decimal.Decimal
}

func newUsageWindow(at time.Time, amount decimal.Decimal) usageWindow {
	y, m, d := at.In(defaultCSTZone).Date()
	return usageWindow{day: time.Date(y, m, d, 0, 0, 0, 0, defaultCSTZone), total: amount}
}

func (w usageWindow) periods() usagePeriods {
	if w.split != nil {
		return *w.split
	}
	return usagePeriods{w.total, w.total, w.total}
}

// merge never mutates its inputs. A failed flush may requeue an older,
// already merged amount after a newer day's events were recorded.
func (w usageWindow) merge(v usageWindow) usageWindow {
	if w.day.IsZero() {
		return v
	}
	if v.day.IsZero() {
		return w
	}
	if w.day.Before(v.day) {
		w, v = v, w
	}
	total := w.total.Add(v.total)
	if w.day == v.day && w.split == nil && v.split == nil {
		return usageWindow{day: w.day, total: total}
	}
	active, prior := w.periods(), v.periods()
	_, week, month := QuotaPeriodKeys(w.day, defaultCSTZone)
	_, priorWeek, priorMonth := QuotaPeriodKeys(v.day, defaultCSTZone)
	if w.day == v.day {
		active.daily = active.daily.Add(prior.daily)
	}
	if week == priorWeek {
		active.weekly = active.weekly.Add(prior.weekly)
	}
	if month == priorMonth {
		active.monthly = active.monthly.Add(prior.monthly)
	}
	return usageWindow{day: w.day, total: total, split: &active}
}
