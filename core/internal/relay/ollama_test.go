package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/laiai/laiai-next/core/internal/forward"
)

const nativeOllama = "openai_chat_to_ollama_chat"
const ollamaInput = `{"model":"gemma4","messages":[{"role":"user","content":"你好"}]}`
const ollamaDelta = `{"model":"gemma4","message":{"role":"assistant","thinking":"思","content":"答"},"done":false}`
const ollamaEnd = `{"model":"gemma4","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":8,"eval_count":0}`
const ollamaWithTools = `{"model":"gemma4","tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"messages":[{"role":"user","content":"查"}]}`

func ollamaRequest(t *testing.T, raw string) map[string]any {
	t.Helper()
	var o map[string]any
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		t.Fatal(err)
	}
	return o
}

func newOllamaCall(t *testing.T, req map[string]any, streaming bool) (adapter, string) {
	t.Helper()
	ch := &Channel{Provider: "ollama", Converter: nativeOllama, BaseURL: "https://origin.invalid/sub/v1/"}
	ad := adapterForChannel(ch)
	before, _ := json.Marshal(req)
	r, err := ad.buildRequest(t.Context(), ch, "local-auth", req, streaming)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	after, _ := json.Marshal(req)
	if !bytes.Equal(before, after) {
		t.Fatal("mutated shared input")
	}
	if r.Method != "POST" || r.URL.String() != "https://origin.invalid/sub/api/chat" || r.Header.Get("Authorization") != "Bearer local-auth" || r.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("method %s path %s", r.Method, r.URL.Path)
	}
	wire, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return ad, string(wire)
}

func TestE05OllamaOutbound(t *testing.T) {
	if !ValidConverter(nativeOllama) {
		t.Fatal("converter missing")
	}
	for _, conv := range []string{"", ConverterNone} {
		if _, ok := adapterForChannel(&Channel{Provider: "ollama", Converter: conv}).(openaiAdapter); !ok {
			t.Fatal("existing channel no longer compatible")
		}
	}
	req := ollamaRequest(t, `{"model":"gemma4","messages":[{"role":"system","content":"简答"},{"role":"user","content":[{"type":"text","text":"描述"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}],"stream":true,"stream_options":{"include_usage":true},"n":1,"max_completion_tokens":46,"top_p":0.95,"temperature":0,"seed":123,"stop":"尾"}`)
	_, body := newOllamaCall(t, req, true)
	out := ollamaRequest(t, body)
	if len(out) != 4 || out["stream"] != true || out["model"] != "gemma4" {
		t.Fatalf("body %s", body)
	}
	options, _ := out["options"].(map[string]any)
	stop, _ := options["stop"].([]any)
	if len(options) != 5 || options["num_predict"] != float64(46) || options["top_p"] != .95 || options["temperature"] != float64(0) || options["seed"] != float64(123) || len(stop) != 1 || stop[0] != "尾" {
		t.Fatalf("bad sampling %s", body)
	}
	msgs := out["messages"].([]any)
	m := msgs[1].(map[string]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" || m["content"] != "描述" || m["images"].([]any)[0] != "iVBORw0KGgo=" {
		t.Fatal(body)
	}
}

func TestE05OllamaNativeBoundary(t *testing.T) {
	ch := &Channel{Provider: ProviderAdvancedCustom, Converter: nativeOllama, BaseURL: "https://origin.invalid"}
	payload := ollamaRequest(t, ollamaInput)
	for _, mode := range []RelayMode{ModeResponses, ModeArkResponses, ModeResponsesWS} {
		e := protocolEnvelope{operation: mode, chatInput: payload}
		for _, level := range []string{levelNative, levelConverted} {
			if e.conversionMissing(adapterForChannel(ch), level) == "" {
				t.Errorf("%s advertised as %s", mode, level)
			}
		}
	}
	e := protocolEnvelope{operation: ModeChat, chatInput: payload}
	if param := e.conversionMissing(adapterForChannel(ch), levelConverted); param != "" {
		t.Fatalf("valid Chat rejected: %s", param)
	}
	if req, _, err := buildForwardAwareRequestWithRaw(t.Context(), ch, &forward.ResolvedForward{TargetType: "openai"}, "fixture", payload, nil, false); err == nil || req != nil {
		t.Fatal("conflicting route accepted")
	}
	ch.Provider = "ollama"
	req, err := adapterForChannel(ch).buildRequest(t.Context(), ch, "", payload, false)
	if err != nil || req.URL.Path != "/api/chat" || req.Header.Get("Authorization") != "" {
		t.Fatalf("unexpected keyless projection %v", err)
	}
	req.Body.Close()
}

