package server

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

const cloudChat = `{"model":"public-chat","max_tokens":128,"messages":[{"role":"system","content":"short"},{"role":"user","content":[{"type":"text","text":"before"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="}},{"type":"text","text":"after"}]},{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"check","arguments":"{\"value\":3}"}}]},{"role":"tool","tool_call_id":"call_1","content":"three"}],"tools":[{"type":"function","function":{"name":"check","description":"a check","parameters":{"type":"object","properties":{"value":{"type":"integer"}}}}}]}`

type cloudRig struct {
	s     *gin999
	key   string
	id    uint64
	hits  atomic.Int32
	reply func(*http.Request, wireMap) *http.Response
}

func cloudReply(req *http.Request, content string, b []byte) *http.Response {
	return &http.Response{StatusCode: 200, Status: "200 OK", Request: req, Header: http.Header{"Content-Type": {content}}, Body: io.NopCloser(bytes.NewReader(b)), ContentLength: int64(len(b))}
}
func newCloudRig(t *testing.T, provider, base, secret string) *cloudRig {
	t.Helper()
	return newMappedCloudRig(t, provider, base, secret, nil)
}
func newMappedCloudRig(t *testing.T, provider, base, secret string, mapping wireMap) *cloudRig {
	t.Helper()
	s, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "p11-test@example.com", "200")
	input := wireMap{"name": "p11-test", "provider": provider, "base_url": base, "api_key": secret, "models": []string{"public-chat"}}
	if mapping != nil {
		input["model_mapping"] = mapping
	}
	w, ch := s.doAdmin(t, "POST", "/api/admin/channels", input)
	if w.Code != 201 {
		t.Fatalf("create %s channel status=%d", provider, w.Code)
	}
	w, _ = s.doAdmin(t, "POST", "/api/admin/model-prices", wireMap{"model": "public-chat", "input_usd_per_1m": "2", "output_usd_per_1m": "6"})
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	f := &cloudRig{s: s, key: key, id: uint64(ch["id"].(float64))}
	client := *s.srv.relay.Client
	client.Transport = mediaRoundTrip(func(req *http.Request) (*http.Response, error) {
		f.hits.Add(1)
		defer req.Body.Close()
		var raw wireMap
		dec := json.NewDecoder(req.Body)
		dec.UseNumber()
		if dec.Decode(&raw) != nil {
			t.Error("bad wire body")
		}
		return f.reply(req, raw), nil
	})
	s.srv.relay.Client = &client
	return f
}
func (f *cloudRig) configure(t *testing.T, model string, cfg wireMap) {
	t.Helper()
	mapping, _ := json.Marshal(wireMap{"public-chat": model})
	if cfg == nil {
		cfg = wireMap{}
	}
	opts, _ := json.Marshal(cfg)
	if err := f.s.srv.db.Exec("UPDATE channels SET model_mapping=?,config_json=? WHERE id=?", string(mapping), string(opts), f.id).Error; err != nil {
		t.Fatal(err)
	}
	f.s.srv.relay.InvalidateCache(relay.KindAll, "")
}
func (f *cloudRig) call(t *testing.T, path, req string, want int) *httptest.ResponseRecorder {
	t.Helper()
	before := f.hits.Load()
	w := vendorRequest(t, f.s, path, f.key, req, nil)
	sent := int32(1)
	if want == 400 {
		sent = 0
	}
	if w.Code != want || f.hits.Load()-before != sent {
		t.Errorf("wanted status %d dispatched=%d got %d dispatched=%d body=%.160s", want, sent, w.Code, f.hits.Load()-before, w.Body.String())
	}
	return w
}

func TestP11Azure(t *testing.T) {
	const api = "/v1/chat/completions"
	f := newCloudRig(t, "azure", "https://tenant.example.invalid", "azure-test")
	f.configure(t, "physical", wireMap{"azure_api_version": "2024-10-21", "azure_deployments": wireMap{"physical": "deployment-02"}})
	check := func(deploy, version string) func(*http.Request, wireMap) *http.Response {
		return func(req *http.Request, body wireMap) *http.Response {
			url := "https://tenant.example.invalid/openai/deployments/" + deploy + "/chat/completions?api-version=" + version
			if req.URL.String() != url || req.Header.Get("api-key") != "azure-test" || req.Header.Get("Authorization") != "" || body["model"] != "physical" || body["tools"] == nil || !strings.Contains(fmt.Sprint(body["messages"]), "image_url") {
				t.Errorf("bad azure path/auth or payload: %s", req.URL)
			}
			return cloudReply(req, "application/json", []byte(aliasAnswer))
		}
	}
	f.reply = check("deployment-02", "2024-10-21")
	f.call(t, api, cloudChat, 200)
	f.reply = check("physical", relay.AzureAPIVersion)
	f.configure(t, "physical", nil)
	f.call(t, api, cloudChat, 200)
	for _, cfg := range []wireMap{
		{"azure_api_version": "2025-02-30"},
		{"azure_api_version": "2024-10-21&n=2"},
		{"azure_deployments": wireMap{"physical": "bad/name"}},
		{"azure_deployments": wireMap{"physical": ""}},
		{"cloud_capabilities": wireMap{"physical": []string{"image"}}},
	} {
		f.configure(t, "physical", cfg)
		f.call(t, api, cloudChat, 400)
	}
}

