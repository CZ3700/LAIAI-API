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
func (g *Entrance) release(class string) func() {
	return sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.update(class, -1)
		g.grant()
	})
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
	if ctx.Err() != nil {
		return nil, false
	}
	if g == nil {
		return func() {}, true
	}
	g.mu.Lock()
	if g.available(class) {
		g.update(class, 1)
		g.mu.Unlock()
		return g.release(class), true
	}
	cap := g.maxFor(class)
	if org == 0 || g.policy.QueueMS <= 0 || g.waiting[class] >= (cap+3)/4 {
		g.mu.Unlock()
		return nil, false
	}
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
	defer g.mu.Unlock()
	if !w.granted {
		g.remove(org, slices.Index(g.byOrg[org], w))
		return nil, false
	}
	if wait.Err() != nil {
		g.update(class, -1)
		g.grant()
		return nil, false
	}
	return g.release(class), true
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
