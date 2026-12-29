package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// A hijacked request is invisible to http.Server.Shutdown. A task already
// written to an upstream must get the same chance to persist its receipt.
func TestE09HijackedGrace(t *testing.T) {
	jobs, requests := newMainJobs(), newDrainTracker()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, _ := requests.enter()
	var canceled atomic.Bool
	started := make(chan struct{})
	jobs.goRun(func(stop context.Context) {
		close(started)
		<-stop.Done()
		select {
		case <-ctx.Done():
			canceled.Store(true)
		case <-time.After(30 * time.Millisecond):
		}
		done()
	})
	<-started
	if err := shutdownCore(nil, jobs, requests, cancel, func() {}, shutdownBudgets{total: time.Second, http: 250 * time.Millisecond, recorder: 50 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if canceled.Load() || ctx.Err() == nil {
		t.Fatal("in-flight request did not receive a graceful window before cancellation")
	}
}
