package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/relay"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

var messagesAliases = []string{"/v1/messages", "/anthropic/v1/messages", "/api/compatible/v1/messages"}

func vendorRequest(t *testing.T, s *gin999, path, key string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if v, ok := body.(string); ok {
		buf.WriteString(v)
	} else if err := json.NewEncoder(&buf).Encode(body); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.engine.ServeHTTP(w, req)
	return w
}

func vendorChannel(t *testing.T, s *gin999, provider, model, base string) uint64 {
	t.Helper()
	w, ch := s.doAdmin(t, "POST", "/api/admin/channels", wireMap{"name": "test-" + provider, "provider": provider, "base_url": base, "api_key": "synthetic-upstream", "models": []string{model}})
	if w.Code != 201 {
		t.Fatalf("channel %d", w.Code)
	}
	w, _ = s.doAdmin(t, "POST", "/api/admin/model-prices", wireMap{"model": model, "input_usd_per_1m": "2", "output_usd_per_1m": "6"})
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	return uint64(ch["id"].(float64))
}

func vendorProfile(provider, model, op, version string) wireMap {
	return wireMap{"provider": provider, "model": model, "project": "lab", "deployment": "isolated", "region": "lab", "version": version, "operation": op, "features": wireMap{"text": wireMap{"level": "native"}}}
}

const signedMessage = `{"type":"message","id":"msg_demo","role":"assistant","model":"claude-a","content":[{"type":"thinking","thinking":"work","signature":"sig-out"},{"type":"text","text":"answer"}],"stop_reason":"stop_sequence","stop_sequence":"<end>","usage":{"input_tokens":8,"output_tokens":3}}`

func signedHistory(t *testing.T) wireMap {
	t.Helper()
	var m wireMap
	if err := json.Unmarshal([]byte(`{"model":"claude-a","max_tokens":2000,"stop_sequences":["<end>"],"thinking":{"type":"enabled","budget_tokens":1024},"system":[{"type":"text","text":"a","cache_control":{"type":"ephemeral","ttl":"1h"}},{"type":"text","text":"b"}],"tools":[{"name":"read","input_schema":{"type":"object","properties":{"file":{"type":"string"}}}}],"messages":[{"role":"user","content":"read"},{"role":"assistant","content":[{"type":"thinking","thinking":"once","signature":"sig-in"},{"type":"tool_use","id":"tool_1","name":"read","input":{"file":"x"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool_1","content":"no file","is_error":true}]},{"role":"assistant","content":[{"type":"tool_use","id":"tool_2","name":"read","input":{"file":"y"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool_2","content":"hello","is_error":false}]}]}`), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestP08MessagesRoundTrip(t *testing.T) {
	s, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "p08-round@example.com", "20")
	expected := signedHistory(t)
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var in wireMap
		if json.NewDecoder(r.Body).Decode(&in) != nil || !reflect.DeepEqual(in, expected) {
			t.Error("lost ordered system blocks, tool history, max_tokens or thinking")
		}
		if r.URL.Path != "/v1/messages" || r.URL.RawQuery != "" || r.Header.Get("x-api-key") != "synthetic-upstream" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("anthropic-version") != "2023-06-01" || r.Header.Get("anthropic-beta") != "interleaved-thinking-2025-05-14" {
			t.Error("wrong endpoint, version, beta or upstream identity")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, signedMessage)
	}))
	defer up.Close()
	vendorChannel(t, s, "anthropic", "claude-a", up.URL+"/v1")
	for _, path := range messagesAliases {
		for _, auth := range []bool{false, true} {
			h := map[string]string{"anthropic-version": "2023-06-01", "anthropic-beta": "interleaved-thinking-2025-05-14", "Cookie": "private=caller"}
			bearer := key
			if !auth {
				h["x-api-key"] = key
				bearer = ""
			}
			w := vendorRequest(t, s, path, bearer, expected, h)
			var got, want wireMap
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || json.Unmarshal([]byte(signedMessage), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s signed message changed: HTTP %d", path, w.Code)
			}
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			if inv.Status != "success" || inv.Protocol != "anthropic" || inv.PromptTokens != 8 || inv.CompletionTokens != 3 {
				t.Error("missing native usage")
			}
		}
	}
	for _, h := range []map[string]string{{"anthropic-version": "2030-11-01"}, {"anthropic-beta": "unknown-test-1"}, {"anthropic-beta": "interleaved-thinking-2025-05-14,unknown"}} {
		if w := vendorRequest(t, s, messagesAliases[0], key, expected, h); w.Code != 400 {
			t.Errorf("invalid headers: HTTP %d", w.Code)
		}
	}
	if hits.Load() != 6 {
		t.Errorf("unexpected dispatches %d", hits.Load())
	}
}

