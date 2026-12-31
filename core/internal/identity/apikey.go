package identity

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// API Key 设计（红线：明文任何层永不落库，只存 SHA-256 指纹；明文仅签发时返回一次）。
const keyPrefix = "sk-laiai-"

var (
	ErrKeyInvalid          = errors.New("identity: api key invalid")
	ErrKeyExpired          = errors.New("identity: api key expired")
	ErrKeyRevoked          = errors.New("identity: api key revoked")
	ErrQuotaPeriodAdvanced = errors.New("identity: quota period advanced before reservation")

	defaultCSTZone = time.FixedZone("CST", 8*3600)
)

type APIKey struct {
	VerifiedAccessRevision uint64     `gorm:"-" json:"-"`
	ID                     uint64     `gorm:"primaryKey"`
	OrgID                  uint64     `gorm:"column:org_id"`
	UserID                 *uint64    `gorm:"column:user_id"`
	Name                   string     `gorm:"column:name"`
	Prefix                 string     `gorm:"column:prefix"`
	KID                    string     `gorm:"column:kid"`
	KeyHash                string     `gorm:"column:key_hash"`
	Scopes                 string     `gorm:"column:scopes"`
	Status                 int8       `gorm:"column:status"`
	ExpiresAt              *time.Time `gorm:"column:expires_at"`
	// 精细管控与周期限额（对标 tkeapi ApiToken）
	QuotaLimit         decimal.Decimal `gorm:"column:quota_limit"` // 累计消费上限 USD，<=0=无限
	UsedAmount         decimal.Decimal `gorm:"column:used_amount"` // 已消费 USD
	DailyQuotaLimit    decimal.Decimal `gorm:"column:daily_quota_limit"`
	DailyQuotaUsed     decimal.Decimal `gorm:"column:daily_quota_used"`
	WeeklyQuotaLimit   decimal.Decimal `gorm:"column:weekly_quota_limit"`
	WeeklyQuotaUsed    decimal.Decimal `gorm:"column:weekly_quota_used"`
	MonthlyQuotaLimit  decimal.Decimal `gorm:"column:monthly_quota_limit"`
	MonthlyQuotaUsed   decimal.Decimal `gorm:"column:monthly_quota_used"`
	LastResetDay       string          `gorm:"column:last_reset_day"`
	LastResetWeek      string          `gorm:"column:last_reset_week"`
	LastResetMonth     string          `gorm:"column:last_reset_month"`
	ModelLimits        string          `gorm:"column:model_limits"` // 模型白名单，逗号分隔，空=不限
	AllowIPs           string          `gorm:"column:allow_ips"`    // IP 白名单，逗号/换行分隔，支持 CIDR，空=不限
	RPSLimit           int             `gorm:"column:rps_limit"`    // key 级每秒请求上限，0=不限
	RPMLimit           int             `gorm:"column:rpm_limit"`    // key 级每分钟请求上限，0=不限
	TPMLimit           int             `gorm:"column:tpm_limit"`    // key 级每分钟 Token 上限，0=不限
	RoutePolicy        string          `gorm:"column:route_policy"` // key 级路由策略，空=order 默认
	GroupName          string          `gorm:"column:group_name"`   // 路由分组（空=跟随 org/default；'auto'=自动跨组；其他=严格锁定该分组）
	HighAvailability   int8            `gorm:"column:high_availability"`
	OnlyPlayground2026 int8            `gorm:"column:only_playground_2026"`
	LastUsedAt         *time.Time      `gorm:"column:last_used_at"`
	CreatedAt          time.Time       `gorm:"column:created_at"`
	UpdatedAt          time.Time       `gorm:"column:updated_at"`
}

func (APIKey) TableName() string { return "api_keys" }

// MakeTokenKID 生成 6 位短编号（UID 后 3 位 + 3 位随机数字，对齐 tkeapi make_token_kid）。
func MakeTokenKID(uid uint64) string {
	suffix := fmt.Sprintf("%03d", uid%1000)
	return makeTokenKIDWithSuffix(suffix)
}

