package server

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const protocolResponseOK = `{"id":"resp_a","object":"response","created_at":1751600000,"status":"completed","model":"private-model","output":[{"type":"message","role":"assistant","id":"msg_1","content":[{"type":"output_text","text":"试","annotations":[{"type":"url_citation","url":"https://example.invalid"}]},{"type":"refusal","refusal":"no"}]},{"type":"function_call","id":"fc_one","call_id":"c1","name":"f","arguments":"{}"}],"usage":{"input_tokens":32,"output_tokens":5,"input_tokens_details":{"cached_tokens":2},"output_tokens_details":{"reasoning_tokens":3}}}`

func TestP03NoSilentManagedTool(t *testing.T) {
	srv, _ := setupRelayServer(t)
	up, last := captureUpstream(t, protocolChatOK)
	setupChannelAndPrice(t, srv, up.URL)
	key, _ := seedUserWithCredit(t, srv, "p03@example.com", "10")
	w, out := srv.do(t, http.MethodPost, "/v1/responses", key, managedSearch())
	if len(last.Load().(map[string]any)) != 0 {
		t.Error("unsupported hosted tool was sent to chat-only upstream")
	}
	e, ok := out["error"].(map[string]any)
	if w.Code != http.StatusBadRequest || !ok || e["param"] != "tools[0].type" {
		t.Fatalf("status=%d, want HTTP 400 and tools[0].type, got %v", w.Code, e)
	}
	for _, tc := range []struct {
		param string
		field string
		v     any
	}{
		{"conversation", "conversation", "conv_1"}, {"background", "background", true}, {"store", "store", true}, {"prompt.id", "prompt", map[string]any{"id": "pmpt_1"}}, {"input[0].type", "input", []any{map[string]any{"type": "item_reference", "id": "msg_1"}}},
	} {
		m := map[string]any{"model": "test-model", "input": "go"}
		m[tc.field] = tc.v
		w, out = srv.do(t, "POST", "/v1/responses", key, m)
		e, _ = out["error"].(map[string]any)
		if w.Code != 400 || e["param"] != tc.param || len(last.Load().(map[string]any)) != 0 {
			t.Errorf("case %s status=%d e=%v", tc.param, w.Code, e)
		}
	}
}

func TestP03NativeJSON(t *testing.T) {
	srv, db := setupRelayServer(t)
	up, last := captureResponsesUpstream(t, protocolResponseOK, "application/json")
	setupResponsesChannel(t, srv, up.URL)
	if err := db.Exec(`UPDATE channels SET model_mapping='{"test-model":"real-model"}'`).Error; err != nil {
		t.Fatal(err)
	}
	p := responsesProfile("responses", "tools", "tools.web_search_preview", "reasoning", "include", "json_schema", "ext.fixture")
	p["model"] = "real-model"
	testProfile(t, srv, up.URL, p)
	key, _ := seedUserWithCredit(t, srv, "native@example.com", "10")
	req := managedSearch()
	req["tools"] = append(req["tools"].([]any), map[string]any{"type": "function", "name": "f", "strict": false, "parameters": map[string]any{"type": "object"}})
	req["instructions"] = "follow"
	req["reasoning"] = map[string]any{"effort": "high", "summary": "auto"}
	req["include"] = []any{"reasoning.encrypted_content"}
	req["text"] = map[string]any{"format": map[string]any{"type": "json_schema", "name": "s", "schema": map[string]any{"type": "object"}, "strict": false}}
	req["fixture"] = map[string]any{"original": true}
	req["provider"] = map[string]any{}
	w, out := srv.do(t, "POST", "/v1/responses", key, req)
	if w.Code != 200 {
		t.Fatalf("native json=%d %v", w.Code, out)
	}
	got := last.Load().(map[string]any)
	delete(req, "provider")
	req["store"] = false
	req["model"] = "real-model"
	if !reflect.DeepEqual(req, got) {
		t.Errorf("upstream request changed: %v", got)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(protocolResponseOK), &want); err != nil {
		t.Fatal(err)
	}
	want["model"] = "test-model"
	if !reflect.DeepEqual(want, out) {
		t.Errorf("response changed: %v", out)
	}
	inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
	if inv.PromptTokens != 32 || inv.CompletionTokens != 5 || inv.CachedTokens != 2 || inv.ReasoningTokens != 3 || inv.Status != "success" || inv.Attempts != 1 {
		t.Fatalf("unexpected usage or attempts=%d/%d/%d/%d %s %d", inv.PromptTokens, inv.CompletionTokens, inv.CachedTokens, inv.ReasoningTokens, inv.Status, inv.Attempts)
	}
}

func decodeProtocolEvents(t *testing.T, body string) []map[string]any {
	t.Helper()
	var events []map[string]any
	for _, frame := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n\n") {
		var data []string
		for _, line := range strings.Split(frame, "\n") {
			if v, ok := strings.CutPrefix(line, "data:"); ok {
				data = append(data, strings.TrimPrefix(v, " "))
			}
		}
		if len(data) == 0 {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &event); err != nil {
			t.Fatalf("bad event: %v", err)
		}
		events = append(events, event)
	}
	return events
}

func TestP03NativeSSE(t *testing.T) {
	const start = "event: response.created\r\ndata:{\"type\":\"response.created\",\"response\":{\"id\":\"resp_a\",\"model\":\"internal\",\"status\":\"in_progress\"}}\r\n\r\n" +
		"data: {\"type\":\"response.reasoning_summary_text.delta\",\"item_id\":\"rs_1\",\"delta\":\"thinking\"}\n\n" +
		"data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\ndata: \"output_index\":0,\"delta\":\"试\"}\n\n"
	const done = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + protocolResponseOK + "}\n\n"
	for _, tc := range []struct {
		name, body string
		success    bool
	}{
		{"complete", start + done, true}, {"eof", start, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, db := setupRelayServer(t)
			up, last := captureResponsesUpstream(t, tc.body, "text/event-stream")
			setupResponsesChannel(t, srv, up.URL)
			testProfile(t, srv, up.URL, responsesProfile("responses", "stream", "tools", "tools.web_search_preview"))
			key, _ := seedUserWithCredit(t, srv, "sse@example.com", "10")
			m := managedSearch()
			m["stream"] = true
			w, _ := srv.do(t, "POST", "/v1/responses", key, m)
			if w.Code != 200 || strings.Contains(w.Body.String(), "[DONE]") || last.Load().(map[string]any)["tools"] == nil {
				t.Fatalf("bad HTTP=%d body=%s", w.Code, w.Body.String())
			}
			evs := decodeProtocolEvents(t, w.Body.String())
			if len(evs) < 3 || evs[0]["response"].(map[string]any)["id"] != "resp_a" || evs[1]["type"] != "response.reasoning_summary_text.delta" || evs[2]["delta"] != "试" {
				t.Fatalf("ordered events=%v", evs)
			}
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			if inv.Attempts != 1 || (inv.Status == "success") != tc.success {
				t.Errorf("attempts=%d status=%s", inv.Attempts, inv.Status)
			}
			if tc.success {
				end := evs[len(evs)-1]
				if len(evs) != 4 || end["type"] != "response.completed" || end["response"].(map[string]any)["model"] != "test-model" {
					t.Errorf("bad terminal %v", end)
				}
			} else if strings.Contains(w.Body.String(), "response.completed") {
				t.Error("EOF marked complete")
			}
		})
	}
}
