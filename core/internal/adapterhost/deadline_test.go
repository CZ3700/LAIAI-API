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

// Measure the host scheduling path alone. Exclude worker startup, transport,
// and adapter JSON from this benchmark.
type ackReader struct{}

func (ackReader) Read(buf []byte) (int, error) {
	return copy(buf, "adapter-sandbox-v1\n"), nil
}

func BenchmarkSessionFrameWatch(b *testing.B) {
	cmd := exec.Command("sleep", "600")
	if err := cmd.Start(); err != nil {
		b.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	s := Session{cmd: cmd, scanner: bufio.NewScanner(ackReader{})}
	s.watch = newFrameWatch(cmd.Process)
	defer s.watch.close()
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		if err := s.exchange(ctx, nil, nil, time.Second); err != nil {
			b.Fatal(err)
		}
	}
}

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

func TestExchangeExpiredBeforeWrite(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	var sent strings.Builder
	s := Session{cmd: cmd, encoder: json.NewEncoder(&sent), scanner: bufio.NewScanner(strings.NewReader("{}\n"))}
	s.watch = newFrameWatch(cmd.Process)
	defer s.watch.close()
	err := s.exchange(t.Context(), &wire.Request{}, &wire.Reply{}, 0)
	if !errors.Is(err, ErrTimeout) || sent.Len() != 0 {
		t.Fatalf("expired transform returned %v and sent %d bytes", err, sent.Len())
	}
}

func TestFrameWriterRechecksAfterEncoding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent strings.Builder
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := frameWriter{dst: &sent, ctx: ctx, deadline: time.Now().Add(time.Millisecond)}
		time.Sleep(time.Millisecond)
		if _, err := w.Write([]byte("late")); !errors.Is(err, ErrTimeout) {
			t.Fatalf("late write: %v", err)
		}
		w.deadline = time.Now().Add(time.Millisecond)
		cancel()
		if _, err := w.Write([]byte("cancelled")); !errors.Is(err, context.Canceled) || sent.Len() != 0 {
			t.Fatalf("cancelled write: %v, bytes=%d", err, sent.Len())
		}
	})
}

type cancelPipe struct {
	io.Reader
	io.Writer
	cancel  context.CancelFunc
	onWrite bool
}

func (p cancelPipe) Read(b []byte) (int, error) {
	if !p.onWrite {
		p.cancel()
	}
	return p.Reader.Read(b)
}

func (p cancelPipe) Write(b []byte) (int, error) {
	if p.onWrite {
		p.cancel()
	}
	return p.Writer.Write(b)
}

// The context can be cancelled while the host is blocked on either half of
// the pipe. No goroutine from the previous call may consume another reply.
func TestExchangeCancellationWhileBlocked(t *testing.T) {
	for _, blocked := range []string{"read", "write"} {
		t.Run(blocked, func(t *testing.T) {
			cmd := exec.Command("sleep", "10")
			input, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			output, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := cancelPipe{Reader: output, Writer: input, cancel: cancel, onWrite: blocked == "write"}
			s := Session{cmd: cmd, encoder: json.NewEncoder(p), scanner: bufio.NewScanner(p)}
			s.watch = newFrameWatch(cmd.Process)
			defer s.watch.close()
			req := &wire.Request{}
			if blocked == "write" {
				req.Script = strings.Repeat("x", wire.MaxInput)
			}
			if err := s.exchange(ctx, req, &wire.Reply{}, 3*time.Second); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel during %s returned %v", blocked, err)
			}
		})
	}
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
				watch := newFrameWatch(cmd.Process)
				defer watch.close()
				for range 32 {
					r := frameReader{strings.NewReader("{}\n"), tc.arrival}
					s := Session{cmd: cmd, encoder: json.NewEncoder(io.Discard), scanner: bufio.NewScanner(r)}
					s.watch = watch
					err := s.exchange(delayedWaiter{t.Context()}, &wire.Request{}, &wire.Reply{}, time.Millisecond)
					if !errors.Is(err, tc.want) {
						t.Fatalf("arrival %s, got %v, want %v", tc.arrival, err, tc.want)
					}
				}
			})
		})
	}
}
