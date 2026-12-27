package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

func TestP12ContentDisabled(t *testing.T) {
	f, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, f, "capture@example.org", "10")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"nonpublic-reply"},"finish_reason":"stop"}],"usage":{"completion_tokens":5,"prompt_tokens":3,"total_tokens":8,"data":"nonpublic-data","prompt_tokens_details":{"cached_tokens":1,"signature":"nonpublic-signature"}}}`)
	}))
	defer up.Close()
	setupChannelAndPrice(t, f, up.URL)
	w, _ := f.do(t, "POST", "/v1/chat/completions", key, map[string]any{"model": "test-model", "messages": []map[string]any{{"role": "user", "content": "nonpublic-prompt"}}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "nonpublic-reply") {
		t.Fatalf("delivery: %d", w.Code)
	}
	f.srv.relay.Rec.Close()
	var row invocation.Invocation
	if err := db.Where("request_id = ?", w.Header().Get("X-Request-Id")).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if row.RequestContent != "" || row.UpstreamReqContent != "" || strings.Contains(row.ResponseContent, "nonpublic-") || json.Unmarshal([]byte(row.ResponseContent), &value) != nil || len(value) != 1 || value["usage"] == nil || !strings.Contains(row.ResponseContent, `"cached_tokens":1`) || !strings.Contains(row.ResponseContent, `"total_tokens":8`) {
		t.Fatal("database payload does not satisfy usage-only contract")
	}
}

func TestP12TerminalMatrix(t *testing.T) {
	f, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, f, "terminal@example.org", "10")
	cases := []struct {
		name, body string
		stream     bool
		code       int
		state      string
	}{
		{"zero", `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`, false, 200, "success"},
		{"reported-zero-output", `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":42,"completion_tokens":0}}`, false, 200, "success"},
		{"missing", `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`, false, 200, "success"},
		{"envelope", `{"error":{"message":"unsafe-text"}}`, false, 502, "upstream_error"},
		{"malformed", `{"abc":`, false, 502, "upstream_error"},
		{"blank", ":ping\n\n", true, 502, "upstream_error"},
		{"eof", `data:{"choices":[{"delta":{"content":"x"}}]}` + "\r\n\r\n", true, 200, "upstream_error"},
		{"normal", `data:{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":0,"completion_tokens":0}}` + "\r\n\r\ndata:[DONE]\r\n\r\n", true, 200, "success"},
	}
	next := make(chan int, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := <-next
		ct := "application/json"
		if cases[i].stream {
			ct = "text/event-stream"
		}
		w.Header().Set("Content-Type", ct)
		fmt.Fprint(w, cases[i].body)
	}))
	defer up.Close()
	setupChannelAndPrice(t, f, up.URL)
	var ids []string
	for i, tc := range cases {
		next <- i
		w, _ := f.do(t, "POST", "/v1/chat/completions", key, map[string]any{"model": "test-model", "stream": tc.stream, "messages": []map[string]any{{"role": "user", "content": "abc"}}})
		ids = append(ids, w.Header().Get("X-Request-Id"))
		if w.Code != tc.code || strings.Contains(w.Body.String(), "unsafe-text") {
			t.Errorf("%s response=%d body=%s", tc.name, w.Code, w.Body)
		}
		if tc.name == "eof" && (!strings.Contains(w.Body.String(), `"error"`) || strings.Contains(w.Body.String(), "[DONE]")) {
			t.Errorf("false completion: %s", w.Body)
		}
	}
	f.srv.relay.Rec.Close()
	for i, id := range ids {
		inv := waitInvocation(t, db, "request_id = ?", id)
		tc := cases[i]
		if inv.Status != tc.state {
			t.Errorf("%s status=%s, want %s", tc.name, inv.Status, tc.state)
		}
		if tc.name == "zero" || tc.name == "normal" {
			if inv.UsageSource != invocation.UsageSourceUpstream || inv.PromptTokens != 0 || inv.CompletionTokens != 0 || !inv.CostUSD.IsZero() {
				t.Errorf("explicit zero must not be estimated: %s %d %d %s", inv.UsageSource, inv.PromptTokens, inv.CompletionTokens, inv.CostUSD)
			}
		} else if tc.name == "reported-zero-output" {
			if inv.PromptTokens != 42 || inv.CompletionTokens != 0 || inv.UsageSource != invocation.UsageSourceUpstream {
				t.Error("a reported zero is not a missing counter")
			}
		} else if tc.name == "missing" && inv.UsageSource != invocation.UsageSourceEstimated {
			t.Error("absent usage must be estimated")
		}
	}
}

func TestP12ErrorEnvelope(t *testing.T) {
	f, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, f, "err@example.org", "10")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":400,"message":"sk-neverpass http://127.0.0.1/unsafe"}}`)
	}))
	defer up.Close()
	setupChannelAndPrice(t, f, up.URL)
	for _, path := range []string{"/v1/chat/completions", "/v1/messages", "/v1/responses", "/v1beta/models/test-model:generateContent"} {
		body := map[string]any{"model": "test-model", "messages": []map[string]any{{"role": "user", "content": "abc"}}, "max_tokens": 64}
		if path == "/v1/responses" {
			body = map[string]any{"model": "test-model", "input": "abc"}
		}
		if strings.Contains(path, "generateContent") {
			body = map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "abc"}}}}}
		}
		w, out := f.do(t, "POST", path, key, body)
		if w.Code != 400 || out["error"] == nil || strings.Contains(w.Body.String(), "neverpass") || strings.Contains(w.Body.String(), "127.0.0.1") || w.Header().Get("X-Request-Id") == "" {
			t.Errorf("bad %s error %d: %s", path, w.Code, w.Body)
		}
	}
}
