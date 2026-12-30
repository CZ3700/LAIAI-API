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

func TestP09SignedGeminiChat(t *testing.T) {
	const tool = `{"name":"read","id":"first","args":{"seq":9007199254740993}}`
	const other = `{"name":"read","id":"second","args":{"seq":2}}`
	const message = `{"role":"user","content":"Read both."}`
	const path = "/v1/chat/completions"
	for _, stream := range []bool{false, true} {
		for _, sig := range []string{"thoughtSignature", "thought_signature"} {
			t.Run(fmt.Sprint(sig, "/stream=", stream), func(t *testing.T) {
				s, _ := setupRelayServer(t)
				key, _ := seedUserWithCredit(t, s, "g-signed@example.com", "25")
				var hits atomic.Int32
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if hits.Add(1) == 1 {
						response := fmt.Sprintf(`{"responseId":"g1","candidates":[{"index":0,"content":{"parts":[{"functionCall":%s,%q:"c2lnLWE="},{"functionCall":%s}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":5,"totalTokenCount":6}}`, tool, sig, other)
						if stream {
							w.Header().Set("Content-Type", "text/event-stream")
							fmt.Fprintf(w, "data: %s\n\n", response)
							return
						}
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, response)
						return
					}
					var body struct {
						Contents []struct {
							Role  string
							Parts []struct {
								Call      json.RawMessage           `json:"functionCall"`
								Signature string                    `json:"thoughtSignature"`
								Response  struct{ ID, Name string } `json:"functionResponse"`
							}
						}
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Contents) != 3 {
						t.Errorf("history %v, %d", err, len(body.Contents))
						w.WriteHeader(400)
						return
					}
					model, user := body.Contents[1], body.Contents[2]
					if model.Role != "model" || len(model.Parts) != 2 || model.Parts[0].Signature != "c2lnLWE=" || model.Parts[1].Signature != "" || !strings.Contains(string(model.Parts[0].Call), "9007199254740993") ||
						user.Role != "user" || len(user.Parts) != 2 || user.Parts[0].Response.ID != "second" || user.Parts[1].Response.ID != "first" || user.Parts[0].Response.Name != "read" || user.Parts[1].Response.Name != "read" {
						t.Error("lost signature, argument precision or reversed call association")
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"responseId":"g2","candidates":[{"content":{"parts":[{"text":"correct"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":1,"totalTokenCount":10}}`)
				}))
				defer up.Close()
				vendorChannel(t, s, "gemini", "g-signed", up.URL+"/v1beta")
				first := vendorRequest(t, s, path, key, fmt.Sprintf(`{"model":"g-signed","stream":%t,"messages":[%s]}`, stream, message), nil)
				data := first.Body.String()
				if stream {
					data = strings.TrimSpace(strings.TrimPrefix(strings.SplitN(data, "\n\n", 2)[0], "data:"))
				}
				var frame struct {
					Choices []struct {
						Message, Delta struct {
							Calls []wireMap `json:"tool_calls"`
						}
					}
				}
				if first.Code != 200 || json.Unmarshal([]byte(data), &frame) != nil || len(frame.Choices) != 1 {
					t.Fatalf("dispatch %d %.180s", first.Code, data)
				}
				calls := frame.Choices[0].Message.Calls
				if stream {
					calls = frame.Choices[0].Delta.Calls
				}
				if len(calls) != 2 || !strings.Contains(data, `"thought_signature":"c2lnLWE="`) || calls[1]["extra_content"] != nil {
					t.Fatalf("missing or misplaced signature %.420s", data)
				}
				for _, c := range calls {
					delete(c, "index")
				}
				b, _ := json.Marshal(calls)
				next := fmt.Sprintf(`{"model":"g-signed","messages":[%s,{"role":"assistant","content":null,"tool_calls":%s},{"role":"tool","tool_call_id":"second","content":"2"},{"role":"tool","tool_call_id":"first","content":"1"}]}`, message, b)
				got := vendorRequest(t, s, path, key, next, nil)
				if got.Code != 200 || !strings.Contains(got.Body.String(), "correct") || hits.Load() != 2 {
					t.Fatalf("resume %d %.220s sent=%d", got.Code, got.Body.String(), hits.Load())
				}
				for _, bad := range []string{`null`, `" "`, `true`, `{"value":"x"}`, `"a","thoughtSignature":"b"`, `"a","unknown":true`} {
					in := strings.Replace(next, `"c2lnLWE="`, bad, 1)
					w := vendorRequest(t, s, path, key, in, nil)
					if w.Code < 400 || w.Code >= 500 || hits.Load() != 2 {
						t.Fatalf("bad signature %s result=%d calls=%d", bad, w.Code, hits.Load())
					}
				}
			})
		}
	}
}
