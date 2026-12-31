package task

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// The full transaction owns vendor progress, recovery, callbacks and billing.
// The simple case can commit one observation in a single database round trip.
func (s *Service) simpleRunningPoll(t *Task, result QueryResult, reason string) bool {
	r := t.run
	ordinaryPhase := r.Phase == phaseBound || r.Phase == phaseRunning
	knownStatus := result.Status == StatusRunning && result.UnknownStatusHash == "" && r.UnknownStatusCount == 0
	return ordinaryPhase && knownStatus && r.CallbackEnc == "" && reason == "" &&
		t.Provider != xaiProvider && !s.DB.DryRun && s.DB.Dialector.Name() == "postgres"
}

// Either rejected write aborts both. Do not retry a possibly committed poll.
func (s *Service) writeRunningPoll(ctx context.Context, t *Task, delay time.Duration, observed time.Time) error {
	const statement = `SELECT laiai_poll_progress($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`
	r := t.run
	_, err := s.DB.Statement.ConnPool.ExecContext(
		ctx, statement,
		t.ID, t.TaskID, t.Status, t.ChannelID, t.UpstreamTaskID,
		r.LeaseOwner, r.LeaseEpoch, r.Revision,
		delay.Milliseconds(), s.DB.NowFunc(), observed,
	)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "LP001" {
		return errStaleRun
	}
	return err
}
