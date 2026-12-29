package relay

import (
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

const (
	AdaptiveLatency    = "latency-v2"
	AdaptiveThroughput = "throughput-v2"
	refreshInterval    = 10 * time.Second
	fastWindow         = time.Minute
	slowWindow         = 15 * time.Minute
	expiry             = 30 * time.Second
	minSuccesses       = 20
)

type workClass struct {
	model, operation, protocol string
	stream                     bool
	input                      uint8
}

func inputClass(n int64) uint8 {
	switch {
	case n <= 0:
		return 0
	case n <= 1024:
		return 1
	case n <= 8192:
		return 2
	case n <= 32768:
		return 3
	default:
		return 4
	}
}

type routeTarget struct {
	parent, config, revision uint64
	tokenizer                string
}

type sampleKey struct {
	class  workClass
	target routeTarget
}
type outcome uint8

const (
	sampleUnknown outcome = iota
	sampleSuccess
	sampleUpstream
	sampleClient
	sampleRefusal
)

type routeObservation struct {
	key                               sampleKey
	at                                time.Time
	outcome                           outcome
	firstMS, queueMS, tps, durationMS float64
	output                            int64
}

func observedFact(at time.Time, k sampleKey, a invocation.Attempt) routeObservation {
	f := routeObservation{at: at, key: k}
	switch {
	case a.Delivery == "failed" || a.Delivery == "canceled" || a.ErrorFamily == "client" || a.FirstWriteUs-a.FirstContentUs > 100000:
		f.outcome = sampleClient
	case a.Terminal == "refused" || a.ErrorFamily == "rejected" || a.ErrorFamily == "rate":
		f.outcome = sampleRefusal
	case a.Terminal == "failed" || a.Terminal == "timeout" || a.Terminal == "truncated":
		f.outcome = sampleUpstream
	case a.Terminal == "completed" && a.Delivery == "delivered" && a.FirstContentUs > a.DispatchUs:
		f.outcome = sampleSuccess
		f.firstMS = float64(a.FirstContentUs-a.DispatchUs) / 1000
		f.queueMS = float64(a.QueueUs) / 1000
		if a.LastContentUs >= a.FirstContentUs {
			f.durationMS = float64(a.LastContentUs-a.DispatchUs) / 1000
		}
		if a.UsagePresent && a.OutputTokens > 0 {
			f.output = a.OutputTokens
		}
		// Count only time after the first token. A single burst, estimates
		// or a near-zero denominator must not manufacture infinite speed.
		span := a.LastContentUs - a.FirstContentUs
		if a.Stream && a.Frames >= 2 && span >= 200000 && f.output > 1 {
			f.tps = float64(f.output-1) * 1e6 / float64(span)
		}
	}
	return f
}

type routeStats struct {
	good, bad, client, refused, metered int
	p90, queue, tps                     float64
	median                              int64
}
type routeSummary struct{ short, long routeStats }
type windowBuffer struct {
	routeStats
	arrivals, speeds []float64
	lengths          []int64
}

func (w *windowBuffer) add(f routeObservation) {
	switch f.outcome {
	case sampleClient:
		w.client++
	case sampleUpstream:
		w.bad++
	case sampleRefusal:
		w.refused++
	case sampleSuccess:
		if f.firstMS <= 0 {
			return
		}
		w.good++
		w.arrivals = append(w.arrivals, f.firstMS)
		w.queue += f.queueMS
		if f.tps > 0 && !math.IsInf(f.tps, 0) {
			w.speeds = append(w.speeds, f.tps)
		}
		if f.output > 0 {
			w.lengths = append(w.lengths, f.output)
		}
	}
}
func (w *windowBuffer) stats() routeStats {
	s := w.routeStats
	if s.good > 0 {
		sort.Float64s(w.arrivals)
		s.p90 = w.arrivals[pctIdx(90, s.good)]
		s.queue /= float64(s.good)
	}
	if n := len(w.speeds); n > 0 {
		s.metered = n
		sort.Float64s(w.speeds)
		s.tps = w.speeds[pctIdx(50, n)]
	}
	if n := len(w.lengths); n > 0 {
		slices.Sort(w.lengths)
		s.median = w.lengths[pctIdx(50, n)]
	}
	return s
}

func aggregateObservations(now time.Time, history []routeObservation) map[sampleKey]routeSummary {
	type pair struct{ short, long windowBuffer }
	buf := make(map[sampleKey]*pair)
	for _, f := range history {
		age := now.Sub(f.at)
		if age < 0 || age >= slowWindow || f.outcome == sampleUnknown {
			continue
		}
		w := buf[f.key]
		if w == nil {
			w = &pair{}
			buf[f.key] = w
		}
		w.long.add(f)
		if age < fastWindow {
			w.short.add(f)
		}
	}
	result := make(map[sampleKey]routeSummary, len(buf))
	for key, w := range buf {
		result[key] = routeSummary{short: w.short.stats(), long: w.long.stats()}
	}
	return result
}

type routeOption struct {
	target   routeTarget
	weight   float64
	verified bool
}
type routePlan struct {
	class      workClass
	throughput bool
	output     int64
	options    []routeOption
}
type routeDistribution struct {
	at       time.Time
	share    []float64
	cold     []bool
	sequence *atomic.Uint64
}

func (d *routeDistribution) fresh(now time.Time) bool {
	return d != nil && !d.at.After(now) && now.Sub(d.at) <= expiry
}
func (d *routeDistribution) selectIndex(allowExplore bool) int {
	// One exploration opportunity per 50 eligible requests, including the
	// first 50. Changing the snapshot does not restart the counter.
	explore := allowExplore && d.sequence != nil && d.sequence.Add(1)%50 == 0
	var sum float64
	for i, p := range d.share {
		if d.cold[i] == explore {
			sum += p
		}
	}
	if sum == 0 {
		return -1
	}
	x := rand.Float64() * sum
	for i, p := range d.share {
		if d.cold[i] == explore && p > 0 {
			x -= p
			if x < 0 {
				return i
			}
		}
	}
	return -1
}

// Only compare within a single authorized priority tier. The control loop
// publishes probabilities, never a substitute for a live dispatch permit.
func buildDistribution(plan routePlan, data map[sampleKey]routeSummary, old *routeDistribution, now time.Time) *routeDistribution {
	n := len(plan.options)
	if n < 2 {
		return nil
	}
	d := &routeDistribution{at: now, share: make([]float64, n), cold: make([]bool, n)}
	base := make([]float64, n)
	chosen := make([]routeStats, n)
	var baseSum, coldSum float64
	var medians []int64
	allMetered := true
	for i, o := range plan.options {
		if o.weight <= 0 || math.IsNaN(o.weight) || math.IsInf(o.weight, 0) {
			return nil
		}
		if plan.throughput && (o.target.tokenizer == "" || o.target.tokenizer != plan.options[0].target.tokenizer) {
			return nil
		}
		st := data[sampleKey{plan.class, o.target}]
		current := st.long
		if st.short.good >= minSuccesses {
			current = st.short
		}
		if current.good < minSuccesses || current.p90 <= 0 {
			d.cold[i] = true
			if o.verified && st.short.bad == 0 && st.long.bad <= st.long.good {
				coldSum += o.weight
			}
			continue
		}
		chosen[i] = current
		if current.metered < minSuccesses || current.tps <= 0 {
			allMetered = false
		}
		if current.median > 0 {
			medians = append(medians, current.median)
		}
		baseSum += o.weight
		base[i] = o.weight
	}
	if baseSum == 0 {
		return nil
	}
	remaining := plan.output
	if remaining <= 0 && len(medians) > 0 {
		slices.Sort(medians)
		remaining = medians[pctIdx(50, len(medians))]
	}
	explore := 0.0
	if coldSum > 0 {
		explore = .02
		d.sequence = &atomic.Uint64{}
		if old != nil && old.sequence != nil {
			d.sequence = old.sequence
		}
	}
	var sum float64
	for i, s := range chosen {
		if d.cold[i] {
			continue
		}
		estimate := s.queue + s.p90
		if plan.throughput && allMetered && remaining > 0 {
			estimate += 1000 * float64(remaining) / s.tps
		}
		reliability := float64(s.good+1) / float64(s.good+s.bad+2)
		d.share[i] = base[i] * reliability * reliability / math.Max(estimate, 1)
		sum += d.share[i]
		base[i] = (1 - explore) * base[i] / baseSum
	}
	if sum <= 0 || math.IsInf(sum, 0) {
		return nil
	}
	for i, o := range plan.options {
		if d.cold[i] {
			st := data[sampleKey{plan.class, o.target}]
			if coldSum > 0 && o.verified && st.short.bad == 0 && st.long.bad <= st.long.good {
				d.share[i] = explore * o.weight / coldSum
				base[i] = d.share[i]
			}
		} else {
			d.share[i] *= (1 - explore) / sum
		}
	}
	step := 0.1
	// Rebase only the warm mass. A promotion must start from its actual
	// exploration share, even if that promotion empties the cold pool.
	if old.fresh(now) && len(old.share) == n {
		var previous float64
		for i, x := range old.share {
			if !d.cold[i] {
				previous += x
			}
		}
		if previous > 0 {
			for i, x := range old.share {
				if d.cold[i] {
					continue
				}
				base[i] = x * (1 - explore) / previous
				// Rescaling after a membership change spends part of the
				// same movement budget. Eligibility always takes precedence.
				step = min(step, max(0, 0.1-math.Abs(base[i]-x)))
			}
		}
	}
	// Convex interpolation preserves the sum and bounds every change. Hard
	// admission exclusions are handled before planning, never interpolated.
	var largest float64
	for i, x := range d.share {
		largest = math.Max(largest, math.Abs(x-base[i]))
	}
	if largest > step {
		for i, x := range d.share {
			d.share[i] = base[i] + (x-base[i])*step/largest
		}
	}
	return d
}
