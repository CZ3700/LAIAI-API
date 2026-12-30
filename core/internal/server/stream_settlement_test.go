package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// A heartbeat commits the HTTP response. It neither completes an operation
// nor licenses another send, a fee, or estimated tokens for an error frame.
func TestR05FramingOnlySettlement(t *testing.T) {
	old := relay.StreamHeartbeatInterval
	relay.StreamHeartbeatInterval = 10 * time.Millisecond
	t.Cleanup(func() { relay.StreamHeartbeatInterval = old })
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n <= 2 {
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
			_, _ = io.WriteString(w, ":ping\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"error":{"message":"not a chat response"}}`)
	}))
	defer up.Close()
	f := newMediaRig(t, up.URL, 60)
	setupChannelAndPrice(t, f.app, up.URL)
	var ids []string
	for _, tc := range []struct {
		path, body string
		code       int
	}{
		{"/v1/chat/completions", `{"model":"test-model","messages":[{"role":"user","content":"hi"}],"stream":true}`, 200},
		{"/v1/responses", `{"model":"test-model","input":"hi","stream":true}`, 200},
		{"/v1/chat/completions", `{"model":"test-model","messages":[{"role":"user","content":"hi"}]}`, 502},
	} {
		w, _ := mediaReq(f.app, "POST", tc.path, f.key, tc.body, nil)
		if w.Code != tc.code || tc.code == 200 && !strings.HasPrefix(w.Body.String(), ":") {
			t.Errorf("expected HTTP %d, got %d %.130s", tc.code, w.Code, w.Body.String())
		}
		ids = append(ids, w.Header().Get("X-Request-Id"))
	}
	f.app.srv.relay.Rec.Close()
	if hits.Load() != 3 {
		t.Errorf("dispatch count %d", hits.Load())
	}
	for i, id := range ids {
		inv := waitInvocation(t, f.peer, "request_id=?", id)
		if inv.Attempts != 1 || inv.Status == "success" || !inv.CostUSD.IsZero() || inv.PromptTokens != 0 || inv.CompletionTokens != 0 {
			t.Errorf("case %d status=%s billed=%s usage=%d/%d", i, inv.Status, inv.CostUSD, inv.PromptTokens, inv.CompletionTokens)
		}
		var a struct {
			Terminal, Delivery, ErrorFamily string
			FirstContentUs                  int64
		}
		if err := f.peer.Table("invocation_attempts").Where("request_id=?", id).Take(&a).Error; err != nil || a.FirstContentUs > 0 || a.ErrorFamily == "" || a.ErrorFamily == "none" || a.Terminal == "completed" || a.Terminal == "unknown" || a.Delivery == "delivered" {
			t.Errorf("case %d trace %+v err %v", i, a, err)
		}
	}
	var balancesOK bool
	if err := f.peer.Raw(`SELECT held_amount=0 AND posted_balance=5000 AND NOT EXISTS (SELECT FROM ledger_holds WHERE status=0) FROM ledger_accounts WHERE org_id=? AND type='user_credit'`, f.org).Scan(&balancesOK).Error; err != nil || !balancesOK {
		t.Fatalf("unsettled balance: %v", err)
	}
}
