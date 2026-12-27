package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

// Both peers are real WebSocket clients of the production relay. The test
// owns the upgraded upstream socket and can independently stall either peer.
type rtPeerFixture struct {
	*mediaGateway
	peers chan *websocket.Conn
	mu    sync.Mutex
	logs  bytes.Buffer
}

func (g *rtPeerFixture) Write(b []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.logs.Write(b)
}

func rtPeers(t *testing.T) *rtPeerFixture {
	t.Helper()
	g := &rtPeerFixture{peers: make(chan *websocket.Conn, 1)}
	g.mediaGateway = newMediaGateway(t, "openai", "fixture-model", "{}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("model") != "fixture-model" {
			t.Error("lost upstream model mapping")
		}
		up := websocket.Upgrader{}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		g.peers <- c
	})
	g.Log = slog.New(slog.NewJSONHandler(g, nil))
	g.failCounts[1] = 1
	t.Cleanup(func() { g.drained(t) })
	return g
}

func (g *rtPeerFixture) dial() (*websocket.Conn, *http.Response, error) {
	url := "ws" + strings.TrimPrefix(g.URL, "http") + "/v1/realtime?model=alias"
	return websocket.DefaultDialer.Dial(url, http.Header{"Authorization": {"Bearer " + mediaTestKey}})
}