func TestE05OllamaPreflight(t *testing.T) {
	ch := &Channel{Provider: "ollama", Converter: nativeOllama, BaseURL: "https://origin.invalid"}
	cases := []string{
		`"something":{"foo":true}`, `"temperature":null`, `"num_predict":8`, `"max_tokens":1.5`, `"max_tokens":-1`, `"max_completion_tokens":4,"max_tokens":5`, `"n":2`, `"stream_options":{"include_obfuscation":true}`,
		`"top_p":2`, `"stop":["a",1]`, `"tools":[],"tool_choice":"required"`, `"store":true`, `"parallel_tool_calls":false`, `"response_format":{"type":"json_schema","json_schema":{"name":"a","strict":true,"schema":{"type":"object"}}}`,
		`"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://img.invalid/x"}}]}]`, `"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,!!!"}}]}]`,
		`"messages":[{"role":"tool","tool_call_id":"dangling","content":"x"}]`, `"messages":[{"role":"developer","content":"x"}]`,
		`"messages":[{"role":"user","content":"x","unknown":true}]`,
		`"messages":[{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"a","arguments":"{}"}}]}]`,
	}
	for _, extra := range cases {
		req := ollamaRequest(t, ollamaInput)
		for k, v := range ollamaRequest(t, "{"+extra+"}") {
			req[k] = v
		}
		e := protocolEnvelope{operation: ModeChat, chatInput: req}
		ad := adapterForChannel(ch)
		if e.conversionMissing(ad, levelConverted) == "" {
			t.Errorf("admitted %s", extra)
		}
		request, err := ad.buildRequest(t.Context(), ch, "", req, false)
		var issue *protocolProblem
		if request != nil || !errors.As(err, &issue) || issue.status != 400 {
			t.Errorf("dispatched %s: %v", extra, err)
		}
	}
	for _, target := range []Channel{
		{Provider: "openai", BaseURL: ch.BaseURL}, {Provider: "ollama", BaseURL: ch.BaseURL, OwnerOrgID: 2}, {Provider: "ollama", BaseURL: ch.BaseURL, UpstreamPath: "/else"},
		{Provider: "ollama", BaseURL: "https://origin.invalid/v1?ep=change"}, {Provider: "ollama", BaseURL: "https://origin.invalid/%2e%2e/v1"},
	} {
		target.Converter = nativeOllama
		if r, err := adapterForChannel(&target).buildRequest(t.Context(), &target, "", ollamaRequest(t, ollamaInput), false); err == nil || r != nil {
			t.Error("accepted conflicting target")
		}
	}
}

func TestE05OllamaJSON(t *testing.T) {
	// Unmodified documented response from https://docs.ollama.com/api/chat.
	raw, err := os.ReadFile("testdata/ollama/chat.json")
	if err != nil {
		t.Fatal(err)
	}
	ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), false)
	c, w := newSSECtx()
	c.Set(respModelKey, "published")
	c.Set(respUpstreamModelKey, "gemma4")
	u, _, err := ad.pipeJSON(c, bytes.NewReader(raw))
	if err != nil || !u.Present || !u.completed || u.PromptTokens != 11 || u.CompletionTokens != 18 || u.FinishReason != "stop" {
		t.Fatalf("usage %+v: %v", u, err)
	}
	out := w.Body.String()
	if !strings.Contains(out, `"model":"published"`) || !strings.Contains(out, `"total_tokens":29`) || !strings.Contains(out, "How can I help") || strings.Contains(out, "gemma4") || strings.Contains(out, "load_duration") {
		t.Fatalf("projection %s", out)
	}
}

func TestE05OllamaNDJSON(t *testing.T) {
	for _, last := range []string{"", "\n", "\r\n"} {
		ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), true)
		c, w := newSSECtx()
		c.Set(respModelKey, "alias")
		c.Set(respUpstreamModelKey, "gemma4")
		input := "\r\n" + ollamaDelta + "\r\n  \n" + ollamaEnd + last
		u, _, err := ad.pipeSSE(c, io.NopCloser(iotest.OneByteReader(strings.NewReader(input))))
		wire := w.Body.String()
		if err != nil || !u.completed || !u.Present || u.PromptTokens != 8 || u.CompletionTokens != 0 || u.missingOutput || u.FinishReason != "stop" {
			t.Fatalf("usage %+v: %v\n%s", u, err, wire)
		}
		for _, s := range []string{`"reasoning_content":"思"`, `"content":"答"`, `"finish_reason":"stop"`, `"total_tokens":8`, "data: [DONE]"} {
			if strings.Count(wire, s) != 1 {
				t.Fatalf("missing/duplicate %s in %s", s, wire)
			}
		}
		if strings.Contains(wire, "gemma4") || strings.Contains(wire, `"thinking"`) || !strings.Contains(wire, `"model":"alias"`) {
			t.Fatal(wire)
		}
	}
}

