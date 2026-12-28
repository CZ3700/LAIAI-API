package relay

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestR07LargeFramePressure(t *testing.T) {
	slots := make([]eventBuffer, maxLargeEvents)
	chunk := make([]byte, ordinaryEventBytes+1)
	for i := range slots {
		if err := slots[i].append(chunk); err != nil {
			t.Fatal(err)
		}
		defer slots[i].release()
	}
	var pending eventBuffer
	defer pending.release()
	if !errors.Is(pending.append(chunk), errEventCapacity) {
		t.Fatal("pending frame must never deadlock holding an input frame")
	}
	body := "data: " + strings.Repeat("a", ordinaryEventBytes) + "\n\n"
	stream := func(ctx context.Context, consume eventConsumer) error {
		return pumpProtocol(ctx, io.NopCloser(strings.NewReader(body)), nil, consume)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	ignored := func(*protocolEvent) error { return nil }
	if err := stream(ctx, ignored); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancellation lost in wait %v", err)
	}
	res := resolveAttempt(usage{}, errEventCapacity, nil, nil)
	trace := new(attemptTrace)
	trace.complete(res, 200, 0, false)
	if res.terminal != "unknown" || trace.row.ErrorFamily != "capacity" {
		t.Errorf("local pressure misattributed %q %q", res.terminal, trace.row.ErrorFamily)
	}
	done := make(chan struct{})
	go func() { defer close(done); time.Sleep(25 * time.Millisecond); slots[0].release() }()
	defer func() { <-done }()
	calls := 0
	if err := stream(t.Context(), func(*protocolEvent) error { calls++; return nil }); err != nil || calls != 1 {
		t.Fatalf("wait for available slot %d %v", calls, err)
	}
	if n := largeEventsInUse.Load(); n != maxLargeEvents-1 {
		t.Errorf("retained %d", n)
	}
}