func checkP11ArkChat(t *testing.T) {
	f := newCloudRig(t, "volcengine", "https://ark.example.invalid/api/v3", "ark-test")
	for _, tc := range []struct{ model, path string }{{"ep-real", "/api/v3/chat/completions"}, {"bot-real", "/api/v3/bots/chat/completions"}} {
		f.configure(t, tc.model, nil)
		f.reply = func(req *http.Request, body wireMap) *http.Response {
			if req.URL.Path != tc.path || req.Header.Get("Authorization") != "Bearer ark-test" || req.Header.Get("api-key") != "" || body["model"] != tc.model || body["tools"] == nil || !strings.Contains(fmt.Sprint(body["messages"]), "image_url") {
				t.Errorf("bad Ark endpoint/auth or body %s", req.URL.Path)
			}
			return cloudReply(req, "application/json", []byte(aliasAnswer))
		}
		for _, path := range []string{"/api/v3/chat/completions", "/v1/chat/completions"} {
			f.call(t, path, cloudChat, 200)
		}
	}
	f.configure(t, "ep-no-tools", wireMap{"cloud_capabilities": wireMap{"ep-no-tools": []string{"image"}}})
	f.call(t, "/api/v3/chat/completions", cloudChat, 400)
}

func cloudServiceAccount(t *testing.T, tokenURL string) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})
	sa, _ := json.Marshal(wireMap{"project_id": "lab-vertex", "private_key": string(key), "token_uri": tokenURL, "client_email": "lab@example.invalid"})
	return "us-east5|" + string(sa)
}

