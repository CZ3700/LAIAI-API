package relay

import (
	"fmt"
	"strings"
	"testing"
)

func runGoogleOutput(t *testing.T, native, stream bool, frames ...string) (usage, string, error) {
	t.Helper()
	c, w := newSSECtx()
	var ad adapter = geminiAdapter{}
	if native {
		ad = &googleNativeAdapter{env: &protocolEnvelope{vendor: &vendorIngress{family: "gemini"}}}
	}
	var u usage
	var err error
	if stream {
		var text strings.Builder
		for _, f := range frames {
			fmt.Fprintf(&text, "data: %s\n\n", f)
		}
		u, _, err = ad.pipeSSE(c, strings.NewReader(text.String()))
	} else {
		u, _, err = ad.pipeJSON(c, strings.NewReader(frames[0]))
	}
	return u, w.Body.String(), err
}

func TestP09GoogleMeterParity(t *testing.T) {
	const full = `{"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{%s}}`
	const counts = `"promptTokenCount":23,"candidatesTokenCount":7,"cachedContentTokenCount":2,"thoughtsTokenCount":4`
	for _, tc := range []struct {
		tail    string
		in, out int64
	}{
		{`,"totalTokenCount":34`, 23, 11},
		{`,"totalTokenCount":30`, 23, 7},
		{`,"toolUsePromptTokenCount":5,"totalTokenCount":39`, 28, 11},
		{`,"totalTokenCount":35`, 0, 0},
		{`,"toolUsePromptTokenCount":-1`, 0, 0},
		{`,"candidatesTokenCount":8`, 0, 0},
	} {
		for _, native := range []bool{true, false} {
			for _, sse := range []bool{true, false} {
				u, _, err := runGoogleOutput(t, native, sse, fmt.Sprintf(full, counts+tc.tail))
				if tc.in == 0 {
					if err == nil {
						t.Errorf("accepted %s native=%t stream=%t", tc.tail, native, sse)
					}
					continue
				}
				if err != nil || !u.completed || u.PromptTokens != tc.in || u.CompletionTokens != tc.out || u.Cached() != 2 || u.CompletionTokensDetails.ReasoningTokens != 4 {
					t.Errorf("native=%t stream=%t %s got=%+v err=%v", native, sse, tc.tail, u, err)
				}
			}
		}
	}
	// One cumulative report spread over two events, with the cache read
	// before the candidates count and tool inputs in a usage-only trailer.
	for _, native := range []bool{true, false} {
		u, _, err := runGoogleOutput(t, native, true, fmt.Sprintf(full, `"promptTokenCount":23,"cachedContentTokenCount":2`), `{"usageMetadata":{"candidatesTokenCount":7,"thoughtsTokenCount":4,"toolUsePromptTokenCount":5,"totalTokenCount":39}}`)
		if err != nil || u.PromptTokens != 28 || u.CompletionTokens != 11 || u.Cached() != 2 || u.missingOutput || u.missingInput {
			t.Errorf("split usage native=%t got=%+v err=%v", native, u, err)
		}
	}
}

func TestP09GooglePartialUsageLayout(t *testing.T) {
	for _, native := range []bool{true, false} {
		u, _, err := runGoogleOutput(t, native, true, `{"candidates":[{"content":{"parts":[{"text":"hi"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":23,"candidatesTokenCount":7,"thoughtsTokenCount":4,"totalTokenCount":30}}`, `{"usageMetadata":{"cachedContentTokenCount":2}}`)
		if err != nil || u.CompletionTokens != 7 || u.Cached() != 2 {
			t.Errorf("included thoughts counted again native=%v: %+v %v", native, u, err)
		}
	}
}

func TestP09GoogleToolCommit(t *testing.T) {
	const call = `{"functionCall":{"id":"g_1","name":"read","args":{"x":9007199254740993}}}`
	const message = `{"candidates":[{"content":{"role":"model","parts":[%s]}%s}],"usageMetadata":{"promptTokenCount":23,"candidatesTokenCount":7}}`
	for _, native := range []bool{true, false} {
		for _, reason := range []string{"STOP", "UNEXPECTED_TOOL_CALL", "MALFORMED_FUNCTION_CALL", "SAFETY", "MAX_TOKENS", "OTHER", ""} {
			var finish, term string
			if reason != "" {
				finish = `,"finishReason":"` + reason + `"`
				term = `{"candidates":[{"finishReason":"` + reason + `"}]}`
			}
			for _, tt := range []struct {
				stream bool
				frames []string
			}{
				{false, []string{fmt.Sprintf(message, call, finish)}},
				{true, []string{fmt.Sprintf(message, call, finish)}},
				{true, []string{fmt.Sprintf(message, call, ""), term}},
			} {
				u, body, err := runGoogleOutput(t, native, tt.stream, tt.frames...)
				if reason == "STOP" {
					if err != nil || !u.completed || u.FinishReason != "tool_calls" || !strings.Contains(body, "9007199254740993") || strings.Count(body, "g_1") != 1 {
						t.Errorf("valid call: %v %s", err, body)
					}
				} else if err == nil || u.completed || strings.Contains(body, "g_1") || strings.Contains(body, "[DONE]") {
					t.Errorf("native=%v stream=%v invalid finish %q leaked call: %s", native, tt.stream, reason, body)
				}
			}
		}
		for _, part := range []string{call + "," + call, strings.Replace(call, `"x":`, `"x":1,"x":`, 1), strings.Replace(call, `"read"`, `" "`, 1), strings.Replace(call, `"g_1"`, `""`, 1), strings.Replace(call, `"functionCall"`, `"text":"double","functionCall"`, 1)} {
			for _, sse := range []bool{true, false} {
				_, body, err := runGoogleOutput(t, native, sse, fmt.Sprintf(message, part, `,"finishReason":"STOP"`))
				if err == nil || strings.Contains(body, "g_1") {
					t.Errorf("invalid tool: %s", body)
				}
			}
		}
	}
}

