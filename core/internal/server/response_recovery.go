package server

import (
	"context"
	"time"
)

// RunResponseRecovery is a worker job. No listener or gateway route is needed
// on a dedicated worker. The database lease also fences a leader change.
func (s *Server) RunResponseRecovery(ctx context.Context) {
	if s.relay == nil {
		return
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		if s.isLeaderFn == nil || s.isLeaderFn() {
			if _, err := s.relay.PollResponsesOnce(ctx, 20); err != nil && ctx.Err() == nil {
				// Never log an upstream error, credential, response ID or SQL.
				s.log.Warn("background response recovery pending")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
