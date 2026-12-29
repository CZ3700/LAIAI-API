package relay

import (
	"maps"
	"slices"
	"strings"
)

// A direct OpenAI upload reads nested message and tool values without mutating
// them. Keep top-level changes (including prompt cache scoping) local to this
// attempt. Overrides, SDKs and protocol conversions still get independent trees.
func (e *protocolEnvelope) attemptBase(req map[string]any, ch *Channel, direct bool) map[string]any {
	if direct && e.operation == ModeChat && e.vendor == nil && ch.ParamOverride == "" &&
		(ch.compiled == nil || len(ch.compiled.paramOverride) == 0) &&
		e.decisions[endpointOf(ch)].level != levelConverted {
		if _, openai := adapterForChannel(ch).(openaiAdapter); openai {
			return maps.Clone(req)
		}
	}
	return cloneProtocolValue(req).(map[string]any)
}

// Only scalar sampling defaults may change on a Responses attempt. A channel
// override is never a source of consent to add a tool, object, or storage.
// Chat retains its legacy vendor parameters and internal converter metadata.
func (e *protocolEnvelope) prepareAttempt(base map[string]any, ch *Channel, model string, budget int64) (map[string]any, bool) {
	// Probe challenges have no tenant and must be compared verbatim.
	scoped := false
	if key, ok := base["prompt_cache_key"].(string); ok && e.orgID != 0 {
		base["prompt_cache_key"] = protocolDigest("prompt-cache-v1", e.orgID, e.publicModel, model, key)
		scoped = true
	}
	if e.operation != ModeChat {
		if strings.TrimSpace(ch.ParamOverride) == "" {
			return base, scoped
		}
		merged := applyParamOverrideChannel(base, ch)
		for _, name := range []string{"temperature", "top_p"} {
			v, has := merged[name]
			if !has {
				delete(base, name)
				continue
			}
			if number, ok := v.(float64); ok && number >= 0 && number <= 2 && (name != "top_p" || number <= 1) {
				base[name] = number
			}
		}
		return base, true
	}
	req, changed := prepareAttemptRequestTracked(base, ch, model, budget)
	if strings.TrimSpace(ch.ParamOverride) != "" {
		for name := range req {
			if strings.HasPrefix(name, "_") && !(name == "_suffix_thinking_budget" && budget > 0 && isAnthropicLikeChannel(ch, model)) {
				delete(req, name)
			}
		}
		delete(req, "provider")
		delete(req, "models")
		_, direct := adapterForChannel(ch).(openaiAdapter)
		legacy := direct && e.decisions[endpointOf(ch)].profile.Operation == ""
		for _, name := range []string{"prompt_cache_key", "prompt_cache_retention", "cache_control", "cachedContent", "cached_content", "tools", "tool_choice", "parallel_tool_calls", "functions", "function_call", "response_format", "reasoning_effort", "modalities", "audio", "stream_options", "store", "metadata", "previous_response_id", "background", "input", "instructions", "prompt", "conversation", "context_management", "text", "reasoning", "web_search_options"} {
			if legacy && keepChatDefault(base, req, name) {
				continue
			}
			if v, ok := base[name]; ok {
				req[name] = v
			} else {
				delete(req, name)
			}
		}
	}
	return req, changed || scoped
}

// Legacy Chat dialects can omit unsupported opt-ins and supply harmless
// scalar defaults. A configured channel must stick to its verified profile.
// Never turn an absent or explicitly disabled control into an enabled one.
func keepChatDefault(base, merged map[string]any, name string) bool {
	switch name {
	case "store", "parallel_tool_calls":
		_, present := merged[name]
		return base[name] == true && !present
	case "reasoning":
		if base[name] != nil || base["reasoning_effort"] != nil {
			return false
		}
		options, _ := merged[name].(map[string]any)
		effort := stringValue(options["effort"])
		switch effort {
		case "none", "minimal", "low", "medium", "high", "xhigh":
			merged[name] = map[string]any{"effort": effort}
			return true
		}
	case "stream_options":
		before, _ := base[name].(map[string]any)
		options, _ := merged[name].(map[string]any)
		if v, ok := options["include_obfuscation"].(bool); ok && before["include_obfuscation"] == nil {
			fields := map[string]any{"include_obfuscation": v}
			maps.Copy(fields, before)
			merged[name] = fields
			return true
		}
	}
	return false
}

// Re-inspect the final, attempt-local wire semantics after model resolution,
// defaults, limits and overrides. A verified endpoint cannot grant additional
// features or object access beyond the request admitted before taking a hold.
func (e *protocolEnvelope) checkEffective(req map[string]any, wire []byte) error {
	post := protocolEnvelope{operation: e.operation}
	if issue := post.inspect(req, wire); issue != nil {
		return ErrNoChannel
	}
	if post.store != e.store || post.background != e.background || post.prewarm != e.prewarm || post.previousID != e.previousID || !slices.Equal(post.objects, e.objects) {
		return ErrNoChannel
	}
	requirements := func(values []protocolRequirement) map[string]bool {
		out := make(map[string]bool, len(values))
		for _, v := range values {
			out[v.feature] = true
		}
		return out
	}
	if !maps.Equal(requirements(post.required), requirements(e.required)) {
		return ErrNoChannel
	}
	return nil
}

// A model suffix is an attempt-local default. Never flatten Responses
// reasoning, replace an explicit effort or carry this default to a fallback.
func (e *protocolEnvelope) applyEffort(req map[string]any, effort string) string {
	if e.operation == ModeChat {
		applyReasoningEffort(req, effort)
		return stringValue(req["reasoning_effort"])
	}
	options, _ := req["reasoning"].(map[string]any)
	if explicit := stringValue(options["effort"]); explicit != "" {
		return explicit
	}
	options = maps.Clone(options)
	if options == nil {
		options = make(map[string]any)
	}
	options["effort"] = effort
	req["reasoning"] = options
	if len(options) == 1 {
		e.require("reasoning_effort", "reasoning.effort")
	}
	return effort
}