// Detached signatures are opaque sidecar Parts. They follow content and
// must survive a native round trip without authorizing an unsigned bridge.
func TestP09DetachedSignatureHistory(t *testing.T) {
	for _, part := range []string{`{"thoughtSignature":"c2ln"}`, `{"thought_signature":"c2ln"}`} {
		raw := `{"contents":[{"role":"user","parts":[{"text":"first"}]},{"role":"model","parts":[{"text":"hello"},` + part + `]},{"role":"user","parts":[{"text":"second"}]}]}`
		input, ok := strictObject([]byte(raw))
		if !ok {
			t.Fatal("fixture")
		}
		v := vendorIngress{family: "gemini", model: "g-model", input: input}
		if _, err := v.projectGoogle(); err != nil || v.requireNative == "" {
			t.Fatalf("signature lost %v", err)
		}
		input, ok = strictObject([]byte(strings.Replace(raw, `"role":"model"`, `"role":"user"`, 1)))
		v.input = input
		if _, err := v.projectGoogle(); err == nil || !ok {
			t.Fatal("signature not bound to model")
		}
	}
}
func TestP09InteractionObjectTerminal(t *testing.T) {
	const call = `{"type":"function_call","id":"a_1","name":"work","arguments":{"x":9007199254740993}}`
	const text = `{"type":"model_output","content":[{"type":"text","text":"hi"}]}`
	for _, tc := range []struct{ status, steps, finish string }{
		{"requires_action", call, "tool_calls"},
		{"completed", text, "stop"},
		{"completed", call, "tool_calls"},
		{"requires_action", text, ""},
		{"completed", call + "," + call, ""},
		{"requires_action", strings.Replace(call, `"id":"a_1",`, "", 1), ""},
		{"completed", strings.Replace(call, `"arguments":{"x":9007199254740993}`, `"arguments":[]`, 1), ""},
		{"failed", call, ""},
	} {
		c, w := newSSECtx()
		ad := googleNativeAdapter{env: &protocolEnvelope{vendor: &vendorIngress{family: "gemini", interactions: true}}}
		raw := fmt.Sprintf(`{"id":"ia_1","status":%q,"steps":[%s]}`, tc.status, tc.steps)
		u, _, err := ad.pipeJSON(c, strings.NewReader(raw))
		if tc.finish == "" {
			if err == nil || w.Body.Len() != 0 || u.completed {
				t.Errorf("invalid interaction accepted: %s", raw)
			}
		} else if err != nil || !u.completed || u.FinishReason != tc.finish || tc.finish == "tool_calls" && !strings.Contains(w.Body.String(), "9007199254740993") {
			t.Errorf("interaction: %s %v", raw, err)
		}
	}
}

func TestP09SignedCallRouting(t *testing.T) {
	e := &protocolEnvelope{operation: ModeChat, limits: conversionLimits{signedGoogleCall: "extra_content"}}
	for _, ad := range []adapter{anthropicAdapter{}, openaiResponsesAdapter{}, bedrockAdapter{}, azureAdapter{}, volcengineChatAdapter{}} {
		if e.conversionMissing(ad, levelConverted) != "extra_content" {
			t.Errorf("%T accepted unrepresentable extension", ad)
		}
	}
	if e.conversionMissing(geminiAdapter{}, levelConverted) != "" || e.conversionMissing(vertexAdapter{}, levelConverted) != "" || e.conversionMissing(openaiAdapter{}, levelNative) != "" {
		t.Fatal("blocked native or lossless path")
	}
	if e.cloudMissing(&Channel{Provider: "vertex"}, "claude-test", vertexAdapter{}, e.demand.body) != "extra_content" {
		t.Fatal("Vertex Anthropic dropped Google signature")
	}
}
