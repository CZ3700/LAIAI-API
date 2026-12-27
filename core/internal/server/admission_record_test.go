package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

func TestE06LocalAndUpstreamRejections(t *testing.T) {
	const chat = "/v1/chat/completions"
	for _, tc := range []struct {
		name, route string
		local       bool
	}{
		{"model_chat", chat, true}, {"model_embeddings", "/v1/embeddings", true}, {"upstream_chat", chat, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, db := setupRelayServer(t)
			var posts atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"error":{"code":"rate_limit","message":"limited"}}`)
			}))
			t.Cleanup(up.Close)
			setupChannelAndPrice(t, srv, up.URL)
			key, org := seedUserWithCredit(t, srv, "local-window@example.com", "10")
			if tc.local {
				if err := db.Exec("INSERT INTO ext_settings (name,value) VALUES ('model_rate_limit_enabled','true'),('model_rate_limit_rpm','1')").Error; err != nil {
					t.Fatal(err)
				}
				if code, _ := srv.srv.relay.ModelWindow(t.Context(), uint64(org), "test-model"); code != 0 {
					t.Fatalf("reserving model capacity %d", code)
				}
			}
			req := map[string]any{"model": "test-model"}
			if tc.route == chat {
				req["messages"] = []map[string]string{{"role": "user", "content": "a"}}
			} else {
				req["input"] = "a"
			}
			w, _ := srv.do(t, "POST", tc.route, key, req)
			if w.Code != 429 {
				t.Fatalf("http=%d", w.Code)
			}
			row := waitInvocation(t, db, "status_code = ?", 429)
			if tc.local {
				if posts.Load() != 0 || row.Status != invocation.StatusNoChannel || row.Attempts != 0 || row.ChannelID != 0 || row.UpstreamErrorCode != "" || row.ErrorBrief != "local capacity or rate limit" {
					t.Fatalf("local response attributed incorrectly posts=%d status=%s attempts=%d channel=%d error=%s brief=%s", posts.Load(), row.Status, row.Attempts, row.ChannelID, row.UpstreamErrorCode, row.ErrorBrief)
				}
			} else if posts.Load() != 1 || row.Status != invocation.StatusUpstreamError || row.Attempts != 1 || row.ChannelID == 0 {
				t.Fatalf("provider response posts=%d status=%s attempts=%d channel=%d", posts.Load(), row.Status, row.Attempts, row.ChannelID)
			}
		})
	}
}
