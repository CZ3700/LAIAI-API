package relay

// 策略化选路单测（设计 §4.4 A2/A4）：层内排序语义、无数据回落、resolveRoutePolicy 优先级。

import (
	"context"
	"math"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

func chans(ids ...uint64) []*Channel {
	out := make([]*Channel, len(ids))
	for i, id := range ids {
		out[i] = &Channel{ID: id, Weight: 10}
	}
	return out
}

func TestPickByPolicyLatency(t *testing.T) {
	tier := chans(1, 2, 3)
	stats := map[string]map[uint64]*ChanStat{
		"m": {
			1: {Calls: 50, Succeeded: 50, P50Ms: 800},
			2: {Calls: 50, Succeeded: 40, P50Ms: 200}, // 最快（成功率低不影响 latency 策略）
			3: {Calls: 5, Succeeded: 5, P50Ms: 10},    // 样本不足：不参与排序
		},
	}
	if got := pickByPolicy(tier, stats, "m", RoutePolicyLatency); got == nil || got.ID != 2 {
		t.Fatalf("latency pick = %v, want ch2", got)
	}
}

func TestPickByPolicyThroughput(t *testing.T) {
	tier := chans(1, 2, 3)
	stats := map[string]map[uint64]*ChanStat{
		"m": {
			1: {Calls: 100, Succeeded: 90, P50Ms: 100}, // 0.90
			2: {Calls: 100, Succeeded: 99, P50Ms: 900}, // 0.99 最高
			3: {Calls: 100, Succeeded: 99, P50Ms: 100}, // 0.99 且更快 → tie-break 胜
		},
	}
	if got := pickByPolicy(tier, stats, "m", RoutePolicyThroughput); got == nil || got.ID != 3 {
		t.Fatalf("throughput pick = %v, want ch3 (tie-break by p50)", got)
	}
}

func TestPickByPolicyNoDataFallback(t *testing.T) {
	tier := chans(1, 2)
	// 无该模型统计 → nil（调用方回落加权随机）
	if got := pickByPolicy(tier, map[string]map[uint64]*ChanStat{}, "m", RoutePolicyLatency); got != nil {
		t.Fatalf("no-stats pick = %v, want nil", got)
	}
	// 全员样本不足 → nil
	stats := map[string]map[uint64]*ChanStat{"m": {1: {Calls: 3}, 2: {Calls: 2}}}
	if got := pickByPolicy(tier, stats, "m", RoutePolicyLatency); got != nil {
		t.Fatalf("undersampled pick = %v, want nil", got)
	}
	// nil stats map → nil
	if got := pickByPolicy(tier, nil, "m", RoutePolicyLatency); got != nil {
		t.Fatalf("nil-stats pick = %v, want nil", got)
	}
}

// exclude 接棒：最优被排除后确定性取次优（A4 降级链语义）。
func TestPolicyExcludeHandsOver(t *testing.T) {
	all := []Channel{{ID: 1, Weight: 10, Models: "m", Status: 1}, {ID: 2, Weight: 10, Models: "m", Status: 1}}
	stats := map[string]map[uint64]*ChanStat{
		"m": {1: {Calls: 20, Succeeded: 20, P50Ms: 100}, 2: {Calls: 20, Succeeded: 20, P50Ms: 500}},
	}
	tier, err := tierForAttempt(all, "m", 0, map[uint64]bool{1: true}, 0) // 最快的 ch1 已失败被排除
	if err != nil {
		t.Fatal(err)
	}
	if got := pickByPolicy(tier, stats, "m", RoutePolicyLatency); got == nil || got.ID != 2 {
		t.Fatalf("exclude handover = %v, want ch2", got)
	}
}

// BYOK 隔离红线（0044）：他人 BYOK 结构性不可见；自有 BYOK 构成虚拟顶层；orgID=0 只平台。
func TestTierForAttemptByokIsolation(t *testing.T) {
	chs := []Channel{
		{ID: 1, Models: "m", Priority: 5, Weight: 10},    // 平台渠道
		{ID: 2, Models: "m", OwnerOrgID: 42, Weight: 10}, // org42 自有
		{ID: 3, Models: "m", OwnerOrgID: 99, Weight: 10}, // 他人自有
	}
	// org42：attempt0 = 自有虚拟顶层（只含 ch2）
	tier, err := tierForAttempt(chs, "m", 0, nil, 42)
	if err != nil || len(tier) != 1 || tier[0].ID != 2 {
		t.Fatalf("org42 attempt0 = %v, want [ch2]", tier)
	}
	// org42：attempt1 降级到平台层（绝不含任何 BYOK）
	tier, _ = tierForAttempt(chs, "m", 1, nil, 42)
	if len(tier) != 1 || tier[0].ID != 1 {
		t.Fatalf("org42 attempt1 = %v, want [ch1 platform]", tier)
	}
	// 无 BYOK 的 org7：只见平台，ch2/ch3 结构性不存在
	tier, _ = tierForAttempt(chs, "m", 0, nil, 7)
	if len(tier) != 1 || tier[0].ID != 1 {
		t.Fatalf("org7 = %v, want [ch1]", tier)
	}
	// orgID=0（task/realtime）：只平台
	tier, _ = tierForAttempt(chs, "m", 0, nil, 0)
	if len(tier) != 1 || tier[0].ID != 1 {
		t.Fatalf("orgID=0 = %v, want [ch1]", tier)
	}
	// 自有渠道被 exclude 后 attempt0 直接是平台层（own 层为空不占位）
	tier, _ = tierForAttempt(chs, "m", 0, map[uint64]bool{2: true}, 42)
	if len(tier) != 1 || tier[0].ID != 1 {
		t.Fatalf("org42 excluded-own = %v, want [ch1]", tier)
	}
}

func TestResolveRoutePolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mk := func(header string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
		if header != "" {
			c.Request.Header.Set("X-LAIAI-Route", header)
		}
		return c
	}
	key := &identity.APIKey{RoutePolicy: "throughput"}
	// 头优先于 key 默认
	if p := resolveRoutePolicy(mk("latency"), key); p != RoutePolicyLatency {
		t.Fatalf("header precedence = %q", p)
	}
	// 无头 → key 默认
	if p := resolveRoutePolicy(mk(""), key); p != RoutePolicyThroughput {
		t.Fatalf("key default = %q", p)
	}
	// 未知值静默回落 order（空串）
	if p := resolveRoutePolicy(mk("fastest-please"), key); p != "" {
		t.Fatalf("unknown header = %q, want ''", p)
	}
	// price/order 归一默认路径
	if p := resolveRoutePolicy(mk("price"), key); p != "" {
		t.Fatalf("price = %q, want '' (等价 order)", p)
	}
	if p := resolveRoutePolicy(mk(""), &identity.APIKey{}); p != "" {
		t.Fatalf("no policy anywhere = %q, want ''", p)
	}
}

