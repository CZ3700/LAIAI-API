package dberr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRetryRejectedWrites(t *testing.T) {
	pg := func(code string) error { return &pgconn.PgError{Code: code} }
	for _, code := range []string{"40001", "40P01", "55P03", "57P03", "53300"} {
		n := 0
		err := retryRejected(t.Context(), func() error {
			n++
			if n == 1 {
				return fmt.Errorf("database response: %w", pg(code))
			}
			return nil
		}, func(time.Duration) time.Duration { return 0 })
		if err != nil || n != 2 {
			t.Errorf("state %s did not recover", code)
		}
	}
	for _, cause := range []error{
		nil, io.EOF, context.Canceled, context.DeadlineExceeded, pg("23505"), pg("57014"), pg("08007"),
		pg("P0001"), errors.New("SQLSTATE 40001"), errors.Join(pg("40001"), io.EOF),
	} {
		n := 0
		err := retryRejected(t.Context(), func() error { n++; return cause }, func(time.Duration) time.Duration { t.Error("unexpected wait"); return 0 })
		if err != cause || n != 1 {
			t.Fatal("ambiguous outcome retried")
		}
	}
}

func TestRetryRejectedExhaustionAndCancellation(t *testing.T) {
	cause := &pgconn.PgError{Code: "53300"}
	n := 0
	var bound time.Duration
	err := retryRejected(t.Context(), func() error { n++; return cause }, func(upper time.Duration) time.Duration { bound += upper; return 0 })
	if err != cause || n != 5 || bound <= 0 || bound > 1600*time.Millisecond {
		t.Fatalf("writes=%d bound=%v err=%v", n, bound, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n = 0
	err = retryRejected(ctx, func() error { n++; cancel(); return cause }, func(time.Duration) time.Duration { return time.Hour })
	if !errors.Is(err, context.Canceled) || n != 1 {
		t.Fatalf("writes=%d err=%v", n, err)
	}
	n = 0
	err = retryRejected(ctx, func() error { n++; return nil }, func(time.Duration) time.Duration { return 0 })
	if !errors.Is(err, context.Canceled) || n != 0 {
		t.Fatal("started work on a canceled context")
	}
}
