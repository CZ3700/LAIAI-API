package server

import (
	"bufio"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/relay"
)

//go:embed testdata/protocol/*.json
var protocolReplays embed.FS

type replaySample struct {
	Version, Path string
	Request       map[string]any
	Expect        struct {
		Path   string
		Fields []string
		Status int
	}
	Events []map[string]any
}

// Keep the actual clients and these short fixtures on one model/feature set.
func clientChannel(t *testing.T, srv *gin999, provider, model, base string) {
	t.Helper()
	w, channel := srv.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "fixture-" + provider, "provider": provider, "base_url": base, "api_key": "synthetic-upstream", "models": []string{model},
	})
	if w.Code != 201 {
		t.Fatalf("create %s channel: %d", provider, w.Code)
	}
	w, _ = srv.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{
		"model": model, "input_usd_per_1m": "2", "output_usd_per_1m": "6",
	})
	if w.Code != 200 {
		t.Fatalf("price for %s: %d", model, w.Code)
	}
	if provider == "anthropic" {
		srv.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
		defer srv.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{})
		for _, version := range []string{"2023-06-01", "2026-10-21"} {
			enrollClientModel(t, srv, uint64(channel["id"].(float64)), vendorProfile(provider, model, "messages.count_tokens", version))
		}
		return
	}
	if provider != "openai-responses" {
		return
	}
	// Use the same restricted admin operation as a real enrollment. Keep
	// only features exercised by the locked client shapes and tools.
	srv.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	defer srv.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{})
	id := uint64(channel["id"].(float64))
	for _, op := range []string{"responses.compact", "responses", "responses.ws"} {
		features := []string{"compaction"}
		if op != "responses.compact" {
			features = append(features, "tools", "tools.namespace", "parallel_tool_calls", "tool_output_parts", "reasoning", "include", "prompt_cache_key", "ext.client_metadata", "item.compaction_trigger")
		}
		switch op {
		case "responses":
			features = append(features, "stream", "json_schema")
		case "responses.ws":
			features = append(features, "prewarm", "previous_response_id")
		}
		p := responsesProfile(op, features...)
		p["model"] = model
		enrollClientModel(t, srv, id, p)
	}
}

func clientReplay(t *testing.T, name string) replaySample {
	t.Helper()
	data, err := protocolReplays.ReadFile("testdata/protocol/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture replaySample
	if json.Unmarshal(data, &fixture) != nil || fixture.Version == "" || len(fixture.Events) == 0 {
		t.Fatal("incomplete client fixture")
	}
	return fixture
}

func replayProtocol(t *testing.T, name, provider, model, base string) {
	t.Helper()
	fixture := clientReplay(t, name)
	var calls atomic.Int32
	registration := &enrollmentFixture{auth: "synthetic-upstream"}
	registration.downstream = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != fixture.Expect.Path {
			t.Errorf("upstream path=%s want=%s", r.URL.Path, fixture.Expect.Path)
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		for _, key := range fixture.Expect.Fields {
			if !reflect.DeepEqual(req[key], fixture.Request[key]) {
				t.Errorf("%s changed outgoing field %s", fixture.Version, key)
			}
		}
		if fixture.Request["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, event := range fixture.Events {
				payload, _ := json.Marshal(event)
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], payload)
				w.(http.Flusher).Flush()
			}
		} else {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(fixture.Events[0])
		}
	})
	up := httptest.NewServer(registration)
	defer up.Close()
	srv, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, srv, name+"@example.com", "50")
	clientChannel(t, srv, provider, model, up.URL+base)
	registration.business.Store(true)
	w, _ := srv.do(t, "POST", fixture.Path, "invalid-synthetic-key", fixture.Request)
	if w.Code != 401 || calls.Load() != 0 {
		t.Fatalf("unauthorized dispatch %d status=%d", calls.Load(), w.Code)
	}
	w, out := srv.do(t, "POST", fixture.Path, key, fixture.Request)
	if w.Code != fixture.Expect.Status || calls.Load() != 1 {
		t.Fatalf("%s status=%d calls=%d", fixture.Version, w.Code, calls.Load())
	}
	got := []map[string]any{out}
	if fixture.Request["stream"] == true {
		got = nil
		scanner := bufio.NewScanner(w.Body)
		for scanner.Scan() {
			if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				var event map[string]any
				if err := json.Unmarshal([]byte(data), &event); err != nil {
					t.Fatal(err)
				}
				got = append(got, event)
			}
		}
		if err := scanner.Err(); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(got, fixture.Events) {
		t.Errorf("%s client received changed events", fixture.Version)
	}
}

