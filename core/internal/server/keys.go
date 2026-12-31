package server

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type createKeyReq struct {
	Name              string   `json:"name"`
	Scopes            string   `json:"scopes"`
	ExpiresInDays     int      `json:"expires_in_days"`     // 0 = 永不过期
	QuotaLimit        string   `json:"quota_limit"`         // 累计消费上限 USD，空/0=无限
	DailyQuotaLimit   *float64 `json:"daily_quota_limit"`   // 日上限，空/-1=无限
	WeeklyQuotaLimit  *float64 `json:"weekly_quota_limit"`  // 周上限，空/-1=无限
	MonthlyQuotaLimit *float64 `json:"monthly_quota_limit"` // 月上限，空/-1=无限
	ModelLimits       []string `json:"model_limits"`        // 模型白名单，空=不限
	AllowIPs          string   `json:"allow_ips"`           // IP 白名单（逗号/换行），空=不限
	RPSLimit          int      `json:"rps_limit"`           // key 级每秒请求上限，0=不限
	RPMLimit          int      `json:"rpm_limit"`           // key 级每分钟请求上限，0=不限
	TPMLimit          int      `json:"tpm_limit"`           // key 级每分钟 Token 上限，0=不限
	RoutePolicy       string   `json:"route_policy"`        // key 级路由策略：''|order|latency|throughput|price
	GroupName         string   `json:"group_name"`          // 路由分组，''|auto|group
	HighAvailability  *int8    `json:"high_availability"`   // 高可用开关，默认 1
}

func (s *Server) createKey(c *gin.Context) {
	claims := mustClaims(c)
	var req createKeyReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	requestID := rand.Text()
	c.Header("X-Request-ID", requestID)
	var expires *time.Time
	if req.ExpiresInDays > 0 {
		t := s.now().AddDate(0, 0, req.ExpiresInDays)
		expires = &t
	}
	quota := decimal.Zero
	if req.QuotaLimit != "" {
		var err error
		if quota, err = decimal.NewFromString(req.QuotaLimit); err != nil || quota.IsNegative() {
			fail(c, http.StatusBadRequest, "quota_limit must be a non-negative decimal string")
			return
		}
	}
	if req.RPSLimit < 0 || req.RPMLimit < 0 || req.TPMLimit < 0 {
		fail(c, http.StatusBadRequest, "rps_limit, rpm_limit and tpm_limit must be non-negative")
		return
	}
	if !relay.ValidRoutePolicy(req.RoutePolicy) {
		fail(c, http.StatusBadRequest, "route_policy must be one of: order, latency, throughput, price")
		return
	}
	groupName, gerr := s.validateTokenGroupName(c.Request.Context(), claims.OrgID, req.GroupName)
	if gerr != nil {
		fail(c, http.StatusBadRequest, gerr.Error())
		return
	}
	var plaintext string
	var key *identity.APIKey
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var org identity.Organization
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", claims.OrgID).Take(&org).Error; err != nil {
			return err
		}
		if err := identity.VerifyActiveMembership(tx, claims.UserID, claims.OrgID); err != nil {
			return err
		}
		ent, err := identity.LoadEntitlements(tx, claims.OrgID)
		if err != nil {
			return err
		}
		uid := claims.UserID
		plaintext, key, err = identity.IssueKey(tx, identity.IssueKeyInput{
			OrgID:             claims.OrgID,
			UserID:            &uid,
			Name:              req.Name,
			Scopes:            req.Scopes,
			ExpiresAt:         expires,
			QuotaLimit:        quota,
			DailyQuotaLimit:   req.DailyQuotaLimit,
			WeeklyQuotaLimit:  req.WeeklyQuotaLimit,
			MonthlyQuotaLimit: req.MonthlyQuotaLimit,
			ModelLimits:       joinTrim(req.ModelLimits),
			AllowIPs:          req.AllowIPs,
			RPSLimit:          req.RPSLimit,
			RPMLimit:          req.RPMLimit,
			TPMLimit:          req.TPMLimit,
			RoutePolicy:       req.RoutePolicy,
			GroupName:         groupName,
			HighAvailability:  req.HighAvailability,
			MaxKeys:           ent.MaxAPIKeys,
		})
		return err
	})
	if errors.Is(err, identity.ErrKeyLimit) {
		fail(c, http.StatusForbidden, "api key limit reached for this organization")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "key issue failed")
		return
	}
	s.invalidateCache(relay.KindAPIKey, "")
	// 明文仅此一次返回（红线 7）
	c.JSON(http.StatusCreated, gin.H{
		"id":         key.ID,
		"key":        plaintext,
		"prefix":     key.Prefix,
		"kid":        key.KID,
		"name":       key.Name,
		"group_name": key.GroupName,
	})
}

