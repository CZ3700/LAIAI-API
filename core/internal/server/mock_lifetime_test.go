package server

import (
	"errors"
	"net"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A surviving listener can call t.Errorf on the finished child while an
// unrelated test runs. Verify ownership without sending a late HTTP request.
func TestRelayFixtureLifetime(t *testing.T) {
	var platform, own *httptest.Server
	var hits atomic.Int64
	t.Run("channel owner", func(t *testing.T) {
		platform = mockUpstreamJSON(t, 5, 7)
		own = byokMockUpstream(t, &hits, "test-fixture", 200)
	})
	for name, s := range map[string]*httptest.Server{"platform": platform, "owner": own} {
		if s == nil {
			t.Fatalf("missing %s server", name)
		}
		t.Cleanup(s.Close)
		if err := s.Listener.Close(); !errors.Is(err, net.ErrClosed) {
			t.Errorf("%s listener survived its owner: %v", name, err)
		}
	}
}
