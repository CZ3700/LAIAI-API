package server

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func mediaClass(c *gin.Context) string {
	switch c.Request.Method {
	case http.MethodGet, http.MethodHead, http.MethodDelete:
		return "poll"
	}
	path := c.FullPath()
	if strings.HasSuffix(c.Request.URL.Path, ":fetchPredictOperation") && strings.Contains(path, "/publishers/google/models/") {
		return "poll"
	}
	if strings.HasPrefix(path, "/v2/query/") || strings.HasPrefix(path, "/mj/task/") {
		return "poll"
	}
	return "media"
}

func ingressClass(c *gin.Context) string {
	path := c.FullPath()
	if path == "" {
		path = c.Request.URL.Path
	}
	switch {
	case path == "/v1/realtime" || path == "/v1/responses" && c.Request.Method == http.MethodGet:
		return "ws"
	case strings.Contains(path, "/images/"), strings.Contains(path, "/audio/"),
		strings.Contains(path, "/videos"), strings.Contains(path, "/video/"), strings.Contains(path, "/mj/"),
		strings.Contains(path, "/tts/"), strings.Contains(path, "/tools-sync/"),
		strings.Contains(path, "/multimodal-generation/"), path == "/api/v3/contents/generations", strings.Contains(path, "/wand/"):
		return mediaClass(c)
	case strings.HasSuffix(c.Request.URL.Path, ":predictLongRunning") && (strings.HasPrefix(path, "/v1beta/models/") ||
		strings.HasPrefix(path, "/google/v1beta/models/") || strings.Contains(path, "/publishers/google/models/")):
		return "media"
	case strings.HasSuffix(c.Request.URL.Path, ":fetchPredictOperation") && strings.Contains(path, "/publishers/google/models/"):
		return "poll"
	case strings.HasPrefix(path, "/v1/responses/:id"):
		return "poll"
	case strings.HasSuffix(c.Request.URL.Path, ":streamGenerateContent"):
		return "long"
	case strings.HasSuffix(c.Request.URL.Path, ":generateContent"), strings.HasSuffix(path, "/completions"),
		strings.HasSuffix(path, "/messages"), strings.HasSuffix(path, "/interactions"),
		strings.HasSuffix(path, "/responses"), path == "/v1/responses/compact", path == "/v1/edits":
		return "decode"
	default:
		return "interactive"
	}
}

func maxInflightMiddleware(r *relay.Relay) gin.HandlerFunc {
	return inflightByClass(r, ingressClass)
}

func inflightByClass(r *relay.Relay, classify func(*gin.Context) string) gin.HandlerFunc {
	if r == nil || r.Entrance == nil {
		return nil
	}
	return func(c *gin.Context) {
		release, ok := r.EnterRequest(c, classify(c))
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