func TestR13NoFalseFastRoute(t *testing.T) {
	stats := map[string]map[uint64]*ChanStat{"m": {1: {Calls: 10, Succeeded: 0}, 2: {Calls: 20, Succeeded: 20, P50Ms: 250}, 3: {Calls: 20, Succeeded: 20, P50Ms: 0}}}
	for _, policy := range []string{RoutePolicyLatency, RoutePolicyThroughput} {
		got := pickByPolicy(chans(1, 2, 3), stats, "m", policy)
		if got == nil || got.ID != 2 {
			t.Fatalf("policy %q preferred unknown or failed target: %v", policy, got)
		}
	}
}

func TestR13ThroughputAndStability(t *testing.T) {
	now := time.Now()
	class := workClass{model: "same", operation: "chat", protocol: "openai", stream: true}
	slow := routeTarget{parent: 1, config: 7, revision: 1, tokenizer: "same"}
	fast := routeTarget{parent: 1, config: 8, revision: 1, tokenizer: "same"}
	cold := routeTarget{parent: 1, config: 9, revision: 1, tokenizer: "same"}
	var history []routeObservation
	for i := range 25 {
		for _, target := range []routeTarget{slow, fast} {
			speed := 20.0
			if target == fast {
				speed = 80
			}
			history = append(history, routeObservation{at: now.Add(-time.Duration(i) * time.Second), key: sampleKey{class, target}, outcome: sampleSuccess, firstMS: 200, tps: speed, output: 400})
		}
	}
	history = append(history, routeObservation{at: now, key: sampleKey{class, slow}, outcome: sampleClient})
	data := aggregateObservations(now, history)
	summary := data[sampleKey{class, fast}]
	if summary.short.good != 25 || summary.long.good != 25 || summary.long.tps != 80 {
		t.Fatalf("speed %+v", summary)
	}
	if data[sampleKey{class, slow}].long.bad != 0 {
		t.Fatal("client backpressure counted as upstream failure")
	}
	req := routePlan{class: class, throughput: true, output: 400, options: []routeOption{{target: slow, weight: 1}, {target: fast, weight: 1}}}
	var old *routeDistribution
	for i := range 5 {
		next := buildDistribution(req, data, old, now.Add(time.Duration(i)*10*time.Second))
		if next == nil {
			t.Fatal("comparable targets ignored")
		}
		before := 0.5
		if old != nil {
			before = old.share[1]
		}
		if next.share[1]-before > 0.100001 || next.share[1] < before {
			t.Fatalf("shift %v -> %v", before, next.share)
		}
		old = next
	}
	if old.share[1] < 0.79 || old.share[1] > 0.80 {
		t.Fatalf("throughput ignored: %v", old.share)
	}
	if old.fresh(now.Add(71 * time.Second)) {
		t.Fatal("statistics outlived freshness limit")
	}
	req.options = append(req.options, routeOption{target: cold, weight: 1, verified: true})
	dist := buildDistribution(req, data, nil, now)
	if dist == nil || dist.share[2] <= 0 || dist.share[2] > 0.02 {
		t.Fatal("cold target lacks a bounded exploration allocation")
	}
	var explored int
	for range 10000 {
		if dist.selectIndex(true) == 2 {
			explored++
		}
		if dist.selectIndex(false) == 2 {
			t.Fatal("stateful request explored")
		}
	}
	if explored > 200 || explored == 0 {
		t.Fatalf("unbounded exploration %d", explored)
	}
	req.options[2].verified = false
	if d := buildDistribution(req, data, nil, now); d == nil || d.share[2] != 0 {
		t.Fatal("unverified exploration")
	}
	req.options = req.options[:2]
	changed := fast
	changed.tokenizer = "different"
	data[sampleKey{class, changed}] = summary
	req.options[1].target = changed
	if d := buildDistribution(req, data, nil, now); d != nil {
		t.Fatal("mixed tokenizers")
	}
	oldFacts := aggregateObservations(now.Add(65*time.Second), history)
	if st := oldFacts[sampleKey{class, fast}]; st.short.good != 0 || st.long.good != 25 {
		t.Fatalf("window mismatch %+v", st)
	}
	if len(aggregateObservations(now.Add(16*time.Minute), history)) != 0 {
		t.Fatal("stale facts retained")
	}
}

