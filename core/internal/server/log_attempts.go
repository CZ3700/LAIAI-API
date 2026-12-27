package server

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

// The organization endpoint is always scoped, even when a staff user also
// has an active membership. It never accepts an organization from the URL.
func (s *Server) logAttempts(c *gin.Context) {
	cl, ok := optionalClaims(c)
	if !ok || cl.OrgID == 0 {
		fail(c, 401, "session required")
		return
	}
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	db := s.readOnly().WithContext(ctx)
	var rec struct {
		RequestID string
		Attempts  int
	}
	q := func(db *gorm.DB) error {
		return db.Select("request_id,attempts").Where("org_id=? AND id=?", cl.OrgID, id).Take(&rec).Error
	}
	err := q(invocation.HotTable(db))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = q(invocation.ArchiveTable(db))
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "log not found")
		return
	}
	if err != nil {
		fail(c, 503, "trace unavailable")
		return
	}
	origin, err := task.TraceOrigin(ctx, db, cl.OrgID, rec.RequestID)
	if err != nil {
		fail(c, 503, "trace unavailable")
		return
	}
	rows, err := invocation.LoadAttempts(ctx, db, cl.OrgID, origin)
	if err != nil {
		fail(c, 503, "trace unavailable")
		return
	}
	if rows == nil {
		rows = []invocation.Attempt{}
	}
	c.Header("Cache-Control", "private, no-store")
	result := gin.H{"request_id": origin, "attempts": rows, "recorded": len(rows), "expected": rec.Attempts, "complete": rec.Attempts > 0 && len(rows) == rec.Attempts}
	if rec.RequestID != origin {
		result["task_id"] = rec.RequestID
	}
	c.JSON(200, result)
}

func (s *Server) internalRelayMetrics(c *gin.Context) {
	if s.relay == nil {
		fail(c, 503, "metrics unavailable")
		return
	}
	snapshot := s.relay.Metrics()
	if seconds, ok := s.taskService.OldestPendingSeconds(c.Request.Context()); ok {
		snapshot["oldest_pending_seconds"] = seconds
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, snapshot)
}
