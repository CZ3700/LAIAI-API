package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
)

const gemSigned = `{
 "systemInstruction":{"parts":[{"text":"keep order"}]},
 "contents":[
  {"role":"user","parts":[{"text":"read both"}]},
  {"role":"model","parts":[{"functionCall":{"id":"call-a","name":"read","args":{"x":1}},"thoughtSignature":"c2lnLWE="},{"functionCall":{"id":"call-b","name":"read","args":{"x":2}}}]},
  {"role":"user","parts":[{"functionResponse":{"id":"call-b","name":"read","response":{"v":2}}},{"functionResponse":{"id":"call-a","name":"read","response":{"v":1}}}]}
 ],
 "tools":[{"functionDeclarations":[{"name":"read","parameters":{"type":"OBJECT","properties":{"x":{"type":"INTEGER"}}}}]}],
 "toolConfig":{"functionCallingConfig":{"mode":"AUTO"}},
 "generationConfig":{"candidateCount":2,"maxOutputTokens":32,"thinkingConfig":{"includeThoughts":true}}
}`
const gemUsage = `"usageMetadata":{"promptTokenCount":21,"candidatesTokenCount":5,"thoughtsTokenCount":3,"cachedContentTokenCount":2,"totalTokenCount":29}`
const gemChoices = `{"responseId":"resp_X","modelVersion":"deployment-g","candidates":[{"index":1,"content":{"role":"model","parts":[{"text":"first","thought":true,"thoughtSignature":"Zmlyc3Q="},{"text":"one"}]},"finishReason":"STOP"},{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"next","name":"read","args":{"x":3}},"thoughtSignature":"bmV4dA=="}]},"finishReason":"STOP"}],` + gemUsage + `}`
const gemPlain = `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
const gemOne = `{"responseId":"resp_X","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],` + gemUsage + `}`

func TestP09GenerateContent(t *testing.T) {
	s, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "gem-generation@example.com", "35")
	var hits atomic.Int32
	var want wireMap
	if err := json.Unmarshal([]byte(gemSigned), &want); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		version := "v1"
		if n > 2 {
			version = "v1beta"
		}
		action := "generateContent"
		if n%2 == 0 {
			action = "streamGenerateContent"
		}
		var got wireMap
		if r.URL.Path != "/"+version+"/models/deployment-g:"+action || r.Header.Get("x-goog-api-key") != "synthetic-upstream" || r.Header.Get("Authorization") != "" || r.URL.Query().Has("key") || r.Header.Get("Cookie") != "" || json.NewDecoder(r.Body).Decode(&got) != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("lost a part, identity or version on request %d path %s", n, r.URL.Path)
		}
		if n%2 == 0 {
			if r.URL.Query().Get("alt") != "sse" {
				t.Error("SSE")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data:%s\r\n\r\n", gemChoices)
		} else {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, gemChoices)
		}
	}))
	defer up.Close()
	id := vendorChannel(t, s, "gemini", "g-public", up.URL+"/v1beta")
	if err := db.Exec(`UPDATE channels SET model_mapping='{"g-public":"deployment-g"}' WHERE id=?`, id).Error; err != nil {
		t.Fatal(err)
	}
	for _, ver := range []string{"v1", "v1beta"} {
		for _, act := range []string{"generateContent", "streamGenerateContent?alt=sse"} {
			path := "/" + ver + "/models/g-public:" + act
			w := vendorRequest(t, s, path, "", gemSigned, map[string]string{"x-goog-api-key": key, "Cookie": "external=secret"})
			var out wireMap
			data := strings.TrimSpace(strings.TrimPrefix(w.Body.String(), "data:"))
			if w.Code != 200 || json.Unmarshal([]byte(data), &out) != nil || out["modelVersion"] != "g-public" || !strings.Contains(data, "Zmlyc3Q=") || !strings.Contains(data, "bmV4dA==") || strings.Contains(data, "deployment-g") {
				t.Errorf("%s status=%d lost candidate metadata: %.220s", path, w.Code, data)
				continue
			}
			var expected wireMap
			if json.Unmarshal([]byte(gemChoices), &expected) != nil || !reflect.DeepEqual(out["candidates"], expected["candidates"]) || !reflect.DeepEqual(out["usageMetadata"], expected["usageMetadata"]) {
				t.Error("candidate or usage mutation")
			}
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			if inv.PromptTokens != 21 || inv.CompletionTokens != 8 || inv.Protocol != "gemini" || inv.Status != "success" {
				t.Errorf("usage %d/%d status %s", inv.PromptTokens, inv.CompletionTokens, inv.Status)
			}
		}
	}
	for _, body := range []string{strings.Replace(gemSigned, "call-b", "call-x", 1), strings.Replace(gemSigned, "call-a", "call-b", 1), strings.Replace(gemSigned, "candidateCount\":2", "candidateCount\":999", 1), strings.Replace(gemSigned, "c2lnLWE=", "", 1)} {
		if w := vendorRequest(t, s, "/v1beta/models/g-public:generateContent", key, body, nil); w.Code != 400 {
			t.Errorf("unsafe request status=%d", w.Code)
		}
	}
	if hits.Load() != 4 {
		t.Errorf("wrong number of outbound calls: %d", hits.Load())
	}
}

