package relay

import (
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/testredis"
)

func TestR06ReplaySafety(t *testing.T) {
	good := retryGate{canRebuild: true, safeReplay: true, retryable: true, poolAllowed: true, targetAllowed: true, calls: 1, maxCalls: 3, leftMs: 200, waitMs: 50, minWorkMs: 150}
	if !canSendAgain(good) {
		t.Fatal("at boundary")
	}
	for i, mutate := range []func(*retryGate){
		func(g *retryGate) { g.committed = true }, func(g *retryGate) { g.canceled = true }, func(g *retryGate) { g.canRebuild = false }, func(g *retryGate) { g.safeReplay = false }, func(g *retryGate) { g.retryable = false }, func(g *retryGate) { g.poolAllowed = false }, func(g *retryGate) { g.targetAllowed = false }, func(g *retryGate) { g.calls = 3 }, func(g *retryGate) { g.leftMs = 199 }, func(g *retryGate) { g.waitMs = -1 },
	} {
		g := good
		mutate(&g)
		if canSendAgain(g) {
			t.Errorf("unsafe gate %d", i)
		}
	}
	for _, tc := range []struct {
		code                   int
		sent, effects, allowed bool
		kind                   string
	}{
		{0, false, true, true, ""}, {0, true, true, false, ""}, {0, true, false, false, ""}, {503, true, true, false, ""}, {503, true, false, true, ""}, {401, true, true, true, ""}, {429, true, true, true, ""}, {524, true, false, false, ""}, {504, true, false, false, ""}, {400, true, false, false, ""}, {503, true, false, false, "context_length_exceeded"}, {422, true, false, false, "invalid_request_error"}, {307, true, false, false, ""},
	} {
		if policyReplay(tc.code, tc.kind, tc.sent, tc.effects, true) != tc.allowed {
			t.Errorf("bad decision %+v", tc)
		}
	}
	var sends atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		c, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			c.Close()
		}
	}))
	defer up.Close()
	q, _ := http.NewRequest(http.MethodPost, up.URL, strings.NewReader("create"))
	resp, sent, err := sendOnce(up.Client(), q)
	if resp != nil || err == nil || !sent || sends.Load() != 1 || q.GetBody != nil {
		t.Fatalf("lost ack: sent=%t err=%v count=%d", sent, err, sends.Load())
	}
}

func TestR06GlobalBudget(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	for _, v := range []string{"17", now.Add(17 * time.Second).UTC().Format(http.TimeFormat)} {
		if d := retryAfter(v, now); d != 17*time.Second {
			t.Errorf("delay %v=%v", v, d)
		}
	}
	for _, distributed := range []bool{false, true} {
		t.Run(fmt.Sprint(distributed), func(t *testing.T) {
			a, b := &Relay{}, &Relay{}
			if distributed {
				a.invRedis = testredis.Start(t)
				b.invRedis = a.invRedis
			} else {
				b = a
			}
			ctx := context.Background()
			var ok atomic.Int32
			var wg sync.WaitGroup
			for i := range 100 {
				r := []*Relay{a, b}[i%2]
				wg.Go(func() {
					if allowed, _ := r.retryTokens(ctx, "pool", retrySpend, 0); allowed {
						ok.Add(1)
					}
				})
			}
			wg.Wait()
			if ok.Load() != 10 {
				t.Fatalf("burst=%d", ok.Load())
			}
			for range 100 {
				a.retryTokens(ctx, "pool", retryCredit, 0)
			}
			for i := range 11 {
				if allowed, _ := b.retryTokens(ctx, "pool", retrySpend, 0); allowed != (i < 10) {
					t.Errorf("replenished attempt %d", i)
				}
			}
			a.retryTokens(ctx, "pool", retryCool, 17*time.Second)
			b.retryTokens(ctx, "pool", retryCool, time.Second)
			if ok, wait := b.retryTokens(ctx, "pool", retryCredit, 0); ok || wait < 15*time.Second || wait > 17*time.Second {
				t.Errorf("cooldown ok=%v wait=%v", ok, wait)
			}
			if ok, _ := b.retryTokens(ctx, "other", retryCredit, 0); !ok {
				t.Error("independent capacity blocked")
			}
		})
	}
}

func TestR06DelayedError(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/delay" {
			w.Header().Set("Content-Encoding", "gzip")
		}
		w.WriteHeader(400)
		w.(http.Flusher).Flush()
		if r.URL.Path == "/stall" {
			<-r.Context().Done()
			return
		}
		time.Sleep(40 * time.Millisecond)
		payload := `{"error":{"code":400,"message":"private text"}}`
		if r.URL.Path == "/delay" {
			fmt.Fprint(w, payload)
			return
		}
		gz := gzip.NewWriter(w)
		defer gz.Close()
		if r.URL.Path == "/big" {
			payload = `{"error":{"type":"insufficient_quota"}}` + strings.Repeat(" ", maxErrorBodyBytes)
		}
		fmt.Fprint(gz, payload)
	}))
	defer up.Close()
	for _, path := range []string{"/delay", "/gzip", "/big", "/stall"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, up.URL+path, strings.NewReader("data"))
		req.Header.Set("Accept-Encoding", "gzip")
		resp, err := up.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		start := time.Now()
		body, truncated := readRejection(resp, cancel)
		cancel()
		if time.Since(start) > time.Second {
			t.Error("unbounded error read")
		}
		if path == "/big" || path == "/stall" {
			if !truncated || len(body) != 0 || classifyUpstreamError("", 400, body).DisableChannel {
				t.Errorf("%s incomplete error was used", path)
			}
			continue
		}
		if truncated || upstreamErrorCode("", body) != "400" {
			t.Errorf("%s lost integer code", path)
		}
	}
	if toStr(float64(400)) != "400" || upstreamErrorCode("", []byte(`{"error":{"code":123456789012345678900}}`)) != "123456789012345678900" {
		t.Error("numeric code lost precision")
	}
}

