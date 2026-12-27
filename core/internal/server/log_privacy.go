package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) diagnosticAudit(tx *gorm.DB, c *gin.Context, inv *invocation.Invocation, action string) error {
	actor := c.GetString("actor_label")
	if actor == "" {
		cl, ok := optionalClaims(c)
		if !ok {
			return gorm.ErrRecordNotFound
		}
		actor = fmt.Sprintf("user:%d", cl.UserID)
	}
	return tx.WithContext(c.Request.Context()).Create(&AuditLog{Actor: actor, Action: action, Target: strconv.FormatUint(inv.ID, 10), Detail: fmt.Sprintf("org=%d", inv.OrgID), IP: c.ClientIP(), CreatedAt: s.now().UnixMilli()}).Error
}

// Fail closed on audit failure. Never decrypt a column the caller may not
// read. Historical usage envelopes remain available without a body grant.
func (s *Server) readDiagnostics(c *gin.Context, inv *invocation.Invocation, req, up, resp string) (string, string, string) {
	usage := invocation.ExtractUsageJSON(resp, false)
	if req == "" && up == "" && !strings.HasPrefix(resp, "enc:v1:") {
		return "", "", usage
	}
	cl, ok := optionalClaims(c)
	owner := ok && cl.OrgID == inv.OrgID && (inv.UserID == nil || *inv.UserID == cl.UserID)
	admin := s.callerIsAdmin(c)
	if !owner && !admin {
		return "", "", usage
	}
	now := s.now()
	if !inv.CreatedAt.IsZero() && !now.Before(inv.CreatedAt.Add(invocation.DiagnosticLifetime)) {
		return "", "", usage
	}
	if err := s.diagnosticAudit(s.db, c, inv, "invocation_content_read"); err != nil {
		return "", "", usage
	}
	open := func(field, v string) string {
		if strings.HasPrefix(v, "enc:") {
			return invocation.OpenDiagnostic(s.keyring, inv.OrgID, inv.RequestID, field, v, now)
		}
		// Bounded support for legacy rows. Never expose a legacy response
		// recorded without an explicit request capture.
		return invocation.SanitizeLogContent(v, invocation.DefaultMaxLogContentBytes)
	}
	request := open("request", req)
	var upstream string
	if admin {
		upstream = open("upstream", up)
	}
	if s.callerIsSuperAdmin(c) && (request != "" || strings.HasPrefix(resp, "enc:v1:")) {
		return request, upstream, open("response", resp)
	}
	return request, upstream, usage
}

// Delete only diagnostics, never the journal, usage, attempt chain or task.
// The caller must own the request in the current organization or be a
// superadmin. Read and clear on the primary, including after archival.
func (s *Server) deleteLogContent(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	cl := mustClaims(c)
	super := s.callerIsSuperAdmin(c)
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var inv invocation.Invocation
		var found bool
		for _, table := range []string{"logs", "logs_archive"} {
			q := tx.Table(table).Clauses(clause.Locking{Strength: "UPDATE"}).Select("id, org_id, user_id, request_id").Where("id = ?", id)
			if !super {
				q = q.Where("org_id = ? AND user_id = ?", cl.OrgID, cl.UserID)
			}
			if err := q.Take(&inv).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					continue
				}
				return err
			}
			found = true
			res := tx.Table(table).Where("id = ? AND org_id = ? AND request_id = ?", id, inv.OrgID, inv.RequestID).Updates(map[string]any{"request_content": "", "upstream_req_content": "", "response_content": ""})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return gorm.ErrRecordNotFound
			}
		}
		if !found {
			return gorm.ErrRecordNotFound
		}
		if err := tx.Where("invocation_id = ? AND request_id = ?", id, inv.RequestID).Delete(&invocation.InvocationContent{}).Error; err != nil {
			return err
		}
		return s.diagnosticAudit(tx, c, &inv, "invocation_content_delete")
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "log not found")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "content could not be removed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}
