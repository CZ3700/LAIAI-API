package adapterhost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A trial uses two independent processes and state machines. Collect a
// complete distribution even when one stream stops at the hard limit.
const (
	streamRounds = 1000
	streamLength = 500
)

type streamObservation struct {
	Round     int     `json:"round"`
	Lane      int     `json:"lane"`
	Verdict   string  `json:"verdict"`
	OpenNS    int64   `json:"open_ns"`
	EventNS   []int64 `json:"event_ns"`
	Delivered int     `json:"delivered"`
}

func (o streamObservation) valid() bool {
	if o.Round < 1 || o.Round > streamRounds || o.Lane < 1 || o.Lane > 2 || o.OpenNS <= 0 || o.Delivered < 0 ||
		len(o.EventNS) > streamLength || slices.ContainsFunc(o.EventNS, func(n int64) bool { return n <= 0 }) {
		return false
	}
	switch o.Verdict {
	case "ok":
		return o.Delivered == streamLength && len(o.EventNS) == streamLength
	case "open":
		return o.Delivered == 0 && len(o.EventNS) == 0
	case "timeout", "transform", "mismatch":
		return o.Delivered+1 == len(o.EventNS)
	}
	return false
}

func TestStreamTrialVerdicts(t *testing.T) {
	sample := streamObservation{Round: 1, Lane: 2, Verdict: "timeout", OpenNS: 1, EventNS: []int64{1, 2}, Delivered: 1}
	if !sample.valid() {
		t.Fatal("lost timeout")
	}
	sample.Verdict = "ok"
	if sample.valid() {
		t.Fatal("short success")
	}
	sample.EventNS = make([]int64, streamLength)
	sample.Delivered = streamLength
	if sample.valid() {
		t.Fatal("invalid timing")
	}
	for i := range sample.EventNS {
		sample.EventNS[i] = 1
	}
	if !sample.valid() {
		t.Fatal("lost success")
	}
	sample.Lane = 3
	if sample.valid() {
		t.Fatal("bad lane")
	}
}

func runTrialStream(ctx context.Context, config Config, round, lane int, ready chan<- struct{}, start <-chan struct{}) streamObservation {
	o := streamObservation{Round: round, Lane: lane, EventNS: make([]int64, 0, streamLength)}
	label := fmt.Sprintf("lane-%d-round-%d-", lane, round)
	input := json.RawMessage(`{"value":"` + label + `"}`)
	at := time.Now()
	s, err := Open(ctx, config, testScript, strings.Repeat("b", 64), "chat.text")
	o.OpenNS = time.Since(at).Nanoseconds()
	ready <- struct{}{}
	<-start
	if err != nil {
		o.Verdict = "open"
		return o
	}
	defer s.Close()
	for i := 1; i <= streamLength; i++ {
		at = time.Now()
		out, err := s.Call(ctx, "decodeEvent", uint64(i), input)
		o.EventNS = append(o.EventNS, time.Since(at).Nanoseconds())
		if err != nil {
			o.Verdict = "transform"
			if errors.Is(err, ErrTimeout) {
				o.Verdict = "timeout"
			}
			return o
		}
		if string(out) != fmt.Sprintf(`{"text":"%s%d"}`, label, i) {
			o.Verdict = "mismatch"
			return o
		}
		o.Delivered++
	}
	o.Verdict = "ok"
	return o
}

func TestE02StreamTrial(t *testing.T) {
	output := os.Getenv("LAIAI_E02_TRIAL")
	if output == "" {
		t.Skip("requires a dedicated output file and isolated worker build")
	}
	if !filepath.IsAbs(output) || eventBudget != 10*time.Millisecond {
		t.Fatal("trial requires an absolute output path and the original event budget")
	}
	exe := filepath.Join(t.TempDir(), "adapter-worker")
	if err := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "../../cmd/adapter-worker").Run(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	config := Config{Worker: exe, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}
	file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	enc := json.NewEncoder(file)
	t.Logf("worker=%s events=%d rounds=%d", config.SHA256, streamLength, streamRounds)
	bad := 0
	for i := 1; i <= streamRounds; i++ {
		ready, start := make(chan struct{}, 2), make(chan struct{})
		results := make(chan streamObservation, 2)
		for lane := 1; lane <= 2; lane++ {
			go func() { results <- runTrialStream(t.Context(), config, i, lane, ready, start) }()
		}
		<-ready
		<-ready
		close(start)
		pair := []streamObservation{<-results, <-results}
		if pair[0].Lane == 2 {
			pair[0], pair[1] = pair[1], pair[0]
		}
		for j, o := range pair {
			if !o.valid() || o.Lane != j+1 || o.Round != i {
				t.Fatal("invalid observation")
			}
			if err := enc.Encode(o); err != nil {
				t.Fatal(err)
			}
			if o.Verdict != "ok" {
				bad++
			}
		}
		if i%100 == 0 {
			t.Logf("rounds=%d interrupted=%d", i, bad)
		}
	}
	if err := file.Sync(); err != nil {
		t.Fatal(err)
	}
	if bad != 0 {
		t.Errorf("%d interrupted streams", bad)
	}
}
