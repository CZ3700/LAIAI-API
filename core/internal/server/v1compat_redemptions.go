package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/idgen"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const redemptionSettingKey = "redemption_enabled"

type RedemptionCode struct {
	ID                 uint64          `gorm:"primaryKey" json:"id"`
	ActivityID         string          `gorm:"column:activity_id" json:"activity_id"`
	Name               string          `gorm:"column:name" json:"name"`
	Code               string          `gorm:"column:code" json:"code"`
	CodeType           string          `gorm:"column:code_type" json:"code_type"`
	Quota              decimal.Decimal `gorm:"column:quota" json:"quota"`
	WorthQuota         decimal.Decimal `gorm:"column:worth_quota" json:"worth_quota"`
	VoucherDiscount    decimal.Decimal `gorm:"column:voucher_discount" json:"voucher_discount"`
	AllowedModelsJSON  string          `gorm:"column:allowed_models_json" json:"allowed_models_json"`
	ModelDiscountsJSON string          `gorm:"column:model_discounts_json" json:"model_discounts_json"`
	MaxUses            int             `gorm:"column:max_uses" json:"max_uses"`
	UsedCount          int             `gorm:"column:used_count" json:"used_count"`
	PerUserLimit       int             `gorm:"column:per_user_limit" json:"per_user_limit"`
	Status             int8            `gorm:"column:status" json:"status"`
	StartsAt           *time.Time      `gorm:"column:starts_at" json:"starts_at"`
	ExpiresAt          *time.Time      `gorm:"column:expires_at" json:"expires_at"`
	ValidDays          int             `gorm:"column:valid_days" json:"valid_days"`
	ConditionMatch     int8            `gorm:"column:condition_match" json:"condition_match"`
	CondMinBalance     decimal.Decimal `gorm:"column:cond_min_balance" json:"cond_min_balance"`
	CondMonthSpend     decimal.Decimal `gorm:"column:cond_month_spend" json:"cond_month_spend"`
	CondTotalSpend     decimal.Decimal `gorm:"column:cond_total_spend" json:"cond_total_spend"`
	CondMonthRecharge  decimal.Decimal `gorm:"column:cond_month_recharge" json:"cond_month_recharge"`
	CondTotalRecharge  decimal.Decimal `gorm:"column:cond_total_recharge" json:"cond_total_recharge"`
	Remark             string          `gorm:"column:remark" json:"remark"`
	CreatedBy          uint64          `gorm:"column:created_by" json:"created_by"`
	CreatedAt          time.Time       `gorm:"column:created_at;autoCreateTime" json:"created_at"`
	UpdatedAt          time.Time       `gorm:"column:updated_at;autoUpdateTime" json:"updated_at"`
}

func (RedemptionCode) TableName() string { return "redemption_codes" }

type RedemptionLog struct {
	ID              uint64          `gorm:"primaryKey" json:"id"`
	RedemptionID    uint64          `gorm:"column:redemption_id" json:"redemption_id"`
	Code            string          `gorm:"column:code" json:"code"`
	Name            string          `gorm:"column:name" json:"name"`
	CodeType        string          `gorm:"column:code_type" json:"code_type"`
	UserID          uint64          `gorm:"column:user_id" json:"user_id"`
	OrgID           uint64          `gorm:"column:org_id" json:"org_id"`
	Amount          decimal.Decimal `gorm:"column:amount" json:"amount"`
	LedgerJournalID uint64          `gorm:"column:ledger_journal_id" json:"ledger_journal_id"`
	Refunded        int8            `gorm:"column:refunded" json:"refunded"`
	RefundedAt      *time.Time      `gorm:"column:refunded_at" json:"refunded_at"`
	CreatedAt       time.Time       `gorm:"column:created_at;autoCreateTime" json:"created_at"`
}

func (RedemptionLog) TableName() string { return "redemption_logs" }

const redemptionAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func generateRedemptionCode(prefix string) string {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	chars := make([]byte, 12)
	for i := range 12 {
		chars[i] = redemptionAlphabet[int(raw[i])%len(redemptionAlphabet)]
	}
	p := strings.ToUpper(strings.TrimSpace(prefix))
	if p == "" {
		p = "LAIAI"
	}
	return fmt.Sprintf("%s-%s-%s-%s", p, string(chars[0:4]), string(chars[4:8]), string(chars[8:12]))
}

func (s *Server) redemptionEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(s.getSetting(redemptionSettingKey)), "true")
}

func (s *Server) v1AdminGetRedemptionSettings(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"enabled": s.redemptionEnabled()})
}

func (s *Server) v1AdminSetRedemptionSettings(c *gin.Context) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid request body")
		return
	}
	val := "false"
	if req.Enabled {
		val = "true"
	}
	if err := s.db.WithContext(c.Request.Context()).
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "name"}}, UpdateAll: true}).
		Create(&Setting{Name: redemptionSettingKey, Value: val}).Error; err != nil {
		fail(c, http.StatusInternalServerError, "save setting failed")
		return
	}
	_ = s.refreshSettingsCache(c.Request.Context())
	s.writeAudit(c, "redemption_settings", redemptionSettingKey, "enabled="+val)
	c.JSON(http.StatusOK, gin.H{"enabled": req.Enabled})
}

