package server

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type wsFixture struct {
	addr, key, upstream       string
	org                       float64
	srv                       *gin999
	hits, active              atomic.Int32
	done, releaseA, floodDone chan struct{}
}

func setupResponsesWS(t *testing.T, multi bool) *wsFixture {
	t.Helper()
	srv, _ := setupRelayServer(t)
	f := &wsFixture{srv: srv, done: make(chan struct{}, 8), releaseA: make(chan struct{}, 1), floodDone: make(chan struct{})}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-upstream-secret" || r.URL.Path != "/responses" {
			t.Error("wrong upstream handshake")
		}
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		f.active.Add(1)
		defer func() { conn.Close(); f.active.Add(-1); f.done <- struct{}{} }()
		send := func(stream, id string) {
			usage := map[string]any{"input_tokens": 7, "output_tokens": 1}
			output := []any{map[string]any{"type": "message", "id": "msg_" + id, "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": id}}}}
			if id == "seed" {
				usage["input_tokens"] = 0
				usage["output_tokens"] = 0
				output = []any{}
			}
			ev := map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp_" + id, "model": "private", "object": "response", "status": "completed", "output": output, "usage": usage}}
			if stream != "" {
				ev["stream_id"] = stream
			}
			_ = conn.WriteJSON(ev)
		}
		pending := false
		for {
			var msg map[string]any
			if err := conn.ReadJSON(&msg); err != nil {
				return
			}
			f.hits.Add(1)
			stream, _ := msg["stream_id"].(string)
			if msg["type"] != "response.create" || msg["stream"] != nil || msg["background"] != nil || msg["store"] != false {
				t.Errorf("bad WS create %v", msg)
			}
			if msg["generate"] == false {
				send(stream, "seed")
				continue
			}
			text, _ := msg["input"].(string)

			switch text {
			case "A1":
				if msg["previous_response_id"] != "resp_seed" {
					t.Error("lost A1 parent")
				}
				pending = true
			case "B1":
				if msg["previous_response_id"] != "resp_seed" {
					t.Error("lost cross-stream parent")
				}
				send(stream, text)
				if pending {
					select {
					case <-f.releaseA:
						send("A", "A1")
					case <-time.After(3 * time.Second):
						t.Error("A blocked B")
						return
					}
					pending = false
				}
			case "A2":
				if pending || msg["previous_response_id"] != nil {
					t.Error("A2 not FIFO or received implicit history")
				}
				send(stream, text)
			case "flood":
				payload := strings.Repeat("d", 128<<10)
				_ = conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
				for i := range 84 {
					if err := conn.WriteJSON(map[string]any{"type": "response.output_text.delta", "stream_id": stream, "item_id": "msg_flood", "output_index": 0, "content_index": 0, "sequence_number": i, "delta": payload}); err != nil {
						return
					}
				}
				send(stream, text)
				close(f.floodDone)
			case "cancel":
				_ = conn.WriteJSON(map[string]any{"type": "response.cancelled", "stream_id": stream, "response": map[string]any{"object": "response", "id": "resp_cancelled", "status": "cancelled"}})
			case "block": // wait for client disconnect
			default:
				send(stream, text)
			}
		}
	}))
	t.Cleanup(up.Close)
	setupResponsesChannel(t, srv, up.URL)
	p := responsesProfile("responses.ws", "prewarm", "previous_response_id")
	if multi {
		p["features"].(map[string]any)["multiplex"] = map[string]any{"level": "native"}
		p["max_streams"] = 2
	}
	testProfile(t, srv, up.URL, p)
	f.upstream = up.URL
	f.key, f.org = seedUserWithCredit(t, srv, "socket@example.com", "100")
	proxy := httptest.NewServer(srv.engine)
	t.Cleanup(proxy.Close)
	f.addr = "ws" + strings.TrimPrefix(proxy.URL, "http") + "/v1/responses"
	return f
}

