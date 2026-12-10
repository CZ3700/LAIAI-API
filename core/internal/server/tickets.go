package server

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// SupportTicket 客服工单（0009）：支持用户提交、support 角色后台只读排查、admin/superadmin 回复处理。
type SupportTicket struct {
	ID           uint64     `gorm:"primaryKey" json:"id"`
	TicketNo     string     `gorm:"column:ticket_no" json:"ticket_no"`
	OrgID        uint64     `gorm:"column:org_id" json:"org_id"`
	UserID       uint64     `gorm:"column:user_id" json:"user_id"`
	Category     string     `gorm:"column:category" json:"category"`
	Subject      string     `gorm:"column:subject" json:"subject"`
	Content      string     `gorm:"column:content" json:"content"`
	RelatedLogID string     `gorm:"column:related_log_id" json:"related_log_id"`
	Status       string     `gorm:"column:status" json:"status"`
	AdminReply   string     `gorm:"column:admin_reply" json:"admin_reply"`
	RepliedBy    string     `gorm:"column:replied_by" json:"replied_by"`
	RepliedAt    *time.Time `gorm:"column:replied_at" json:"replied_at"`
	CreatedAt    time.Time  `gorm:"column:created_at" json:"created_at"`
	UpdatedAt    time.Time  `gorm:"column:updated_at" json:"updated_at"`
}

func (SupportTicket) TableName() string { return "support_tickets" }

type supportTicketAdminView struct {
	SupportTicket
	UserEmail       string `gorm:"column:user_email" json:"user_email"`
	UserDisplayName string `gorm:"column:user_display_name" json:"user_display_name"`
	OrgName         string `gorm:"column:org_name" json:"org_name"`
}

func normalizeTicketCategory(raw string) (string, bool) {
	cat := strings.ToLower(strings.TrimSpace(raw))
	if cat == "" {
		return "general", true
	}
	switch cat {
	case "general", "billing", "api", "model", "account", "other":
		return cat, true
	default:
		return "", false
	}
}