func (s *Server) v1AdminListRedemptionGroups(c *gin.Context) {
	page, _ := strconv.Atoi(cmp.Or(c.Query("page"), "1"))
	page = max(1, page)
	pageSize, _ := strconv.Atoi(cmp.Or(c.Query("page_size"), "20"))
	pageSize = min(100, max(1, pageSize))
	nameKw := strings.ToLower(strings.TrimSpace(c.Query("name")))
	codeType := strings.TrimSpace(c.Query("code_type"))

	ctx := c.Request.Context()
	q := s.readOnly().WithContext(ctx).Model(&RedemptionCode{})
	if nameKw != "" {
		pat := "%" + escapeSQLLike(nameKw) + "%"
		q = q.Where(`LOWER(name) LIKE ? ESCAPE '\' OR LOWER(remark) LIKE ? ESCAPE '\' OR LOWER(activity_id) LIKE ? ESCAPE '\'`, pat, pat, pat)
	}
	if codeType != "" && codeType != "all" {
		q = q.Where("code_type = ?", codeType)
	}
	var all []RedemptionCode
	if err := q.Order("id DESC").Find(&all).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query redemption groups failed")
		return
	}

	type groupAgg struct {
		ActivityID        string
		Name              string
		CodeType          string
		Quota             decimal.Decimal
		WorthQuota        decimal.Decimal
		VoucherDiscount   decimal.Decimal
		AllowedModels     []string
		TotalCount        int
		UsedCount         int
		ActiveCount       int
		PausedCount       int
		VoidCount         int
		MaxUses           int
		PerUserLimit      int
		StartsAt          *time.Time
		ExpiresAt         *time.Time
		ValidDays         int
		ConditionMatch    int8
		CondMinBalance    decimal.Decimal
		CondMonthSpend    decimal.Decimal
		CondTotalSpend    decimal.Decimal
		CondMonthRecharge decimal.Decimal
		CondTotalRecharge decimal.Decimal
		Remark            string
		CreatedAt         time.Time
	}
	order := make([]string, 0)
	groups := make(map[string]*groupAgg)
	for _, r := range all {
		g, ok := groups[r.Name]
		if !ok {
			var models []string
			if strings.TrimSpace(r.AllowedModelsJSON) != "" {
				_ = json.Unmarshal([]byte(r.AllowedModelsJSON), &models)
			}
			if models == nil {
				models = []string{}
			}
			g = &groupAgg{
				ActivityID:        cmp.Or(strings.TrimSpace(r.ActivityID), r.Name),
				Name:              r.Name,
				CodeType:          cmp.Or(r.CodeType, "balance"),
				Quota:             r.Quota,
				WorthQuota:        r.WorthQuota,
				VoucherDiscount:   r.VoucherDiscount,
				AllowedModels:     models,
				MaxUses:           r.MaxUses,
				PerUserLimit:      r.PerUserLimit,
				StartsAt:          r.StartsAt,
				ExpiresAt:         r.ExpiresAt,
				ValidDays:         r.ValidDays,
				ConditionMatch:    r.ConditionMatch,
				CondMinBalance:    r.CondMinBalance,
				CondMonthSpend:    r.CondMonthSpend,
				CondTotalSpend:    r.CondTotalSpend,
				CondMonthRecharge: r.CondMonthRecharge,
				CondTotalRecharge: r.CondTotalRecharge,
				Remark:            r.Remark,
				CreatedAt:         r.CreatedAt,
			}
			groups[r.Name] = g
			order = append(order, r.Name)
		}
		g.TotalCount++
		g.UsedCount += r.UsedCount
		switch r.Status {
		case 1:
			g.ActiveCount++
		case 0:
			g.PausedCount++
		default:
			g.VoidCount++
		}
	}

	total := len(order)
	start := min((page-1)*pageSize, total)
	end := min(start+pageSize, total)
	out := make([]gin.H, 0, end-start)
	for _, name := range order[start:end] {
		g := groups[name]
		quotaF, _ := g.Quota.Float64()
		worthF, _ := g.WorthQuota.Float64()
		discF, _ := g.VoucherDiscount.Float64()
		mbF, _ := g.CondMinBalance.Float64()
		msF, _ := g.CondMonthSpend.Float64()
		tsF, _ := g.CondTotalSpend.Float64()
		mrF, _ := g.CondMonthRecharge.Float64()
		trF, _ := g.CondTotalRecharge.Float64()
		out = append(out, gin.H{
			"activity_id":         g.ActivityID,
			"name":                g.Name,
			"code_type":           g.CodeType,
			"quota":               quotaF,
			"worth_quota":         worthF,
			"voucher_discount":    discF,
			"allowed_models":      g.AllowedModels,
			"total_count":         g.TotalCount,
			"used_count":          g.UsedCount,
			"active_count":        g.ActiveCount,
			"paused_count":        g.PausedCount,
			"void_count":          g.VoidCount,
			"max_uses":            g.MaxUses,
			"per_user_limit":      g.PerUserLimit,
			"starts_at":           g.StartsAt,
			"expires_at":          g.ExpiresAt,
			"valid_days":          g.ValidDays,
			"condition_match":     g.ConditionMatch,
			"cond_min_balance":    mbF,
			"cond_month_spend":    msF,
			"cond_total_spend":    tsF,
			"cond_month_recharge": mrF,
			"cond_total_recharge": trF,
			"remark":              g.Remark,
			"created_at":          g.CreatedAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"data": out, "total": total, "page": page, "page_size": pageSize, "enabled": s.redemptionEnabled()})
}

