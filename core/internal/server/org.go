package server

import (
	"cmp"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// Organizations/Teams 端点（设计 §4.2）。
// 成员管理的角色门（owner/admin）按当前 session 的 org 实时查库——
// 角色不进 token claims，撤权即时生效，无需等 token 过期。

// GET /api/orgs：我的全部 org（含角色）
func (s *Server) listOrgs(c *gin.Context) {
	claims := mustClaims(c)
	orgs, err := identity.OrgsOf(s.db, claims.UserID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "org list failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"orgs": orgs, "current_org_id": claims.OrgID})
}

type createOrgReq struct {
	Name string `json:"name" binding:"required"`
}

// POST /api/orgs：建团队 org（创建者为 superadmin）
func (s *Server) createOrg(c *gin.Context) {
	claims := mustClaims(c)
	var req createOrgReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "name is required")
		return
	}
	var org *identity.Organization
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		org, err = identity.CreateTeamOrg(tx, claims.UserID, req.Name)
		return err
	})
	if err != nil {
		if errors.Is(err, identity.ErrInvalidInput) {
			fail(c, http.StatusBadRequest, "invalid organization name")
			return
		}
		fail(c, http.StatusInternalServerError, "org create failed")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"org_id": org.ID, "name": org.Name, "role": identity.RoleSuperadmin})
}

type switchOrgReq struct {
	OrgID uint64 `json:"org_id" binding:"required"`
}

// POST /api/auth/switch：切换当前 org（校验成员资格后签发新 token）
func (s *Server) switchOrg(c *gin.Context) {
	claims := mustClaims(c)
	var req switchOrgReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "org_id is required")
		return
	}
	if _, err := identity.RoleIn(s.db, req.OrgID, claims.UserID); err != nil {
		fail(c, http.StatusForbidden, "not a member of this organization")
		return
	}
	token, newClaims, err := identity.IssueSessionToken(s.secret, claims.UserID, req.OrgID, sessionTTL, s.now())
	if err != nil {
		fail(c, http.StatusInternalServerError, "token issue failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"token": token, "expires_at": newClaims.Exp, "org_id": req.OrgID})
}

// GET /api/org/members：当前 org 成员（任何成员可见）
func (s *Server) listMembers(c *gin.Context) {
	claims := mustClaims(c)
	if _, err := identity.RoleIn(s.db, claims.OrgID, claims.UserID); err != nil {
		fail(c, http.StatusForbidden, "not a member of this organization")
		return
	}
	var members []struct {
		UserID uint64 `json:"user_id"`
		Email  string `json:"email"`
		Role   string `json:"role"`
	}
	err := s.db.Table("org_members").
		Select("org_members.user_id, users.email, org_members.role").
		Joins("JOIN users ON users.id = org_members.user_id").
		Where("org_members.org_id = ?", claims.OrgID).
		Order("org_members.id").
		Scan(&members).Error
	if err != nil {
		fail(c, http.StatusInternalServerError, "member list failed")
		return
	}
	for i := range members {
		members[i].Role = identity.NormalizeRole(members[i].Role)
	}
	c.JSON(http.StatusOK, gin.H{"members": members})
}

type addMemberReq struct {
	Email string `json:"email" binding:"required"`
	Role  string `json:"role" binding:"required"`
}

// POST /api/org/members：按邮箱「邀请」成员（owner/admin）。
// 不直接拉人入伙——落一条 pending 邀请，对方在 /api/invitations 里 accept 后才成为成员
// （未经同意拉人 = 让其访问团队共享余额，红线）。
func (s *Server) inviteMember(c *gin.Context) {
	claims := mustClaims(c)
	actorRole, ok := s.requireManager(c, claims.OrgID, claims.UserID)
	if !ok {
		return
	}
	var req addMemberReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "email and role are required")
		return
	}
	var inv *identity.OrgInvitation
	var invitee *identity.User
	err := s.db.Transaction(func(tx *gorm.DB) error {
		ent, err := identity.LoadEntitlements(tx, claims.OrgID)
		if err != nil {
			return err
		}
		inv, invitee, err = identity.InviteMember(tx, claims.OrgID, claims.UserID, req.Email, req.Role, ent.MaxMembers, actorRole, s.now().UnixMilli())
		return err
	})
	switch {
	case errors.Is(err, identity.ErrMemberLimit):
		fail(c, http.StatusForbidden, "member limit reached for this organization")
	case errors.Is(err, identity.ErrUserNotFound):
		fail(c, http.StatusNotFound, "no account with this email")
	case errors.Is(err, identity.ErrAlreadyMember):
		fail(c, http.StatusConflict, "already a member")
	case errors.Is(err, identity.ErrInvitePending):
		fail(c, http.StatusConflict, "an invitation for this user is already pending")
	case errors.Is(err, identity.ErrForbiddenRole):
		fail(c, http.StatusBadRequest, "role must be admin, support or user")
	case errors.Is(err, identity.ErrCannotManageTarget):
		fail(c, http.StatusForbidden, "only a superadmin can grant the admin role")
	case err != nil:
		fail(c, http.StatusInternalServerError, "invite member failed")
	default:
		s.writeAudit(c, "org_invite_create", invitee.Email, "invited "+invitee.Email+" as "+inv.Role)
		c.JSON(http.StatusCreated, gin.H{"invitation_id": inv.ID, "user_id": invitee.ID, "email": invitee.Email, "role": inv.Role, "status": "pending"})
	}
}

