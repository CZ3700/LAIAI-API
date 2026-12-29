package relay

import (
	"context"
	"hash/maphash"
	"slices"
	"sync/atomic"
	"time"
)

// The feedback loop is per gateway. The PostgreSQL attempt history is kept
// for diagnosis, never used as a synchronous dependency for route selection.
const (
	maxObservations = 65536
	maxPlans        = 1024
	maxPlanOptions  = 64
)

type planKey struct {
	class      workClass
	throughput bool
	output     int64
	digest     uint64
}
type scoredPlan struct {
	plan         routePlan
	distribution *routeDistribution
	used         *atomic.Int64
}
type policySnapshot struct {
	at      time.Time
	legacy  map[string]map[uint64]*ChanStat
	choices map[planKey]scoredPlan
}
type feedbackBus struct {
	mode                                       string
	seed                                       maphash.Seed
	latest                                     atomic.Pointer[policySnapshot]
	facts                                      chan routeObservation
	plans                                      chan routePlan
	dropped, compared, different, chose, stale atomic.Uint64
}

func newFeedback(mode string) *feedbackBus {
	bus := &feedbackBus{mode: mode, facts: make(chan routeObservation, 4096)}
	if mode != "off" {
		bus.seed = maphash.MakeSeed()
		bus.plans = make(chan routePlan, 128)
	}
	return bus
}
func (b *feedbackBus) record(f routeObservation) {
	select {
	case b.facts <- f:
	default:
		b.dropped.Add(1)
	}
}
func (b *feedbackBus) key(p routePlan) planKey {
	var h uint64
	for _, o := range p.options {
		h = h*1099511628211 ^ maphash.Comparable(b.seed, o)
	}
	return planKey{class: p.class, throughput: p.throughput, output: p.output, digest: h}
}
func (b *feedbackBus) refresh(now time.Time, history []routeObservation, pending map[planKey]routePlan) {
	old := b.latest.Load()
	if old != nil && now.Sub(old.at) < refreshInterval {
		return
	}
	next := &policySnapshot{at: now, legacy: aggregateChanStats(now, history)}
	// The legacy selection policies still need their snapshot when the
	// adaptive planner is disabled or no route has requested a plan.
	if b.mode == "off" || (len(pending) == 0 && (old == nil || len(old.choices) == 0)) {
		b.latest.Store(next)
		return
	}
	data := aggregateObservations(now, history)
	next.choices = make(map[planKey]scoredPlan)
	if old != nil {
		for k, v := range old.choices {
			if now.Unix()-v.used.Load() > int64(slowWindow/time.Second) {
				continue
			}
			v.distribution = buildDistribution(v.plan, data, v.distribution, now)
			next.choices[k] = v
		}
	}
	for k, p := range pending {
		if _, ok := next.choices[k]; ok || len(next.choices) >= maxPlans {
			continue
		}
		used := new(atomic.Int64)
		used.Store(now.Unix())
		next.choices[k] = scoredPlan{plan: p, distribution: buildDistribution(p, data, nil, now), used: used}
	}
	clear(pending)
	b.latest.Store(next)
}

// RunRouteFeedback is started exactly once by the gateway job owner. There
// is no goroutine per request, per key, or per observed route.
func (r *Relay) RunRouteFeedback(ctx context.Context, mode string) {
	bus := newFeedback(mode)
	if !r.feedback.CompareAndSwap(nil, bus) {
		return
	}
	defer r.feedback.CompareAndSwap(bus, nil)
	tick := time.NewTicker(refreshInterval)
	defer tick.Stop()
	history := make([]routeObservation, 0, 1024)
	pending := make(map[planKey]routePlan)
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-bus.facts:
			if len(history) == maxObservations {
				copy(history, history[maxObservations/8:])
				clear(history[maxObservations*7/8:])
				history = history[:maxObservations*7/8]
			}
			history = append(history, f)
		case p := <-bus.plans:
			if len(pending) < maxPlans {
				pending[bus.key(p)] = p
			}
		case now := <-tick.C:
			history = slices.DeleteFunc(history, func(f routeObservation) bool { return now.Sub(f.at) >= slowWindow })
			bus.refresh(now, history, pending)
		}
	}
}

func (s attemptSpec) class() workClass {
	return workClass{model: s.model, operation: operationName(s.operation), protocol: protocolName(s.protocol), stream: s.stream, input: inputClass(s.input)}
}

