package admission

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Entrance is the only wait point. It owns no upstream permits and runs
// before billing. All other resource checks are immediate. Queue heads are
// rotated by authenticated organization, not by number of API keys.
type Entrance struct {
	mu                      sync.Mutex
	policy                  Policy
	max, active, background int
	inClass, waiting        map[string]int
	orgs                    []uint64
	byOrg                   map[uint64][]*waiter
}
type waiter struct {
	ctx     context.Context
	class   string
	ready   chan struct{}
	granted bool
}

func NewEntrance(limit int, p Policy) *Entrance {
	if p.Total > 0 {
		local := p.Share(p.Total)
		if limit <= 0 || limit > local {
			limit = local
		}
	} else if limit <= 0 {
		return nil
	}
	return &Entrance{max: limit, policy: p, inClass: map[string]int{}, waiting: map[string]int{}, byOrg: map[uint64][]*waiter{}}
}

func (g *Entrance) maxFor(class string) int {
	cap := g.max
	if n := g.policy.ClassLimit(class); n > 0 {
		cap = min(cap, g.policy.Share(n))
	}
	if Background(class) && g.policy.ReserveInteractive > 0 {
		cap = min(cap, g.policy.Share(g.policy.Total-g.policy.ReserveInteractive))
	}
	return cap
}
func (g *Entrance) available(class string) bool {
	return g.active < g.max && g.inClass[class] < g.maxFor(class) &&
		(!Background(class) || g.policy.ReserveInteractive == 0 || g.background < g.policy.Share(g.policy.Total-g.policy.ReserveInteractive))
}
func (g *Entrance) update(class string, delta int) {
	g.active += delta
	g.inClass[class] += delta
	if Background(class) {
		g.background += delta
	}
}

// A Ticket counts against the process limit even while a protocol body is
// being parsed. The request owner can refine its class after decoding, before
// any affinity reservation, hold or upstream lease. All fields use gate.mu.
type Ticket struct {
	gate           *Entrance
	org            uint64
	class          string
	waited, closed bool
}

func (t *Ticket) Close() {
	g := t.gate
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if t.closed {
		return
	}
	t.closed = true
	if t.class != "" {
		g.update(t.class, -1)
		t.class = ""
		g.grant()
	}
}

// Classify transfers the current slot atomically if capacity permits.
// Only the original admission and its first classification may wait,
// sharing a single queue opportunity. A fallback never queues again.
func (t *Ticket) Classify(ctx context.Context, class string) bool {
	g := t.gate
	if g == nil {
		return ctx.Err() == nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if t.closed || t.class == "" || class == "" {
		return false
	}
	if t.class == class {
		return ctx.Err() == nil
	}
	allowWait := t.class == "decode" && !t.waited
	g.update(t.class, -1)
	t.class = ""
	if ctx.Err() != nil || !g.available(class) {
		g.grant()
	}
	if !t.enterLocked(ctx, class, allowWait) {
		t.closed = true
		return false
	}
	return true
}

func (g *Entrance) remove(org uint64, i int) {
	q := g.byOrg[org]
	g.waiting[q[i].class]--
	if len(q) == 1 {
		delete(g.byOrg, org)
		pos := slices.Index(g.orgs, org)
		g.orgs = slices.Delete(g.orgs, pos, pos+1)
	} else {
		g.byOrg[org] = slices.Delete(q, i, i+1)
	}
}

func (g *Entrance) grant() {
	for g.active < g.max {
		found := false
		for _, org := range g.orgs {
			for i, w := range g.byOrg[org] {
				if w.ctx.Err() != nil || !g.available(w.class) {
					continue
				}
				g.remove(org, i)
				if len(g.byOrg[org]) > 0 {
					pos := slices.Index(g.orgs, org)
					g.orgs = append(slices.Delete(g.orgs, pos, pos+1), org)
				}
				g.update(w.class, 1)
				w.granted = true
				close(w.ready)
				found = true
				break
			}
			if found {
				break
			}
		}
		if !found {
			return
		}
	}
}

func (g *Entrance) Take(ctx context.Context, org uint64, class string) (func(), bool) {
	ticket, ok := g.Begin(ctx, org, class)
	if !ok {
		return nil, false
	}
	return ticket.Close, true
}

func (g *Entrance) Begin(ctx context.Context, org uint64, class string) (*Ticket, bool) {
	if ctx.Err() != nil || class == "" {
		return nil, false
	}
	t := &Ticket{gate: g, org: org}
	if g == nil {
		return t, true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !t.enterLocked(ctx, class, true) {
		return nil, false
	}
	return t, true
}

// enterLocked returns with gate.mu held, dropping it while queued.
func (t *Ticket) enterLocked(ctx context.Context, class string, allowWait bool) bool {
	g, org := t.gate, t.org
	if ctx.Err() != nil {
		return false
	}
	if g.available(class) {
		g.update(class, 1)
		t.class = class
		return true
	}
	if !allowWait || org == 0 || g.policy.QueueMS <= 0 || g.waiting[class] >= (g.maxFor(class)+3)/4 {
		return false
	}
	t.waited = true
	wait, cancel := context.WithTimeout(ctx, time.Duration(g.policy.QueueMS)*time.Millisecond)
	defer cancel()
	w := &waiter{ctx: wait, class: class, ready: make(chan struct{})}
	if len(g.byOrg[org]) == 0 {
		g.orgs = append(g.orgs, org)
	}
	g.byOrg[org] = append(g.byOrg[org], w)
	g.waiting[class]++
	g.mu.Unlock()
	select {
	case <-w.ready:
	case <-wait.Done():
	}
	g.mu.Lock()
	if !w.granted {
		g.remove(org, slices.Index(g.byOrg[org], w))
		return false
	}
	if wait.Err() != nil || t.closed {
		g.update(class, -1)
		g.grant()
		return false
	}
	t.class = class
	return true
}

func (g *Entrance) Snapshot() (active, queued int) {
	if g == nil {
		return 0, 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, n := range g.waiting {
		queued += n
	}
	return g.active, queued
}
