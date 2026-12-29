package relay

import (
	"encoding/json"

	"github.com/laiai/laiai-next/core/internal/forward"
)

// The selector is a complete signed output declaration, not an expression
// language. In particular, an ordinary path cannot select an array member.
func compileAdapterOutput(m adapterManifest) (*forward.Mapping, bool, error) {
	var fields map[string]any
	if forward.DecodeAdapterJSON(m.Output, &fields) != nil {
		return nil, false, ErrAdapterUnavailable
	}
	format := fields["format"]
	if format != "chat.completion" && format != "chat.completion.chunk" {
		plan, err := forward.CompileMapping(m.Output, true)
		return plan, false, err
	}
	stream := format == "chat.completion.chunk"
	if len(fields) != 1 || m.Operation != "chat.text" || m.Protocol != "openai.chat" || m.Driver != "mapping" ||
		stream != m.Features.Stream || stream && m.Transport != "sse" || !stream && m.Transport != "json" {
		return nil, false, ErrAdapterUnavailable
	}
	plan, err := forward.CompileMapping([]byte(`{
		"text":"message.content","finish_reason":"finish_reason",
		"prompt_tokens":{"path":"usage.prompt_tokens","optional":true},
		"completion_tokens":{"path":"usage.completion_tokens","optional":true}
	}`), true)
	return plan, true, err
}

// Reduce only a single unambiguous text result to the input of the fixed
// projection. No choice, incomplete output, or unrequested tool payload may
// be represented as a successful text reply. Uses DecodeAdapterJSON numbers.
func singleTextChoice(src map[string]any) (map[string]any, error) {
	choices, err := textEnvelope(src, "chat.completion")
	if err != nil || len(choices) != 1 {
		return nil, ErrAdapterOutput
	}
	msg, reason, err := textPart(choices[0], "message")
	if err != nil || msg["role"] != "assistant" {
		return nil, ErrAdapterOutput
	}
	if _, ok := msg["content"].(string); !ok {
		return nil, ErrAdapterOutput
	}
	return attachTextUsage(map[string]any{"message": msg, "finish_reason": reason}, src["usage"])
}

func textEnvelope(src map[string]any, object string) ([]any, error) {
	choices, ok := src["choices"].([]any)
	if src["object"] != object || !ok || src["error"] != nil {
		return nil, ErrAdapterOutput
	}
	for key, value := range src {
		switch key {
		case "object", "choices", "usage":
		case "id", "model", "system_fingerprint", "service_tier":
			if _, ok := value.(string); !ok && value != nil {
				return nil, ErrAdapterOutput
			}
		case "created":
			if _, ok := value.(json.Number); !ok {
				return nil, ErrAdapterOutput
			}
		default:
			if value != nil {
				return nil, ErrAdapterOutput
			}
		}
	}
	return choices, nil
}

func textPart(v any, field string) (map[string]any, any, error) {
	choice, _ := v.(map[string]any)
	msg, ok := choice[field].(map[string]any)
	if choice["index"] != json.Number("0") || !ok {
		return nil, nil, ErrAdapterOutput
	}
	for k, v := range choice {
		if k != "index" && k != field && k != "finish_reason" && v != nil {
			return nil, nil, ErrAdapterOutput
		}
	}
	for k, v := range msg {
		if k != "role" && k != "content" && v != nil {
			return nil, nil, ErrAdapterOutput
		}
	}
	return msg, choice["finish_reason"], nil
}

func attachTextUsage(data map[string]any, raw any) (map[string]any, error) {
	if raw == nil {
		return data, nil
	}
	counters, ok := raw.(map[string]any)
	if !ok {
		return nil, ErrAdapterOutput
	}
	var components, total int64
	for k, v := range counters {
		if k != "prompt_tokens" && k != "completion_tokens" && k != "total_tokens" {
			return nil, ErrAdapterOutput
		}
		number, ok := v.(json.Number)
		if !ok {
			return nil, ErrAdapterOutput
		}
		count, err := number.Int64()
		if err != nil || count < 0 || count > 1<<32 {
			return nil, ErrAdapterOutput
		}
		if k == "total_tokens" {
			total = count
		} else {
			components += count
		}
	}
	if _, hasTotal := counters["total_tokens"]; hasTotal && (len(counters) != 3 || components != total) {
		return nil, ErrAdapterOutput
	}
	data["usage"] = counters
	return data, nil
}

// Synthesize the same wire envelope used by live decoding. Do not test
// against an already normalized map, which would skip the choice checks.
func singleTextFixture(data map[string]any) map[string]any {
	msg, ok := data["message"].(map[string]any)
	if !ok {
		return nil
	}
	msg["role"] = "assistant"
	return map[string]any{"object": "chat.completion", "choices": []any{map[string]any{
		"index": 0, "message": msg, "finish_reason": data["finish_reason"],
	}}, "usage": data["usage"]}
}