func (g *rtPeerFixture) pair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	cli, resp, err := g.dial()
	if err != nil {
		if resp != nil {
			resp.Body.Close()
			t.Fatalf("client handshake %d: %v", resp.StatusCode, err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	select {
	case up := <-g.peers:
		t.Cleanup(func() { up.Close() })
		return cli, up
	case <-time.After(time.Second):
		t.Fatal("missing upstream handshake")
		return nil, nil
	}
}

func (g *rtPeerFixture) drained(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for g.wsSessions.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := g.wsSessions.Load(); n != 0 {
		t.Fatalf("%d WS sessions did not drain in one second", n)
	}
	g.channelInflight.Range(func(k, v any) bool {
		if n := v.(*atomic.Int64).Load(); n != 0 {
			t.Errorf("remaining dispatch leases on %v: %d", k, n)
		}
		return true
	})
}

func (g *rtPeerFixture) records(t *testing.T) (turns []map[string]any, session map[string]any) {
	t.Helper()
	g.drained(t)
	g.mu.Lock()
	defer g.mu.Unlock()
	if bytes.Contains(g.logs.Bytes(), []byte("private-")) {
		t.Fatal("raw event content in logs")
	}
	for line := range bytes.Lines(g.logs.Bytes()) {
		var data map[string]any
		if err := json.Unmarshal(line, &data); err != nil {
			t.Fatal(err)
		}
		switch data["msg"] {
		case "realtime turn":
			turns = append(turns, data)
		case "realtime session closed":
			session = data
		}
	}
	return
}

func rtSend(t *testing.T, from, to *websocket.Conn, msg string) {
	t.Helper()
	if err := from.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
		t.Fatal(err)
	}
	_ = to.SetReadDeadline(time.Now().Add(2 * time.Second))
	mt, b, err := to.ReadMessage()
	if err != nil || mt != websocket.TextMessage || string(b) != msg {
		t.Fatalf("event out of order: received %d %s, want %s (%v)", mt, b, msg, err)
	}
	_ = to.SetReadDeadline(time.Time{})
}

func rtNormal(c *websocket.Conn) {
	_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
}

func rtDone(id, status string) string {
	return fmt.Sprintf(`{"type":"response.done","response":{"id":%q,"status":%q,"usage":{"input_token_details":{"text_tokens":125000}}}}`, id, status)
}

func TestM13Realtime(t *testing.T) {
	wait := RealtimeWriteWait
	RealtimeWriteWait = 200 * time.Millisecond
	t.Cleanup(func() { RealtimeWriteWait = wait })
	const create = `{"type":"response.create"}`
	t.Run("interleaved_turns_items_duplicate_terminal", func(t *testing.T) {
		g := rtPeers(t)
		cli, up := g.pair(t)
		rtSend(t, cli, up, create)
		rtSend(t, up, cli, `{"type":"response.created","response":{"id":"private-a"}}`)
		rtSend(t, up, cli, `{"type":"response.output_item.added","response_id":"private-a","item":{"id":"private-i"}}`)
		rtSend(t, up, cli, `{"type":"response.created","response":{"id":"private-b"}}`)
		rtSend(t, up, cli, `{"type":"response.audio.delta","item_id":"private-i","delta":"private-audio"}`)
		rtSend(t, up, cli, `{"type":"response.text.delta","response_id":"private-b","delta":"private-text"}`)
		rtSend(t, up, cli, `{"type":"response.function_call_arguments.delta","response_id":"private-b","delta":"private-tool"}`)
		rtSend(t, up, cli, rtDone("private-b", "completed"))
		rtSend(t, up, cli, rtDone("private-b", "completed"))
		rtSend(t, up, cli, rtDone("private-a", "completed"))
		rtNormal(cli)
		turns, s := g.records(t)
		g.checkCost(t, "0.25")
		if len(turns) != 2 || turns[0]["turn"] != 2.0 || turns[1]["turn"] != 1.0 || turns[0]["text_events"] != 1.0 || turns[0]["tool_events"] != 1.0 || turns[1]["audio_events"] != 1.0 || turns[1]["items"] != 1.0 || turns[0]["last_event"].(float64) >= turns[1]["last_event"].(float64) || s["status"] != "completed" || s["duplicates"] != 1.0 {
			t.Fatalf("turns=%v session=%v", turns, s)
		}
	})
	t.Run("terminal_output_item_identifies_turn", func(t *testing.T) {
		g := rtPeers(t)
		cli, up := g.pair(t)
		rtSend(t, up, cli, `{"type":"response.created","response":{"id":"private-a"}}`)
		rtSend(t, up, cli, `{"type":"response.output_item.added","response_id":"private-a","item":{"id":"private-item"}}`)
		rtSend(t, up, cli, `{"type":"response.created","response":{"id":"private-b"}}`)
		done := strings.Replace(rtDone("", "completed"), `"usage"`, `"output":[{"id":"private-item"}],"usage"`, 1)
		rtSend(t, up, cli, done)
		rtSend(t, up, cli, rtDone("private-b", "completed"))
		rtSend(t, up, cli, done)
		rtNormal(cli)
		turns, s := g.records(t)
		g.checkCost(t, "0.25")
		if len(turns) != 2 || turns[0]["turn"] != 1.0 || s["duplicates"] != 1.0 || s["status"] != "completed" {
			t.Fatalf("turns=%v session=%v", turns, s)
		}
	})
	t.Run("embedded_error_overrides_usage", func(t *testing.T) {
		g := rtPeers(t)
		cli, up := g.pair(t)
		rtSend(t, cli, up, create)
		done := strings.Replace(rtDone("private-a", "completed"), `"usage"`, `"status_details":{"error":{"message":"private-detail"}},"usage"`, 1)
		rtSend(t, up, cli, done)
		rtNormal(cli)
		turns, s := g.records(t)
		g.checkCost(t, "0")
		if len(turns) != 1 || turns[0]["status"] != "failed" || s["status"] != "failed" {
			t.Fatalf("turns=%v session=%v", turns, s)
		}
	})
	t.Run("ambiguous_missing_id_never_guesses", func(t *testing.T) {
		g := rtPeers(t)
		cli, up := g.pair(t)
		rtSend(t, up, cli, `{"type":"response.created","response":{"id":"private-1"}}`)
		rtSend(t, up, cli, `{"type":"response.created","response":{"id":"private-2"}}`)
		rtSend(t, up, cli, rtDone("", "completed"))
		rtSend(t, up, cli, rtDone("private-1", "completed"))
		rtSend(t, up, cli, rtDone("private-2", "completed"))
		rtNormal(cli)
		turns, s := g.records(t)
		g.checkCost(t, "0.25")
		if len(turns) != 2 || s["status"] != "unknown" || s["unknown"] != 1.0 {
			t.Fatalf("turns=%v session=%v", turns, s)
		}
	})
	t.Run("legacy_idless_turn_with_duplicate_event_id", func(t *testing.T) {
		g := rtPeers(t)
		cli, up := g.pair(t)
		done := strings.Replace(rtDone("", "completed"), `"type"`, `"event_id":"private-event","type"`, 1)
		rtSend(t, cli, up, create)
		rtSend(t, up, cli, done)
		rtSend(t, cli, up, create)
		rtSend(t, up, cli, done)
		rtSend(t, up, cli, rtDone("", "completed"))
		rtNormal(cli)
		turns, s := g.records(t)
		g.checkCost(t, "0.25")
		if len(turns) != 2 || s["duplicates"] != 1.0 {
			t.Fatalf("turns=%v session=%v", turns, s)
		}
	})
	for _, tc := range []struct{ name, event, status string }{
		{"failed_done", rtDone("private-a", "failed"), "failed"},
		{"incomplete_done", rtDone("private-a", "incomplete"), "incomplete"},
		{"error_event", `{"type":"error","error":{"message":"private-detail"}}`, "failed"},
		{"invalid_usage", strings.Replace(rtDone("private-a", "completed"), "125000", "-1", 1), "unknown"},
		{"missing_usage", `{"type":"response.done","response":{"id":"private-a","status":"completed"}}`, "unknown"},
		{"cancelled_by_user", rtDone("private-a", "cancelled"), "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := rtPeers(t)
			cli, up := g.pair(t)
			rtSend(t, cli, up, create)
			rtSend(t, up, cli, `{"type":"response.created","response":{"id":"private-a"}}`)
			if tc.status == "cancelled" {
				rtSend(t, up, cli, `{"type":"input_audio_buffer.speech_started","item_id":"private-user-audio"}`)
				rtSend(t, cli, up, `{"type":"response.cancel","response_id":"private-a"}`)
			}
			rtSend(t, up, cli, tc.event)
			rtNormal(cli)
			turns, s := g.records(t)
			g.checkCost(t, "0")
			if len(turns) != 1 || turns[0]["status"] != tc.status || s["status"] != tc.status || s["cause"] != "client_closed" || g.failCounts[1] < 1 {
				t.Fatalf("turns=%v session=%v failures=%d", turns, s, g.failCounts[1])
			}
			if tc.status == "cancelled" && (turns[0]["cancel_events"] != 1.0 || turns[0]["interrupts"] != 1.0 || g.failCounts[1] != 1) {
				t.Fatalf("cancel misclassified: %v", turns)
			}
		})
	}
	t.Run("abnormal_drop_after_success", func(t *testing.T) {
		g := rtPeers(t)
		cli, up := g.pair(t)
		rtSend(t, cli, up, create)
		rtSend(t, up, cli, rtDone("private-ok", "completed"))
		rtSend(t, cli, up, create)
		up.Close()
		turns, s := g.records(t)
		g.checkCost(t, "0.125")
		if len(turns) != 2 || turns[1]["status"] != "unknown" || s["cause"] != "upstream_read_error" || s["status"] != "failed" || g.failCounts[1] < 1 {
			t.Fatalf("turns=%v session=%v", turns, s)
		}
	})
	t.Run("idle_client_close_is_neutral", func(t *testing.T) {
		g := rtPeers(t)
		cli, _ := g.pair(t)
		rtNormal(cli)
		turns, s := g.records(t)
		if len(turns) != 0 || s["status"] != "closed" || g.failCounts[1] != 1 {
			t.Fatalf("turns=%v session=%v failures=%d", turns, s, g.failCounts[1])
		}
	})
	t.Run("handshake_capacity", func(t *testing.T) {
		g := rtPeers(t)
		g.ConfigureConcurrency(1)
		cli, _ := g.pair(t)
		if g.channelInflightCount(1) != 1 {
			t.Fatal("missing handshake lease")
		}
		c, resp, err := g.dial()
		if c != nil {
			c.Close()
			(<-g.peers).Close()
		}
		if resp != nil {
			resp.Body.Close()
		}
		if err == nil || resp == nil || (resp.StatusCode != 429 && resp.StatusCode != 503) {
			t.Fatalf("second handshake did not respect limit: %v %v", err, resp)
		}
		rtNormal(cli)
		g.drained(t)
	})
	for _, side := range []string{"client", "upstream"} {
		t.Run(side+"_message_limit", func(t *testing.T) {
			g := rtPeers(t)
			cli, up := g.pair(t)
			if side == "upstream" {
				cli = up
			}
			_ = cli.SetWriteDeadline(time.Now().Add(time.Second))
			_ = cli.WriteMessage(websocket.BinaryMessage, make([]byte, (2<<20)+1))
			_, s := g.records(t)
			if s["cause"] != side+"_message_too_large" {
				t.Fatalf("session=%v", s)
			}
		})
	}
	t.Run("heartbeat_expiry", func(t *testing.T) {
		idle, ping := RealtimeIdleTimeout, RealtimePingPeriod
		RealtimeIdleTimeout, RealtimePingPeriod = 200*time.Millisecond, 30*time.Millisecond
		t.Cleanup(func() { RealtimeIdleTimeout, RealtimePingPeriod = idle, ping })
		g := rtPeers(t)
		cli, _ := g.pair(t)
		_ = cli.SetReadDeadline(time.Now().Add(time.Second))
		if _, _, err := cli.ReadMessage(); err == nil {
			t.Fatal("expected close on missing upstream pongs")
		}
		_, s := g.records(t)
		if s["cause"] != "upstream_idle_timeout" || s["status"] != "failed" {
			t.Fatalf("session=%v", s)
		}
	})
	t.Run("blocked_writer", func(t *testing.T) {
		g := rtPeers(t)
		cli, up := g.pair(t)
		rtSend(t, cli, up, create)
		start := time.Now()
		_ = up.SetWriteDeadline(start.Add(time.Second))
		b := make([]byte, 512<<10)
		for up.WriteMessage(websocket.BinaryMessage, b) == nil {
		}
		_, s := g.records(t)
		if time.Since(start) > time.Second || s["cause"] != "client_write_failed" {
			t.Fatalf("slow-reader teardown %v %v", time.Since(start), s)
		}
	})
	t.Run("100_open_turns_drained", func(t *testing.T) {
		g := rtPeers(t)
		g.invRedis = testredis.Start(t)
		g.UseRedisRateLimiter(g.invRedis)
		clients := make([]*websocket.Conn, 100)
		upstreams := make([]*websocket.Conn, len(clients))
		for i := range clients {
			clients[i], upstreams[i] = g.pair(t)
			rtSend(t, clients[i], upstreams[i], create)
		}
		if n := g.channelInflightCount(1); n != 100 {
			t.Errorf("active sessions %d", n)
		}
		start := time.Now()
		for _, client := range clients {
			rtNormal(client)
			client.Close()
		}
		g.drained(t)
		for _, up := range upstreams {
			_ = up.SetReadDeadline(start.Add(time.Second))
			if _, _, err := up.ReadMessage(); err == nil {
				t.Fatal("upstream left open")
			}
			up.Close()
		}
		stacks := make([]byte, 1<<20)
		if bytes.Contains(stacks[:runtime.Stack(stacks, true)], []byte("(*Relay).pumpRealtime")) {
			t.Fatal("realtime pump leaked")
		}
		turns, _ := g.records(t)
		t.Logf("sessions=100 turns=%d released=%v slots=%d", len(turns), time.Since(start), g.channelInflightCount(1))
		if len(turns) != 100 || time.Since(start) > time.Second {
			t.Fatal("incomplete resource release")
		}
		g.checkCost(t, "0")
	})
}
