package server

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

const captureChatBody = `{"model":"test-model","messages":[{"role":"user","content":"private-request-marker"}],"max_tokens":8}`
const captureChatReply = `{"id":"ok","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"private-output-marker"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`

func TestE08UntrustedMetadata(t *testing.T) {
	f, db, _, token, key := setupStage2Server(t)
	var logs bytes.Buffer
	f.srv.relay.Log = slog.New(slog.NewJSONHandler(&logs, nil))
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			w.Header().Set("X-Request-ID", "https://example.invalid/?sig=private-id-marker")
			fmt.Fprint(w, strings.Replace(captureChatReply, `"stop"`, `"private-finish-marker"`, 1))
		case 2:
			w.Header().Set("Request-ID", "private-freeform-marker")
			fmt.Fprint(w, captureChatReply)
		case 3:
			w.Header().Set("Content-Type", `text/html; note="https://example.invalid/?sig=private-header-marker"`)
			fmt.Fprint(w, "private-page-marker")
		case 4:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":"private-error-marker","type":"invalid_request_error"}}`)
		case 5:
			w.Header().Set("X-Request-ID", "req_0123456789abcdef")
			fmt.Fprint(w, captureChatReply)
		case 6:
			w.Header().Set("X-Request-ID", "private-media-marker")
			fmt.Fprint(w, `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[1,2]}],"usage":{"prompt_tokens":2,"total_tokens":2}}`)
		}
	}))
	defer up.Close()
	setupChannelAndPrice(t, f, up.URL)
	var ids []string
	for i, code := range []int{200, 200, 502, 400, 200, 200} {
		path, body := "/v1/chat/completions", captureChatBody
		if i == 5 {
			path, body = "/v1/embeddings", `{"model":"test-model","input":"private-input-marker"}`
		}
		w, _ := mediaReq(f, "POST", path, key, body, map[string]string{
			"User-Agent": "curl/8.2 https://example.invalid/?sig=private-agent-marker",
			"Referer":    "https://example.invalid/private-ref-marker?sig=private-signed-marker",
		})
		if w.Code != code {
			t.Fatalf("fixture %d returned HTTP %d, want %d", i, w.Code, code)
		}
		ids = append(ids, w.Header().Get("X-Request-ID"))
	}
	f.srv.relay.Rec.Close()
	if calls.Load() != int32(len(ids)) {
		t.Fatalf("unexpected retries: %d", calls.Load())
	}
	for i, id := range ids {
		var inv invocation.Invocation
		if err := db.Where("request_id=?", id).Take(&inv).Error; err != nil {
			t.Fatal(err)
		}
		if strings.Contains(fmt.Sprintf("%+v", inv), "private-") {
			t.Errorf("untrusted metadata in row %d", i)
		}
		if i == 3 && inv.UpstreamErrorCode != "invalid_request_error" {
			t.Errorf("lost typed classification: %q", inv.UpstreamErrorCode)
		}
		if i == 4 && (inv.UpstreamRequestID != "req_0123456789abcdef" || inv.FinishReason != "stop" || inv.UserAgent != "curl/8.2") {
			t.Error("lost safe diagnostic metadata")
		}
		w, _ := f.do(t, "GET", fmt.Sprintf("/api/v1/logs/%d/detail", inv.ID), token, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), "private-") {
			t.Errorf("unexpected detail %d HTTP %d", i, w.Code)
		}
	}
	if strings.Contains(logs.String(), "private-") {
		t.Error("untrusted header in operational logs")
	}
}

func TestE08TaskUsage(t *testing.T) {
	f, db := setupRelayServer(t)
	ark := newMockArk(t)
	svc := setupTaskEnv(t, f, db, ark.srv.URL)
	svc.Rec = f.srv.relay.Rec
	key, _ := seedUserWithCredit(t, f, "usage@capture.invalid", "10")
	id := submitVideoTask(t, f, key)
	ark.queryState.Store(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://cdn.invalid/example.mp4"},
		"usage":{"completion_tokens":50000,"completion_tokens_details":{"reasoning_tokens":42,"arguments":"private-args"},
		"vendor":{"url":"https://example.invalid/p?sig=private-url"},"prompt_tokens":"private-prompt"}}`)
	if n := svc.PollOnce(t.Context()); n != 1 {
		t.Fatalf("claims=%d", n)
	}
	svc.Rec.Close()
	inv := waitInvocation(t, db, "request_id=?", id)
	if inv.CompletionTokens != 50000 || inv.Status != invocation.StatusSuccess || inv.CostUSD.String() != "0.5" {
		t.Fatal("task accounting changed")
	}
	if strings.Contains(inv.ResponseContent, "private-") || !strings.Contains(inv.ResponseContent, `"completion_tokens":50000`) || !strings.Contains(inv.ResponseContent, `"reasoning_tokens":42`) || !strings.Contains(inv.ResponseContent, id) {
		t.Error("expected only structured usage and task metadata")
	}
}

// A broad billing hint can flag a channel for review. A fallback display
// label must never grant replay of an ambiguous 400 rejection.
func TestE08DiagnosticLabelsCannotAuthorizeReplay(t *testing.T) {
	f, db := setupRelayServer(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"code":"private-opaque-marker","type":"invalid_api_key","message":"billing argument malformed"}}`)
	}))
	defer up.Close()
	setupTwoChannels(t, f, up.URL, up.URL)
	key, _ := seedUserWithCredit(t, f, "replay@capture.invalid", "10")
	for _, tc := range []struct{ path, body string }{
		{"/v1/chat/completions", captureChatBody},
		{"/v1/embeddings", `{"model":"test-model","input":"hello"}`},
	} {
		before := calls.Load()
		w, _ := mediaReq(f, "POST", tc.path, key, tc.body, nil)
		if w.Code != 400 || calls.Load() != before+1 {
			t.Errorf("%s: HTTP %d, attempts %d", tc.path, w.Code, calls.Load()-before)
		}
		inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-ID"))
		if inv.UpstreamErrorCode != "invalid_api_key" || inv.Attempts != 1 {
			t.Errorf("diagnostic=%q attempts=%d", inv.UpstreamErrorCode, inv.Attempts)
		}
	}
}
