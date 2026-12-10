package identity

import (
	"cmp"
	"crypto/rand"
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrJoinDisabled           = errors.New("identity: this organization does not allow self-service join")
	ErrInvalidJoinCode        = errors.New("identity: invalid or disabled team join code")
	ErrPersonalOrgNotJoinable = errors.New("identity: personal organization cannot enable team join")
)

// PublicTeamView 开放允许注册用户自助加入的团队视图（不暴露 join_code）。
type PublicTeamView struct {
	OrgID           uint64 `json:"org_id"`
	Name            string `json:"name"`
	JoinDefaultRole string `json:"join_default_role"`
	MemberCount     int64  `json:"member_count"`
	MaxMembers      int    `json:"max_members"`
}

// NormalizeJoinDefaultRole 约束团队开放加入的默认角色，仅允许 user 或 support（防自助提权成 admin）。
func NormalizeJoinDefaultRole(role string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "", PlatRoleUser, "member", "billing":
		return PlatRoleUser, true
	case PlatRoleSupport:
		return PlatRoleSupport, true
	default:
		return "", false
	}
}

const joinCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// GenerateTeamJoinCode 生成唯一的团队加入码（格式 TM-XXXXXXXX）。
func GenerateTeamJoinCode(db *gorm.DB) (string, error) {
	buf := make([]byte, 8)
	for range 8 {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		var sb strings.Builder
		sb.Grow(11)
		sb.WriteString("TM-")
		for _, b := range buf {
			sb.WriteByte(joinCodeAlphabet[b&31])
		}
		code := sb.String()
		var cnt int64
		if err := db.Model(&Organization{}).Where("join_code = ?", code).Count(&cnt).Error; err != nil {
			return "", err
		}
		if cnt == 0 {
			return code, nil
		}
	}
	return "", errors.New("identity: failed to allocate unique team join code")
}

// UpdateTeamJoinSettings 更新团队组织加入策略（仅团队 org 可开启，个人 org 拒绝）。
func UpdateTeamJoinSettings(tx *gorm.DB, orgID uint64, allowJoin, joinPublic bool, defaultRole string, regenerateCode bool) (*Organization, error) {
	var org Organization
	if err := tx.Where("id = ?", orgID).First(&org).Error; err != nil {
		return nil, err
	}
	if org.Kind != OrgKindTeam {
		return nil, ErrPersonalOrgNotJoinable
	}
	if org.Status != StatusActive {
		return nil, ErrNotActiveMember
	}
	normRole, ok := NormalizeJoinDefaultRole(defaultRole)
	if !ok {
		return nil, ErrForbiddenRole
	}
	if !allowJoin {
		joinPublic = false
	}
	if regenerateCode || (allowJoin && (org.JoinCode == nil || strings.TrimSpace(*org.JoinCode) == "")) {
		code, err := GenerateTeamJoinCode(tx)
		if err != nil {
			return nil, err
		}
		org.JoinCode = &code
	}
	updates := map[string]any{
		"allow_join":        b2i8(allowJoin),
		"join_public":       b2i8(joinPublic),
		"join_code":         org.JoinCode,
		"join_default_role": normRole,
	}
	if err := tx.Model(&Organization{}).Where("id = ?", orgID).Updates(updates).Error; err != nil {
		return nil, err
	}
	org.AllowJoin = b2i8(allowJoin)
	org.JoinPublic = b2i8(joinPublic)
	org.JoinDefaultRole = normRole
	return &org, nil
}

// ListPublicJoinableOrgs 列出公开开放加入的活跃团队组织。
func ListPublicJoinableOrgs(db *gorm.DB) ([]PublicTeamView, error) {
	out := make([]PublicTeamView, 0)
	err := db.Table("organizations o").
		Select("o.id AS org_id, o.name, o.join_default_role, (SELECT COUNT(*) FROM org_members m WHERE m.org_id = o.id) AS member_count, o.max_members").
		Where("o.kind = ? AND o.status = ? AND o.allow_join = 1 AND o.join_public = 1", OrgKindTeam, StatusActive).
		Order("o.id DESC").
		Scan(&out).Error
	for i := range out {
		if r, ok := NormalizeJoinDefaultRole(out[i].JoinDefaultRole); ok {
			out[i].JoinDefaultRole = r
		} else {
			out[i].JoinDefaultRole = PlatRoleUser
		}
	}
	return out, err
}

// JoinTeamOrg 注册用户按团队加入码或公开团队 ID 自助加入团队组织。
func JoinTeamOrg(tx *gorm.DB, userID, targetOrgID uint64, joinCode string) (*Organization, string, error) {
	code := strings.ToUpper(strings.TrimSpace(joinCode))
	var org Organization
	switch {
	case code != "":
		if err := tx.Where("join_code = ? AND kind = ? AND status = ? AND allow_join = 1", code, OrgKindTeam, StatusActive).
			First(&org).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, "", ErrInvalidJoinCode
			}
			return nil, "", err
		}
	case targetOrgID > 0:
		if err := tx.Where("id = ? AND kind = ? AND status = ? AND allow_join = 1 AND join_public = 1", targetOrgID, OrgKindTeam, StatusActive).
			First(&org).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, "", ErrJoinDisabled
			}
			return nil, "", err
		}
	default:
		return nil, "", ErrInvalidInput
	}

	if tx.Dialector.Name() != "sqlite" {
		var locked Organization
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", org.ID).First(&locked).Error; err != nil {
			return nil, "", err
		}
	}
	ent, err := LoadEntitlements(tx, org.ID)
	if err != nil {
		return nil, "", err
	}
	if ent.MaxMembers > 0 {
		var n int64
		if err := tx.Model(&OrgMember{}).Where("org_id = ?", org.ID).Count(&n).Error; err != nil {
			return nil, "", err
		}
		if n >= int64(ent.MaxMembers) {
			return nil, "", ErrMemberLimit
		}
	}
	role := cmp.Or(org.JoinDefaultRole, PlatRoleUser)
	if r, ok := NormalizeJoinDefaultRole(role); ok {
		role = r
	} else {
		role = PlatRoleUser
	}
	if err := tx.Create(&OrgMember{OrgID: org.ID, UserID: userID, Role: role}).Error; err != nil {
		if isDuplicate(err) {
			return nil, "", ErrAlreadyMember
		}
		return nil, "", err
	}
	// 自助入队后清理同一团队尚未确认的 pending 邀请，保持状态一致
	_ = tx.Where("org_id = ? AND invitee_user_id = ?", org.ID, userID).Delete(&OrgInvitation{}).Error
	return &org, role, nil
}