func (s *Server) v1AdminGenerateRedemptions(c *gin.Context) {
	var req struct {
		Name              string             `json:"name"`
		Prefix            string             `json:"prefix"`
		CodeType          string             `json:"code_type"`
		Count             int                `json:"count"`
		Quota             float64            `json:"quota"`
		WorthQuota        float64            `json:"worth_quota"`
		VoucherDiscount   float64            `json:"voucher_discount"`
		AllowedModels     []string           `json:"allowed_models"`
		ModelDiscounts    map[string]float64 `json:"model_discounts"`
		MaxUses           int                `json:"max_uses"`
		PerUserLimit      int                `json:"per_user_limit"`
		StartsAt          *string            `json:"starts_at"`
		ExpiresAt         *string            `json:"expires_at"`
		ValidDays         int                `json:"valid_days"`
		ConditionMatch    int8               `json:"condition_match"`
		CondMinBalance    float64            `json:"cond_min_balance"`
		CondMonthSpend    float64            `json:"cond_month_spend"`
		CondTotalSpend    float64            `json:"cond_total_spend"`
		CondMonthRecharge float64            `json:"cond_month_recharge"`
		CondTotalRecharge float64            `json:"cond_total_recharge"`
		Remark            string             `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid redemption generation payload")
		return
	}
	codeType := cmp.Or(strings.ToLower(strings.TrimSpace(req.CodeType)), "balance")
	if codeType != "balance" && codeType != "model_voucher" {
		fail(c, http.StatusBadRequest, "invalid code_type (balance|model_voucher)")
		return
	}
	count := req.Count
	if count <= 0 {
		count = 1
	}
	if count > 500 {
		fail(c, http.StatusBadRequest, "count cannot exceed 500")
		return
	}
	quota := decimal.NewFromFloat(req.Quota).Round(6)
	if !quota.IsPositive() {
		fail(c, http.StatusBadRequest, "quota must be greater than 0")
		return
	}
	now := s.now().UTC()
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "ACT-" + now.Format("20060102-150405")
	}
	startsAt, _ := parseOptionalTime(req.StartsAt)
	expiresAt, _ := parseOptionalTime(req.ExpiresAt)
	if expiresAt != nil && !expiresAt.After(now) {
		fail(c, http.StatusBadRequest, "expires_at must be in the future")
		return
	}
	if startsAt != nil && expiresAt != nil && !startsAt.Before(*expiresAt) {
		fail(c, http.StatusBadRequest, "starts_at must be before expires_at")
		return
	}
	voucherDisc := decimal.NewFromInt(1)
	if req.VoucherDiscount > 0 && req.VoucherDiscount <= 2 {
		voucherDisc = decimal.NewFromFloat(req.VoucherDiscount).Round(4)
	}
	models := req.AllowedModels
	if models == nil {
		models = []string{}
	}
	modelsJSON, _ := json.Marshal(models)
	modelDiscJSON := "{}"
	if len(req.ModelDiscounts) > 0 {
		if b, err := json.Marshal(req.ModelDiscounts); err == nil {
			modelDiscJSON = string(b)
		}
	}
	var actorID uint64
	if aid, ok := c.Get("actor_id"); ok {
		actorID, _ = aid.(uint64)
	}
	maxUses := max(0, req.MaxUses)
	perUserLimit := max(0, req.PerUserLimit)

	var activityID string
	_ = s.db.WithContext(c.Request.Context()).Model(&RedemptionCode{}).
		Select("activity_id").
		Where("name = ? AND activity_id <> ''", name).
		Limit(1).Scan(&activityID).Error
	if strings.TrimSpace(activityID) == "" {
		var aerr error
		activityID, aerr = idgen.AllocateRedemptionActivityID(s.db.WithContext(c.Request.Context()))
		if aerr != nil {
			fail(c, http.StatusInternalServerError, "allocate redemption activity id failed")
			return
		}
	}

	codes := make([]string, 0, count)
	seen := make(map[string]bool, count)
	rows := make([]RedemptionCode, 0, count)
	for len(rows) < count {
		code := generateRedemptionCode(req.Prefix)
		if seen[code] {
			continue
		}
		seen[code] = true
		codes = append(codes, code)
		rows = append(rows, RedemptionCode{
			ActivityID:         activityID,
			Name:               name,
			Code:               code,
			CodeType:           codeType,
			Quota:              quota,
			WorthQuota:         decimal.NewFromFloat(max(0.0, req.WorthQuota)).Round(6),
			VoucherDiscount:    voucherDisc,
			AllowedModelsJSON:  string(modelsJSON),
			ModelDiscountsJSON: modelDiscJSON,
			MaxUses:            maxUses,
			UsedCount:          0,
			PerUserLimit:       perUserLimit,
			Status:             1,
			StartsAt:           startsAt,
			ExpiresAt:          expiresAt,
			ValidDays:          max(0, req.ValidDays),
			ConditionMatch:     req.ConditionMatch,
			CondMinBalance:     decimal.NewFromFloat(max(0.0, req.CondMinBalance)).Round(6),
			CondMonthSpend:     decimal.NewFromFloat(max(0.0, req.CondMonthSpend)).Round(6),
			CondTotalSpend:     decimal.NewFromFloat(max(0.0, req.CondTotalSpend)).Round(6),
			CondMonthRecharge:  decimal.NewFromFloat(max(0.0, req.CondMonthRecharge)).Round(6),
			CondTotalRecharge:  decimal.NewFromFloat(max(0.0, req.CondTotalRecharge)).Round(6),
			Remark:             strings.TrimSpace(req.Remark),
			CreatedBy:          actorID,
			CreatedAt:          now,
			UpdatedAt:          now,
		})
	}
	if err := s.db.WithContext(c.Request.Context()).CreateInBatches(&rows, 100).Error; err != nil {
		fail(c, http.StatusInternalServerError, "generate redemption codes failed")
		return
	}
	s.writeAudit(c, "redemption_generate", name, fmt.Sprintf("type=%s count=%d quota=%s", codeType, count, quota.String()))
	c.JSON(http.StatusCreated, gin.H{
		"activity_id": activityID,
		"name":        name,
		"code_type":   codeType,
		"count":       len(codes),
		"codes":       codes,
	})
}

func (s *Server) v1AdminListRedemptions(c *gin.Context) {
	name := strings.TrimSpace(c.Query("name"))
	codeKw := strings.ToLower(strings.TrimSpace(c.Query("code")))
	page, _ := strconv.Atoi(cmp.Or(c.Query("page"), "1"))
	page = max(1, page)
	pageSize, _ := strconv.Atoi(cmp.Or(c.Query("page_size"), "20"))
	pageSize = min(100, max(1, pageSize))

	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)
	q := rdb.Model(&RedemptionCode{})
	if name != "" {
		q = q.Where("name = ?", name)
	}
	if codeKw != "" {
		q = q.Where(`LOWER(code) LIKE ? ESCAPE '\'`, "%"+escapeSQLLike(codeKw)+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		fail(c, http.StatusInternalServerError, "count redemptions failed")
		return
	}
	var rows []RedemptionCode
	if err := q.Order("id DESC").Limit(pageSize).Offset((page - 1) * pageSize).Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query redemptions failed")
		return
	}
	ids := make([]uint64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	logsByRedemption := map[uint64][]RedemptionLog{}
	userIDSet := map[uint64]bool{}
	if len(ids) > 0 {
		var logs []RedemptionLog
		_ = rdb.Where("redemption_id IN ?", ids).Order("id DESC").Find(&logs).Error
		for _, l := range logs {
			logsByRedemption[l.RedemptionID] = append(logsByRedemption[l.RedemptionID], l)
			userIDSet[l.UserID] = true
		}
	}
	userMap := map[uint64]identity.User{}
	if len(userIDSet) > 0 {
		uIDs := make([]uint64, 0, len(userIDSet))
		for id := range userIDSet {
			uIDs = append(uIDs, id)
		}
		var users []identity.User
		_ = rdb.Select("id, uid, email, display_name").Where("id IN ?", uIDs).Find(&users).Error
		for _, u := range users {
			userMap[u.ID] = u
		}
	}

	out := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		logs := logsByRedemption[r.ID]
		redeemerMap := map[uint64]gin.H{}
		redeemerOrder := make([]uint64, 0)
		for _, l := range logs {
			rm, ok := redeemerMap[l.UserID]
			if !ok {
				u := userMap[l.UserID]
				rm = gin.H{
					"user_id":      l.UserID,
					"user_uid":     cmp.Or(strings.TrimSpace(u.UID), strconv.FormatUint(l.UserID, 10)),
					"email":        u.Email,
					"display_name": u.DisplayName,
					"uses":         make([]gin.H, 0),
				}
				redeemerMap[l.UserID] = rm
				redeemerOrder = append(redeemerOrder, l.UserID)
			}
			amtF, _ := l.Amount.Float64()
			uses := rm["uses"].([]gin.H)
			rm["uses"] = append(uses, gin.H{
				"id":          l.ID,
				"amount":      amtF,
				"refunded":    l.Refunded,
				"refunded_at": l.RefundedAt,
				"created_at":  l.CreatedAt,
			})
		}
		redeemers := make([]gin.H, 0, len(redeemerOrder))
		for _, uid := range redeemerOrder {
			redeemers = append(redeemers, redeemerMap[uid])
		}
		var models []string
		if strings.TrimSpace(r.AllowedModelsJSON) != "" {
			_ = json.Unmarshal([]byte(r.AllowedModelsJSON), &models)
		}
		if models == nil {
			models = []string{}
		}
		quotaF, _ := r.Quota.Float64()
		worthF, _ := r.WorthQuota.Float64()
		discF, _ := r.VoucherDiscount.Float64()
		out = append(out, gin.H{
			"id":               r.ID,
			"activity_id":      cmp.Or(strings.TrimSpace(r.ActivityID), r.Name),
			"name":             r.Name,
			"code":             r.Code,
			"code_type":        r.CodeType,
			"quota":            quotaF,
			"worth_quota":      worthF,
			"voucher_discount": discF,
			"allowed_models":   models,
			"max_uses":         r.MaxUses,
			"used_count":       r.UsedCount,
			"is_used":          map[bool]int{true: 1, false: 0}[r.UsedCount > 0],
			"per_user_limit":   r.PerUserLimit,
			"status":           r.Status,
			"starts_at":        r.StartsAt,
			"expires_at":       r.ExpiresAt,
			"valid_days":       r.ValidDays,
			"remark":           r.Remark,
			"created_at":       r.CreatedAt,
			"redeemers":        redeemers,
		})
	}
	c.JSON(http.StatusOK, gin.H{"data": out, "total": total, "page": page, "page_size": pageSize})
}

