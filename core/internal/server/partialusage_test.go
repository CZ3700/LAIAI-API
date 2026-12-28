package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An omitted completion count must be estimated independently. An explicitly
// reported zero is a different state (covered by TestP12TerminalMatrix).
func TestPartialUsageCompletionEstimated(t *testing.T) {
	srv, db := setupRelayServer(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[{"message":{"role":"assistant","content":"this is a fairly long assistant reply that clearly cost output tokens"}}],"usage":{"prompt_tokens":50}}`)
	}))
	defer up.Close()
	setupChannelAndPrice(t, srv, up.URL)
	apiKey, orgID := seedUserWithCredit(t, srv, "partial@gmail.com", "100")

	w, out := srv.do(t, "POST", "/v1/chat/completions", apiKey, map[string]any{
		"model": "test-model", "messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	if w.Code != 200 {
		t.Fatalf("relay = %d %v", w.Code, out)
	}
	inv := waitInvocation(t, db, "org_id = ?", uint64(orgID))
	if inv.CompletionTokens == 0 {
		t.Fatalf("completion_tokens = 0; expected byte-estimated >0 (output must not bill free when upstream omits completion)")
	}
}
