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
	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) diagnosticAudit(tx *gorm.DB, c *gin.Context, action string, targets ...*invocation.Invocation) error {
	if len(targets) == 0 {
		return nil
	}
	actor := c.GetString("actor_label")
	if actor == "" {
		cl, ok := optionalClaims(c)
		if !ok {
			return gorm.ErrRecordNotFound
		}
		actor = fmt.Sprintf("user:%d", cl.UserID)
	}
	ip, now := c.ClientIP(), s.now().UnixMilli()
	rows := make([]AuditLog, 0, len(targets))
	for _, inv := range targets {
		rows = append(rows, AuditLog{Actor: actor, Action: action, Target: strconv.FormatUint(inv.ID, 10), Detail: fmt.Sprintf("org=%d", inv.OrgID), IP: ip, CreatedAt: now})
	}
	return tx.WithContext(c.Request.Context()).Create(&rows).Error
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

func mayReadDiagnostic(c *gin.Context, rank int, orgID uint64, userID *uint64) bool {
	cl, ok := optionalClaims(c)
	owner := ok && cl.OrgID == orgID && (userID == nil || *userID == cl.UserID)
	return owner || rank >= identity.RoleRank(identity.PlatRoleAdmin)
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
		if !mayReadDiagnostic(c, rank, row.OrgID, row.UserID) {
			return nil
		}
		if !relay.DiagnosticCaptureEnabled(tx, row.Model) || !s.now().Before(row.CreatedAt.Add(invocation.DiagnosticLifetime)) {
			return nil
		}
		if err := s.diagnosticAudit(tx, c, "invocation_content_read", &row.Invocation); err != nil {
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

// Early local databases predate the model grant table. Preserve the
// historical superadmin view there. A missing model on a current schema
// is always a denial, even for a superadmin.
func legacyTaskAdmin(db *gorm.DB, rank int) bool {
	return rank >= identity.RoleRank(identity.PlatRoleSuperadmin) &&
		db.Dialector.Name() == "sqlite" && !db.Migrator().HasTable("model_rule_bindings")
}

// The original task API also used the side table for business results.
// Data from tasks (including the result URL) has its own lifecycle.
func (s *Server) readLegacyTaskContent(c *gin.Context, t *task.Task, rank int) invocation.InvocationContent {
	var content invocation.InvocationContent
	var allowed bool
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("request_id = ?", t.TaskID).
			Order("invocation_id").Limit(1).Find(&content).Error; err != nil {
			return err
		}
		if content.RequestContent == "" && content.ResponseContent == "" {
			return nil
		}
		if !mayReadDiagnostic(c, rank, t.OrgID, t.UserID) || !s.now().Before(content.CreatedAt.Add(invocation.DiagnosticLifetime)) {
			return nil
		}
		if !legacyTaskAdmin(tx, rank) && !relay.DiagnosticCaptureEnabled(tx, t.Model) {
			return nil
		}
		// invocation_id may belong to a different log. Audit by the task's own ID.
		allowed = true
		return s.diagnosticAudit(tx, c, "task_content_read", &invocation.Invocation{ID: t.ID, OrgID: t.OrgID})
	})
	content.UpstreamReqContent = ""
	if err != nil || !allowed || !s.now().Before(content.CreatedAt.Add(invocation.DiagnosticLifetime)) {
		content.RequestContent = ""
		content.ResponseContent = invocation.ExtractUsageJSON(content.ResponseContent, false)
	} else {
		content.RequestContent = invocation.SanitizeLogContent(content.RequestContent, invocation.DefaultMaxLogContentBytes)
		content.ResponseContent = invocation.SanitizeLogContent(content.ResponseContent, invocation.DefaultMaxLogContentBytes)
	}
	return content
}

// Only historical media previews use the side table. Limit the primary
// lookup and the batched audit to the page actually being returned.
func (s *Server) attachLegacyPreviews(c *gin.Context, page []mergedTaskLogItem, rank int) {
	var refs [][]any
	eligible := make(map[uint64]mergedTaskLogItem)
	for _, item := range page {
		inv := item.inv
		if inv == nil || inv.RequestID == "" || (inv.Modality != invocation.ModalityImage && inv.Modality != invocation.ModalityVideo) {
			continue
		}
		if !mayReadDiagnostic(c, rank, inv.OrgID, inv.UserID) {
			continue
		}
		refs = append(refs, []any{inv.ID, inv.RequestID})
		eligible[inv.ID] = item
	}
	if len(refs) == 0 {
		return
	}
	table := "logs"
	if rank >= identity.RoleRank(identity.PlatRoleSupport) && strings.EqualFold(strings.TrimSpace(c.Query("scope")), "archive") {
		table = "logs_archive"
	}
	previews := make(map[uint64][]string)
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var contents []invocation.InvocationContent
		cutoff := s.now().Add(-invocation.DiagnosticLifetime)
		q := tx.Table(table+" AS l").Clauses(clause.Locking{Strength: "SHARE"}).
			Select("ic.invocation_id, ic.response_content").
			Joins("JOIN invocation_contents ic ON ic.invocation_id = l.id AND ic.request_id = l.request_id").
			Where("(ic.invocation_id, ic.request_id) IN ?", refs).
			Where("l.created_at > ? AND ic.created_at > ? AND ic.response_content <> ''", cutoff, cutoff)
		if !legacyTaskAdmin(tx, rank) {
			q = q.Joins("JOIN model_rule_bindings m ON m.model = l.model AND m.is_active = 1 AND m.enable_log_content = 1")
		}
		if err := q.Find(&contents).Error; err != nil {
			return err
		}
		var targets []*invocation.Invocation
		for _, content := range contents {
			if urls := extractHTTPURLsFromJSON(content.ResponseContent); len(urls) > 0 {
				previews[content.InvocationID] = urls
				targets = append(targets, eligible[content.InvocationID].inv)
			}
		}
		return s.diagnosticAudit(tx, c, "invocation_preview_read", targets...)
	})
	if err == nil {
		for id, urls := range previews {
			eligible[id].row["preview_urls"] = urls
		}
	}
}

