package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// Raw is request-local. It includes vendor-specific attributes, opaque
// signatures, cache markers and all unknown fields in their original order.
type protocolBlock struct {
	Role, Kind, ItemID, CallID                string
	Candidate, Index, ContentIndex, ToolIndex int
	Raw                                       json.RawMessage
}

type protocolObject struct{ kind, digest, param string }

// ProtocolObjectGrant authorizes exactly one reference. Existence or access to
// another tenant's remote resource must never be inferred from a provider key.
type ProtocolObjectGrant struct {
	OrgID  uint64 `json:"org_id"`
	KeyID  uint64 `json:"key_id"`
	Type   string `json:"type"`
	Digest string `json:"digest"`
}

func ProtocolObjectDigest(kind, id string) string { return protocolDigest(kind, id) }

func (e *protocolEnvelope) reference(kind, id, param string) *protocolProblem {
	if strings.TrimSpace(id) == "" {
		return invalidField(param)
	}
	e.sensitive = true
	e.objects = append(e.objects, protocolObject{kind, ProtocolObjectDigest(kind, id), param})
	return nil
}

func (e *protocolEnvelope) require(feature, param string) {
	for _, v := range e.required {
		if v.feature == feature {
			return
		}
	}
	e.required = append(e.required, protocolRequirement{feature: feature, param: param})
}

type protocolProblem struct {
	status               int
	code, param, message string
}

func (p *protocolProblem) Error() string { return p.message }

func invalidField(param string) *protocolProblem {
	return &protocolProblem{400, "invalid_value", param, "invalid or missing " + param}
}
func unavailableFeature(param string) *protocolProblem {
	if param == "" {
		param = "operation"
	}
	return &protocolProblem{400, "unsupported_feature", param, param + " is not supported by the available endpoints or the stateless bridge"}
}
func (p *protocolProblem) write(c *gin.Context) {
	if c.Writer.Written() {
		return
	}
	if proto := ingressProtocol(c); proto == "anthropic" || proto == "gemini" {
		relayErr(c, p.status, p.message)
		return
	}
	var param any
	if p.param != "" {
		param = p.param
	}
	c.AbortWithStatusJSON(p.status, gin.H{"error": gin.H{"type": responsesErrTypeFor(p.status), "code": p.code, "param": param, "message": p.message, "request_id": protocolRequestID(c)}})
}

func parseProtocolRequest(raw []byte, out *map[string]any, e *protocolEnvelope) error {
	if e == nil || e.operation == ModeChat || e.operation == "" {
		if err := unmarshalJSON(raw, out); err != nil {
			return err
		}
		// The fast Chat parser uses float64 for operational fields. Decode
		// only opaque schemas again when present, preserving integer bounds.
		if (*out)["tools"] != nil || (*out)["response_format"] != nil {
			var exact struct {
				Tools  any `json:"tools"`
				Format any `json:"response_format"`
			}
			d := json.NewDecoder(bytes.NewReader(raw))
			d.UseNumber()
			if err := d.Decode(&exact); err != nil {
				return err
			}
			if exact.Tools != nil {
				(*out)["tools"] = exact.Tools
			}
			if exact.Format != nil {
				(*out)["response_format"] = exact.Format
			}
		}
		return nil
	}
	// Never pass opaque values or JSON Schema integer bounds through float64.
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return fmt.Errorf("trailing request data")
	}
	for _, f := range outputCapAliases {
		if n, ok := (*out)[f].(json.Number); ok {
			value, err := n.Int64()
			if err != nil || value <= 0 {
				return fmt.Errorf("invalid output limit")
			}
			(*out)[f] = float64(value)
		}
	}
	return nil
}

func stringValue(v any) string { s, _ := v.(string); return s }