func TestP11Vertex(t *testing.T) {
	var tokens atomic.Int32
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens.Add(1)
		if r.Method != "POST" || r.FormValue("assertion") == "" {
			t.Error("no assertion")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"test-only","expires_in":3600}`)
	}))
	defer issuer.Close()
	f := newCloudRig(t, "vertex", "https://vertex.example.invalid", cloudServiceAccount(t, issuer.URL))
	const api = "/v1/chat/completions"
	f.configure(t, "unknown-product", nil)
	f.reply = func(req *http.Request, body wireMap) *http.Response {
		return cloudReply(req, "application/json", []byte(gemOne))
	}
	f.call(t, api, cloudChat, 400)
	if tokens.Load() != 0 {
		t.Error("issued oauth call for unsupported model")
	}
	for _, tc := range []struct{ model, publisher, op, answer, indicator string }{
		{"claude-3-5-sonnet@20241022", "anthropic", "rawPredict", cacheAnswer, "tool_result"},
		{"gemini-2.5-pro", "google", "generateContent", gemOne, "functionResponse"},
	} {
		f.configure(t, tc.model, nil)
		f.reply = func(req *http.Request, body wireMap) *http.Response {
			path := "/v1/projects/lab-vertex/locations/us-east5/publishers/" + tc.publisher + "/models/" + tc.model + ":" + tc.op
			if req.URL.Path != path || req.Header.Get("Authorization") != "Bearer test-only" || body["model"] != nil || body["tools"] == nil || !strings.Contains(fmt.Sprint(body), tc.indicator) || !strings.Contains(fmt.Sprint(body), "image/png") {
				t.Errorf("bad Vertex %s endpoint/selector/auth or loss of ordered inputs", tc.publisher)
			}
			if tc.publisher == "anthropic" && body["anthropic_version"] != "vertex-2023-10-16" {
				t.Error("Claude version")
			}
			return cloudReply(req, "application/json", []byte(tc.answer))
		}
		f.call(t, api, cloudChat, 200)
		f.reply = func(req *http.Request, body wireMap) *http.Response {
			payload := anthropicSSEFixture
			if tc.publisher == "google" {
				payload = geminiSSEFixture
			}
			return cloudReply(req, "text/event-stream", []byte(payload))
		}
		w := f.call(t, api, `{"model":"public-chat","messages":[{"role":"user","content":"hello"}],"stream":true}`, 200)
		var id string
		var timestamp int64
		count := 0
		for line := range strings.SplitSeq(w.Body.String(), "\n") {
			data, ok := strings.CutPrefix(line, "data: ")
			if !ok || data == "[DONE]" {
				continue
			}
			var frame struct {
				ID, Model string
				Created   int64
			}
			if json.Unmarshal([]byte(data), &frame) != nil || frame.Model != "public-chat" || frame.ID == "" || frame.Created <= 0 {
				t.Fatalf("%s missing public identity", tc.publisher)
			}
			if count > 0 && (frame.ID != id || frame.Created != timestamp) {
				t.Fatal("stream identity changed")
			}
			id, timestamp = frame.ID, frame.Created
			count++
		}
		if count < 2 || !strings.HasSuffix(strings.TrimSpace(w.Body.String()), "data: [DONE]") {
			t.Fatalf("%s incomplete stream", tc.publisher)
		}
	}
}

func cloudAWSFrame(name, body string) []byte {
	var headers bytes.Buffer
	for _, item := range [][2]string{{":message-type", "event"}, {":event-type", name}, {":content-type", "application/json"}} {
		headers.WriteByte(byte(len(item[0])))
		headers.WriteString(item[0])
		headers.WriteByte(7)
		_ = binary.Write(&headers, binary.BigEndian, uint16(len(item[1])))
		headers.WriteString(item[1])
	}
	var frame bytes.Buffer
	_ = binary.Write(&frame, binary.BigEndian, uint32(16+headers.Len()+len(body)))
	_ = binary.Write(&frame, binary.BigEndian, uint32(headers.Len()))
	_ = binary.Write(&frame, binary.BigEndian, crc32.ChecksumIEEE(frame.Bytes()))
	frame.Write(headers.Bytes())
	frame.WriteString(body)
	_ = binary.Write(&frame, binary.BigEndian, crc32.ChecksumIEEE(frame.Bytes()))
	return frame.Bytes()
}

func TestP11Bedrock(t *testing.T) {
	model := "anthropic.claude-3-5-sonnet-20241022-v2:0"
	const api = "/v1/chat/completions"
	f := newCloudRig(t, "bedrock", "https://bedrock-runtime.us-east-1.amazonaws.com", "test-ak|test-sk|us-east-1|test-sts")
	f.configure(t, model, wireMap{"cloud_capabilities": wireMap{model: []string{"tools", "image", "stream"}}})
	const reply = `{"output":{"message":{"role":"assistant","content":[{"text":"plan"},{"toolUse":{"toolUseId":"call_2","name":"check","input":{"value":4}}}]}},"stopReason":"tool_use","usage":{"inputTokens":12,"outputTokens":2,"totalTokens":14}}`
	f.reply = func(req *http.Request, body wireMap) *http.Response {
		raw, _ := json.Marshal(body)
		wire := string(raw)
		if req.URL.Path != "/model/"+model+"/converse" || !strings.HasPrefix(req.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=test-ak/") || req.Header.Get("x-amz-security-token") != "test-sts" || req.Header.Get("api-key") != "" || body["model"] != nil {
			t.Error("bad bedrock URL or SigV4")
		}
		if !strings.Contains(wire, `"toolConfig"`) || !strings.Contains(wire, `"toolUse"`) || !strings.Contains(wire, `"toolResult"`) || !strings.Contains(wire, `"format":"png"`) || strings.Index(wire, "before") >= strings.Index(wire, `"image"`) || strings.Index(wire, `"image"`) >= strings.Index(wire, "after") {
			t.Error("tool result, image or order lost")
		}
		return cloudReply(req, "application/json", []byte(reply))
	}
	w := f.call(t, api, cloudChat, 200)
	for _, part := range []string{"plan", "call_2", "tool_calls", "public-chat", `\"value\":4`} {
		if !strings.Contains(w.Body.String(), part) {
			t.Errorf("missing %s", part)
		}
	}
	f.configure(t, model, wireMap{"cloud_capabilities": wireMap{model: []string{"image"}}})
	f.call(t, api, cloudChat, 400)
	f.configure(t, model, wireMap{"cloud_capabilities": wireMap{model: []string{"tools", "image", "stream"}}})
	stream := strings.Replace(cloudChat, "{", `{"stream":true,`, 1)
	var data bytes.Buffer
	for _, ev := range [][2]string{
		{"messageStart", `{"role":"assistant"}`},
		{"contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"plan"}}`},
		{"contentBlockStop", `{"contentBlockIndex":0}`},
		{"contentBlockStart", `{"contentBlockIndex":1,"start":{"toolUse":{"toolUseId":"call_2","name":"check"}}}`},
		{"contentBlockDelta", `{"contentBlockIndex":1,"delta":{"toolUse":{"input":"{\"value\":"}}}`},
		{"contentBlockDelta", `{"contentBlockIndex":1,"delta":{"toolUse":{"input":"4}"}}}`},
		{"contentBlockStop", `{"contentBlockIndex":1}`},
		{"messageStop", `{"stopReason":"tool_use"}`},
		{"metadata", `{"usage":{"inputTokens":12,"outputTokens":2,"totalTokens":14}}`},
	} {
		data.Write(cloudAWSFrame(ev[0], ev[1]))
	}
	f.reply = func(req *http.Request, body wireMap) *http.Response {
		if !strings.HasSuffix(req.URL.Path, "/converse-stream") {
			t.Error("wrong stream resource")
		}
		return cloudReply(req, "application/vnd.amazon.eventstream", data.Bytes())
	}
	w = f.call(t, api, stream, 200)
	for _, part := range []string{"plan", "call_2", "tool_calls", "public-chat", `"prompt_tokens":12`, "[DONE]"} {
		if !strings.Contains(w.Body.String(), part) {
			t.Errorf("stream missing %s", part)
		}
	}
}

