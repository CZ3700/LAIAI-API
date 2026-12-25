// Package identity 实现自有身份体系（设计文档 §4.1/§4.2）：
// Organization 是账户体系唯一容器，个人账户 = 单成员 org。
package identity

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/dberr"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var (
	ErrEmailTaken      = errors.New("identity: email already registered")
	ErrInvalidInput    = errors.New("identity: invalid input")
	ErrNotActiveMember = errors.New("identity: account inactive or membership revoked")
)

// VerifyActiveMembership：P0-1 安全闭环——校验 (user, org) 当前有效：user.status=active 且
// org.status=active 且 org_members(user,org) 仍存在；三者任一不满足返回 ErrNotActiveMember。
// 用于会话作用域控制面（requireActiveMembership）与 relay per-member key gate（VerifyKey），
// 消解「封禁/移出团队/组织禁用后旧 session 或旧 key 在 TTL 内仍可访问」的越权窗口。
func VerifyActiveMembership(db *gorm.DB, userID, orgID uint64) error {
	var n int64
	if err := db.Raw(`SELECT COUNT(*) FROM org_members m
		JOIN users u ON u.id = m.user_id
		JOIN organizations o ON o.id = m.org_id
		WHERE m.user_id = ? AND m.org_id = ? AND u.status = ? AND o.status = ?`,
		userID, orgID, StatusActive, StatusActive).Scan(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrNotActiveMember
	}
	return nil
}

// VerifyUserActive：仅校验用户本身 active（封禁=全站锁死，用于账户级端点 /me /orgs /switch）。
// 用户不存在（status 扫成 0=Disabled）同样拒绝。
func VerifyUserActive(db *gorm.DB, userID uint64) error {
	var status int8
	if err := db.Raw(`SELECT status FROM users WHERE id = ?`, userID).Scan(&status).Error; err != nil {
		return err
	}
	if status != StatusActive {
		return ErrNotActiveMember
	}
	return nil
}

// VerifyOrgActive：仅校验 org active（用于无具体成员归属的 org 级 API Key）。
func VerifyOrgActive(db *gorm.DB, orgID uint64) error {
	var status int8
	if err := db.Raw(`SELECT status FROM organizations WHERE id = ?`, orgID).Scan(&status).Error; err != nil {
		return err
	}
	if status != StatusActive {
		return ErrNotActiveMember
	}
	return nil
}

const (
	OrgKindPersonal int8 = 0
	OrgKindTeam     int8 = 1

	StatusActive        int8 = 1
	StatusDisabled      int8 = 0
	StatusPendingVerify int8 = 2
)

type User struct {
	DisplayCurrency     string `gorm:"column:display_currency;default:USD"`
	ID                  uint64 `gorm:"primaryKey"`
	UID                 string `gorm:"column:uid" json:"uid"`
	Email               string `gorm:"column:email"`
	EmailCanonical      string `gorm:"column:email_canonical"`
	PasswordHash        string `gorm:"column:password_hash"`
	DisplayName         string `gorm:"column:display_name"`
	TOTPSecretEnc       string `gorm:"column:totp_secret_enc"` // 2FA 共享密钥（信封加密，0017）
	TOTPEnabled         int8   `gorm:"column:totp_enabled"`    // 2FA 是否启用
	TOTPBackupCodesJSON string `gorm:"column:totp_backup_codes_json" json:"-"`
	Role                string `gorm:"column:role"` // 统一角色（0020/0009）：user|support|admin|superadmin
	Status              int8   `gorm:"column:status"`
	EmailVerified       int8      `gorm:"column:email_verified"`                        // 0030：邮箱是否已验证（注册时过验证码即 1，供邮件推送/未验证门控）
	AdminRemark         string    `gorm:"column:admin_remark" json:"-"`                 // 运营备注（0025，gap P2-B）：仅后台可见可改，json:"-" 防原样返回时外露给用户
	Mobile              string    `gorm:"column:mobile;default:''" json:"mobile"`
	WechatID            string    `gorm:"column:wechat_id;default:''" json:"wechat_id"`
	WechatName          string    `gorm:"column:wechat_name;default:''" json:"wechat_name"`
	PayEnabled          int8      `gorm:"column:pay_enabled;default:1" json:"pay_enabled"`
	ModelDiscounts      string    `gorm:"column:model_discounts;default:'{}'" json:"model_discounts"`
	CreatedAt           time.Time `gorm:"column:created_at;autoCreateTime" json:"created_at"`
	UpdatedAt           time.Time `gorm:"column:updated_at;autoUpdateTime" json:"updated_at"`
}

