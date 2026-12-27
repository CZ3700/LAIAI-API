package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestP09StreamedArgumentGateway(t *testing.T) {
	for _, native := range []bool{true, false} {
		t.Run(fmt.Sprintf("native=%t", native), func(t *testing.T) {
			s, db := setupRelayServer(t)
			key, _ := seedUserWithCredit(t, s, "google-fragments@example.com", "10")
			var sends atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := sends.Add(1)
				if !strings.HasSuffix(r.URL.Path, ":streamGenerateContent") || r.URL.Query().Get("alt") != "sse" {
					t.Error("not native streaming")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				flush := func(call string, final bool) {
					tail := ""
					if final {
						tail = `,"finishReason":"STOP"`
					}
					fmt.Fprintf(w, `data: {"candidates":[{"content":{"parts":[{"functionCall":%s}]}%s}]}`+"\n\n", call, tail)
					w.(http.Flusher).Flush()
				}
				flush(`{"name":"lookup","id":"f1","willContinue":true}`, false)
				flush(`{"partialArgs":[{"jsonPath":"$.tags[0]","stringValue":"东","willContinue":true}],"willContinue":true}`, false)
				if n == 2 {
					return
				}
				flush(`{"partialArgs":[{"jsonPath":"$.tags[0]","stringValue":"区"}],"willContinue":true}`, false)
				flush(`{}`, true)
				fmt.Fprint(w, `data: {`+gemUsage+"}\n\n")
				if n == 3 {
					fmt.Fprint(w, `data: {"error":{"message":"private"}}`+"\n\n")
				}
			}))
			defer up.Close()
			vendorChannel(t, s, "gemini", "gemini-fragments", up.URL+"/v1beta")
			path := "/v1/chat/completions"
			body := `{"model":"gemini-fragments","stream":true,"messages":[{"role":"user","content":"lookup"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]}`
			if native {
				path = "/v1beta/models/gemini-fragments:streamGenerateContent?alt=sse"
				body = `{"contents":[{"role":"user","parts":[{"text":"lookup"}]}],"tools":[{"functionDeclarations":[{"name":"lookup","parameters":{"type":"OBJECT"}}]}],"toolConfig":{"functionCallingConfig":{"mode":"AUTO","streamFunctionCallArguments":true}}}`
			}
			for n := int32(1); n <= 3; n++ {
				w := vendorRequest(t, s, path, key, body, nil)
				out := w.Body.String()
				if sends.Load() != n {
					t.Fatalf("case %d POST count=%d status=%d %.180s", n, sends.Load(), w.Code, out)
				}
				inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
				if n == 1 {
					if w.Code != 200 || inv.Status != "success" || inv.PromptTokens != 21 || inv.CompletionTokens != 8 || !strings.Contains(out, "lookup") || native && strings.Count(out, "partialArgs") != 2 || !native && (!strings.Contains(out, "东区") || !strings.Contains(out, "[DONE]")) {
						t.Fatalf("delivery %d usage=%d/%d status=%s %.200s", w.Code, inv.PromptTokens, inv.CompletionTokens, inv.Status, out)
					}
				} else if inv.Status == "success" || strings.Contains(out, "lookup") || strings.Contains(out, "[DONE]") || strings.Contains(out, "private") || inv.CompletionTokens != 0 {
					t.Fatalf("published invalid action case=%d %d %s tokens=%d %.160s", n, w.Code, inv.Status, inv.CompletionTokens, out)
				}
			}
		})
	}
}
