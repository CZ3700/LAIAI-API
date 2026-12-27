package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

func TestM14Retrieval(t *testing.T) {
	for _, tc := range []struct {
		path, answer string
		req          map[string]any
	}{
		{"/v1/embeddings", `"data":[{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":7000}}`, map[string]any{"model": "embed-test", "input": "one"}},
		{"/v1/rerank", `"results":[{"index":0,"relevance_score":0.7}],"meta":{"billed_units":{"search_units":777777}}}`, map[string]any{"model": "embed-test", "query": "q", "documents": []string{"test"}}},
	} {
		t.Run(strings.TrimPrefix(tc.path, "/v1/"), func(t *testing.T) {
			srv, db := setupRelayServer(t)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, "{")
				w.(http.Flusher).Flush()
				time.Sleep(120 * time.Millisecond)
				fmt.Fprint(w, tc.answer)
			}))
			defer up.Close()
			setupEmbeddingsChannel(t, srv, up.URL)
			key, _ := seedUserWithCredit(t, srv, "retrieval@example.com", "10")
			w, out := srv.do(t, "POST", tc.path, key, tc.req)
			if w.Code != 200 {
				t.Fatalf("status=%d %v", w.Code, out)
			}
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			t.Logf("first_byte_ms=%d duration_ms=%d prompt_tokens=%d source=%s", inv.FRTMs, inv.DurationMs, inv.PromptTokens, inv.UsageSource)
			if inv.DurationMs-inv.FRTMs < 85 {
				t.Errorf("first response byte measured at end of body")
			}
			if tc.path == "/v1/rerank" {
				if inv.UsageSource != invocation.UsageSourceEstimated || inv.PromptTokens <= 0 || inv.PromptTokens >= 100 || !strings.Contains(inv.ResponseContent, `"search_units":777777`) {
					t.Fatalf("units misattributed: %s", inv.ResponseContent)
				}
			}
		})
	}
}
