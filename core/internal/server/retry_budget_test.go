package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
)

func TestR06ChainDispatches(t *testing.T) {
	for _, test := range []struct {
		name             string
		code, wantStatus int
		maxCalls         int64
	}{
		{"three-by-three", 503, 503, 3},
		{"overdue", 504, 504, 1},
		{"unknown", 524, 524, 1},
		{"cooldown", 429, 429, 1},
		{"bad-request", 400, 400, 1},
		{"redirect", 307, 502, 1},
		{"already-accepted", 0, 502, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, db := setupRelayServer(t)
			var calls atomic.Int64
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if test.code == 0 {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err == nil {
						conn.Close()
					}
					return
				}
				if test.code == 307 {
					w.Header().Set("Location", "/should-not-replay")
				}
				if test.code == 429 {
					w.Header().Set("Retry-After", "17")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.code)
				if test.code == 400 {
					w.(http.Flusher).Flush()
					time.Sleep(40 * time.Millisecond)
				}
				fmt.Fprintf(w, `{"error":{"code":%d,"message":"confidential-upstream-text"}}`, test.code)
			}))
			defer up.Close()
			models := []string{"model-a", "model-b", "model-c"}
			for _, m := range models {
				addPrice(t, srv, m)
			}
			for i := 0; i < 3; i++ {
				addChannel(t, srv, fmt.Sprintf("up-%d", i), "openai", up.URL, models)
			}
			key, org := seedUserWithCredit(t, srv, "budget@example.org", "10")
			w, _ := srv.do(t, http.MethodPost, "/v1/chat/completions", key, map[string]any{"model": models[0], "models": models, "messages": []map[string]string{{"role": "user", "content": "hello"}}})
			if w.Code != test.wantStatus || calls.Load() != test.maxCalls || strings.Contains(w.Body.String(), "confidential-upstream-text") {
				t.Errorf("http=%d dispatches=%d want http=%d dispatches=%d", w.Code, calls.Load(), test.wantStatus, test.maxCalls)
			}
			if test.code == 429 && w.Header().Get("Retry-After") != "17" {
				t.Errorf("wait=%q", w.Header().Get("Retry-After"))
			}
			id := w.Header().Get("X-Request-Id")
			srv.srv.relay.Rec.Close()
			inv := waitInvocation(t, db, "request_id = ?", id)
			if int64(inv.Attempts) != calls.Load() || (test.code == 400 && inv.UpstreamErrorCode != "400") || strings.Contains(inv.ErrorBrief, "confidential") {
				t.Errorf("attempts=%d code=%q brief=%q", inv.Attempts, inv.UpstreamErrorCode, inv.ErrorBrief)
			}
			var acc ledger.Account
			if err := db.Where("org_id = ? AND type = ?", org, ledger.AccountUserCredit).First(&acc).Error; err != nil || !acc.HeldAmount.IsZero() {
				t.Errorf("unreleased balance=%s err=%v", acc.HeldAmount, err)
			}
		})
	}
}

func TestR06IndependentPool(t *testing.T) {
	srv, _ := setupRelayServer(t)
	var badHits atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits.Add(1)
		w.Header().Set("Retry-After", "19")
		w.WriteHeader(429)
	}))
	defer bad.Close()
	good := newCountingUpstream(t, "test-model")
	setupTwoChannels(t, srv, bad.URL, good.srv.URL)
	key, _ := seedUserWithCredit(t, srv, "ratepool@example.org", "10")
	for range 2 {
		w, _ := srv.do(t, "POST", "/v1/chat/completions", key, map[string]any{"model": "test-model", "messages": []map[string]string{{"role": "user", "content": "hi"}}})
		if w.Code != 200 || w.Header().Get("Retry-After") != "" {
			t.Errorf("status=%d retry=%q", w.Code, w.Header().Get("Retry-After"))
		}
	}
	if badHits.Load() != 1 || good.hits.Load() != 2 {
		t.Errorf("cooldown failed: %d limited, %d alternate", badHits.Load(), good.hits.Load())
	}
}

func TestR06NonChatRequests(t *testing.T) {
	for _, code := range []int{400, 504, 429} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			srv, db := setupRelayServer(t)
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", "5")
				w.WriteHeader(code)
				w.(http.Flusher).Flush()
				time.Sleep(40 * time.Millisecond)
				fmt.Fprintf(w, `{"error":{"code":%d,"message":"private phrase"}}`, code)
			}))
			defer up.Close()
			setupTwoChannels(t, srv, up.URL, up.URL)
			key, _ := seedUserWithCredit(t, srv, "vbudget@example.org", "10")
			w, _ := srv.do(t, "POST", "/v1/embeddings", key, map[string]any{"model": "test-model", "input": "hello"})
			if w.Code != code || calls.Load() != 1 || strings.Contains(w.Body.String(), "private phrase") {
				t.Errorf("http=%d calls=%d", w.Code, calls.Load())
			}
			srv.srv.relay.Rec.Close()
			inv := waitInvocation(t, db, "request_id = ?", w.Header().Get("X-Request-Id"))
			if inv.UpstreamErrorCode != fmt.Sprint(code) || inv.Attempts != 1 {
				t.Errorf("code=%q n=%d", inv.UpstreamErrorCode, inv.Attempts)
			}
		})
	}
}
