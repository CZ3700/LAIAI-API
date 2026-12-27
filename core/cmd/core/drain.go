package main

import (
	"context"
	"log/slog"
	"time"
)

// A successful HTTP shutdown only waits for normal HTTP handlers. Use the
// remainder of the same grace period for upgraded sockets and tasks already
// sent to their providers. The join/recorder budgets remain independent.
func waitInFlight(until time.Time, requests *drainTracker, jobs *mainJobs) {
	ctx, cancel := context.WithDeadline(context.Background(), until)
	defer cancel()
	reqErr := requests.wait(ctx)
	jobErr := jobs.wait(ctx)
	if reqErr != nil || jobErr != nil {
		slog.Warn("drain grace expired, canceling remaining work", "requests", requests.active(), "jobs", jobs.tracker.active())
	}
}

func (t *drainTracker) active() uint64 { return t.state.Load() &^ drainSealedBit }