// GET /api/org/invitations：本团队待确认邀请（owner/admin）。
func (s *Server) listOrgInvitations(c *gin.Context) {
	claims := mustClaims(c)
	if _, ok := s.requireManager(c, claims.OrgID, claims.UserID); !ok {
		return
	}
	invites, err := identity.InvitationsForOrg(s.db, claims.OrgID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "invitation list failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"invitations": invites})
}

// DELETE /api/org/invitations/:id：管理者撤销本团队待确认邀请（owner/admin）。
func (s *Server) revokeOrgInvitation(c *gin.Context) {
	claims := mustClaims(c)
	if _, ok := s.requireManager(c, claims.OrgID, claims.UserID); !ok {
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid invitation id")
		return
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		return identity.RevokeInvitation(tx, id, claims.OrgID)
	})
	switch {
	case errors.Is(err, identity.ErrInviteNotFound):
		fail(c, http.StatusNotFound, "invitation not found")
	case err != nil:
		fail(c, http.StatusInternalServerError, "revoke invitation failed")
	default:
		s.writeAudit(c, "org_invite_revoke", strconv.FormatUint(id, 10), "revoked pending invitation")
		c.JSON(http.StatusOK, gin.H{"revoked": id})
	}
}

// GET /api/invitations：我收到的、待我确认的团队邀请（任何登录用户）。
func (s *Server) listMyInvitations(c *gin.Context) {
	claims := mustClaims(c)
	invites, err := identity.InvitationsForUser(s.db, claims.UserID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "invitation list failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"invitations": invites})
}

// POST /api/invitations/:id/accept：接受邀请 → 成为团队成员（仅本人）。
func (s *Server) acceptInvitation(c *gin.Context) {
	claims := mustClaims(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid invitation id")
		return
	}
	var inv *identity.OrgInvitation
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var e error
		inv, e = identity.AcceptInvitation(tx, id, claims.UserID)
		return e
	})
	switch {
	case errors.Is(err, identity.ErrInviteNotFound):
		fail(c, http.StatusNotFound, "invitation not found")
	case errors.Is(err, identity.ErrMemberLimit):
		fail(c, http.StatusForbidden, "member limit reached for this organization")
	case errors.Is(err, identity.ErrNotActiveMember):
		fail(c, http.StatusForbidden, "this team is no longer active")
	case errors.Is(err, identity.ErrAlreadyMember):
		// 幂等：已是成员视作成功
		c.JSON(http.StatusOK, gin.H{"accepted": id, "already_member": true})
	case err != nil:
		fail(c, http.StatusInternalServerError, "accept invitation failed")
	default:
		s.writeAudit(c, "org_invite_accept", strconv.FormatUint(inv.OrgID, 10), "joined team via invitation")
		c.JSON(http.StatusOK, gin.H{"accepted": id, "org_id": inv.OrgID, "role": inv.Role})
	}
}

