package server

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

func (s *Server) adminMappingConflicts(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	after, ea := strconv.ParseUint(c.DefaultQuery("after", "0"), 10, 64)
	limit, el := strconv.ParseUint(c.DefaultQuery("limit", "50"), 10, 8)
	if ea != nil || el != nil || limit < 1 || limit > 100 {
		fail(c, http.StatusBadRequest, "invalid channel cursor or limit")
		return
	}
	if s.relay == nil {
		fail(c, http.StatusServiceUnavailable, "relay not configured")
		return
	}
	report, err := s.relay.MappingReport(c.Request.Context(), after, int(limit))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "route snapshot unavailable")
		return
	}
	c.JSON(http.StatusOK, report)
}
