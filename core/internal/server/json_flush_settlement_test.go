package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type closeOnFinalFlush struct {
	*httptest.ResponseRecorder
	close context.CancelFunc
	fail  bool
}

func (w closeOnFinalFlush) FlushError() error {
	w.ResponseRecorder.Flush()
	w.close()
	if w.fail {
		return io.ErrClosedPipe
	}
	return nil
}

// Closing immediately after a full flush and a failed flush have different
// delivery outcomes. Neither permits a replay or another ledger capture.
func TestR05FinalFlushSettlement(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"chat-1","object":"chat.completion","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`)
	}))
	defer up.Close()
	f := newMediaRig(t, up.URL, 60)
	setupChannelAndPrice(t, f.app, up.URL)
	cases := []struct {
		maxTokens int
		fail      bool
		delivery  string
		code      int
	}{
		{512, false, "delivered", 200}, {512, true, "failed", 499},
		{2048, false, "delivered", 200}, {2048, true, "failed", 499},
	}
	ids := make([]string, len(cases))
	seen := map[string]bool{"": true}
	for i, tc := range cases {
		ctx, cancel := context.WithCancel(t.Context())
		body := `{"model":"test-model","messages":[{"role":"user","content":"question"}],"max_tokens":` + strconv.Itoa(tc.maxTokens) + "}"
		req := httptest.NewRequestWithContext(ctx, "POST", "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+f.key)
		rec := httptest.NewRecorder()
		f.app.engine.ServeHTTP(closeOnFinalFlush{rec, cancel, tc.fail}, req)
		flushed := ctx.Err() != nil && rec.Flushed
		cancel()
		if !flushed || rec.Code != 200 || !strings.Contains(rec.Body.String(), `"hello"`) || rec.Header().Get("Content-Length") != strconv.Itoa(rec.Body.Len()) {
			t.Fatalf("invalid final flush %d: status=%d flushed=%v size=%d", i, rec.Code, flushed, rec.Body.Len())
		}
		ids[i] = rec.Header().Get("X-Request-Id")
		if seen[ids[i]] {
			t.Fatalf("case %d missing or repeated request ID", i)
		}
		seen[ids[i]] = true
	}
	f.app.srv.relay.Rec.Close()
	if calls.Load() != int32(len(cases)) {
		t.Fatalf("dispatch mismatch, calls=%d", calls.Load())
	}
	for i, tc := range cases {
		inv := waitInvocation(t, f.peer, "request_id=?", ids[i])
		if inv.StatusCode != tc.code || (inv.Status == "success") == tc.fail || inv.Attempts != 1 || !inv.CostUSD.IsPositive() || inv.PromptTokens != 1000 || inv.CompletionTokens != 500 {
			t.Errorf("case %d status=%s code=%d attempts=%d cost=%s usage=%d/%d", i, inv.Status, inv.StatusCode, inv.Attempts, inv.CostUSD, inv.PromptTokens, inv.CompletionTokens)
		}
		var rows []struct {
			Terminal, Delivery string
			CanceledUs         int64
		}
		if err := f.peer.Table("invocation_attempts").Where("request_id=?", ids[i]).Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].Terminal != "completed" || rows[0].Delivery != tc.delivery || (!tc.fail && rows[0].CanceledUs != 0) {
			t.Errorf("case %d trace %+v error=%v", i, rows, err)
		}
		// A small hold is captured once plus the precise excess. A larger
		// hold needs just one capture. Both leave the same final balance.
		var ok bool
		err := f.peer.Raw(`SELECT count(*)=1 AND bool_and(h.status=1 AND l.cost_usd=0.005
                AND h.captured_amount=least(h.amount,l.cost_usd) AND j.delta=-h.captured_amount
                AND (o.id IS NOT NULL)=? AND (o.id IS NULL OR (o.kind='debit' AND o.delta<0 AND o.ref_type='usage_overage'))
                AND j.delta+coalesce(o.delta,0)=-l.cost_usd AND a.held_amount=0 AND a.posted_balance=4999.98)
            FROM logs l JOIN ledger_holds h ON h.idempotency_key='relay:'||l.request_id
            JOIN ledger_accounts a ON a.id=h.account_id AND a.org_id=l.org_id
            JOIN ledger_journal j ON j.hold_id=h.id AND j.account_id=a.id AND j.kind='capture'
            LEFT JOIN ledger_journal o ON o.idempotency_key='overage:'||h.id AND o.account_id=a.id
            WHERE l.request_id=? AND l.org_id=?`, tc.maxTokens == 512, ids[i], f.org).Scan(&ok).Error
		if err != nil || !ok {
			t.Errorf("case %d expected one reconciled capture, error=%v", i, err)
		}
	}
}
