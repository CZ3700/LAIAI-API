package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

// When the gateway and worker run in separate processes, a newly due task
// cannot count on an in-process wake-up. Model the whole post-scan gap.
func TestTaskLoopFirstPollAfterIdle(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		var scans int
		probe := func(context.Context) bool { return true }
		runTaskLoop(ctx, nil, probe, func(context.Context) {
			scans++
			if scans == 2 {
				cancel()
			}
		})
		if delay := time.Since(start); delay != 250*time.Millisecond {
			t.Fatalf("newly due job waited %v for the worker after the empty scan", delay)
		}
	})
}

func TestTaskLoopMaintenanceAndWake(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		probe      bool
		wantProbes int
	}{
		{name: "no work", probe: true, wantProbes: 6},
		{name: "delivery and legacy scans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				wake := make(chan struct{}, 1)
				start := time.Now()
				var probes int
				var hint func(context.Context) bool
				if tc.probe {
					hint = func(context.Context) bool {
						probes++
						return false
					}
				}
				time.AfterFunc(425*time.Millisecond, func() { wake <- struct{}{} })
				want := []time.Duration{0, 425 * time.Millisecond, time.Second, 2 * time.Second}
				var scans int
				runTaskLoop(ctx, wake, hint, func(context.Context) {
					if d := time.Since(start); d != want[scans] {
						t.Fatalf("scan %d ran at %v, want %v", scans, d, want[scans])
					}
					scans++
					if scans == len(want) {
						cancel()
					}
				})
				if scans != len(want) || probes != tc.wantProbes {
					t.Fatalf("scans=%d, probes=%d", scans, probes)
				}
			})
		})
	}
}

func TestTaskLoopSlowScanStillSweeps(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		var scans int
		probe := func(context.Context) bool { return false }
		runTaskLoop(ctx, nil, probe, func(context.Context) {
			scans++
			if scans == 1 {
				time.Sleep(1400 * time.Millisecond)
				return
			}
			cancel()
		})
		if scans != 2 || time.Since(start) != 1400*time.Millisecond {
			t.Fatalf("missed sweep after a slow pass: %d at %v", scans, time.Since(start))
		}
	})
}
