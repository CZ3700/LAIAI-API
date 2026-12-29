package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Keep dispatch-specific constraints separate from native validation. Native
// endpoints may support blocks that cannot round-trip through a conversion.
type conversionLimits struct {
	signedGoogleCall    string
	externalImage       string
	mixedAssistant      string
	bedrockChecked      bool
	bedrockIncompatible string
	bridge              string
	vendor              string
}

func (e *protocolEnvelope) noBridge(param string) {
	if e.limits.bridge == "" {
		e.limits.bridge = param
	}
}
func (e *protocolEnvelope) noVendorBridge(param string) {
	if e.limits.vendor == "" {
		e.limits.vendor = param
	}
}

func (e *protocolEnvelope) requireKnownFields(path string, fields map[string]any, allowed ...string) {
	for k := range fields {
		if !slices.Contains(allowed, k) {
			e.noBridge(path + "." + k)
			return
		}
	}
}

// A stateless bridge needs a unique local call for every result. A native
// endpoint can resolve a result against the caller's bound previous response.
type conversionCalls map[string]bool

func (c conversionCalls) track(e *protocolEnvelope, id, path string, result bool) {
	used, exists := c[id]
	if result != exists || used {
		e.noBridge(path)
		e.noVendorBridge(path)
	}
	c[id] = result
}

func (e *protocolEnvelope) candidate(value any, path string) int {
	if value == nil {
		return 0
	}
	index, ok := toInt(value)
	if n, okFloat := value.(float64); okFloat && float64(index) != n {
		ok = false
	}
	if !ok || index != 0 {
		e.noBridge(path)
		e.noVendorBridge(path)
	}
	return index
}

func (e *protocolEnvelope) conversionMissing(ad adapter, level string) string {
	if missing := e.cacheMissing(ad, level); missing != "" {
		return missing
	}
	switch ad.(type) {
	case *sparkAdapter, *legacyTextAdapter:
		if e.operation != ModeChat || e.vendor != nil || level != levelConverted || e.directory {
			return "operation"
		}
		// protocolDecisionFor checked the resolved version, text and settings.
		return ""
	}
	if appChatAdapter(ad) {
		if e.operation != ModeChat || e.vendor != nil || level != levelConverted || e.directory {
			return "operation"
		}
		// The per-target user policy is checked by protocolDecisionFor.
		_, _, missing := appChatInput(e.chatInput, true)
		return missing
	}
	if _, ok := ad.(*ollamaAdapter); ok {
		if e.operation != ModeChat || e.vendor != nil || level != levelConverted || e.directory {
			return "operation"
		}
		_, missing := projectOllama(e.chatInput)
		return missing
	}
	if level != levelConverted || e.directory {
		return ""
	}
	if e.limits.signedGoogleCall != "" {
		switch ad.(type) {
		case geminiAdapter, vertexAdapter:
		default:
			return e.limits.signedGoogleCall
		}
	}
	switch ad.(type) {
	case azureAdapter, volcengineChatAdapter:
		if e.operation == ModeChat {
			return ""
		}
		return e.limits.bridge
	case openaiAdapter, openaiResponsesAdapter:
		return e.limits.bridge
	default:
		if _, bedrock := ad.(bedrockAdapter); !bedrock && e.limits.mixedAssistant != "" {
			return e.limits.mixedAssistant
		}
		if e.limits.vendor != "" {
			return e.limits.vendor
		}
		// These adapters do not implement the OpenAI strict output grammar,
		// parallel tool controls or attachment detail. Never degrade a strict
		// schema to a prompt, or silently remove assistant content.
		for _, v := range e.required {
			switch v.feature {
			case "json_schema", "parallel_tool_calls", "image_detail", "audio", "file":
				return v.param
			}
		}
		if e.operation != ModeChat {
			return e.limits.bridge
		}
	}
	return ""
}

