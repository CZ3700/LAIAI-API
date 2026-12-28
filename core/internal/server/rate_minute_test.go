package server

import (
	"testing"
	"testing/synctest"
	"time"
)

// Fixed-window HTTP assertions need a single minute, including the time
// spent waiting for the first invocation log. Align before any request.
// Neither Redis, PostgreSQL nor the gateway has its clock changed.
func beginRateMinute(t *testing.T) {
	t.Helper()
	for {
		now := time.Now()
		left := now.Truncate(time.Minute).Add(time.Minute).Sub(now)
		if left >= 2*time.Second {
			return
		}
		select {
		case <-time.After(left):
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
}

func TestRateMinuteStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		edge := time.Now().Truncate(time.Minute).Add(2 * time.Minute)
		time.Sleep(time.Until(edge.Add(-2 * time.Second)))
		start := time.Now()
		beginRateMinute(t)
		if time.Now() != start {
			t.Fatal("waited with two seconds still available")
		}
		time.Sleep(time.Nanosecond)
		beginRateMinute(t)
		if !time.Now().Equal(edge) {
			t.Fatalf("expected next minute, offset %v", time.Since(edge))
		}
		beginRateMinute(t)
		if !time.Now().Equal(edge) {
			t.Fatal("waited at an open window")
		}
	})
}