func (e *protocolEnvelope) inspect(req map[string]any, raw []byte) *protocolProblem {
	if issue := e.inspectCache(req); issue != nil {
		return issue
	}
	if v := e.vendor; v != nil && v.interactions {
		e.store = v.input["store"] == true
		e.version = v.version
		e.previousID = stringValue(v.input["previous_interaction_id"])
		if e.previousID != "" {
			e.previousID = interactionReference(v.version, e.previousID)
		}
	}
	if e.vendor != nil && e.vendor.requireNative != "" {
		return nil
	}
	if e.operation == ModeChat {
		return e.inspectChat(req, raw)
	}
	if e.operation == ModeResponsesCompact {
		for _, key := range []string{"stream", "background", "store", "context_management", "generate", "stream_id", "compact_threshold"} {
			if _, present := req[key]; present {
				return invalidField(key)
			}
		}
		e.sensitive = true
	}
	if e.operation == ModeResponsesWS {
		if req["type"] != "response.create" {
			return invalidField("type")
		}
		// Codex CLI 0.180.0 serializes stream=true on a WS create. It only
		// restates the transport and is never emitted on the upstream wire.
		if req["stream"] == true {
			delete(req, "stream")
		}
		for _, key := range []string{"stream", "background"} {
			if _, present := req[key]; present {
				return invalidField(key)
			}
		}
		if stream, has := req["stream_id"]; has {
			if s := stringValue(stream); s == "" || len(s) > 128 {
				return invalidField("stream_id")
			}
			e.require("multiplex", "stream_id")
		}
		if g, has := req["generate"]; has {
			if _, ok := g.(bool); !ok {
				return invalidField("generate")
			}
			if g == false {
				e.prewarm = true
				e.require("prewarm", "generate")
			}
		}
	} else {
		for _, k := range []string{"stream_id", "generate", "type"} {
			if _, ok := req[k]; ok {
				return invalidField(k)
			}
		}
	}
	for _, key := range []string{"stream", "background", "store", "parallel_tool_calls"} {
		if v, has := req[key]; has && v != nil {
			b, ok := v.(bool)
			if !ok {
				return invalidField(key)
			}
			if b || key == "parallel_tool_calls" {
				e.require(key, key)
			}
		}
	}
	e.store = req["store"] == true
	e.background = req["background"] == true
	if e.background && (req["stream"] == true || !e.store) {
		return unavailableFeature("background")
	}
	if v := req["previous_response_id"]; v != nil {
		e.previousID = stringValue(v)
		if !validResponseID(e.previousID) {
			return invalidField("previous_response_id")
		}
		e.require("previous_response_id", "previous_response_id")
		e.sensitive = true
	}
	if v := req["conversation"]; v != nil {
		if e.previousID != "" {
			return invalidField("conversation")
		}
		if obj, ok := v.(map[string]any); ok {
			v = obj["id"]
		}
		e.require("conversation", "conversation")
		if p := e.reference("conversation", stringValue(v), "conversation"); p != nil {
			return p
		}
	}
	if v := req["prompt"]; v != nil {
		obj, _ := v.(map[string]any)
		e.require("prompt", "prompt.id")
		if p := e.reference("prompt", stringValue(obj["id"]), "prompt.id"); p != nil {
			return p
		}
		if p := e.inspectPromptVariables(obj["variables"]); p != nil {
			return p
		}
	}
	if req["context_management"] != nil {
		e.require("context_management", "context_management")
		items, ok := req["context_management"].([]any)
		if !ok || len(items) == 0 {
			return invalidField("context_management")
		}
		for i, v := range items {
			item, _ := v.(map[string]any)
			if item["type"] != "compaction" {
				return invalidField(fmt.Sprintf("context_management[%d].type", i))
			}
			if n, ok := item["compact_threshold"]; ok {
				path := fmt.Sprintf("context_management[%d].compact_threshold", i)
				if num, ok := n.(json.Number); !ok {
					return invalidField(path)
				} else if count, err := num.Int64(); err != nil || count < 1 {
					return invalidField(path)
				}
				e.require("compact_threshold", path)
			}
		}
		e.sensitive = true
	}
	if req["compact_threshold"] != nil {
		return invalidField("compact_threshold")
	}
	if v := req["reasoning"]; v != nil {
		rz, ok := v.(map[string]any)
		if !ok {
			return invalidField("reasoning")
		}
		if rz["effort"] != nil && strings.TrimSpace(stringValue(rz["effort"])) == "" {
			return invalidField("reasoning.effort")
		}
		_, hasEffort := rz["effort"]
		if len(rz) == 0 || len(rz) == 1 && hasEffort {
			e.require("reasoning_effort", "reasoning.effort")
		} else {
			e.require("reasoning", "reasoning")
		}
	}
	if v := req["text"]; v != nil {
		tx, ok := v.(map[string]any)
		if !ok {
			return invalidField("text")
		}
		for k := range tx {
			if k != "format" {
				e.require("text."+k, "text."+k)
			}
		}
		if v := tx["format"]; v != nil {
			f, _ := v.(map[string]any)
			switch f["type"] {
			case "json_schema":
				if _, ok := f["schema"].(map[string]any); !ok || stringValue(f["name"]) == "" {
					return invalidField("text.format.schema")
				}
				if strict := f["strict"]; strict != nil {
					if _, ok := strict.(bool); !ok {
						return invalidField("text.format.strict")
					}
				}
				e.requireKnownFields("text.format", f, "type", "name", "schema", "strict", "description")
				e.require("json_schema", "text.format")
			case "json_object", "text":
			default:
				return invalidField("text.format.type")
			}
		}
	}
	if req["tools"] != nil {
		if issue := e.inspectTools(req["tools"], "tools", 0); issue != nil {
			return issue
		}
	}
	if tc, ok := req["tool_choice"].(map[string]any); ok {
		kind := stringValue(tc["type"])
		if kind == "allowed_tools" {
			if issue := e.inspectTools(tc["tools"], "tool_choice.tools", 0); issue != nil {
				return issue
			}
		}
		if kind == "function" {
			e.requireKnownFields("tool_choice", tc, "type", "name")
			if stringValue(tc["name"]) == "" {
				return invalidField("tool_choice.name")
			}
		} else {
			e.require("tools."+kind, "tool_choice.type")
		}
		e.require("tools", "tool_choice")
	} else if v := req["tool_choice"]; v != nil {
		if !slices.Contains([]string{"auto", "none", "required"}, stringValue(v)) {
			e.noBridge("tool_choice")
		}
		e.require("tools", "tool_choice")
	}
	for field, v := range req {
		if v == nil {
			continue
		}
		switch field {
		case "model", "input", "instructions", "max_output_tokens", "temperature", "top_p", "stream", "store", "background", "previous_response_id", "prompt", "conversation", "text", "reasoning", "tools", "tool_choice", "parallel_tool_calls", "type", "generate", "stream_id", "context_management", "user":
		case "metadata", "include", "service_tier", "truncation", "stream_options", "prompt_cache_key", "prompt_cache_retention", "safety_identifier", "max_tool_calls", "top_logprobs", "completion_window":
			e.require(field, field)
		default:
			// Unknown top-level extensions require explicit approval. Neither
			// provider preferences nor platform-only names are legal here.
			if len(field) > 80 {
				return invalidField("extension")
			}
			e.require("ext."+field, field)
		}
	}
	return e.inspectInput(req, raw)
}

