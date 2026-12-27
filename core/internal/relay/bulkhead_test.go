package relay

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

func TestR09PoolIsolation(t *testing.T) {
	ctx := context.Background()
	cli := testredis.Start(t)
	nodes := [2]*Relay{{}, {}}
	for _, r := range nodes {
		r.ConfigureCapacity(admission.Policy{Shared: true, Total: 10, ReserveInteractive: 4, Org: 10, Media: 6}, cli)
	}
	ch := &Channel{ID: 12, SelectedConfigID: 180}
	type result struct {
		l    *admission.Lease
		code int
	}
	done := make(chan result, 100)
	start := make(chan struct{})
	for i := range 100 {
		go func() {
			<-start
			l, code := nodes[i%2].AcquireDispatchLease(ctx, ch, 1, fmt.Sprint(i), 1, "interactive")
			done <- result{l, code}
		}()
	}
	close(start)
	var active []*admission.Lease
	for range 100 {
		v := <-done
		if v.code == 0 && v.l != nil {
			active = append(active, v.l)
		} else if v.code != 429 || v.l != nil {
			t.Errorf("unexpected result %#v", v)
		}
	}
	if len(active) != 10 {
		t.Fatalf("issued %d/10", len(active))
	}
	var released sync.WaitGroup
	for _, v := range active {
		for range 3 {
			released.Go(v.Close)
		}
	}
	released.Wait()
	for i := range 11 {
		class := "media"
		if i > 6 {
			class = "interactive"
		}
		l, code := nodes[i%2].AcquireDispatchLease(ctx, ch, 1, "cycle", i+1, class)
		if i == 6 {
			if code != 429 {
				t.Fatalf("7th media %d", code)
			}
			continue
		}
		if code != 0 {
			t.Fatalf("%s %d code=%d", class, i, code)
		}
		defer l.Close()
	}
	if _, code := nodes[1].AcquireDispatchLease(ctx, ch, 1, "x", 2, "interactive"); code != 429 {
		t.Fatalf("over capacity: %d", code)
	}
}

func TestR09LostLeaseAbortsWork(t *testing.T) {
	cli := testredis.Start(t)
	r := &Relay{}
	r.ConfigureCapacity(admission.Policy{Total: 1, Shared: true, LeaseMS: 1200}, cli)
	ch := &Channel{ID: 1}
	ctx := context.Background()
	lease, code := r.AcquireDispatchLease(ctx, ch, 1, "req", 1, "interactive")
	if code != 0 {
		t.Fatalf("admit %d", code)
	}
	defer lease.Close()
	// Lost ownership cannot be re-created by a late renewal.
	if err := cli.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lease.Context.Done():
	case <-time.After(1150 * time.Millisecond):
		t.Fatal("work remained live past safety margin")
	}
	if err := cli.Close(); err != nil {
		t.Fatal(err)
	}
	if l, code := r.AcquireDispatchLease(ctx, ch, 1, "req", 2, "interactive"); l != nil || code != http.StatusServiceUnavailable {
		t.Fatalf("missing shared store: lease=%v code=%d", l, code)
	}
}

func TestR09LocalDimensions(t *testing.T) {
	r := &Relay{}
	r.ConfigureConcurrency(2)
	r.ConfigureCapacity(admission.Policy{Total: 6, Org: 2, Target: 1, Poll: 1, WSConnections: 1, WSResponses: 1}, nil)
	a, b, c := &Channel{ID: 1, SelectedConfigID: 10}, &Channel{ID: 1, SelectedConfigID: 11}, &Channel{ID: 2, SelectedConfigID: 10}
	get := func(ch *Channel, org uint64, class string, want int) *admission.Lease {
		t.Helper()
		l, code := r.AcquireDispatchLease(context.Background(), ch, org, "local", 1, class)
		if code != want {
			t.Fatalf("org=%d class=%s code %d want %d", org, class, code, want)
		}
		if l != nil {
			t.Cleanup(l.Close)
		}
		return l
	}
	x := get(a, 1, "long", 0)
	get(c, 2, "interactive", 429)
	get(b, 1, "poll", 0)
	get(&Channel{ID: 1, SelectedConfigID: 12}, 2, "interactive", 429)
	get(&Channel{ID: 2, SelectedConfigID: 15}, 1, "interactive", 429)
	x.Close()
	get(c, 2, "poll", 429)
	get(c, 2, "ws", 0)
	get(nil, 2, "ws_response", 0)
	get(nil, 3, "ws_response", 429)
}
