package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestP11CloudKeyAdmission(t *testing.T) {
	srv, _ := setupRelayServer(t)
	for i, p := range []struct{ provider, base string }{
		{"vertex_express", "https://aiplatform.googleapis.com"},
		{"bedrock_bearer", "https://bedrock-runtime.eu-west-1.amazonaws.com"},
		{"dify_chat", "https://api.dify.ai"},
		{"coze_chat", "https://api.coze.com/v3"},
	} {
		makeChannel := func(tweak wireMap) (int, wireMap) {
			input := wireMap{"name": fmt.Sprintf("test-cloud-%d", i), "provider": p.provider, "base_url": p.base, "models": []string{"public-chat"}, "api_key": "fixture-only"}
			if p.provider == relay.ProviderCozeChat {
				input["model_mapping"] = wireMap{"public-chat": cozeFixtureBot}
			}
			for k, v := range tweak {
				input[k] = v
			}
			w, out := srv.doAdmin(t, "POST", "/api/admin/channels", input)
			return w.Code, out
		}
		invalid := []wireMap{
			{"model_sync_enabled": true},
			{"base_url": "https://elsewhere.invalid"},
			{"base_url": p.base + "/changed"},
			{"base_url": p.base + "?v=1"},
			{"converter": "none"},
			{"upstream_path": "/override"},
			{"header_override": `{"X-Override":"changed"}`},
			{"api_key": "fixture|secret|us-east-1"},
		}
		if relay.AppChatProvider(p.provider) {
			invalid = append(invalid, wireMap{"param_override": `{"user":"not-a-session"}`})
		}
		for _, change := range invalid {
			if status, _ := makeChannel(change); status != 400 {
				t.Errorf("accepted invalid %s configuration %d", p.provider, status)
			}
		}
		status, ch := makeChannel(nil)
		if status != 201 {
			t.Fatalf("create %s: %d", p.provider, status)
		}
		if w, _ := srv.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%v/credentials", ch["id"]), wireMap{"api_key": "wrong|credential|shape"}); w.Code != 400 {
			t.Fatalf("accepted compound credential for %s: %d", p.provider, w.Code)
		}
		for _, change := range invalid {
			w, _ := srv.doAdmin(t, "PUT", fmt.Sprintf("/api/admin/channels/%v", ch["id"]), change)
			if w.Code != 400 {
				t.Errorf("accepted %s update status=%d", p.provider, w.Code)
			}
		}
	}
}

func TestP11CloudKeyLease(t *testing.T) {
	for _, tc := range []struct{ provider, base, model string }{
		{"vertex_express", "https://aiplatform.googleapis.com", "gemini-2.5-flash"},
		{"bedrock_bearer", "https://bedrock-runtime.us-east-1.amazonaws.com", "amazon.nova-lite-v1:0"},
		{"dify_chat", "https://api.dify.ai/v1", "fixture-app"},
		{"coze_chat", "https://api.coze.cn", cozeFixtureBot},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			var mapping wireMap
			if tc.provider == relay.ProviderCozeChat {
				mapping = wireMap{"public-chat": tc.model}
			}
			f := newMappedCloudRig(t, tc.provider, tc.base, "fixture-old", mapping)
			installAdapterAndLeaseTables(t, f.s.srv.db)
			f.configure(t, tc.model, nil)
			var key relay.ChannelCredential
			if err := f.s.srv.db.Where("channel_id=?", f.id).Take(&key).Error; err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("/api/admin/channels/%d/credential-leases", f.id)
			change := func(action string, ver int, data wireMap, want int) {
				t.Helper()
				data["credential_id"] = key.ID
				if ver > 0 {
					data["version"] = ver
				}
				w, _ := f.s.doAdmin(t, "POST", path+action, data)
				if w.Code != want || strings.Contains(w.Body.String(), "fixture-") {
					t.Fatalf("lease %s got status %d", action, w.Code)
				}
			}
			change("", 0, wireMap{"kind": "api_key", "project": "cloud", "account": "demo"}, 201)
			change("/test", 1, wireMap{}, 200)
			if f.hits.Load() != 0 {
				t.Fatal("local check called upstream")
			}
			const api = "/v1/chat/completions"
			const req = `{"model":"public-chat","messages":[{"role":"user","content":"hello"}]}`
			check := func(value string) {
				t.Helper()
				f.reply = func(r *http.Request, _ wireMap) *http.Response {
					if tc.provider == "vertex_express" {
						if r.Header.Get("X-Goog-Api-Key") != value {
							t.Error("wrong Express lease")
						}
						return cloudReply(r, "application/json", []byte(gemOne))
					}
					if r.Header.Get("Authorization") != "Bearer "+value {
						t.Errorf("wrong bearer lease for %s", tc.provider)
					}
					if tc.provider == "dify_chat" {
						return cloudReply(r, "application/json", []byte(difyAnswer))
					}
					if tc.provider == relay.ProviderCozeChat {
						return cloudReply(r, "text/event-stream", []byte(cozeSuccess))
					}
					return cloudReply(r, "application/json", []byte(`{"output":{"message":{"role":"assistant","content":[{"text":"ok"}]}},"stopReason":"end_turn","usage":{"inputTokens":11,"outputTokens":1,"totalTokens":12}}`))
				}
				f.call(t, api, req, 200)
			}
			check("fixture-old")
			invalid, _ := f.s.doAdmin(t, "POST", path+"/rotate", wireMap{"credential_id": key.ID, "version": 1, "api_key": "region|fixture-invalid", "overlap_seconds": 60})
			if invalid.Code < 400 || invalid.Code >= 500 || strings.Contains(invalid.Body.String(), "fixture-invalid") {
				t.Fatalf("wrong credential shape: %d", invalid.Code)
			}
			check("fixture-old")
			change("/rotate", 1, wireMap{"api_key": "fixture-next", "overlap_seconds": 60}, 200)
			check("fixture-next")
			change("/rollback", 2, wireMap{}, 200)
			check("fixture-old")
			change("/revoke", 3, wireMap{}, 200)
			before := f.hits.Load()
			w := vendorRequest(t, f.s, api, f.key, req, nil)
			if w.Code == 200 || before != f.hits.Load() {
				t.Fatal("sent after revocation")
			}
		})
	}
}