func TestE05OllamaUsage(t *testing.T) {
	for _, tc := range []struct {
		raw                            string
		present, missingIn, missingOut bool
		prompt, completion             int64
	}{
		{``, false, false, false, 0, 0},
		{`,"prompt_eval_count":0,"eval_count":0`, true, false, false, 0, 0},
		{`,"prompt_eval_count":0`, true, false, true, 0, 0},
		{`,"eval_count":7`, true, true, false, 0, 7},
	} {
		ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), false)
		c, w := newSSECtx()
		c.Set(respUpstreamModelKey, "gemma4")
		raw := `{"model":"gemma4","message":{"role":"assistant","content":"截断"},"done":true,"done_reason":"length"` + tc.raw + "}"
		u, _, err := ad.pipeJSON(c, strings.NewReader(raw))
		if err != nil || !u.completed || u.Present != tc.present || u.missingInput != tc.missingIn || u.missingOutput != tc.missingOut || u.PromptTokens != tc.prompt || u.CompletionTokens != tc.completion || u.FinishReason != "length" {
			t.Errorf("%s => %+v %v", raw, u, err)
		}
		if strings.Contains(w.Body.String(), `"total_tokens"`) != (tc.present && !tc.missingIn && !tc.missingOut) {
			t.Error("invented or lost total", w.Body.String())
		}
	}
	req := ollamaRequest(t, ollamaInput)
	req["stream"] = true
	req["stream_options"] = map[string]any{"include_usage": false}
	ad, _ := newOllamaCall(t, req, true)
	c, w := newSSECtx()
	c.Set(respUpstreamModelKey, "gemma4")
	u, _, err := ad.pipeSSE(c, strings.NewReader(ollamaDelta+"\n"+ollamaEnd+"\n"))
	if err != nil || !u.completed || !u.Present || u.PromptTokens != 8 || strings.Contains(w.Body.String(), `"usage"`) {
		t.Fatalf("internal usage must survive suppression: %v %+v %s", err, u, w.Body.String())
	}
}

func TestE05OllamaIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), true)
		c, w := newSSECtx()
		c.Set(respUpstreamModelKey, "gemma4")
		reader, writer := io.Pipe()
		defer writer.Close()
		c.Request = c.Request.WithContext(withStreamRuntime(t.Context(), streamRuntimeCfg{firstProgress: 100 * time.Millisecond, chunkIdle: time.Second, maxDuration: 2 * time.Second, heartbeatEvery: time.Second}))
		start := time.Now()
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			for {
				if _, err := io.WriteString(writer, " \n"); err != nil {
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}()
		_, _, err := ad.pipeSSE(c, reader)
		if !errors.Is(err, errFirstProgress) || time.Since(start) != 100*time.Millisecond || w.Body.Len() != 0 {
			t.Fatalf("blank records affected progress %v %s", err, time.Since(start))
		}
		<-closed
	})
}

func TestE05OllamaCalls(t *testing.T) {
	req := ollamaRequest(t, ollamaWithTools)
	req["tool_choice"] = "auto"
	req["messages"] = ollamaRequest(t, `{"messages":[
 {"role":"user","content":"查"},
 {"role":"assistant","content":null,"reasoning_content":"先查","tool_calls":[
  {"id":"a","type":"function","function":{"name":"lookup","arguments":"{\"count\":9007199254740993}"}},
  {"id":"b","type":"function","function":{"name":"lookup","arguments":"{}"}}
 ]},
 {"role":"tool","tool_call_id":"a","content":"1"},
 {"role":"tool","tool_call_id":"b","content":"2"}]}`)["messages"]
	ad, wire := newOllamaCall(t, req, false)
	for _, expected := range []string{`"thinking":"先查"`, `"arguments":{"count":9007199254740993}`, `"tool_name":"lookup"`, `"index":1`} {
		if !strings.Contains(wire, expected) {
			t.Errorf("missing %s in %s", expected, wire)
		}
	}
	invalid := cloneProtocolValue(req).(map[string]any)
	msgs := invalid["messages"].([]any)
	msgs[2], msgs[3] = msgs[3], msgs[2]
	e := protocolEnvelope{operation: ModeChat, chatInput: invalid}
	if e.conversionMissing(ad, levelConverted) == "" {
		t.Error("accepted reordered tool results")
	}
	const calls = `[{"function":{"index":0,"name":"lookup","arguments":{"key":9007199254740993}}},{"function":{"index":1,"name":"lookup","arguments":{"key":2}}}]`
	reply := strings.Replace(ollamaEnd, `"content":""`, `"content":"","tool_calls":`+calls, 1)
	for _, stream := range []bool{false, true} {
		c, w := newSSECtx()
		c.Set(respModelKey, "public")
		c.Set(respUpstreamModelKey, "gemma4")
		ad, _ = newOllamaCall(t, req, stream)
		var u usage
		var err error
		if stream {
			delta := strings.Replace(ollamaDelta, `"content":"答"`, `"content":"","tool_calls":`+calls, 1)
			u, _, err = ad.pipeSSE(c, strings.NewReader(delta+"\n"+ollamaEnd+"\n"))
		} else {
			u, _, err = ad.pipeJSON(c, strings.NewReader(reply))
		}
		result := w.Body.String()
		if err != nil || !u.completed || u.FinishReason != "tool_calls" || strings.Count(result, `"name":"lookup"`) != 2 || strings.Count(result, `"id":"call_`) != 2 || !strings.Contains(result, "9007199254740993") {
			t.Fatalf("stream=%v %s %v", stream, result, err)
		}
	}
	for _, bad := range []string{strings.Replace(reply, "lookup", "other", 1), strings.Replace(reply, `"index":1`, `"index":0`, 1), strings.Replace(reply, `"arguments":{"key":2}`, `"arguments":null`, 1)} {
		ad, _ = newOllamaCall(t, req, false)
		c, w := newSSECtx()
		c.Set(respUpstreamModelKey, "gemma4")
		if _, _, err := ad.pipeJSON(c, strings.NewReader(bad)); err == nil || w.Body.Len() != 0 {
			t.Errorf("accepted invalid tool response %s", bad)
		}
	}
}