func (s *Server) v1AdminUpdateRedemptionGroupRemark(c *gin.Context) {
	var req struct {
		Name   string `json:"name" binding:"required"`
		Remark string `json:"remark"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "name is required")
		return
	}
	name := strings.TrimSpace(req.Name)
	remark := strings.TrimSpace(req.Remark)
	if len([]rune(remark)) > 500 {
		fail(c, http.StatusBadRequest, "remark too long (max 500 chars)")
		return
	}
	res := s.db.WithContext(c.Request.Context()).Model(&RedemptionCode{}).
		Where("name = ?", name).
		Updates(map[string]any{"remark": remark, "updated_at": s.now().UTC()})
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "update group remark failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "name": name, "remark": remark, "updated": res.RowsAffected})
}

func (s *Server) v1AdminDeleteRedemptionGroup(c *gin.Context) {
	name := strings.TrimSpace(c.Query("name"))
	if name == "" {
		fail(c, http.StatusBadRequest, "name is required")
		return
	}
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var ids []uint64
		_ = tx.Model(&RedemptionCode{}).Where("name = ?", name).Pluck("id", &ids).Error
		if len(ids) > 0 {
			if err := tx.Where("redemption_id IN ?", ids).Delete(&RedemptionLog{}).Error; err != nil {
				return err
			}
		}
		return tx.Where("name = ?", name).Delete(&RedemptionCode{}).Error
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, "delete group failed")
		return
	}
	s.writeAudit(c, "redemption_group_delete", name, "deleted group")
	c.JSON(http.StatusOK, gin.H{"ok": true, "name": name})
}

func (s *Server) v1AdminUpdateRedemptionStatus(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid redemption id")
		return
	}
	var req struct {
		Status int8 `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid payload")
		return
	}
	if !slices.Contains([]int8{-1, 0, 1}, req.Status) {
		fail(c, http.StatusBadRequest, "status must be -1, 0, or 1")
		return
	}
	res := s.db.WithContext(c.Request.Context()).Model(&RedemptionCode{}).
		Where("id = ?", id).
		Updates(map[string]any{"status": req.Status, "updated_at": s.now().UTC()})
	if res.Error != nil {
		fail(c, http.StatusInternalServerError, "update status failed")
		return
	}
	if res.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "redemption code not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "id": id, "status": req.Status})
}