func TestP08CountTokens(t *testing.T) {
	s, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "p08-count@example.com", "20")
	var hits, wrong atomic.Int32
	var bad atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in wireMap
		if r.URL.Path != "/v1/messages/count_tokens" || r.Header.Get("x-api-key") != "synthetic-upstream" || r.Header.Get("anthropic-version") != "2023-06-01" || json.NewDecoder(r.Body).Decode(&in) != nil || in["model"] != "physical" {
			wrong.Add(1)
			w.WriteHeader(400)
			return
		}
		n := hits.Add(1)
		if n > 1 && (in["system"] == nil || in["tools"] == nil || !strings.Contains(fmt.Sprint(in["messages"]), "document")) {
			t.Error("count lost native blocks")
		}
		w.Header().Set("Content-Type", "application/json")
		if bad.Load() {
			fmt.Fprint(w, `{"input_tokens":-1}`)
			return
		}
		fmt.Fprint(w, `{"input_tokens":704,"debug":"private"}`)
	}))
	defer up.Close()
	id := vendorChannel(t, s, "anthropic", "claude-a", up.URL+"/v1")
	if err := db.Exec(`UPDATE channels SET model_mapping='{"claude-a":"physical"}' WHERE id=?`, id).Error; err != nil {
		t.Fatal(err)
	}
	model := signedHistory(t)
	delete(model, "max_tokens")
	delete(model, "stop_sequences")
	delete(model, "thinking")
	model["messages"] = []any{wireMap{"role": "user", "content": []any{wireMap{"type": "document", "source": wireMap{"type": "text", "media_type": "text/plain", "data": "fixture"}}, wireMap{"type": "image", "source": wireMap{"type": "base64", "media_type": "image/png", "data": "YWJj"}}}}}
	path := messagesAliases[0] + "/count_tokens"
	if w := vendorRequest(t, s, path, key, model, nil); w.Code != 400 || hits.Load() != 0 {
		t.Fatalf("unverified endpoint opened HTTP=%d calls=%d", w.Code, hits.Load())
	}
	s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	profile := vendorProfile("anthropic", "physical", "messages.count_tokens", "2023-06-01")
	w, _ := s.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%d/protocols/probe", id), wireMap{"model": "claude-a", "profile": profile})
	if w.Code != 200 || hits.Load() != 1 {
		t.Fatalf("probe HTTP=%d count=%d", w.Code, hits.Load())
	}
	for _, base := range messagesAliases {
		w := vendorRequest(t, s, base+"/count_tokens", "", model, map[string]string{"x-api-key": key})
		if w.Code != 200 || w.Body.String() != `{"input_tokens":704}` {
			t.Errorf("count changed or leaked: HTTP=%d", w.Code)
		}
	}
	if w := vendorRequest(t, s, path, "invalid", model, nil); w.Code != 401 {
		t.Error("invalid key admitted")
	}
	bad.Store(true)
	if w := vendorRequest(t, s, path, key, model, nil); w.Code != 502 {
		t.Error("invalid count treated as real")
	}
	if hits.Load() != 5 || wrong.Load() != 0 {
		t.Errorf("counts=%d wrong=%d", hits.Load(), wrong.Load())
	}
}