func TestE05OllamaUntrustedFrames(t *testing.T) {
	// A valid incremental record is not a complete JSON reply. Streaming
	// must deliver it immediately and signal truncation on EOF (below).
	ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), false)
	c, w := newSSECtx()
	c.Set(respUpstreamModelKey, "gemma4")
	if u, _, err := ad.pipeJSON(c, strings.NewReader(ollamaDelta)); err == nil || u.completed || w.Body.Len() != 0 {
		t.Fatal("incremental reply accepted as JSON")
	}
	for _, input := range []string{
		`{"error":"private-detail"}`, `{"done":true}`, ollamaEnd,
		strings.Replace(ollamaEnd, `"stop"`, `"failed"`, 1),
		strings.Replace(ollamaEnd, `"done":true`, `"done":false,"done":true`, 1),
		strings.Replace(ollamaEnd, `"done":true`, `"done":1`, 1),
		strings.Replace(ollamaEnd, `"done":true`, `"done":true,"error":"private-detail"`, 1),
		strings.Replace(ollamaEnd, `"content":""`, `"content":"x","tool_calls":[{"function":{"name":"x","arguments":{}}}]`, 1),
		strings.Replace(ollamaEnd, `"content":""`, `"content":"x","images":["abc"]`, 1),
		strings.Replace(ollamaEnd, "gemma4", "secret-model", 1),
		strings.Replace(ollamaEnd, "assistant", "user", 1),
		strings.Replace(ollamaEnd, `"eval_count":0`, `"eval_count":-1`, 1),
		strings.Replace(ollamaEnd, `"eval_count":0`, `"eval_count":1.5`, 1),
		ollamaEnd + "{}", string([]byte{0xff}), strings.Repeat("x", (1<<20)+1),
	} {
		for _, stream := range []bool{false, true} {
			ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), stream)
			c, w := newSSECtx()
			c.Set(respUpstreamModelKey, "gemma4")
			var u usage
			var err error
			if stream {
				u, _, err = ad.pipeSSE(c, strings.NewReader(input))
			} else {
				u, _, err = ad.pipeJSON(c, strings.NewReader(input))
			}
			if err == nil || u.completed || w.Body.Len() != 0 {
				t.Errorf("stream=%v input %.105s produced %v / %.140s", stream, input, err, w.Body.String())
			}
		}
	}
	for _, tail := range []string{"", `{"error":"private-detail"}`, `{"done":true`, strings.Replace(ollamaEnd, "gemma4", "other", 1)} {
		ad, _ := newOllamaCall(t, ollamaRequest(t, ollamaInput), true)
		c, w := newSSECtx()
		c.Set(respUpstreamModelKey, "gemma4")
		u, _, err := ad.pipeSSE(c, strings.NewReader(ollamaDelta+"\n"+tail))
		got := w.Body.String()
		if err == nil || u.completed || !strings.Contains(got, "答") || strings.Count(got, `"error"`) != 1 || strings.Contains(got, "[DONE]") || strings.Contains(got, "private-detail") {
			t.Errorf("partial output err=%v %s", err, got)
		}
	}
}
