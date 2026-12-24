package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewUpstreamTransportIgnoresAmbientHTTPProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")

	if tr := NewUpstreamTransport(nil, nil); tr.Proxy != nil {
		t.Fatal("expected NewUpstreamTransport(nil, nil).Proxy == nil")
	}

	var srvHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srvHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5.2"}]}`))
	}))
	defer srv.Close()

	// allowPrivate=true reaches local test server directly without dialing dead 127.0.0.1:1 proxy.
	resp, err := NewGuardedClient(2*time.Second, true).Get(srv.URL + "/v1/models")
	if err != nil {
		t.Fatalf("guarded allowPrivate=true should bypass ambient HTTP_PROXY and reach local test server directly: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || srvHits.Load() != 1 {
		t.Fatalf("unexpected direct response status=%d hits=%d", resp.StatusCode, srvHits.Load())
	}

	// allowPrivate=false still blocks dialing 127.0.0.1.
	if _, err := NewGuardedClient(2*time.Second, false).Get(srv.URL + "/v1/models"); err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected ssrf blocked error for 127.0.0.1 when allowPrivate=false, got: %v", err)
	}

	// Guarded client must never bounce metadata IPs through a live ambient HTTP_PROXY.
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxySrv.Close()

	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	if _, err := NewGuardedClient(2*time.Second, true).Get("http://169.254.169.254/latest/meta-data/"); err == nil {
		t.Fatal("metadata request must fail even with allowPrivate=true and live HTTP_PROXY")
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("guarded client leaked metadata request to ambient HTTP_PROXY (%d hits)", proxyHits.Load())
	}

	// ProbeChannel with guarded=true must keep blocking 127.0.0.1 and never route 169.254.169.254 via env proxy.
	rel := &Relay{Client: NewUpstreamClient(2 * time.Second)}
	prLoopback := rel.ProbeChannel(context.Background(), "sk-test", srv.URL, "openai", true)
	if prLoopback.OK || len(prLoopback.Tried) == 0 || prLoopback.Tried[0].Note != "ssrf blocked" {
		t.Fatalf("expected loopback probe to be ssrf blocked, got: %+v", prLoopback)
	}

	prMeta := rel.ProbeChannel(context.Background(), "sk-test", "http://169.254.169.254", "openai", true)
	if prMeta.OK || proxyHits.Load() != 0 {
		t.Fatalf("expected metadata probe blocked without proxy fallback, got ok=%v proxyHits=%d", prMeta.OK, proxyHits.Load())
	}
}

func TestEnvProxyClientForProbeSSRFGuards(t *testing.T) {
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer proxySrv.Close()

	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	for _, blocked := range []string{
		"http://127.0.0.1:8080/v1",
		"http://169.254.169.254/latest/meta-data",
		"http://localhost:8080/v1",
		"http://internal.localhost/v1",
		"http://10.0.0.5/v1",
	} {
		cl, cleanup := envProxyClientForProbe(context.Background(), blocked, true, false)
		if cl != nil {
			cleanup()
			t.Fatalf("envProxyClientForProbe should reject %q under guarded=true, allowPrivate=false", blocked)
		}
	}

	cl, cleanup := envProxyClientForProbe(context.Background(), "https://8.8.8.8/v1", true, false)
	if cl == nil {
		t.Fatal("envProxyClientForProbe should allow public literal IP when HTTP_PROXY is set")
	}
	cleanup()
}

func TestCandidateBaseURLsForProviderPrioritizesArkAndGemini(t *testing.T) {
	volc := candidateBaseURLsForProvider("https://ark.cn-beijing.volces.com", "doubao")
	if len(volc) == 0 || volc[0] != "https://ark.cn-beijing.volces.com/api/v3" {
		t.Fatalf("volces candidates = %v, want /api/v3 first", volc)
	}

	gem := candidateBaseURLsForProvider("https://generativelanguage.googleapis.com", "gemini")
	if len(gem) == 0 || gem[0] != "https://generativelanguage.googleapis.com/v1beta" {
		t.Fatalf("gemini candidates = %v, want /v1beta first", gem)
	}

	compat := candidateBaseURLsForProvider("https://juyuan-api.com", "doubao")
	if len(compat) == 0 || compat[0] != "https://juyuan-api.com/v1" {
		t.Fatalf("compat candidates = %v, want /v1 first", compat)
	}
}
