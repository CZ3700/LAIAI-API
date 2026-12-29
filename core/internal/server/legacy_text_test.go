package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const historicalCounts = `"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}`

func TestE05LegacyTextChannels(t *testing.T) {
	for _, tc := range []struct{ converter, mapped, credential string }{
		{"openai_chat_to_wenxin_rpc", "ERNIE-3.5-8K", "local|demo"},
		{"openai_chat_to_zhipu_v3", "chatglm_std", "unit.demo"},
		{"openai_chat_to_palm_message", "chat-bison-001", "local-palm"},
	} {
		t.Run(tc.mapped, func(t *testing.T) {
			app, db := setupRelayServer(t)
			key, _ := seedUserWithCredit(t, app, "legacy@example.invalid", "500")
			var grants, calls atomic.Int32
			var failGrant, pauseAtGrant atomic.Bool
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" {
					t.Error("unexpected method")
				}
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/oauth/2.0/token" {
					grants.Add(1)
					if tc.mapped != "ERNIE-3.5-8K" || r.URL.RawQuery != "" || r.PostFormValue("client_id") != "local" ||
						r.PostFormValue("client_secret") != "demo" || r.PostFormValue("grant_type") != "client_credentials" || len(r.PostForm) != 3 {
						t.Error("unexpected exchange")
					}
					if failGrant.Load() {
						io.WriteString(w, `{"error":"internal-only"}`)
						return
					}
					if pauseAtGrant.Load() {
						result := db.Exec("UPDATE channels SET status=0 WHERE name='old-chat'")
						if result.Error != nil || result.RowsAffected != 1 {
							t.Error("fixture did not pause channel")
						}
					}
					io.WriteString(w, `{"access_token":"ticket-only","expires_in":3600}`)
					return
				}
				calls.Add(1)
				var body struct {
					Messages            []map[string]string
					Prompt              json.RawMessage
					Stream, Incremental bool
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error("upstream body")
				}
				expected := func(ms []map[string]string) {
					if len(ms) != 3 || ms[0]["role"] != "user" || ms[1]["role"] != "assistant" || ms[2]["role"] != "user" ||
						ms[0]["content"] != "初" || ms[1]["content"] != "答" || ms[2]["content"] != "末" {
						t.Error("history mismatch")
					}
				}
				switch tc.mapped {
				case "ERNIE-3.5-8K":
					expected(body.Messages)
					if r.URL.Path != "/rpc/2.0/ai_custom/v1/wenxinworkshop/chat/completions" || r.URL.Query().Get("access_token") != "ticket-only" ||
						r.Header.Get("Authorization") != "" {
						t.Error("unexpected wenxin target")
					}
					if body.Stream {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprint(w, "data: {\"id\":\"private-id\",\"sentence_id\":0,\"is_end\":false,\"result\":\"海\"}\n\n")
						w.(http.Flusher).Flush()
						fmt.Fprint(w, "data: "+`{"id":"private-id","sentence_id":1,"is_end":true,"result":"风",`+historicalCounts+"}\n\n")
					} else {
						io.WriteString(w, `{"id":"private-id","sentence_id":0,"is_end":true,"result":"海风",`+historicalCounts+"}")
					}
				case "chatglm_std":
					var items []map[string]string
					if json.Unmarshal(body.Prompt, &items) != nil {
						t.Error("zhipu prompt")
					}
					expected(items)
					if strings.Count(r.Header.Get("Authorization"), ".") != 2 || r.URL.RawQuery != "" {
						t.Error("zhipu auth")
					}
					if body.Incremental {
						if r.URL.Path != "/api/paas/v3/model-api/chatglm_std/sse-invoke" {
							t.Error("zhipu streaming endpoint")
						}
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprint(w, "event: add\ndata:海\n\nevent: add\ndata:风\n\nevent: finish\nmeta:"+`{"task_id":"private-id","task_status":"SUCCESS",`+historicalCounts+"}\n\n")
					} else {
						if r.URL.Path != "/api/paas/v3/model-api/chatglm_std/invoke" {
							t.Error("zhipu endpoint")
						}
						fmt.Fprint(w, `{"success":true,"code":200,"data":{"task_id":"private-id","task_status":"SUCCESS","choices":[{"role":"assistant","content":"海风"}],`+historicalCounts+"}}")
					}
				case "chat-bison-001":
					var p struct{ Messages []map[string]string }
					if json.Unmarshal(body.Prompt, &p) != nil || len(p.Messages) != 3 ||
						p.Messages[0]["author"] != "0" || p.Messages[1]["author"] != "1" || p.Messages[2]["author"] != "0" || p.Messages[2]["content"] != "末" {
						t.Error("PaLM authors")
					}
					if r.URL.Path != "/v1beta2/models/chat-bison-001:generateMessage" || r.URL.RawQuery != "" || r.Header.Get("x-goog-api-key") != "local-palm" {
						t.Error("PaLM target")
					}
					io.WriteString(w, `{"candidates":[{"author":"1","content":"海风"}]}`)
				}
			}))
			defer up.Close()
			channel := map[string]any{"provider": "advanced_custom", "name": "old-chat", "api_key": tc.credential, "converter": tc.converter,
				"base_url": up.URL, "models": []string{"public-chat"}, "model_mapping": map[string]string{"public-chat": tc.mapped}}
			create := func(want int) {
				w, _ := app.doAdmin(t, "POST", "/api/admin/channels", channel)
				if w.Code != want {
					t.Fatalf("create status %d want %d", w.Code, want)
				}
			}
			create(400)
			if err := db.Exec("INSERT INTO ext_settings(name,value) VALUES('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value").Error; err != nil {
				t.Fatal(err)
			}
			create(201)
			var id uint64
			if err := db.Raw("SELECT id FROM channels WHERE name='old-chat'").Scan(&id).Error; err != nil || id == 0 {
				t.Fatal("channel id")
			}
			path := fmt.Sprintf("/api/admin/channels/%d", id)
			for k, v := range map[string]any{"converter": "none", "base_url": up.URL + "/path", "proxy": "http://127.0.0.1:1",
				"model_sync_enabled": true, "upstream_path": "/chat", "param_override": `{"n":5}`, "header_override": `{"X-Fake":"other"}`} {
				if w, _ := app.doAdmin(t, "PUT", path, map[string]any{k: v}); w.Code != 400 {
					t.Errorf("accepted %s status %d", k, w.Code)
				}
			}
			if w, _ := app.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{"model": "public-chat", "input_usd_per_1m": "2", "output_usd_per_1m": "6"}); w.Code != 200 {
				t.Fatal("price")
			}
			const start = `{"model":"public-chat","messages":[{"role":"user","content":"初"},{"role":"assistant","content":"答"},{"role":"user","content":"末"}]`
			for _, extra := range []string{`,"tools":[{"type":"function","function":{"name":"f","parameters":{}}}]`, `,"n":2`, `,"response_format":{"type":"json_object"}`} {
				w, _ := mediaReq(app, "POST", appChatPath, key, start+extra+"}", nil)
				if w.Code != 400 {
					t.Errorf("unsupported preflight status=%d", w.Code)
				}
			}
			if grants.Load() != 0 || calls.Load() != 0 {
				t.Fatal("dispatched unsupported input")
			}
			for _, stream := range []bool{false, true} {
				w, _ := mediaReq(app, "POST", appChatPath, key, fmt.Sprintf("%s,\"stream\":%t}", start, stream), nil)
				body := w.Body.String()
				if w.Code != 200 || !strings.Contains(body, "海") || !strings.Contains(body, "风") || !strings.Contains(body, "public-chat") ||
					strings.Contains(body, "ticket-only") || strings.Contains(body, "private-id") || strings.Contains(body, tc.credential) || strings.Contains(body, tc.mapped) ||
					strings.Count(body, "[DONE]") != boolCount(stream) || strings.Count(body, `"finish_reason":"stop"`) != 1 {
					t.Errorf("stream=%v status=%d bytes=%d", stream, w.Code, len(body))
				}
				if tc.mapped != "chat-bison-001" {
					var n int
					if err := db.Raw(`SELECT count(*) FROM ledger_holds WHERE idempotency_key=? AND status=1 AND captured_amount=0.005`, "relay:"+w.Header().Get("X-Request-ID")).Scan(&n).Error; err != nil || n != 1 {
						t.Errorf("wrong debit stream=%v", stream)
					}
				}
			}
			if tc.mapped == "ERNIE-3.5-8K" {
				failGrant.Store(true)
				w, _ := mediaReq(app, "POST", appChatPath, key, start+"}", nil)
				if w.Code < 400 || strings.Contains(w.Body.String(), "internal-only") || grants.Load() != 3 {
					t.Error("exchange failure unaccounted")
				}
			} else if grants.Load() != 0 {
				t.Error("unexpected token request")
			}
			compat := fmt.Sprintf("/api/v1/channels/%d", id)
			for _, check := range []struct {
				method, path string
				input        map[string]any
			}{
				{"POST", "/api/v1/channels/probe-models", map[string]any{"channel_id": id}},
				{"POST", compat + "/test", map[string]any{"model": "public-chat"}},
				{"PUT", compat, map[string]any{"base_url": up.URL + "/other"}},
			} {
				w, _ := app.doAdmin(t, check.method, check.path, check.input)
				if w.Code != 400 {
					t.Errorf("compat operation %s %s status %d", check.method, check.path, w.Code)
				}
			}
			if tc.mapped == "ERNIE-3.5-8K" {
				failGrant.Store(false)
				pauseAtGrant.Store(true)
				w, _ := mediaReq(app, "POST", appChatPath, key, start+"}", nil)
				if w.Code != 503 || grants.Load() != 4 || calls.Load() != 2 {
					t.Errorf("pause at grant status=%d grants=%d calls=%d", w.Code, grants.Load(), calls.Load())
				}
				var active int
				if result := db.Raw("SELECT count(*) FROM ledger_holds WHERE status=0").Scan(&active); result.Error != nil || active != 0 {
					t.Errorf("active holds=%d", active)
				}
			}
			if calls.Load() != 2 {
				t.Errorf("upstream calls=%d", calls.Load())
			}
		})
	}
}

func boolCount(b bool) int {
	if b {
		return 1
	}
	return 0
}
