package relay

import (
	"testing"
)

func TestWeightedPickExactRatioAndZeroWeight(t *testing.T) {
	ch1 := &Channel{ID: 1, Name: "c1", Weight: 1}
	ch2 := &Channel{ID: 2, Name: "c2", Weight: 3}
	tier := []*Channel{ch1, ch2}

	const iterations = 10000
	counts := map[uint64]int{}
	for range iterations {
		picked := weightedPick(tier, nil)
		if picked == nil {
			t.Fatal("weightedPick returned nil")
		}
		counts[picked.ID]++
	}

	ratio1 := float64(counts[1]) / float64(iterations)
	ratio2 := float64(counts[2]) / float64(iterations)
	if ratio1 < 0.22 || ratio1 > 0.28 {
		t.Fatalf("weight=1 share = %.4f, want ~0.25 (counts=%v)", ratio1, counts)
	}
	if ratio2 < 0.72 || ratio2 > 0.78 {
		t.Fatalf("weight=3 share = %.4f, want ~0.75 (counts=%v)", ratio2, counts)
	}

	// All-zero weights must fall back uniformly without panic or skew.
	z1 := &Channel{ID: 11, Name: "z1", Weight: 0}
	z2 := &Channel{ID: 12, Name: "z2", Weight: 0}
	zeroTier := []*Channel{z1, z2}
	zeroCounts := map[uint64]int{}
	for range 2000 {
		picked := weightedPick(zeroTier, nil)
		if picked == nil {
			t.Fatal("weightedPick(zero weights) returned nil")
		}
		zeroCounts[picked.ID]++
	}
	zeroShare := float64(zeroCounts[11]) / 2000.0
	if zeroShare < 0.42 || zeroShare > 0.58 {
		t.Fatalf("zero-weight uniform fallback share = %.4f, want ~0.50 (counts=%v)", zeroShare, zeroCounts)
	}

	// Health score multiplier must proportionally affect selection distribution.
	h1 := &Channel{ID: 21, Name: "h1", Weight: 10}
	h2 := &Channel{ID: 22, Name: "h2", Weight: 10}
	healthCounts := map[uint64]int{}
	healthFn := func(id uint64) float64 {
		if id == 21 {
			return 0.1
		}
		return 1.0
	}
	for range 5000 {
		picked := weightedPick([]*Channel{h1, h2}, healthFn)
		healthCounts[picked.ID]++
	}
	hShare := float64(healthCounts[21]) / 5000.0
	if hShare < 0.06 || hShare > 0.13 {
		t.Fatalf("health-weighted share = %.4f, want ~0.091 (counts=%v)", hShare, healthCounts)
	}
}