func normalizeTicketStatus(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "open", "replied", "closed":
		return strings.ToLower(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

func genTicketNo() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "TK-" + strings.ToUpper(hex.EncodeToString(b))
}

func parseTicketPaging(c *gin.Context) (page, pageSize int) {
	page, _ = strconv.Atoi(cmp.Or(c.Query("page"), "1"))
	page = max(1, page)
	pageSize, _ = strconv.Atoi(cmp.Or(c.Query("per_page"), c.Query("page_size"), "20"))
	pageSize = min(100, max(1, pageSize))
	return page, pageSize
}

// GET /api/tickets & GET /api/v1/my/tickets：当前组织提交的工单列表。
func (s *Server) listMyTickets(c *gin.Context) {
	claims := mustClaims(c)
	page, pageSize := parseTicketPaging(c)
	rdb := s.readOnly().WithContext(c.Request.Context())
	q := rdb.Model(&SupportTicket{}).Where("org_id = ?", claims.OrgID)
	if st := strings.TrimSpace(c.Query("status")); st != "" {
		if norm, ok := normalizeTicketStatus(st); ok {
			q = q.Where("status = ?", norm)
		}
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query tickets failed")
		return
	}
	rows := make([]SupportTicket, 0)
	if err := q.Order("id DESC").Limit(pageSize).Offset((page - 1) * pageSize).Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query tickets failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"tickets":   rows,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// POST /api/tickets & POST /api/v1/my/tickets：提交新工单。
func (s *Server) createTicket(c *gin.Context) {
	claims := mustClaims(c)
	var req struct {
		Category     string `json:"category"`
		Subject      string `json:"subject" binding:"required"`
		Content      string `json:"content" binding:"required"`
		RelatedLogID string `json:"related_log_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "subject and content are required")
		return
	}
	cat, ok := normalizeTicketCategory(req.Category)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid category (general|billing|api|model|account|other)")
		return
	}
	subject := strings.TrimSpace(req.Subject)
	content := strings.TrimSpace(req.Content)
	related := strings.TrimSpace(req.RelatedLogID)
	if subject == "" || len([]rune(subject)) > 200 {
		fail(c, http.StatusBadRequest, "subject must be 1..200 chars")
		return
	}
	if content == "" || len([]rune(content)) > 4000 {
		fail(c, http.StatusBadRequest, "content must be 1..4000 chars")
		return
	}
	if len(related) > 128 {
		fail(c, http.StatusBadRequest, "related_log_id too long (max 128 chars)")
		return
	}
	now := s.now().UTC()
	ticket := SupportTicket{
		TicketNo:     genTicketNo(),
		OrgID:        claims.OrgID,
		UserID:       claims.UserID,
		Category:     cat,
		Subject:      subject,
		Content:      content,
		RelatedLogID: related,
		Status:       "open",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.db.WithContext(c.Request.Context()).Create(&ticket).Error; err != nil {
		fail(c, http.StatusInternalServerError, "create ticket failed")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"ticket": ticket})
}

// GET /api/admin/tickets & GET /api/v1/tickets：跨租户工单只读排查列表（support 及以上可访问）。
func (s *Server) adminListTickets(c *gin.Context) {
	page, pageSize := parseTicketPaging(c)
	rdb := s.readOnly().WithContext(c.Request.Context())
	q := rdb.Table("support_tickets t").
		Joins("LEFT JOIN users u ON u.id = t.user_id").
		Joins("LEFT JOIN organizations o ON o.id = t.org_id")

	if st := strings.TrimSpace(c.Query("status")); st != "" {
		if norm, ok := normalizeTicketStatus(st); ok {
			q = q.Where("t.status = ?", norm)
		}
	}
	if cat := strings.TrimSpace(c.Query("category")); cat != "" {
		if norm, ok := normalizeTicketCategory(cat); ok {
			q = q.Where("t.category = ?", norm)
		}
	}
	if rawOrg := strings.TrimSpace(c.Query("org_id")); rawOrg != "" {
		if oid, err := strconv.ParseUint(rawOrg, 10, 64); err == nil && oid > 0 {
			q = q.Where("t.org_id = ?", oid)
		}
	}
	if kw := strings.TrimSpace(c.Query("q")); kw != "" {
		pat := "%" + escapeSQLLike(strings.ToLower(kw)) + "%"
		q = q.Where(`(LOWER(t.ticket_no) LIKE ? ESCAPE '\' OR LOWER(t.subject) LIKE ? ESCAPE '\' OR LOWER(t.related_log_id) LIKE ? ESCAPE '\' OR LOWER(COALESCE(u.email, '')) LIKE ? ESCAPE '\' OR LOWER(COALESCE(u.display_name, '')) LIKE ? ESCAPE '\' OR CAST(t.user_id AS TEXT) = ?)`,
			pat, pat, pat, pat, pat, kw)
	}

	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query tickets failed")
		return
	}
	rows := make([]supportTicketAdminView, 0)
	if err := q.Select("t.*, COALESCE(u.email, '') AS user_email, COALESCE(u.display_name, '') AS user_display_name, COALESCE(o.name, '') AS org_name").
		Order("t.id DESC").
		Limit(pageSize).
		Offset((page - 1) * pageSize).
		Scan(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query tickets failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"tickets":   rows,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
		"readonly":  !s.callerIsAdmin(c),
	})
}

func (s *Server) findTicketByRef(rdb *gorm.DB, ref string) (*SupportTicket, error) {
	ref = strings.TrimSpace(ref)
	var t SupportTicket
	if id, err := strconv.ParseUint(ref, 10, 64); err == nil && id > 0 {
		if e := rdb.Where("id = ?", id).First(&t).Error; e == nil {
			return &t, nil
		} else if !errors.Is(e, gorm.ErrRecordNotFound) {
			return nil, e
		}
	}
	if err := rdb.Where("ticket_no = ?", strings.ToUpper(ref)).First(&t).Error; err != nil {
		return nil, err
	}
	return &t, nil
}