func (s *Server) v1AdminDeleteRedemption(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid redemption id")
		return
	}
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		_ = tx.Where("redemption_id = ?", id).Delete(&RedemptionLog{}).Error
		res := tx.Where("id = ?", id).Delete(&RedemptionCode{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "redemption code not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "delete redemption code failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "id": id})
}

func (s *Server) v1AdminRefundRedemptionBalance(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid redemption id")
		return
	}
	var req struct {
		LogID  uint64 `json:"log_id"`
		UserID uint64 `json:"user_id"`
	}
	_ = c.ShouldBindJSON(&req)
	wholeCode := req.LogID == 0 && req.UserID == 0
	now := s.now().UTC()
	var refundedCount int
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var rc RedemptionCode
		if err := tx.First(&rc, id).Error; err != nil {
			return err
		}
		lq := tx.Model(&RedemptionLog{}).Where("redemption_id = ? AND refunded = 0", id)
		if req.LogID > 0 {
			lq = lq.Where("id = ?", req.LogID)
		} else if req.UserID > 0 {
			lq = lq.Where("user_id = ?", req.UserID)
		}
		var logs []RedemptionLog
		if err := lq.Find(&logs).Error; err != nil {
			return err
		}
		for _, l := range logs {
			if l.Amount.IsPositive() {
				acc, aerr := ledger.EnsureAccount(tx, l.OrgID, ledger.AccountUserCredit)
				if aerr != nil {
					return aerr
				}
				if _, _, perr := ledger.Post(tx, ledger.PostInput{
					IdempotencyKey: fmt.Sprintf("redemption_refund:%d:%d", id, l.ID),
					AccountID:      acc.ID,
					Kind:           ledger.KindDebit,
					Delta:          l.Amount.Neg(),
					RefType:        "redemption_refund",
					RefID:          strconv.FormatUint(l.ID, 10),
					Reason:         "refund redemption code " + rc.Code,
				}); perr != nil {
					return perr
				}
			}
			if err := tx.Model(&RedemptionLog{}).Where("id = ?", l.ID).
				Updates(map[string]any{"refunded": 1, "refunded_at": now}).Error; err != nil {
				return err
			}
			refundedCount++
		}
		if wholeCode {
			if err := tx.Model(&RedemptionCode{}).Where("id = ?", id).
				Updates(map[string]any{"status": -2, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "redemption code not found")
		return
	}
	if err != nil {
		fail(c, http.StatusConflict, "refund redemption failed: "+err.Error())
		return
	}
	s.writeAudit(c, "redemption_refund", strconv.FormatUint(id, 10), fmt.Sprintf("refunded_count=%d whole=%v", refundedCount, wholeCode))
	c.JSON(http.StatusOK, gin.H{"ok": true, "refunded_count": refundedCount})
}