func (e *protocolEnvelope) inspectInput(req map[string]any, raw []byte) *protocolProblem {
	var wire struct {
		Input json.RawMessage `json:"input"`
	}
	switch in := req["input"].(type) {
	case nil:
		if req["instructions"] == nil && req["prompt"] == nil && e.previousID == "" && !e.prewarm {
			return invalidField("input")
		}
	case string:
		if in == "" && req["instructions"] == nil {
			return invalidField("input")
		}
	case []any:
		if len(in) > 65536 || len(in) == 0 && !e.prewarm && req["instructions"] == nil && e.previousID == "" {
			return invalidField("input")
		}
		var originals []json.RawMessage
		if json.Unmarshal(raw, &wire) != nil || json.Unmarshal(wire.Input, &originals) != nil || len(originals) != len(in) {
			return invalidField("input")
		}
		calls := conversionCalls{}
		for i, v := range in {
			path := fmt.Sprintf("input[%d]", i)
			item, ok := v.(map[string]any)
			if !ok {
				return invalidField(path)
			}
			if _, present := item["cache_control"]; present {
				return invalidField(path + ".cache_control")
			}
			b := protocolBlock{Role: stringValue(item["role"]), Kind: stringValue(item["type"]), ItemID: stringValue(item["id"]), CallID: stringValue(item["call_id"]), Index: i, Candidate: e.candidate(item["index"], path+".index"), ContentIndex: -1, ToolIndex: -1, Raw: originals[i]}
			switch b.Kind {
			case "", "message":
				e.requireKnownFields(path, item, "type", "role", "content", "index")
				if !slices.Contains([]string{"user", "assistant", "system", "developer"}, b.Role) {
					return invalidField(path + ".role")
				}
				if parts, ok := item["content"].([]any); ok {
					var rawItem struct {
						Content []json.RawMessage `json:"content"`
					}
					if json.Unmarshal(b.Raw, &rawItem) != nil || len(rawItem.Content) != len(parts) || len(parts) == 0 {
						return invalidField(path + ".content")
					}
					for j, p := range parts {
						part, _ := p.(map[string]any)
						sub := b
						sub.Kind = stringValue(part["type"])
						sub.ContentIndex = j
						sub.Raw = rawItem.Content[j]
						if issue := e.inspectPart(&sub, part, fmt.Sprintf("%s.content[%d]", path, j)); issue != nil {
							return issue
						}
						e.blocks = append(e.blocks, sub)
					}
					continue
				}
				if _, ok := item["content"].(string); !ok {
					return invalidField(path + ".content")
				}
			case "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output":
				if b.CallID == "" {
					return invalidField(path + ".call_id")
				}
				calls.track(e, b.CallID, path+".call_id", strings.HasSuffix(b.Kind, "_output"))
				if b.Kind == "function_call_output" {
					e.requireKnownFields(path, item, "type", "call_id", "output", "index")
				}
				if b.Kind == "function_call" {
					e.requireKnownFields(path, item, "type", "call_id", "name", "arguments", "index")
					if len(e.blocks) > 0 && e.blocks[len(e.blocks)-1].Role == "assistant" {
						e.noVendorBridge(path + ".type")
					}
					if stringValue(item["name"]) == "" {
						return invalidField(path + ".name")
					}
					if !validToolArguments(stringValue(item["arguments"])) {
						return invalidField(path + ".arguments")
					}
				}
				if strings.HasSuffix(b.Kind, "_output") {
					if issue := e.inspectToolOutput(item["output"], path+".output"); issue != nil {
						return issue
					}
				}
				if strings.HasPrefix(b.Kind, "custom_") {
					e.require("tools.custom", path+".type")
				}
				e.require("tools", path+".type")
			case "item_reference":
				e.require("item_reference", path+".type")
				if p := e.reference("item", b.ItemID, path+".id"); p != nil {
					return p
				}
			case "compaction_trigger":
				e.sensitive = true
				e.require("item.compaction_trigger", path+".type")
				e.require("compaction", path+".type")
			case "compaction":
				if stringValue(item["encrypted_content"]) == "" {
					return invalidField(path + ".encrypted_content")
				}
				e.sensitive = true
				e.require("compaction", path+".type")
			case "reasoning":
				e.require("reasoning", path+".type")
				e.sensitive = true
			default:
				e.require("item."+b.Kind, path+".type")
			}
			e.blocks = append(e.blocks, b)
		}
	default:
		return invalidField("input")
	}
	return nil
}

