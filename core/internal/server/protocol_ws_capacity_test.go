package server

import (
	"context"
	"net/http"
	"sync/atomic"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/relay"

	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Count only Responses connection workers. The runtime, database and test
// runner also own goroutines and can change independently during the test.
func responseWorkers() int {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	for n == len(buf) {
		buf = make([]byte, len(buf)*2)
		n = runtime.Stack(buf, true)
	}
	count := 0
	for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
		if strings.Contains(stack, "/relay.(*responseSocket).") || strings.Contains(stack, "/relay.(*responseTurn).") || strings.Contains(stack, "/relay.(*socketEventReader).") || strings.Contains(stack, "/relay.(*Relay).HandleResponsesWS(") {
			count++
		}
	}
	return count
}
func waitResponseWorkers(t *testing.T, f *wsFixture, baseline int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f.active.Load() == 0 && responseWorkers() <= baseline {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("WS workers did not drain from %d: workers=%d upstream=%d", baseline, responseWorkers(), f.active.Load())
}

func TestP06CancelledStream(t *testing.T) {
	f := setupResponsesWS(t, true)
	baseline := responseWorkers()
	c := f.dial(t)
	defer c.Close()
	for _, stream := range []string{"", "A"} {
		before := f.hits.Load()
		wsCreate(t, c, stream, "cancel", "")
		ev := wsRead(t, c)
		if ev["type"] != "error" && ev["type"] != "response.cancelled" && ev["type"] != "response.failed" {
			t.Fatalf("cancel marked complete: %v", ev)
		}
		wsCreate(t, c, stream, "invalid", "resp_cancelled")
		if ev := wsRead(t, c); ev["status"] != float64(404) || f.hits.Load() != before+1 {
			t.Errorf("cancel enabled continuation or stranded lane: %v hits=%d", ev, f.hits.Load()-before)
		}
		wsCreate(t, c, stream, "after_"+stream, "")
		if ev := wsRead(t, c); ev["type"] != "response.completed" || f.hits.Load() != before+2 {
			t.Fatalf("lane not reusable: %v hits=%d", ev, f.hits.Load()-before)
		}
	}
	if responseWorkers() <= baseline {
		t.Fatal("expected active socket workers")
	}
	c.Close()
	waitResponseWorkers(t, f, baseline)
}

func TestP06WSSharedCallCapacity(t *testing.T) {
	f := setupResponsesWS(t, true)
	engine, s := NewWithServer(f.srv.srv.db, Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Keyring: testKeyring(t), MaxInflightRequests: 1})
	f.srv = &gin999{srv: s, engine: engine}
	server := httptest.NewServer(engine)
	defer server.Close()
	f.addr = "ws" + strings.TrimPrefix(server.URL, "http") + "/v1/responses"
	baseline := responseWorkers()
	c := f.dial(t)
	defer c.Close()
	check := func(status int) {
		t.Helper()
		w, _ := f.srv.do(t, "GET", "/v1/capabilities?model=test-model&operation=responses.ws", f.key, nil)
		if w.Code != status {
			t.Errorf("directory got %d, want %d", w.Code, status)
		}
	}
	check(200)
	wsCreate(t, c, "A", "block", "")
	deadline := time.Now().Add(3 * time.Second)
	for f.hits.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	check(429)
	wsCreate(t, c, "B", "extra", "")
	ev := wsRead(t, c)
	if ev["type"] != "error" || ev["status"] != float64(429) || ev["stream_id"] != "B" || ev["request_id"] == "" || f.hits.Load() != 1 {
		t.Errorf("B exceeded shared limit: %v hits=%d", ev, f.hits.Load())
	}
	c.Close()
	waitResponseWorkers(t, f, baseline)
	check(200)
	c2 := f.dial(t)
	wsCreate(t, c2, "A", "fresh", "")
	if ev := wsRead(t, c2); ev["type"] != "response.completed" || f.hits.Load() != 2 {
		t.Errorf("new call did not acquire returned slot: %v hits=%d", ev, f.hits.Load())
	}
	c2.Close()
	waitResponseWorkers(t, f, baseline)
}

func TestP06SocketAndTurnHooks(t *testing.T) {
	f := setupResponsesWS(t, true)
	baseline := responseWorkers()
	var sockets, handshakes, rounds atomic.Int32
	slot := func(active *atomic.Int32) relay.ResponseSlot {
		return func(ctx context.Context, orgID, keyID uint64, requestID string) (func(), int) {
			if orgID != uint64(f.org) || keyID == 0 || requestID == "" || ctx.Err() != nil {
				t.Error("admission lacks authorized identity")
			}
			if !active.CompareAndSwap(0, 1) {
				return nil, 429
			}
			return func() {
				if !active.CompareAndSwap(1, 0) {
					t.Error("concurrent release")
				}
			}, 0
		}
	}
	f.srv.srv.relay.SetResponseCapacity(relay.ResponseCapacity{
		Connection: slot(&sockets), Turn: slot(&rounds), ReleaseHandshake: func(*gin.Context) { handshakes.Add(1) },
	})
	c := f.dial(t)
	defer c.Close()
	other, resp, err := websocket.DefaultDialer.Dial(f.addr, http.Header{"Authorization": {"Bearer " + f.key}})
	if other != nil {
		other.Close()
	}
	if resp != nil {
		defer resp.Body.Close()
	}
	if err == nil || resp == nil || resp.StatusCode != 429 {
		t.Fatalf("excess socket gate: %v %v", resp, err)
	}
	wsCreate(t, c, "A", "block", "")
	deadline := time.Now().Add(3 * time.Second)
	for f.hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if sockets.Load() != 1 || handshakes.Load() != 1 || rounds.Load() != 1 {
		t.Fatalf("unexpected active sockets=%d handshake releases=%d rounds=%d", sockets.Load(), handshakes.Load(), rounds.Load())
	}
	wsCreate(t, c, "B", "extra", "")
	if ev := wsRead(t, c); ev["status"] != float64(429) || ev["stream_id"] != "B" || f.hits.Load() != 1 {
		t.Errorf("turn gate bypass %v", ev)
	}
	c.Close()
	waitResponseWorkers(t, f, baseline)
	if sockets.Load() != 0 || rounds.Load() != 0 {
		t.Fatalf("after close sockets=%d rounds=%d", sockets.Load(), rounds.Load())
	}
}
