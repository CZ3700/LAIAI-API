package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
)

type retrievalWriteSink struct {
	*httptest.ResponseRecorder
	fault       string
	cancel      context.CancelFunc
	writes      int
	beforeWrite func()
}

func (w *retrievalWriteSink) Write(p []byte) (int, error) {
	w.writes++
	if w.beforeWrite != nil {
		w.beforeWrite()
	}
	if w.fault == "short" {
		return w.ResponseRecorder.Write(p[:len(p)/2])
	}
	if w.fault == "canceled" {
		w.cancel()
	}
	return w.ResponseRecorder.Write(p)
}

func (w *retrievalWriteSink) FlushError() error {
	if w.fault == "flush" {
		return io.ErrClosedPipe
	}
	w.ResponseRecorder.Flush()
	return nil
}

func TestM14ClientWriteFailure(t *testing.T) {
	for _, tc := range []struct{ path, query, answer string }{
		{"embeddings", `"input":"one"`, `"data":[{"index":0,"embedding":[1,2]}]`},
		{"rerank", `"query":"q","documents":["test"]`, `"results":[{"index":0,"relevance_score":0.9}]`},
		{"chat/completions", `"messages":[{"role":"user","content":"q"}]`, `"id":"ok","choices":[{"index":0,"message":{"role":"assistant","content":"test"},"finish_reason":"stop"}]`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{%s,"usage":{"prompt_tokens":7000,"total_tokens":7000}}`, tc.answer)
			}))
			defer up.Close()
			srv, db := setupRelayServer(t)
			setupEmbeddingsChannel(t, srv, up.URL)
			key, orgID := seedUserWithCredit(t, srv, "writer@example.invalid", "10")
			account := func(t *testing.T) ledger.Account {
				t.Helper()
				var row ledger.Account
				if err := db.Where("org_id = ? AND type = ?", uint64(orgID), ledger.AccountUserCredit).Take(&row).Error; err != nil {
					t.Fatal(err)
				}
				return row
			}
			for i, fault := range []string{"short", "flush", "canceled", "ok"} {
				t.Run(fault, func(t *testing.T) {
					before := account(t)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					req := httptest.NewRequestWithContext(ctx, "POST", "/v1/"+tc.path,
						strings.NewReader(`{"model":"embed-test",`+tc.query+"}"))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Authorization", "Bearer "+key)
					w := &retrievalWriteSink{ResponseRecorder: httptest.NewRecorder(), fault: fault, cancel: cancel}
					w.beforeWrite = func() {
						current := account(t)
						if !current.HeldAmount.Round(8).IsZero() || !current.PostedBalance.LessThan(before.PostedBalance) {
							t.Errorf("body before ledger reconciliation: held=%s, debit=%s", current.HeldAmount, before.PostedBalance.Sub(current.PostedBalance))
						}
					}
					srv.engine.ServeHTTP(w, req)
					inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
					after := account(t)
					if debited := before.PostedBalance.Sub(after.PostedBalance).Round(8); !debited.Equal(inv.CostUSD.Round(8)) || !after.HeldAmount.Round(8).IsZero() {
						t.Errorf("ledger mismatch: debited=%s recorded=%s held=%s", debited, inv.CostUSD, after.HeldAmount)
					}
					if w.Code != 200 || w.writes != 1 || calls.Load() != int32(i+1) || inv.Attempts != 1 ||
						inv.PromptTokens != 7000 || !inv.CostUSD.IsPositive() {
						t.Fatalf("dispatch or usage changed: HTTP=%d writes=%d calls=%d attempts=%d tokens=%d cost=%s",
							w.Code, w.writes, calls.Load(), inv.Attempts, inv.PromptTokens, inv.CostUSD)
					}
					if fault == "ok" {
						if inv.Status != invocation.StatusSuccess || inv.StatusCode != 200 || !w.Flushed {
							t.Fatalf("lost valid delivery: %s/%d flushed=%t", inv.Status, inv.StatusCode, w.Flushed)
						}
					} else if inv.Status != invocation.StatusUpstreamError || inv.StatusCode != 499 {
						t.Fatalf("client failure recorded as %s/%d", inv.Status, inv.StatusCode)
					}
				})
			}
		})
	}
}
