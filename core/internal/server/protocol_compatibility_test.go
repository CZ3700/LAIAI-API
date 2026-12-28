package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestP02ModelAlternatives(t *testing.T) {
	for _, mode := range []string{"stream", "tools", "denied", "stateful"} {
		t.Run(mode, func(t *testing.T) {
			s, db := setupRelayServer(t)
			var sent atomic.Value
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				var body wireMap
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				sent.Store(body)
				if body["stream"] == true {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
				} else {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, protocolChatOK)
				}
			}))
			defer up.Close()
			setupChannelAndPrice(t, s, up.URL)
			addPrice(t, s, "no-primary")
			key, _ := seedUserWithCredit(t, s, "alternatives@example.com", "10")
			models := "no-primary,test-model"
			if mode == "denied" {
				models = "no-primary"
			}
			if err := db.Exec("UPDATE api_keys SET rpm_limit=1,model_limits=?", models).Error; err != nil {
				t.Fatal(err)
			}
			path := "/v1/chat/completions"
			req := wireMap{"model": "no-primary", "models": []any{"no-primary", "test-model"}, "provider": wireMap{}, "messages": []any{wireMap{"role": "user", "content": "hello"}}}
			switch mode {
			case "stream":
				req["stream"] = true
				req["stream_options"] = wireMap{"include_usage": false, "keep": true}
			case "tools", "denied":
				req["tools"] = []any{wireMap{"type": "function", "function": wireMap{"name": "lookup"}}}
			case "stateful":
				delete(req, "messages")
				req["input"] = "continue"
				req["previous_response_id"] = "resp_x"
				path = "/v1/responses"
			}
			if mode == "stream" || mode == "tools" {
				beginRateMinute(t)
			}
			w, _ := s.do(t, "POST", path, key, req)
			checkLog := func(w *httptest.ResponseRecorder, wantAttempts int) {
				t.Helper()
				id := w.Header().Get("X-Request-Id")
				if id == "" {
					t.Fatal("missing request ID")
				}
				inv := waitInvocation(t, db, "request_id=?", id)
				var n int64
				if err := db.Table("logs").Where("request_id=?", id).Count(&n).Error; err != nil || n != 1 || int(inv.Attempts) != wantAttempts || inv.StatusCode != w.Code {
					t.Errorf("records=%d status=%d/%d attempts=%d expected=%d err=%v", n, inv.StatusCode, w.Code, inv.Attempts, wantAttempts, err)
				}
			}
			if mode == "denied" || mode == "stateful" {
				if w.Code < 400 || hits.Load() != 0 {
					t.Errorf("invalid fallback status=%d hits=%d", w.Code, hits.Load())
				}
				checkLog(w, 0)
				return
			}
			body, _ := sent.Load().(wireMap)
			if w.Code != 200 || hits.Load() != 1 || body["model"] != "test-model" || body["provider"] != nil || body["models"] != nil {
				t.Fatalf("fallback status=%d hits=%d sent=%v", w.Code, hits.Load(), body)
			}
			checkLog(w, 1)
			if mode == "stream" && (!reflect.DeepEqual(body["stream_options"], wireMap{"include_usage": true, "keep": true}) || !strings.Contains(w.Body.String(), "[DONE]")) {
				t.Errorf("stream_options changed: %v", body)
			}
			if mode == "tools" && !reflect.DeepEqual(body["tools"], req["tools"]) {
				t.Errorf("tool lost: %v", body)
			}
			second, _ := s.do(t, "POST", path, key, req)
			if second.Code != 429 || hits.Load() != 1 {
				t.Errorf("RPM not taken once per logical call: second=%d hits=%d", second.Code, hits.Load())
			}
			checkLog(second, 0)
		})
	}
}

