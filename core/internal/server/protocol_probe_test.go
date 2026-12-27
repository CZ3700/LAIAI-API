package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestP01SyntheticProbe(t *testing.T) {
	s, db := setupRelayServer(t)
	var total, first, second, redirected atomic.Int32
	var behavior atomic.Value
	behavior.Store("ok")
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer redirect.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		if r.Method != "POST" || r.URL.Path != "/responses" {
			t.Errorf("unexpected endpoint %s %s", r.Method, r.URL.Path)
		}
		secondKey := false
		switch r.Header.Get("Authorization") {
		case "Bearer sk-upstream-secret":
			first.Add(1)
		case "Bearer probe-second":
			second.Add(1)
			secondKey = true
		default:
			t.Error("unexpected probe identity")
		}
		if behavior.Load() == "redirect" {
			http.Redirect(w, r, redirect.URL, http.StatusTemporaryRedirect)
			return
		}
		var m wireMap
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Error(err)
			return
		}
		input, _ := m["input"].(string)
		if !strings.HasPrefix(input, "probe_") || m["model"] != "test-model" || m["store"] != false || m["previous_response_id"] != nil || r.Header.Get("X-Admin-Token") != "" {
			t.Errorf("expected only isolated synthetic probe: %v", m)
		}
		if behavior.Load() == "wrong-account" && secondKey {
			input = "private-content"
		}
		items := []any{wireMap{"type": "message", "id": "msg_probe", "role": "assistant", "content": []any{wireMap{"type": "output_text", "text": input}}}}
		if tools, _ := m["tools"].([]any); len(tools) > 0 && behavior.Load() != "ignored-tool" {
			kind := tools[0].(wireMap)["type"]
			switch kind {
			case "function":
				items = []any{wireMap{"type": "function_call", "id": "fc_1", "name": "protocol_check", "call_id": "c_1", "arguments": fmt.Sprintf(`{"challenge":%q}`, input)}}
			case "web_search_preview":
				items = append([]any{wireMap{"type": "web_search_call", "status": "completed", "id": "search_1"}}, items...)
			default:
				t.Errorf("unknown synthetic tool %v", kind)
			}
		}
		result := wireMap{"id": "resp_probe", "object": "response", "model": "test-model", "status": "completed", "output": items, "usage": wireMap{"input_tokens": 6, "output_tokens": 2}}
		if m["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_probe\",\"output_index\":0,\"content_index\":0,\"delta\":%q}\n\n", input)
			if behavior.Load() == "truncated" {
				return
			}
			done, _ := json.Marshal(wireMap{"type": "response.completed", "response": result})
			fmt.Fprintf(w, "data: %s\n\n", done)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer up.Close()
	setupResponsesChannel(t, s, up.URL)
	var ch relay.Channel
	if err := db.Where("base_url=?", up.URL).First(&ch).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE channels SET config_json='{"unrelated":{"limit":9007199254740993}}' WHERE id=?`, ch.ID).Error; err != nil {
		t.Fatal(err)
	}
	encrypted, err := testKeyring(t).Encrypt("probe-second")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&relay.ChannelCredential{ChannelID: ch.ID, CredentialEnc: encrypted, Fingerprint: relay.CredentialFingerprint("probe-second"), Status: relay.CredentialActive, ModeWeight: 1}).Error; err != nil {
		t.Fatal(err)
	}
	key, _ := seedUserWithCredit(t, s, "probe-catalog@example.com", "20")
	p := responsesProfile("responses", "stream", "tools", "tools.web_search_preview")
	payload := wireMap{"model": "test-model", "profile": p}
	url := fmt.Sprintf("/api/admin/channels/%d/protocols/probe", ch.ID)
	w, _ := s.do(t, "POST", url, key, payload)
	if w.Code != 401 && w.Code != 403 {
		t.Errorf("probe route missing or unguarded: %d", w.Code)
	}
	w, _ = s.doAdmin(t, "POST", url, payload)
	if w.Code != 403 || total.Load() != 0 {
		t.Fatalf("probe must be disabled by default: %d hits=%d", w.Code, total.Load())
	}
	s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	config := func() string {
		var raw string
		if err := db.Table("channels").Select("config_json").Where("id=?", ch.ID).Scan(&raw).Error; err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before := config()
	for _, fault := range []string{"redirect", "wrong-account", "ignored-tool", "truncated"} {
		behavior.Store(fault)
		count := total.Load()
		w, _ := s.doAdmin(t, "POST", url, payload)
		if w.Code < 400 || total.Load() == count || config() != before || redirected.Load() != 0 || strings.Contains(w.Body.String(), "private-content") || strings.Contains(w.Body.String(), "probe-second") {
			t.Errorf("unsafe failed %s proof status=%d dispatches=%d redirected=%d", fault, w.Code, total.Load()-count, redirected.Load())
		}
	}
	behavior.Store("ok")
	first.Store(0)
	second.Store(0)
	w, out := s.doAdmin(t, "POST", url, payload)
	if w.Code != 200 || out["verified"] != true || first.Load() != 4 || second.Load() != 4 || out["evidence_date"] == "" || !strings.Contains(config(), "9007199254740993") || !strings.Contains(config(), "protocols") {
		t.Fatalf("incomplete probe evidence status=%d result=%v attempts=%d/%d", w.Code, out, first.Load(), second.Load())
	}
	w, d := s.do(t, "GET", "/v1/capabilities?model=test-model&operation=responses&requires=tools.web_search_preview,stream", key, nil)
	if w.Code != 200 || d["support"] != "native" || d["verified"] != true {
		t.Fatalf("actual probe not registered: status=%d %v", w.Code, d)
	}
	for _, bad := range []wireMap{{"model": "unlisted", "profile": p}, {"model": "test-model", "input": "do not forward", "profile": p}, {"model": "test-model", "profile": responsesProfile("responses", "unsupported_future_option")}} {
		count := total.Load()
		w, _ := s.doAdmin(t, "POST", url, bad)
		if w.Code < 400 || total.Load() != count {
			t.Errorf("dispatched unapproved probe status=%d", w.Code)
		}
	}
	if err := db.Exec("UPDATE channels SET owner_org_id=112 WHERE id=?", ch.ID).Error; err != nil {
		t.Fatal(err)
	}
	count := total.Load()
	w, _ = s.doAdmin(t, "POST", url, payload)
	if w.Code < 400 || total.Load() != count {
		t.Errorf("probe used tenant channel status=%d", w.Code)
	}
}