func (s *Server) v1AdminRevokeRedemptionVoucher(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid redemption id")
		return
	}
	var req struct {
		LogID  uint64 `json:"log_id"`
		UserID uint64 `json:"user_id"`
	}
	_ = c.ShouldBindJSON(&req)
	wholeCode := req.LogID == 0 && req.UserID == 0
	now := s.now().UTC()
	var revokedCount int64
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		lq := tx.Model(&RedemptionLog{}).Where("redemption_id = ? AND refunded = 0", id)
		if req.LogID > 0 {
			lq = lq.Where("id = ?", req.LogID)
		} else if req.UserID > 0 {
			lq = lq.Where("user_id = ?", req.UserID)
		}
		res := lq.Updates(map[string]any{"refunded": 1, "refunded_at": now})
		if res.Error != nil {
			return res.Error
		}
		revokedCount = res.RowsAffected
		if wholeCode {
			return tx.Model(&RedemptionCode{}).Where("id = ?", id).
				Updates(map[string]any{"status": -2, "updated_at": now}).Error
		}
		return nil
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, "revoke voucher failed")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "revoked_count": revokedCount})
}

func (s *Server) checkRedemptionConditions(ctx context.Context, tx *gorm.DB, rc RedemptionCode, orgID uint64, now time.Time) (bool, string) {
	checks := make([]struct {
		label string
		pass  bool
	}, 0, 5)
	if rc.CondMinBalance.IsPositive() {
		posted, held, _ := ledger.OrgBalances(tx, orgID, ledger.AccountUserCredit)
		checks = append(checks, struct {
			label string
			pass  bool
		}{"账户余额未达到要求", posted.Sub(held).GreaterThanOrEqual(rc.CondMinBalance)})
	}
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if rc.CondMonthSpend.IsPositive() {
		var sp decimal.Decimal
		_ = tx.WithContext(ctx).Model(&invocation.Invocation{}).
			Where("org_id = ? AND created_at >= ?", orgID, monthStart).
			Select("COALESCE(SUM(cost_usd), 0)").Scan(&sp).Error
		checks = append(checks, struct {
			label string
			pass  bool
		}{"本月消费未达到要求", sp.GreaterThanOrEqual(rc.CondMonthSpend)})
	}
	if rc.CondTotalSpend.IsPositive() {
		var sp decimal.Decimal
		_ = tx.WithContext(ctx).Model(&invocation.Invocation{}).
			Where("org_id = ?", orgID).
			Select("COALESCE(SUM(cost_usd), 0)").Scan(&sp).Error
		checks = append(checks, struct {
			label string
			pass  bool
		}{"累计消费未达到要求", sp.GreaterThanOrEqual(rc.CondTotalSpend)})
	}
	if rc.CondMonthRecharge.IsPositive() {
		var rcAmt decimal.Decimal
		_ = tx.WithContext(ctx).Model(&TopupOrder{}).
			Where("org_id = ? AND status = ? AND created_at >= ?", orgID, topupPaid, monthStart).
			Select("COALESCE(SUM(amount_usd), 0)").Scan(&rcAmt).Error
		checks = append(checks, struct {
			label string
			pass  bool
		}{"本月充值未达到要求", rcAmt.GreaterThanOrEqual(rc.CondMonthRecharge)})
	}
	if rc.CondTotalRecharge.IsPositive() {
		var rcAmt decimal.Decimal
		_ = tx.WithContext(ctx).Model(&TopupOrder{}).
			Where("org_id = ? AND status = ?", orgID, topupPaid).
			Select("COALESCE(SUM(amount_usd), 0)").Scan(&rcAmt).Error
		checks = append(checks, struct {
			label string
			pass  bool
		}{"累计充值未达到要求", rcAmt.GreaterThanOrEqual(rc.CondTotalRecharge)})
	}
	if len(checks) == 0 {
		return true, ""
	}
	if rc.ConditionMatch == 1 {
		for _, ch := range checks {
			if ch.pass {
				return true, ""
			}
		}
		return false, "未满足任一兑换门槛条件"
	}
	for _, ch := range checks {
		if !ch.pass {
			return false, ch.label
		}
	}
	return true, ""
}

