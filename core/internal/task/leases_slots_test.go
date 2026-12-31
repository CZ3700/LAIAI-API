package task

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestM03CollectCompletedSlots(t *testing.T) {
	for _, tc := range []struct {
		name           string
		busy, finished int
	}{
		{name: "full", busy: 16, finished: 16},
		{name: "almost all", busy: 16, finished: 14},
		{name: "three quarters", busy: 16, finished: 12},
		{name: "half ready", busy: 16, finished: 8},
		{name: "below capacity", busy: 15, finished: 12},
		{name: "small batch", busy: 5, finished: 5},
		{name: "busy", busy: 3},
		{name: "idle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				done := make(chan struct{}, 16)
				for range tc.finished {
					done <- struct{}{}
				}
				start := time.Now()
				got := waitForPollSlots(done, tc.busy)
				if got != tc.busy-tc.finished || len(done) != 0 || !time.Now().Equal(start) {
					t.Errorf("kept=%d unread=%d elapsed=%s", got, len(done), time.Since(start))
				}
			})
		})
	}
}

func TestM03CoalesceWithoutWaitingForSlowPeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{}, 16)
		go func() {
			time.Sleep(10 * time.Millisecond)
			done <- struct{}{}
			time.Sleep(time.Millisecond)
			done <- struct{}{}
		}()
		start := time.Now()
		if got := waitForPollSlots(done, 16); got != 14 || time.Since(start) != 12*time.Millisecond {
			t.Fatalf("held=%d elapsed=%s", got, time.Since(start))
		}
	})
}
