package relay

import (
	"strings"
)

// Consecutive tool responses make one Google user turn. Preserve the
// client's result order and pair by ID even for repeated function names.
func googleHistory(req map[string]any) ([]map[string]any, []map[string]any, error) {
	var contents, system, results []map[string]any
	calls := map[string]string{}
	flush := func() {
		if len(results) == 0 {
			return
		}
		contents = append(contents, map[string]any{"role": "user", "parts": results})
		results = nil
	}
	messages, _ := req["messages"].([]any)
	for _, raw := range messages {
		m, _ := raw.(map[string]any)
		role := stringValue(m["role"])
		if role == "tool" {
			id, name := stringValue(m["tool_call_id"]), stringValue(m["name"])
			if calls[id] == "" || name != "" && name != calls[id] {
				return nil, nil, unavailableFeature("tool_call_id")
			}
			reply := map[string]any{"name": calls[id], "id": id, "response": map[string]any{"content": m["content"]}}
			results = append(results, map[string]any{"functionResponse": reply})
			delete(calls, id)
			continue
		}
		flush()
		parts, err := googleContentParts(m["content"])
		if err != nil {
			return nil, nil, err
		}
		switch role {
		case "system", "developer":
			for _, p := range parts {
				if p["text"] == nil {
					return nil, nil, unavailableFeature("system")
				}
			}
			system = append(system, parts...)
			continue
		case "assistant":
			role = "model"
			rawCalls, _ := m["tool_calls"].([]any)
			for _, v := range rawCalls {
				call, _ := v.(map[string]any)
				fn, _ := call["function"].(map[string]any)
				name, id := stringValue(fn["name"]), stringValue(call["id"])
				if id == "" || name == "" || calls[id] != "" {
					return nil, nil, unavailableFeature("tool_calls")
				}
				calls[id] = name
				args := map[string]any{}
				if a := stringValue(fn["arguments"]); a != "" {
					var ok bool
					args, ok = strictObject([]byte(a))
					if !ok {
						return nil, nil, invalidField("tool_calls.function.arguments")
					}
				}
				part := map[string]any{"functionCall": map[string]any{"name": name, "id": id, "args": args}}
				if extra, present := call["extra_content"]; present {
					sig, valid := googleCallSignature(extra)
					if !valid {
						return nil, nil, unavailableFeature("tool_calls.extra_content")
					}
					part["thoughtSignature"] = sig
				}
				parts = append(parts, part)
			}
		case "user":
		default:
			return nil, nil, unavailableFeature("role")
		}
		if len(parts) > 0 {
			contents = append(contents, map[string]any{"role": role, "parts": parts})
		}
	}
	flush()
	if len(contents) == 0 {
		return nil, nil, invalidField("messages")
	}
	return contents, system, nil
}

func googleContentParts(content any) ([]map[string]any, error) {
	switch value := content.(type) {
	case nil:
		return nil, nil
	case string:
		if value == "" {
			return nil, nil
		}
		return []map[string]any{{"text": value}}, nil
	case []any:
		out := make([]map[string]any, 0, len(value))
		for _, raw := range value {
			part, _ := raw.(map[string]any)
			switch part["type"] {
			case "text":
				text, ok := part["text"].(string)
				if !ok {
					return nil, invalidField("text")
				}
				out = append(out, map[string]any{"text": text})
			case "image_url":
				image, _ := part["image_url"].(map[string]any)
				mime, data, ok := parseDataURI(stringValue(image["url"]))
				if !ok || !strings.HasPrefix(mime, "image/") {
					return nil, unavailableFeature("image_url")
				}
				out = append(out, map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": data}})
			default:
				return nil, unavailableFeature("content")
			}
		}
		return out, nil
	}
	return nil, invalidField("content")
}

// googleCallSignature accepts the OpenAI-compatible Google extension.
// Signatures are opaque. Do not normalize or copy them between calls.
func googleCallSignature(extra any) (string, bool) {
	fields, _ := extra.(map[string]any)
	google, _ := fields["google"].(map[string]any)
	signature := stringValue(google["thought_signature"])
	return signature, len(fields) == 1 && len(google) == 1 && nonblank(signature)
}
