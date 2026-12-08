package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupRelayDBForTB(tb testing.TB) *gorm.DB {
	tb.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		tb.Fatalf("open: %v", err)
	}
	if sqlDB, e := db.DB(); e == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	for _, schema := range []string{testSchema, relayTestSchema} {
		if err := db.Exec(schema).Error; err != nil {
			tb.Fatalf("schema: %v", err)
		}
	}
	db.Exec("INSERT INTO ext_settings (name, value) VALUES ('email_verification_enabled', 'false')")
	return db
}

func testKeyringTB(tb testing.TB) *cryptoKeyringHelper {
	tb.Helper()
	return nil
}

type cryptoKeyringHelper struct{}

func doReqHTTP(engine http.Handler, method, path, token, adminToken string, body any) (*httptest.ResponseRecorder, map[string]any) {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if adminToken != "" {
		req.Header.Set("X-Admin-Token", adminToken)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func TestServiceRoleIsolation(t *testing.T) {
	cases := []struct {
		role       string
		wantReady  string
		wantModels int
		wantConfig int
		wantV1Set  int
		wantChat   int
	}{
		{role: "gateway", wantReady: "gateway", wantModels: http.StatusUnauthorized, wantConfig: http.StatusNotFound, wantV1Set: http.StatusNotFound, wantChat: http.StatusUnauthorized},
		{role: "admin", wantReady: "admin", wantModels: http.StatusNotFound, wantConfig: http.StatusOK, wantV1Set: http.StatusOK, wantChat: http.StatusNotFound},
		{role: "worker", wantReady: "worker", wantModels: http.StatusNotFound, wantConfig: http.StatusNotFound, wantV1Set: http.StatusNotFound, wantChat: http.StatusNotFound},
	}

	for _, tc := range cases {
		t.Run(tc.role, func(t *testing.T) {
			db := setupRelayDBForTB(t)
			engine := New(db, Options{
				AuthSecret:    testSecret,
				AdminToken:    []byte(testAdminToken),
				Keyring:       testKeyring(t),
				AuthRateBurst: 100000,
				Role:          tc.role,
				Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
			})

			wHealth, _ := doReqHTTP(engine, "GET", "/healthz", "", "", nil)
			if wHealth.Code != http.StatusOK {
				t.Fatalf("/healthz = %d", wHealth.Code)
			}
			wReady, readyOut := doReqHTTP(engine, "GET", "/readyz", "", "", nil)
			if wReady.Code != http.StatusOK || readyOut["role"] != tc.wantReady {
				t.Fatalf("/readyz = %d body=%v, want role=%s", wReady.Code, readyOut, tc.wantReady)
			}
			wModels, _ := doReqHTTP(engine, "GET", "/v1/models", "", "", nil)
			if wModels.Code != tc.wantModels {
				t.Fatalf("GET /v1/models = %d, want %d", wModels.Code, tc.wantModels)
			}
			wCfg, _ := doReqHTTP(engine, "GET", "/api/config", "", "", nil)
			if wCfg.Code != tc.wantConfig {
				t.Fatalf("GET /api/config = %d, want %d", wCfg.Code, tc.wantConfig)
			}
			wV1, _ := doReqHTTP(engine, "GET", "/api/v1/settings", "", "", nil)
			if wV1.Code != tc.wantV1Set {
				t.Fatalf("GET /api/v1/settings = %d, want %d", wV1.Code, tc.wantV1Set)
			}
			wChat, _ := doReqHTTP(engine, "POST", "/v1/chat/completions", "", "", map[string]any{"model": "m"})
			if wChat.Code != tc.wantChat {
				t.Fatalf("POST /v1/chat/completions = %d, want %d", wChat.Code, tc.wantChat)
			}
		})
	}
}

func TestMaxInflightBackpressure(t *testing.T) {
	seedSrv, db := setupRelayServer(t)

	started := make(chan struct{})
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cmpl-1","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	defer up.Close()

	setupChannelAndPrice(t, seedSrv, up.URL)
	apiKey, _ := seedUserWithCredit(t, seedSrv, "inflight@example.com", "10")

	gwEngine, _ := NewWithServer(db, Options{
		AuthSecret:          testSecret,
		AdminToken:          []byte(testAdminToken),
		Keyring:             testKeyring(t),
		AuthRateBurst:       100000,
		Role:                "gateway",
		MaxInflightRequests: 1,
		Log:                 slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	type reqRes struct {
		code int
		body string
	}
	req1Done := make(chan reqRes, 1)
	go func() {
		w1, _ := doReqHTTP(gwEngine, "POST", "/v1/chat/completions", apiKey, "", map[string]any{
			"model": "test-model", "max_tokens": 32,
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		})
		req1Done <- reqRes{code: w1.Code, body: w1.Body.String()}
	}()

	select {
	case <-started:
	case res := <-req1Done:
		t.Fatalf("req1 finished before hitting upstream: status=%d body=%s", res.code, res.body)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for req1 to reach upstream")
	}

	w2, out2 := doReqHTTP(gwEngine, "POST", "/v1/chat/completions", apiKey, "", map[string]any{
		"model": "test-model", "max_tokens": 32,
		"messages": []map[string]string{{"role": "user", "content": "hi2"}},
	})
	if w2.Code != http.StatusTooManyRequests || w2.Header().Get("Retry-After") != "1" {
		t.Fatalf("saturated request = %d Retry-After=%q body=%v, want 429", w2.Code, w2.Header().Get("Retry-After"), out2)
	}

	close(release)
	if res := <-req1Done; res.code != http.StatusOK {
		t.Fatalf("req1 status = %d body=%s, want 200", res.code, res.body)
	}

	w3, _ := doReqHTTP(gwEngine, "POST", "/v1/chat/completions", apiKey, "", map[string]any{
		"model": "test-model", "max_tokens": 32,
		"messages": []map[string]string{{"role": "user", "content": "hi3"}},
	})
	if w3.Code != http.StatusOK {
		t.Fatalf("req3 after release status = %d, want 200", w3.Code)
	}
}

func TestChannelBulkheadFailoverE2E(t *testing.T) {
	srv, db := setupRelayServer(t)

	slowStarted := make(chan struct{})
	slowRelease := make(chan struct{})
	slowUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(slowStarted)
		<-slowRelease
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"slow-1","choices":[{"message":{"role":"assistant","content":"slow"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	defer slowUp.Close()

	var fastHits atomic.Int64
	fastUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fastHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"fast-1","choices":[{"message":{"role":"assistant","content":"fast"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	defer fastUp.Close()

	// Priority 10 slow channel with max_concurrent=1 + priority 0 fast channel fallback.
	wSlow, slowOut := srv.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "slow-bulkhead", "provider": "openai", "base_url": slowUp.URL,
		"api_key": "sk-upstream-secret", "models": []string{"test-model"}, "priority": 10,
	})
	if wSlow.Code != http.StatusCreated {
		t.Fatalf("create slow channel = %d %v", wSlow.Code, slowOut)
	}
	slowID := uint64(slowOut["id"].(float64))
	if err := db.Model(&relay.Channel{}).Where("id = ?", slowID).Update("config_json", `{"max_concurrent": 1}`).Error; err != nil {
		t.Fatal(err)
	}

	wFast, fastOut := srv.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "fast-fallback", "provider": "openai", "base_url": fastUp.URL,
		"api_key": "sk-upstream-secret", "models": []string{"test-model"}, "priority": 0,
	})
	if wFast.Code != http.StatusCreated {
		t.Fatalf("create fast channel = %d %v", wFast.Code, fastOut)
	}
	if wPrice, pOut := srv.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{
		"model": "test-model", "input_usd_per_1m": "2", "output_usd_per_1m": "6",
	}); wPrice.Code != http.StatusOK {
		t.Fatalf("upsert price = %d %v", wPrice.Code, pOut)
	}
	srv.srv.invalidateCache(relay.KindChannel, "")

	apiKey, _ := seedUserWithCredit(t, srv, "bulkhead@example.com", "10")

	reqSlowDone := make(chan int, 1)
	go func() {
		w, _ := srv.do(t, "POST", "/v1/chat/completions", apiKey, map[string]any{
			"model": "test-model", "max_tokens": 16,
			"messages": []map[string]string{{"role": "user", "content": "slow"}},
		})
		reqSlowDone <- w.Code
	}()

	<-slowStarted

	startFast := time.Now()
	wBypass, outBypass := srv.do(t, "POST", "/v1/chat/completions", apiKey, map[string]any{
		"model": "test-model", "max_tokens": 16,
		"messages": []map[string]string{{"role": "user", "content": "fast"}},
	})
	if wBypass.Code != http.StatusOK || outBypass["id"] != "fast-1" {
		t.Fatalf("bulkhead bypass failed: code=%d body=%v", wBypass.Code, outBypass)
	}
	if time.Since(startFast) > 250*time.Millisecond {
		t.Fatalf("bulkhead bypass took %v, expected immediate failover", time.Since(startFast))
	}
	if fastHits.Load() != 1 {
		t.Fatalf("fastHits = %d, want 1", fastHits.Load())
	}

	close(slowRelease)
	if code := <-reqSlowDone; code != http.StatusOK {
		t.Fatalf("slow request = %d, want 200", code)
	}
}

func TestE2ELongStreamMaxDurationSettle(t *testing.T) {
	db := setupRelayDBForTB(t)
	rec := invocation.NewRecorder(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(rec.Close)

	engine, s := NewWithServer(db, Options{
		AuthSecret:        testSecret,
		AdminToken:        []byte(testAdminToken),
		Keyring:           testKeyring(t),
		Recorder:          rec,
		AuthRateBurst:     100000,
		StreamMaxDuration: 120 * time.Millisecond,
		Log:               slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	srv := &gin999{engine: engine, srv: s}

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"id\":\"cmpl-s\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"cmpl-s\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":500}}\n\n")
		if fl != nil {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer up.Close()

	setupChannelAndPrice(t, srv, up.URL)
	apiKey, _ := seedUserWithCredit(t, srv, "streammax@example.com", "10")

	w, _ := srv.do(t, "POST", "/v1/chat/completions", apiKey, map[string]any{
		"model": "test-model", "max_tokens": 100, "stream": true,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("stream code = %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "stream exceeded max duration") {
		t.Fatalf("expected stream_max_duration error frame in body: %q", w.Body.String())
	}

	inv := waitInvocation(t, db, "upstream_error_code = ?", "stream_max_duration")
	if inv.Status != invocation.StatusUpstreamError {
		t.Fatalf("inv.Status = %s, want %s", inv.Status, invocation.StatusUpstreamError)
	}

	var openHolds int64
	if err := db.Model(&ledger.Hold{}).Where("status = 0").Count(&openHolds).Error; err != nil {
		t.Fatal(err)
	}
	if openHolds != 0 {
		t.Fatalf("open holds remaining = %d, want 0", openHolds)
	}
}

func BenchmarkGatewayChatE2E(b *testing.B) {
	db := setupRelayDBForTB(b)
	kr := testKeyring(&testing.T{})
	rec := invocation.NewRecorder(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Cleanup(rec.Close)

	engine, _ := NewWithServer(db, Options{
		AuthSecret:    testSecret,
		AdminToken:    []byte(testAdminToken),
		Keyring:       kr,
		Recorder:      rec,
		AuthRateBurst: 1000000,
		Role:          "all",
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cmpl-bench","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":100,"completion_tokens":20}}`)
	}))
	defer up.Close()

	_, _ = doReqHTTP(engine, "POST", "/api/auth/register", "", "", map[string]string{"email": "bench@example.com", "password": "longenough1"})
	_, login := doReqHTTP(engine, "POST", "/api/auth/login", "", "", map[string]string{"email": "bench@example.com", "password": "longenough1"})
	token := login["token"].(string)
	orgID := login["org_id"].(float64)
	_, keyOut := doReqHTTP(engine, "POST", "/api/keys", token, "", map[string]any{"name": "bench"})
	apiKey := keyOut["key"].(string)
	doReqHTTP(engine, "POST", "/api/admin/credits", "", testAdminToken, map[string]any{
		"org_id": orgID, "amount_usd": "100000", "reason": "bench", "idempotency_key": "bench-credit",
	})
	doReqHTTP(engine, "POST", "/api/admin/channels", "", testAdminToken, map[string]any{
		"name": "bench-ch", "provider": "openai", "base_url": up.URL,
		"api_key": "sk-upstream-secret", "models": []string{"test-model"},
	})
	doReqHTTP(engine, "POST", "/api/admin/model-prices", "", testAdminToken, map[string]any{
		"model": "test-model", "input_usd_per_1m": "2", "output_usd_per_1m": "6",
	})

	reqBody := []byte(fmt.Sprintf(`{"model":"test-model","max_tokens":32,"messages":[{"role":"user","content":"bench"}]}`))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			b.Fatalf("chat E2E failed: status=%d body=%s", w.Code, w.Body.String())
		}
	}
}