func (s *Server) listKeys(c *gin.Context) {
	claims := mustClaims(c)
	s.FlushKeyUsage(c.Request.Context())
	var keys []identity.APIKey
	if err := s.db.Where("org_id = ?", claims.OrgID).Order("id DESC").Find(&keys).Error; err != nil {
		fail(c, http.StatusInternalServerError, "list failed")
		return
	}
	out := make([]gin.H, 0, len(keys))
	for _, k := range keys {
		out = append(out, gin.H{
			"id":                   k.ID,
			"only_playground_2026": k.OnlyPlayground2026,
			"prefix":               k.Prefix,
			"kid":                  k.KID,
			"name":                 k.Name,
			"scopes":               k.Scopes,
			"status":               k.Status,
			"expires_at":           k.ExpiresAt,
			"quota_limit":          k.QuotaLimit,
			"used_amount":          k.UsedAmount,
			"daily_quota_limit":    decFloat(k.DailyQuotaLimit),
			"daily_quota_used":     decFloat(k.DailyQuotaUsed),
			"weekly_quota_limit":   decFloat(k.WeeklyQuotaLimit),
			"weekly_quota_used":    decFloat(k.WeeklyQuotaUsed),
			"monthly_quota_limit":  decFloat(k.MonthlyQuotaLimit),
			"monthly_quota_used":   decFloat(k.MonthlyQuotaUsed),
			"model_limits":         k.ModelLimits,
			"allow_ips":            k.AllowIPs,
			"rps_limit":            k.RPSLimit,
			"rpm_limit":            k.RPMLimit,
			"tpm_limit":            k.TPMLimit,
			"route_policy":         k.RoutePolicy,
			"group_name":           k.GroupName,
			"high_availability":    k.HighAvailability,
		})
	}
	c.JSON(http.StatusOK, gin.H{"keys": out})
}

// joinTrim：去空白后逗号连接（空切片 -> 空串 = 不限）。
func joinTrim(items []string) string {
	cleaned := make([]string, 0, len(items))
	for _, s := range items {
		if t := strings.TrimSpace(s); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	return strings.Join(cleaned, ",")
}

func (s *Server) revokeKey(c *gin.Context) {
	claims := mustClaims(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid key id")
		return
	}
	k := &identity.APIKey{}
	if err := s.db.Where("id = ? AND org_id = ?", id, claims.OrgID).First(k).Error; err != nil {
		fail(c, http.StatusNotFound, "key not found")
		return
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return identity.RevokeKeyScoped(tx, k.ID, claims.OrgID)
	}); err != nil {
		fail(c, http.StatusInternalServerError, "revoke failed")
		return
	}
	s.invalidateCache(relay.KindAPIKey, "")
	c.JSON(http.StatusOK, gin.H{"revoked": k.ID})
}

// deleteKey retains revoked Keys referenced by historical video billing.
func (s *Server) deleteKey(c *gin.Context) {
	claims := mustClaims(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid key id")
		return
	}
	if id == 0 {
		fail(c, http.StatusNotFound, "key not found")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
	defer cancel()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return identity.PurgeRevokedKeyTx(tx, claims.OrgID, id, hasActiveTaskForKeyTx)
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "key not found")
		return
	}
	if errors.Is(err, identity.ErrKeyPurgeManaged) {
		fail(c, http.StatusForbidden, "cannot delete a managed token")
		return
	}
	if errors.Is(err, identity.ErrKeyPurgeActive) {
		fail(c, http.StatusBadRequest, "revoke the key before deleting it")
		return
	}
	if errors.Is(err, identity.ErrKeyPurgeReferenced) {
		fail(c, http.StatusConflict, "key has in-flight tasks; revoke stays active until tasks settle")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "key deletion unavailable")
		return
	}
	s.invalidateCache(relay.KindAPIKey, "")
	c.JSON(http.StatusOK, gin.H{"deleted": id})
}

func hasActiveTaskForKeyTx(tx *gorm.DB, orgID, keyID uint64) (bool, error) {
	var hitID uint64
	err := tx.Table("tasks").Select("id").
		Where("org_id = ? AND api_key_id = ? AND status IN ?", orgID, keyID, []string{"queued", "running"}).
		Limit(1).Take(&hitID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
