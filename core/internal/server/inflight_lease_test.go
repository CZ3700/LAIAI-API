package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

// Exercise the real route table, auth, billing and transports. Hold the first
// request before response headers, release it, then verify a third can enter.
func TestR09LeaseLifetime(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		request    map[string]any
	}{
		{"chat", "/v1/chat/completions", map[string]any{"messages": []map[string]string{{"role": "user", "content": "hi"}}, "max_tokens": 8}},
		{"gemini", "/v1/models/test-model:generateContent", map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}}}},
		{"embeddings", "/v1/embeddings", map[string]any{"input": "hi"}},
		{"rerank", "/v1/rerank", map[string]any{"query": "hi", "documents": []string{"a"}}},
		{"images", "/v1/images/generations", map[string]any{"prompt": "test"}},
		{"audio", "/v1/audio/speech", map[string]any{"input": "hi", "voice": "alloy"}},
		{"ws", "/v1/realtime?model=test-model", nil},
	} {
		for _, level := range []string{"ingress", "parent"} {
			t.Run(tc.name+"/"+level, func(t *testing.T) {
				seed, db := setupRelayServer(t)
				first, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				var calls atomic.Int32
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if calls.Add(1) == 1 {
						close(first)
						select {
						case <-release:
						case <-r.Context().Done():
						}
					}
					// Deliberate rejection. We test release even when an upstream fails.
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"message":"bad input"}}`)
				}))
				defer up.Close()
				defer unblock()
				setupChannelAndPrice(t, seed, up.URL)
				if err := db.Exec(`UPDATE model_prices SET audio_input_usd_per_1m='100', audio_output_usd_per_1m='200', image_usd='0.04', tts_usd_per_1k_chars='0.015' WHERE model='test-model'`).Error; err != nil {
					t.Fatal(err)
				}
				apiKey, _ := seedUserWithCredit(t, seed, "lease@example.com", "15")
				opts := Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Keyring: testKeyring(t), Role: "gateway", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
				if level == "ingress" {
					opts.MaxInflightRequests = 1
				} else {
					opts.ChannelMaxConcurrent = 1
				}
				engine, _ := NewWithServer(db, opts)
				method := "POST"
				if tc.request == nil {
					method = "GET"
				} else if tc.name != "gemini" {
					tc.request["model"] = "test-model"
				}
				do := func() *httptest.ResponseRecorder {
					w, _ := doReqHTTP(engine, method, tc.path, apiKey, "", tc.request)
					return w
				}
				done := make(chan *httptest.ResponseRecorder, 1)
				go func() { done <- do() }()
				select {
				case <-first:
				case w := <-done:
					t.Fatalf("request ended before dispatch: %d %.220s", w.Code, w.Body.String())
				case <-time.After(4 * time.Second):
					t.Fatal("upstream did not run")
				}
				second := do()
				if second.Code != 429 || calls.Load() != 1 {
					t.Errorf("second status=%d upstream=%d, need 429/1: %.140s", second.Code, calls.Load(), second.Body.String())
				}
				unblock()
				select {
				case <-done:
				case <-time.After(4 * time.Second):
					t.Fatal("first did not return")
				}
				before := calls.Load()
				third := do()
				if third.Code == 429 || calls.Load() != before+1 {
					t.Errorf("lease leaked: third status=%d upstream=%d before=%d %.160s", third.Code, calls.Load(), before, third.Body.String())
				}
			})
		}
	}
}

// Two active requests fit. Streaming and expensive work must leave the
// one interactive slot available without adding another body reader.
func TestR09GenerationReservation(t *testing.T) {
	t.Run("local", func(t *testing.T) { verifyGenerationReservation(t, false) })
	t.Run("two-gateways", func(t *testing.T) { verifyGenerationReservation(t, true) })
}

func verifyGenerationReservation(t *testing.T, shared bool) {
	seed, db := setupRelayServer(t)
	entered := make(chan struct{}, 3)
	release := make(chan struct{}, 3)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":{"message":"bad input"}}`)
	}))
	defer up.Close()
	defer close(release)
	setupChannelAndPrice(t, seed, up.URL)
	key, _ := seedUserWithCredit(t, seed, "reserve@example.com", "30")
	opts := Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Keyring: testKeyring(t), Role: "gateway", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	opts.Capacity = admission.Policy{Total: 2, Interactive: 1, Long: 1, ReserveInteractive: 1}
	if shared {
		opts.RedisRateLimiter = testredis.Start(t)
		opts.Capacity.Shared = true
	}
	engine, s := NewWithServer(db, opts)
	defer s.relay.StopInvalidations()
	other, peer := engine, s
	if shared {
		other, peer = NewWithServer(db, opts)
		defer peer.relay.StopInvalidations()
	}
	call := func(engine http.Handler, stream bool, output int) int {
		w, _ := doReqHTTP(engine, http.MethodPost, "/v1/chat/completions", key, "", map[string]any{"model": "test-model", "messages": []any{map[string]any{"role": "user", "content": "hello"}}, "stream": stream, "max_tokens": output})
		return w.Code
	}
	for _, tc := range []struct {
		stream bool
		budget int
	}{{true, 8}, {false, 8192}} {
		status := make(chan int, 3)
		go func() { status <- call(engine, tc.stream, tc.budget) }()
		await := func() {
			t.Helper()
			select {
			case <-entered:
			case code := <-status:
				t.Fatalf("unexpected rejection %d", code)
			case <-time.After(3 * time.Second):
				t.Fatal("not dispatched")
			}
		}
		await()
		go func() { status <- call(other, true, 8) }()
		select {
		case <-entered:
			t.Fatal("second expensive call consumed reserve")
		case code := <-status:
			if code != 429 {
				t.Fatalf("expected 429, got %d", code)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("queued with queue disabled")
		}
		go func() { status <- call(other, false, 8) }()
		await()
		release <- struct{}{}
		release <- struct{}{}
		for range 2 {
			if code := <-status; code != 400 {
				t.Fatalf("expected upstream rejection, got %d", code)
			}
		}
		if a, q := peer.relay.Entrance.Snapshot(); a+q != 0 {
			t.Fatalf("peer leaked %d+%d", a, q)
		}
		if active, queued := s.relay.Entrance.Snapshot(); active+queued != 0 {
			t.Fatalf("leaked %d+%d", active, queued)
		}
	}
}
