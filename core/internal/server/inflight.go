package server

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func ingressClass(c *gin.Context) string {
	path := c.Request.URL.Path
	switch {
	case path == "/v1/realtime" || path == "/v1/responses" && c.Request.Method == http.MethodGet:
		return "ws"
	case strings.Contains(path, "/images/"), strings.Contains(path, "/audio/"), strings.Contains(path, "/videos"), strings.Contains(path, "/video/"), strings.Contains(path, "/mj/"):
		if c.Request.Method == http.MethodGet {
			return "poll"
		}
		return "media"
	case strings.HasSuffix(path, ":streamGenerateContent"):
		return "long"
	default:
		return "interactive"
	}
}

// Count new calls, including failed handshakes, but never count polling,
// downloads, control operations or a model directory read as a new call.
func invocationIngress(c *gin.Context, class string) bool {
	if c.Request.Method != http.MethodPost {
		return class == "ws"
	}
	switch c.FullPath() {
	case "/v1/responses/:id/cancel", "/mj/task/list-by-condition", "/api", "/v1/plugin/:rid/assets":
		return false
	}
	return true
}

func maxInflightMiddleware(r *relay.Relay) gin.HandlerFunc {
	if r == nil {
		return nil
	}
	return func(c *gin.Context) {
		class := ingressClass(c)
		status := http.StatusInternalServerError // Gin recovery is outside this handler.
		if invocationIngress(c, class) {
			r.BeginIngress()
			defer func() { r.EndIngress(status) }()
		}
		if r.Entrance != nil {
			release, ok := r.EnterRequest(c, class)
			if !ok {
				status = http.StatusTooManyRequests
				r.ObserveRejection(status)
				c.Header("Retry-After", "1")
				c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"message": "server busy: max inflight requests exceeded", "type": "rate_limit_error"}})
				return
			}
			defer release()
		}
		c.Next()
		status = c.Writer.Status()
		if status == 429 || status == 503 {
			r.ObserveRejection(status)
		}
	}
}
