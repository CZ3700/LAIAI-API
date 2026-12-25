package server

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/shopspring/decimal"
)

type analyticsDateCount struct {
	Date  string `json:"date"`
	Count int64  `json:"count"`
}

type analyticsRankItem struct {
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
}

func analyticsMonthBounds(raw string, now time.Time) (time.Time, time.Time) {
	if t, err := time.Parse("2006-01", strings.TrimSpace(raw)); err == nil {
		start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
		return start, start.AddDate(0, 1, 0)
	}
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return start, start.AddDate(0, 1, 0)
}

func analyticsDayStart(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

func (s *Server) analyticsUserLabels(ctx context.Context, userIDs []uint64) map[uint64]string {
	out := make(map[uint64]string, len(userIDs))
	if len(userIDs) == 0 {
		return out
	}
	var users []identity.User
	_ = s.readOnly().WithContext(ctx).Select("id, email, display_name").Where("id IN ?", userIDs).Find(&users).Error
	for _, u := range users {
		out[u.ID] = cmp.Or(strings.TrimSpace(u.DisplayName), strings.TrimSpace(u.Email))
	}
	return out
}

func (s *Server) analyticsOrgOwnerLabels(ctx context.Context, orgIDs []uint64) map[uint64]string {
	out := make(map[uint64]string, len(orgIDs))
	if len(orgIDs) == 0 {
		return out
	}
	var rows []struct {
		OrgID       uint64
		DisplayName string
		Email       string
		OrgName     string
	}
	_ = s.readOnly().WithContext(ctx).Raw(`
		SELECT o.id AS org_id, o.name AS org_name,
		       COALESCE(u.display_name, '') AS display_name,
		       COALESCE(u.email, '') AS email
		FROM organizations o
		LEFT JOIN org_members om ON om.org_id = o.id AND om.role IN ('superadmin', 'owner')
		LEFT JOIN users u ON u.id = om.user_id
		WHERE o.id IN ?`, orgIDs).Scan(&rows).Error
	for _, r := range rows {
		if _, exists := out[r.OrgID]; !exists {
			out[r.OrgID] = cmp.Or(strings.TrimSpace(r.DisplayName), strings.TrimSpace(r.Email), strings.TrimSpace(r.OrgName))
		}
	}
	return out
}

func (s *Server) queryDailyRegistrations(ctx context.Context, regRange string, now time.Time) []analyticsDateCount {
	today := analyticsDayStart(now)
	var start time.Time
	monthly := false
	keys := make([]string, 0, 90)
	switch regRange {
	case "current_month":
		start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		for d := start; !d.After(today); d = d.AddDate(0, 0, 1) {
			keys = append(keys, d.Format("2006-01-02"))
		}
	case "monthly":
		monthly = true
		curMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		start = curMonth.AddDate(0, -11, 0)
		for m := start; !m.After(curMonth); m = m.AddDate(0, 1, 0) {
			keys = append(keys, m.Format("2006-01"))
		}
	case "60d":
		start = today.AddDate(0, 0, -59)
		for d := start; !d.After(today); d = d.AddDate(0, 0, 1) {
			keys = append(keys, d.Format("2006-01-02"))
		}
	case "90d":
		start = today.AddDate(0, 0, -89)
		for d := start; !d.After(today); d = d.AddDate(0, 0, 1) {
			keys = append(keys, d.Format("2006-01-02"))
		}
	default: // 30d
		start = today.AddDate(0, 0, -29)
		for d := start; !d.After(today); d = d.AddDate(0, 0, 1) {
			keys = append(keys, d.Format("2006-01-02"))
		}
	}
	var rows []struct {
		CreatedAt time.Time
	}
	_ = s.readOnly().WithContext(ctx).Table("users").
		Select("created_at").
		Where("created_at >= ?", start).
		Scan(&rows).Error
	counts := make(map[string]int64, len(keys))
	for _, r := range rows {
		var k string
		if monthly {
			k = r.CreatedAt.UTC().Format("2006-01")
		} else {
			k = r.CreatedAt.UTC().Format("2006-01-02")
		}
		counts[k]++
	}
	out := make([]analyticsDateCount, 0, len(keys))
	for _, k := range keys {
		out = append(out, analyticsDateCount{Date: k, Count: counts[k]})
	}
	return out
}

func (s *Server) queryDailyNewArrears(ctx context.Context, now time.Time) []analyticsDateCount {
	today := analyticsDayStart(now)
	start := today.AddDate(0, 0, -29)
	counts := make(map[string]int64, 30)
	var rows []struct {
		OrgID     uint64
		CreatedAt time.Time
	}
	_ = s.readOnly().WithContext(ctx).Raw(`
		SELECT la.org_id, j.created_at
		FROM ledger_journal j
		JOIN ledger_accounts la ON la.id = j.account_id
		WHERE la.type = 'user_credit' AND j.balance_after < 0 AND j.created_at >= ?
		ORDER BY j.created_at ASC`, start).Scan(&rows).Error
	seen := make(map[string]bool)
	for _, r := range rows {
		day := r.CreatedAt.UTC().Format("2006-01-02")
		key := day + ":" + strconv.FormatUint(r.OrgID, 10)
		if !seen[key] {
			seen[key] = true
			counts[day]++
		}
	}
	out := make([]analyticsDateCount, 0, 30)
	for d := start; !d.After(today); d = d.AddDate(0, 0, 1) {
		day := d.Format("2006-01-02")
		out = append(out, analyticsDateCount{Date: day, Count: counts[day]})
	}
	return out
}

func (s *Server) queryConsumptionRank(ctx context.Context, start time.Time, end *time.Time) []analyticsRankItem {
	type uKey struct {
		userID uint64
		orgID  uint64
	}
	totals := map[uKey]decimal.Decimal{}
	rdb := s.readOnly().WithContext(ctx)
	today := analyticsDayStart(s.now().In(s.siteLocation()))
	todayStr := today.Format("2006-01-02")

	// 1) Historical days (< today) from usage_daily_stats
	if start.Before(today) {
		sq := rdb.Model(&invocation.UsageDailyStat{}).
			Select("user_id, org_id, COALESCE(SUM(cost_usd), 0) AS total").
			Where("stat_date >= ? AND stat_date < ?", start.In(s.siteLocation()).Format("2006-01-02"), todayStr)
		if end != nil {
			endStr := end.In(s.siteLocation()).Format("2006-01-02")
			if endStr < todayStr {
				sq = rdb.Model(&invocation.UsageDailyStat{}).
					Select("user_id, org_id, COALESCE(SUM(cost_usd), 0) AS total").
					Where("stat_date >= ? AND stat_date < ?", start.In(s.siteLocation()).Format("2006-01-02"), endStr)
			}
		}
		var histRows []struct {
			UserID uint64
			OrgID  uint64
			Total  decimal.Decimal
		}
		_ = sq.Group("user_id, org_id").Scan(&histRows).Error
		for _, r := range histRows {
			k := uKey{userID: r.UserID, orgID: r.OrgID}
			totals[k] = totals[k].Add(r.Total)
		}
	}

	// 2) Today (>= today) from hot logs table
	if end == nil || end.After(today) {
		lq := invocation.HotTable(rdb).
			Select("COALESCE(user_id, 0) AS user_id, org_id, COALESCE(SUM(cost_usd), 0) AS total").
			Where("created_at >= ?", today.UTC())
		if end != nil {
			lq = lq.Where("created_at < ?", end.UTC())
		}
		var liveRows []struct {
			UserID uint64
			OrgID  uint64
			Total  decimal.Decimal
		}
		_ = lq.Group("COALESCE(user_id, 0), org_id").Scan(&liveRows).Error
		for _, r := range liveRows {
			k := uKey{userID: r.UserID, orgID: r.OrgID}
			totals[k] = totals[k].Add(r.Total)
		}
	}

	type kv struct {
		key   uKey
		total decimal.Decimal
	}
	rows := make([]kv, 0, len(totals))
	for k, tot := range totals {
		if tot.IsPositive() {
			rows = append(rows, kv{key: k, total: tot})
		}
	}
	slices.SortFunc(rows, func(a, b kv) int { return b.total.Compare(a.total) })
	if len(rows) > 10 {
		rows = rows[:10]
	}
	uIDs := make([]uint64, 0, len(rows))
	oIDs := make([]uint64, 0, len(rows))
	for _, r := range rows {
		if r.key.userID > 0 {
			uIDs = append(uIDs, r.key.userID)
		} else if r.key.orgID > 0 {
			oIDs = append(oIDs, r.key.orgID)
		}
	}
	uLabels := s.analyticsUserLabels(ctx, uIDs)
	oLabels := s.analyticsOrgOwnerLabels(ctx, oIDs)
	out := make([]analyticsRankItem, 0, len(rows))
	for _, r := range rows {
		amt, _ := r.total.Float64()
		name := uLabels[r.key.userID]
		if name == "" {
			name = oLabels[r.key.orgID]
		}
		if name == "" {
			name = "User"
		}
		out = append(out, analyticsRankItem{Name: name, Amount: amt})
	}
	return out
}

func (s *Server) queryRechargeRank(ctx context.Context, start *time.Time, end *time.Time) []analyticsRankItem {
	totals := make(map[uint64]decimal.Decimal)
	tq := s.readOnly().WithContext(ctx).Model(&TopupOrder{}).
		Select("org_id, COALESCE(SUM(amount_usd), 0) AS total").
		Where("status = ?", topupPaid)
	if start != nil {
		tq = tq.Where("created_at >= ?", *start)
	}
	if end != nil {
		tq = tq.Where("created_at < ?", *end)
	}
	var topupRows []struct {
		OrgID uint64
		Total decimal.Decimal
	}
	_ = tq.Group("org_id").Scan(&topupRows).Error
	for _, r := range topupRows {
		totals[r.OrgID] = totals[r.OrgID].Add(r.Total)
	}

	jq := s.readOnly().WithContext(ctx).Table("ledger_journal j").
		Select("la.org_id, COALESCE(SUM(j.delta), 0) AS total").
		Joins("JOIN ledger_accounts la ON la.id = j.account_id").
		Where("la.type = 'user_credit' AND j.delta > 0 AND j.ref_type IN ('admin_grant', 'redemption')")
	if start != nil {
		jq = jq.Where("j.created_at >= ?", *start)
	}
	if end != nil {
		jq = jq.Where("j.created_at < ?", *end)
	}
	var grantRows []struct {
		OrgID uint64
		Total decimal.Decimal
	}
	_ = jq.Group("la.org_id").Scan(&grantRows).Error
	for _, r := range grantRows {
		totals[r.OrgID] = totals[r.OrgID].Add(r.Total)
	}

	type kv struct {
		orgID uint64
		total decimal.Decimal
	}
	list := make([]kv, 0, len(totals))
	for oid, tot := range totals {
		if tot.IsPositive() {
			list = append(list, kv{orgID: oid, total: tot})
		}
	}
	slices.SortFunc(list, func(a, b kv) int { return b.total.Compare(a.total) })
	if len(list) > 10 {
		list = list[:10]
	}
	orgIDs := make([]uint64, 0, len(list))
	for _, it := range list {
		orgIDs = append(orgIDs, it.orgID)
	}
	labels := s.analyticsOrgOwnerLabels(ctx, orgIDs)
	out := make([]analyticsRankItem, 0, len(list))
	for _, it := range list {
		amt, _ := it.total.Float64()
		out = append(out, analyticsRankItem{
			Name:   cmp.Or(labels[it.orgID], "Org"),
			Amount: amt,
		})
	}
	return out
}

func (s *Server) queryModelConsumptionRank(ctx context.Context, modelRange string, monthStart, monthEnd, now time.Time) []analyticsRankItem {
	rdb := s.readOnly().WithContext(ctx)
	today := analyticsDayStart(now.In(s.siteLocation()))
	todayStr := today.Format("2006-01-02")
	var start time.Time
	var end *time.Time
	hasStart := true
	switch modelRange {
	case "today":
		start = today
	case "30d":
		start = today.AddDate(0, 0, -29)
	case "all":
		hasStart = false
	default: // month
		start = monthStart
		e := monthEnd
		end = &e
	}
	totals := map[string]decimal.Decimal{}
	if !hasStart || start.Before(today) {
		sq := rdb.Model(&invocation.UsageDailyStat{}).
			Select("model, COALESCE(SUM(cost_usd), 0) AS total").
			Where("model <> ''")
		if hasStart {
			sq = sq.Where("stat_date >= ?", start.In(s.siteLocation()).Format("2006-01-02"))
		}
		limitDate := todayStr
		if end != nil {
			es := end.In(s.siteLocation()).Format("2006-01-02")
			if es < limitDate {
				limitDate = es
			}
		}
		sq = sq.Where("stat_date < ?", limitDate)
		var hRows []struct {
			Model string
			Total decimal.Decimal
		}
		_ = sq.Group("model").Scan(&hRows).Error
		for _, r := range hRows {
			totals[r.Model] = totals[r.Model].Add(r.Total)
		}
	}
	if end == nil || end.After(today) {
		lq := invocation.HotTable(rdb).
			Select("model, COALESCE(SUM(cost_usd), 0) AS total").
			Where("model <> '' AND created_at >= ?", today.UTC())
		if end != nil {
			lq = lq.Where("created_at < ?", end.UTC())
		}
		var lRows []struct {
			Model string
			Total decimal.Decimal
		}
		_ = lq.Group("model").Scan(&lRows).Error
		for _, r := range lRows {
			totals[r.Model] = totals[r.Model].Add(r.Total)
		}
	}
	type kv struct {
		model string
		total decimal.Decimal
	}
	list := make([]kv, 0, len(totals))
	for m, tot := range totals {
		if tot.IsPositive() {
			list = append(list, kv{model: m, total: tot})
		}
	}
	slices.SortFunc(list, func(a, b kv) int { return b.total.Compare(a.total) })
	if len(list) > 10 {
		list = list[:10]
	}
	out := make([]analyticsRankItem, 0, len(list))
	for _, r := range list {
		amt, _ := r.total.Float64()
		out = append(out, analyticsRankItem{Name: r.model, Amount: amt})
	}
	return out
}

func (s *Server) queryModelUserRank(ctx context.Context, modelUserRange string, now time.Time) []analyticsRankItem {
	rdb := s.readOnly().WithContext(ctx)
	today := analyticsDayStart(now.In(s.siteLocation()))
	todayStr := today.Format("2006-01-02")
	var start time.Time
	switch modelUserRange {
	case "today":
		start = today
	case "7d":
		start = today.AddDate(0, 0, -6)
	case "30d":
		start = today.AddDate(0, 0, -29)
	default: // 3d
		start = today.AddDate(0, 0, -2)
	}
	userSets := map[string]map[uint64]struct{}{}
	addPair := func(model string, id uint64) {
		if model == "" || id == 0 {
			return
		}
		if userSets[model] == nil {
			userSets[model] = map[uint64]struct{}{}
		}
		userSets[model][id] = struct{}{}
	}
	if start.Before(today) {
		var hRows []struct {
			Model  string
			UserID uint64
			OrgID  uint64
		}
		_ = rdb.Model(&invocation.UsageDailyStat{}).
			Select("model, user_id, org_id").
			Where("model <> '' AND stat_date >= ? AND stat_date < ?", start.In(s.siteLocation()).Format("2006-01-02"), todayStr).
			Group("model, user_id, org_id").
			Scan(&hRows).Error
		for _, r := range hRows {
			addPair(r.Model, cmp.Or(r.UserID, r.OrgID))
		}
	}
	var lRows []struct {
		Model string
		UID   uint64
	}
	_ = invocation.HotTable(rdb).
		Select("model, COALESCE(user_id, org_id) AS uid").
		Where("model <> '' AND created_at >= ?", today.UTC()).
		Group("model, COALESCE(user_id, org_id)").
		Scan(&lRows).Error
	for _, r := range lRows {
		addPair(r.Model, r.UID)
	}
	type kv struct {
		model string
		users int64
	}
	list := make([]kv, 0, len(userSets))
	for m, set := range userSets {
		if len(set) > 0 {
			list = append(list, kv{model: m, users: int64(len(set))})
		}
	}
	slices.SortFunc(list, func(a, b kv) int { return cmp.Or(cmp.Compare(b.users, a.users), cmp.Compare(a.model, b.model)) })
	if len(list) > 10 {
		list = list[:10]
	}
	out := make([]analyticsRankItem, 0, len(list))
	for _, r := range list {
		out = append(out, analyticsRankItem{Name: r.model, Amount: float64(r.users)})
	}
	return out
}

func (s *Server) queryReferralRank(ctx context.Context, refRange string, monthStart, monthEnd, now time.Time) []analyticsRankItem {
	q := s.readOnly().WithContext(ctx).Table("organizations").
		Select("inviter_org_id, COUNT(*) AS cnt").
		Where("inviter_org_id > 0")
	today := analyticsDayStart(now)
	switch refRange {
	case "today":
		q = q.Where("created_at >= ?", today)
	case "30d":
		q = q.Where("created_at >= ?", today.AddDate(0, 0, -29))
	case "month":
		q = q.Where("created_at >= ? AND created_at < ?", monthStart, monthEnd)
	default: // all
	}
	var rows []struct {
		InviterOrgID uint64
		Cnt          int64
	}
	_ = q.Group("inviter_org_id").Order("cnt DESC").Limit(10).Scan(&rows).Error
	orgIDs := make([]uint64, 0, len(rows))
	for _, r := range rows {
		orgIDs = append(orgIDs, r.InviterOrgID)
	}
	labels := s.analyticsOrgOwnerLabels(ctx, orgIDs)
	out := make([]analyticsRankItem, 0, len(rows))
	for _, r := range rows {
		if r.Cnt <= 0 {
			continue
		}
		out = append(out, analyticsRankItem{
			Name:   cmp.Or(labels[r.InviterOrgID], "Org"),
			Amount: float64(r.Cnt),
		})
	}
	return out
}

func (s *Server) v1AdminUserAnalytics(c *gin.Context) {
	ctx := c.Request.Context()
	now := s.now().UTC()
	monthStart, monthEnd := analyticsMonthBounds(c.Query("month"), now)
	regRange := cmp.Or(strings.TrimSpace(c.Query("reg_range")), "30d")
	modelRange := cmp.Or(strings.TrimSpace(c.Query("model_range")), "month")
	modelUserRange := cmp.Or(strings.TrimSpace(c.Query("model_user_range")), "3d")
	refRange := cmp.Or(strings.TrimSpace(c.Query("referral_range")), "all")
	scope := strings.ToLower(strings.TrimSpace(c.Query("scope")))

	resp := gin.H{
		"daily_registrations":      []analyticsDateCount{},
		"daily_new_arrears":        []analyticsDateCount{},
		"daily_consumption_rank":   []analyticsRankItem{},
		"monthly_consumption_rank": []analyticsRankItem{},
		"monthly_recharge_rank":    []analyticsRankItem{},
		"total_recharge_rank":      []analyticsRankItem{},
		"model_consumption_rank":   []analyticsRankItem{},
		"model_user_rank":          []analyticsRankItem{},
		"referral_user_rank":       []analyticsRankItem{},
	}
	if scope == "" || scope == "all" || scope == "reg" {
		resp["daily_registrations"] = s.queryDailyRegistrations(ctx, regRange, now)
	}
	if scope == "" || scope == "all" {
		resp["daily_new_arrears"] = s.queryDailyNewArrears(ctx, now)
		resp["daily_consumption_rank"] = s.queryConsumptionRank(ctx, analyticsDayStart(now), nil)
		resp["total_recharge_rank"] = s.queryRechargeRank(ctx, nil, nil)
	}
	if scope == "" || scope == "all" || scope == "month" {
		resp["monthly_consumption_rank"] = s.queryConsumptionRank(ctx, monthStart, &monthEnd)
		resp["monthly_recharge_rank"] = s.queryRechargeRank(ctx, &monthStart, &monthEnd)
		if modelRange == "month" {
			resp["model_consumption_rank"] = s.queryModelConsumptionRank(ctx, modelRange, monthStart, monthEnd, now)
		}
		if refRange == "month" {
			resp["referral_user_rank"] = s.queryReferralRank(ctx, refRange, monthStart, monthEnd, now)
		}
	}
	if scope == "" || scope == "all" || scope == "model" {
		resp["model_consumption_rank"] = s.queryModelConsumptionRank(ctx, modelRange, monthStart, monthEnd, now)
	}
	if scope == "" || scope == "all" || scope == "model_user" {
		resp["model_user_rank"] = s.queryModelUserRank(ctx, modelUserRange, now)
	}
	if scope == "" || scope == "all" || scope == "referral" {
		resp["referral_user_rank"] = s.queryReferralRank(ctx, refRange, monthStart, monthEnd, now)
	}
	c.JSON(http.StatusOK, resp)
}