func TestR13AttemptFacts(t *testing.T) {
	// With adaptive routing off, still publish the original per-model
	// channel stats without building a tokenizer key or an adaptive plan.
	var r Relay
	bus := newFeedback("off")
	r.feedback.Store(bus)
	ch := &Channel{ID: 7, Provider: "openai", SelectedConfigID: 11}
	trace := r.newAttemptTrace(t.Context(), 1, ch, attemptSpec{model: "m", operation: "chat"}, 1, nil, "legacy")
	trace.row.FirstContentUs = trace.row.DispatchUs + 11000
	trace.row.LastContentUs = trace.row.FirstContentUs
	trace.complete(attemptResult{terminal: "completed", delivery: "delivered"}, 200, 1, true)
	trace.release()
	select {
	case fact := <-bus.facts:
		bus.refresh(time.Now(), []routeObservation{fact}, nil)
		stat := r.channelStats()["m"][ch.ID]
		if stat == nil || stat.Succeeded != 1 || stat.AvgFRTMs != 11 {
			t.Fatalf("legacy route stats missing: %+v", stat)
		}
		if fact.key.target.tokenizer != "" || bus.latest.Load().choices != nil {
			t.Fatal("unused adaptive state on legacy path")
		}
	default:
		t.Fatal("missing original channel observation")
	}

	a := invocation.Attempt{Terminal: "completed", Delivery: "delivered", FirstContentUs: 110_000, DispatchUs: 10_000, LastContentUs: 1_110_000, FirstWriteUs: 111_000, OutputTokens: 81, UsagePresent: true, Frames: 8, Stream: true}
	f := observedFact(time.Now(), sampleKey{}, a)
	if f.firstMS != 100 || f.tps != 80 || f.outcome != sampleSuccess {
		t.Fatalf("bad fact %+v", f)
	}
	a.UsagePresent = false
	if got := observedFact(time.Now(), sampleKey{}, a); got.tps != 0 {
		t.Fatal("unmetered tokens used")
	}
	a.UsagePresent = true
	a.Frames = 1
	if got := observedFact(time.Now(), sampleKey{}, a); got.tps != 0 {
		t.Fatal("single frame used for throughput")
	}
	a.Delivery = "failed"
	if got := observedFact(time.Now(), sampleKey{}, a); got.outcome != sampleClient {
		t.Fatal("client failure penalized upstream")
	}
	a.Delivery = "none"
	a.Terminal = "failed"
	a.ErrorFamily = "connect"
	a.StatusCode = 0
	if got := observedFact(time.Now(), sampleKey{}, a); got.outcome != sampleUpstream {
		t.Fatal("retry hid the original failure")
	}
}