func (e *protocolEnvelope) inspectPart(b *protocolBlock, part map[string]any, path string) *protocolProblem {
	if _, present := part["cache_control"]; present {
		return invalidField(path + ".cache_control")
	}
	switch b.Kind {
	case "input_text", "output_text", "text":
		e.requireKnownFields(path, part, "type", "text")
		if _, ok := part["text"].(string); !ok {
			return invalidField(path + ".text")
		}
	case "input_image":
		e.requireKnownFields(path, part, "type", "image_url", "file_id", "detail")
		if nested, ok := part["image_url"].(map[string]any); ok {
			e.requireKnownFields(path+".image_url", nested, "url")
		}
		if part["file_id"] != nil {
			if part["image_url"] != nil {
				return invalidField(path + ".image_url")
			}
			id := stringValue(part["file_id"])
			e.require("file", path+".file_id")
			if p := e.reference("file", id, path+".file_id"); p != nil {
				return p
			}
		} else if responsesImageURL(part["image_url"]) == "" {
			return invalidField(path + ".image_url")
		}
		e.require("image", path+".type")
		if part["detail"] != nil {
			e.require("image_detail", path+".detail")
		}
	case "input_audio":
		e.require("audio", path+".type")
	case "input_file":
		e.require("file", path+".type")
		if part["file_id"] != nil {
			if part["file_url"] != nil || part["file_data"] != nil {
				return invalidField(path + ".file_id")
			}
			return e.reference("file", stringValue(part["file_id"]), path+".file_id")
		}
		if part["file_url"] != nil {
			if part["file_data"] != nil {
				return invalidField(path + ".file_url")
			}
			return e.reference("file_url", stringValue(part["file_url"]), path+".file_url")
		}
		if stringValue(part["file_data"]) == "" {
			return invalidField(path + ".file_data")
		}
	case "":
		return invalidField(path + ".type")
	default:
		e.require("part."+b.Kind, path+".type")
	}
	return nil
}

func validToolArguments(s string) bool {
	_, ok := strictObject([]byte(s))
	return ok
}

func validResponseID(id string) bool {
	if id == "" || len(id) > 256 {
		return false
	}
	for _, char := range id {
		if char != '_' && char != '-' && (char < '0' || char > '9') && (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') {
			return false
		}
	}
	return true
}
