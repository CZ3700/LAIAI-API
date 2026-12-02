package relay

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// ExtractAPIKey extracts the platform API key from Authorization (Bearer / Token),
// x-api-key, x-goog-api-key, or query parameter ?key= across all gateway endpoints.
func ExtractAPIKey(c *gin.Context) string {
	auth := strings.TrimSpace(c.GetHeader("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		if token := strings.TrimSpace(auth[7:]); token != "" {
			return token
		}
	}
	if len(auth) > 6 && strings.EqualFold(auth[:6], "Token ") {
		if token := strings.TrimSpace(auth[6:]); token != "" {
			return token
		}
	}
	if k := strings.TrimSpace(c.GetHeader("x-api-key")); k != "" {
		return k
	}
	if k := strings.TrimSpace(c.GetHeader("x-goog-api-key")); k != "" {
		return k
	}
	return strings.TrimSpace(c.Query("key"))
}
