package admission

import (
	"context"
	"runtime"
	"testing"
	"time"
)

func TestR09FairEntrance(t *testing.T) {
	g := NewEntrance(12, Policy{QueueMS: 100, Media: 12})
	ctx := context.Background()
	var holds []func()
	for range 12 {
		release, ok := g.Take(ctx, 9, "media")
		if !ok {
			t.Fatal("no slot")
		}
		holds = append(holds, release)
	}
	type result struct {
		seq     int
		release func()
		ok      bool
	}
	results := make(chan result, 4)
	launch := func(ctx context.Context, org uint64, index, n int) {
		t.Helper()
		go func() { f, ok := g.Take(ctx, org, "media"); results <- result{index, f, ok} }()
		until := time.Now().Add(50 * time.Millisecond)
		for {
			g.mu.Lock()
			size := g.waiting["media"]
			g.mu.Unlock()
			if size == n {
				return
			}
			if time.Now().After(until) {
				t.Fatalf("queue length %d want %d", size, n)
			}
			runtime.Gosched()
		}
	}
	launch(ctx, 1, 1, 1)
	launch(ctx, 1, 2, 2)
	canceled, cancel := context.WithCancel(ctx)
	launch(canceled, 3, 3, 3)
	if _, ok := g.Take(ctx, 4, "media"); ok {
		t.Fatal("queued beyond ceil(25%)")
	}
	cancel()
	if r := <-results; r.seq != 3 || r.ok {
		t.Fatalf("cancel got %+v", r)
	}
	launch(ctx, 2, 4, 3)
	holds[0]()
	for _, want := range []int{1, 4, 2} {
		r := <-results
		if !r.ok || r.seq != want {
			t.Fatalf("grant %+v want %d", r, want)
		}
		r.release()
		r.release()
	}
	for _, f := range holds {
		f()
	}
	if g.active != 0 || len(g.orgs) != 0 || len(g.byOrg) != 0 {
		t.Fatalf("retained permits or tenant queues: %+v", g)
	}
}

func TestR09Limits(t *testing.T) {
	for _, raw := range []string{`null`, `{"total":-1}`, `{"shared":true}`, `{"queue_ms":101}`, `{"nodes":3}`, `{"total":7,"reserve_interactive":8}`, `{"wait":true}`, `{"total":2}{}`} {
		if _, err := Parse(raw, false); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for n := 1; n <= 17; n++ {
		for cap := 1; cap <= 16; cap++ {
			total := 0
			for i := 1; i <= n; i++ {
				p := Policy{Nodes: n, Node: i, Total: cap}
				if p.Validate(false) != nil {
					t.Fatal(p)
				}
				total += p.Share(cap)
			}
			if total != cap {
				t.Errorf("sum %d, want %d", total, cap)
			}
		}
	}
	g := NewEntrance(2, Policy{Total: 2, ReserveInteractive: 1, QueueMS: 60})
	ctx := context.Background()
	release, ok := g.Take(ctx, 1, "media")
	if !ok {
		t.Fatal("media")
	}
	defer release()
	small, end := context.WithTimeout(ctx, 5*time.Millisecond)
	defer end()
	if _, ok := g.Take(small, 1, "media"); ok || small.Err() == nil {
		t.Fatal("did not respect deadline")
	}
	i, ok := g.Take(ctx, 1, "interactive")
	if !ok {
		t.Fatal("reserved slot unavailable")
	}
	i()
}

func TestR09ClassifyAfterDecode(t *testing.T) {
	g := NewEntrance(2, Policy{Total: 2, ReserveInteractive: 1, Interactive: 1, Long: 2})
	ctx := t.Context()
	stream, ok := g.Begin(ctx, 5, "decode")
	if !ok || !stream.Classify(ctx, "long") {
		t.Fatal("long")
	}
	defer stream.Close()
	overflow, ok := g.Begin(ctx, 6, "decode")
	if !ok {
		t.Fatal("expected parse slot")
	}
	if _, ok := g.Take(ctx, 7, "interactive"); ok {
		t.Fatal("parse outside total limit")
	}
	if overflow.Classify(ctx, "long") {
		t.Fatal("borrowed interactive reserve")
	}
	short, ok := g.Begin(ctx, 6, "decode")
	if !ok || !short.Classify(ctx, "interactive") {
		t.Fatal("lost interactive reserve")
	}
	overflow.Close()
	if a, q := g.Snapshot(); a != 2 || q != 0 {
		t.Fatalf("late close transferred slot %d/%d", a, q)
	}
	short.Close()
	short.Close()
	if !stream.Classify(ctx, "interactive") {
		t.Fatal("fallback to shorter model")
	}
	if _, ok := g.Take(ctx, 7, "interactive"); ok {
		t.Fatal("per-class cap skipped after fallback")
	}
	stream.Close()
	if a, q := g.Snapshot(); a != 0 || q != 0 {
		t.Fatalf("leak %d/%d", a, q)
	}
}

func TestR09OnlyOneQueue(t *testing.T) {
	g := NewEntrance(2, Policy{Total: 2, Interactive: 1, Long: 1, QueueMS: 100})
	ctx := t.Context()
	short, _ := g.Take(ctx, 1, "interactive")
	defer short()
	long, _ := g.Take(ctx, 2, "long")
	defer long()
	result := make(chan *Ticket, 1)
	go func() { slot, _ := g.Begin(ctx, 3, "decode"); result <- slot }()
	end := time.Now().Add(2 * time.Second)
	for {
		if _, q := g.Snapshot(); q == 1 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("request did not enter queue")
		}
		runtime.Gosched()
	}
	long()
	slot := <-result
	if slot == nil {
		t.Fatal("waiting request expired")
	}
	defer slot.Close()
	if slot.Classify(ctx, "interactive") || !slot.waited {
		t.Fatal("requeued request after waiting for decode slot")
	}
	if a, q := g.Snapshot(); a != 1 || q != 0 {
		t.Errorf("leak %d/%d", a, q)
	}
}
