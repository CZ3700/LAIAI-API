package server

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
)

const pg2026RelayPrefix = "/api/v1/playground-2026/relay"

// injectPlaygroundManagedKey authenticates the session user, finds or creates
// their zero-plaintext managed API key ("创作中心2026", only_playground_2026=1),
// attaches it to the request context, and strips the proxy path prefix so the
// existing relay/task handlers see canonical /v1/* paths.
func (s *Server) injectPlaygroundManagedKey() gin.HandlerFunc {
	return func(c *gin.Context) {
		claims := mustClaims(c)
		if claims == nil || claims.OrgID == 0 || claims.UserID == 0 {
			fail(c, http.StatusUnauthorized, "session required")
			return
		}
		key, err := identity.EnsureManagedPlaygroundKey(
			c.Request.Context(),
			s.db,
			claims.OrgID,
			claims.UserID,
			s.now().UTC(),
		)
		if err != nil {
			s.Log().Error("ensure managed playground key failed", "user_id", claims.UserID, "err", err)
			fail(c, http.StatusInternalServerError, "无法初始化创作中心专用凭证")
			return
		}
		ctx := identity.WithPreVerifiedAPIKey(c.Request.Context(), key)
		c.Request = c.Request.WithContext(ctx)
		if rest, ok := strings.CutPrefix(c.Request.URL.Path, pg2026RelayPrefix); ok && rest != "" {
			c.Request.URL.Path = rest
		}
		if c.Request.URL.RawPath != "" {
			if rest, ok := strings.CutPrefix(c.Request.URL.RawPath, pg2026RelayPrefix); ok && rest != "" {
				c.Request.URL.RawPath = rest
			}
		}
		c.Next()
	}
}

func (s *Server) pg2026RelayUnavailable(c *gin.Context) {
	fail(c, http.StatusServiceUnavailable, "relay service unavailable")
}
