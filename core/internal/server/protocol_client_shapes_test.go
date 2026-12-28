package server

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
)

const clientPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO5/aZEAAAAASUVORK5CYII="
const clientMCP = "mcp__fixture__read_sample"

// Codex 0.180.0 prepends one timing block to a successful MCP result.
var codexTiming = regexp.MustCompile(`^Wall time: [0-9]+(?:\.[0-9]+)? seconds\nOutput:$`)

func fixtureMap(v any) wireMap { m, _ := v.(wireMap); return m }
func fixtureList(v any) []any  { a, _ := v.([]any); return a }

// The SDK can serialize a single tool result as text, typed blocks, or a
// JSON-encoded typed block list. Do not find proof inside unrelated text.
func fixedSample(v any) bool {
	if s, ok := v.(string); ok {
		if s == "fixture-314159" {
			return true
		}
		if !strings.HasPrefix(s, "[") || json.Unmarshal([]byte(s), &v) != nil {
			return false
		}
	}
	blocks := fixtureList(v)
	if len(blocks) == 2 {
		marker := fixtureMap(blocks[0])
		text, _ := marker["text"].(string)
		if marker["type"] != "input_text" || !codexTiming.MatchString(text) {
			return false
		}
		blocks = blocks[1:]
	}
	if len(blocks) != 1 {
		return false
	}
	block := fixtureMap(blocks[0])
	return (block["type"] == "text" || block["type"] == "input_text") && block["text"] == "fixture-314159"
}

type anthropicWire struct {
	first, second, read, long, blocked, history bool
	image, signature, result, declared          bool
	toolName                                    string
	toolArgs                                    wireMap
}

func (p *anthropicWire) text(role, value, project string) {
	if role == "assistant" {
		if value == "fixture-turn-1" {
			p.history = true
		}
		return
	}
	if role != "user" {
		return
	}
	switch value {
	case "LOCAL_CLAUDE_MULTI_1 answer one":
		p.first = true
	case "LOCAL_CLAUDE_MULTI_2 answer two":
		p.second = true
	case "LOCAL_CLAUDE_READ read sample.txt once":
		p.read, p.toolName, p.toolArgs = true, clientMCP, wireMap{}
	case "LOCAL_ANTHROPIC_TOOL":
		p.read, p.toolName, p.toolArgs = true, "Read", wireMap{"file_path": project}
	case "LOCAL_ANTHROPIC_BLOCK":
		p.blocked = true
	default:
		p.long = p.long || strings.HasPrefix(value, "LOCAL_CLAUDE_LONG ") && len(value) > 32000
	}
}

func inspectAnthropicWire(m wireMap, project string) anthropicWire {
	var p anthropicWire
	validCall := false
	for _, raw := range fixtureList(m["messages"]) {
		msg := fixtureMap(raw)
		role, _ := msg["role"].(string)
		if text, ok := msg["content"].(string); ok {
			p.text(role, text, project)
			continue
		}
		signed := false
		for _, v := range fixtureList(msg["content"]) {
			block := fixtureMap(v)
			switch block["type"] {
			case "text":
				text, _ := block["text"].(string)
				p.text(role, text, project)
			case "image":
				source := fixtureMap(block["source"])
				p.image = p.image || role == "user" && source["type"] == "base64" && source["media_type"] == "image/png" && source["data"] == clientPNG
			case "thinking":
				signed = role == "assistant" && block["signature"] == "signature-A" && block["thinking"] == "one read"
			case "tool_use":
				validCall = role == "assistant" && block["id"] == "tool_sample" && block["name"] == p.toolName && reflect.DeepEqual(block["input"], p.toolArgs)
				p.signature = validCall && signed
			case "tool_result":
				p.result = validCall && role == "user" && block["tool_use_id"] == "tool_sample" && block["is_error"] != true && fixedSample(block["content"])
			}
		}
	}
	tools := fixtureList(m["tools"])
	if len(tools) == 1 {
		tool := fixtureMap(tools[0])
		schema := fixtureMap(tool["input_schema"])
		p.declared = tool["name"] == p.toolName && schema["type"] == "object"
		if p.toolName == clientMCP {
			p.declared = p.declared && len(fixtureMap(schema["properties"])) == 0
		}
	}
	return p
}

type googleWire struct{ image, signature, result, tool, blocked, declared bool }

func googleAlias(m wireMap, camel, snake string) any {
	a, hasA := m[camel]
	b, hasB := m[snake]
	if hasA && hasB && !reflect.DeepEqual(a, b) {
		return nil
	}
	if hasA {
		return a
	}
	return b
}

func inspectGoogleWire(m wireMap) googleWire {
	var p googleWire
	contents := fixtureList(m["contents"])
	if len(contents) == 0 {
		return p
	}
	first := fixtureMap(contents[0])
	parts := fixtureList(first["parts"])
	if first["role"] != "user" || len(parts) == 0 {
		return p
	}
	prompt := fixtureMap(parts[0])["text"]
	p.blocked = prompt == "LOCAL_GEMINI_BLOCK" && len(parts) == 1 && len(contents) == 1
	if len(parts) != 2 || prompt != "LOCAL_GEMINI_TOOL" {
		return p
	}
	image := fixtureMap(fixtureMap(parts[1])["inlineData"])
	p.image = googleAlias(image, "mimeType", "mime_type") == "image/png" && (image["data"] == clientPNG || image["data"] == strings.NewReplacer("/", "_", "+", "-").Replace(clientPNG))
	p.tool = len(contents) == 1
	for _, t := range fixtureList(m["tools"]) {
		for _, v := range fixtureList(fixtureMap(t)["functionDeclarations"]) {
			fn := fixtureMap(v)
			p.declared = p.declared || fn["name"] == "read_sample" && reflect.DeepEqual(googleAlias(fn, "parametersJsonSchema", "parameters_json_schema"), wireMap{"type": "object", "properties": wireMap{"slot": wireMap{"type": "integer"}}})
		}
	}
	if len(contents) != 3 {
		return p
	}
	model, user := fixtureMap(contents[1]), fixtureMap(contents[2])
	calls, results := fixtureList(model["parts"]), fixtureList(user["parts"])
	if model["role"] != "model" || user["role"] != "user" || len(calls) != 1 || len(results) != 1 {
		return p
	}
	callPart := fixtureMap(calls[0])
	call := fixtureMap(callPart["functionCall"])
	p.signature = call["name"] == "read_sample" && fixtureMap(call["args"])["slot"] == float64(1) && callPart["thoughtSignature"] == "c2lnbmF0dXJl"
	response := fixtureMap(fixtureMap(results[0])["functionResponse"])
	p.result = response["name"] == "read_sample" && fixtureMap(response["response"])["ok"] == true
	return p
}

func strictReceipt(v any) bool {
	format := fixtureMap(v)
	return format["strict"] == true && format["name"] == "receipt" && reflect.DeepEqual(format["schema"], wireMap{
		"type": "object", "properties": wireMap{"ok": wireMap{"type": "boolean"}}, "required": []any{"ok"}, "additionalProperties": false,
	})
}

func declaredRead(tools []any, chat bool) bool {
	if len(tools) != 1 {
		return false
	}
	fn := fixtureMap(tools[0])
	if fn["type"] != "function" {
		return false
	}
	if chat {
		fn = fixtureMap(fn["function"])
	}
	return fn["name"] == "read_sample" && fn["strict"] == true && reflect.DeepEqual(fn["parameters"], wireMap{
		"type": "object", "properties": wireMap{"slot": wireMap{"type": "integer"}}, "required": []any{"slot"}, "additionalProperties": false,
	})
}