func (s *Server) redeemCodeForUser(ctx context.Context, userID, orgID uint64, rawCode string, skipFeatureCheck bool) (decimal.Decimal, string, decimal.Decimal, string, string, int, string) {
	if !skipFeatureCheck && !s.redemptionEnabled() {
		return decimal.Zero, "", decimal.Zero, "", "", http.StatusForbidden, "redemption feature is disabled"
	}
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	if code == "" {
		return decimal.Zero, "", decimal.Zero, "", "", http.StatusBadRequest, "code is required"
	}
	now := s.now().UTC()
	var amount decimal.Decimal
	var codeType, name string
	var balanceAfter decimal.Decimal
	var bizErr string

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rc RedemptionCode
		if err := tx.Where("UPPER(code) = ?", code).First(&rc).Error; err != nil {
			bizErr = "兑换码不存在"
			return err
		}
		if rc.Status != 1 {
			bizErr = "该兑换码已暂停或失效"
			return errors.New(bizErr)
		}
		if rc.StartsAt != nil && now.Before(*rc.StartsAt) {
			bizErr = "该兑换码尚未到生效时间"
			return errors.New(bizErr)
		}
		if rc.ExpiresAt != nil && !now.Before(*rc.ExpiresAt) {
			bizErr = "该兑换码已过期"
			return errors.New(bizErr)
		}
		if rc.MaxUses > 0 && rc.UsedCount >= rc.MaxUses {
			bizErr = "该兑换码已被领完"
			return errors.New(bizErr)
		}
		var userUsed int64
		_ = tx.Model(&RedemptionLog{}).
			Where("redemption_id = ? AND user_id = ? AND refunded = 0", rc.ID, userID).
			Count(&userUsed).Error
		if rc.PerUserLimit > 0 && int(userUsed) >= rc.PerUserLimit {
			bizErr = "已达到该兑换码的领取上限"
			return errors.New(bizErr)
		}
		if !skipFeatureCheck {
			if ok, reason := s.checkRedemptionConditions(ctx, tx, rc, orgID, now); !ok {
				bizErr = reason
				return errors.New(bizErr)
			}
		}
		upd := tx.Model(&RedemptionCode{}).
			Where("id = ? AND used_count = ?", rc.ID, rc.UsedCount).
			Updates(map[string]any{"used_count": rc.UsedCount + 1, "updated_at": now})
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected == 0 {
			bizErr = "领取冲突，请重试"
			return errors.New(bizErr)
		}
		amount = rc.Quota
		codeType = rc.CodeType
		name = rc.Name
		var journalID uint64
		if amount.IsPositive() {
			acc, aerr := ledger.EnsureAccount(tx, orgID, ledger.AccountUserCredit)
			if aerr != nil {
				return aerr
			}
			entry, _, perr := ledger.Post(tx, ledger.PostInput{
				IdempotencyKey: fmt.Sprintf("redemption:%d:%d:%d", rc.ID, userID, rc.UsedCount+1),
				AccountID:      acc.ID,
				Kind:           ledger.KindGrant,
				Delta:          amount,
				RefType:        "redemption",
				RefID:          rc.Code,
				Reason:         "redeemed " + rc.Name,
			})
			if perr != nil {
				return perr
			}
			if entry != nil {
				journalID = entry.ID
				balanceAfter = entry.BalanceAfter
			}
		}
		return tx.Create(&RedemptionLog{
			RedemptionID:    rc.ID,
			Code:            rc.Code,
			Name:            rc.Name,
			CodeType:        rc.CodeType,
			UserID:          userID,
			OrgID:           orgID,
			Amount:          amount,
			LedgerJournalID: journalID,
			Refunded:        0,
			CreatedAt:       now,
		}).Error
	})
	if err != nil {
		if bizErr != "" {
			return decimal.Zero, "", decimal.Zero, "", "", http.StatusBadRequest, bizErr
		}
		return decimal.Zero, "", decimal.Zero, "", "", http.StatusInternalServerError, "redeem code failed"
	}
	return amount, codeType, balanceAfter, name, code, http.StatusOK, ""
}

