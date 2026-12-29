package server

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/shopspring/decimal"
)

// A 101 handshake and an earlier billed response must not hide the provider's
// later failure. Session accounting is a single row with completed usage only.
func TestM13Realtime(t *testing.T) {
	srv, db := setupRelayServer(t)
	gateway := newRealtimeTestServer(t, srv.engine)
	n := 0
	up := newMockRealtimeUpstream(t, func([]byte) (string, bool) {
		n++
		if n == 1 {
			return strings.Replace(rtDoneFixture, `"usage"`, `"id":"private-ok","status":"completed","usage"`, 1), false
		}
		return `{"type":"response.done","response":{"status":"failed","id":"private-error","status_details":{"error":{"message":"private payload"}}}}`, true
	})
	setupRealtimeChannel(t, srv, up.URL, "gpt-realtime")
	key, org := seedUserWithCredit(t, srv, "rt-archive@example.com", "10")
	cli, _, err := websocket.DefaultDialer.Dial(wsURL(gateway.URL, "/v1/realtime?model=gpt-realtime"), http.Header{"Authorization": {"Bearer " + key}})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	_ = cli.SetReadDeadline(time.Now().Add(5 * time.Second))
	for range 2 {
		if err := cli.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create"}`)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := cli.ReadMessage(); err != nil {
			t.Fatal(err)
		}
	}
	inv := waitInvocation(t, db, "org_id=? AND modality=?", org, invocation.ModalityRealtime)
	if inv.Status != invocation.StatusUpstreamError || inv.StatusCode != 502 || inv.FinishReason != "failed" || inv.Protocol != "realtime" || !inv.IsStream || inv.PromptTokens != 11000 || inv.CompletionTokens != 11000 || !inv.CostUSD.Equal(decimal.RequireFromString("3.04")) || strings.Contains(inv.ErrorBrief, "private") {
		t.Fatalf("archive=%+v", inv)
	}
	var rows int64
	if err := db.Model(&invocation.Invocation{}).Where("org_id=? AND modality=?", org, invocation.ModalityRealtime).Count(&rows).Error; err != nil || rows != 1 {
		t.Fatalf("session records=%d error=%v", rows, err)
	}
}

func TestM13CapacityPerResponse(t *testing.T) {
	srv, db := setupRelayServer(t)
	srv.srv.relay.ConfigureCapacity(admission.Policy{Total: 2, Shared: true, Org: 1, WSConnections: 1, WSResponses: 1}, testredis.Start(t))
	gateway := newRealtimeTestServer(t, srv.engine)
	var n atomic.Int32
	up := newMockRealtimeUpstream(t, func([]byte) (string, bool) { n.Add(1); return rtDoneFixture, false })
	setupRealtimeChannel(t, srv, up.URL, "gpt-realtime")
	key, org := seedUserWithCredit(t, srv, "rt-window@example.com", "100")
	if q := db.Exec("UPDATE api_keys SET rpm_limit=1 WHERE org_id=?", org); q.Error != nil || q.RowsAffected != 1 {
		t.Fatalf("seed limit %d %v", q.RowsAffected, q.Error)
	}
	beginRateMinute(t)
	cli, _, err := websocket.DefaultDialer.Dial(wsURL(gateway.URL, "/v1/realtime?model=gpt-realtime"), http.Header{"Authorization": {"Bearer " + key}})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	_ = cli.SetReadDeadline(time.Now().Add(5 * time.Second))
	for i := range 2 {
		if err := cli.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create"}`)); err != nil {
			t.Fatal(err)
		}
		_, _, err := cli.ReadMessage()
		if i == 0 && err != nil {
			t.Fatalf("first response rejected %v", err)
		}
		if i == 1 && !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
			t.Fatalf("second response expected 1008, got %v upstream=%d", err, n.Load())
		}
	}
	inv := waitInvocation(t, db, "org_id=? AND modality=?", org, invocation.ModalityRealtime)
	if inv.StatusCode != 429 || inv.FinishReason != "limited" || n.Load() != 1 {
		t.Fatalf("upstream=%d result=%s code=%d", n.Load(), inv.FinishReason, inv.StatusCode)
	}
}

