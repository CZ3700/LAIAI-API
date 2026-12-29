package task

import (
	"context"
	"database/sql"

	"gorm.io/gorm"
)

// A worker commits tasks, task_runs and task_artifacts atomically. Under
// READ COMMITTED separate SELECTs can still straddle that commit. Restrict
// this view to SQL and local decoding, never dispatch, a stream or a write.
func readTaskSnapshot[T any](ctx context.Context, s *Service, read func(*Service) (T, error)) (T, error) {
	if s.DB.Dialector.Name() != "postgres" {
		return read(s)
	}
	var value T
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Do not copy the live service's locks, caches or clients.
		view := &Service{DB: tx, Keyring: s.Keyring}
		var err error
		value, err = read(view)
		return err
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		var zero T
		return zero, err
	}
	return value, nil
}

// The task query carries its own tenant/credential filters. The associated
// run must additionally match the identity of the actual selected row.
func (s *Service) taskWithRun(ctx context.Context, q *gorm.DB) (*Task, error) {
	var t Task
	if err := q.WithContext(ctx).First(&t).Error; err != nil {
		return nil, err
	}
	if err := s.loadRun(ctx, &t); err != nil {
		return nil, err
	}
	return &t, nil
}