func TestP09GeminiTerminal(t *testing.T) {
	for _, op := range []string{"generateContent", "streamGenerateContent"} {
		for _, tc := range []struct {
			name, data string
			blocked    bool
		}{
			{"no candidate", `{"candidates":[]}`, false},
			{"second absent", gemOne, false},
			{"duplicate", strings.Replace(gemChoices, `"index":1`, `"index":0`, 1), false},
			{"missing finish", strings.Replace(gemChoices, `,"finishReason":"STOP"`, "", 1), false},
			{"count mismatch", strings.Replace(gemChoices, `"totalTokenCount":29`, `"totalTokenCount":5`, 1), false},
			{"safety", `{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":0,"totalTokenCount":2}}`, true},
			{"disguised", `{"error":{"message":"raw_private_message"}}`, false},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				s, db := setupRelayServer(t)
				key, _ := seedUserWithCredit(t, s, "gem-term@example.com", "25")
				var count atomic.Int32
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					count.Add(1)
					if strings.Contains(r.URL.Path, "streamGenerateContent") {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprintf(w, "data:%s\n\n", tc.data)
					} else {
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, tc.data)
					}
				}))
				defer up.Close()
				vendorChannel(t, s, "gemini", "g-model", up.URL+"/v1beta")

				w := vendorRequest(t, s, "/v1beta/models/g-model:"+op, key, gemSigned, nil)
				inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
				if tc.blocked {
					if w.Code != 200 || !strings.Contains(w.Body.String(), `"blockReason":"SAFETY"`) || inv.FinishReason != "content_filter" || inv.CompletionTokens != 0 {
						t.Errorf("%s blocked: HTTP %d finish=%s", op, w.Code, inv.FinishReason)
					}
				} else if count.Load() != 1 || w.Code != 502 && (op != "streamGenerateContent" || w.Code != 200) || inv.Status == "success" || strings.Contains(w.Body.String(), "raw_private_message") || w.Code == 200 && !strings.Contains(w.Body.String(), `"error"`) {
					t.Errorf("%s/%s status %d %s", op, tc.name, w.Code, inv.Status)
				}
			})
		}
	}
}

func TestP09SharedInflight(t *testing.T) {
	for _, order := range [][2]string{{"v1", "v1beta"}, {"v1beta", "v1"}} {
		t.Run(order[0], func(t *testing.T) {
			s, db := setupRelayServer(t)
			key, _ := seedUserWithCredit(t, s, "gem-lock@example.com", "20")
			first, release := make(chan struct{}), make(chan struct{})
			free := sync.OnceFunc(func() { close(release) })
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					close(first)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, gemOne)
			}))
			defer up.Close()
			defer free()
			vendorChannel(t, s, "gemini", "g-model", up.URL+"/v1beta")
			engine, server := NewWithServer(db, Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Keyring: testKeyring(t), MaxInflightRequests: 1})
			a := &gin999{engine: engine, srv: server}
			do := func(ver string) int {
				return vendorRequest(t, a, "/"+ver+"/models/g-model:generateContent", key, gemPlain, nil).Code
			}
			done := make(chan int, 1)
			go func() { done <- do(order[0]) }()
			select {
			case <-first:
			case c := <-done:
				t.Fatalf("first %d", c)
			case <-time.After(5 * time.Second):
				t.Fatal("not dispatched")
			}
			if r := do(order[1]); r != 429 || calls.Load() != 1 {
				t.Errorf("inflight %d calls %d", r, calls.Load())
			}
			free()
			if r := <-done; r != 200 {
				t.Errorf("first %d", r)
			}
			if r := do(order[1]); r != 200 || calls.Load() != 2 {
				t.Errorf("leak status %d calls %d", r, calls.Load())
			}
		})
	}
}