// 统一 4 级角色体系（0009 合并平台角色与组织成员角色，不再分两套名称）。
// 线性等级：superadmin(3) > admin(2) > support(1) > user(0)。X-Admin-Token 视同 superadmin。
const (
	PlatRoleUser       = "user"
	PlatRoleSupport    = "support"
	PlatRoleAdmin      = "admin"
	PlatRoleSuperadmin = "superadmin"

	// 组织成员角色与历史兼容别名（统一映射到 4 级词表）。
	RoleSuperadmin = PlatRoleSuperadmin
	RoleOwner      = PlatRoleSuperadmin // 历史别名：等价于 superadmin（org 最高拥有者）
	RoleAdmin      = PlatRoleAdmin
	RoleSupport    = PlatRoleSupport
	RoleUser       = PlatRoleUser
	RoleMember     = PlatRoleUser // 历史别名：等价于 user
	RoleBilling    = PlatRoleUser // 历史别名：等价于 user
)

// NormalizeRole 将新旧角色名称规范化为统一 4 级词表（superadmin/admin/support/user）。
// 历史组织角色映射：owner -> superadmin，member/billing/空串 -> user；未知值返回小写原串以便校验拦截。
func NormalizeRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case PlatRoleSuperadmin, "owner":
		return PlatRoleSuperadmin
	case PlatRoleAdmin:
		return PlatRoleAdmin
	case PlatRoleSupport:
		return PlatRoleSupport
	case PlatRoleUser, "member", "billing", "":
		return PlatRoleUser
	default:
		return strings.ToLower(strings.TrimSpace(role))
	}
}

// OwnerRoleValues 返回组织拥有者角色在库内的兼容集合，用于 SQL IN ? 查询存量数据与测试行。
func OwnerRoleValues() []string {
	return []string{PlatRoleSuperadmin, "owner"}
}

// IsOrgOwner 判定是否为组织最高拥有者（superadmin 或历史 owner）。
func IsOrgOwner(role string) bool {
	return NormalizeRole(role) == PlatRoleSuperadmin
}

// RoleRank 统一角色等级（未知角色视作最低 user=0）。用于平台后台门禁与组织成员等级守卫。
func RoleRank(role string) int {
	switch NormalizeRole(role) {
	case PlatRoleSuperadmin:
		return 3
	case PlatRoleAdmin:
		return 2
	case PlatRoleSupport:
		return 1
	default:
		return 0
	}
}

// CanManageUser 能否对目标用户/成员执行管理操作（封禁/改角色/移出组织等）。
// superadmin（或历史 owner）可管理任何人；其余角色仅能管理「严格更低」等级者（防平级互掀/提权）。
func CanManageUser(actorRole, targetRole string) bool {
	if NormalizeRole(actorRole) == PlatRoleSuperadmin {
		return true
	}
	return RoleRank(actorRole) > RoleRank(targetRole)
}

// ValidRole 是否是已知可授予的统一 4 级平台角色。
func ValidRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case PlatRoleUser, PlatRoleSupport, PlatRoleAdmin, PlatRoleSuperadmin:
		return true
	}
	return false
}

func (User) TableName() string { return "users" }

type Organization struct {
	ID                     uint64          `gorm:"primaryKey"`
	Slug                   string          `gorm:"column:slug"`
	Name                   string          `gorm:"column:name"`
	Kind                   int8            `gorm:"column:kind"`
	WhiteLabel             int8            `gorm:"column:white_label"`
	Group                  string          `gorm:"column:group_name"`     // 计费分组（0011，差异化定价）
	AffCode                *string         `gorm:"column:aff_code"`       // 邀请码（0016，NULL=未生成）
	InviterOrgID           uint64          `gorm:"column:inviter_org_id"` // 邀请来源组织（0016）
	AllowJoin              int8            `gorm:"column:allow_join"`
	JoinPublic             int8            `gorm:"column:join_public"`
	JoinCode               *string         `gorm:"column:join_code"`
	JoinDefaultRole        string          `gorm:"column:join_default_role"`
	Status                 int8            `gorm:"column:status"`
	LowBalanceAlertUSD     decimal.Decimal `gorm:"column:low_balance_alert_usd"`
	LowBalanceAlertedAt    *time.Time      `gorm:"column:low_balance_alerted_at"`
	FeatureImages          bool            `gorm:"column:feature_images"`
	FeatureVideo           bool            `gorm:"column:feature_video"`
	MaxMembers             int             `gorm:"column:max_members"`
	MaxAPIKeys             int             `gorm:"column:max_api_keys"`
	CreditShards           int             `gorm:"column:credit_shards"`
	NotifyEmailEnabled     bool            `gorm:"column:notify_email_enabled"`
	NotifyWebhookURL       string          `gorm:"column:notify_webhook_url"`
	NotifyWebhookSecretEnc string          `gorm:"column:notify_webhook_secret_enc"`
	NotifyEvents           string          `gorm:"column:notify_events"`
}

