package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

const sparkRoot = "https://spark-api.xf-yun.com"

type sparkModel struct {
	path, domain string
	maxTokens    int
	system       bool
}

// The HTTP-compatible spark provider remains independent. Reject versions
// without a documented WebSocket target instead of guessing a URL.
func sparkTarget(model string) (sparkModel, bool) {
	switch model {
	case "SparkDesk", "SparkDesk-v1.1":
		return sparkModel{"/v1.1/chat", "lite", 4096, false}, true
	case "SparkDesk-v3.1":
		return sparkModel{"/v3.1/chat", "generalv3", 8192, false}, true
	case "SparkDesk-v3.5":
		return sparkModel{"/v3.5/chat", "generalv3.5", 8192, true}, true
	case "SparkDesk-v4.0":
		return sparkModel{"/v4.0/chat", "4.0Ultra", 32768, true}, true
	case "SparkDesk-max-32k":
		return sparkModel{"/chat/max-32k", "max-32k", 32768, true}, true
	case "SparkDesk-pro-128k":
		return sparkModel{"/chat/pro-128k", "pro-128k", 131072, false}, true
	}
	return sparkModel{}, false
}

type sparkKey struct{ app, secret, key string }

func sparkCredential(s string) (sparkKey, bool) {
	if len(s) > 386 {
		return sparkKey{}, false
	}
	app, tail, ok := strings.Cut(s, "|")
	secret, key, sep := strings.Cut(tail, "|")
	if !ok || !sep {
		return sparkKey{}, false
	}
	for _, part := range []string{app, secret, key} {
		if len(part) == 0 || len(part) > 128 {
			return sparkKey{}, false
		}
		for _, c := range part {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '-') {
				return sparkKey{}, false
			}
		}
	}
	return sparkKey{app, secret, key}, true
}

type sparkAdapter struct {
	model    sparkModel
	suppress bool
	body     sparkMessage
}
type sparkMessage struct {
	Header    map[string]string `json:"header,omitempty"`
	Parameter map[string]any    `json:"parameter"`
	Payload   map[string]any    `json:"payload"`
}

// The only tool-shaped field in this profile explicitly disables search.
// A future enabled tool or an external reference requires its own bound.
func boundedSparkTokens(ch *Channel, req *http.Request, obj map[string]any) (int64, bool) {
	if !ch.validCloudKeyRoute() || !strings.HasPrefix(req.URL.String(), sparkRoot+"/") || !chatHasOnlyFields(obj, "parameter", "payload") {
		return 0, false
	}
	params, _ := obj["parameter"].(map[string]any)
	settings, _ := params["chat"].(map[string]any)
	tools, _ := settings["tools"].([]any)
	if len(params) != 1 || !chatHasOnlyFields(settings, "domain", "max_tokens", "temperature", "top_k", "tools") || len(tools) != 1 {
		return 0, false
	}
	tool, _ := tools[0].(map[string]any)
	search, _ := tool["web_search"].(map[string]any)
	if len(tool) != 2 || tool["type"] != "web_search" || len(search) != 1 || search["enable"] != false {
		return 0, false
	}
	payload, _ := obj["payload"].(map[string]any)
	message, _ := payload["message"].(map[string]any)
	text, _ := message["text"].([]any)
	if len(payload) != 1 || len(message) != 1 || len(text) == 0 || !tokenTextOnly(payload, 0) {
		return 0, false
	}
	limit, ok := intBound(settings, "max_tokens", 1, maxOutputTokensCeiling)
	if !ok {
		return 0, false
	}
	return req.ContentLength + 32 + limit, true
}

func projectSpark(model string, req map[string]any) (sparkAdapter, string) {
	var a sparkAdapter
	spec, ok := sparkTarget(model)
	if !ok {
		return a, "model"
	}
	a.model = spec
	// Text-only Chat does not grant permission to search the web.
	chat := map[string]any{"domain": spec.domain, "tools": []any{map[string]any{"type": "web_search", "web_search": map[string]bool{"enable": false}}}}
	for key, v := range req {
		switch key {
		case "messages", "model":
		case "stream":
			if _, ok := v.(bool); !ok {
				return a, key
			}
		case "stream_options":
			cfg, _ := v.(map[string]any)
			include, ok := cfg["include_usage"].(bool)
			if req["stream"] != true || !ok || len(cfg) != 1 {
				return a, key
			}
			a.suppress = !include
		case "n":
			if _, ok := chatIntegerInRange(v, 1, 1); !ok {
				return a, key
			}
		case "temperature":
			if !chatSampleInRange(v, 1) || chatSampleInRange(v, 0) {
				return a, key
			}
			chat[key] = v
		case "top_k":
			n, ok := chatIntegerInRange(v, 1, 6)
			if !ok {
				return a, key
			}
			chat[key] = n
		case "max_tokens", "max_completion_tokens":
			n, ok := chatIntegerInRange(v, 1, spec.maxTokens)
			if !ok || chat["max_tokens"] != nil {
				return a, key
			}
			chat["max_tokens"] = n
		default:
			return a, key
		}
	}
	msgs, _ := req["messages"].([]any)
	expect := "user"
	for i, raw := range msgs {
		m, _ := raw.(map[string]any)
		content, ok := m["content"].(string)
		if !ok || strings.TrimSpace(content) == "" || len(m) != 2 {
			return a, "messages"
		}
		role, _ := m["role"].(string)
		if role == "system" && i == 0 && spec.system {
			continue
		}
		if role != expect {
			return a, "messages"
		}
		if role == "user" {
			expect = "assistant"
		} else {
			expect = "user"
		}
	}
	if expect != "assistant" {
		return a, "messages"
	}
	a.body.Parameter = map[string]any{"chat": chat}
	a.body.Payload = map[string]any{"message": map[string]any{"text": msgs}}
	return a, ""
}

func (a *sparkAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	model := stringValue(req["model"])
	if ch == nil || ch.Provider != ProviderSparkWS || !ch.admitsFixedChat(model) || !ValidCloudCredential(ch.Provider, credential) {
		return nil, unavailableFeature("deployment")
	}
	projected, missing := projectSpark(model, req)
	if missing != "" {
		return nil, unavailableFeature(missing)
	}
	requested, _ := req["stream"].(bool)
	if requested != stream {
		return nil, unavailableFeature("stream")
	}
	payload, err := json.Marshal(projected.body)
	if err != nil {
		return nil, unavailableFeature("messages")
	}
	*a = projected
	// Only the unsigned target and non-secret fields are visible to logging,
	// pool admission and the pre-dispatch accounting checks.
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, sparkRoot+a.model.path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	return r, nil
}
