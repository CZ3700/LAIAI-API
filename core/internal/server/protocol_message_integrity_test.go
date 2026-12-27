package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestP03MessageIntegrity(t *testing.T) {
	a, b, _ := protocolNodes(t)
	key, org := seedUserWithCredit(t, a, "parts@example.com", "20")
	var hits atomic.Int32
	var frame atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		data := frame.Load().(string)
		if strings.HasPrefix(data, "data:") {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		fmt.Fprint(w, data)
	}))
	defer up.Close()
	setupResponsesChannel(t, a, up.URL)
	p := storedProfile(org)
	p["features"].(wireMap)["stream"] = wireMap{"level": "native"}
	testProfile(t, a, up.URL, p)
	for i, fault := range []string{"missing-part", "failed-item", "empty-kind", "wrong-role", "wrong-text-type", "different-message", "different-output", "different-content", "changed-text", "wrong-done", "late-delta", "changed-snapshot", "refusal-in-text", "bad-refusal", "valid"} {
		t.Run(fault, func(t *testing.T) {
			isolateProtocolVector(t, a, up.URL)
			id := fmt.Sprint("resp_", i)
			part := wireMap{"type": "output_text", "text": "hello"}
			refusal := wireMap{"type": "refusal", "refusal": "no"}
			msg := wireMap{"type": "message", "id": "msg_a", "role": "assistant", "status": "completed", "content": []any{part, refusal}}
			final := wireMap{"id": id, "object": "response", "status": "completed", "output": []any{msg}, "usage": wireMap{"input_tokens": 5, "output_tokens": 1}}
			delta := wireMap{"type": "response.output_text.delta", "item_id": "msg_a", "output_index": 0, "content_index": 0, "delta": "hello"}
			done := wireMap{"type": "response.output_text.done", "item_id": "msg_a", "output_index": 0, "content_index": 0, "text": "hello"}
			refusalDelta := wireMap{"type": "response.refusal.delta", "item_id": "msg_a", "output_index": 0, "content_index": 1, "delta": "no"}
			events := []wireMap{{"type": "response.created", "response": wireMap{"id": id, "status": "in_progress"}}, delta, done, refusalDelta}
			stream := i >= 5
			switch fault {
			case "missing-part":
				msg["content"] = []any{nil}
			case "failed-item":
				msg["status"] = "failed"
			case "empty-kind":
				delete(part, "type")
			case "wrong-role":
				msg["role"] = "user"
			case "wrong-text-type":
				part["text"] = true
			case "different-message":
				delta["item_id"] = "msg_other"
			case "different-output":
				delta["output_index"] = 1
			case "different-content":
				delta["content_index"] = 1
			case "changed-text":
				part["text"] = "another"
			case "wrong-done":
				done["text"] = "other"
			case "late-delta":
				events = append(events, delta)
			case "changed-snapshot":
				events = append(events, wireMap{"type": "response.output_item.done", "output_index": 0, "item": wireMap{"id": "msg_a", "type": "message", "role": "assistant", "status": "completed", "content": []any{wireMap{"type": "output_text", "text": "other"}}}})
			case "refusal-in-text":
				refusalDelta["content_index"] = 0
			case "bad-refusal":
				refusal["refusal"] = nil
			}
			wire, err := json.Marshal(final)
			if err != nil {
				t.Fatal(err)
			}
			if stream {
				var s strings.Builder
				for _, ev := range append(events, wireMap{"type": "response.completed", "response": final}) {
					e, err := json.Marshal(ev)
					if err != nil {
						t.Fatal(err)
					}
					fmt.Fprintf(&s, "data: %s\n\n", e)
				}
				wire = []byte(s.String())
			}
			frame.Store(string(wire))
			before := hits.Load()
			w, _ := a.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model", "input": "go", "store": true, "stream": stream})
			inv := waitInvocation(t, a.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
			frame.Store(protocolResponseOK)
			status, _ := continueResponse(t, b, key, id)
			if fault == "valid" {
				if inv.Status != "success" || status != 200 || hits.Load() != before+2 {
					t.Fatalf("matching text and refusal not accepted: status=%d invocation=%s child=%d", w.Code, inv.Status, status)
				}
				return
			}
			if inv.Status == "success" || status != 404 || hits.Load() != before+1 || strings.Contains(w.Body.String(), "response.completed") {
				t.Fatalf("invalid reply accepted: status=%d invocation=%s child=%d dispatches=%d", w.Code, inv.Status, status, hits.Load()-before)
			}
		})
	}
}
