package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

func TestR10GatewayDispatch(t *testing.T) {
	f, db := setupRulesAdminTest(t)
	allowPrivateForE2ETest(t, f)
	var received atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		received.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"test","model":"window-test","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer up.Close()
	w := adminDo(t, f, "POST", "/api/v1/channel-configs", map[string]any{"name": "quota", "provider_type": "openai", "base_url": up.URL, "api_key": "synthetic", "rate": 1, "weight": 2}, true)
	var cfg struct{ Data struct{ ID uint64 } }
	if json.Unmarshal(w.Body.Bytes(), &cfg) != nil || cfg.Data.ID == 0 {
		t.Fatalf("create config %d", w.Code)
	}
	bill := createTestBillingRule(t, f, "window", 2, 6)
	upsertTestV1Model(t, f, map[string]any{"model_id": "window-test", "name": "window-test", "billing_rule_id": bill, "input_usd_per_1m": "2", "output_usd_per_1m": "6", "is_active": 1, "is_listed": 1})
	id := createTestV1Channel(t, f, map[string]any{"name": "quota", "provider_type": "high_availability_group", "models": []string{"window-test"}, "groups": []string{"default"}, "status": 1, "config": map[string]any{"sub_channels": []uint64{cfg.Data.ID}}})
	if res := db.Exec("UPDATE channel_sub_targets SET rpm_limit=7 WHERE channel_id=?", id); res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("seed limit %v affected %d", res.Error, res.RowsAffected)
	}
	session, org := seedUserSession(t, f, "rate-window@example.org")
	grantCredit(t, f, org, "100", "grant-window")
	_, key := issueTestV1Token(t, f, session, "window", "default")
	cli := testredis.Start(t)
	var gateway [2]http.Handler
	for i := range gateway {
		engine, s := NewWithServer(db, Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Role: "gateway", Keyring: testKeyring(t), Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		s.relay.ConfigureRates(admission.RatePolicy{}, cli)
		gateway[i] = engine
	}
	var success, limited atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 100 {
		wg.Go(func() {
			<-start
			w, _ := doReqHTTP(gateway[i%2], "POST", "/v1/chat/completions", key, "", map[string]any{"model": "window-test", "messages": []map[string]string{{"role": "user", "content": "hi"}}, "max_tokens": 8})
			switch w.Code {
			case 200:
				success.Add(1)
			case 429:
				limited.Add(1)
			default:
				t.Errorf("gateway status %d %.140s", w.Code, w.Body.String())
			}
		})
	}
	close(start)
	wg.Wait()
	// The real-time run can cross a UTC minute. The synchronized-clock test
	// separately requires exactly seven admissions in one fixed window.
	keys, err := cli.Keys(t.Context(), "laiai:{rate}:v2:*").Result()
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, k := range keys {
		if strings.HasPrefix(k, "laiai:{rate}:v2:op:") {
			continue
		}
		count, err := cli.Get(t.Context(), k).Int64()
		if err != nil || count > 7 {
			t.Errorf("window used %d err %v", count, err)
		}
		total += count
	}
	if received.Load() != success.Load() || success.Load()+limited.Load() != 100 || total != int64(success.Load()) || total < 7 || total > 14 {
		t.Fatalf("upstream=%d success=%d limited=%d total=%d", received.Load(), success.Load(), limited.Load(), total)
	}
	t.Logf("two real gateways / upstream %d, rate limited %d", received.Load(), limited.Load())
}

func TestR10StrictGateway(t *testing.T) {
	f, db := setupRelayServer(t)
	var received atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		received.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`)
	}))
	defer up.Close()
	setupChannelAndPrice(t, f, up.URL)
	key, _ := seedUserWithCredit(t, f, "strict-window@example.com", "100")
	if err := db.Exec("UPDATE api_keys SET tpm_limit=1000").Error; err != nil {
		t.Fatal(err)
	}
	f.srv.relay.ConfigureRates(admission.RatePolicy{StrictTPM: true}, nil)
	call := func(n, maxTokens int, want int) {
		t.Helper()
		args := map[string]any{"model": "test-model", "messages": []map[string]string{{"role": "user", "content": "hi"}}, "n": n}
		if maxTokens > 0 {
			args["max_tokens"] = maxTokens
		}
		w, _ := doReqHTTP(f.engine, "POST", "/v1/chat/completions", key, "", args)
		if w.Code != want {
			t.Errorf("n=%d max_tokens=%d status %d want %d: %.140s", n, maxTokens, w.Code, want, w.Body.String())
		}
	}
	call(1, 0, 400)
	call(2, 600, 429)
	call(1, 600, 200)
	call(1, 600, 200)
	if received.Load() != 2 {
		t.Fatalf("upstream saw %d requests", received.Load())
	}
}