func TestP09CountOnly(t *testing.T) {
	s, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "gem-count@example.com", "20")
	var counts atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data wireMap
		if !strings.HasSuffix(r.URL.Path, "/models/g-model:countTokens") || r.Header.Get("x-goog-api-key") != "synthetic-upstream" || json.NewDecoder(r.Body).Decode(&data) != nil || data["contents"] == nil {
			t.Errorf("generation path or payload: %s", r.URL.Path)
		}
		counts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"totalTokens":197,"private":"opaque"}`)
	}))
	defer up.Close()
	id := vendorChannel(t, s, "gemini", "g-model", up.URL+"/v1beta")
	s.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	for _, v := range []string{"v1", "v1beta"} {
		path := "/" + v + "/models/g-model:countTokens"
		if w := vendorRequest(t, s, path, key, gemPlain, nil); w.Code != 400 {
			t.Error("unverified counter")
		}
		p := vendorProfile("gemini", "g-model", "gemini.count_tokens", v)
		w, _ := s.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%d/protocols/probe", id), wireMap{"model": "g-model", "profile": p})
		if w.Code != 200 {
			t.Fatalf("%s probe %d %s", v, w.Code, w.Body)
		}
		if w := vendorRequest(t, s, path, key, gemPlain, nil); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"totalTokens":197}` {
			t.Errorf("count status %d %s", w.Code, w.Body)
		}
	}
	if w := vendorRequest(t, s, "/v1/models/g-model:countTokens", key, gemPlain, nil); w.Code != 200 {
		t.Error("second version displaced the first")
	}
	if counts.Load() != 5 {
		t.Errorf("count calls %d", counts.Load())
	}
}

const interactionSteps = `"steps":[{"type":"thought","signature":"dGhvdWdodA==","summary":[{"type":"text","text":"consider"}]},{"type":"model_output","content":[{"type":"text","text":"ok"}]}]`
const interactionUsage = `"usage":{"total_input_tokens":11,"total_output_tokens":7,"total_thought_tokens":2,"total_tokens":20}`

func TestP09Interactions(t *testing.T) {
	a, b, _ := protocolNodes(t)
	key, org := seedUserWithCredit(t, a, "g-state@example.com", "20")
	stranger, _ := seedUserWithCredit(t, a, "g-other@example.com", "20")
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		var in wireMap
		if r.URL.Path != "/v1beta/interactions" || r.Header.Get("x-goog-api-key") != "synthetic-upstream" || json.NewDecoder(r.Body).Decode(&in) != nil || in["model"] != "g-physical" || in["store"] != true || in["contents"] != nil || in["input"] == nil {
			t.Error("wrong Interactions dispatch")
		}
		if n == 2 && in["previous_interaction_id"] != "v1_google_a" {
			t.Error("missing original continuation")
		}
		id := "v1_google_a"
		if n == 2 {
			id = "v1_google_b"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":%q,"status":"completed","model":"g-physical",%s,%s}`, id, interactionSteps, interactionUsage)
	}))
	defer up.Close()
	id := vendorChannel(t, a, "gemini", "g-public", up.URL+"/v1beta")
	if err := a.srv.db.Exec(`UPDATE channels SET model_mapping='{"g-public":"g-physical"}' WHERE id=?`, id).Error; err != nil {
		t.Fatal(err)
	}
	p := vendorProfile("gemini", "g-physical", "interactions", "v1beta")
	p["store_orgs"] = []uint64{uint64(org)}
	p["retention_seconds"] = 300
	p["features"].(wireMap)["store"] = wireMap{"level": "native"}
	p["features"].(wireMap)["previous_interaction_id"] = wireMap{"level": "native"}
	testProfile(t, a, up.URL+"/v1beta", p)
	first := wireMap{"model": "g-public", "input": "say hello", "store": true}
	w := vendorRequest(t, a, "/v1beta/interactions", key, first, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "dGhvdWdodA==") || !strings.Contains(w.Body.String(), "v1_google_a") || strings.Contains(w.Body.String(), "thoughtSignature") || strings.Contains(w.Body.String(), "g-physical") {
		t.Fatalf("first interaction %d %.300s", w.Code, w.Body.String())
	}
	inv := waitInvocation(t, a.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
	if inv.PromptTokens != 11 || inv.CompletionTokens != 9 {
		t.Errorf("usage %d/%d", inv.PromptTokens, inv.CompletionTokens)
	}
	follow := wireMap{"model": "g-public", "input": "go on", "store": true, "previous_interaction_id": "v1_google_a"}
	for _, tc := range []struct {
		path, k string
		code    int
	}{{"/v1beta/interactions", stranger, 404}, {"/v1/interactions", key, 404}, {"/v1beta/interactions", key, 200}} {
		w = vendorRequest(t, b, tc.path, tc.k, follow, nil)
		if w.Code != tc.code {
			t.Errorf("continue %s=%d expected %d %.200s", tc.path, w.Code, tc.code, w.Body.String())
		}
	}
	// An identical spelling must not authorize a Responses continuation.
	r, _ := a.do(t, "POST", "/v1/responses", key, wireMap{"model": "g-public", "input": "wrong", "previous_response_id": "v1_google_a"})
	if r.Code == 200 {
		t.Fatal("escaped protocol scope")
	}
	if err := a.srv.db.Exec(`UPDATE channels SET model_mapping='{"g-public":"g-other"}' WHERE id=?`, id).Error; err != nil {
		t.Fatal(err)
	}
	w = vendorRequest(t, b, "/v1beta/interactions", key, follow, nil)
	if w.Code != 404 || hits.Load() != 2 {
		t.Errorf("binding survived alias drift: status=%d calls=%d", w.Code, hits.Load())
	}
}

