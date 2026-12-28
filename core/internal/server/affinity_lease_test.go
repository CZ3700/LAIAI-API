package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

func TestR11DualGateway(t *testing.T) {
	for _, strict := range []bool{false, true} {
		label := "soft"
		if strict {
			label = "strict"
		}
		t.Run(label, func(t *testing.T) {
			f, db := setupRelayServer(t)
			var count [2]atomic.Int32
			names := [2]string{"route-a", "route-b"}
			for i := range count {
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					count[i].Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`)
				}))
				defer up.Close()
				w, _ := f.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": names[i], "provider": "openai", "base_url": up.URL, "api_key": "synthetic", "models": []string{"team-chat"}, "priority": 5, "weight": 1})
				if w.Code != 201 {
					t.Fatal(w.Code)
				}
			}
			w, _ := f.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{"model": "team-chat", "input_usd_per_1m": "2", "output_usd_per_1m": "6"})
			if w.Code != 200 {
				t.Fatal(w.Code)
			}
			key, _ := seedUserWithCredit(t, f, "affinity@example.org", "100")
			cli := testredis.Start(t)
			var gateways [2]http.Handler
			var nodes [2]*Server
			for i := range nodes {
				gateways[i], nodes[i] = NewWithServer(db, Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Role: "gateway", Keyring: testKeyring(t), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), RedisRateLimiter: cli, AffinityRules: []relay.AffinityRule{{Method: "POST", Model: "team-chat", Header: "X-Session-Id", TTLSeconds: 300, Strict: strict}}})
				defer nodes[i].relay.StopInvalidations()
			}
			send := func(i, want int) {
				t.Helper()
				req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"team-chat","messages":[{"role":"user","content":"private-prompt"}]}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+key)
				req.Header.Set("X-Session-ID", "demo-1")
				rec := httptest.NewRecorder()
				gateways[i%2].ServeHTTP(rec, req)
				if rec.Code != want {
					t.Fatalf("call %d=%d want=%d %.180s", i, rec.Code, want, rec.Body.String())
				}
			}
			for i := range 101 {
				send(i, 200)
			}
			winner := 0
			if count[1].Load() > 0 {
				winner = 1
			}
			if count[winner].Load() != 101 {
				t.Fatalf("split binding %d/%d", count[0].Load(), count[1].Load())
			}
			if res := db.Exec("UPDATE channels SET status=0 WHERE name=?", names[winner]); res.Error != nil || res.RowsAffected != 1 {
				t.Fatal("disable failed")
			}
			for _, s := range nodes {
				s.relay.InvalidateCache(relay.KindChannel, "")
			}
			want := 200
			if strict {
				want = 503
			}
			for i := range 6 {
				send(i, want)
			}
			if count[winner].Load() != 101 || strict && count[1-winner].Load() != 0 {
				t.Fatal("disabled route or unapproved alternative used")
			}
			keys, err := cli.Keys(t.Context(), "laiai:{affinity}:v2:session:*").Result()
			if err != nil || len(keys) != 1 {
				t.Fatalf("stored session keys %d err=%v", len(keys), err)
			}
			stored := keys[0] + cli.Get(t.Context(), keys[0]).Val()
			for _, secret := range []string{key, "team-chat", "demo-1", "private-prompt", "synthetic"} {
				if strings.Contains(stored, secret) {
					t.Fatal("raw session identity in store")
				}
			}
		})
	}
}