// GET /api/admin/tickets/:id & GET /api/v1/tickets/:id：工单只读详情（support 及以上可访问）。
func (s *Server) adminGetTicket(c *gin.Context) {
	rdb := s.readOnly().WithContext(c.Request.Context())
	ref := strings.TrimSpace(c.Param("id"))
	var view supportTicketAdminView
	q := rdb.Table("support_tickets t").
		Select("t.*, COALESCE(u.email, '') AS user_email, COALESCE(u.display_name, '') AS user_display_name, COALESCE(o.name, '') AS org_name").
		Joins("LEFT JOIN users u ON u.id = t.user_id").
		Joins("LEFT JOIN organizations o ON o.id = t.org_id")
	if id, err := strconv.ParseUint(ref, 10, 64); err == nil && id > 0 {
		q = q.Where("t.id = ? OR t.ticket_no = ?", id, strings.ToUpper(ref))
	} else {
		q = q.Where("t.ticket_no = ?", strings.ToUpper(ref))
	}
	if err := q.Take(&view).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, http.StatusNotFound, "ticket not found")
			return
		}
		fail(c, http.StatusInternalServerError, "load ticket failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ticket": view, "readonly": !s.callerIsAdmin(c)})
}

// POST /api/admin/tickets/:id/reply & POST /api/v1/tickets/:id/reply：管理员回复工单（仅 admin/superadmin）。
func (s *Server) adminReplyTicket(c *gin.Context) {
	var req struct {
		AdminReply string `json:"admin_reply" binding:"required"`
		Status     string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "admin_reply is required")
		return
	}
	reply := strings.TrimSpace(req.AdminReply)
	if reply == "" || len([]rune(reply)) > 4000 {
		fail(c, http.StatusBadRequest, "admin_reply must be 1..4000 chars")
		return
	}
	status := "replied"
	if strings.TrimSpace(req.Status) != "" {
		norm, ok := normalizeTicketStatus(req.Status)
		if !ok {
			fail(c, http.StatusBadRequest, "status must be open, replied or closed")
			return
		}
		status = norm
	}
	ctx := c.Request.Context()
	ticket, err := s.findTicketByRef(s.db.WithContext(ctx), c.Param("id"))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, http.StatusNotFound, "ticket not found")
			return
		}
		fail(c, http.StatusInternalServerError, "load ticket failed")
		return
	}
	now := s.now().UTC()
	repliedBy := cmp.Or(c.GetString("actor_label"), "admin")
	if err := s.db.WithContext(ctx).Model(&SupportTicket{}).Where("id = ?", ticket.ID).Updates(map[string]any{
		"admin_reply": reply,
		"replied_by":  repliedBy,
		"replied_at":  now,
		"status":      status,
		"updated_at":  now,
	}).Error; err != nil {
		fail(c, http.StatusInternalServerError, "reply ticket failed")
		return
	}
	s.writeAudit(c, "ticket_reply", ticket.TicketNo, "status="+status)
	ticket.AdminReply = reply
	ticket.RepliedBy = repliedBy
	ticket.RepliedAt = &now
	ticket.Status = status
	ticket.UpdatedAt = now
	c.JSON(http.StatusOK, gin.H{"ticket": ticket})
}

// PATCH /api/admin/tickets/:id/status & PATCH /api/v1/tickets/:id/status：更新工单状态（仅 admin/superadmin）。
func (s *Server) adminUpdateTicketStatus(c *gin.Context) {
	var req struct {
		Status string `json:"status" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "status is required")
		return
	}
	status, ok := normalizeTicketStatus(req.Status)
	if !ok {
		fail(c, http.StatusBadRequest, "status must be open, replied or closed")
		return
	}
	ctx := c.Request.Context()
	ticket, err := s.findTicketByRef(s.db.WithContext(ctx), c.Param("id"))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, http.StatusNotFound, "ticket not found")
			return
		}
		fail(c, http.StatusInternalServerError, "load ticket failed")
		return
	}
	now := s.now().UTC()
	if err := s.db.WithContext(ctx).Model(&SupportTicket{}).Where("id = ?", ticket.ID).Updates(map[string]any{
		"status":     status,
		"updated_at": now,
	}).Error; err != nil {
		fail(c, http.StatusInternalServerError, "update ticket status failed")
		return
	}
	s.writeAudit(c, "ticket_status_update", ticket.TicketNo, "status="+status)
	ticket.Status = status
	ticket.UpdatedAt = now
	c.JSON(http.StatusOK, gin.H{"ticket": ticket})
}
