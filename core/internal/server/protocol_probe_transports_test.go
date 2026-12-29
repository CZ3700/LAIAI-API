package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func probeResponse(id, challenge string) wireMap {
	parts := []any{wireMap{"type": "output_text", "text": challenge}}
	return wireMap{"object": "response", "id": id, "status": "completed", "output": []any{wireMap{"type": "message", "id": "msg_" + id, "content": parts}}, "usage": wireMap{"input_tokens": 5, "output_tokens": 1}}
}

func TestP01ProbeTransportsAndRollback(t *testing.T) {
	s, db := setupRelayServer(t)
	var hits, lookups, websocketTurns, compact atomic.Int32
	var stored atomic.Value
	var mutate atomic.Bool
	rotated, err := testKeyring(t).Encrypt("rotated-during-test")
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
			t.Error("wrong authentication")
		}
		if mutate.Load() {
			if err := db.Exec("UPDATE channel_credentials SET credential_enc=?", rotated).Error; err != nil {
				t.Error(err)
			}
		}
		if websocket.IsWebSocketUpgrade(r) {
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			var previous string
			for {
				var m wireMap
				if conn.ReadJSON(&m) != nil {
					return
				}
				i := websocketTurns.Add(1)
				if m["type"] != "response.create" || m["stream"] != nil || m["store"] != false {
					t.Errorf("bad WS frame %v", m)
				}
				challenge, _ := m["input"].(string)
				if m["previous_response_id"] != nil {
					challenge = previous
				}
				previous = challenge
				payload := probeResponse(fmt.Sprint("resp_", i), challenge)
				if m["generate"] == false {
					payload["output"] = []any{}
					payload["usage"] = wireMap{"input_tokens": 0, "output_tokens": 0}
				}
				if err := conn.WriteJSON(wireMap{"type": "response.completed", "response": payload, "stream_id": m["stream_id"]}); err != nil {
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			if r.URL.Path != "/responses/resp_stored" {
				t.Errorf("wrong lookup: %v", r.URL.Path)
			}
			lookups.Add(1)
			_ = json.NewEncoder(w).Encode(probeResponse("resp_stored", stored.Load().(string)))
			return
		}
		var m wireMap
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path == "/responses/compact" {
			if m["store"] != nil || m["stream"] != nil {
				t.Error("unexpected compact controls")
			}
			compact.Add(1)
			fmt.Fprint(w, `{"object":"response.compaction","id":"cmp_test","output":`+compactWindow+`,"usage":{"input_tokens":7,"output_tokens":2}}`)
			return
		}
		input, _ := m["input"].(string)
		id := "resp_stored"
		if m["store"] == true {
			stored.Store(input)
		}
		if m["previous_response_id"] != nil {
			if m["previous_response_id"] != id || input == stored.Load() {
				t.Error("history probe embedded the answer")
			}
			input = stored.Load().(string)
			id = "resp_child"
		}
		if m["background"] == true {
			_ = json.NewEncoder(w).Encode(wireMap{"id": id, "status": "queued", "object": "response"})
			return
		}
		_ = json.NewEncoder(w).Encode(probeResponse(id, input))
	}))
	defer up.Close()
	setupResponsesChannel(t, s, up.URL)
	key, org := seedUserWithCredit(t, s, "transport-probe@example.com", "10")
	policy, err := relay.ParseProtocolPolicy("", "loopback")
	if err != nil {
		t.Fatal(err)
	}
	s.srv.relay.SetProtocolPolicy(policy)
	probe := func(p wireMap, expected int) {
		t.Helper()
		w, out := s.doAdmin(t, "POST", "/api/admin/channels/1/protocols/probe", wireMap{"model": "test-model", "profile": p})
		if w.Code != expected {
			t.Fatalf("probe status %d expected %d operation=%s result=%v", w.Code, expected, p["operation"], out)
		}
	}
	ws := responsesProfile("responses.ws", "prewarm", "multiplex", "previous_response_id")
	ws["max_streams"] = 2
	probe(ws, 200)
	if websocketTurns.Load() != 6 {
		t.Fatalf("incomplete WS proof: turns=%d", websocketTurns.Load())
	}
	probe(responsesProfile("responses.compact", "compaction", "tools"), 200)
	if compact.Load() != 3 {
		t.Errorf("compact transport hits=%d", compact.Load())
	}
	storedProfile := responsesProfile("responses", "store", "previous_response_id", "background")
	storedProfile["store_orgs"] = []uint64{uint64(org)}
	storedProfile["retention_seconds"] = 300
	probe(storedProfile, 200)
	if lookups.Load() != 2 {
		t.Errorf("lookup evidence missing: %d", lookups.Load())
	}
	for _, op := range []string{"responses.ws", "responses.compact", "responses"} {
		w, out := s.do(t, "GET", "/v1/capabilities?model=test-model&operation="+op, key, nil)
		if w.Code != 200 || out["verified"] != true {
			t.Errorf("profile overwritten: %s %d %v", op, w.Code, out)
		}
	}
	off, err := relay.ParseProtocolPolicy("native,directory,compact,auto_compact,websocket,prewarm,multiplex,new_bindings", "off")
	if err != nil || !off.DisableNative || !off.DisableWebSocket || !off.DisableAutoCompact || !off.DisablePrewarm || !off.DisableMultiplex || !off.StopNewBindings {
		t.Fatal("incomplete rollback policy")
	}
	engine, _ := NewWithServer(db, Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Keyring: testKeyring(t), ProtocolPolicy: off})
	disabled := &gin999{engine: engine}
	before := hits.Load()
	w, _ := disabled.do(t, "GET", "/v1/capabilities?model=test-model&operation=responses", key, nil)
	if w.Code != 404 {
		t.Errorf("directory still exposed: %d", w.Code)
	}
	w, _ = disabled.do(t, "POST", "/v1/responses/compact", key, wireMap{"model": "test-model", "input": "go"})
	if w.Code != 400 || hits.Load() != before {
		t.Errorf("compact rollback ignored: %d", w.Code)
	}
	for _, bad := range [][2]string{{"bogus", "off"}, {"", "any"}} {
		if _, err := relay.ParseProtocolPolicy(bad[0], bad[1]); err == nil {
			t.Error("accepted unknown startup flag")
		}
	}
	mutate.Store(true)
	probe(responsesProfile("responses"), 409)
	var raw string
	if err := db.Table("channels").Select("config_json").Where("id=1").Scan(&raw).Error; err != nil || !strings.Contains(raw, "previous_response_id") {
		t.Fatalf("changed account committed partial results %v", err)
	}
}

