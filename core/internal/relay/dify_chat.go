package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// Dify binds the application to its key. The end user and conversation must
// never be copied from another request, an override, or the public model.
type difyChatAdapter struct{ suppressUsage bool }

func ValidDifyParameters(raw string) bool {
	s := strings.TrimSpace(raw)
	return s == "" || s == "{}"
}

func difyInput(req map[string]any) (query string, suppress bool, missing string) {
	for name, value := range req {
		switch name {
		case "model", "messages":
		case "n":
			if _, ok := chatIntegerInRange(value, 1, 1); !ok {
				return "", false, name
			}
		case "stream":
			if _, ok := value.(bool); !ok {
				return "", false, name
			}
		case "stream_options":
			cfg, _ := value.(map[string]any)
			include, ok := cfg["include_usage"].(bool)
			if req["stream"] != true || len(cfg) != 1 || !ok {
				return "", false, name
			}
			suppress = !include
		default:
			return "", false, name
		}
	}
	messages, _ := req["messages"].([]any)
	if len(messages) != 1 {
		return "", false, "messages"
	}
	message, _ := messages[0].(map[string]any)
	if len(message) != 2 || message["role"] != "user" {
		return "", false, "messages"
	}
	switch v := message["content"].(type) {
	case string:
		query = v
	case []any:
		if len(v) == 1 {
			block, _ := v[0].(map[string]any)
			if len(block) == 2 && block["type"] == "text" {
				query, _ = block["text"].(string)
			}
		}
	}
	if strings.TrimSpace(query) == "" {
		return "", false, "messages"
	}
	return query, suppress, ""
}

func (a *difyChatAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	if ch == nil || ch.Provider != ProviderDifyChat || !nonblank(req["model"]) || !ch.admitsFixedChat(stringValue(req["model"])) || !ValidCloudAPIKey(credential) {
		return nil, unavailableFeature("deployment")
	}
	query, suppress, missing := difyInput(req)
	if missing != "" {
		return nil, unavailableFeature(missing)
	}
	requested, _ := req["stream"].(bool)
	if stream != requested {
		return nil, unavailableFeature("stream")
	}
	mode := "blocking"
	if stream {
		mode = "streaming"
	}
	body, err := json.Marshal(map[string]any{
		"query": query, "inputs": map[string]any{}, "response_mode": mode,
		"user": newRequestID(), "auto_generate_name": false,
	})
	if err != nil {
		return nil, unavailableFeature("messages")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, difyChatRoot+"/v1/chat-messages", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+credential)
	r.Header.Set("Content-Type", "application/json")
	a.suppressUsage = suppress
	return r, nil
}