func TestP02ResponseEffort(t *testing.T) {
	for _, native := range []bool{true, false} {
		t.Run(fmt.Sprint("native-", native), func(t *testing.T) {
			s, _ := setupRelayServer(t)
			up, last := captureUpstream(t, protocolChatOK)
			if native {
				up, last = captureResponsesUpstream(t, protocolResponseOK, "application/json")
				setupResponsesChannel(t, s, up.URL)
				testProfile(t, s, up.URL, responsesProfile("responses", "reasoning"))
			} else {
				setupChannelAndPrice(t, s, up.URL)
			}
			key, _ := seedUserWithCredit(t, s, "effort-regression@example.com", "10")
			for _, explicit := range []bool{false, true} {
				req := wireMap{"model": "test-model-high", "input": "go"}
				expected := "high"
				if explicit {
					expected = "low"
					req["reasoning"] = wireMap{"effort": expected}
				}
				w, _ := s.do(t, "POST", "/v1/responses", key, req)
				got := last.Load().(wireMap)
				if w.Code != 200 || got["model"] != "test-model" {
					t.Fatalf("suffix status=%d sent=%v", w.Code, got)
				}
				if native {
					if !reflect.DeepEqual(got["reasoning"], wireMap{"effort": expected}) || got["reasoning_effort"] != nil {
						t.Errorf("native effort changed: %v", got)
					}
				} else if got["reasoning_effort"] != expected || got["reasoning"] != nil {
					t.Errorf("chat effort changed: %v", got)
				}
			}
			if native {
				w, _ := s.do(t, "POST", "/v1/responses", key, wireMap{"model": "test-model-high", "input": "go", "reasoning": wireMap{"summary": "auto"}})
				if w.Code != 200 || !reflect.DeepEqual(last.Load().(wireMap)["reasoning"], wireMap{"summary": "auto", "effort": "high"}) {
					t.Errorf("lost summary or suffix: %d %v", w.Code, last.Load())
				}
			}
		})
	}
}

func TestP02AuthPrecedence(t *testing.T) {
	s, _ := setupRelayServer(t)
	var hits atomic.Int32
	key, _ := seedUserWithCredit(t, s, "auth-priority@example.com", "100")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if r.Header.Get("Authorization") != "Bearer sk-upstream-secret" || r.Header.Get("x-api-key") != "" || r.Header.Get("x-goog-api-key") != "" || r.URL.Query().Has("key") || bytes.Contains(data, []byte(key)) {
			t.Error("platform credential leaked to provider")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, protocolChatOK)
	}))
	defer up.Close()
	setupChannelAndPrice(t, s, up.URL)
	for _, endpoint := range []struct{ path, body string }{
		{"/v1/chat/completions", `{"model":"test-model","messages":[{"role":"user","content":"go"}]}`},
		{"/v1/responses", `{"model":"test-model","input":"go"}`},
		{"/v1/messages", `{"model":"test-model","max_tokens":20,"messages":[{"role":"user","content":"go"}]}`},
		{"/v1beta/models/test-model:generateContent", `{"contents":[{"role":"user","parts":[{"text":"go"}]}]}`},
	} {
		for i, auth := range []struct {
			a, x, g, q string
			status     int
		}{
			{"Bearer " + key, "bad", "bad", "bad", 200},
			{"Token " + key, "bad", "bad", "bad", 200},
			{"Bearer bad", key, key, key, 401},
			{"", key, "bad", "bad", 200},
			{"", "bad", key, key, 401},
			{"", "", key, "bad", 200},
			{"", "", "bad", key, 401},
			{"", "", "", key, 200},
		} {
			before := hits.Load()
			req := httptest.NewRequest("POST", endpoint.path+"?key="+url.QueryEscape(auth.q), strings.NewReader(endpoint.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", auth.a)
			req.Header.Set("x-api-key", auth.x)
			req.Header.Set("x-goog-api-key", auth.g)
			w := httptest.NewRecorder()
			s.engine.ServeHTTP(w, req)
			if w.Code != auth.status || w.Header().Get("X-Request-Id") == "" || (auth.status == 200 && hits.Load() != before+1) || (auth.status == 401 && hits.Load() != before) {
				t.Errorf("%s auth #%d status=%d hits=%d", endpoint.path, i, w.Code, hits.Load()-before)
			}
		}
	}
}