func TestP09GeminiFunctionHistory(t *testing.T) {
	for _, provider := range []string{"gemini", "vertex"} {
		t.Run(provider, func(t *testing.T) {
			issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, `{"access_token":"test-only","expires_in":3600}`)
			}))
			defer issuer.Close()
			key := "google-test"
			if provider == "vertex" {
				key = cloudServiceAccount(t, issuer.URL)
			}
			f := newCloudRig(t, provider, "https://gemini.example.invalid", key)
			f.configure(t, "gemini-2.5-pro", nil)
			f.reply = func(req *http.Request, body wireMap) *http.Response {
				encoded, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				raw := string(encoded)
				for _, s := range []string{`"stopSequences":["END"]`, `"systemInstruction"`, `"text":"one"`, `"text":"two"`, `"functionResponse"`, `"id":"x"`, `"id":"y"`, `"value":9007199254740993`} {
					if !strings.Contains(raw, s) {
						t.Errorf("missing %s", s)
					}
				}
				if strings.Count(raw, `"id":"x"`) != 2 || strings.Count(raw, `"id":"y"`) != 2 || strings.Count(raw, `"functionResponse"`) != 2 || strings.Index(raw, `"content":"y-out"`) >= strings.Index(raw, `"content":"x-out"`) {
					t.Error("lost reversed response association")
				}
				return cloudReply(req, "application/json", []byte(gemOne))
			}
			const body = `{"model":"public-chat","stop":["END"],"messages":[{"role":"system","content":[{"type":"text","text":"one"},{"type":"text","text":"two"}]},{"role":"user","content":"read"},{"role":"assistant","tool_calls":[{"id":"x","type":"function","function":{"name":"check","arguments":"{\"value\":9007199254740993}"}},{"id":"y","type":"function","function":{"name":"check","arguments":"{}"}}]},{"role":"tool","tool_call_id":"y","content":"y-out"},{"role":"tool","tool_call_id":"x","content":"x-out"}]}`
			f.call(t, "/v1/chat/completions", body, 200)
			f.call(t, "/v1/chat/completions", strings.Replace(body, `"content":"read"`, `"content":[{"type":"text","text":"read"},{"type":"image_url","image_url":{"url":"https://example.invalid/remote.png"}}]`, 1), 400)
			f.call(t, "/v1/chat/completions", strings.Replace(body, `"tool_call_id":"x"`, `"tool_call_id":"unrelated"`, 1), 400)
		})
	}
}