func TestR13CursorAndShadow(t *testing.T) {
	model := "m"
	group := routeGroupModelKey{group: "default", model: model}
	sub := []ChannelSubTargetMeta{
		{ConfigID: 11, Priority: 2, APIKeyEnc: "one", Weight: 1},
		{ConfigID: 12, Priority: 2, APIKeyEnc: "two", Weight: 1},
		{ConfigID: 13, Priority: 1, APIKeyEnc: "other", Weight: 1000},
	}
	parent := &Channel{ID: 10, Provider: "openai", Models: model, Priority: 2, Weight: 1, subTargets: sub}
	candidate := &routedCandidate{ch: parent, groupName: "default", effectiveWeight: 1, effectivePriority: 2}
	snap := &routeSnapshot{revision: 11, byGroupModel: map[routeGroupModelKey][]*routedCandidate{group: {candidate}}}
	parent.routeView = snap
	key := &identity.APIKey{OrgID: 7}
	for _, mode := range []string{"active", "shadow"} {
		t.Run(mode, func(t *testing.T) {
			r := &Relay{Now: time.Now}
			bus := newFeedback(mode)
			r.feedback.Store(bus)
			newCursor := func() *routeCursor {
				c := newRouteCursor(r, key, snap, model, nil, nil, AdaptiveLatency, nil, 0)
				c.spec = attemptSpec{model: model, operation: "chat", protocol: "openai", input: 200}
				return c
			}
			cursor := newCursor()
			if _, err := cursor.next(t.Context()); err != nil {
				t.Fatal(err)
			}
			var plan routePlan
			select {
			case plan = <-bus.plans:
			default:
				t.Fatal("request failed to submit plan")
			}
			if len(plan.options) != 2 || plan.options[0].target.config != 11 || plan.options[1].target.config != 12 {
				t.Fatal("lower priority target leaked into plan")
			}
			var facts []routeObservation
			now := time.Now()
			for i, o := range plan.options {
				for range 40 {
					facts = append(facts, routeObservation{at: now.Add(-time.Second), key: sampleKey{plan.class, o.target}, outcome: sampleSuccess, firstMS: []float64{1000, 1}[i]})
				}
			}
			bus.refresh(now, facts, map[planKey]routePlan{bus.key(plan): plan})
			var fast int
			for range 6000 {
				ch, err := cursor.next(t.Context())
				if err != nil || ch.SelectedConfigID == 13 {
					t.Fatal("changed tier")
				}
				if ch.SelectedConfigID == 12 {
					fast++
				}
			}
			if mode == "active" && (fast < 3360 || fast > 3840 || bus.chose.Load() != 6000) {
				t.Fatalf("candidate shares not paced: %d", fast)
			}
			if mode == "shadow" && (fast < 2700 || fast > 3300 || bus.chose.Load() != 0 || bus.compared.Load() != 6000 || bus.different.Load() == 0) {
				t.Fatalf("shadow affected traffic or missing counters: %d", fast)
			}
			blocked := newCursor()
			blocked.targets[12] = true
			for range 4 {
				if ch, err := blocked.next(t.Context()); err != nil || ch.SelectedConfigID != 11 {
					t.Fatal("stale policy overrode live exclusion")
				}
			}
			changed := newCursor()
			changed.spec.input = 100000
			if got := changed.adaptivePick(changed.tiers[0], 0); got != nil || changed.shadow != nil {
				t.Fatal("mixed input length cohorts")
			}
			sensitive := newCursor()
			sensitive.effects = true
			if got := sensitive.adaptivePick(sensitive.tiers[0], 0); got != nil || sensitive.shadow != nil {
				t.Fatal("explored side-effect request")
			}
		})
	}
}

