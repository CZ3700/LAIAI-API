package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/relay"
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
			} else if posts.Load() != 1 || row.Status != invocation.StatusUpstreamError || row.Attempts != 1 || row.ChannelID == 0 || !strings.HasPrefix(row.ErrorBrief, "upstream status 429 ") {
				t.Fatalf("provider response posts=%d status=%s attempts=%d channel=%d", posts.Load(), row.Status, row.Attempts, row.ChannelID)
			}
		})
	}
}

func TestE06DispatchCapacityAttribution(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		primary    bool
	}{
		{"local_chat", "/v1/chat/completions", false},
		{"local_vector", "/v1/embeddings", false},
		{"primary_then_full_chat", "/v1/chat/completions", true},
		{"primary_then_full_vector", "/v1/embeddings", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, db := setupRulesAdminTest(t)
			var calls, backup atomic.Int32
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"error":{"code":"busy"}}`)
			}))
			t.Cleanup(primary.Close)
			fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				backup.Add(1)
				w.WriteHeader(http.StatusBadGateway)
			}))
			t.Cleanup(fallback.Close)
			setupTwoChannels(t, srv, primary.URL, fallback.URL)
			mediaSQL(t, db, `INSERT INTO model_rule_bindings(model,enable_log_content) VALUES ('test-model',1)
				ON CONFLICT(model) DO UPDATE SET enable_log_content=1`)
			key, org := seedUserWithCredit(t, srv, "e06dispatch@example.com", "10")
			var first, last relay.Channel
			if err := db.First(&first, "name = ?", "primary").Error; err != nil {
				t.Fatal(err)
			}
			if err := db.First(&last, "name = ?", "fallback").Error; err != nil {
				t.Fatal(err)
			}
			gateway := srv.srv.relay
			gateway.ConfigureConcurrency(1)
			// A total capacity of one blocks both targets. With two slots
			// the first can be reached, then the backup's own slot is full.
			total := 1
			if tc.primary {
				total = 2
			}
			gateway.ConfigureCapacity(admission.Policy{Total: total}, nil)
			slot, code := gateway.AcquireDispatchLease(t.Context(), &last, uint64(org), "occupied", 1, "interactive")
			if code != 0 || slot == nil {
				t.Fatalf("occupy backup: %d", code)
			}
			defer slot.Close()
			req := map[string]any{"model": "test-model"}
			prefix := "relay:"
			if tc.path == "/v1/embeddings" {
				prefix = "emb:"
				req["input"] = "test"
			} else {
				req["messages"] = []map[string]string{{"role": "user", "content": "test"}}
			}
			w, _ := srv.do(t, "POST", tc.path, key, req)
			if w.Code != 429 || w.Header().Get("Retry-After") == "" || backup.Load() != 0 {
				t.Fatalf("status=%d retry=%q primary=%d backup=%d", w.Code, w.Header().Get("Retry-After"), calls.Load(), backup.Load())
			}
			log := waitInvocation(t, db, "status_code = ?", 429)
			if tc.path == "/v1/chat/completions" && (log.RequestContent == "" || (log.UpstreamReqContent != "") != tc.primary) {
				t.Fatalf("captured client=%t, upstream=%t, actual send=%t", log.RequestContent != "", log.UpstreamReqContent != "", tc.primary)
			}
			var released int64
			if err := db.Table("ledger_holds").Where("idempotency_key = ? AND status = 2 AND captured_amount = 0", prefix+log.RequestID).Count(&released).Error; err != nil {
				t.Fatal(err)
			}
			if !log.CostUSD.IsZero() || released != 1 {
				t.Fatalf("unexpected charge or release count %d", released)
			}
			if tc.primary {
				if log.ErrorBrief != "local capacity or rate limit after upstream attempt" {
					t.Fatalf("wrong 429 source after primary failure: %q", log.ErrorBrief)
				}
				if calls.Load() != 1 || log.Attempts != 1 || log.Status != invocation.StatusUpstreamError || log.ChannelID != first.ID || log.Provider != "openai" {
					t.Fatalf("primary calls=%d attempts=%d status=%s channel=%d, want %d", calls.Load(), log.Attempts, log.Status, log.ChannelID, first.ID)
				}
			} else if calls.Load() != 0 || log.Attempts != 0 || log.Status != invocation.StatusNoChannel || log.ErrorBrief != "local capacity or rate limit" ||
				log.ChannelID != 0 || log.ChannelConfigID != 0 || log.Provider != "" || log.UpstreamErrorCode != "" || log.UpstreamReqContent != "" {
				t.Fatalf("local calls=%d attempts=%d status=%s channel=%d provider=%s brief=%q", calls.Load(), log.Attempts, log.Status, log.ChannelID, log.Provider, log.ErrorBrief)
			}
		})
	}
}

// The last candidate might never receive the request. A real upstream 503,
// a locally open backup after a 502, and no dispatch must remain distinct.
func TestE06CircuitDispatchRecord(t *testing.T) {
	for _, route := range []string{"/v1/chat/completions", "/v1/embeddings"} {
		for _, mode := range []string{"open", "primary-only", "actual"} {
			t.Run(mode+route, func(t *testing.T) {
				srv, db := setupRulesAdminTest(t)
				var primary, backup atomic.Int32
				mock := func(counter *atomic.Int32, status int) string {
					up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						counter.Add(1)
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(status)
						fmt.Fprint(w, `{"error":{"code":"busy"}}`)
					}))
					t.Cleanup(up.Close)
					return up.URL
				}
				setupTwoChannels(t, srv, mock(&primary, 502), mock(&backup, 503))
				key, _ := seedUserWithCredit(t, srv, "cooldown@example.com", "10")
				gateway := srv.srv.relay
				var channels [2]relay.Channel
				for i, name := range []string{"primary", "fallback"} {
					ch := &channels[i]
					if err := db.First(ch, "name = ?", name).Error; err != nil {
						t.Fatal(err)
					}
					if mode == "actual" || mode == "primary-only" && i == 0 {
						continue
					}
					for range 5 {
						permit, _, err := gateway.AdmitTarget(t.Context(), ch)
						if err != nil || permit == nil {
							t.Fatalf("preparing cooldown for %s: %v", name, err)
						}
						permit.Finish(relay.CircuitFailure)
					}
				}
				body := map[string]any{"model": "test-model"}
				if route == "/v1/embeddings" {
					body["input"] = "hello"
				} else {
					body["messages"] = []map[string]string{{"role": "user", "content": "hello"}}
				}
				w, _ := srv.do(t, "POST", route, key, body)
				count := int(primary.Load() + backup.Load())
				want := map[string]int{"open": 0, "primary-only": 1, "actual": 2}[mode]
				if w.Code != 503 || count != want || primary.Load() > 1 || backup.Load() > 1 || (mode != "actual" && w.Header().Get("Retry-After") == "") {
					t.Fatalf("status=%d retry=%q primary=%d backup=%d", w.Code, w.Header().Get("Retry-After"), primary.Load(), backup.Load())
				}
				log := waitInvocation(t, db, "status_code = ?", 503)
				if log.Attempts != want || !log.CostUSD.IsZero() {
					t.Fatalf("attempts=%d expected=%d cost=%s", log.Attempts, want, log.CostUSD)
				}
				status := invocation.StatusUpstreamError
				var owner uint64
				switch mode {
				case "open":
					status = invocation.StatusNoChannel
					if log.Provider != "" || log.ChannelConfigID != 0 || log.UpstreamErrorCode != "" || log.UpstreamReqContent != "" {
						t.Errorf("unsent supplier fields, provider=%q code=%q", log.Provider, log.UpstreamErrorCode)
					}
				case "primary-only":
					owner = channels[0].ID
				case "actual":
					owner = channels[1].ID
				}
				if log.Status != status || log.ChannelID != owner || strings.HasPrefix(log.ErrorBrief, "local ") != (mode != "actual") {
					t.Fatalf("log=%s channel=%d expected=%d message=%q", log.Status, log.ChannelID, owner, log.ErrorBrief)
				}
			})
		}
	}
}