func TestP08MessagesInterrupted(t *testing.T) {
	s, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "p08-sse@example.com", "20")
	var mode atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(k, d string) { fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q%s}\n\n", k, k, d) }
		send("message_start", `,"message":{"type":"message","id":"msg_a","model":"claude-a","role":"assistant","content":[],"usage":{"input_tokens":9,"output_tokens":0}}`)
		send("ping", "")
		send("content_block_start", `,"index":0,"content_block":{"type":"thinking","thinking":""}`)
		send("content_block_delta", `,"index":0,"delta":{"type":"thinking_delta","thinking":"a"}`)
		if mode.Load() != 4 {
			send("content_block_delta", `,"index":0,"delta":{"type":"signature_delta","signature":"proof"}`)
		}
		send("content_block_stop", `,"index":0`)
		send("content_block_start", `,"index":1,"content_block":{"type":"tool_use","id":"tool_3","name":"read","input":{}}`)
		switch mode.Load() {
		case 5:
			send("content_block_delta", `,"index":1,"delta":{"type":"input_json_delta","partial_json":"42"}`)
		case 6:
			send("content_block_delta", `,"index":1,"delta":{"type":"input_json_delta","partial_json":""}`)
		case 7:
			send("content_block_delta", `,"index":1,"delta":{"type":"input_json_delta","partial_json":"{\"command\":1,\"command\":2}"}`)
		default:
			send("content_block_delta", `,"index":1,"delta":{"type":"input_json_delta","partial_json":"{\"file\":"}`)
			if mode.Load() != 1 {
				send("content_block_delta", `,"index":1,"delta":{"type":"input_json_delta","partial_json":"\"a\"}"}`)
			}

		}
		send("content_block_stop", `,"index":1`)
		if mode.Load() == 3 {
			send("error", `,"error":{"type":"invalid","message":"never_public"}`)
		}
		send("message_delta", `,"delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4}`)
		if mode.Load() != 2 {
			send("message_stop", "")
		}
	}))
	defer up.Close()
	vendorChannel(t, s, "anthropic", "claude-a", up.URL+"/v1")
	m := signedHistory(t)
	m["stream"] = true
	for i := range 8 {
		mode.Store(int32(i))
		w := vendorRequest(t, s, messagesAliases[0], key, m, nil)
		inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
		data := w.Body.String()
		if i == 0 {
			if inv.Status != "success" || inv.PromptTokens != 9 || inv.CompletionTokens != 4 || strings.Count(data, "event: message_stop") != 1 || strings.Count(data, "event: message_start") != 1 || !strings.Contains(data, `"content":[]`) || !strings.Contains(data, "proof") || !strings.Contains(data, "partial_json") {
				t.Fatalf("valid stream altered: HTTP=%d status=%s", w.Code, inv.Status)
			}
		} else if inv.Status == "success" || strings.Contains(data, "event: message_stop") || strings.Contains(data, "never_public") || w.Code == 200 && !strings.Contains(data, "event: error") {
			t.Errorf("fault %d accepted or leaked: HTTP=%d status=%s", i, w.Code, inv.Status)
		}
	}
}

func TestP08CountIsIndependent(t *testing.T) {
	s, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "p08-counter@example.com", "10")
	var counts, creates atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/count_tokens") {
			counts.Add(1)
			fmt.Fprint(w, `{"input_tokens":4}`)
			return
		}
		creates.Add(1)
		fmt.Fprint(w, signedMessage)
	}))
	defer up.Close()
	vendorChannel(t, s, "anthropic", "claude-a", up.URL+"/v1")
	testProfile(t, s, up.URL+"/v1", vendorProfile("anthropic", "claude-a", "messages.count_tokens", "2023-06-01"))
	s.srv.relay.ConfigureRates(admission.RatePolicy{CountRPM: 1}, nil)
	m := wireMap{"model": "claude-a", "messages": []any{wireMap{"role": "user", "content": "test"}}}
	beginRateMinute(t)
	for _, code := range []int{200, 429} {
		w := vendorRequest(t, s, messagesAliases[0]+"/count_tokens", key, m, nil)
		if w.Code != code {
			t.Fatalf("counter status=%d wanted %d", w.Code, code)
		}
		if code == 200 {
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			if inv.Modality != "count_tokens" || inv.Status != "success" || !inv.CostUSD.IsZero() || inv.PromptTokens != 0 || inv.CompletionTokens != 0 {
				t.Error("count spent generation quota")
			}
		}
	}
	m["max_tokens"] = 180
	w := vendorRequest(t, s, messagesAliases[0], key, m, nil)
	if w.Code != 200 || counts.Load() != 1 || creates.Load() != 1 {
		t.Fatalf("counter and generation crossed dispatch: %d (%d/%d)", w.Code, counts.Load(), creates.Load())
	}
}

