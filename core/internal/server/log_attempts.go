package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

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
	s.readAttemptPage(c, cl.OrgID, false)
}

// Registered only behind the platform admin middleware. Support and
// organization membership alone never grant access to routing details.
func (s *Server) adminLogAttempts(c *gin.Context) {
	s.readAttemptPage(c, 0, true)
}

func parseAttemptCursor(c *gin.Context) (invocation.AttemptCursor, bool) {
	var cursor invocation.AttemptCursor
	values, found := c.GetQueryArray("cursor")
	if !found {
		return cursor, true
	}
	if len(values) != 1 || len(values[0]) > 21 {
		return cursor, false
	}
	a, b, ok := strings.Cut(values[0], ".")
	if !ok || !isAllDigits(a) || !isAllDigits(b) {
		return cursor, false
	}
	attempt, errA := strconv.ParseUint(a, 10, 31)
	seq, errB := strconv.ParseUint(b, 10, 31)
	if errA != nil || errB != nil || attempt == 0 || seq == 0 {
		return cursor, false
	}
	return invocation.AttemptCursor{Attempt: int(attempt), EventSeq: int(seq)}, true
}

func (s *Server) readAttemptPage(c *gin.Context, org uint64, admin bool) {
	c.Header("Cache-Control", "private, no-store")
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	after, ok := parseAttemptCursor(c)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid cursor")
		return
	}
	ctx, db := c.Request.Context(), s.readOnly()
	var rec invocation.AttemptLog
	var err error
	if admin {
		rec, err = invocation.LoadAdminAttemptLog(ctx, db, id)
	} else {
		rec, err = invocation.LoadAttemptLog(ctx, db, org, id)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "log not found")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "trace unavailable")
		return
	}
	originalID := rec.RequestID
	rec.RequestID, err = task.TraceOrigin(ctx, db, rec.OrgID, originalID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "trace unavailable")
		return
	}
	page, err := invocation.LoadAttemptPage(ctx, db, rec, after)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "trace unavailable")
		return
	}
	out := gin.H{
		"request_id": rec.RequestID, "model": rec.Model,
		"recorded": page.Recorded, "expected": page.Expected,
		"complete": page.Complete, "has_more": page.HasMore,
	}
	if originalID != rec.RequestID {
		out["task_id"] = originalID
		out["initial_request_id"] = rec.RequestID
	}
	if page.HasMore {
		last := page.Rows[len(page.Rows)-1]
		out["next_cursor"] = strconv.Itoa(last.Attempt) + "." + strconv.Itoa(last.EventSeq)
	}
	if admin {
		s.writeAudit(c, "invocation_attempts_read", strconv.FormatUint(id, 10), "viewed attempt metadata")
		out["attempts"] = page.Rows
	} else {
		items := make([]attemptSummary, len(page.Rows))
		for i, a := range page.Rows {
			items[i] = publicAttempt(a, page.SafeToRetry && !page.HasMore && i == len(page.Rows)-1)
		}
		out["attempts"] = items
	}
	c.JSON(http.StatusOK, out)
}

// Use an explicit projection so future internal fields and provider error
// strings are private by default.
type attemptSummary struct {
	Attempt   int    `json:"attempt"`
	EventSeq  int    `json:"event_seq"`
	Terminal  string `json:"terminal"`
	Delivery  string `json:"delivery"`
	Reason    string `json:"reason"`
	Retryable bool   `json:"retryable"`
}

func publicAttempt(a invocation.Attempt, safe bool) attemptSummary {
	out := attemptSummary{Attempt: a.Attempt, EventSeq: a.EventSeq, Terminal: "unknown", Delivery: "unknown"}
	switch a.Terminal {
	case "completed", "incomplete", "failed", "timeout", "truncated", "refused", "pending":
		out.Terminal = a.Terminal
	case "pending_usage", "draft_ready":
		out.Terminal = "pending"
	case "canceled", "cancelled":
		out.Terminal = "canceled"
	case "billing_error":
		out.Terminal = "failed"
	}
	switch a.Delivery {
	case "none", "partial", "delivered", "failed", "canceled", "pending", "available":
		out.Delivery = a.Delivery
	}
	out.Reason = out.Terminal
	switch {
	case out.Delivery == "failed":
		out.Reason = "delivery_failed"
	case out.Delivery == "canceled":
		out.Reason = "canceled"
	case out.Delivery == "partial":
		out.Reason = "partial_delivery"
	case a.StatusCode == http.StatusTooManyRequests:
		out.Reason = "rate_limited"
	}
	// A historical failure is not an invitation to repeat a successful
	// call. Require a complete, effect-free chain and a safe last attempt.
	out.Retryable = safe && (out.Terminal == "failed" || out.Terminal == "timeout") &&
		(a.Effect == "not_sent" || a.Effect == "rejected" && a.StatusCode == http.StatusTooManyRequests)
	return out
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
