package relay

import (
	"encoding/json"
	"strings"

	"github.com/gin-gonic/gin"
)

func (r *Relay) HandleResponsesCompact(c *gin.Context) {
	r.handleResponsesOperation(c, &protocolEnvelope{operation: ModeResponsesCompact})
}

// A compacted window is a sequence of input items, not assistant text. Never
// interpret, decode, truncate or include the encrypted value in an error.
func validateCompactWindow(items []json.RawMessage) bool {
	hasCompact := false
	for _, raw := range items {
		var item responseItem
		if json.Unmarshal(raw, &item) != nil || item.Status != "" && item.Status != "completed" {
			return false
		}
		switch item.Kind {
		case "compaction":
			var value struct {
				Encrypted string `json:"encrypted_content"`
			}
			if json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value.Encrypted) == "" {
				return false
			}
			hasCompact = true
		case "", "message":
			switch item.Role {
			case "user", "assistant", "system", "developer":
			default:
				return false
			}
			var content any
			if json.Unmarshal(item.Content, &content) != nil {
				return false
			}
			switch content := content.(type) {
			case string:
				if content == "" {
					return false
				}
			case []any:
				if len(content) == 0 {
					return false
				}
				for _, rawPart := range content {
					part, _ := rawPart.(map[string]any)
					kind := stringValue(part["type"])
					var inspect protocolEnvelope
					if inspect.inspectPart(&protocolBlock{Kind: kind}, part, "content") != nil {
						return false
					}
				}
			default:
				return false
			}
		case "function_call":
			if item.Name == "" || item.CallID == "" || !validToolArguments(item.Arguments) {
				return false
			}
		}
	}
	return hasCompact
}