func TestP01ChatAndConvertedProbes(t *testing.T) {
	s, _ := setupRelayServer(t)
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var body wireMap
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/chat/completions" || body["input"] != nil || body["store"] != nil {
			t.Errorf("wrong transport: %v %v", r.URL.Path, body)
		}
		messages := body["messages"].([]any)
		challenge := messages[len(messages)-1].(wireMap)["content"].(string)
		if body["stream"] == true {
			if body["stream_options"].(wireMap)["include_usage"] != true {
				t.Error("no usage requested")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"id\":\"chat_1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n", challenge)
		} else {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, strings.Replace(protocolChatOK, `"content":"ok"`, fmt.Sprintf(`"content":%q`, challenge), 1))
		}
	}))
	defer up.Close()
	setupChannelAndPrice(t, s, up.URL)
	s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	for _, op := range []string{"chat", "responses"} {
		p := responsesProfile(op, "stream")
		p["provider"] = "openai"
		if op == "responses" {
			for _, v := range p["features"].(wireMap) {
				v.(wireMap)["level"] = "converted"
			}
		}
		w, out := s.doAdmin(t, "POST", "/api/admin/channels/1/protocols/probe", wireMap{"model": "test-model", "profile": p})
		if w.Code != 200 || out["verified"] != true {
			t.Errorf("%s status=%d result=%v", op, w.Code, out)
		}
	}
	if hits.Load() != 4 {
		t.Errorf("probe transport hits=%d", hits.Load())
	}
}