func TestR06AccountRejection(t *testing.T) {
	for _, tc := range []struct {
		body string
		next bool
	}{
		{`{"error":{"type":"invalid_request_error","message":"Your credit balance is too low"}}`, true},
		{`{"error":{"type":"invalid_request_error","message":"billing argument malformed"}}`, false},
		{`{"error":{"type":"invalid_request_error","message":"insufficient balance","code":"context_length_exceeded"}}`, false},
		{`{"error":{"type":"invalid_request_error","message":"malformed payload"}}`, false},
	} {
		body := []byte(tc.body)
		d := classifyUpstreamError("openai", 400, body)
		var b retryBudget
		b.reject(t.Context(), &Relay{}, &http.Response{StatusCode: 400}, upstreamErrorCode("", body), d, true)
		if b.again != tc.next {
			t.Errorf("decision %v for %s", b.again, tc.body)
		}
	}
}

// Retry pressure belongs to the receiving pool. A collection of unhealthy
// origins cannot each transfer their full burst allowance to one backup.
func TestR06ReceivingPool(t *testing.T) {
	for _, distributed := range []bool{false, true} {
		t.Run(fmt.Sprint(distributed), func(t *testing.T) {
			a, b := &Relay{}, &Relay{}
			if distributed {
				a.invRedis = testredis.Start(t)
				b.invRedis = a.invRedis
			} else {
				b = a
			}
			ctx := t.Context()
			backup, err := http.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:30201/complete", nil)
			if err != nil {
				t.Fatal(err)
			}
			dest := poolID(backup)
			n := 0
			for i := range 30 {
				src, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("http://127.0.0.1:%d/complete", 30300+i), nil)
				if err != nil || poolID(src) == dest {
					t.Fatal("pool identity")
				}
				r := []*Relay{a, b}[i%2]
				budget := retryBudget{}
				budget.start(ctx, 3*time.Second, 3)
				if ok, _ := budget.take(ctx, r, nil, src); !ok {
					t.Fatal("initial attempt denied")
				}
				budget.again = true
				if ok, _ := budget.take(ctx, r, nil, backup); ok {
					n++
				}
			}
			if n != 10 {
				t.Errorf("30 failing pools transferred %d retries to one backup, want 10", n)
			}
			for range 10 {
				if ok, _ := b.retryTokens(ctx, dest, retryCredit, 0); !ok {
					t.Fatal("credit")
				}
			}
			if ok, _ := a.retryTokens(ctx, dest, retrySpend, 0); !ok {
				t.Error("missing refill")
			}
			if ok, _ := b.retryTokens(ctx, dest, retrySpend, 0); ok {
				t.Error("extra refill")
			}
			a.retryTokens(ctx, dest, retryCool, 30*time.Second)
			b.retryTokens(ctx, dest, retryRefund, 0)
			if ok, wait := a.retryTokens(ctx, dest, retrySpend, 0); ok || wait <= 0 {
				t.Error("spend must atomically check cooldown")
			}
		})
	}
}

// Diagnostic codes are independent of replay eligibility. A provider may use
// an HTTP number, an opaque value, or a Google status alongside the actual
// client fault. None of those combinations authorizes a second dispatch.
func TestR06TypedRejectionOutranksDiagnosticCode(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		again  bool
	}{
		{422, `{"error":{"type":"invalid_request_error","code":422}}`, false},
		{422, `{"error":{"code":"422","type":"INVALID_REQUEST_ERROR"}}`, false},
		{409, `{"error":{"type":"content_filter","code":"policy"}}`, false},
		{503, `{"error":{"code":503,"status":"INVALID_ARGUMENT"}}`, false},
		{503, `{"error":{"code":"context_length_exceeded","type":"upstream_error"}}`, false},
		{400, `{"error":{"type":"invalid_request_error","message":"Your credit balance is too low","code":400}}`, true},
		{400, `{"error":{"type":"content_policy_violation","code":"insufficient_quota"}}`, false},
		{422, `{"error":{"message":"channel cannot serve this model"}}`, true},
		{503, `{"error":{"type":"service_unavailable","code":503}}`, true},
	} {
		body := []byte(tc.body)
		d := classifyUpstreamError("openai", tc.status, body)
		var b retryBudget
		b.reject(t.Context(), &Relay{}, &http.Response{StatusCode: tc.status}, upstreamErrorCode("", body), d, false)
		if b.again != tc.again {
			t.Errorf("status=%d replay=%v body=%s", tc.status, b.again, tc.body)
		}
	}
}
