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
	if strings.HasPrefix(path, "/v2/query/") || strings.Contains(path, "/mj/task/") || path == "/suno/fetch" || strings.HasSuffix(path, "/api/common/v3/get_result_v2") {
		return "poll"
	}
	return "media"
}

func playgroundIngressClass(c *gin.Context) string {
	switch c.FullPath() {
	case pg2026RelayPrefix + "/v1/chat/completions":
		return "decode"
	case "/api/v1/playground-2026/prompt-optimize":
		// The internal completion is always non-streaming.
		return "interactive"
	default:
		return mediaClass(c)
	}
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
		strings.Contains(path, "/videos"), strings.Contains(path, "/video/"), strings.Contains(path, "/mj/"), strings.HasPrefix(path, "/suno/"),
		strings.Contains(path, "/tts/"), strings.Contains(path, "/tools-sync/"),
		strings.Contains(path, "/multimodal-generation/"), path == "/api/v3/contents/generations", strings.Contains(path, "/wand/"):
		return mediaClass(c)
	case path == geminiBetaAction && relay.VendorFamily(c.Request.Context()) == "google",
		strings.HasPrefix(c.FullPath(), "/google/v1beta/models/"),
		strings.Contains(c.FullPath(), "/publishers/google/models/"),
		strings.HasSuffix(c.FullPath(), "/models/:id/operations/:task_id"):
		return mediaClass(c)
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

// Count new calls, including failed handshakes, but never count polling,
// downloads, control operations or a model directory read as a new call.
func invocationIngress(c *gin.Context, class string) bool {
	if class == "poll" {
		return false
	}
	if c.Request.Method != http.MethodPost {
		return class == "ws"
	}
	if strings.HasSuffix(c.FullPath(), "/mj/task/list-by-condition") {
		return false
	}
	switch c.FullPath() {
	case "/v1/responses/:id/cancel", "/suno/fetch", "/api", "/v1/plugin/:rid/assets", "/api/v1/playground-2026/assets/persist":
		return false
	}
	return true
}

func maxInflightMiddleware(r *relay.Relay) gin.HandlerFunc {
	return inflightByClass(r, ingressClass)
}

func inflightByClass(r *relay.Relay, classify func(*gin.Context) string) gin.HandlerFunc {
	if r == nil {
		return nil
	}
	return func(c *gin.Context) {
		class := classify(c)
		status := http.StatusInternalServerError // Gin recovery is outside this handler.
		if invocationIngress(c, class) {
			r.BeginIngress()
			defer func() { r.EndIngress(status) }()
		}
		if r.Entrance != nil {
			var org uint64
			if claims, ok := optionalClaims(c); ok {
				// Studio is authenticated before admission. Its managed API
				// key is created or rechecked only after a slot opens.
				org = claims.OrgID
			}
			release, ok := r.EnterRequest(c, class, org)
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