func TestP13CodexReplay(t *testing.T) {
	t.Run("HTTP", func(t *testing.T) { replayProtocol(t, "codex", "openai-responses", "gpt-4o-mini", "/v1") })
	t.Run("WS", replayCodexSocket)
}

func replayCodexSocket(t *testing.T) {
	fixture := clientReplay(t, "codex")
	fixture.Request["type"] = "response.create"
	var calls atomic.Int32
	registration := &enrollmentFixture{auth: "synthetic-upstream"}
	registration.downstream = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != fixture.Expect.Path || r.Header.Get("Authorization") != "Bearer synthetic-upstream" {
			t.Error("wrong upstream handshake")
		}
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		var req wireMap
		if err := conn.ReadJSON(&req); err != nil {
			t.Error(err)
			return
		}
		if req["stream"] != nil || req["type"] != "response.create" {
			t.Error("wrong create fields")
		}
		for _, field := range fixture.Expect.Fields {
			if !reflect.DeepEqual(fixture.Request[field], req[field]) {
				t.Errorf("WS changed %s", field)
			}
		}
		for _, event := range fixture.Events {
			if err := conn.WriteJSON(event); err != nil {
				t.Error(err)
				return
			}
		}
		// Hold the upstream socket until the client closes the connection.
		_, _, _ = conn.ReadMessage()
	})
	up := httptest.NewServer(registration)
	defer up.Close()
	srv, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, srv, "codex-ws-replay@example.com", "20")
	clientChannel(t, srv, "openai-responses", "gpt-4o-mini", up.URL+"/v1")
	registration.business.Store(true)
	gw := httptest.NewServer(srv.engine)
	defer gw.Close()
	endpoint := "ws" + strings.TrimPrefix(gw.URL, "http") + fixture.Path
	dial := func(key string) (*websocket.Conn, *http.Response, error) {
		return websocket.DefaultDialer.Dial(endpoint, http.Header{"Authorization": {"Bearer " + key}})
	}
	denied, res, err := dial("invalid-synthetic-key")
	if denied != nil {
		denied.Close()
	}
	if res != nil {
		res.Body.Close()
	}
	if err == nil || res == nil || res.StatusCode != 401 || calls.Load() != 0 {
		t.Fatal("invalid key was not rejected before dispatch")
	}
	c, r, err := dial(key)
	if err != nil || r == nil || r.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("WS upgrade %v", err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := c.WriteJSON(fixture.Request); err != nil {
		t.Fatal(err)
	}
	requestID := ""
	for i, want := range fixture.Events {
		var got wireMap
		if err := c.ReadJSON(&got); err != nil {
			t.Fatal(err)
		}
		id, _ := got["request_id"].(string)
		if id == "" || i > 0 && id != requestID {
			t.Fatalf("WS changed request identity at event %d", i)
		}
		requestID = id
		delete(got, "request_id")
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("WS changed event %d type=%v", i, got["type"])
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one upstream socket, got %d", calls.Load())
	}
}
func TestP13ClaudeCodeReplay(t *testing.T) {
	replayProtocol(t, "claude-code", "anthropic", "claude-sonnet-4-5-20250929", "/v1")
}
func TestP13SDKReplay(t *testing.T) {
	t.Run("OpenAIChat", func(t *testing.T) { replayProtocol(t, "sdk-chat", "openai", "gpt-4o", "/v1") })
	t.Run("OpenAI", func(t *testing.T) { replayProtocol(t, "sdk", "openai-responses", "gpt-4o-mini", "/v1") })
	t.Run("Anthropic", func(t *testing.T) { replayProtocol(t, "anthropic", "anthropic", "claude-sonnet-4-5-20250929", "/v1") })
	t.Run("Google", func(t *testing.T) { replayProtocol(t, "google", "gemini", "gemini-2.5-flash", "/v1beta") })
}