// POST /api/invitations/:id/decline：拒绝邀请（仅本人）。
func (s *Server) declineInvitation(c *gin.Context) {
	claims := mustClaims(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid invitation id")
		return
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		return identity.DeclineInvitation(tx, id, claims.UserID)
	})
	switch {
	case errors.Is(err, identity.ErrInviteNotFound):
		fail(c, http.StatusNotFound, "invitation not found")
	case err != nil:
		fail(c, http.StatusInternalServerError, "decline invitation failed")
	default:
		c.JSON(http.StatusOK, gin.H{"declined": id})
	}
}

// DELETE /api/org/members/:user_id：移除成员（owner/admin；末位 owner 保护）
func (s *Server) removeMember(c *gin.Context) {
	claims := mustClaims(c)
	actorRole, ok := s.requireManager(c, claims.OrgID, claims.UserID)
	if !ok {
		return
	}
	uid, err := strconv.ParseUint(c.Param("user_id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		return identity.RemoveMember(tx, claims.OrgID, actorRole, claims.UserID, uid)
	})
	switch {
	case errors.Is(err, identity.ErrLastOwner):
		fail(c, http.StatusConflict, "cannot remove the only superadmin")
	case errors.Is(err, identity.ErrNotMember):
		fail(c, http.StatusNotFound, "not a member")
	case errors.Is(err, identity.ErrCannotManageTarget):
		fail(c, http.StatusForbidden, "cannot remove a superadmin or a peer admin")
	case err != nil:
		fail(c, http.StatusInternalServerError, "remove member failed")
	default:
		s.invalidateCache(relay.KindAPIKey, "")
		c.JSON(http.StatusOK, gin.H{"removed": uid})
	}
}

func (s *Server) requireManager(c *gin.Context, orgID, userID uint64) (string, bool) {
	role, err := identity.RoleIn(s.db, orgID, userID)
	if err != nil || !identity.CanManageMembers(role) {
		fail(c, http.StatusForbidden, "requires superadmin or admin role")
		return "", false
	}
	return role, true
}

