package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Only a complete, executable tool call may create a cross-node continuation.
// Exercise the official string fragments as well as the legacy object layout.
func TestP09InteractionToolCommit(t *testing.T) {
	const first = `{"type":"arguments_delta","arguments":"{\"count\":"}`
	const last = `{"type":"arguments_delta","arguments":"9007199254740993}"}`
	for _, tc := range []struct {
		name   string
		deltas []string
		ok     bool
	}{
		{"parts", []string{first, last}, true},
		{"object", []string{`{"type":"function_call","arguments":{"count":1}}`}, true},
		{"cut", []string{first}, false},
		{"array", []string{`{"type":"function_call","arguments":[]}`}, false},
		{"duplicate", []string{first, `{"type":"arguments_delta","arguments":"0,\"count\":1}"}`}, false},
		{"mixed", []string{first, `{"type":"function_call","arguments":{"count":1}}`}, false},
		{"trailing", []string{first, last}, false},
		{"extra_done", []string{first, last}, false},
		{"mismatched", []string{first, last}, false},
		{"two_ids", []string{first, last}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, _ := protocolNodes(t)
			key, org := seedUserWithCredit(t, a, "google-tool-commit@example.com", "20")
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) > 1 {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"id":"child_1","status":"completed",%s,%s}`, interactionSteps, interactionUsage)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(typ, rest string) { fmt.Fprintf(w, "event: %s\ndata: {\"event_type\":%q,%s}\n\n", typ, typ, rest) }
				send("interaction.created", `"interaction":{"id":"call_source","status":"in_progress"}`)
				send("step.start", `"index":0,"step":{"type":"function_call","id":"fn_1","name":"lookup","arguments":{}}`)
				for _, delta := range tc.deltas {
					send("step.delta", `"index":0,"delta":`+delta)
				}
				send("step.stop", `"index":0`)
				if tc.name == "two_ids" {
					send("step.start", `"index":1,"step":{"type":"function_call","id":"fn_1","name":"lookup","arguments":{}}`)
					send("step.stop", `"index":1`)
				}
				status := "requires_action"
				if tc.name == "object" || tc.name == "array" || tc.name == "cut" {
					status = "completed"
				}
				extra := ""
				if tc.name == "mismatched" {
					extra = `"steps":[{"type":"function_call","id":"fn_1","name":"other","arguments":{}}],`
				}
				send("interaction.completed", fmt.Sprintf(`"interaction":{"id":"call_source","status":%q,%s%s}`, status, extra, interactionUsage))
				if status == "requires_action" {
					fmt.Fprint(w, "event: done\ndata: [DONE]\n\n")
					if tc.name == "extra_done" {
						fmt.Fprint(w, "event: done\ndata: [DONE]\n\n")
					}
				}
				if tc.name == "trailing" {
					send("step.stop", `"index":0`)
				}
			}))
			defer up.Close()
			vendorChannel(t, a, "gemini", "g-action", up.URL+"/v1beta")
			p := vendorProfile("gemini", "g-action", "interactions", "v1beta")
			p["store_orgs"] = []uint64{uint64(org)}
			p["retention_seconds"] = 45
			for _, name := range []string{"stream", "tools", "store", "previous_interaction_id"} {
				p["features"].(wireMap)[name] = wireMap{"level": "native"}
			}
			testProfile(t, a, up.URL+"/v1beta", p)
			w := vendorRequest(t, a, "/v1beta/interactions", key, `{"model":"g-action","input":"look up","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}],"stream":true,"store":true}`, nil)
			inv := waitInvocation(t, a.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
			next := vendorRequest(t, b, "/v1beta/interactions", key, `{"model":"g-action","previous_interaction_id":"call_source","input":[{"type":"function_result","call_id":"fn_1","result":{"ok":true}}]}`, nil)
			body := w.Body.String()
			if tc.ok {
				if next.Code != 200 || hits.Load() != 2 || inv.Status != "success" || inv.FinishReason != "tool_calls" || !strings.Contains(body, "fn_1") || tc.name == "parts" && (!strings.Contains(body, "9007199254740993") || strings.Count(body, "[DONE]") != 1) {
					t.Fatalf("next=%d hits=%d status=%s finish=%s %.200s", next.Code, hits.Load(), inv.Status, inv.FinishReason, body)
				}
			} else if next.Code != 404 || hits.Load() != 1 || inv.Status == "success" || !inv.CostUSD.IsZero() || strings.Contains(body, "fn_1") || strings.Contains(body, "interaction.completed") || strings.Contains(body, "[DONE]") {
				t.Fatalf("invalid call committed next=%d hits=%d status=%s cost=%s %.200s", next.Code, hits.Load(), inv.Status, inv.CostUSD, body)
			}
		})
	}
}
