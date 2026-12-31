package server

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
)

const pg2026RelayPrefix = "/api/v1/playground-2026/relay"

var pg2026ContentPath = regexp.MustCompile(
	`^/v1/(?:(?:videos|video/generations)/([A-Za-z0-9_-]+)|tasks/([A-Za-z0-9_-]+)/artifacts/([1-9][0-9]*))/content$`,
)

type pg2026ContentRecorder struct {
	*httptest.ResponseRecorder
	exceeded bool
}

func (w *pg2026ContentRecorder) Write(data []byte) (int, error) {
	if int64(len(data)) > pg2026MaxPersistBytes-int64(w.Body.Len()) {
		w.exceeded = true
		return 0, io.ErrShortWrite
	}
	return w.ResponseRecorder.Write(data)
}

func (w *pg2026ContentRecorder) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func (s *Server) registerPG2026TaskContent(group *gin.RouterGroup) {
	content, artifact, list := s.pg2026RelayUnavailable, s.pg2026RelayUnavailable, s.pg2026RelayUnavailable
	if service := s.taskService; service != nil {
		content, artifact, list = service.HandleContent, service.HandleArtifactContent, service.HandleArtifacts
	}
	group.GET("/v1/tasks/:id/artifacts", list)
	group.GET("/v1/tasks/:id/artifacts/:ordinal/content", artifact)
	group.HEAD("/v1/tasks/:id/artifacts/:ordinal/content", artifact)
	for _, path := range []string{"/v1/videos/:id/content", "/v1/video/generations/:id/content"} {
		group.GET(path, content)
		group.HEAD(path, content)
	}
}

func (s *Server) pg2026ManagedKey(c *gin.Context) *identity.APIKey {
	claims := mustClaims(c)
	if claims == nil || claims.OrgID == 0 || claims.UserID == 0 {
		fail(c, http.StatusUnauthorized, "session required")
		return nil
	}
	key, err := identity.EnsureManagedPlaygroundKey(
		c.Request.Context(),
		s.db,
		claims.OrgID,
		claims.UserID,
		s.now().UTC(),
	)
	if err == nil {
		return key
	}
	switch {
	case errors.Is(err, identity.ErrKeyRevoked), errors.Is(err, identity.ErrKeyExpired),
		errors.Is(err, identity.ErrNotActiveMember), errors.Is(err, identity.ErrKeyInvalid):
		fail(c, http.StatusForbidden, "创作中心专用凭证不可用，请联系管理员")
	default:
		s.Log().Error("ensure managed playground key failed", "user_id", claims.UserID, "err", err)
		fail(c, http.StatusInternalServerError, "无法初始化创作中心专用凭证")
	}
	return nil
}

// injectPlaygroundManagedKey authenticates the session user, finds or creates
// their zero-plaintext managed API key ("创作中心2026", only_playground_2026=1),
// attaches it to the request context, and strips the proxy path prefix so the
// existing relay/task handlers see canonical /v1/* paths.
func (s *Server) injectPlaygroundManagedKey() gin.HandlerFunc {
	return func(c *gin.Context) {
		key := s.pg2026ManagedKey(c)
		if key == nil {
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

// Use the existing task handlers for local artifacts, including their ownership
// and provider checks. Never turn a relative path into an outbound HTTP request.
func (s *Server) pg2026ReadTaskContent(c *gin.Context, path string) ([]byte, string, bool) {
	matches := pg2026ContentPath.FindStringSubmatch(path)
	if matches == nil {
		fail(c, http.StatusBadRequest, "invalid source_url")
		return nil, "", false
	}
	if s.taskService == nil {
		s.pg2026RelayUnavailable(c)
		return nil, "", false
	}
	key := s.pg2026ManagedKey(c)
	if key == nil {
		return nil, "", false
	}
	ctx := identity.WithPreVerifiedAPIKey(c.Request.Context(), key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid source_url")
		return nil, "", false
	}
	req.RemoteAddr = c.Request.RemoteAddr
	w := &pg2026ContentRecorder{ResponseRecorder: httptest.NewRecorder()}
	inner, _ := gin.CreateTestContext(w)
	inner.Request = req
	if matches[1] != "" {
		inner.Params = gin.Params{{Key: "id", Value: matches[1]}}
		s.taskService.HandleContent(inner)
	} else {
		inner.Params = gin.Params{{Key: "id", Value: matches[2]}, {Key: "ordinal", Value: matches[3]}}
		s.taskService.HandleArtifactContent(inner)
	}
	if w.exceeded {
		fail(c, http.StatusRequestEntityTooLarge, "upstream asset exceeds persist limit")
		return nil, "", false
	}
	if inner.IsAborted() || w.Code != http.StatusOK || w.Body.Len() == 0 {
		status := w.Code
		if status < 400 {
			status = http.StatusBadGateway
		}
		fail(c, status, "failed to read task content")
		return nil, "", false
	}
	// The download handler may have already sent 200 before an upstream
	// connection breaks. Do not persist the partial body as a finished work.
	if size := w.Header().Get("Content-Length"); size != "" && size != strconv.Itoa(w.Body.Len()) {
		fail(c, http.StatusBadGateway, "incomplete task content")
		return nil, "", false
	}
	return w.Body.Bytes(), w.Header().Get("Content-Type"), true
}