func TestP09NoLossyBridge(t *testing.T) {
	s, _ := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "gem-bridge@example.com", "20")
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"msg","model":"test-model","choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":6,"completion_tokens":9,"completion_tokens_details":{"reasoning_tokens":4},"total_tokens":15}}`)
	}))
	defer up.Close()
	setupChannelAndPrice(t, s, up.URL)
	path := "/v1beta/models/test-model:generateContent"
	for _, req := range []string{gemSigned, strings.Replace(gemPlain, `"text":"hello"`, `"text":"hello","thoughtSignature":"c2ln"`, 1), strings.Replace(gemPlain, "{", `{"cachedContent":"cachedContents/notGranted",`, 1), strings.Replace(gemPlain, "{", `{"generationConfig":{"candidateCount":2},`, 1)} {
		if w := vendorRequest(t, s, path, key, req, nil); w.Code != 400 {
			t.Errorf("lost field with status %d", w.Code)
		}
	}
	w := vendorRequest(t, s, path, key, gemPlain, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"candidatesTokenCount":5`) || !strings.Contains(w.Body.String(), `"thoughtsTokenCount":4`) || !strings.Contains(w.Body.String(), `"totalTokenCount":15`) || hits.Load() != 1 {
		t.Errorf("bridge counters HTTP %d hits=%d %.330s", w.Code, hits.Load(), w.Body.String())
	}
}

func TestP09ToolBridge(t *testing.T) {
	s, db := setupRelayServer(t)
	key, _ := seedUserWithCredit(t, s, "gem-tool@example.com", "20")
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var in struct {
			Messages []struct {
				Role      string `json:"role"`
				ID        string `json:"tool_call_id"`
				ToolCalls []struct {
					ID string `json:"id"`
				} `json:"tool_calls"`
			} `json:"messages"`
			Tools  []wireMap `json:"tools"`
			Choice string    `json:"tool_choice"`
			Stream bool      `json:"stream"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Messages) != 5 || in.Messages[3].ID != "call-b" || in.Messages[3].Role != "tool" || in.Messages[4].ID != "call-a" || len(in.Messages[2].ToolCalls) != 2 || in.Messages[2].ToolCalls[1].ID != "call-b" || len(in.Tools) != 1 || in.Choice != "auto" {
			t.Errorf("tool projection changed")
		}
		if !in.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"next-a","type":"function","function":{"name":"read","arguments":"{\"x\":9007199254740993}"}},{"id":"next-b","type":"function","function":{"name":"read","arguments":"{\"x\":2}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":3}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"next-b","type":"function","function":{"name":"read","arguments":"{\"x\":"}},{"index":0,"id":"next-a","type":"function","function":{"name":"read","arguments":"{"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\":9007199254740993}"}},{"index":1,"function":{"arguments":"2}"}}]},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":3}}`,
			"[DONE]"} {
			fmt.Fprintf(w, "data:%s\r\n\r\n", line)
		}
	}))
	defer up.Close()
	setupChannelAndPrice(t, s, up.URL)
	req := strings.Replace(gemSigned, `,"thoughtSignature":"c2lnLWE="`, "", 1)
	req = strings.Replace(req, `"candidateCount":2,"maxOutputTokens":32,"thinkingConfig":{"includeThoughts":true}`, `"maxOutputTokens":32`, 1)
	for _, op := range []string{"generateContent", "streamGenerateContent"} {
		w := vendorRequest(t, s, "/v1/models/test-model:"+op, key, req, nil)
		data := w.Body.String()
		a, b := strings.Index(data, "next-a"), strings.Index(data, "next-b")
		if w.Code != 200 || a < 0 || b <= a || strings.Count(data, "functionCall") != 2 || !strings.Contains(data, "9007199254740993") || strings.Count(data, `"finishReason":"STOP"`) != 1 || strings.Contains(data, "[DONE]") {
			t.Errorf("tool bridge %s HTTP %d %.360s", op, w.Code, data)
		}
		inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
		if inv.Status != "success" || inv.PromptTokens != 2 || inv.CompletionTokens != 3 {
			t.Errorf("accounting %s/%d/%d", inv.Status, inv.PromptTokens, inv.CompletionTokens)
		}
	}
	if hits.Load() != 2 {
		t.Error("wrong number of tool dispatches")
	}
}