func TestP11IncompatibleBeforeFunding(t *testing.T) {
	model := "anthropic.claude-3-5-sonnet-20241022-v2:0"
	f := newCloudRig(t, "bedrock", "https://bedrock-runtime.us-east-1.amazonaws.com", "test-ak|test-sk|us-east-1")
	f.configure(t, model, wireMap{"cloud_capabilities": wireMap{model: []string{"tools", "image"}}})
	f.reply = func(req *http.Request, body wireMap) *http.Response {
		return cloudReply(req, "application/json", []byte(`{"error":"unexpected dispatch"}`))
	}
	for _, s := range []string{
		strings.Replace(cloudChat, "{", `{"n":2,`, 1),
		strings.Replace(cloudChat, "{", `{"response_format":{"type":"json_object"},`, 1),
		strings.Replace(cloudChat, "{", `{"tool_choice":"none",`, 1),
		strings.ReplaceAll(cloudChat, `"check"`, `"bad space"`),
		strings.Replace(cloudChat, "image/png", "image/abc", 1),
	} {
		f.call(t, "/v1/chat/completions", s, 400)
	}
	var n int64
	if err := f.s.srv.db.Table("ledger_holds").Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("unexpected funding %d %v", n, err)
	}
}

func TestP11CloudControlsBeforeFunding(t *testing.T) {
	const chat = "/v1/chat/completions"
	const messages = `"model":"public-chat","messages":[{"role":"user","content":"hello"}]`
	noSend := func(t *testing.T, f *cloudRig, path, body string) {
		t.Helper()
		var before, after int64
		db := f.s.srv.db
		if err := db.Table("ledger_holds").Count(&before).Error; err != nil {
			t.Fatal(err)
		}
		w := f.call(t, path, body, 400)
		if err := db.Table("ledger_holds").Count(&after).Error; err != nil || before != after || w.Header().Get("X-Request-Id") == "" {
			t.Fatalf("request identity or funding changed, holds %d -> %d, err=%v", before, after, err)
		}
	}
	t.Run("responses to converse", func(t *testing.T) {
		f := newCloudRig(t, "bedrock", "https://bedrock.example.invalid", "synthetic-ak|synthetic-sk|us-east-1")
		f.configure(t, "anthropic.claude-3-5-sonnet-20241022-v2:0", nil)
		f.reply = func(req *http.Request, _ wireMap) *http.Response {
			return cloudReply(req, "application/json", []byte(`{"output":{"message":{"role":"assistant","content":[{"text":"ok"}]}},"stopReason":"end_turn","usage":{"inputTokens":3,"outputTokens":2,"totalTokens":5}}`))
		}
		for _, fields := range []string{`"reasoning":{"effort":"high"}`, `"text":{"format":{"type":"json_object"}}`} {
			noSend(t, f, "/v1/responses", `{"model":"public-chat","input":"hello",`+fields+"}")
		}
		f.call(t, "/v1/responses", `{"model":"public-chat","input":"hello","text":{"format":{"type":"text"}}}`, 200)
	})
	t.Run("vertex claude choices", func(t *testing.T) {
		var issued atomic.Int32
		token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			issued.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"local-only","expires_in":3600}`)
		}))
		defer token.Close()
		f := newCloudRig(t, "vertex", "https://vertex.example.invalid", cloudServiceAccount(t, token.URL))
		f.configure(t, "claude-3-5-sonnet@20241022", nil)
		f.reply = func(req *http.Request, _ wireMap) *http.Response {
			return cloudReply(req, "application/json", []byte(cacheAnswer))
		}
		noSend(t, f, chat, "{"+messages+`,"n":2}`)
		if issued.Load() != 0 {
			t.Fatalf("credential exchange before validation: %d", issued.Load())
		}
	})
	t.Run("azure text only", func(t *testing.T) {
		f := newCloudRig(t, "azure", "https://tenant.example.invalid", "synthetic-azure")
		f.configure(t, "physical", wireMap{"cloud_capabilities": wireMap{"physical": []string{}}})
		f.reply = func(req *http.Request, _ wireMap) *http.Response {
			return cloudReply(req, "application/json", []byte(aliasAnswer))
		}
		f.call(t, chat, "{"+messages+"}", 200)
		for _, extra := range []string{`"functions":[{"name":"check","parameters":{"type":"object"}}],"function_call":"auto"`, `"reasoning_effort":"high"`, `"web_search_options":{}`, `"logprobs":true`, `"n":2`, `"response_format":{"type":"json_object"}`} {
			noSend(t, f, chat, "{"+messages+","+extra+"}")
		}
		noSend(t, f, "/v1/responses", `{"model":"public-chat","input":"hi","text":{"format":{"type":"json_object"}}}`)
		f.configure(t, "physical", wireMap{"cloud_capabilities": wireMap{"physical": []string{"tools", "reasoning_effort", "web_search_options", "json_object"}}})
		f.call(t, chat, "{"+messages+`,"web_search_options":{},"reasoning_effort":"medium"}`, 200)
	})
}
