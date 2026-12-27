package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
)

// A fresh instance belongs to a single dispatch. None of this state is
// installed on a shared channel, retry plan or model entry.
type ollamaAdapter struct {
	model         string
	tools         map[string]bool
	suppressUsage bool
}

func ollamaEndpoint(provider, root string) string {
	if provider != "ollama" && provider != ProviderAdvancedCustom {
		return ""
	}
	u, err := url.Parse(root)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(root, "?#%\\") {
		return ""
	}
	prefix := strings.TrimSuffix(u.Path, "/")
	if prefix != "" && (prefix != path.Clean(prefix) || prefix == "/") {
		return ""
	}
	u.Path = strings.TrimSuffix(prefix, "/v1") + "/api/chat"
	return u.String()
}

// ValidOllamaTarget checks the native endpoint shape. The regular advanced
// channel address policy still applies at configuration and dial time.
func ValidOllamaTarget(provider, root string) bool {
	return ollamaEndpoint(provider, root) != ""
}

func ollamaRoute(ch *Channel) bool {
	return ch != nil && ch.Converter == ConverterToOllama && ch.OwnerOrgID == 0 && ch.UpstreamPath == "" && ch.DefaultForwardRuleID == 0 && !usesExtension(ch) && ValidOllamaTarget(ch.Provider, ch.BaseURL)
}

func (a *ollamaAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	if !ollamaRoute(ch) || ch.ModelForwardRuleID(stringValue(req["model"])) != 0 {
		return nil, unavailableFeature("operation")
	}
	p, missing := projectOllama(req)
	if missing != "" {
		return nil, unavailableFeature(missing)
	}
	if v, ok := req["stream"]; ok && v != stream {
		return nil, unavailableFeature("stream")
	}
	if _, ok := req["stream_options"]; ok && !stream {
		return nil, unavailableFeature("stream_options")
	}
	p.body["stream"] = stream
	raw, err := json.Marshal(p.body)
	if err != nil {
		return nil, unavailableFeature("messages")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, ollamaEndpoint(ch.Provider, ch.BaseURL), bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	if credential != "" {
		r.Header.Set("Authorization", "Bearer "+credential)
	}
	*a = p.binding
	return r, nil
}

type ollamaProjection struct {
	body    map[string]any
	binding ollamaAdapter
}

func ollamaFields(m map[string]any, names ...string) bool {
	for key := range m {
		if !slices.Contains(names, key) {
			return false
		}
	}
	return m != nil
}

func ollamaInteger(v any, low, high int) (int, bool) {
	n, ok := toInt(v)
	if f, isFloat := v.(float64); isFloat && float64(n) != f {
		return 0, false
	}
	return n, ok && n >= low && n <= high
}

func ollamaSample(value any, max float64) bool {
	var v float64
	switch n := value.(type) {
	case int:
		v = float64(n)
	case float64:
		v = n
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return false
		}
		v = f
	default:
		return false
	}
	return v >= 0 && v <= max
}

