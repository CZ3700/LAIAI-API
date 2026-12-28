package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestP13CodexPrewarmLedger(t *testing.T) {
	s, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "prewarm-actual@example.com", "20")
	var journal bytes.Buffer
	stub := &protocolStub{trace: &journal}
	fixture := &enrollmentFixture{auth: "synthetic-upstream", downstream: stub}
	up := httptest.NewServer(fixture)
	defer up.Close()
	clientChannel(t, s, "openai-responses", "gpt-4o-mini", up.URL+"/v1")
	fixture.business.Store(true)
	gateway := httptest.NewServer(fixtureGateway(t, s, stub, key))
	defer gateway.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", http.Header{"Authorization": {"Bearer " + key}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	send := func(warm bool, parent string) (string, string) {
		t.Helper()
		req := wireMap{"type": "response.create", "model": "gpt-4o-mini", "input": []any{wireMap{"type": "message", "role": "user", "content": "local fixture"}}, "store": false}
		if warm {
			req["generate"] = false
		} else {
			req["previous_response_id"] = parent
		}
		if err := c.WriteJSON(req); err != nil {
			t.Fatal(err)
		}
		var requestID string
		for {
			ev := wsRead(t, c)
			id, _ := ev["request_id"].(string)
			if id == "" || requestID != "" && requestID != id || ev["type"] == "error" {
				t.Fatalf("broken request %v", ev)
			}
			requestID = id
			if ev["type"] != "response.completed" {
				continue
			}
			res := ev["response"].(wireMap)
			items := res["output"].([]any)
			if (len(items) == 0) != warm {
				t.Errorf("unexpected output count %d warm=%v", len(items), warm)
			}
			return res["id"].(string), requestID
		}
	}
	seed, id := send(true, "")
	child, next := send(false, seed)
	if seed == "" || child == "" || seed == child || id == next {
		t.Fatalf("invalid parent chain %s->%s", seed, child)
	}
	first := waitInvocation(t, db, "request_id=?", id)
	second := waitInvocation(t, db, "request_id=?", next)
	if first.Status != "success" || first.UsageSource != "upstream" || first.PromptTokens != 0 || first.CompletionTokens != 0 || !first.CostUSD.IsZero() {
		t.Errorf("prewarm usage=%s %s %d/%d cost=%v", first.Status, first.UsageSource, first.PromptTokens, first.CompletionTokens, first.CostUSD)
	}
	if second.Status != "success" || second.UsageSource != "upstream" || second.PromptTokens != 35 || second.CompletionTokens != 5 || !second.CostUSD.IsPositive() {
		t.Errorf("generation usage=%s %s %d/%d cost=%v", second.Status, second.UsageSource, second.PromptTokens, second.CompletionTokens, second.CostUSD)
	}
	stub.mu.Lock()
	data := bytes.Clone(journal.Bytes())
	stub.mu.Unlock()
	var trace []wireMap
	var gatewayEvidence wireMap
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte{'\n'}) {
		var row wireMap
		if json.Unmarshal(line, &row) != nil {
			t.Fatal("malformed journal")
		}
		if row["side"] == "gateway" {
			gatewayEvidence = row
		}
		if row["side"] == "upstream" {
			trace = append(trace, row)
		}
	}
	if len(trace) != 2 || trace[0]["generate"] != false || trace[0]["prewarm_supported"] != true || trace[0]["output_items"] != float64(0) || trace[0]["input_tokens"] != float64(0) || trace[0]["output_tokens"] != float64(0) || trace[0]["total_tokens"] != float64(0) || trace[0]["socket_id"] == nil || trace[0]["socket_id"] != trace[1]["socket_id"] || trace[1]["previous"] != seed {
		t.Errorf("missing wire evidence %v", trace)
	}
	ledger, err := clientLedger(s)
	if err != nil || len(ledger) != 2 || gatewayEvidence["prewarm_declared"] != true || gatewayEvidence["connection"] == nil || ledger[0]["connection"] != gatewayEvidence["connection"] || ledger[1]["connection"] != gatewayEvidence["connection"] || ledger[0]["request_id"] != id || ledger[1]["request_id"] != next || ledger[0]["cost_usd"] != "0" || ledger[1]["cost_usd"] == "0" {
		t.Fatalf("ledger evidence err=%v gateway=%v logs=%v", err, gatewayEvidence, ledger)
	}
	t.Logf("prewarm id=%s tokens=%d/%d cost=%s child=%s tokens=%d/%d cost=%s", seed, first.PromptTokens, first.CompletionTokens, first.CostUSD, child, second.PromptTokens, second.CompletionTokens, second.CostUSD)
}

func TestP06PrewarmRejectsGeneration(t *testing.T) {
	for _, fault := range []string{"partial", "incomplete", "unmetered", "input", "output", "answer", "created_payload"} {
		t.Run(fault, func(t *testing.T) {
			s, db := setupRelayServer(t)
			key, _ := seedUserWithCredit(t, s, "reject-warm@example.com", "20")
			f := &enrollmentFixture{auth: "synthetic-upstream"}
			f.downstream = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				up := websocket.Upgrader{}
				c, err := up.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer c.Close()
				var req wireMap
				if c.ReadJSON(&req) != nil || req["generate"] != false {
					t.Error("not a prewarm")
					return
				}
				answer := probeResponse("resp_warm", "private-marker")
				if fault != "answer" && fault != "created_payload" {
					answer["output"] = []any{}
				}
				answer["usage"] = responseTokens(0, 0)
				kind := "response.completed"
				switch fault {
				case "partial":
					_ = c.WriteJSON(wireMap{"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_1", "delta": "private-marker"})
				case "created_payload":
					answer["status"] = "in_progress"
					_ = c.WriteJSON(wireMap{"type": "response.created", "response": answer})
					answer["status"] = "completed"
					answer["output"] = []any{}
				case "incomplete":
					answer["status"] = "incomplete"
					answer["incomplete_details"] = wireMap{"reason": "max_output_tokens"}
					kind = "response.incomplete"
				case "unmetered":
					delete(answer, "usage")
				case "input":
					answer["usage"] = responseTokens(1, 0)
				case "output":
					answer["usage"] = responseTokens(0, 1)
				}
				_ = c.WriteJSON(wireMap{"type": kind, "response": answer})
				_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
				_, _, _ = c.ReadMessage()
			})
			up := httptest.NewServer(f)
			defer up.Close()
			clientChannel(t, s, "openai-responses", "gpt-4o-mini", up.URL+"/v1")
			f.business.Store(true)
			gateway := httptest.NewServer(s.engine)
			defer gateway.Close()
			c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", http.Header{"Authorization": {"Bearer " + key}})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err := c.WriteJSON(wireMap{"type": "response.create", "model": "gpt-4o-mini", "generate": false, "input": []any{}, "store": false}); err != nil {
				t.Fatal(err)
			}
			ev := wsRead(t, c)
			if ev["type"] != "error" && ev["type"] != "response.failed" {
				t.Fatalf("prewarm forwarded invalid event type=%v", ev["type"])
			}
			entry := waitInvocation(t, db, "request_id=?", ev["request_id"])
			if entry.Status == "success" {
				t.Errorf("invalid prewarm registered: %s", entry.RequestID)
			}
		})
	}
}
