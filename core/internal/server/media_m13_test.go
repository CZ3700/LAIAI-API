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
