package relay

import (
	"encoding/json"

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
		var item struct {
			Kind      string `json:"type"`
			Role      string `json:"role"`
			Encrypted string `json:"encrypted_content"`
		}
		if json.Unmarshal(raw, &item) != nil || item.Kind == "" && item.Role == "" {
			return false
		}
		if item.Kind == "compaction" {
			if item.Encrypted == "" {
				return false
			}
			hasCompact = true
		}
	}
	return hasCompact
}