// MakeTokenKIDFromUID derives the 6-digit KID from a string UID (last 3 digits) when present.
func MakeTokenKIDFromUID(uid string, fallbackID uint64) string {
	s := strings.TrimSpace(uid)
	if len(s) >= 3 {
		tail := s[len(s)-3:]
		allDigits := true
		for i := range len(tail) {
			if tail[i] < '0' || tail[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return makeTokenKIDWithSuffix(tail)
		}
	}
	return MakeTokenKID(fallbackID)
}

func makeTokenKIDWithSuffix(suffix string) string {
	n, err := rand.Int(rand.Reader, big.NewInt(1000))
	rnd := 0
	if err == nil {
		rnd = int(n.Int64())
	}
	return fmt.Sprintf("%s%03d", suffix, rnd)
}

// QuotaPeriodKeys 计算指定时刻在目标时区下的日/周/月周期键（周键对齐 `%Y-%U` 与前端 getLocalPeriodKeys）。
func QuotaPeriodKeys(now time.Time, loc *time.Location) (day, week, month string) {
	if loc == nil {
		loc = defaultCSTZone
	}
	local := now.In(loc)
	day = local.Format("2006-01-02")
	month = local.Format("2006-01")
	year := local.Year()
	janFirst := time.Date(year, time.January, 1, 0, 0, 0, 0, loc)
	localMidnight := time.Date(year, local.Month(), local.Day(), 0, 0, 0, 0, loc)
	days := int(localMidnight.Sub(janFirst).Hours() / 24)
	weekNum := (days + int(janFirst.Weekday())) / 7
	week = fmt.Sprintf("%04d-%02d", year, weekNum)
	return day, week, month
}

// EffectivePeriodUsage 返回在指定时刻/时区下当前有效的日/周/月已用额度。
func (k *APIKey) EffectivePeriodUsage(now time.Time, loc *time.Location) (daily, weekly, monthly decimal.Decimal) {
	if k == nil {
		return decimal.Zero, decimal.Zero, decimal.Zero
	}
	day, week, month := QuotaPeriodKeys(now, loc)
	if k.LastResetDay == day {
		daily = k.DailyQuotaUsed
	}
	if k.LastResetWeek == week {
		weekly = k.WeeklyQuotaUsed
	}
	if k.LastResetMonth == month {
		monthly = k.MonthlyQuotaUsed
	}
	return daily, weekly, monthly
}

// HasAnyQuotaLimit reports whether the key enforces cumulative or periodic spending caps.
func (k *APIKey) HasAnyQuotaLimit() bool {
	if k == nil {
		return false
	}
	return k.QuotaLimit.IsPositive() ||
		!k.DailyQuotaLimit.IsNegative() ||
		!k.WeeklyQuotaLimit.IsNegative() ||
		!k.MonthlyQuotaLimit.IsNegative()
}

// KeyHash returns the deterministic SHA-256 fingerprint for a plaintext API key.
func KeyHash(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// AllowsModel 返回该 Key 是否允许使用指定模型（空白名单 = 允许全部）。
func (k *APIKey) AllowsModel(model string) bool {
	if k == nil {
		return false
	}
	return LegacyModelAllowed(k.ModelLimits, model)
}

// LegacyModelAllowed preserves CSV model allowlist matching.
func LegacyModelAllowed(modelLimits, model string) bool {
	if strings.TrimSpace(modelLimits) == "" {
		return true
	}
	for entry := range strings.SplitSeq(modelLimits, ",") {
		if strings.TrimSpace(entry) == model {
			return true
		}
	}
	return false
}

// AllowsIP 返回调用方 IP 是否在白名单内（空=不限）。支持精确 IP 与 CIDR。
func (k *APIKey) AllowsIP(ip string) bool {
	if k == nil {
		return false
	}
	if strings.TrimSpace(k.AllowIPs) == "" {
		return true
	}
	parsed := net.ParseIP(ip)
	for _, entry := range strings.FieldsFunc(k.AllowIPs, func(r rune) bool {
		return r == '\n' || r == ',' || r == ' ' || r == '\r' || r == '\t'
	}) {
		if entry == ip {
			return true
		}
		if _, cidr, err := net.ParseCIDR(entry); err == nil && parsed != nil && cidr.Contains(parsed) {
			return true
		}
	}
	return false
}

// QuotaExhausted 返回该 Key 是否已用满累计额度（无限额度 <=0 恒为 false）。
func (k *APIKey) QuotaExhausted() bool {
	if k == nil {
		return false
	}
	return k.QuotaLimit.IsPositive() && k.UsedAmount.GreaterThanOrEqual(k.QuotaLimit)
}

// ExhaustedQuotaCode 按 总 -> 日 -> 周 -> 月 顺序返回首个已耗尽维度的错误码（未耗尽返回空串）。
func (k *APIKey) ExhaustedQuotaCode(now time.Time, loc *time.Location) string {
	if k == nil {
		return ""
	}
	if k.QuotaExhausted() {
		return "quota_total"
	}
	daily, weekly, monthly := k.EffectivePeriodUsage(now, loc)
	if !k.DailyQuotaLimit.IsNegative() && daily.GreaterThanOrEqual(k.DailyQuotaLimit) {
		return "quota_daily"
	}
	if !k.WeeklyQuotaLimit.IsNegative() && weekly.GreaterThanOrEqual(k.WeeklyQuotaLimit) {
		return "quota_weekly"
	}
	if !k.MonthlyQuotaLimit.IsNegative() && monthly.GreaterThanOrEqual(k.MonthlyQuotaLimit) {
		return "quota_monthly"
	}
	return ""
}

// QuotaExhaustedAt 返回该 Key 在指定时刻是否已触发累计或任一周期额度上限。
func (k *APIKey) QuotaExhaustedAt(now time.Time, loc *time.Location) bool {
	return k.ExhaustedQuotaCode(now, loc) != ""
}

type IssueKeyInput struct {
	OrgID              uint64
	UserID             *uint64 // per-member key；org 级 key 传 nil
	Name               string
	Scopes             string
	ExpiresAt          *time.Time
	QuotaLimit         decimal.Decimal // 累计消费上限 USD，<=0=无限
	DailyQuotaLimit    *float64        // nil 或 <0 = 无限
	WeeklyQuotaLimit   *float64        // nil 或 <0 = 无限
	MonthlyQuotaLimit  *float64        // nil 或 <0 = 无限
	ModelLimits        string          // 模型白名单
	AllowIPs           string          // IP 白名单
	RPSLimit           int             // key 级每秒请求上限，0=不限
	RPMLimit           int             // key 级每分钟请求上限，0=不限
	TPMLimit           int             // key 级每分钟 Token 上限，0=不限
	RoutePolicy        string          // key 级路由策略，调用方先过白名单校验
	GroupName          string          // 路由分组，空=跟随 org/default
	HighAvailability   *int8           // nil 默认为 1
	OnlyPlayground2026 int8            // 1=仅限创作中心2026使用
	MaxKeys            int             // org 活跃 Key 上限（entitlements），0=不限
}

func resolvePeriodicLimit(v *float64) decimal.Decimal {
	if v == nil || *v < 0 {
		return decimal.NewFromInt(-1)
	}
	return decimal.NewFromFloat(*v)
}

// IssueKey 签发新 Key。返回 (明文, 记录)；明文此后不可再取。
func IssueKey(tx *gorm.DB, in IssueKeyInput) (string, *APIKey, error) {
	if tx == nil || in.OrgID == 0 {
		return "", nil, ErrInvalidInput
	}
	var plain string
	var key *APIKey
	err := tx.Transaction(func(inner *gorm.DB) error {
		var e error
		plain, key, e = issueKeyTx(inner, in)
		return e
	})
	if err != nil {
		return "", nil, err
	}
	return plain, key, nil
}

func issueKeyTx(tx *gorm.DB, in IssueKeyInput) (string, *APIKey, error) {
	if in.OrgID == 0 {
		return "", nil, ErrInvalidInput
	}
	if in.MaxKeys > 0 {
		var n int64
		if err := tx.Model(&APIKey{}).
			Where("org_id = ? AND status = ?", in.OrgID, StatusActive).Count(&n).Error; err != nil {
			return "", nil, err
		}
		if n >= int64(in.MaxKeys) {
			return "", nil, ErrKeyLimit
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	plaintext := keyPrefix + base64.RawURLEncoding.EncodeToString(raw) // 9 + 43 字符
	sum := sha256.Sum256([]byte(plaintext))

	kidOwner := in.OrgID
	kidOwnerUID := ""
	if in.UserID != nil && *in.UserID > 0 {
		kidOwner = *in.UserID
		var uidRow string
		if err := tx.Table("users").Select("uid").Where("id = ?", *in.UserID).Scan(&uidRow).Error; err == nil {
			kidOwnerUID = uidRow
		}
	}
	ha := int8(1)
	if in.HighAvailability != nil {
		if *in.HighAvailability == 0 {
			ha = 0
		}
	}

	k := &APIKey{
		OrgID:              in.OrgID,
		UserID:             in.UserID,
		Name:               cmp.Or(strings.TrimSpace(in.Name), "default"),
		Prefix:             plaintext[:len(keyPrefix)+7], // 展示用 "sk-laiai-Ab3dEf9"
		KID:                MakeTokenKIDFromUID(kidOwnerUID, kidOwner),
		KeyHash:            hex.EncodeToString(sum[:]),
		Scopes:             in.Scopes,
		Status:             StatusActive,
		ExpiresAt:          in.ExpiresAt,
		QuotaLimit:         in.QuotaLimit,
		DailyQuotaLimit:    resolvePeriodicLimit(in.DailyQuotaLimit),
		WeeklyQuotaLimit:   resolvePeriodicLimit(in.WeeklyQuotaLimit),
		MonthlyQuotaLimit:  resolvePeriodicLimit(in.MonthlyQuotaLimit),
		ModelLimits:        in.ModelLimits,
		AllowIPs:           in.AllowIPs,
		RPSLimit:           max(0, in.RPSLimit),
		RPMLimit:           max(0, in.RPMLimit),
		TPMLimit:           max(0, in.TPMLimit),
		RoutePolicy:        in.RoutePolicy,
		GroupName:          strings.TrimSpace(in.GroupName),
		HighAvailability:   ha,
		OnlyPlayground2026: in.OnlyPlayground2026,
	}
	if err := tx.Create(k).Error; err != nil {
		return "", nil, err
	}
	return plaintext, k, nil
}

type verifyJoinedRow struct {
	GrantRevision uint64 `gorm:"column:grant_revision"`
	APIKey        `gorm:"embedded"`
	OrgStatus     *int8   `gorm:"column:org_status"`
	UserStatus    *int8   `gorm:"column:user_status"`
	MemberID      *uint64 `gorm:"column:member_id"`
}

func isMissingVerifyJoinTableErr(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "no such table") ||
		strings.Contains(s, "does not exist") ||
		strings.Contains(s, "undefined_table") ||
		strings.Contains(s, "no such column")
}

// VerifyKey 校验明文 Key，返回有效记录。无效/吊销/过期分别返回对应错误。
func VerifyKey(db *gorm.DB, plaintext string, now time.Time) (*APIKey, error) {
	if !strings.HasPrefix(plaintext, keyPrefix) {
		return nil, ErrKeyInvalid
	}
	return verifyKeyHash(db, KeyHash(plaintext), now)
}

func verifyKeyHash(db *gorm.DB, keyHash string, now time.Time) (*APIKey, error) {
	var joined verifyJoinedRow
	// Select the primary permission epoch in the same MVCC statement as
	// the identity. A separate later read could attach a newer grant to
	// an already revoked cached key.
	grant := "0"
	if db.Dialector.Name() == "postgres" {
		grant = "(SELECT access_revision FROM route_generation WHERE singleton=1)"
	}
	tx := db.Raw(
		`SELECT k.*, `+grant+` AS grant_revision,o.status AS org_status, u.status AS user_status, m.id AS member_id
		 FROM api_keys k
		 LEFT JOIN organizations o ON o.id = k.org_id
		 LEFT JOIN users u ON u.id = k.user_id
		 LEFT JOIN org_members m ON m.org_id = k.org_id AND m.user_id = k.user_id
		 WHERE k.key_hash = ?
		 LIMIT 1`,
		keyHash,
	).Scan(&joined)
	if tx.Error != nil && db.Dialector.Name() != "postgres" && isMissingVerifyJoinTableErr(tx.Error) {
		return verifyKeyFallback(db, keyHash, now)
	}
	if tx.Error != nil {
		return nil, tx.Error
	}
	if joined.ID == 0 {
		return nil, ErrKeyInvalid
	}
	k := &joined.APIKey
	k.VerifiedAccessRevision = joined.GrantRevision
	if k.Status != StatusActive {
		return nil, ErrKeyRevoked
	}
	if k.ExpiresAt != nil && now.After(*k.ExpiresAt) {
		return nil, ErrKeyExpired
	}
	if joined.OrgStatus == nil || *joined.OrgStatus != StatusActive {
		return nil, ErrNotActiveMember
	}
	if k.UserID != nil {
		if joined.MemberID == nil || joined.UserStatus == nil || *joined.UserStatus != StatusActive {
			return nil, ErrNotActiveMember
		}
	}
	return k, nil
}

func verifyKeyFallback(db *gorm.DB, keyHash string, now time.Time) (*APIKey, error) {
	k := &APIKey{}
	if err := db.Where("key_hash = ?", keyHash).First(k).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrKeyInvalid
		}
		return nil, err
	}
	if k.Status != StatusActive {
		return nil, ErrKeyRevoked
	}
	if k.ExpiresAt != nil && now.After(*k.ExpiresAt) {
		return nil, ErrKeyExpired
	}
	if k.UserID != nil {
		if err := VerifyActiveMembership(db, *k.UserID, k.OrgID); err != nil {
			return nil, err
		}
	} else if err := VerifyOrgActive(db, k.OrgID); err != nil {
		return nil, err
	}
	return k, nil
}

// RevokeKey 吊销（幂等：重复吊销无害）。
func RevokeKey(tx *gorm.DB, keyID uint64) error {
	return RevokeKeyScoped(tx, keyID, 0)
}

// RevokeKeyScoped 仅在 orgID 匹配（或 orgID=0 信任内部调用）时原子将 Key 置为禁用。
func RevokeKeyScoped(tx *gorm.DB, keyID, orgID uint64) error {
	return tx.Transaction(func(inner *gorm.DB) error {
		var key APIKey
		q := inner.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", keyID)
		if orgID != 0 {
			q = q.Where("org_id = ?", orgID)
		}
		if err := q.Take(&key).Error; err != nil {
			return err
		}
		if key.Status == StatusDisabled {
			return nil
		}
		return inner.Model(&APIKey{}).Where("id = ? AND org_id = ?", key.ID, key.OrgID).
			Update("status", StatusDisabled).Error
	})
}

// AddKeyUsageSigned 原子调整 used_amount 与当前活跃周期用量（允许负 delta），用于 reserve->actual 对账与失败退还。
func AddKeyUsageSigned(db *gorm.DB, keyID uint64, delta decimal.Decimal) error {
	return adjustKeyUsage(db, 0, keyID, delta, time.Now())
}

// AdjustReservedKeyUsage applies the difference to the period in which the
// reservation was made. A later reset must not absorb an earlier refund.
func AdjustReservedKeyUsage(db *gorm.DB, orgID, keyID uint64, delta decimal.Decimal, reservedAt time.Time) error {
	if db == nil || orgID == 0 || keyID == 0 {
		return ErrKeyInvalid
	}
	return adjustKeyUsage(db, orgID, keyID, delta, reservedAt)
}

func adjustKeyUsage(db *gorm.DB, orgID, keyID uint64, delta decimal.Decimal, reservedAt time.Time) error {
	if delta.IsZero() {
		return nil
	}
	day, week, month := QuotaPeriodKeys(reservedAt, defaultCSTZone)
	query := `UPDATE api_keys
		 SET used_amount = used_amount + ?,
		     daily_quota_used = CASE WHEN last_reset_day = ? THEN CASE WHEN daily_quota_used + ? < 0 THEN 0 ELSE daily_quota_used + ? END ELSE daily_quota_used END,
		     weekly_quota_used = CASE WHEN last_reset_week = ? THEN CASE WHEN weekly_quota_used + ? < 0 THEN 0 ELSE weekly_quota_used + ? END ELSE weekly_quota_used END,
		     monthly_quota_used = CASE WHEN last_reset_month = ? THEN CASE WHEN monthly_quota_used + ? < 0 THEN 0 ELSE monthly_quota_used + ? END ELSE monthly_quota_used END,
		     updated_at = CURRENT_TIMESTAMP
		 WHERE id = ?`
	args := []any{
		delta,
		day, delta, delta,
		week, delta, delta,
		month, delta, delta,
		keyID,
	}
	if orgID != 0 {
		query += " AND org_id = ?"
		args = append(args, orgID)
	}
	result := db.Exec(query, args...)
	if result.Error == nil && orgID != 0 && result.RowsAffected != 1 {
		return ErrKeyInvalid
	}
	return result.Error
}

// RecordUnlimitedKeyUsage atomically adds settled usage to an unlimited key in a single UPDATE without pre-lock.
func RecordUnlimitedKeyUsage(db *gorm.DB, keyID uint64, delta decimal.Decimal, now time.Time) error {
	if db == nil || keyID == 0 || !delta.IsPositive() {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return recordUsageWindow(db, keyID, newUsageWindow(now, delta))
}

func recordUsageWindow(db *gorm.DB, keyID uint64, usage usageWindow) error {
	day, week, month := QuotaPeriodKeys(usage.day, defaultCSTZone)
	p := usage.periods()
	return db.Exec(
		`UPDATE api_keys
		 SET used_amount = used_amount + ?,
		     daily_quota_used = CASE WHEN last_reset_day > ? THEN daily_quota_used WHEN last_reset_day = ? THEN daily_quota_used + ? ELSE ? END,
		     weekly_quota_used = CASE WHEN last_reset_week > ? THEN weekly_quota_used WHEN last_reset_week = ? THEN weekly_quota_used + ? ELSE ? END,
		     monthly_quota_used = CASE WHEN last_reset_month > ? THEN monthly_quota_used WHEN last_reset_month = ? THEN monthly_quota_used + ? ELSE ? END,
		     last_reset_day = CASE WHEN last_reset_day > ? THEN last_reset_day ELSE ? END,
		     last_reset_week = CASE WHEN last_reset_week > ? THEN last_reset_week ELSE ? END,
		     last_reset_month = CASE WHEN last_reset_month > ? THEN last_reset_month ELSE ? END,
		     last_used_at = CURRENT_TIMESTAMP,
		     updated_at = CURRENT_TIMESTAMP
		 WHERE id = ?`,
		usage.total,
		day, day, p.daily, p.daily,
		week, week, p.weekly, p.weekly,
		month, month, p.monthly, p.monthly,
		day, day, week, week, month, month,
		keyID,
	).Error
}

type preVerifiedAPIKeyCtxKey struct{}

// ManagedPlaygroundKeyName is the reserved name for auto-managed Playground 2026 tokens.
const ManagedPlaygroundKeyName = "创作中心2026"

// WithPreVerifiedAPIKey attaches an already-authorized APIKey to a request context.
// Only internal session-authenticated proxies (e.g. Playground 2026) may call this;
// external HTTP traffic can never populate this context key.
func WithPreVerifiedAPIKey(ctx context.Context, k *APIKey) context.Context {
	if ctx == nil || k == nil {
		return ctx
	}
	cp := *k
	return context.WithValue(ctx, preVerifiedAPIKeyCtxKey{}, &cp)
}

// PreVerifiedAPIKeyFromContext returns the internal pre-verified APIKey attached to ctx, if any.
func PreVerifiedAPIKeyFromContext(ctx context.Context) (*APIKey, bool) {
	if ctx == nil {
		return nil, false
	}
	k, ok := ctx.Value(preVerifiedAPIKeyCtxKey{}).(*APIKey)
	if !ok || k == nil {
		return nil, false
	}
	cp := *k
	return &cp, true
}

// PlaygroundCatalogScope reads only the routing fields for an active member.
// Before the first generation the default scope has no key ID. It must never
// be passed to a relay handler or used as a credential.
func PlaygroundCatalogScope(ctx context.Context, db *gorm.DB, orgID, userID uint64, now time.Time) (*APIKey, error) {
	if db == nil || orgID == 0 || userID == 0 {
		return nil, ErrInvalidInput
	}
	grant := "0"
	if db.Dialector.Name() == "postgres" {
		grant = "(SELECT access_revision FROM route_generation WHERE singleton=1)"
	}
	var row struct {
		ID, OrgID, GrantRevision         uint64
		Status                           int8
		GroupName, ModelLimits, AllowIPs string
		ExpiresAt                        *time.Time
	}
	// Keep the same member/key ordering as EnsureManagedPlaygroundKey, including
	// disabled rows. A disabled key must never fall back to a default scope.
	err := db.WithContext(ctx).Raw(`SELECT m.org_id,k.id,k.status,k.expires_at,k.group_name,k.model_limits,k.allow_ips,`+grant+` AS grant_revision
		FROM org_members m JOIN users u ON u.id=m.user_id AND u.status=1
		JOIN organizations o ON o.id=m.org_id AND o.status=1
		LEFT JOIN api_keys k ON k.org_id=m.org_id AND k.user_id=m.user_id AND k.only_playground_2026=1
		WHERE m.org_id=? AND m.user_id=? ORDER BY k.status DESC,k.id ASC LIMIT 1`, orgID, userID).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.OrgID != orgID {
		return nil, ErrNotActiveMember
	}
	if row.ID != 0 && (row.Status != StatusActive || row.ExpiresAt != nil && !now.Before(*row.ExpiresAt)) {
		return nil, ErrKeyRevoked
	}
	return &APIKey{ID: row.ID, OrgID: orgID, UserID: &userID, GroupName: row.GroupName,
		ModelLimits: row.ModelLimits, AllowIPs: row.AllowIPs, ExpiresAt: row.ExpiresAt,
		VerifiedAccessRevision: row.GrantRevision}, nil
}

// EnsureManagedPlaygroundKey finds or atomically creates the user's zero-plaintext
// managed API key for Playground 2026. The generated plaintext secret is discarded immediately.
func EnsureManagedPlaygroundKey(ctx context.Context, db *gorm.DB, orgID, userID uint64, now time.Time) (*APIKey, error) {
	if db == nil || orgID == 0 || userID == 0 {
		return nil, ErrInvalidInput
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	db = db.WithContext(ctx)
	lookup := func(conn *gorm.DB) (string, error) {
		var row APIKey
		err := conn.Select("key_hash").
			Where("org_id = ? AND user_id = ? AND only_playground_2026 = 1", orgID, userID).
			Order("status DESC, id ASC").Take(&row).Error
		return row.KeyHash, err
	}
	digest, err := lookup(db)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = db.Transaction(func(tx *gorm.DB) error {
			// Serialize only first use per membership. Never replace a disabled key.
			var member OrgMember
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("org_id = ? AND user_id = ?", orgID, userID).Take(&member).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotActiveMember
			}
			if err != nil {
				return err
			}
			digest, err = lookup(tx)
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err := VerifyActiveMembership(tx, userID, orgID); err != nil {
				return err
			}
			ha := int8(0)
			_, key, err := issueKeyTx(tx, IssueKeyInput{
				OrgID: orgID, UserID: &userID, Name: ManagedPlaygroundKeyName,
				Scopes: "relay", HighAvailability: &ha, OnlyPlayground2026: 1,
			})
			if err != nil {
				return err
			}
			digest = key.KeyHash
			return nil
		})
	}
	if err != nil {
		return nil, fmt.Errorf("ensure playground managed key: %w", err)
	}

	// Use the same primary snapshot as ordinary relay requests. The raw row
	// from issueKeyTx has no membership check or verified access revision.
	key, err := verifyKeyHash(db, digest, now)
	if err != nil {
		return nil, err
	}
	owned := key.OrgID == orgID && key.UserID != nil && *key.UserID == userID
	if !owned || key.OnlyPlayground2026 != 1 {
		return nil, ErrKeyInvalid
	}
	return key, nil
}

// ReserveKeyQuota 在请求受理前原子预留总额度与日/周/月周期额度（P0-3：消解 quota 并发超支）。
// 软上限语义：仅当累计及各已启用周期额度均未触顶时才原子增量放行；无限额度（总 <=0、周期 <0）不拦。
func ReserveKeyQuota(db *gorm.DB, keyID uint64, amount decimal.Decimal) bool {
	ok, err := reserveKeyQuota(db, 0, keyID, amount, time.Now().UTC())
	return err == nil && ok
}

// ReserveKeyQuotaForOrg applies the same soft limits inside a caller-owned
// settlement transaction. An unavailable database is distinct from refusal.
func ReserveKeyQuotaForOrg(tx *gorm.DB, orgID, keyID uint64, amount decimal.Decimal, now time.Time) (bool, error) {
	if tx == nil || orgID == 0 || keyID == 0 {
		return false, ErrKeyInvalid
	}
	ok, err := reserveKeyQuota(tx, orgID, keyID, amount, now)
	if err != nil || ok {
		return ok, err
	}
	// No matching key must never look like a confirmed quota refusal.
	var key APIKey
	err = tx.Select("id", "last_reset_day", "last_reset_week", "last_reset_month").Where("id = ? AND org_id = ?", keyID, orgID).Take(&key).Error
	if err == nil {
		day, week, month := QuotaPeriodKeys(now, defaultCSTZone)
		if key.LastResetDay > day || key.LastResetWeek > week || key.LastResetMonth > month {
			return false, ErrQuotaPeriodAdvanced
		}
	}
	return false, err
}

func reserveKeyQuota(db *gorm.DB, orgID, keyID uint64, amount decimal.Decimal, now time.Time) (bool, error) {
	if !amount.IsPositive() {
		return true, nil
	}
	day, week, month := QuotaPeriodKeys(now, defaultCSTZone)
	query := `UPDATE api_keys
		 SET used_amount = used_amount + ?,
		     daily_quota_used = CASE WHEN last_reset_day = ? THEN daily_quota_used + ? ELSE ? END,
		     weekly_quota_used = CASE WHEN last_reset_week = ? THEN weekly_quota_used + ? ELSE ? END,
		     monthly_quota_used = CASE WHEN last_reset_month = ? THEN monthly_quota_used + ? ELSE ? END,
		     last_reset_day = ?,
		     last_reset_week = ?,
		     last_reset_month = ?,
		     last_used_at = CURRENT_TIMESTAMP,
		     updated_at = CURRENT_TIMESTAMP
		 WHERE id = ?
		   AND COALESCE(last_reset_day, '') <= ?
		   AND COALESCE(last_reset_week, '') <= ?
		   AND COALESCE(last_reset_month, '') <= ?
		   AND (quota_limit <= 0 OR used_amount < quota_limit)
		   AND (daily_quota_limit < 0 OR (CASE WHEN last_reset_day = ? THEN daily_quota_used ELSE 0 END) < daily_quota_limit)
		   AND (weekly_quota_limit < 0 OR (CASE WHEN last_reset_week = ? THEN weekly_quota_used ELSE 0 END) < weekly_quota_limit)
		   AND (monthly_quota_limit < 0 OR (CASE WHEN last_reset_month = ? THEN monthly_quota_used ELSE 0 END) < monthly_quota_limit)`
	args := []any{
		amount,
		day, amount, amount,
		week, amount, amount,
		month, amount, amount,
		day, week, month,
		keyID,
		day, week, month,
		day, week, month,
	}
	if orgID != 0 {
		query += " AND org_id = ?"
		args = append(args, orgID)
	}
	res := db.Exec(query, args...)
	return res.RowsAffected == 1, res.Error
}
