package relay

import (
	"net/http"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
)

// The same key is limited within a fixed minute and gets a new budget
// exactly at the boundary. No request or retry may borrow the next window.
func TestR10KeyMinuteRollover(t *testing.T) {
	var r Relay
	end := time.Unix(1800000000, 0)
	now := end.Add(-time.Nanosecond)
	r.windows.Now = func() time.Time { return now }
	a := &identity.APIKey{ID: 17, RPMLimit: 1}
	b := &identity.APIKey{ID: 18, RPMLimit: 1}
	check := func(k *identity.APIKey, want int) {
		t.Helper()
		code, _, ok := r.keyWindow(t.Context(), k)
		if code != want || ok != (want == 0) {
			t.Fatalf("minute offset %v code=%d allowed=%t want=%d", now.Sub(end), code, ok, want)
		}
	}
	check(a, 0)
	check(a, http.StatusTooManyRequests)
	check(b, 0)
	check(a, http.StatusTooManyRequests)
	now = end
	check(a, 0)
	check(a, http.StatusTooManyRequests)
	check(b, 0)
	check(b, http.StatusTooManyRequests)
}
