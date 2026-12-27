package adapterhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/laiai/laiai-next/core/internal/adapterhost/wire"
)

// Simulate a descheduled host waiter. Both the frame and timer are ready by
// the time the select runs. No wall-clock sleeps or load injection are needed.
type delayedWaiter struct{ context.Context }

func (c delayedWaiter) Done() <-chan struct{} {
	time.Sleep(1500 * time.Microsecond)
	return c.Context.Done()
}

type frameReader struct {
	io.Reader
	arrival time.Duration
}

func (r frameReader) Read(p []byte) (int, error) {
	time.Sleep(r.arrival)
	return r.Reader.Read(p)
}

func TestExchangeArrivalDeadline(t *testing.T) {
	// Timeout cleanup may call Kill. Never give the fixture a live process.
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		arrival time.Duration
		want    error
	}{
		{"on time", 500 * time.Microsecond, nil},
		{"late", 1250 * time.Microsecond, ErrTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				for i := 0; i < 32; i++ {
					r := frameReader{strings.NewReader("{}\n"), tc.arrival}
					s := Session{cmd: cmd, encoder: json.NewEncoder(io.Discard), scanner: bufio.NewScanner(r)}
					err := s.exchange(delayedWaiter{t.Context()}, &wire.Request{}, &wire.Reply{}, time.Millisecond)
					if !errors.Is(err, tc.want) {
						t.Fatalf("arrival %s, got %v, want %v", tc.arrival, err, tc.want)
					}
				}
			})
		})
	}
}