func TestP08NoLossyConversion(t *testing.T) {
	s, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "p08-bridge@example.com", "20")
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(500) }))
	defer up.Close()
	setupChannelAndPrice(t, s, up.URL)
	v := signedHistory(t)
	v["model"] = "test-model"
	w := vendorRequest(t, s, "/v1/messages", key, v, nil)
	if w.Code != 400 || hits.Load() != 0 || !strings.Contains(w.Body.String(), `"type":"error"`) {
		t.Errorf("signed block silently converted status=%d hits=%d", w.Code, hits.Load())
	}
}

func TestP08VersionedMessages(t *testing.T) {
	s, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "versioned-messages@example.com", "12")
	var total, modern atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		switch r.Header.Get("Anthropic-Version") {
		case "2026-10-21":
			modern.Add(1)
		case "2023-06-01":
		default:
			t.Error("wrong API version")
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/count_tokens") {
			fmt.Fprint(w, `{"input_tokens":42}`)
			return
		}
		fmt.Fprint(w, signedMessage)
	}))
	defer up.Close()
	id := vendorChannel(t, s, "anthropic", "claude-a", up.URL+"/v1")
	s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	path := "/v1/messages"
	legacy := map[string]string{"anthropic-version": "2023-06-01"}
	now := map[string]string{"anthropic-version": "2026-10-21"}
	body := wireMap{"model": "claude-a", "messages": []any{wireMap{"role": "user", "content": "count"}}}
	for i, v := range []string{"2023-06-01", "2026-10-21"} {
		if i == 1 {
			if w := vendorRequest(t, s, path+"/count_tokens", key, body, now); w.Code != 400 || total.Load() != 1 {
				t.Fatalf("counter borrowed another version's probe: %d", w.Code)
			}
		}
		enrollClientModel(t, s, id, vendorProfile("anthropic", "claude-a", "messages.count_tokens", v))
	}
	for _, h := range []map[string]string{legacy, now} {
		if w := vendorRequest(t, s, path+"/count_tokens", key, body, h); w.Code != 200 {
			t.Errorf("count %d", w.Code)
		}
	}
	body["max_tokens"] = 10
	if w := vendorRequest(t, s, path, key, body, now); w.Code != 200 {
		t.Fatalf("modern %d", w.Code)
	}
	body["temperature"] = 0.2
	if w := vendorRequest(t, s, path, key, body, legacy); w.Code != 200 {
		t.Error("legacy parameter lost")
	}
	for _, field := range []string{"temperature", "top_k", "top_p"} {
		body[field] = 1
		if w := vendorRequest(t, s, path, key, body, now); w.Code != 400 {
			t.Errorf("invalid %s forwarded", field)
		}
		delete(body, field)
	}
	body["messages"] = []any{wireMap{"role": "assistant", "content": []any{wireMap{"type": "document", "source": wireMap{"type": "text", "data": "sample"}}}}}
	if w := vendorRequest(t, s, path, key, body, now); w.Code != 400 {
		t.Error("invalid assistant document")
	}
	body["messages"] = []any{wireMap{"role": "user", "content": []any{wireMap{"type": "search_result", "content": []any{wireMap{"type": "text", "text": "ref", "citations": []any{wireMap{"type": "page_location"}}}}}}}}
	delete(body, "max_tokens")
	if w := vendorRequest(t, s, path+"/count_tokens", key, body, now); w.Code != 400 {
		t.Error("invalid nested citation")
	}
	if total.Load() != 6 || modern.Load() != 3 {
		t.Errorf("version mismatches calls=%d modern=%d", total.Load(), modern.Load())
	}
}
