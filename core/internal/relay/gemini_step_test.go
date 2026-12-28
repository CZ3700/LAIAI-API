package relay

import (
	"strings"
	"testing"
)

func TestP09InteractionRejectMixedStep(t *testing.T) {
	for _, part := range []string{
		`{"type":"text","text":4}`,
		`{"type":"text","text":"x","thought_signature":"misplaced"}`,
		`{"type":"image","data":true}`,
		`{"type":"audio","uri":{}}`,
		`{"type":"function_call","name":"tool","arguments":{}}`,
	} {
		c, w := newSSECtx()
		ad := googleNativeAdapter{env: &protocolEnvelope{vendor: &vendorIngress{family: "gemini", interactions: true}}}
		raw := `{"id":"ia","status":"completed","steps":[{"type":"model_output","content":[{"type":"text","text":"good"},` + part + `]}]}`
		u, _, err := ad.pipeJSON(c, strings.NewReader(raw))
		if err == nil || u.completed || w.Body.Len() != 0 {
			t.Errorf("accepted invalid part alongside good text: %s", part)
		}
	}
}

func TestP09InteractionStepAccounting(t *testing.T) {
	const stream = `data: {"event_type":"interaction.created","interaction":{"id":"ia","status":"in_progress"}}

data: {"event_type":"step.start","index":0,"step":{"type":"model_output"}}

data: {"event_type":"step.delta","index":0,"delta":{"type":"text","text":"hi"},"total_usage":{"total_input_tokens":10,"total_cached_tokens":5,"total_output_tokens":1}}

data: {"event_type":"step.stop","index":0,"usage":{"total_input_tokens":10,"total_output_tokens":3,"total_thought_tokens":1,"total_tokens":14}}

data: {"event_type":"interaction.completed","interaction":{"id":"ia","status":"completed"}}

`
	for _, tc := range []struct {
		name, from, to string
		good           bool
	}{
		{"step snapshots", "", "", true},
		{"final partial", `"status":"completed"`, `"status":"completed","usage":{"total_output_tokens":3}`, true},
		{"cached overflow", `"total_cached_tokens":5`, `"total_cached_tokens":11`, false},
		{"bad stop usage", `"total_output_tokens":3`, `"total_output_tokens":-1`, false},
		{"wrong type", `"type":"text"`, `"type":"function_call"`, false},
		{"untyped", `"type":"text",`, "", false},
		{"misplaced signature", `"text":"hi"`, `"text":"hi","thought_signature":"x"`, false},
		{"bad initial part", `"type":"model_output"`, `"type":"model_output","content":[{"type":"text","text":5}]`, false},
		{"stop with failure", `"event_type":"step.stop"`, `"event_type":"step.stop","status":"failed"`, false},
		{"partial output decrease", `"status":"completed"`, `"status":"completed","usage":{"total_output_tokens":2}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w := newSSECtx()
			ad := googleNativeAdapter{env: &protocolEnvelope{vendor: &vendorIngress{family: "gemini", interactions: true}}}
			u, _, err := ad.pipeSSE(c, strings.NewReader(strings.Replace(stream, tc.from, tc.to, 1)))
			if tc.good {
				if err != nil || !u.completed || u.PromptTokens != 10 || u.PromptTokensDetails.CachedTokens != 5 || u.CompletionTokens != 4 || u.CompletionTokensDetails.ReasoningTokens != 1 {
					t.Fatalf("usage prompt %d cached %d output %d thoughts %d complete %t err %v", u.PromptTokens, u.PromptTokensDetails.CachedTokens, u.CompletionTokens, u.CompletionTokensDetails.ReasoningTokens, u.completed, err)
				}
			} else if err == nil || u.completed || strings.Contains(w.Body.String(), "interaction.completed") {
				t.Fatal("false success on invalid step or usage")
			}
		})
	}
}
