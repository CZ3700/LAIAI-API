package relay

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func appChatAdapter(ad adapter) bool {
	switch ad.(type) {
	case *difyChatAdapter, *cozeChatAdapter:
		return true
	}
	return false
}

func AppChatProvider(provider string) bool {
	return provider == ProviderDifyChat || provider == ProviderCozeChat
}

type appChatReply struct {
	id, model                  string
	created                    int64
	started, visible, suppress bool
}

func newAppChatReply(c *gin.Context, suppress bool) appChatReply {
	return appChatReply{
		id: "chatcmpl-" + newRequestID(), model: publicModel(c, c.GetString(respModelKey)),
		created: time.Now().Unix(), suppress: suppress,
	}
}

// Emit only client-facing Chat fields. The usage observation is retained
// separately when the caller asks to suppress it on the wire.
func (s *appChatReply) render(text string, stream, done bool, counters []byte) (projectedChatChunk, error) {
	out := projectedChatChunk{done: done, textBytes: len(text), usage: counters}
	part := gin.H{}
	if !s.started {
		part["role"] = "assistant"
	}
	if text != "" {
		part["content"] = text
		s.started = true
		s.visible = s.visible || strings.TrimSpace(text) != ""
	}
	choice := gin.H{"index": 0, "finish_reason": nil}
	result := gin.H{"id": s.id, "model": s.model, "created": s.created, "choices": []gin.H{choice}}
	if stream {
		result["object"] = "chat.completion.chunk"
		choice["delta"] = part
	} else {
		result["object"] = "chat.completion"
		choice["message"] = part
	}
	if done {
		if !s.visible {
			return out, errInvalidOutput
		}
		if len(counters) > 0 && !s.suppress {
			result["usage"] = json.RawMessage(counters)
		}
		choice["finish_reason"] = "stop"
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return out, errInvalidOutput
	}
	out.data = encoded
	return out, nil
}

func ValidAppChatParameters(raw string) bool {
	s := strings.TrimSpace(raw)
	return s == "" || s == "{}"
}

func appChatInput(req map[string]any, scoped bool) (query string, suppress bool, missing string) {
	for name, value := range req {
		switch name {
		case "model", "messages":
		case "user":
			if !scoped || !validAppUser(value) {
				return "", false, name
			}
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
