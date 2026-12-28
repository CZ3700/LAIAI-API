package task

import (
	"context"
	"time"
)

// Use database time for work age. An unavailable sample is absent, never
// indistinguishable from a healthy empty queue.
func (s *Service) OldestPendingSeconds(ctx context.Context) (int64, bool) {
	if s == nil || s.DB == nil || s.DB.Dialector.Name() != "postgres" {
		return 0, false
	}
	sample, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	var seconds int64
	err := s.DB.WithContext(sample).Raw(`SELECT GREATEST(0,floor(extract(epoch FROM clock_timestamp()-min(created_at))))::bigint FROM task_runs WHERE phase<>'terminal'`).Scan(&seconds).Error
	return seconds, err == nil
}