func (e *protocolEnvelope) inspectChat(req map[string]any, raw []byte) *protocolProblem {
	e.chatInput = req
	if req["stream"] == true {
		e.require("stream", "stream")
	}
	if count, ok := toInt(req["n"]); ok && count != 1 {
		e.noBridge("n")
	}
	// Legacy Chat pairs function outputs by name. It has no stable call ID
	// that a Responses or vendor adapter could use to reconstruct history.
	for _, key := range []string{"functions", "function_call"} {
		if req[key] != nil {
			e.noBridge(key)
			e.noVendorBridge(key)
		}
	}
	if req["tools"] != nil {
		tools, ok := req["tools"].([]any)
		if !ok {
			return invalidField("tools")
		}
		for i, v := range tools {
			tool, _ := v.(map[string]any)
			path := fmt.Sprintf("tools[%d]", i)
			kind := stringValue(tool["type"])
			if kind != "function" {
				e.require("tools."+kind, path+".type")
				e.noBridge(path + ".type")
				continue
			}
			if _, has := tool["cache_control"]; has {
				e.cache.control = path + ".cache_control"
				if req["tool_choice"] == "none" {
					return unavailableFeature(e.cache.control)
				}
			}
			e.requireKnownFields(path, tool, "type", "function", "cache_control")
			fn, _ := tool["function"].(map[string]any)
			if stringValue(fn["name"]) == "" {
				return invalidField(path + ".function.name")
			}
			if strict := fn["strict"]; strict != nil {
				if _, ok := strict.(bool); !ok {
					return invalidField(path + ".function.strict")
				}
				e.noVendorBridge(path + ".function.strict")
			}
			if params := fn["parameters"]; params != nil {
				if _, ok := params.(map[string]any); !ok {
					return invalidField(path + ".function.parameters")
				}
			}
			e.requireKnownFields(path+".function", fn, "name", "description", "parameters", "strict")
		}
		e.require("tools", "tools")
	}
	if choice, ok := req["tool_choice"].(map[string]any); ok {
		if choice["type"] != "function" {
			e.require("tools."+stringValue(choice["type"]), "tool_choice.type")
			e.noBridge("tool_choice.type")
		} else if fn, _ := choice["function"].(map[string]any); stringValue(fn["name"]) == "" {
			return invalidField("tool_choice.function.name")
		} else {
			e.requireKnownFields("tool_choice", choice, "type", "function")
			e.requireKnownFields("tool_choice.function", fn, "name")
		}
	} else if v := req["tool_choice"]; v != nil {
		if !slices.Contains([]string{"auto", "none", "required"}, stringValue(v)) {
			e.noBridge("tool_choice")
		}
	}
	if req["parallel_tool_calls"] != nil {
		if _, ok := req["parallel_tool_calls"].(bool); !ok {
			return invalidField("parallel_tool_calls")
		}
		e.require("parallel_tool_calls", "parallel_tool_calls")
	}
	if format, ok := req["response_format"].(map[string]any); ok {
		switch format["type"] {
		case "json_schema":
			js, _ := format["json_schema"].(map[string]any)
			if _, ok := js["schema"].(map[string]any); !ok || stringValue(js["name"]) == "" {
				return invalidField("response_format.json_schema.schema")
			}
			if strict := js["strict"]; strict != nil {
				if _, ok := strict.(bool); !ok {
					return invalidField("response_format.json_schema.strict")
				}
			}
			e.requireKnownFields("response_format", format, "type", "json_schema")
			e.requireKnownFields("response_format.json_schema", js, "name", "schema", "strict", "description")
			e.require("json_schema", "response_format")
		case "json_object", "text":
		default:
			e.noBridge("response_format.type")
		}
	}
	msgs, _ := req["messages"].([]any)
	if len(msgs) == 0 {
		e.noBridge("messages")
		return nil
	}
	source := chatMessageFragments(raw, len(msgs))
	if len(source) != len(msgs) {
		return invalidField("messages")
	}
	calls := conversionCalls{}
	for i, value := range msgs {
		path := fmt.Sprintf("messages[%d]", i)
		msg, ok := value.(map[string]any)
		if !ok {
			return invalidField(path)
		}
		candidate := e.candidate(msg["index"], path+".index")
		b := protocolBlock{Role: stringValue(msg["role"]), Kind: "message", ItemID: stringValue(msg["id"]), CallID: stringValue(msg["tool_call_id"]), Index: i, Candidate: candidate, ContentIndex: -1, ToolIndex: -1, Raw: source[i]}
		switch b.Role {
		case "function":
			e.noBridge(path + ".role")
			e.noVendorBridge(path + ".role")
		case "tool":
			if b.CallID == "" {
				return invalidField(path + ".tool_call_id")
			}
			b.Kind = "function_call_output"
			calls.track(e, b.CallID, path+".tool_call_id", true)
		case "assistant", "user", "system", "developer":
		default:
			e.noBridge(path + ".role")
		}
		if _, has := msg["cache_control"]; has {
			return unavailableFeature(path + ".cache_control")
		}
		if msg["function_call"] != nil {
			e.noVendorBridge(path + ".function_call")
		}
		if msg["name"] != nil && b.Role != "tool" {
			e.noBridge(path + ".name")
		}
		for _, field := range []string{"refusal", "audio", "function_call", "reasoning_content"} {
			if msg[field] != nil {
				e.noBridge(path + "." + field)
			}
		}
		parts, _ := msg["content"].([]any)
		toolCalls, _ := msg["tool_calls"].([]any)
		var original struct {
			Content json.RawMessage   `json:"content"`
			Calls   []json.RawMessage `json:"tool_calls"`
		}
		if len(parts) > 0 || len(toolCalls) > 0 {
			if json.Unmarshal(b.Raw, &original) != nil || len(original.Calls) != len(toolCalls) {
				return invalidField(path)
			}
		}
		if len(parts) > 0 {
			var fragments []json.RawMessage
			if json.Unmarshal(original.Content, &fragments) != nil || len(fragments) != len(parts) {
				return invalidField(path + ".content")
			}
			for j, p := range parts {
				part, _ := p.(map[string]any)
				sub := b
				sub.ContentIndex = j
				sub.Kind = stringValue(part["type"])
				sub.Raw = fragments[j]
				loc := fmt.Sprintf("%s.content[%d]", path, j)
				switch sub.Kind {
				case "text":
					e.requireKnownFields(loc, part, "type", "text")
					if _, ok := part["text"].(string); !ok {
						return invalidField(loc + ".text")
					}
				case "image_url":
					e.requireKnownFields(loc, part, "type", "image_url")
					image, _ := part["image_url"].(map[string]any)
					e.requireKnownFields(loc+".image_url", image, "url", "detail")
					if _, _, inline := parseDataURI(stringValue(image["url"])); !inline {
						e.limits.externalImage = loc + ".image_url.url"
					}
					if stringValue(image["url"]) == "" {
						e.noBridge(loc + ".image_url.url")
					}
					if b.Role != "user" && b.Role != "assistant" {
						e.noBridge(loc + ".type")
					}
					e.require("image", loc+".type")
					if image["detail"] != nil {
						e.require("image_detail", loc+".image_url.detail")
					}
				case "input_audio":
					e.require("audio", loc+".type")
				case "file":
					e.require("file", loc+".type")
					file, _ := part["file"].(map[string]any)
					if id := file["file_id"]; id != nil {
						if issue := e.reference("file", stringValue(id), loc+".file.file_id"); issue != nil {
							return issue
						}
					}
				default:
					e.noBridge(loc + ".type")
					e.noVendorBridge(loc + ".type")
				}
				if _, has := part["cache_control"]; has {
					e.cache.control = loc + ".cache_control"
					if sub.Kind == "image_url" {
						image, _ := part["image_url"].(map[string]any)
						u := stringValue(image["url"])
						if _, _, valid := parseDataURI(u); !valid && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
							return unavailableFeature(e.cache.control)
						}
					}
					if b.Role != "user" && b.Role != "assistant" && b.Role != "system" || len(toolCalls) > 0 || b.Role == "system" && sub.Kind != "text" || sub.Kind != "text" && sub.Kind != "image_url" {
						return unavailableFeature(e.cache.control)
					}
					e.noBridge(loc + ".cache_control")
				}
				e.blocks = append(e.blocks, sub)
			}
		} else {
			if _, ok := msg["content"].(string); !ok && len(toolCalls) == 0 {
				e.noBridge(path + ".content")
			}
			e.blocks = append(e.blocks, b)
		}
		if len(toolCalls) > 0 {
			if b.Role != "assistant" {
				return invalidField(path + ".tool_calls")
			}
			if len(parts) > 0 || stringValue(msg["content"]) != "" {
				e.limits.mixedAssistant = path + ".content"
			}
			e.require("tools", path+".tool_calls")
		}
		for j, v := range toolCalls {
			tc, _ := v.(map[string]any)
			loc := fmt.Sprintf("%s.tool_calls[%d]", path, j)
			id := stringValue(tc["id"])
			if id == "" {
				return invalidField(loc + ".id")
			}
			calls.track(e, id, loc+".id", false)
			if tc["type"] != "function" {
				e.require("tools."+stringValue(tc["type"]), loc+".type")
				e.noBridge(loc + ".type")
			} else {
				if extra, ok := tc["extra_content"]; ok {
					if _, valid := googleCallSignature(extra); valid {
						e.limits.signedGoogleCall = loc + ".extra_content"
					} else {
						e.noBridge(loc + ".extra_content")
						e.noVendorBridge(loc + ".extra_content")
					}
				}
				e.requireKnownFields(loc, tc, "type", "function", "id", "extra_content")
				fn, _ := tc["function"].(map[string]any)
				e.requireKnownFields(loc+".function", fn, "name", "arguments")
				if stringValue(fn["name"]) == "" {
					return invalidField(loc + ".function.name")
				}
				if !validToolArguments(stringValue(fn["arguments"])) {
					return invalidField(loc + ".function.arguments")
				}
			}
			sub := b
			sub.Kind = "function_call"
			sub.CallID = id
			sub.Raw = original.Calls[j]
			sub.ToolIndex = j
			e.blocks = append(e.blocks, sub)
		}
	}
	return nil
}