func TestP11CloudKeyWire(t *testing.T) {
	const api = "/v1/chat/completions"
	const key = "fixture-standalone-only"
	const stream = `{"model":"public-chat","messages":[{"role":"user","content":"hello"}],"stream":true}`
	for _, p := range []struct{ provider, base, model string }{
		{"vertex_express", "https://aiplatform.googleapis.com", "gemini-2.5-flash"},
		{"bedrock_bearer", "https://bedrock-runtime.us-east-1.amazonaws.com", "amazon.nova-lite-v1:0"},
	} {
		t.Run(p.provider, func(t *testing.T) {
			f := newCloudRig(t, p.provider, p.base, key)
			vertex := p.provider == "vertex_express"
			f.reply = func(req *http.Request, _ wireMap) *http.Response {
				t.Error("dispatched unsupported call")
				return cloudReply(req, "application/json", []byte("{}"))
			}
			if vertex {
				f.configure(t, "claude-3-5-sonnet@20241022", nil)
				f.call(t, api, cloudChat, 400)
			}
			f.configure(t, p.model, wireMap{"cloud_capabilities": wireMap{p.model: []string{}}})
			f.call(t, api, stream, 400)
			f.configure(t, p.model, wireMap{"cloud_capabilities": wireMap{p.model: []string{"stream", "tools", "image"}}})
			for _, body := range []string{cloudChat, stream} {
				streaming := body == stream
				f.reply = func(req *http.Request, raw wireMap) *http.Response {
					encoded, _ := json.Marshal(raw)
					if strings.Contains(string(encoded), key) || strings.Contains(req.URL.String(), key) || req.URL.Scheme+"://"+req.URL.Host != p.base || raw["model"] != nil {
						t.Error("unexpected cloud target or authentication")
					}
					if vertex {
						if req.Header.Get("X-Goog-Api-Key") != key || req.Header.Get("Authorization") != "" || !strings.HasPrefix(req.URL.Path, "/v1/publishers/google/models/"+p.model+":") || raw["contents"] == nil {
							t.Error("unexpected Express request")
						}
						if streaming {
							return cloudReply(req, "text/event-stream", []byte(geminiSSEFixture))
						}
						if !bytes.Contains(encoded, []byte("functionResponse")) {
							t.Error("tool history lost")
						}
						return cloudReply(req, "application/json", []byte(gemOne))
					}
					if req.Header.Get("Authorization") != "Bearer "+key || req.Header.Get("X-Amz-Date") != "" || !strings.HasPrefix(req.URL.Path, "/model/"+p.model+"/converse") || raw["messages"] == nil {
						t.Error("unexpected Converse request")
					}
					if !streaming {
						if !bytes.Contains(encoded, []byte("toolResult")) {
							t.Error("tool history lost")
						}
						return cloudReply(req, "application/json", []byte(`{"output":{"message":{"role":"assistant","content":[{"text":"ok"}]}},"stopReason":"end_turn","usage":{"inputTokens":11,"outputTokens":1,"totalTokens":12}}`))
					}
					var out bytes.Buffer
					for _, pair := range [][2]string{
						{"messageStart", `{"role":"assistant"}`},
						{"contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"ok"}}`},
						{"contentBlockStop", `{"contentBlockIndex":0}`},
						{"messageStop", `{"stopReason":"end_turn"}`},
						{"metadata", `{"usage":{"inputTokens":11,"outputTokens":1,"totalTokens":12}}`},
					} {
						out.Write(cloudAWSFrame(pair[0], pair[1]))
					}
					return cloudReply(req, "application/vnd.amazon.eventstream", out.Bytes())
				}
				w := f.call(t, api, body, 200)
				got := w.Body.String()
				if !strings.Contains(got, "public-chat") || strings.Contains(got, key) || strings.Contains(got, p.model) || !strings.Contains(got, `"usage"`) || streaming != (strings.Count(got, "[DONE]") == 1) || !streaming && !strings.Contains(got, "ok") {
					t.Errorf("wrong cloud projection %.129s", got)
				}
			}
		})
	}
}