func (Organization) TableName() string { return "organizations" }

type OrgMember struct {
	ID     uint64 `gorm:"primaryKey"`
	OrgID  uint64 `gorm:"column:org_id"`
	UserID uint64 `gorm:"column:user_id"`
	Role   string `gorm:"column:role"`
}

func (OrgMember) TableName() string { return "org_members" }

// OrgInvitation：团队邀请（0029）。一行 = 一条「待被邀请人确认」的活动邀请；
// accept/decline/revoke 后整行删除（不留终态，审计走 audit_logs）。
type OrgInvitation struct {
	ID            uint64 `gorm:"primaryKey"`
	OrgID         uint64 `gorm:"column:org_id"`
	InviterUserID uint64 `gorm:"column:inviter_user_id"`
	InviteeUserID uint64 `gorm:"column:invitee_user_id"`
	Role          string `gorm:"column:role"`
	CreatedAt     int64  `gorm:"column:created_at"`
}

func (OrgInvitation) TableName() string { return "org_invitations" }

type RegisterInput struct {
	Email         string
	Password      string
	DisplayName   string
	InviterCode   string // 邀请码（0016，可选）
	EmailVerified bool   // 注册时是否已过邮箱验证码（email_verification_enabled 开启且校验通过）→ 持久化绑定邮箱
}

func b2i8(b bool) int8 {
	if b {
		return 1
	}
	return 0
}

// genAffCode：8 hex 邀请码（crypto/rand）。碰撞概率可忽略，UNIQUE 兜底。
func genAffCode() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Register 创建用户 + 隐式个人 org + owner 成员关系。
// 去重的硬保证是 users.email_canonical UNIQUE（schema 层，红线）；
// HTTP 层（M1）再叠加 Redis SETNX 并发锁作为礼貌性前置，但正确性不依赖它。
func Register(tx *gorm.DB, in RegisterInput) (*User, *Organization, error) {
	canonical, err := CanonicalizeEmail(in.Email)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	hash, err := HashPassword(in.Password)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	name := strings.TrimSpace(in.DisplayName)
	if name == "" {
		name = strings.SplitN(canonical, "@", 2)[0]
	}

	uid, err := idgen.AllocateUserUID(tx)
	if err != nil {
		return nil, nil, err
	}
	u := &User{
		UID:                 uid,
		Email:               strings.TrimSpace(in.Email),
		EmailCanonical:      canonical,
		PasswordHash:        hash,
		DisplayName:         name,
		Role:                PlatRoleUser,
		Status:              StatusActive,
		EmailVerified:       b2i8(in.EmailVerified),
		TOTPBackupCodesJSON: "[]",
	}
	if err := tx.Create(u).Error; err != nil {
		if isDuplicate(err) {
			return nil, nil, ErrEmailTaken
		}
		return nil, nil, err
	}

	// 邀请来源（0016）：邀请码 → 邀请组织 id（无效码静默忽略，不阻断注册）
	var inviterOrgID uint64
	if code := strings.TrimSpace(in.InviterCode); code != "" {
		var inviter Organization
		if tx.Where("aff_code = ?", code).First(&inviter).Error == nil {
			inviterOrgID = inviter.ID
		}
	}
	affCode := genAffCode()
	org := &Organization{
		Slug:            fmt.Sprintf("u-%d", u.ID), // 用户 ID 派生，天然唯一
		Name:            name,
		Kind:            OrgKindPersonal,
		Group:           "default", // 默认计费分组（0011）；显式设避免 GORM 零值覆盖 DB 默认
		AffCode:         &affCode,
		InviterOrgID:    inviterOrgID,
		AllowJoin:       0,
		JoinPublic:      0,
		JoinDefaultRole: PlatRoleUser,
		Status:          StatusActive,
		FeatureImages:   true,
		FeatureVideo:    true,
		CreditShards:    1,
		NotifyEvents:    "[]",
	}
	if err := tx.Create(org).Error; err != nil {
		return nil, nil, err
	}
	m := &OrgMember{OrgID: org.ID, UserID: u.ID, Role: RoleSuperadmin}
	if err := tx.Create(m).Error; err != nil {
		return nil, nil, err
	}
	return u, org, nil
}

// FindUserByEmail 用 canonical 形态查用户（登录入口统一走这里，杜绝 alias 绕过）。
func FindUserByEmail(db *gorm.DB, email string) (*User, error) {
	canonical, err := CanonicalizeEmail(email)
	if err != nil {
		return nil, err
	}
	u := &User{}
	if err := db.Where("email_canonical = ?", canonical).First(u).Error; err != nil {
		return nil, err
	}
	return u, nil
}

func isDuplicate(err error) bool { return dberr.IsDuplicate(err) }