// Some historical task bodies have an independent invocation_id. A task
// lookup uses request_id alone, so clear those copies only after confirming
// the domain record belongs to the same organization and user.
func clearLegacyContent(tx *gorm.DB, inv *invocation.Invocation, fields map[string]any) error {
	content := tx.Model(&invocation.InvocationContent{}).Where("request_id = ?", inv.RequestID)
	var taskMatch bool
	switch inv.Modality {
	case invocation.ModalityVideo, invocation.ModalityImage, invocation.ModalityMusic, "":
		if inv.RequestID != "" {
			q := tx.Model(&task.Task{}).Where("task_id = ? AND org_id = ?", inv.RequestID, inv.OrgID)
			if inv.UserID != nil {
				q = q.Where("user_id = ?", *inv.UserID)
			} else {
				q = q.Where("user_id IS NULL")
			}
			var matches int64
			if err := q.Count(&matches).Error; err != nil {
				return err
			}
			taskMatch = matches == 1
		}
	}
	if !taskMatch {
		content = content.Where("invocation_id = ?", inv.ID)
	}
	// Some legacy rows are the only copy of the billing calculation.
	return content.Updates(fields).Error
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
		fields := map[string]any{"request_content": "", "upstream_req_content": "", "response_content": ""}
		var inv invocation.Invocation
		var found bool
		for _, table := range []string{"logs", "logs_archive"} {
			q := tx.Table(table).Clauses(clause.Locking{Strength: "UPDATE"}).Select("id, org_id, user_id, request_id, modality").Where("id = ?", id)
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
			res := tx.Table(table).Where("id = ? AND org_id = ? AND request_id = ?", id, inv.OrgID, inv.RequestID).Updates(fields)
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
		if err := clearLegacyContent(tx, &inv, fields); err != nil {
			return err
		}
		return s.diagnosticAudit(tx, c, "invocation_content_delete", &inv)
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
