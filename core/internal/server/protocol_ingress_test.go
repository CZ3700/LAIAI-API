package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

const protocolChatOK = `{"id":"chatcmpl-1","object":"chat.completion","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`

func TestP02SanitizeIngress(t *testing.T) {
	srv, db := setupRelayServer(t)
	up, last := captureUpstream(t, protocolChatOK)
	setupChannelAndPrice(t, srv, up.URL)
	key, _ := seedUserWithCredit(t, srv, "ingress@example.com", "10")
	for _, pref := range []any{map[string]any{}, nil, false} {
		w, _ := srv.do(t, "POST", "/v1/chat/completions", key, map[string]any{
			"model": "test-model", "provider": pref, "messages": []any{map[string]any{"role": "user", "content": "go"}}, "vendor_option": "keep",
		})
		got := last.Load().(map[string]any)
		_, leaked := got["provider"]
		if w.Code != 200 || leaked || got["vendor_option"] != "keep" {
			t.Errorf("status=%d leaked provider=%t extension=%v", w.Code, leaked, got["vendor_option"])
		}
	}
	w, _ := srv.do(t, "POST", "/v1/chat/completions", key, map[string]any{
		"model": "test-model", "models": []string{"test-model"}, "_suffix_thinking_budget": 99, "_route_id": "drop", "messages": []any{map[string]any{"role": "user", "_internal": "drop", "content": "go"}},
	})
	got := last.Load().(map[string]any)
	if w.Code != 200 || got["models"] != nil || got["_suffix_thinking_budget"] != nil || got["_route_id"] != nil || got["messages"].([]any)[0].(map[string]any)["_internal"] != nil {
		t.Errorf("internal field leaked: %v", got)
	}
	for _, test := range []struct {
		body, apiKey string
		status       int
	}{
		{`{"model":`, key, 400}, {`{"model":"test-model"}`, "bad", 401},
	} {
		last.Store(map[string]any{})
		req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewBufferString(test.body))
		req.Header.Set("Authorization", "Bearer "+test.apiKey)
		rec := httptest.NewRecorder()
		srv.engine.ServeHTTP(rec, req)
		id := rec.Header().Get("X-Request-Id")
		if rec.Code != test.status || id == "" || len(last.Load().(map[string]any)) != 0 {
			t.Errorf("status=%d want=%d request-ID=%q", rec.Code, test.status, id)
		}
		if test.status == 400 && id != "" {
			inv := waitInvocation(t, db, "request_id = ?", id)
			if inv.StatusCode != 400 || inv.Attempts != 0 {
				t.Fatalf("parse failure recorded as %d/%d", inv.StatusCode, inv.Attempts)
			}
		}
	}
}

func TestP02AttemptIsolation(t *testing.T) {
	srv, db := setupRelayServer(t)
	var first, second atomic.Value
	upstream := func(slot *atomic.Value, status int) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			slot.Store(body)
			if r.Header.Get("Authorization") != "Bearer sk-upstream-secret" || r.Header.Get("x-api-key") != "" || r.URL.Query().Has("key") {
				t.Error("wrong upstream credentials")
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			if status == 429 {
				fmt.Fprint(w, `{"error":{"type":"rate_limit_error","message":"rejected"}}`)
				return
			}
			fmt.Fprint(w, protocolChatOK)
		}))
		t.Cleanup(server.Close)
		return server
	}
	one, two := upstream(&first, 429), upstream(&second, 200)
	setupChannelAndPrice(t, srv, one.URL)
	setupChannelAndPrice(t, srv, two.URL)
	for i, ep := range []string{one.URL, two.URL} {
		if err := db.Exec(`UPDATE channels SET priority=?,model_mapping=?,param_override=? WHERE base_url=?`, 2-i, fmt.Sprintf(`{"test-model":"m%d"}`, i), fmt.Sprintf(`{"vendor":{"k%d":"ok"}}`, i), ep).Error; err != nil {
			t.Fatal(err)
		}
	}
	key, _ := seedUserWithCredit(t, srv, "attempt@example.com", "10")
	if err := db.Exec(`UPDATE api_keys SET rpm_limit=1`).Error; err != nil {
		t.Fatal(err)
	}
	beginRateMinute(t)
	w, _ := srv.do(t, "POST", "/v1/chat/completions", key, map[string]any{"model": "test-model", "messages": []any{map[string]any{"role": "user", "content": "go"}}, "vendor": map[string]any{"source": "x"}, "_route_id": "internal"})
	if w.Code != 200 {
		t.Fatalf("retry=%d %s", w.Code, w.Body.String())
	}
	for i, slot := range []*atomic.Value{&first, &second} {
		got, ok := slot.Load().(map[string]any)
		if !ok || got["model"] != fmt.Sprintf("m%d", i) || got["_route_id"] != nil || !reflect.DeepEqual(got["vendor"], map[string]any{"source": "x", fmt.Sprintf("k%d", i): "ok"}) {
			t.Errorf("attempt %d got %v", i, got)
		}
	}
	id := w.Header().Get("X-Request-Id")
	inv := waitInvocation(t, db, "request_id=?", id)
	var n int64
	if err := db.Table("logs").Where("request_id=?", id).Count(&n).Error; err != nil || n != 1 || inv.Attempts != 2 {
		t.Errorf("final records=%d attempts=%d err=%v", n, inv.Attempts, err)
	}
	w, _ = srv.do(t, "POST", "/v1/chat/completions", key, map[string]any{"model": "test-model", "messages": []any{}})
	if w.Code != 429 {
		t.Errorf("second request = %d", w.Code)
	}
}

func TestP02BodyLimit(t *testing.T) {
	srv, _ := setupRelayServer(t)
	var hits atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, protocolChatOK)
	}))
	defer up.Close()
	setupChannelAndPrice(t, srv, up.URL)
	key, _ := seedUserWithCredit(t, srv, "limit@example.com", "100")
	for _, tc := range []struct{ path, body string }{
		{"/v1/chat/completions", `{"model":"test-model","messages":[{"role":"user","content":"go"}]}`},
		{"/v1/responses", `{"model":"test-model","input":"go"}`},
		{"/v1/messages", `{"model":"test-model","max_tokens":10,"messages":[{"role":"user","content":"go"}]}`},
		{"/v1beta/models/test-model:generateContent", `{"contents":[{"role":"user","parts":[{"text":"go"}]}]}`},
	} {
		raw := append([]byte(tc.body), bytes.Repeat([]byte(" "), relay.MaxRequestBodySize-len(tc.body))...)
		for _, chunked := range []bool{false, true} {
			req := httptest.NewRequest("POST", tc.path, bytes.NewReader(append(raw, 'x')))
			if chunked {
				req.ContentLength = -1
				req.TransferEncoding = []string{"chunked"}
			}
			req.Header.Set("Authorization", "Bearer "+key)
			w := httptest.NewRecorder()
			srv.engine.ServeHTTP(w, req)
			if w.Code != 413 || w.Header().Get("X-Request-Id") == "" {
				t.Errorf("path=%s chunked=%t status=%d", tc.path, chunked, w.Code)
			}
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("oversized requests dispatched %d times", hits.Load())
	}
}
