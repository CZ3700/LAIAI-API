package relay

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestP02ChatOverrideBoundary(t *testing.T) {
	env := protocolEnvelope{operation: ModeChat}
	ch := &Channel{Provider: "openai", ParamOverride: `{"service_tier":"flex","reasoning":{"effort":"low","other":true},"parallel_tool_calls":null,"store":null,"stream_options":{"include_obfuscation":false,"include_usage":false},"tools":[{"type":"web_search_preview"}],"provider":{"only":["x"]},"background":true,"_internal":true}`}
	base := map[string]any{"model": "test-model", "parallel_tool_calls": true, "store": true, "stream_options": map[string]any{"suffix": "keep", "include_usage": true}}
	req, _ := env.prepareAttempt(base, ch, "test-model", 0)
	want := map[string]any{"model": "test-model", "service_tier": "flex", "reasoning": map[string]any{"effort": "low"}, "stream_options": map[string]any{"suffix": "keep", "include_usage": true, "include_obfuscation": false}}
	if !reflect.DeepEqual(req, want) {
		t.Errorf("legacy safe defaults were lost or new permissions granted: %v", req)
	}
	if base["parallel_tool_calls"] != true || base["store"] != true || len(base["stream_options"].(map[string]any)) != 2 {
		t.Error("changed the admitted request")
	}
	for _, v := range []string{`{"store":true,"parallel_tool_calls":true,"tools":[{"type":"function"}]}`, `{"store":null,"parallel_tool_calls":null,"tools":null}`} {
		ch.ParamOverride = v
		base = map[string]any{"model": "test-model", "store": false, "parallel_tool_calls": false, "tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}}}
		req, _ = env.prepareAttempt(base, ch, "test-model", 0)
		if !reflect.DeepEqual(req, base) {
			t.Errorf("override changed explicit user controls: %v", req)
		}
	}
}

func TestP01ProbeAndDispatchShareOverridePolicy(t *testing.T) {
	ch := &Channel{Provider: "openai", ID: 42, ParamOverride: `{"reasoning":{"effort":"low"},"parallel_tool_calls":null,"stream_options":{"include_obfuscation":false}}`}
	p := ProtocolProfile{Operation: ModeChat, Model: "m"}
	target := probeTarget{ch: ch, profile: p, chat: true, spec: upstreamSpec{URL: "http://127.0.0.1:1/v1/chat/completions"}}
	req, err := target.build(t.Context(), "synthetic", map[string]any{"model": "m", "input": "go", "parallel_tool_calls": true})
	if err != nil {
		t.Fatal(err)
	}
	defer req.Body.Close()
	var probed map[string]any
	if err := json.NewDecoder(req.Body).Decode(&probed); err != nil {
		t.Fatal(err)
	}
	e := protocolEnvelope{operation: ModeChat, decisions: map[protocolEndpoint]protocolDecision{endpointOf(ch): {level: levelNative, profile: p}}}
	sent, _ := e.prepareAttempt(map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": "go"}}, "parallel_tool_calls": true}, ch, "m", 0)
	if !reflect.DeepEqual(sent, probed) || probed["parallel_tool_calls"] != true || probed["reasoning"] != nil || probed["stream_options"] != nil {
		t.Errorf("probe and verified channel diverged: probe=%v dispatch=%v", probed, sent)
	}
}