// GET /api/orgs/public & GET /api/v1/orgs/public：公开开放加入的活跃团队列表（注册页与控制台复用，不回显 join_code）。
func (s *Server) publicJoinableOrgs(c *gin.Context) {
	orgs, err := identity.ListPublicJoinableOrgs(s.readOnly().WithContext(c.Request.Context()))
	if err != nil {
		fail(c, http.StatusInternalServerError, "load public teams failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"orgs": orgs})
}

// POST /api/orgs/join：已注册用户凭 join_code 或开放团队 ID 加入团队组织。
func (s *Server) joinOrg(c *gin.Context) {
	claims := mustClaims(c)
	var req struct {
		OrgID    uint64 `json:"org_id"`
		JoinCode string `json:"join_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "org_id or join_code is required")
		return
	}
	var org *identity.Organization
	var joinedRole string
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var e error
		org, joinedRole, e = identity.JoinTeamOrg(tx, claims.UserID, req.OrgID, req.JoinCode)
		return e
	})
	switch {
	case errors.Is(err, identity.ErrInvalidInput):
		fail(c, http.StatusBadRequest, "org_id or join_code is required")
	case errors.Is(err, identity.ErrInvalidJoinCode):
		fail(c, http.StatusBadRequest, "invalid or disabled team join code")
	case errors.Is(err, identity.ErrJoinDisabled):
		fail(c, http.StatusForbidden, "this team does not allow public joining")
	case errors.Is(err, identity.ErrMemberLimit):
		fail(c, http.StatusForbidden, "member limit reached for this organization")
	case errors.Is(err, identity.ErrAlreadyMember):
		fail(c, http.StatusConflict, "already a member")
	case err != nil:
		fail(c, http.StatusInternalServerError, "join organization failed")
	default:
		s.writeAudit(c, "org_member_join", strconv.FormatUint(org.ID, 10), "role="+joinedRole)
		c.JSON(http.StatusOK, gin.H{
			"org_id": org.ID,
			"name":   org.Name,
			"role":   joinedRole,
		})
	}
}

func orgJoinSettingsPayload(org *identity.Organization, includeCode, canManage bool) gin.H {
	code := ""
	if includeCode && org.JoinCode != nil {
		code = *org.JoinCode
	}
	defaultRole := identity.PlatRoleUser
	if r, ok := identity.NormalizeJoinDefaultRole(org.JoinDefaultRole); ok {
		defaultRole = r
	}
	return gin.H{
		"org_id":            org.ID,
		"kind":              org.Kind,
		"allow_join":        org.AllowJoin == 1,
		"join_public":       org.JoinPublic == 1,
		"join_code":         code,
		"join_default_role": defaultRole,
		"can_manage":        canManage,
	}
}

// GET /api/org/join-settings：读取当前组织的团队加入设置（仅团队管理者可见 join_code）。
func (s *Server) getOrgJoinSettings(c *gin.Context) {
	claims := mustClaims(c)
	role, err := identity.RoleIn(s.db.WithContext(c.Request.Context()), claims.OrgID, claims.UserID)
	if err != nil {
		fail(c, http.StatusForbidden, "not a member of this organization")
		return
	}
	var org identity.Organization
	if err := s.db.WithContext(c.Request.Context()).Where("id = ?", claims.OrgID).First(&org).Error; err != nil {
		fail(c, http.StatusNotFound, "organization not found")
		return
	}
	canManage := identity.CanManageMembers(role)
	c.JSON(http.StatusOK, orgJoinSettingsPayload(&org, canManage, canManage))
}

// PUT /api/org/join-settings：团队管理者设置允许注册用户加入策略与加入码。
func (s *Server) putOrgJoinSettings(c *gin.Context) {
	claims := mustClaims(c)
	if _, ok := s.requireManager(c, claims.OrgID, claims.UserID); !ok {
		return
	}
	var req struct {
		AllowJoin       bool   `json:"allow_join"`
		JoinPublic      bool   `json:"join_public"`
		JoinDefaultRole string `json:"join_default_role"`
		RegenerateCode  bool   `json:"regenerate_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var org *identity.Organization
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var e error
		org, e = identity.UpdateTeamJoinSettings(tx, claims.OrgID, req.AllowJoin, req.JoinPublic, req.JoinDefaultRole, req.RegenerateCode)
		return e
	})
	switch {
	case errors.Is(err, identity.ErrPersonalOrgNotJoinable):
		fail(c, http.StatusBadRequest, "personal organization cannot enable team join")
	case errors.Is(err, identity.ErrForbiddenRole):
		fail(c, http.StatusBadRequest, "join_default_role must be user or support")
	case errors.Is(err, identity.ErrNotActiveMember):
		fail(c, http.StatusForbidden, "organization is disabled")
	case err != nil:
		fail(c, http.StatusInternalServerError, "update join settings failed")
	default:
		s.writeAudit(c, "org_join_settings_update", strconv.FormatUint(org.ID, 10),
			"allow_join="+strconv.Itoa(int(org.AllowJoin))+" join_public="+strconv.Itoa(int(org.JoinPublic)))
		c.JSON(http.StatusOK, orgJoinSettingsPayload(org, true, true))
	}
}

// POST /api/admin/orgs：后台管理员直接新建团队组织并可选开放加入。
func (s *Server) adminCreateTeamOrg(c *gin.Context) {
	var req struct {
		Name            string `json:"name" binding:"required"`
		OwnerUserID     uint64 `json:"owner_user_id"`
		OwnerEmail      string `json:"owner_email"`
		Group           string `json:"group"`
		AllowJoin       bool   `json:"allow_join"`
		JoinPublic      bool   `json:"join_public"`
		JoinDefaultRole string `json:"join_default_role"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "name is required")
		return
	}
	ctx := c.Request.Context()
	group := cmp.Or(strings.TrimSpace(req.Group), "default")
	if group != "default" && identity.RoleRank(c.GetString("actor_role")) < identity.RoleRank(identity.PlatRoleSuperadmin) {
		fail(c, http.StatusForbidden, "superadmin role required to assign custom billing group")
		return
	}
	var owner identity.User
	switch {
	case strings.TrimSpace(req.OwnerEmail) != "":
		u, err := identity.FindUserByEmail(s.db.WithContext(ctx), req.OwnerEmail)
		if err != nil {
			fail(c, http.StatusNotFound, "owner account not found")
			return
		}
		owner = *u
	case req.OwnerUserID > 0:
		if err := s.db.WithContext(ctx).First(&owner, req.OwnerUserID).Error; err != nil {
			fail(c, http.StatusNotFound, "owner account not found")
			return
		}
	default:
		aid, _ := c.Get("actor_id")
		uid, _ := aid.(uint64)
		if uid == 0 {
			fail(c, http.StatusBadRequest, "owner_user_id or owner_email is required")
			return
		}
		if err := s.db.WithContext(ctx).First(&owner, uid).Error; err != nil {
			fail(c, http.StatusNotFound, "owner account not found")
			return
		}
	}
	var org *identity.Organization
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var e error
		org, e = identity.CreateTeamOrg(tx, owner.ID, req.Name)
		if e != nil {
			return e
		}
		if group != "default" {
			if e := tx.Model(&identity.Organization{}).Where("id = ?", org.ID).Update("group_name", group).Error; e != nil {
				return e
			}
			org.Group = group
		}
		if req.AllowJoin || req.JoinPublic || strings.TrimSpace(req.JoinDefaultRole) != "" {
			org, e = identity.UpdateTeamJoinSettings(tx, org.ID, req.AllowJoin, req.JoinPublic, req.JoinDefaultRole, false)
			return e
		}
		return nil
	})
	switch {
	case errors.Is(err, identity.ErrInvalidInput):
		fail(c, http.StatusBadRequest, "invalid organization name")
	case errors.Is(err, identity.ErrForbiddenRole):
		fail(c, http.StatusBadRequest, "join_default_role must be user or support")
	case err != nil:
		fail(c, http.StatusInternalServerError, "create team organization failed")
	default:
		s.writeAudit(c, "admin_org_create", strconv.FormatUint(org.ID, 10), "owner_user_id="+strconv.FormatUint(owner.ID, 10))
		resp := orgJoinSettingsPayload(org, true, true)
		resp["id"] = org.ID
		resp["name"] = org.Name
		resp["owner_user_id"] = owner.ID
		resp["owner_email"] = owner.Email
		resp["group"] = cmp.Or(org.Group, "default")
		c.JSON(http.StatusCreated, resp)
	}
}

// PUT /api/admin/orgs/:id/join-settings：后台管理员开关指定团队组织的注册加入设置。
func (s *Server) adminSetOrgJoinSettings(c *gin.Context) {
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	var req struct {
		AllowJoin       bool   `json:"allow_join"`
		JoinPublic      bool   `json:"join_public"`
		JoinDefaultRole string `json:"join_default_role"`
		RegenerateCode  bool   `json:"regenerate_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var org *identity.Organization
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var e error
		org, e = identity.UpdateTeamJoinSettings(tx, id, req.AllowJoin, req.JoinPublic, req.JoinDefaultRole, req.RegenerateCode)
		return e
	})
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		fail(c, http.StatusNotFound, "organization not found")
	case errors.Is(err, identity.ErrPersonalOrgNotJoinable):
		fail(c, http.StatusBadRequest, "personal organization cannot enable team join")
	case errors.Is(err, identity.ErrForbiddenRole):
		fail(c, http.StatusBadRequest, "join_default_role must be user or support")
	case errors.Is(err, identity.ErrNotActiveMember):
		fail(c, http.StatusForbidden, "organization is disabled")
	case err != nil:
		fail(c, http.StatusInternalServerError, "update org join settings failed")
	default:
		s.writeAudit(c, "admin_org_join_settings", strconv.FormatUint(org.ID, 10),
			"allow_join="+strconv.Itoa(int(org.AllowJoin))+" join_public="+strconv.Itoa(int(org.JoinPublic)))
		c.JSON(http.StatusOK, orgJoinSettingsPayload(org, true, true))
	}
}
