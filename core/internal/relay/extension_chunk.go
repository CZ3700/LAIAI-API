package relay

// One request owns this state. Keep no text, token data or vendor metadata
// between frames except bounded identity checks. The public IDs are generated
// by the host, even when the upstream omits a private ID on the first chunk.
type textStream struct {
	id, model             string
	seen, finished, usage bool
	firstRole, usageOnly  bool
}

func matchStreamField(dst *string, v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	if !ok || len(s) == 0 || len(s) > 256 || *dst != "" && s != *dst {
		return false
	}
	*dst = s
	return true
}

func (s *textStream) project(src map[string]any) (map[string]any, error) {
	choices, err := textEnvelope(src, "chat.completion.chunk")
	if err != nil || len(choices) > 1 || !matchStreamField(&s.id, src["id"]) || !matchStreamField(&s.model, src["model"]) {
		return nil, ErrAdapterOutput
	}
	s.firstRole, s.usageOnly = false, len(choices) == 0
	var text, reason string
	if s.usageOnly {
		// An empty choices array is reserved for a final usage-only chunk.
		if !s.finished || src["usage"] == nil {
			return nil, ErrAdapterOutput
		}
	} else {
		delta, finish, err := textPart(choices[0], "delta")
		if err != nil || s.finished {
			return nil, ErrAdapterOutput
		}
		if role := delta["role"]; role != nil {
			if s.seen || role != "assistant" {
				return nil, ErrAdapterOutput
			}
			s.firstRole = true
		}
		if value := delta["content"]; value != nil {
			var ok bool
			if text, ok = value.(string); !ok {
				return nil, ErrAdapterOutput
			}
		}
		switch finish {
		case nil:
			if delta["content"] == nil && !s.firstRole {
				return nil, ErrAdapterOutput
			}
		case "stop", "length", "content_filter":
			reason = finish.(string)
			s.finished = true
		default:
			return nil, ErrAdapterOutput
		}
		s.seen = true
	}
	if src["usage"] != nil {
		counters, ok := src["usage"].(map[string]any)
		if !ok || len(counters) == 0 || !s.finished || s.usage {
			return nil, ErrAdapterOutput
		}
		s.usage = true
	}
	data := map[string]any{"message": map[string]any{"content": text}, "finish_reason": reason}
	return attachTextUsage(data, src["usage"])
}

func singleChunkFixture(data map[string]any) map[string]any {
	part, ok := data["message"].(map[string]any)
	if !ok {
		return nil
	}
	reason, counters := data["finish_reason"], data["usage"]
	if reason == "" {
		part["role"] = "assistant"
		reason, counters = nil, nil
	}
	return map[string]any{"object": "chat.completion.chunk", "choices": []any{map[string]any{
		"index": 0, "delta": part, "finish_reason": reason,
	}}, "usage": counters}
}
