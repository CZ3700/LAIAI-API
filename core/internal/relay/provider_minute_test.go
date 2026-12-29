package relay

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

// Two gateways with different channel IDs still share the provider's minute.
// Clock injection is confined to this test. The HTTP tests use real clocks.
func TestR10ProviderMinuteRollover(t *testing.T) {
	red := testredis.Start(t)
	edge := time.Unix(1800000000, 0)
	now := edge.Add(-time.Nanosecond)
	gateways := [2]*Relay{{}, {}}
	for _, r := range gateways {
		r.ConfigureRates(admission.RatePolicy{ProviderRPM: map[string]int{"volcengine": 2, "other": 1}}, red)
		r.windows.Now = func() time.Time { return now }
	}
	call := 0
	dispatch := func(node int, provider string, want int) {
		t.Helper()
		call++
		channel := &Channel{ID: uint64(node + 1), Provider: provider}
		receipt, code := gateways[node].DispatchWindow(t.Context(), channel, fmt.Sprintf("provider-%d", call), 1)
		if code != want || (receipt != nil) != (want == 0) {
			t.Fatalf("dispatch %d at offset %v returned %d, receipt=%t, want %d", call, now.Sub(edge), code, receipt != nil, want)
		}
		if receipt != nil && receipt.Window != now.Unix()/60 {
			t.Fatal("receipt charged another minute")
		}
	}
	dispatch(0, "volcengine", 0)
	dispatch(1, "VolcEngine", 0)
	dispatch(0, "volcengine", http.StatusTooManyRequests)
	dispatch(1, "other", 0)
	dispatch(0, "other", http.StatusTooManyRequests)

	now = edge
	dispatch(1, "volcengine", 0)
	dispatch(0, "volcengine", 0)
	dispatch(1, "volcengine", http.StatusTooManyRequests)
	dispatch(0, "other", 0)
	if err := red.Close(); err != nil {
		t.Fatal(err)
	}
	dispatch(0, "volcengine", http.StatusServiceUnavailable)
	now = edge.Add(time.Minute)
	dispatch(1, "volcengine", http.StatusServiceUnavailable)
}
