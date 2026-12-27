package task

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestM03CollectCompletedSlots(t *testing.T) {
	for _, tc := range []struct{ busy, finished int }{{16, 16}, {16, 14}, {16, 12}, {15, 12}, {5, 5}, {3, 0}, {0, 0}} {
		synctest.Test(t, func(t *testing.T) {
			done := make(chan struct{}, 16)
			for range tc.finished {
				done <- struct{}{}
			}
			start := time.Now()
			got := waitForPollSlots(done, tc.busy)
			if got != tc.busy-tc.finished || len(done) != 0 || !time.Now().Equal(start) {
				t.Errorf("busy=%d ready=%d: kept=%d unread=%d elapsed=%s", tc.busy, tc.finished, got, len(done), time.Since(start))
			}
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