func (f *wsFixture) dial(t *testing.T) *websocket.Conn {
	t.Helper()
	c, resp, err := websocket.DefaultDialer.Dial(f.addr, http.Header{"Authorization": {"Bearer " + f.key}})
	if err != nil || resp == nil {
		t.Fatalf("upgrade: %v", err)
	}
	if resp.StatusCode != 101 {
		t.Fatalf("upgrade: %v %v", err, resp.StatusCode)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func wsCreate(t *testing.T, c *websocket.Conn, stream, input, parent string) {
	t.Helper()
	event := map[string]any{"type": "response.create", "model": "test-model", "input": input, "store": false}
	if stream != "" {
		event["stream_id"] = stream
	}
	if parent != "" {
		event["previous_response_id"] = parent
	}
	if input == "seed" {
		event["generate"] = false
		event["input"] = []any{}
	}
	if err := c.WriteJSON(event); err != nil {
		t.Fatal(err)
	}
}

func wsRead(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var ev map[string]any
	if err := c.ReadJSON(&ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestP06WSOrdering(t *testing.T) {
	f := setupResponsesWS(t, true)
	c := f.dial(t)
	wsCreate(t, c, "A", "seed", "")
	if ev := wsRead(t, c); ev["type"] != "response.completed" {
		t.Fatalf("seed: %v", ev)
	}
	wsCreate(t, c, "A", "A1", "resp_seed")
	wsCreate(t, c, "B", "B1", "resp_seed")
	wsCreate(t, c, "A", "A2", "")
	var got []string
	for range 3 {
		ev := wsRead(t, c)
		resp, _ := ev["response"].(map[string]any)
		if ev["type"] != "response.completed" || resp["model"] != "test-model" {
			t.Fatalf("payload %v", ev)
		}
		got = append(got, fmt.Sprint(ev["stream_id"], "/", resp["id"]))
		if len(got) == 1 {
			f.releaseA <- struct{}{}
		}
	}
	if !reflect.DeepEqual(got, []string{"B/resp_B1", "A/resp_A1", "A/resp_A2"}) || f.hits.Load() != 4 {
		t.Fatalf("order=%v hits=%d", got, f.hits.Load())
	}
}

func TestP06WSPrewarm(t *testing.T) {
	f := setupResponsesWS(t, false)
	c := f.dial(t)
	wsCreate(t, c, "A", "seed", "")
	if ev := wsRead(t, c); ev["type"] != "error" || f.hits.Load() != 0 {
		t.Fatalf("unsupported stream dispatched: %v", ev)
	}
	wsCreate(t, c, "", "seed", "")
	if ev := wsRead(t, c); ev["type"] != "response.completed" || ev["response"].(map[string]any)["id"] != "resp_seed" {
		t.Fatalf("prewarm %v", ev)
	}
	c.Close()
	next := f.dial(t)
	wsCreate(t, next, "", "child", "resp_seed")
	if ev := wsRead(t, next); ev["type"] != "error" || !strings.Contains(fmt.Sprint(ev), "previous_response_not_found") || f.hits.Load() != 1 {
		t.Fatalf("reused store=false id %v", ev)
	}
}

func TestP06WSClose(t *testing.T) {
	if path, err := exec.LookPath("caddy"); err == nil {
		t.Run("Caddy", func(t *testing.T) { testP06Caddy(t, path) })
	}
	f := setupResponsesWS(t, true)
	resp, err := http.Get("http" + strings.TrimPrefix(f.addr, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("unauthorized status=%d", resp.StatusCode)
	}
	c := f.dial(t)
	wsCreate(t, c, "", "block", "")
	end := time.Now().Add(3 * time.Second)
	for f.hits.Load() == 0 && time.Now().Before(end) {
		time.Sleep(5 * time.Millisecond)
	}
	c.Close()
	select {
	case <-f.done:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream remained open")
	}
	if f.active.Load() != 0 {
		t.Error("upstream connection leaked")
	}
	for time.Now().Before(end.Add(3 * time.Second)) {
		var held float64
		if err := f.srv.srv.db.Table("ledger_accounts").Select("coalesce(sum(held_amount),0)").Scan(&held).Error; err != nil {
			t.Fatal(err)
		}
		if held == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("disconnect leaked hold")
}

func TestP06WSLimitsAndReauthorization(t *testing.T) {
	f := setupResponsesWS(t, true)
	c := f.dial(t)
	for _, key := range []string{"stream", "background"} {
		if err := c.WriteJSON(map[string]any{"type": "response.create", "model": "test-model", "input": "hi", key: false}); err != nil {
			t.Fatal(err)
		}
		ev := wsRead(t, c)
		if ev["type"] != "error" || ev["status"] != float64(400) || !strings.Contains(fmt.Sprint(ev), key) {
			t.Fatalf("invalid %s: %v", key, ev)
		}
	}
	if f.hits.Load() != 0 {
		t.Fatal("invalid frames dispatched")
	}
	wsCreate(t, c, "A", "block", "")
	wsCreate(t, c, "B", "block", "")
	until := time.Now().Add(3 * time.Second)
	for f.hits.Load() < 2 && time.Now().Before(until) {
		time.Sleep(time.Millisecond * 5)
	}
	if f.hits.Load() != 2 {
		t.Fatalf("missing upstream frames=%d", f.hits.Load())
	}
	wsCreate(t, c, "C", "overflow", "")
	if ev := wsRead(t, c); ev["status"] != float64(429) || ev["stream_id"] != "C" {
		t.Fatalf("unbounded multiplex %v", ev)
	}
	for range 8 {
		wsCreate(t, c, "A", "queued", "")
	}
	if ev := wsRead(t, c); ev["status"] != float64(429) || ev["stream_id"] != "A" {
		t.Fatalf("unbounded queue %v", ev)
	}
	wsCreate(t, c, "", "default", "")
	if ev := wsRead(t, c); ev["type"] != "response.completed" || ev["stream_id"] != nil {
		t.Fatalf("blocked other streams %v", ev)
	}
	if err := f.srv.srv.db.Exec("UPDATE api_keys SET status=2").Error; err != nil {
		t.Fatal(err)
	}
	wsCreate(t, c, "", "unauthorized", "")
	if ev := wsRead(t, c); ev["status"] != float64(401) || f.hits.Load() != 3 {
		t.Fatalf("revoked key reached upstream %v %d", ev, f.hits.Load())
	}
}

// Keep this a real 101 upgrade across a loopback-only reverse proxy. Caddy
// reads no system/user configuration and has no admin listener or TLS issuer.
func testP06Caddy(t *testing.T, caddy string) {
	f := setupResponsesWS(t, true)
	work := t.TempDir()
	addr, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxyAddress := addr.Addr().String()
	if err := addr.Close(); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("{\n admin off\n auto_https off\n}\nhttp://%s {\n bind 127.0.0.1\n reverse_proxy %s\n}\n", proxyAddress, strings.TrimSuffix(strings.TrimPrefix(f.addr, "ws://"), "/v1/responses"))
	if err := os.WriteFile(filepath.Join(work, "Caddyfile"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(caddy, "run", "--config", "Caddyfile", "--adapter", "caddyfile")
	cmd.Dir = work
	cmd.Env = []string{"HOME=" + work, "XDG_CONFIG_HOME=" + work, "XDG_DATA_HOME=" + work}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	until := time.Now().Add(4 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp4", proxyAddress, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(until) {
			t.Fatalf("Caddy loopback failed: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.addr = "ws://" + proxyAddress + "/v1/responses"
	c := f.dial(t)
	wsCreate(t, c, "A", "seed", "")
	if ev := wsRead(t, c); ev["type"] != "response.completed" || ev["request_id"] == "" {
		t.Fatalf("Caddy handshake: %v", ev)
	}
	wsCreate(t, c, "B", "next", "resp_seed")
	if ev := wsRead(t, c); ev["stream_id"] != "B" || ev["type"] != "response.completed" {
		t.Fatalf("Caddy frames: %v", ev)
	}
	_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = c.Close()
	select {
	case <-f.done:
	case <-time.After(5 * time.Second):
		t.Fatal("Caddy upstream socket leaked")
	}
}

func TestP06WSClientStreamHint(t *testing.T) {
	f := setupResponsesWS(t, false)
	conn := f.dial(t)
	// Codex CLI 0.180.0 sends the inert HTTP serialization flag on WS v2.
	// The upstream fixture rejects either HTTP flag on the actual wire.
	if err := conn.WriteJSON(map[string]any{"type": "response.create", "model": "test-model", "stream": true, "input": "hint"}); err != nil {
		t.Fatal(err)
	}
	if ev := wsRead(t, conn); ev["type"] != "response.completed" || f.hits.Load() != 1 {
		t.Fatalf("compatibility frame: %v", ev)
	}
}

func TestP06WSSlowReader(t *testing.T) {
	f := setupResponsesWS(t, true)
	c := f.dial(t)
	tcp := c.UnderlyingConn().(*net.TCPConn)
	if err := tcp.SetReadBuffer(128 << 10); err != nil {
		t.Fatal(err)
	}
	wsCreate(t, c, "A", "flood", "")
	wsCreate(t, c, "B", "other", "")
	// Don't drain the client until the fake upstream has filled A's lane.
	select {
	case <-f.floodDone:
	case <-time.After(4500 * time.Millisecond):
		t.Fatal("upstream stalled behind slow downstream")
	}
	doneA, doneB := false, false
	for !doneA || !doneB {
		ev := wsRead(t, c)
		switch ev["stream_id"] {
		case "A":
			switch ev["type"] {
			case "response.output_text.delta":
			case "response.failed", "error":
				doneA = true
			default:
				t.Fatalf("overloaded stream ended with %v", ev["type"])
			}
		case "B":
			if ev["type"] != "response.completed" {
				t.Fatalf("sibling stream failed: %v", ev["type"])
			}
			doneB = true
		default:
			t.Fatalf("missing stream association: %v", ev["type"])
		}
	}
	wsCreate(t, c, "A", "no-parent", "resp_flood")
	if ev := wsRead(t, c); ev["status"] != float64(404) || !strings.Contains(fmt.Sprint(ev), "previous_response_not_found") {
		t.Fatalf("overflow authorized a parent: %v", ev)
	}
	wsCreate(t, c, "A", "next", "resp_other")
	if ev := wsRead(t, c); ev["type"] != "response.completed" || ev["stream_id"] != "A" || f.hits.Load() != 3 {
		t.Fatalf("stream did not recover after drain: %v, upstream=%d", ev, f.hits.Load())
	}
}

func TestP06WSPendingHandshake(t *testing.T) {
	f := setupResponsesWS(t, true)
	c := f.dial(t)
	for _, stream := range []string{"A", "B", "C", "D"} {
		wsCreate(t, c, stream, "block", "")
	}
	denied := map[any]bool{}
	for range 2 {
		ev := wsRead(t, c)
		if ev["status"] != float64(429) {
			t.Fatalf("stream limit=%v", ev)
		}
		denied[ev["stream_id"]] = true
	}
	// Locally rejecting C/D is independent of when the upstream accepts
	// and decodes A/B. Wait for both reads, still require exactly two.
	until := time.Now().Add(3 * time.Second)
	for f.hits.Load() < 2 && time.Now().Before(until) {
		time.Sleep(5 * time.Millisecond)
	}
	if !denied["C"] || !denied["D"] || f.hits.Load() != 2 {
		t.Fatalf("pre-handshake traffic bypassed multiplex limit: %v, hits=%d", denied, f.hits.Load())
	}
}

func TestP06WSBYOKDialGuard(t *testing.T) {
	f := setupResponsesWS(t, true)
	if err := f.srv.srv.db.Exec("UPDATE channels SET owner_org_id=? WHERE base_url=?", uint64(f.org), f.upstream).Error; err != nil {
		t.Fatal(err)
	}
	testProfile(t, f.srv, f.upstream, responsesProfile("responses.ws", "prewarm"))
	c := f.dial(t)
	wsCreate(t, c, "", "seed", "")
	ev := wsRead(t, c)
	if ev["type"] != "error" || ev["status"] != float64(502) || f.hits.Load() != 0 {
		t.Fatalf("tenant dial must enforce the same private-address policy as HTTP, status=%v upstream=%d", ev["status"], f.hits.Load())
	}
}

func TestP06WSConnectionSlots(t *testing.T) {
	f := setupResponsesWS(t, true)
	var connections []*websocket.Conn
	for range 8 {
		connections = append(connections, f.dial(t))
	}
	try := func() int {
		c, res, err := websocket.DefaultDialer.Dial(f.addr, http.Header{"Authorization": {"Bearer " + f.key}})
		if c != nil {
			c.Close()
		}
		if res == nil {
			t.Fatalf("connection slot: %v", err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if status := try(); status != 429 {
		t.Fatalf("ninth connection=%d", status)
	}
	connections[2].Close()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		if try() == 101 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("closed socket retained a connection slot")
}

func TestP06WSProfileNarrowing(t *testing.T) {
	f := setupResponsesWS(t, true)
	refresh := func(limit int) {
		profile := responsesProfile("responses.ws", "multiplex")
		profile["max_streams"] = limit
		testProfile(t, f.srv, f.upstream, profile)
	}
	refresh(4)
	c := f.dial(t)
	wsCreate(t, c, "A", "block", "")
	wsCreate(t, c, "B", "block", "")
	until := time.Now().Add(3 * time.Second)
	for f.hits.Load() < 2 && time.Now().Before(until) {
		time.Sleep(5 * time.Millisecond)
	}
	refresh(2)
	wsCreate(t, c, "C", "excess", "")
	if ev := wsRead(t, c); ev["status"] != float64(429) || f.hits.Load() != 2 {
		t.Fatalf("a narrowed profile allowed new streams: %v, upstream=%d", ev, f.hits.Load())
	}
}