func TestR13LoopExit(t *testing.T) {
	var r Relay
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); r.RunRouteFeedback(ctx, "shadow") }()
	deadline := time.Now().Add(3 * time.Second)
	for r.feedback.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	b := r.feedback.Load()
	if b == nil {
		t.Fatal("loop not started")
	}
	for range 30000 {
		b.record(routeObservation{at: time.Now()})
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("loop did not terminate")
	}
	if r.feedback.Load() != nil {
		t.Fatal("stale feedback remained after drain")
	}
}

func TestR13WarmUpWithoutJump(t *testing.T) {
	now := time.Now()
	class := workClass{model: "warm", operation: "chat"}
	for _, count := range []int{2, 3, 9} {
		p := routePlan{class: class}
		stats := map[sampleKey]routeSummary{}
		for i := range count {
			target := routeTarget{parent: uint64(1 + i)}
			p.options = append(p.options, routeOption{target: target, weight: 1, verified: true})
			successes := minSuccesses - 1
			if i == 0 {
				successes++
			}
			stats[sampleKey{class, target}] = routeSummary{long: routeStats{good: successes, p90: 100}}
		}
		last := buildDistribution(p, stats, nil, now)
		for tick := 1; tick <= count+12; tick++ {
			if tick < count {
				stats[sampleKey{class, p.options[tick].target}] = routeSummary{long: routeStats{good: minSuccesses, p90: 100}}
			}
			next := buildDistribution(p, stats, last, now.Add(time.Duration(tick)*refreshInterval))
			var mass, explore float64
			for i, share := range next.share {
				if math.Abs(share-last.share[i]) > .100001 || share < 0 || math.IsNaN(share) {
					t.Fatalf("candidates %d tick %d jump %v -> %v", count, tick, last.share, next.share)
				}
				if next.cold[i] {
					explore += share
				}
				mass += share
			}
			if explore > .020001 || math.Abs(mass-1) > 1e-8 {
				t.Fatalf("mass %.8f cold %.8f", mass, explore)
			}
			last = next
		}
		for _, share := range last.share {
			if math.Abs(share-1/float64(count)) > 1e-6 {
				t.Fatalf("did not converge %v", last.share)
			}
		}
	}
}
