package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// A healthy signed target can take the next request. It must never finish
// a prior answer whose content was already sent by the failing target.
func TestR08SignedStandby(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			var primary, standby atomic.Int32
			endpoint := func(hits *atomic.Int32, key string, failed bool) string {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					if r.Header.Get("Authorization") != "Bearer "+key || r.Method != "POST" || r.URL.Path != "/v1/generate" {
						t.Error("unexpected signed dispatch")
						w.WriteHeader(400)
						return
					}
					if stream {
						w.Header().Set("Content-Type", "text/event-stream")
						content := "next-answer"
						if failed {
							content = "first-part"
						}
						fmt.Fprintf(w, `data: {"object":"chat.completion.chunk","id":"chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"%s"},"finish_reason":null}]}`+"\n\n", content)
						if !failed {
							fmt.Fprint(w, `data: {"object":"chat.completion.chunk","id":"chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
						}
						return
					}
					w.Header().Set("Content-Type", "application/json")
					if failed {
						fmt.Fprint(w, `{"object":"chat.completion","choices":[{"index":0,"message":{"role":"user","content":"invalid-answer"},"finish_reason":"stop"}]}`)
						return
					}
					fmt.Fprint(w, `{"object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"next-answer"},"finish_reason":"stop"}]}`)
				}))
				t.Cleanup(srv.Close)
				return srv.URL
			}
			f := startExtensionFixture(t, endpoint(&primary, "upstream-key-1", true), false)
			mediaSQL(t, f.db, "UPDATE channels SET priority=20 WHERE id=?", f.channel)
			backup := endpoint(&standby, "standby-key", false)
			w, channel := f.srv.doAdmin(t, "POST", "/api/admin/channels", wireMap{
				"name": "standby", "provider": "fixture", "models": []string{"fx-model"},
				"base_url": backup, "priority": 0, "api_key": "standby-key",
			})
			if w.Code != 201 {
				t.Fatalf("standby setup=%d", w.Code)
			}
			pkg := f.singleChoicePackage(t, stream, func(m wireMap) {
				if stream {
					m["output"] = wireMap{"format": "chat.completion.chunk"}
				}
			})
			id := f.publish(t, pkg, "")
			f.switchVersion(t, id, "activate", 0, 200)
			f.post(t, id, "activate", wireMap{"org_id": f.org, "channel_id": channel["id"], "model": "fx-model", "expected_revision": 0, "rollout_bps": 10000}, 200)
			call := func() *httptest.ResponseRecorder {
				body := textInput()
				if stream {
					body["stream"] = true
				}
				return f.chat(t, "", body)
			}
			var ch relay.Channel
			if err := f.db.First(&ch, f.channel).Error; err != nil {
				t.Fatal(err)
			}
			for i := int32(1); i <= 5; i++ {
				reply := call()
				text := reply.Body.String()
				rejected := !stream && reply.Code == http.StatusBadGateway
				truncated := stream && reply.Code == http.StatusOK && strings.Count(text, "first-part") == 1
				if primary.Load() != i || standby.Load() != 0 || !(rejected || truncated) ||
					strings.Contains(text, "invalid-answer") || strings.Contains(text, "next-answer") || strings.Contains(text, "[DONE]") {
					t.Fatalf("request=%d status=%d primary=%d standby=%d", i, reply.Code, primary.Load(), standby.Load())
				}
			}
			before, err := f.srv.srv.relay.ReadCircuit(t.Context(), &ch)
			if err != nil || before.Failures != 5 || !before.Melted || before.Remaining == 0 {
				t.Fatalf("failures=%d err=%v", before.Failures, err)
			}
			reply := call()
			text := reply.Body.String()
			if reply.Code != 200 || primary.Load() != 5 || standby.Load() != 1 || strings.Count(text, "next-answer") != 1 || strings.Contains(text, "first-part") || stream && strings.Count(text, "[DONE]") != 1 {
				t.Fatalf("next request status=%d primary=%d standby=%d", reply.Code, primary.Load(), standby.Load())
			}
			after, err := f.srv.srv.relay.ReadCircuit(t.Context(), &ch)
			if err != nil || after.Revision != before.Revision || after.Failures != 5 || !after.Melted {
				t.Fatal("backup modified primary circuit")
			}
			// Leave both caches warm. A paused backup cannot serve another
			// request and an open primary cannot be forced back into use.
			mediaSQL(t, f.db, "UPDATE channels SET status=0 WHERE id=?", channel["id"])
			if denied := call(); denied.Code != http.StatusServiceUnavailable || primary.Load() != 5 || standby.Load() != 1 {
				t.Fatalf("disabled standby status=%d primary=%d standby=%d", denied.Code, primary.Load(), standby.Load())
			}
			t.Log("primary=5 errors=5 standby=1 completed=1 after_pause=0")
		})
	}
}