func ollamaStops(v any) ([]string, bool) {
	if s, ok := v.(string); ok {
		return []string{s}, s != ""
	}
	items, ok := v.([]any)
	if !ok || len(items) == 0 || len(items) > 4 {
		return nil, false
	}
	out := make([]string, len(items))
	for i, x := range items {
		s, ok := x.(string)
		if !ok || s == "" {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

// Run both at admission and on the final payload after model mapping and
// channel overrides. Unknown fields are never silently dropped.
func projectOllama(req map[string]any) (ollamaProjection, string) {
	var p ollamaProjection
	if !nonblank(req["model"]) {
		return p, "model"
	}
	p.binding.model = stringValue(req["model"])
	p.body = map[string]any{"model": p.binding.model}
	opts := map[string]any{}
	for k, v := range req {
		switch k {
		case "messages", "model", "tools":
		case "stream":
			if _, ok := v.(bool); !ok {
				return p, k
			}
		case "stream_options":
			cfg, _ := v.(map[string]any)
			include, ok := cfg["include_usage"].(bool)
			if !ollamaFields(cfg, "include_usage") || !ok || req["stream"] != true {
				return p, k
			}
			p.binding.suppressUsage = !include
		case "n":
			if _, ok := ollamaInteger(v, 1, 1); !ok {
				return p, k
			}
		case "tool_choice":
			if v != "auto" || req["tools"] == nil {
				return p, k
			}
		case "max_tokens", "max_completion_tokens":
			n, ok := ollamaInteger(v, 1, math.MaxInt32)
			if !ok || opts["num_predict"] != nil {
				return p, "max_tokens"
			}
			opts["num_predict"] = n
		case "seed":
			n, ok := ollamaInteger(v, 0, math.MaxInt32)
			if !ok {
				return p, k
			}
			opts[k] = n
		case "temperature", "top_p":
			max := 1.0
			if k == "temperature" {
				max = 2
			}
			if !ollamaSample(v, max) {
				return p, k
			}
			opts[k] = v
		case "stop":
			stops, ok := ollamaStops(v)
			if !ok {
				return p, k
			}
			opts[k] = stops
		default:
			return p, "operation"
		}
	}
	if len(opts) > 0 {
		p.body["options"] = opts
	}
	if raw, present := req["tools"]; present {
		tools, ok := raw.([]any)
		if !ok || len(tools) < 1 || len(tools) > maxChoiceCount {
			return p, "tools"
		}
		p.binding.tools = make(map[string]bool, len(tools))
		for _, item := range tools {
			tool, _ := item.(map[string]any)
			fn, _ := tool["function"].(map[string]any)
			name := stringValue(fn["name"])
			params, _ := fn["parameters"].(map[string]any)
			if tool["type"] != "function" || !ollamaFields(tool, "type", "function") || !ollamaFields(fn, "name", "description", "parameters") || !converseToolName.MatchString(name) || p.binding.tools[name] || params["type"] != "object" {
				return p, "tools"
			}
			if d, ok := fn["description"]; ok {
				if _, ok := d.(string); !ok {
					return p, "tools"
				}
			}
			p.binding.tools[name] = true
		}
		p.body["tools"] = tools
	}
	msgs, ok := req["messages"].([]any)
	if !ok || len(msgs) == 0 {
		return p, "messages"
	}
	out, ok := p.binding.history(msgs)
	if !ok {
		return p, "messages"
	}
	p.body["messages"] = out
	return p, ""
}

func ollamaContent(raw any, imagesAllowed bool) (string, []string, bool) {
	if text, ok := raw.(string); ok {
		return text, nil, true
	}
	parts, ok := raw.([]any)
	if !ok || len(parts) == 0 {
		return "", nil, false
	}
	var text string
	var images []string
	for i, item := range parts {
		part, _ := item.(map[string]any)
		switch part["type"] {
		case "text":
			// Native messages have one text field and no interleaving markers.
			if i != 0 || !ollamaFields(part, "type", "text") {
				return "", nil, false
			}
			text, ok = part["text"].(string)
			if !ok {
				return "", nil, false
			}
		case "image_url":
			img, _ := part["image_url"].(map[string]any)
			if !imagesAllowed || !ollamaFields(part, "type", "image_url") || !ollamaFields(img, "url") {
				return "", nil, false
			}
			mime, data, valid := parseDataURI(stringValue(img["url"]))
			if !valid || (mime != "image/jpeg" && mime != "image/png" && mime != "image/webp") || strings.ContainsAny(data, "\r\n") {
				return "", nil, false
			}
			if _, err := base64.StdEncoding.Strict().DecodeString(data); err != nil {
				return "", nil, false
			}
			images = append(images, data)
		default:
			return "", nil, false
		}
	}
	return text, images, true
}

type ollamaPendingCall struct{ id, name string }

func (a *ollamaAdapter) history(msgs []any) ([]map[string]any, bool) {
	result := make([]map[string]any, 0, len(msgs))
	var pending []ollamaPendingCall
	seen := map[string]bool{}
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		role := stringValue(m["role"])
		if (len(pending) > 0) != (role == "tool") {
			return nil, false
		}
		out := map[string]any{"role": role}
		switch role {
		case "system", "user":
			if !ollamaFields(m, "role", "content") {
				return nil, false
			}
		case "assistant":
			if !ollamaFields(m, "role", "content", "reasoning_content", "tool_calls") {
				return nil, false
			}
			if v, ok := m["reasoning_content"]; ok {
				s, ok := v.(string)
				if !ok {
					return nil, false
				}
				out["thinking"] = s
			}
			if rawCalls, present := m["tool_calls"]; present {
				calls, ok := rawCalls.([]any)
				if !ok || len(calls) == 0 || len(calls) > maxChoiceCount {
					return nil, false
				}
				mapped := make([]map[string]any, 0, len(calls))
				for i, rawCall := range calls {
					call, _ := rawCall.(map[string]any)
					fn, _ := call["function"].(map[string]any)
					name, id := stringValue(fn["name"]), stringValue(call["id"])
					if !ollamaFields(call, "type", "id", "function") || call["type"] != "function" || !ollamaFields(fn, "name", "arguments") || !a.tools[name] || !converseCallID.MatchString(id) || seen[id] {
						return nil, false
					}
					encoded, ok := fn["arguments"].(string)
					if !ok || len(encoded) > forward.MaxAdapterMetadata {
						return nil, false
					}
					args, ok := strictObject([]byte(encoded))
					if !ok {
						return nil, false
					}
					seen[id] = true
					pending = append(pending, ollamaPendingCall{id, name})
					mapped = append(mapped, map[string]any{"function": map[string]any{"index": i, "name": name, "arguments": args}})
				}
				out["tool_calls"] = mapped
			}
		case "tool":
			if !ollamaFields(m, "role", "tool_call_id", "content") || m["tool_call_id"] != pending[0].id {
				return nil, false
			}
			out["tool_name"] = pending[0].name
			pending = pending[1:]
		default:
			return nil, false
		}
		text, images, ok := ollamaContent(m["content"], role == "user")
		if !ok && !(role == "assistant" && m["content"] == nil && out["tool_calls"] != nil) {
			return nil, false
		}
		out["content"] = text
		if len(images) > 0 {
			out["images"] = images
		}
		result = append(result, out)
	}
	return result, len(pending) == 0
}