// Exploration may only use today's verified native endpoint. A declared
// capability, unprobed stream, stale credential or successful text probe
// for another operation is insufficient. No I/O belongs on this path.
func (r *Relay) probeAllowsExploration(ch *Channel, spec attemptSpec) bool {
	if ch == nil || ch.routeView == nil || r == nil || r.Now == nil || usesExtension(ch) {
		return false
	}
	op := RelayMode(spec.operation)
	if op != ModeChat && (op != ModeResponses || r.protocolPolicy().DisableNative) {
		return false
	}
	p, configured := lookupProfile(ch, r.ResolveUpstreamModel(ch, spec.model), op)
	return configured && r.directProtocolTarget(ch, spec.model, p, "") && !p.Suspended && p.Evidence.Date == r.Now().UTC().Format(time.DateOnly) &&
		p.Features["text"].Level == levelNative && (!spec.stream || p.Features["stream"].Level == levelNative)
}
func measuredTarget(ch *Channel, model string) routeTarget {
	cfg := ch.SelectedConfigID
	if cfg == 0 {
		cfg = ch.PresetID
	}
	// A common public alias is not evidence of a common tokenizer.
	return routeTarget{parent: ch.ID, config: cfg, revision: ch.RouteRevision(), tokenizer: ch.Provider + "\x00" + ch.UpstreamModel(model)}
}
func (c *routeCursor) plan(tier []*routedCandidate) (routePlan, []*Channel) {
	p := routePlan{class: c.spec.class(), throughput: c.policy == AdaptiveThroughput}
	if p.throughput {
		p.output = c.spec.output
	}
	var targets []*Channel
	add := func(ch *Channel, weight float64) {
		if ch == nil || len(targets) > maxPlanOptions {
			return
		}
		o := routeOption{target: measuredTarget(ch, c.model), weight: weight}
		o.verified = c.relay.probeAllowsExploration(ch, c.spec)
		p.options = append(p.options, o)
		targets = append(targets, ch)
	}
	for _, entry := range tier {
		weight := float64(max(1, entry.effectiveWeight))
		subs := entry.ch.subTargets
		if len(subs) == 0 {
			add(materializeCandidate(entry, nil), weight)
			continue
		}
		priority := subs[0].Priority
		var total float64
		for _, s := range subs {
			priority = max(priority, s.Priority)
		}
		for _, s := range subs {
			if s.Priority == priority {
				total += float64(max(1, s.Weight))
			}
		}
		for _, s := range subs {
			if s.Priority == priority {
				add(hydrateSubTarget(entry.ch, s, entry), weight*float64(max(1, s.Weight))/total)
			}
		}
	}
	return p, targets
}
func (c *routeCursor) adaptivePick(tier []*routedCandidate, sticky uint64) *Channel {
	bus := c.relay.feedback.Load()
	if bus == nil || bus.mode == "off" || sticky != 0 || c.strict || c.spec.model == "" || c.pref != nil && len(c.pref.order) != 0 || c.effects {
		return nil
	}
	explicit := c.policy == AdaptiveLatency || c.policy == AdaptiveThroughput
	if !explicit && bus.mode != "shadow" {
		return nil
	}
	if len(tier) == 1 && len(tier[0].ch.subTargets) < 2 {
		return nil
	}
	p, targets := c.plan(tier)
	if len(targets) < 2 || len(targets) > maxPlanOptions {
		return nil
	}
	now := time.Now()
	key := bus.key(p)
	var plan scoredPlan
	if snap := bus.latest.Load(); snap != nil {
		plan = snap.choices[key]
	}
	if plan.used == nil || !slices.Equal(plan.plan.options, p.options) {
		select {
		case bus.plans <- p:
		default:
			bus.dropped.Add(1)
		}
		return nil
	}
	plan.used.Store(now.Unix())
	if !plan.distribution.fresh(now) {
		bus.stale.Add(1)
		return nil
	}
	i := plan.distribution.selectIndex(len(c.parents) == 0 && len(c.targets) == 0 && len(c.failedCredentials) == 0)
	if i < 0 || i >= len(targets) {
		return nil
	}
	if bus.mode == "active" && explicit {
		bus.chose.Add(1)
		return targets[i]
	}
	c.shadow = targets[i]
	return nil
}

func (c *routeCursor) chooseTier(tier []*routedCandidate, sticky uint64) *Channel {
	c.shadow = nil
	if ch := c.adaptivePick(tier, sticky); ch != nil {
		return ch
	}
	ch := c.relay.pickCandidateWithPolicy(tier, c.model, c.policy, c.pref, sticky, 0, c.targets)
	if b := c.relay.feedback.Load(); b != nil && ch != nil && c.shadow != nil {
		b.compared.Add(1)
		if ch.ID != c.shadow.ID || ch.SelectedConfigID != c.shadow.SelectedConfigID {
			b.different.Add(1)
		}
	}
	return ch
}
