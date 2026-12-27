package server

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/relay"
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

type logDetail struct {
	invocation.Invocation
	ArchivedAt *time.Time
	archived   bool
}

func (row *logDetail) loadLocked(tx *gorm.DB, id, orgID uint64, staff, admin bool) error {
	for _, table := range []string{"logs", "logs_archive"} {
		q := tx.Table(table).Select("*").Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ?", id)
		if !staff {
			q = q.Where("org_id = ?", orgID)
		}
		if err := q.Take(row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return err
		}
		row.archived = table == "logs_archive"
		break
	}
	if row.ID == 0 {
		return gorm.ErrRecordNotFound
	}

	// Older probes stored the optional columns separately. Never join
	// two records just because a numeric ID happens to be the same.
	if row.RequestContent == "" || row.ResponseContent == "" || row.BillingDetail == "" || (admin && row.UpstreamReqContent == "") {
		legacy, err := invocation.LoadInvocationContent(tx.Statement.Context, tx, id)
		if err != nil {
			return err
		}
		if legacy != nil && legacy.RequestID == row.RequestID {
			row.RequestContent = cmp.Or(row.RequestContent, legacy.RequestContent)
			row.ResponseContent = cmp.Or(row.ResponseContent, legacy.ResponseContent)
			row.UpstreamReqContent = cmp.Or(row.UpstreamReqContent, legacy.UpstreamReqContent)
			row.BillingDetail = cmp.Or(row.BillingDetail, legacy.BillingDetail)
		}
	}
	return nil
}

// Read on the primary, locking in the same hot-then-archive order as clear.
// An analytics snapshot may predate either a clear or an authorization
// change. The audit must commit before we can return any diagnostic body.
func (s *Server) readLogDetail(c *gin.Context, id, orgID uint64, rank int) (logDetail, bool) {
	var row logDetail
	var found, approved bool
	ctx := c.Request.Context()
	admin := rank >= identity.RoleRank(identity.PlatRoleAdmin)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := row.loadLocked(tx, id, orgID, rank >= identity.RoleRank(identity.PlatRoleSupport), admin); err != nil {
			return err
		}
		found = true
		if row.RequestContent == "" && row.UpstreamReqContent == "" && !strings.HasPrefix(row.ResponseContent, "enc:v1:") {
			return nil
		}
		cl, ok := optionalClaims(c)
		owner := ok && cl.OrgID == row.OrgID && (row.UserID == nil || *row.UserID == cl.UserID)
		if !owner && !admin {
			return nil
		}
		if !relay.DiagnosticCaptureEnabled(tx, row.Model) || !s.now().Before(row.CreatedAt.Add(invocation.DiagnosticLifetime)) {
			return nil
		}
		if err := s.diagnosticAudit(tx, c, &row.Invocation, "invocation_content_read"); err != nil {
			return err
		}
		approved = true
		return nil
	})
	if !found {
		return logDetail{}, false
	}

	// Keep metadata and numeric usage available on audit/authorization
	// failure. Never decrypt columns outside the reader's role.
	req, up, resp := row.RequestContent, row.UpstreamReqContent, row.ResponseContent
	row.RequestContent, row.UpstreamReqContent = "", ""
	row.ResponseContent = invocation.ExtractUsageJSON(resp, false)
	now := s.now()
	if err != nil || !approved || !now.Before(row.CreatedAt.Add(invocation.DiagnosticLifetime)) {
		return row, true
	}
	open := func(field, value string) string {
		if strings.HasPrefix(value, "enc:") {
			return invocation.OpenDiagnostic(s.keyring, row.OrgID, row.RequestID, field, value, now)
		}
		return invocation.SanitizeLogContent(value, invocation.DefaultMaxLogContentBytes)
	}
	row.RequestContent = open("request", req)
	if admin {
		row.UpstreamReqContent = open("upstream", up)
	}
	if rank >= identity.RoleRank(identity.PlatRoleSuperadmin) && (row.RequestContent != "" || strings.HasPrefix(resp, "enc:v1:")) {
		row.ResponseContent = open("response", resp)
	}
	return row, true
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
