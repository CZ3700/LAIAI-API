//go:build relaypressure

package adapterhost

import (
	"encoding/json"
	"runtime"
	"testing"
)

// The first two streams use identical inputs in the matched groups.
// Alternate which group goes first. Do not replace interrupted streams.
func TestE02PairedStreamTrial(t *testing.T) {
	if runtime.GOMAXPROCS(0) != 2 {
		t.Fatal("paired trial requires host GOMAXPROCS=2")
	}
	config, file := openStreamTrial(t, "LAIAI_E02_PAIRED")
	enc := json.NewEncoder(file)
	if err := enc.Encode(map[string]any{
		"format": 1, "worker": config.SHA256, "go": runtime.Version(), "os": runtime.GOOS,
		"arch": runtime.GOARCH, "processors": 2, "rounds": streamRounds, "events": streamLength,
		"budget_ns": eventBudget.Nanoseconds(),
	}); err != nil {
		t.Fatal(err)
	}
	bad := 0
	for i := 1; i <= streamRounds; i++ {
		widths := [2]int{2, 4}
		if i%2 == 0 {
			widths = [2]int{4, 2}
		}
		for _, width := range widths {
			group := trialGroup(t, config, i, width)
			for _, s := range group {
				if !s.validWidth(width) {
					t.Fatal("invalid trial data")
				}
				if s.Verdict != "ok" {
					bad++
				}
			}
			if err := enc.Encode(group); err != nil {
				t.Fatal(err)
			}
			if len(slots) != 0 {
				t.Fatal("worker slot not returned")
			}
		}
		if i%100 == 0 {
			t.Logf("paired rounds=%d interrupted=%d", i, bad)
		}
	}
	if err := file.Sync(); err != nil {
		t.Fatal(err)
	}
	if bad > 0 {
		t.Errorf("%d interrupted streams", bad)
	}
}
