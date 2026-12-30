package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

const ModeInteractions RelayMode = "interactions"

func googleVersion(path string) string {
	if strings.HasPrefix(path, "/v1beta/") {
		return "v1beta"
	}
	return "v1"
}

func (v *vendorIngress) operationName() string {
	if v.family != "gemini" {
		return "messages"
	}
	if v.interactions {
		return string(ModeInteractions)
	}
	return "generate_content"
}

func validGoogleModel(model string) bool {
	if model == "" || len(model) > 256 || model == "." || model == ".." {
		return false
	}
	for _, ch := range model {
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("._-@", ch) {
			continue
		}
		return false
	}
	return true
}

// Only the approved channel supplies the origin. The API version and action
// are enums, and the mapped model occupies one path segment.
func (v *vendorIngress) googleRequest(ctx context.Context, ch *Channel, credential, mapped string, count bool) (*http.Request, error) {
	base, err := url.Parse(ch.BaseURL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.RawPath != "" || !validGoogleModel(mapped) || v.version != "v1" && v.version != "v1beta" {
		return nil, unavailableFeature("model")
	}
	root := strings.TrimRight(base.Path, "/")
	root = strings.TrimSuffix(strings.TrimSuffix(root, "/v1beta"), "/v1")
	base.Path = root + "/" + v.version
	payload := maps.Clone(v.input)
	switch {
	case count:
		base.Path += "/models/" + mapped + ":countTokens"
		if req, ok := payload["generateContentRequest"].(map[string]any); ok {
			request := maps.Clone(req)
			request["model"] = "models/" + mapped
			payload["generateContentRequest"] = request
		}
	case v.interactions:
		base.Path += "/interactions"
		payload["model"] = mapped
		payload["store"] = v.input["store"] == true
	case v.stream:
		base.Path += "/models/" + mapped + ":streamGenerateContent"
		base.RawQuery = "alt=sse"
	default:
		base.Path += "/models/" + mapped + ":generateContent"
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base.String(), bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Goog-Api-Key", credential)
	if v.stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	return req, nil
}

func (v *vendorIngress) inspectCount() bool {
	if len(v.input) != 1 {
		return false
	}
	in := v.input
	if val, ok := in["generateContentRequest"]; ok {
		in, ok = val.(map[string]any)
		if !ok || !vendorControlsAllowed(in, "gemini") || in["cachedContent"] != nil || in["cached_content"] != nil || !normalizeGenerate(in) {
			return false
		}
		if m, present := in["model"]; present && m != v.model && m != "models/"+v.model {
			return false
		}
	}
	contents, ok := in["contents"].([]any)
	return ok && len(contents) > 0
}

func (v *vendorIngress) decodeGemini(c *gin.Context, raw []byte) ([]byte, func()) {
	var body []byte
	var err error
	if v.interactions {
		v.model, v.stream, body, err = geminiInteractionsToOpenAIRequest(raw)
		if !v.inspectInteraction() {
			err = geminiBadArgErr("invalid interaction")
		}
	} else {
		body, err = v.projectGoogle()
	}
	if err != nil {
		geminiErr(c, 400, "INVALID_ARGUMENT", "invalid Gemini request or tool association")
		return nil, nil
	}
	orig := c.Writer
	gw := &geminiInboundWriter{ResponseWriter: orig, stream: v.stream, model: v.model}
	c.Writer = gw
	return body, func() {
		c.Writer = orig
		if c.Request.Context().Err() == nil {
			gw.finalize()
		}
	}
}

// A Part's original bytes and order stay with the native request. Here we
// derive an independent projection for token holds and compatible bridges.
// Normalize only documented fields at the appropriate object level.
// Two spellings of a control are ambiguous even when one is null.
func googleAlias(m map[string]any, canonical, alias string) bool {
	value, exists := m[alias]
	if !exists {
		return true
	}
	if _, dup := m[canonical]; dup {
		return false
	}
	m[canonical] = value
	delete(m, alias)
	return true
}

func googleCollision(in map[string]any, a, b string) bool {
	_, left := in[a]
	_, right := in[b]
	return left && right
}

func normalizeGenerate(in map[string]any) bool {
	if googleCollision(in, "systemInstruction", "system_instruction") || googleCollision(in, "toolConfig", "tool_config") || !googleAlias(in, "generationConfig", "generation_config") {
		return false
	}
	cfg, exists := in["generationConfig"]
	if !exists {
		return true
	}
	gen, ok := cfg.(map[string]any)
	if !ok {
		return false
	}
	for _, pair := range [][2]string{
		{"maxOutputTokens", "max_output_tokens"}, {"candidateCount", "candidate_count"},
		{"topP", "top_p"}, {"topK", "top_k"}, {"thinkingConfig", "thinking_config"},
		{"responseMimeType", "response_mime_type"}, {"responseSchema", "response_schema"},
		{"responseJsonSchema", "response_json_schema"}, {"responseModalities", "response_modalities"},
		{"imageConfig", "image_config"}, {"responseLogprobs", "response_logprobs"},
		{"frequencyPenalty", "frequency_penalty"}, {"presencePenalty", "presence_penalty"},
		{"stopSequences", "stop_sequences"},
	} {
		if !googleAlias(gen, pair[0], pair[1]) {
			return false
		}
	}
	if cfg, ok := gen["thinkingConfig"].(map[string]any); ok {
		return googleAlias(cfg, "thinkingBudget", "thinking_budget") &&
			googleAlias(cfg, "includeThoughts", "include_thoughts") &&
			googleAlias(cfg, "thinkingLevel", "thinking_level")
	}
	return true
}

func (v *vendorIngress) projectGoogle() ([]byte, error) {
	const bad = geminiBadArgErr("invalid content")
	in := v.input
	if !normalizeGenerate(in) {
		return nil, bad
	}
	contents, ok := in["contents"].([]any)
	if !ok || len(contents) == 0 {
		return nil, bad
	}
	for k, value := range in {
		switch k {
		case "contents", "systemInstruction", "tools", "toolConfig", "generationConfig":
		case "model", "stream", "previous_interaction_id", "store", "steps", "thoughtSignature":
			return nil, bad
		case "cachedContent":
			if !nonblank(value) {
				return nil, bad
			}
			v.nativeOnly(k)
		case "cached_content":
			return nil, bad
		default:
			v.nativeOnly(k)
		}
	}
	out := map[string]any{"model": v.model, "stream": v.stream}
	if g, present := in["generationConfig"]; present {
		gen, ok := g.(map[string]any)
		if !ok {
			return nil, bad
		}
		applyGeminiGenConfig(gen, out)
		for k := range gen {
			switch k {
			case "candidateCount", "candidate_count":
				if _, duplicate := out["n"]; duplicate {
					return nil, bad
				}
				n, ok := vendorInteger(gen, k, 1, maxChoiceCount)
				if !ok {
					return nil, bad
				}
				out["n"] = n
				if n > 1 {
					v.nativeOnly(k)
				}
			case "maxOutputTokens", "max_output_tokens":
				if _, ok := vendorInteger(gen, k, 1, maxOutputTokensCeiling); !ok {
					return nil, bad
				}
			case "temperature", "topP", "top_p":
			case "responseMimeType", "responseSchema", "responseSchemaJson", "responseJsonSchema", "thinkingConfig", "thinking_config":
				v.nativeOnly(k)
			case "responseModalities", "imageConfig":
				// Preserve the existing stateless image-generation alias. Forward
				// all requested settings when a Gemini backend is available.
				out[k] = gen[k]
			default:
				v.nativeOnly(k)
			}
		}
	}
	msgs := []map[string]any{}
	if sys, ok := in["systemInstruction"].(map[string]any); ok {
		parts, ok := sys["parts"].([]any)
		if !ok || len(parts) == 0 {
			return nil, bad
		}
		for _, raw := range parts {
			p, _ := raw.(map[string]any)
			if len(p) != 1 || p["text"] == nil || len(parts) > 1 {
				v.nativeOnly("systemInstruction")
			}
		}
		msgs = append(msgs, map[string]any{"role": "system", "content": joinGeminiPartsText(parts)})
	} else if in["systemInstruction"] != nil {
		return nil, bad
	}
	calls := newGoogleCalls()
	for turn, item := range contents {
		msg, ok := item.(map[string]any)
		if !ok {
			return nil, bad
		}
		role := stringValue(msg["role"])
		switch role {
		case "model":
			role = "assistant"
		case "user", "":
			role = "user"
		case "function":
			role = "user"
		default:
			return nil, bad
		}
		parts, ok := msg["parts"].([]any)
		if !ok || len(parts) == 0 {
			return nil, bad
		}
		text := []string{}
		var tools []map[string]any
		returned := false
		for idx, raw := range parts {
			p, ok := raw.(map[string]any)
			if !ok || len(p) == 0 {
				return nil, bad
			}
			for k, x := range p {
				switch k {
				case "thoughtSignature", "thought_signature":
					if !nonblank(x) || role != "assistant" {
						return nil, bad
					}
					v.nativeOnly(k)
				case "text", "functionCall", "functionResponse":
				case "inlineData", "inline_data", "fileData", "file_data", "thought", "executableCode", "codeExecutionResult", "videoMetadata":
					v.nativeOnly(k)
				default:
					v.nativeOnly(k)
				}
			}
			fields := googlePartFields(p)
			if fields == 0 && role == "assistant" && detachedGoogleSignature(p) && idx > 0 {
				v.nativeOnly("thoughtSignature")
				continue
			}
			if fields != 1 {
				return nil, bad
			}
			switch {
			case p["functionCall"] != nil:
				if role != "assistant" {
					return nil, bad
				}
				f, ok := p["functionCall"].(map[string]any)
				if !ok {
					return nil, bad
				}
				id, ok := calls.add(f, turn, idx)
				if !ok {
					return nil, bad
				}
				args, ok := f["args"].(map[string]any)
				if !ok && f["args"] != nil {
					return nil, bad
				}
				if args == nil {
					args = map[string]any{}
				}
				data, err := json.Marshal(args)
				if err != nil {
					return nil, bad
				}
				tools = append(tools, map[string]any{"type": "function", "id": id, "function": map[string]any{"name": f["name"], "arguments": string(data)}})
				for k := range f {
					if k != "name" && k != "id" && k != "args" {
						v.nativeOnly(k)
					}
				}
			case p["functionResponse"] != nil:
				if role != "user" {
					return nil, bad
				}
				f, ok := p["functionResponse"].(map[string]any)
				if !ok {
					return nil, bad
				}
				id, ok := calls.result(f)
				if !ok {
					return nil, bad
				}
				if _, ok := f["response"].(map[string]any); !ok {
					return nil, bad
				}
				for k := range f {
					if k != "name" && k != "id" && k != "response" {
						v.nativeOnly(k)
					}
				}
				data, _ := json.Marshal(f["response"])
				msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": id, "content": string(data)})
				returned = true
			case p["text"] != nil:
				x, ok := p["text"].(string)
				if !ok {
					return nil, bad
				}
				text = append(text, x)
			default:
				v.nativeOnly("parts")
			}
		}
		if len(text) > 1 || len(tools) > 0 && len(text) > 0 || returned && len(text) > 0 {
			v.nativeOnly("parts")
		}
		if !returned || len(text) > 0 {
			projected := map[string]any{"role": role, "content": strings.Join(text, "\n")}
			if len(tools) > 0 {
				projected["tool_calls"] = tools
			}
			msgs = append(msgs, projected)
		}
	}
	if len(calls.pending) != 0 {
		return nil, bad
	}
	if !v.googleTools(out) {
		return nil, bad
	}
	out["messages"] = msgs
	return json.Marshal(out)
}

func googlePartFields(p map[string]any) int {
	n := 0
	for _, k := range []string{"text", "functionCall", "functionResponse", "inlineData", "fileData", "inline_data", "file_data", "executableCode", "codeExecutionResult"} {
		if _, ok := p[k]; ok {
			n++
		}
	}
	return n
}

func detachedGoogleSignature(p map[string]any) bool {
	return len(p) == 1 && (nonblank(p["thoughtSignature"]) || nonblank(p["thought_signature"]))
}

func validGoogleCall(f map[string]any) bool {
	id, present := f["id"]
	return nonblank(f["name"]) && len(stringValue(f["name"])) <= 256 && (!present || nonblank(id) && len(stringValue(id)) <= 512)
}

type googleCalls struct {
	pending map[string]string
	used    map[string]bool
}

func newGoogleCalls() *googleCalls { return &googleCalls{map[string]string{}, map[string]bool{}} }
func (g *googleCalls) add(f map[string]any, turn, idx int) (string, bool) {
	name := stringValue(f["name"])
	id := stringValue(f["id"])
	if !validGoogleCall(f) {
		return "", false
	}
	if id == "" {
		id = fmt.Sprintf("call_gemini_%d_%d", turn, idx)
	}
	if g.used[id] || len(id) > 512 {
		return "", false
	}
	g.used[id] = true
	g.pending[id] = name
	return id, true
}
func (g *googleCalls) result(f map[string]any) (string, bool) {
	name := stringValue(f["name"])
	id := stringValue(f["id"])
	if name == "" || f["id"] != nil && id == "" {
		return "", false
	}
	if id == "" {
		for candidate, fn := range g.pending {
			if fn != name {
				continue
			}
			if id != "" {
				return "", false
			}
			id = candidate
		}
	}
	if id == "" || g.pending[id] != name {
		return "", false
	}
	delete(g.pending, id)
	return id, true
}

func (v *vendorIngress) googleTools(out map[string]any) bool {
	if val, ok := v.input["tools"]; ok {
		groups, ok := val.([]any)
		if !ok {
			return false
		}
		var tools []map[string]any
		for _, raw := range groups {
			group, ok := raw.(map[string]any)
			if !ok {
				return false
			}
			decls, ok := group["functionDeclarations"].([]any)
			if !ok || len(group) != 1 {
				v.nativeOnly("tools")
				v.managed = true
				continue
			}
			for _, d := range decls {
				fn, ok := d.(map[string]any)
				if !ok || !nonblank(fn["name"]) {
					return false
				}
				f := maps.Clone(fn)
				for k := range fn {
					switch k {
					case "name", "description":
					case "parameters":
						f["parameters"] = googleToJSONSchema(fn[k], false)
					case "parametersJsonSchema", "parameters_json_schema":
						if fn["parameters"] != nil {
							return false
						}
						f["parameters"] = f[k]
						delete(f, k)
					default:
						v.nativeOnly(k)
					}
				}
				tools = append(tools, map[string]any{"type": "function", "function": f})
			}
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	if conf, exists := v.input["toolConfig"]; exists {
		m, ok := conf.(map[string]any)
		if !ok {
			return false
		}
		fc, ok := m["functionCallingConfig"].(map[string]any)
		if !ok || len(m) != 1 {
			v.nativeOnly("toolConfig")
			return true
		}
		for k := range fc {
			if k != "mode" && k != "allowedFunctionNames" {
				v.nativeOnly(k)
			}
		}
		switch fc["mode"] {
		case "AUTO":
			out["tool_choice"] = "auto"
		case "NONE":
			out["tool_choice"] = "none"
		case "ANY":
			out["tool_choice"] = "required"
		default:
			v.nativeOnly("toolConfig")
		}
		if names, ok := fc["allowedFunctionNames"].([]any); ok && len(names) > 0 {
			if len(names) == 1 && fc["mode"] == "ANY" && nonblank(names[0]) {
				out["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": names[0]}}
			} else {
				v.nativeOnly("allowedFunctionNames")
			}
		}
	}
	return true
}

// Schema keywords only. Property names and literal values can be case sensitive.
func googleToJSONSchema(val any, properties bool) any {
	m, ok := val.(map[string]any)
	if !ok {
		return val
	}
	out := maps.Clone(m)
	for k, v := range m {
		switch {
		case properties:
			out[k] = googleToJSONSchema(v, false)
		case k == "properties":
			out[k] = googleToJSONSchema(v, true)
		case k == "items":
			out[k] = googleToJSONSchema(v, false)
		case k == "type" && nonblank(v):
			out[k] = strings.ToLower(stringValue(v))
		}
	}
	return out
}