// Reassemble each converted message in source order. The block indices and
// original fragments carry the content and call sequence, including reversed
// tool results. Never couple result positions to the order of tool declarations.
func (e *protocolEnvelope) encodeOrderedBlocks(req map[string]any) error {
	if len(e.blocks) == 0 {
		return nil
	}
	key := "input"
	if e.operation == ModeChat {
		key = "messages"
	}
	src, _ := req[key].([]any)
	out := make([]any, 0, len(src))
	for _, b := range e.blocks {
		if b.Index < 0 || b.Index >= len(src) || b.Candidate != 0 || b.Index > len(out) {
			return ErrNoChannel
		}
		if b.Index == len(out) {
			original, _ := src[b.Index].(map[string]any)
			item := maps.Clone(original)
			if item == nil {
				return ErrNoChannel
			}
			if b.ContentIndex >= 0 {
				item["content"] = []any{}
			}
			if e.operation == ModeChat && item["tool_calls"] != nil {
				item["tool_calls"] = []any{}
			}
			out = append(out, item)
		}
		item := out[b.Index].(map[string]any)
		var field string
		var pos int
		switch {
		case b.ContentIndex >= 0:
			field, pos = "content", b.ContentIndex
		case e.operation == ModeChat && b.ToolIndex >= 0:
			field, pos = "tool_calls", b.ToolIndex
		default:
			if stringValue(item["role"]) != b.Role || (b.CallID != "" && b.CallID != stringValue(item["call_id"]) && b.CallID != stringValue(item["tool_call_id"])) {
				return ErrNoChannel
			}
			continue
		}
		parts, _ := item[field].([]any)
		if len(parts) != pos {
			return ErrNoChannel
		}
		var fragment map[string]any
		dec := json.NewDecoder(bytes.NewReader(b.Raw))
		dec.UseNumber()
		if dec.Decode(&fragment) != nil || fragment == nil {
			return ErrNoChannel
		}
		if field == "tool_calls" && stringValue(fragment["id"]) != b.CallID {
			return ErrNoChannel
		}
		item[field] = append(parts, fragment)
	}
	if len(out) != len(src) {
		return ErrNoChannel
	}
	req[key] = out
	return nil
}

func isNativeChatFeature(name string) bool {
	return !strings.HasPrefix(name, "tools.") && !strings.HasPrefix(name, "part.")
}