func TestE06RealtimeTurns(t *testing.T) {
	var n atomic.Int32
	up := newMockRealtimeUpstream(t, func([]byte) (string, bool) {
		if n.Add(1) == 1 {
			return strings.Replace(rtDoneFixture, `"usage"`, `"id":"r1","usage"`, 1), false
		}
		return `{"type":"response.done","response":{"id":"r2","status":"failed"}}`, true
	})
	rig := newMediaRig(t, up.URL, 20)
	setupRealtimeChannel(t, rig.app, up.URL, "gpt-realtime")
	gateway := newRealtimeTestServer(t, rig.app.engine)
	cli, res, err := websocket.DefaultDialer.Dial(wsURL(gateway.URL, "/v1/realtime?model=gpt-realtime"), http.Header{"Authorization": {"Bearer " + rig.key}})
	if err != nil {
		t.Fatalf("dial %v res=%v", err, res.StatusCode)
	}
	defer cli.Close()
	_ = cli.SetReadDeadline(time.Now().Add(5 * time.Second))
	for range 2 {
		if err := cli.WriteJSON(map[string]any{"type": "response.create"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := cli.ReadMessage(); err != nil {
			t.Fatal(err)
		}
	}
	inv := waitInvocation(t, rig.db, "org_id=? AND modality=?", rig.org, invocation.ModalityRealtime)
	rig.app.srv.relay.Rec.Close()
	var turns []invocation.Attempt
	if err := rig.db.Table("invocation_attempts").Where("request_id=?", inv.RequestID).Order("attempt").Find(&turns).Error; err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 || inv.Attempts != 2 || turns[0].Terminal != "completed" || turns[1].Terminal != "failed" || turns[0].Delivery != "delivered" || turns[0].Operation != "turn" || turns[0].OutputTokens != 11000 || turns[1].UsagePresent || turns[1].ReleasedUs == 0 {
		t.Fatalf("%d turns, events=%+v", inv.Attempts, turns)
	}
}

func TestM13ObservedIncompleteUsage(t *testing.T) {
	events := []string{
		strings.Replace(rtDoneFixture, `"usage"`, `"id":"complete","status":"completed","usage"`, 1),
		`{"type":"response.done","response":{"id":"zero","status":"incomplete","status_details":{"reason":"max_output_tokens"},"usage":{"total_tokens":0}}}`,
		`{"type":"response.done","response":{"id":"short","status":"incomplete","status_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":200,"output_tokens":70,"total_tokens":270,"input_token_details":{"text_tokens":200},"output_token_details":{"audio_tokens":70}}}}`,
		`{"type":"response.done","response":{"id":"missing","status":"incomplete","status_details":{"reason":"private-detail"},"usage":{"total_tokens":55}}}`,
	}
	var calls atomic.Int32
	up := newMockRealtimeUpstream(t, func([]byte) (string, bool) {
		idx := int(calls.Add(1) - 1)
		return events[idx], idx+1 == len(events)
	})
	r := newMediaRig(t, up.URL, 25)
	setupRealtimeChannel(t, r.app, up.URL, "gpt-realtime")
	gateway := newRealtimeTestServer(t, r.app.engine)
	cli, _, err := websocket.DefaultDialer.Dial(wsURL(gateway.URL, "/v1/realtime?model=gpt-realtime"), http.Header{"Authorization": {"Bearer " + r.key}})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	_ = cli.SetReadDeadline(time.Now().Add(5 * time.Second))
	for _, event := range events {
		if err := cli.WriteJSON(map[string]any{"type": "response.create"}); err != nil {
			t.Fatal(err)
		}
		if _, got, err := cli.ReadMessage(); err != nil || string(got) != event {
			t.Fatalf("terminal changed: %v", err)
		}
	}
	inv, rows, acc, key := realtimeKeyResult(t, r)
	if inv.FinishReason != "incomplete" || inv.PromptTokens != 11000 || inv.CompletionTokens != 11000 || !inv.CostUSD.Equal(decimal.RequireFromString("3.04")) || !key.UsedAmount.Equal(inv.CostUSD) || !acc.PostedBalance.Equal(decimal.RequireFromString("4996.96")) || !acc.HeldAmount.IsZero() {
		t.Errorf("reason=%s tokens=%d/%d cost=%s key=%s ledger=%s held=%s", inv.FinishReason, inv.PromptTokens, inv.CompletionTokens, inv.CostUSD, key.UsedAmount, acc.PostedBalance, acc.HeldAmount)
	}
	if len(rows) != len(events) {
		t.Fatalf("attempts=%d", len(rows))
	}
	for i, row := range rows {
		if row.UsagePresent != (i < 3) || row.OutputTokens != []int64{11000, 0, 70, 0}[i] || i > 0 && row.Terminal != "incomplete" || row.ReleasedUs == 0 {
			t.Errorf("turn=%d present=%t output=%d status=%s", i+1, row.UsagePresent, row.OutputTokens, row.Terminal)
		}
	}
	for _, want := range []string{`"incomplete_turns"`, `"reason":"max_output_tokens"`, `"audio_out":70`, `"text_in":200`, `"turn":2`, `"turn":4`} {
		if !strings.Contains(inv.ResponseContent, want) {
			t.Errorf("missing %s in observed usage", want)
		}
	}
	if strings.Contains(inv.ResponseContent, "private-") {
		t.Error("unrecognized upstream detail persisted")
	}
}

// A terminal from the upstream may report valid partial usage even when a
// customer cancels. It can be observed independently of pricing.
func TestM13ObserveCancelledUsage(t *testing.T) {
	events := []struct{ send, reply string }{
		{`{"type":"response.create"}`, strings.Replace(rtDoneFixture, `"usage"`, `"status":"completed","id":"ok","usage"`, 1)},
		{`{"type":"response.create"}`, `{"type":"response.created","response":{"id":"part"}}`},
		{`{"type":"response.cancel","response_id":"part"}`, `{"type":"response.done","response":{"id":"part","status":"cancelled","status_details":{"reason":"client_cancelled"},"usage":{"input_tokens":14,"output_tokens":8,"total_tokens":22,"input_token_details":{"text_tokens":14},"output_token_details":{"audio_tokens":8}}}}`},
		{`{"type":"response.create"}`, `{"type":"response.created","response":{"id":"zero"}}`},
		{`{"type":"response.cancel","response_id":"zero"}`, `{"type":"response.done","response":{"id":"zero","status":"cancelled","status_details":{"reason":"client_cancelled"},"usage":{"total_tokens":0}}}`},
		{`{"type":"response.create"}`, `{"type":"response.created","response":{"id":"missing"}}`},
		{`{"type":"response.cancel","response_id":"missing"}`, `{"type":"response.done","response":{"id":"missing","status":"cancelled","status_details":{"reason":"client_cancelled"}}}`},
		{`{"type":"response.create"}`, `{"type":"response.created","response":{"id":"bad"}}`},
		{`{"type":"response.cancel","response_id":"bad"}`, `{"type":"response.done","response":{"id":"bad","status":"canceled","status_details":{"reason":"private-cancel-detail"},"usage":{"total_tokens":1,"output_token_details":{"audio_tokens":8}}}}`},
	}
	var n atomic.Int32
	up := newMockRealtimeUpstream(t, func(b []byte) (string, bool) {
		i := int(n.Add(1)) - 1
		if i >= len(events) || string(b) != events[i].send {
			t.Error("unexpected event or replay")
			return "", true
		}
		return events[i].reply, i == len(events)-1
	})
	r := newMediaRig(t, up.URL, 20)
	setupRealtimeChannel(t, r.app, up.URL, "gpt-realtime")
	server := newRealtimeTestServer(t, r.app.engine)
	cli, _, err := websocket.DefaultDialer.Dial(wsURL(server.URL, "/v1/realtime?model=gpt-realtime"), http.Header{"Authorization": {"Bearer " + r.key}})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	_ = cli.SetReadDeadline(time.Now().Add(5 * time.Second))
	for _, e := range events {
		if err := cli.WriteMessage(websocket.TextMessage, []byte(e.send)); err != nil {
			t.Fatal(err)
		}
		if _, got, err := cli.ReadMessage(); err != nil || string(got) != e.reply {
			t.Fatalf("response changed: %v", err)
		}
	}
	inv, rows, account, key := realtimeKeyResult(t, r)
	if len(rows) != 5 || n.Load() != int32(len(events)) {
		t.Fatalf("turns=%d frames=%d", len(rows), n.Load())
	}
	if inv.FinishReason != "cancelled" || inv.PromptTokens != 11000 || inv.CompletionTokens != 11000 || !inv.CostUSD.Equal(decimal.RequireFromString("3.04")) || !key.UsedAmount.Equal(inv.CostUSD) || !account.PostedBalance.Equal(decimal.RequireFromString("4996.96")) || !account.HeldAmount.IsZero() {
		t.Error("cost or session mismatch")
	}
	for i, row := range rows {
		if (i == 0 && row.Terminal != "completed") || (i > 0 && row.Terminal != "cancelled") || row.ReleasedUs == 0 || row.UsagePresent != (i < 3) || row.OutputTokens != []int64{11000, 8, 0, 0, 0}[i] {
			t.Errorf("turn %d terminal, release or observed usage differs", i+1)
		}
	}
	for _, want := range []string{`"cancelled_turns"`, `"text_in":14`, `"audio_out":8`, `"reason":"client_cancelled"`} {
		if !strings.Contains(inv.ResponseContent, want) {
			t.Errorf("missing %s in observed cancellation record", want)
		}
	}
	if strings.Contains(inv.ResponseContent, "private-") || strings.Count(inv.ResponseContent, `"audio_out"`) != 2 {
		t.Error("cancel reason or invalid counters persisted")
	}
}
