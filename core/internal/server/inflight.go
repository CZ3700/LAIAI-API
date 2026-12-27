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

func maxInflightMiddleware(r *relay.Relay) gin.HandlerFunc {
	if r == nil || r.Entrance == nil {
		return nil
	}
	return func(c *gin.Context) {
		release, ok := r.EnterRequest(c, ingressClass(c))
		if !ok {
			r.ObserveRejection(429)
			c.Header("Retry-After", "1")
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": gin.H{"message": "server busy: max inflight requests exceeded", "type": "rate_limit_error"}})
			return
		}
		defer release()
		c.Next()
		if status := c.Writer.Status(); status == 429 || status == 503 {
			r.ObserveRejection(status)
		}
	}
}
