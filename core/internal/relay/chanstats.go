package relay

import (
	"slices"
	"time"
)

// The legacy policies keep their original meaning. Both now consume
// completed attempt observations, including failures before a retry. The
// request path never performs a logs query to select a channel.
const chanStatsMinSample = 10

type ChanStat struct {
	Calls, Succeeded, P50Ms, P95Ms, AvgFRTMs int
}

func (s *ChanStat) SuccessRate() float64 {
	if s == nil || s.Calls == 0 {
		return 0
	}
	return float64(s.Succeeded) / float64(s.Calls)
}
func (s *ChanStat) Sampled() bool { return s != nil && s.Calls >= chanStatsMinSample }

func (r *Relay) channelStats() map[string]map[uint64]*ChanStat {
	bus := r.feedback.Load()
	if bus == nil {
		return nil
	}
	snap := bus.latest.Load()
	if snap == nil || time.Since(snap.at) > expiry {
		return nil
	}
	return snap.legacy
}

func aggregateChanStats(now time.Time, facts []routeObservation) map[string]map[uint64]*ChanStat {
	type index struct {
		model string
		id    uint64
	}
	type bucket struct {
		ChanStat
		duration []int
		first    float64
	}
	agg := map[index]*bucket{}
	for _, f := range facts {
		if age := now.Sub(f.at); age < 0 || age >= slowWindow || f.outcome != sampleSuccess && f.outcome != sampleUpstream {
			continue
		}
		k := index{f.key.class.model, f.key.target.parent}
		b := agg[k]
		if b == nil {
			b = &bucket{}
			agg[k] = b
		}
		b.Calls++
		if f.outcome == sampleSuccess {
			b.Succeeded++
			b.first += f.firstMS
			if f.durationMS > 0 {
				b.duration = append(b.duration, max(1, int(f.durationMS)))
			}
		}
	}
	out := map[string]map[uint64]*ChanStat{}
	for k, b := range agg {
		if n := len(b.duration); n > 0 {
			slices.Sort(b.duration)
			b.P50Ms = b.duration[pctIdx(50, n)]
			b.P95Ms = b.duration[pctIdx(95, n)]
		}
		if b.Succeeded > 0 {
			b.AvgFRTMs = int(b.first / float64(b.Succeeded))
		}
		if out[k.model] == nil {
			out[k.model] = map[uint64]*ChanStat{}
		}
		st := b.ChanStat
		out[k.model][k.id] = &st
	}
	return out
}

func pctIdx(p, n int) int {
	return min(n-1, max(0, (p*n+99)/100-1))
}