func (s *Server) v1UserRedeemCode(c *gin.Context) {
	claims := mustClaims(c)
	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "code is required")
		return
	}
	amount, codeType, balanceAfter, _, _, status, errMsg := s.redeemCodeForUser(c.Request.Context(), claims.UserID, claims.OrgID, req.Code, false)
	if errMsg != "" {
		fail(c, status, errMsg)
		return
	}
	amtF, _ := amount.Float64()
	balF, _ := balanceAfter.Float64()
	c.JSON(http.StatusOK, gin.H{
		"ok":            true,
		"amount":        amtF,
		"code_type":     codeType,
		"balance_after": balF,
	})
}

func (s *Server) v1AdminListUserCoupons(c *gin.Context) {
	uid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || uid == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)
	logs := make([]RedemptionLog, 0)
	if err := rdb.Where("user_id = ?", uid).Order("id DESC").Limit(200).Find(&logs).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query user coupons failed")
		return
	}
	codeIDs := make([]uint64, 0, len(logs))
	seen := make(map[uint64]struct{}, len(logs))
	for _, l := range logs {
		if _, ok := seen[l.RedemptionID]; !ok && l.RedemptionID > 0 {
			seen[l.RedemptionID] = struct{}{}
			codeIDs = append(codeIDs, l.RedemptionID)
		}
	}
	codeMap := make(map[uint64]RedemptionCode, len(codeIDs))
	if len(codeIDs) > 0 {
		var codes []RedemptionCode
		_ = rdb.Where("id IN ?", codeIDs).Find(&codes).Error
		for _, rc := range codes {
			codeMap[rc.ID] = rc
		}
	}

	now := s.now().UTC()
	coupons := make([]gin.H, 0, len(logs))
	for _, l := range logs {
		rc, hasRC := codeMap[l.RedemptionID]
		codeType := cmp.Or(l.CodeType, rc.CodeType, "balance")
		source := "balance"
		if codeType == "model_voucher" {
			source = "redeem"
		}
		faceF, _ := l.Amount.Float64()
		worthF := 0.0
		discF := 1.0
		models := make([]string, 0)
		var expiresAt any
		if hasRC {
			worthF, _ = rc.WorthQuota.Float64()
			if rc.VoucherDiscount.IsPositive() {
				discF, _ = rc.VoucherDiscount.Float64()
			}
			if strings.TrimSpace(rc.AllowedModelsJSON) != "" {
				_ = json.Unmarshal([]byte(rc.AllowedModelsJSON), &models)
			}
			if models == nil {
				models = []string{}
			}
		}

		status := "credited"
		voidable := false
		remaining := faceF
		if codeType == "balance" {
			if l.Refunded != 0 {
				status = "returned"
				remaining = 0
			}
		} else {
			var expTime *time.Time
			if hasRC && rc.ValidDays > 0 {
				t := l.CreatedAt.UTC().AddDate(0, 0, rc.ValidDays)
				expTime = &t
			} else if hasRC && rc.ExpiresAt != nil {
				t := rc.ExpiresAt.UTC()
				expTime = &t
			}
			if expTime != nil {
				expiresAt = expTime.Format(time.RFC3339)
			}
			if l.Refunded != 0 {
				status = "voided"
				remaining = 0
			} else if expTime != nil && !now.Before(*expTime) {
				status = "expired"
			} else {
				status = "active"
				voidable = true
			}
		}

		coupons = append(coupons, gin.H{
			"id":              l.ID,
			"log_id":          l.ID,
			"redemption_id":   l.RedemptionID,
			"source":          source,
			"code_type":       codeType,
			"name":            cmp.Or(l.Name, rc.Name),
			"code":            cmp.Or(l.Code, rc.Code),
			"face_value":      faceF,
			"worth_value":     worthF,
			"credit_discount": discF,
			"remaining":       remaining,
			"models":          models,
			"expires_at":      expiresAt,
			"created_at":      l.CreatedAt.UTC().Format(time.RFC3339),
			"status":          status,
			"voidable":        voidable,
		})
	}
	c.JSON(http.StatusOK, gin.H{"coupons": coupons})
}

func (s *Server) v1AdminRedeemForUser(c *gin.Context) {
	uid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || uid == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		Code string `json:"code" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "code is required")
		return
	}
	ctx := c.Request.Context()
	row, err := s.queryAdminUserRowByID(ctx, uid)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "query user failed")
		return
	}
	if row.OrgID == 0 {
		fail(c, http.StatusBadRequest, "user has no personal wallet organization")
		return
	}
	amount, codeType, balanceAfter, name, code, status, errMsg := s.redeemCodeForUser(ctx, uid, row.OrgID, req.Code, true)
	if errMsg != "" {
		fail(c, status, errMsg)
		return
	}
	amtF, _ := amount.Float64()
	balF, _ := balanceAfter.Float64()
	c.JSON(http.StatusOK, gin.H{
		"ok":            true,
		"code":          code,
		"code_type":     codeType,
		"name":          name,
		"amount":        amtF,
		"balance_after": balF,
	})
}