func TestP09InteractionStream(t *testing.T) {
	for _, mode := range []string{"ok", "orphan", "missing", "identity", "error", "trailing"} {
		t.Run(mode, func(t *testing.T) {
			a, b, _ := protocolNodes(t)
			key, org := seedUserWithCredit(t, a, "g-steps@example.com", "20")
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) > 1 {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"id":"v1_child","status":"completed",%s,%s}`, interactionSteps, interactionUsage)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(k, rest string) { fmt.Fprintf(w, "event: %s\ndata: {\"event_type\":%q,%s}\n\n", k, k, rest) }
				send("interaction.created", `"interaction":{"id":"v1_i","model":"g-stored","status":"in_progress"}`)
				send("step.start", `"index":0,"step":{"type":"thought","signature":"c2ln"}`)
				send("step.stop", `"index":0`)
				if mode != "orphan" {
					send("step.start", `"index":1,"step":{"type":"model_output","content":[]}`)
				}
				send("step.delta", `"index":1,"delta":{"type":"text","text":"OK"}`)
				if mode != "missing" {
					send("step.stop", `"index":1`)
				}
				if mode == "error" {
					send("error", `"error":{"message":"sensitive"}`)
				}
				id := "v1_i"
				if mode == "identity" {
					id = "v1_wrong"
				}
				send("interaction.completed", fmt.Sprintf(`"interaction":{"id":%q,"status":"completed",%s}`, id, interactionUsage))
				if mode == "trailing" {
					send("step.stop", `"index":1`)
				}
			}))
			defer up.Close()
			vendorChannel(t, a, "gemini", "g-stored", up.URL+"/v1beta")
			p := vendorProfile("gemini", "g-stored", "interactions", "v1beta")
			p["store_orgs"] = []uint64{uint64(org)}
			p["retention_seconds"] = 30
			for _, k := range []string{"stream", "store", "previous_interaction_id"} {
				p["features"].(wireMap)[k] = wireMap{"level": "native"}
			}
			testProfile(t, a, up.URL+"/v1beta", p)
			w := vendorRequest(t, a, "/v1beta/interactions", key, wireMap{"model": "g-stored", "input": "test", "stream": true, "store": true}, nil)
			inv := waitInvocation(t, a.srv.db, "request_id=?", w.Header().Get("X-Request-Id"))
			c := vendorRequest(t, b, "/v1beta/interactions", key, wireMap{"model": "g-stored", "input": "next", "previous_interaction_id": "v1_i", "store": false}, nil)
			data := w.Body.String()
			if mode == "ok" {
				if inv.Status != "success" || inv.CompletionTokens != 9 || c.Code != 200 || hits.Load() != 2 || !strings.Contains(data, `"signature":"c2ln"`) || strings.Count(data, "event: interaction.completed") != 1 {
					t.Fatalf("stream %d status=%s continuation=%d %.280s", w.Code, inv.Status, c.Code, data)
				}
			} else if inv.Status == "success" || c.Code != 404 || hits.Load() != 1 || strings.Contains(data, "sensitive") || strings.Contains(data, "event: interaction.completed") || strings.Count(data, "event: error") != 1 {
				t.Fatalf("invalid stream accepted or not closed, %d %s %d %.150s", w.Code, inv.Status, c.Code, data)
			}
		})
	}
}

// Only a successful two-turn challenge authorizes stateful Interactions.
// A generated ID on the first turn alone does not prove continuation.
func TestP09InteractionEnrollment(t *testing.T) {
	a, _, _ := protocolNodes(t)
	_, org := seedUserWithCredit(t, a, "gem-proof@example.com", "20")
	var lost atomic.Bool
	var calls, continuations atomic.Int32
	var history sync.Map
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var in wireMap
		if r.URL.Path != "/v1beta/interactions" || r.Header.Get("x-goog-api-key") != "synthetic-upstream" || json.NewDecoder(r.Body).Decode(&in) != nil {
			t.Error("incorrect probe target")
			w.WriteHeader(400)
			return
		}
		s, _ := in["input"].(string)
		id := fmt.Sprintf("v1_p%d", n)
		if prev, ok := in["previous_interaction_id"].(string); ok {
			continuations.Add(1)
			old, ok := history.Load(prev)
			if !ok || in["store"] != true {
				t.Error("continuation lacks stored parent")
				w.WriteHeader(400)
				return
			}
			if lost.Load() {
				s = "no memory"
			} else {
				s = old.(string)
			}
		} else {
			_, s, _ = strings.Cut(s, "exactly ")
			if s == "" {
				w.WriteHeader(400)
				return
			}
			if in["store"] == true {
				history.Store(id, s)
			}
		}
		if in["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, `event: interaction.created
data: {"event_type":"interaction.created","interaction":{"id":%q,"status":"in_progress"}}

event: step.start
data: {"event_type":"step.start","step":{"type":"model_output","content":[]},"index":0}

event: step.delta
data: {"event_type":"step.delta","index":0,"delta":{"type":"text","text":%q}}

event: step.delta
data: {"event_type":"step.delta","index":0,"delta":{"type":"text","text":%q}}

event: step.stop
data: {"event_type":"step.stop","index":0}

event: interaction.completed
data: {"event_type":"interaction.completed","interaction":{"id":%q,"status":"completed",%s}}

`, id, s[:3], s[3:], id, interactionUsage)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":%q,"status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":%q}]}],%s}`, id, s, interactionUsage)
	}))
	defer up.Close()
	id := vendorChannel(t, a, "gemini", "g-proof", up.URL+"/v1beta")
	p := vendorProfile("gemini", "g-proof", "interactions", "v1beta")
	p["store_orgs"] = []uint64{uint64(org)}
	p["retention_seconds"] = 120
	for _, k := range []string{"store", "previous_interaction_id"} {
		p["features"].(wireMap)[k] = wireMap{"level": "native"}
	}
	a.srv.relay.SetProtocolPolicy(relay.ProtocolPolicy{ProbeMode: "loopback"})
	lost.Store(true)
	w, _ := a.doAdmin(t, "POST", fmt.Sprintf("/api/admin/channels/%d/protocols/probe", id), wireMap{"model": "g-proof", "profile": p})
	if w.Code != 502 || continuations.Load() == 0 {
		t.Fatalf("bad proof status %d continuations %d", w.Code, continuations.Load())
	}
	lost.Store(false)
	p["features"].(wireMap)["stream"] = wireMap{"level": "native"}
	enrollClientModel(t, a, id, p)
	if continuations.Load() < 3 {
		t.Fatal("did not verify both continuation capabilities")
	}
}

func TestP09BridgeNoInvalidToolBilling(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			s, db := setupRelayServer(t)
			key, _ := seedUserWithCredit(t, s, "gem-bad-tool@example.com", "20")
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				const tool = `{"tool_calls":[{"index":0,"type":"function","id":"bad","function":{"name":"read","arguments":"42"}}]}`
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s,\"index\":0,\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n", tool)
				} else {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"choices":[{"index":0,"message":%s,"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":2}}`, tool)
				}
			}))
			defer up.Close()
			setupChannelAndPrice(t, s, up.URL)
			op := "generateContent"
			if stream {
				op = "streamGenerateContent"
			}
			w := vendorRequest(t, s, "/v1/models/test-model:"+op, key, gemPlain, nil)
			inv := waitInvocation(t, db, "request_id=?", w.Header().Get("X-Request-Id"))
			if inv.Status == "success" || !inv.CostUSD.IsZero() || strings.Contains(w.Body.String(), "STOP") || !strings.Contains(w.Body.String(), `"error"`) {
				t.Fatalf("invalid tool accepted: %d %s %v %.110s", w.Code, inv.Status, inv.CostUSD, w.Body.String())
			}
		})
	}
}
