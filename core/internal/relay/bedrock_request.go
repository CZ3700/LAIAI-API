package relay

import (
	"encoding/base64"
	"regexp"
	"strings"
)

var (
	converseToolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	converseCallID   = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,64}$`)
)

func bedrockParts(value any, allowImage bool) ([]map[string]any, error) {
	if s, ok := value.(string); ok {
		if s == "" {
			return nil, nil
		}
		return []map[string]any{{"text": s}}, nil
	}
	if value == nil {
		return nil, nil
	}
	raw, ok := value.([]any)
	if !ok {
		return nil, invalidField("content")
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		part, _ := item.(map[string]any)
		switch part["type"] {
		case "text":
			if !nonblank(part["text"]) {
				return nil, invalidField("text")
			}
			out = append(out, map[string]any{"text": part["text"]})
		case "image_url":
			if !allowImage {
				return nil, unavailableFeature("image_url")
			}
			image, _ := part["image_url"].(map[string]any)
			mime, data, ok := parseDataURI(stringValue(image["url"]))
			if !ok || len(data) > base64.StdEncoding.EncodedLen(3750000) {
				return nil, invalidField("image_url")
			}
			switch mime {
			case "image/png", "image/jpeg", "image/gif", "image/webp":
			default:
				return nil, unavailableFeature("image_url")
			}
			if !validImageBase64(data, mime) {
				return nil, invalidField("image_url")
			}
			out = append(out, map[string]any{"image": map[string]any{"format": strings.TrimPrefix(mime, "image/"), "source": map[string]any{"bytes": data}}})
		default:
			return nil, unavailableFeature("content")
		}
	}
	return out, nil
}

func bedrockMessages(req map[string]any) (map[string]any, error) {
	messages, _ := req["messages"].([]any)
	var system, turns []map[string]any
	pending := map[string]string{}
	used := map[string]bool{}
	for _, raw := range messages {
		message, _ := raw.(map[string]any)
		role := stringValue(message["role"])
		parts, err := bedrockParts(message["content"], role == "user" || role == "tool")
		if err != nil {
			return nil, err
		}
		switch role {
		case "system", "developer":
			if len(turns) > 0 {
				return nil, unavailableFeature("system")
			}
			system = append(system, parts...)
			continue
		case "assistant":
			if len(pending) > 0 {
				return nil, invalidField("tool_call_id")
			}
			calls, _ := message["tool_calls"].([]any)
			for _, c := range calls {
				call, _ := c.(map[string]any)
				fn, _ := call["function"].(map[string]any)
				name, id := stringValue(fn["name"]), stringValue(call["id"])
				input, ok := strictObject([]byte(stringValue(fn["arguments"])))
				if call["type"] != "function" || !ok || used[id] || !converseCallID.MatchString(id) || !converseToolName.MatchString(name) {
					return nil, invalidField("tool_calls")
				}
				used[id] = true
				pending[id] = name
				parts = append(parts, map[string]any{"toolUse": map[string]any{"name": name, "toolUseId": id, "input": input}})
			}
		case "tool":
			id := stringValue(message["tool_call_id"])
			if pending[id] == "" || message["name"] != nil && pending[id] != message["name"] || len(parts) == 0 {
				return nil, invalidField("tool_call_id")
			}
			delete(pending, id)
			parts = []map[string]any{{"toolResult": map[string]any{"toolUseId": id, "content": parts}}}
			role = "user"
		case "user":
			if len(pending) > 0 {
				return nil, invalidField("tool_call_id")
			}
		default:
			return nil, unavailableFeature("role")
		}
		if len(parts) == 0 {
			return nil, invalidField("messages.content")
		}
		if n := len(turns); n > 0 && turns[n-1]["role"] == role {
			prior := turns[n-1]["content"].([]map[string]any)
			turns[n-1]["content"] = append(prior, parts...)
		} else {
			turns = append(turns, map[string]any{"role": role, "content": parts})
		}
	}
	if len(turns) == 0 || len(pending) > 0 {
		return nil, invalidField("messages")
	}
	body := map[string]any{"messages": turns}
	if len(system) > 0 {
		body["system"] = system
	}
	if err := bedrockToolConfig(req, body); err != nil {
		return nil, err
	}
	return body, nil
}

func bedrockToolConfig(req, body map[string]any) error {
	tools, _ := req["tools"].([]any)
	if len(tools) == 0 {
		if choice := req["tool_choice"]; choice != nil && choice != "none" && choice != "auto" {
			return invalidField("tool_choice")
		}
		return nil
	}
	if req["tool_choice"] == "none" {
		return unavailableFeature("tool_choice")
	}
	names := map[string]bool{}
	specs := make([]map[string]any, 0, len(tools))
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		fn, _ := tool["function"].(map[string]any)
		name := stringValue(fn["name"])
		if tool["type"] != "function" || !converseToolName.MatchString(name) || names[name] || fn["strict"] != nil {
			return unavailableFeature("tools")
		}
		schema, ok := fn["parameters"].(map[string]any)
		if fn["parameters"] == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		} else if !ok || schema["type"] != "object" {
			return unavailableFeature("tools.function.parameters")
		}
		names[name] = true
		spec := map[string]any{"name": name, "inputSchema": map[string]any{"json": schema}}
		if nonblank(fn["description"]) {
			spec["description"] = fn["description"]
		}
		specs = append(specs, map[string]any{"toolSpec": spec})
	}
	cfg := map[string]any{"tools": specs}
	switch choice := req["tool_choice"].(type) {
	case nil:
	case string:
		mode := map[string]string{"auto": "auto", "required": "any"}[choice]
		if mode == "" {
			return unavailableFeature("tool_choice")
		}
		cfg["toolChoice"] = map[string]any{mode: map[string]any{}}
	case map[string]any:
		fn, _ := choice["function"].(map[string]any)
		name := stringValue(fn["name"])
		if choice["type"] != "function" || !names[name] {
			return invalidField("tool_choice")
		}
		cfg["toolChoice"] = map[string]any{"tool": map[string]any{"name": name}}
	default:
		return invalidField("tool_choice")
	}
	body["toolConfig"] = cfg
	return nil
}

// Keep preflight free of account-specific data. Validation depends only on
// user-controlled conversation content and is shared by eligible targets.
func bedrockControlMissing(req map[string]any) string {
	if n, ok := toInt(req["n"]); ok && n != 1 {
		return "n"
	}
	if format, ok := req["response_format"].(map[string]any); ok && format["type"] != "text" {
		return "response_format"
	}
	for _, k := range []string{"thinking", "reasoning_effort", "modalities", "audio", "logprobs", "user", "frequency_penalty", "presence_penalty", "seed", "logit_bias", "web_search_options"} {
		if req[k] != nil {
			return k
		}
	}
	return ""
}

func bedrockIncompatible(req map[string]any) string {
	if field := bedrockControlMissing(req); field != "" {
		return field
	}
	if _, err := bedrockMessages(req); err != nil {
		if issue, ok := err.(*protocolProblem); ok {
			return issue.param
		}
		return "messages"
	}
	return ""
}
