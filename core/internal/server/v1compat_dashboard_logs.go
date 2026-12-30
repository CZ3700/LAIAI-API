package server

import (
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/task"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func (s *Server) callerRole(c *gin.Context) string {
	if _, role, _, ok := s.resolveAdmin(c); ok {
		return identity.NormalizeRole(role)
	}
	return ""
}

func (s *Server) callerIsAdmin(c *gin.Context) bool {
	return identity.RoleRank(s.callerRole(c)) >= identity.RoleRank(identity.PlatRoleAdmin)
}

func (s *Server) callerIsSuperAdmin(c *gin.Context) bool {
	return identity.RoleRank(s.callerRole(c)) >= identity.RoleRank(identity.PlatRoleSuperadmin)
}

func (s *Server) callerIsSupportOrAbove(c *gin.Context) bool {
	return identity.RoleRank(s.callerRole(c)) >= identity.RoleRank(identity.PlatRoleSupport)
}

func (s *Server) v1TkeDashboard(c *gin.Context) {
	ctx := c.Request.Context()
	claims := mustClaims(c)
	rdb := s.readOnly().WithContext(ctx)
	isAdmin := s.callerIsAdmin(c) && !strings.EqualFold(c.Query("scope"), "self")

	loc := s.requestLocation(c)
	now := s.now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	startDay, endDay := today, today
	if t, err := time.ParseInLocation("2006-01-02", c.Query("start_date"), loc); err == nil {
		startDay = t
	}
	if t, err := time.ParseInLocation("2006-01-02", c.Query("end_date"), loc); err == nil {
		endDay = t
	}
	if endDay.Before(startDay) {
		endDay = startDay
	}
	if endDay.After(startDay.AddDate(0, 0, 89)) {
		endDay = startDay.AddDate(0, 0, 89)
	}

	var totalReq, totalTok int64
	totalCost := decimal.Zero
	dailyReq := map[string]int64{}
	dailyCost := map[string]decimal.Decimal{}
	modelCnt := map[string]int64{}
	modelTok := map[string]int64{}
	modelCost := map[string]decimal.Decimal{}

	samples, err := dashboardUsage(rdb, isAdmin, claims.OrgID, startDay, endDay, today)
	if err != nil {
		fail(c, http.StatusInternalServerError, "query dashboard usage failed")
		return
	}
	for _, sample := range samples {
		totalReq += sample.Requests
		totalTok += sample.Tokens
		totalCost = totalCost.Add(sample.Cost)
		dailyReq[sample.Day] += sample.Requests
		dailyCost[sample.Day] = dailyCost[sample.Day].Add(sample.Cost)
		modelCnt[sample.Model] += sample.Requests
		modelTok[sample.Model] += sample.Tokens
		modelCost[sample.Model] = modelCost[sample.Model].Add(sample.Cost)
	}
	type dayTotal struct {
		Requests, Tokens, ActiveKeys int64
		Cost                         decimal.Decimal
	}
	var todayUsage, yesterdayUsage dayTotal
	// Today reads hot logs table ONLY (never UNION ALL cold archive).
	if err := dashboardLogScope(rdb, isAdmin, claims.OrgID).
		Where("created_at >= ? AND created_at < ?", today.UTC(), today.AddDate(0, 0, 1).UTC()).
		Select("COUNT(*) AS requests, COALESCE(SUM(prompt_tokens + completion_tokens), 0) AS tokens, COALESCE(SUM(cost_usd), 0) AS cost, COUNT(DISTINCT NULLIF(api_key_id, 0)) AS active_keys").
		Scan(&todayUsage).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query dashboard usage failed")
		return
	}
	// Yesterday reads usage_daily_stats first; falls back to hot logs only if unsynced.
	yDate := today.AddDate(0, 0, -1).Format("2006-01-02")
	var yStatRows int64
	yStatQ := rdb.Model(&invocation.UsageDailyStat{}).Where("stat_date = ?", yDate)
	if !isAdmin {
		yStatQ = yStatQ.Where("org_id = ?", claims.OrgID)
	}
	_ = yStatQ.Count(&yStatRows).Error
	if yStatRows > 0 {
		yq := rdb.Model(&invocation.UsageDailyStat{}).Where("stat_date = ?", yDate)
		if !isAdmin {
			yq = yq.Where("org_id = ?", claims.OrgID)
		}
		_ = yq.Select("COALESCE(SUM(request_count), 0) AS requests, COALESCE(SUM(total_tokens), 0) AS tokens, COALESCE(SUM(cost_usd), 0) AS cost, COUNT(DISTINCT NULLIF(api_key_id, 0)) AS active_keys").
			Scan(&yesterdayUsage).Error
	} else {
		yStart := today.AddDate(0, 0, -1)
		if err := dashboardLogScope(rdb, isAdmin, claims.OrgID).
			Where("created_at >= ? AND created_at < ?", yStart.UTC(), today.UTC()).
			Select("COUNT(*) AS requests, COALESCE(SUM(prompt_tokens + completion_tokens), 0) AS tokens, COALESCE(SUM(cost_usd), 0) AS cost, COUNT(DISTINCT NULLIF(api_key_id, 0)) AS active_keys").
			Scan(&yesterdayUsage).Error; err != nil {
			fail(c, http.StatusInternalServerError, "query dashboard usage failed")
			return
		}
	}

	var recent []invocation.Invocation
	rq := rdb.Model(&invocation.Invocation{}).Order("id DESC").Limit(10)
	if !isAdmin {
		rq = rq.Where("org_id = ?", claims.OrgID)
	}
	_ = rq.Find(&recent).Error
	recentOut := make([]gin.H, 0, len(recent))
	for _, r := range recent {
		recentOut = append(recentOut, gin.H{
			"id":          r.ID,
			"model":       r.Model,
			"status_code": r.StatusCode,
			"endpoint":    protocolToEndpoint(r.Protocol, r.Modality),
			"latency_ms":  r.DurationMs,
			"cost":        decFloat(r.CostUSD),
			"created_at":  r.CreatedAt,
		})
	}

	type mStat struct {
		Model       string  `json:"model"`
		Count       int64   `json:"count"`
		TotalTokens int64   `json:"total_tokens"`
		TotalCost   float64 `json:"total_cost"`
	}
	modelStats := make([]mStat, 0, len(modelCnt))
	for m, cnt := range modelCnt {
		modelStats = append(modelStats, mStat{
			Model:       m,
			Count:       cnt,
			TotalTokens: modelTok[m],
			TotalCost:   decFloat(modelCost[m]),
		})
	}
	slices.SortFunc(modelStats, func(a, b mStat) int {
		if c := cmp.Compare(b.TotalCost, a.TotalCost); c != 0 {
			return c
		}
		return cmp.Compare(b.Count, a.Count)
	})
	if len(modelStats) > 15 {
		modelStats = modelStats[:15]
	}

	trends := make([]gin.H, 0, 90)
	for day := startDay; !day.After(endDay); day = day.AddDate(0, 0, 1) {
		d := day.Format("2006-01-02")
		trends = append(trends, gin.H{
			"date":     d,
			"requests": dailyReq[d],
			"cost":     decFloat(dailyCost[d]),
		})
	}

	var totalUsers, totalChannels, totalTokensCount int64
	if isAdmin {
		_ = rdb.Model(&identity.User{}).Count(&totalUsers).Error
		_ = rdb.Model(&relay.Channel{}).Count(&totalChannels).Error
		_ = rdb.Model(&identity.APIKey{}).Where("status = 1").Count(&totalTokensCount).Error
	} else {
		_ = rdb.Model(&identity.APIKey{}).Where("org_id = ? AND status = 1", claims.OrgID).Count(&totalTokensCount).Error
	}

	c.JSON(http.StatusOK, gin.H{
		"total_requests":          totalReq,
		"total_tokens":            totalTok,
		"total_cost":              decFloat(totalCost),
		"total_users":             totalUsers,
		"total_channels":          totalChannels,
		"total_api_tokens":        totalTokensCount,
		"today_requests":          todayUsage.Requests,
		"today_tokens":            todayUsage.Tokens,
		"today_cost":              decFloat(todayUsage.Cost),
		"today_active_tokens":     todayUsage.ActiveKeys,
		"yesterday_requests":      yesterdayUsage.Requests,
		"yesterday_tokens":        yesterdayUsage.Tokens,
		"yesterday_cost":          decFloat(yesterdayUsage.Cost),
		"yesterday_active_tokens": yesterdayUsage.ActiveKeys,
		"recent_logs":             recentOut,
		"model_stats":             modelStats,
		"daily_trends":            trends,
		"live_metrics":            s.computeLiveMetrics(c, isAdmin, claims.OrgID),
	})
}

type dashboardUsageSample struct {
	Day, Model       string
	Requests, Tokens int64
	Cost             decimal.Decimal
}

func dashboardLogScope(db *gorm.DB, isAdmin bool, orgID uint64) *gorm.DB {
	q := invocation.HotTable(db)
	if !isAdmin {
		q = q.Where("org_id = ?", orgID)
	}
	return q
}

func dashboardUsage(db *gorm.DB, isAdmin bool, orgID uint64, start, end, today time.Time) ([]dashboardUsageSample, error) {
	var samples []dashboardUsageSample
	if start.Before(today) {
		histEnd := end.AddDate(0, 0, 1)
		if today.Before(histEnd) {
			histEnd = today
		}
		q := db.Model(&invocation.UsageDailyStat{}).Where("stat_date >= ? AND stat_date < ?", start.Format("2006-01-02"), histEnd.Format("2006-01-02"))
		if !isAdmin {
			q = q.Where("org_id = ?", orgID)
		}
		if err := q.Select("CAST(stat_date AS TEXT) AS day, model, SUM(request_count) AS requests, SUM(COALESCE(NULLIF(total_tokens, 0), prompt_tokens + completion_tokens)) AS tokens, SUM(cost_usd) AS cost").
			Group("stat_date, model").Scan(&samples).Error; err != nil {
			return nil, err
		}
	}
	synced := make(map[string]bool)
	for _, sample := range samples {
		synced[sample.Day] = true
	}
	for day := start; !day.After(end) && !day.After(today); day = day.AddDate(0, 0, 1) {
		date := day.Format("2006-01-02")
		if synced[date] {
			continue
		}
		var daySamples []dashboardUsageSample
		if err := dashboardLogScope(db, isAdmin, orgID).
			Where("created_at >= ? AND created_at < ?", day.UTC(), day.AddDate(0, 0, 1).UTC()).
			Select("model, COUNT(*) AS requests, SUM(prompt_tokens + completion_tokens) AS tokens, SUM(cost_usd) AS cost").
			Group("model").Scan(&daySamples).Error; err != nil {
			return nil, err
		}
		for i := range daySamples {
			daySamples[i].Day = date
		}
		samples = append(samples, daySamples...)
	}
	return samples, nil
}

func (s *Server) computeLiveMetrics(c *gin.Context, isAdmin bool, orgID uint64) gin.H {
	rdb := s.readOnly().WithContext(c.Request.Context())
	since := s.now().UTC().Add(-60 * time.Second)
	var live struct{ RPM, TPM int64 }
	q := rdb.Model(&invocation.Invocation{}).Where("created_at >= ?", since)
	if !isAdmin {
		q = q.Where("org_id = ?", orgID)
	}
	if err := q.Select("COUNT(*) AS rpm, COALESCE(SUM(prompt_tokens + completion_tokens), 0) AS tpm").Scan(&live).Error; err != nil {
		s.Log().Warn("query live usage", "err", err)
	}

	var pendingTasks int64
	tq := rdb.Model(&task.Task{}).Where("status IN ?", []string{"queued", "pending", "submitted", "running"})
	if !isAdmin {
		tq = tq.Where("org_id = ?", orgID)
	}
	_ = tq.Count(&pendingTasks).Error

	return gin.H{
		"qps":           float64(live.RPM) / 60.0,
		"rpm":           live.RPM,
		"tpm":           live.TPM,
		"task":          pendingTasks,
		"pending_tasks": pendingTasks,
	}
}

func (s *Server) v1LiveMetrics(c *gin.Context) {
	claims := mustClaims(c)
	isAdmin := s.callerIsAdmin(c) && !strings.EqualFold(c.Query("scope"), "self")
	c.JSON(http.StatusOK, gin.H{
		"metrics": s.computeLiveMetrics(c, isAdmin, claims.OrgID),
		"scope":   map[bool]string{true: "global", false: "self"}[isAdmin],
		"ts":      s.now().Unix(),
	})
}

func (s *Server) v1Models30d(c *gin.Context) {
	ctx := c.Request.Context()
	claims := mustClaims(c)
	rdb := s.readOnly().WithContext(ctx)
	isAdmin := s.callerIsAdmin(c) && !strings.EqualFold(c.Query("scope"), "self")

	days := 30
	if d, err := strconv.Atoi(c.Query("days")); err == nil && d >= 1 && d <= 90 {
		days = d
	}
	loc := s.requestLocation(c)
	now := s.now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	type mAgg struct {
		count  int64
		tokens int64
		cost   decimal.Decimal
	}
	byModel := map[string]*mAgg{}
	type dmKey struct{ day, model string }
	byDayModel := map[dmKey]*mAgg{}
	addSample := func(day, model string, count, tokens int64, cost decimal.Decimal) {
		if byModel[model] == nil {
			byModel[model] = &mAgg{}
		}
		byModel[model].count += count
		byModel[model].tokens += tokens
		byModel[model].cost = byModel[model].cost.Add(cost)

		k := dmKey{day: day, model: model}
		if byDayModel[k] == nil {
			byDayModel[k] = &mAgg{}
		}
		byDayModel[k].count += count
		byDayModel[k].cost = byDayModel[k].cost.Add(cost)
	}

	samples, err := dashboardUsage(rdb, isAdmin, claims.OrgID, today.AddDate(0, 0, -days+1), today, today)
	if err != nil {
		fail(c, http.StatusInternalServerError, "query model usage failed")
		return
	}
	for _, sample := range samples {
		addSample(sample.Day, sample.Model, sample.Requests, sample.Tokens, sample.Cost)
	}

	top := make([]gin.H, 0, len(byModel))
	type sortableTop struct {
		model  string
		count  int64
		tokens int64
		cost   float64
	}
	list := make([]sortableTop, 0, len(byModel))
	for m, a := range byModel {
		list = append(list, sortableTop{m, a.count, a.tokens, decFloat(a.cost)})
	}
	slices.SortFunc(list, func(a, b sortableTop) int {
		return cmp.Or(cmp.Compare(b.cost, a.cost), cmp.Compare(b.count, a.count), cmp.Compare(a.model, b.model))
	})
	if len(list) > 15 {
		list = list[:15]
	}
	for _, it := range list {
		top = append(top, gin.H{
			"model":        it.model,
			"count":        it.count,
			"total_tokens": it.tokens,
			"total_cost":   it.cost,
		})
	}

	dmKeys := make([]dmKey, 0, len(byDayModel))
	for k := range byDayModel {
		dmKeys = append(dmKeys, k)
	}
	slices.SortFunc(dmKeys, func(a, b dmKey) int {
		return cmp.Or(cmp.Compare(a.day, b.day), cmp.Compare(a.model, b.model))
	})
	dailyData := make([]gin.H, 0, len(dmKeys))
	for _, k := range dmKeys {
		a := byDayModel[k]
		dailyData = append(dailyData, gin.H{
			"date":       k.day,
			"model":      k.model,
			"count":      a.count,
			"total_cost": decFloat(a.cost),
		})
	}
	c.JSON(http.StatusOK, gin.H{"top_models": top, "daily_data": dailyData})
}

func parseRequestTimezone(raw string) (*time.Location, bool) {
	tz := strings.TrimSpace(raw)
	if tz == "" {
		return nil, false
	}
	upper := strings.ToUpper(tz)
	if upper == "UTC" || upper == "UTC+0" || upper == "UTC-0" || upper == "GMT" || upper == "Z" {
		return time.UTC, true
	}
	if loc, err := time.LoadLocation(tz); err == nil {
		return loc, true
	}
	switch upper {
	case "ASIA/SHANGHAI", "ASIA/CHONGQING", "ASIA/HARBIN", "ASIA/URUMQI", "ASIA/HONG_KONG", "ASIA/TAIPEI", "ASIA/SINGAPORE", "ASIA/MACAU":
		return time.FixedZone(tz, 8*3600), true
	case "ASIA/TOKYO", "ASIA/SEOUL":
		return time.FixedZone(tz, 9*3600), true
	}
	if rest, ok := strings.CutPrefix(upper, "UTC"); ok && len(rest) >= 2 && (rest[0] == '+' || rest[0] == '-') {
		sign := 1
		if rest[0] == '-' {
			sign = -1
		}
		offStr := rest[1:]
		hStr, mStr, hasColon := strings.Cut(offStr, ":")
		hours, errH := strconv.Atoi(hStr)
		mins := 0
		var errM error
		if hasColon {
			mins, errM = strconv.Atoi(mStr)
		}
		if errH == nil && errM == nil && hours >= 0 && hours <= 14 && mins >= 0 && mins < 60 {
			return time.FixedZone(tz, sign*(hours*3600+mins*60)), true
		}
	}
	return nil, false
}

func (s *Server) requestLocation(c *gin.Context) *time.Location {
	if c != nil {
		if loc, ok := parseRequestTimezone(c.GetHeader("X-Timezone")); ok {
			return loc
		}
	}
	return s.siteLocation()
}

func parseV1TimeBound(raw string, isEnd bool, loc *time.Location) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.UTC
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			inLoc := t.In(loc)
			if isEnd && (inLoc.Hour() != 0 || inLoc.Minute() != 0 || inLoc.Second() != 0 || inLoc.Nanosecond() != 0) {
				t = t.Add(time.Second)
			}
			return t.UTC(), true
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			if isEnd && (t.Hour() != 0 || t.Minute() != 0 || t.Second() != 0) {
				t = t.Add(time.Second)
			}
			return t.UTC(), true
		}
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			if isEnd && (t.Hour() != 0 || t.Minute() != 0) {
				t = t.Add(time.Minute)
			}
			return t.UTC(), true
		}
	}
	if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
		if isEnd {
			t = t.AddDate(0, 0, 1)
		}
		return t.UTC(), true
	}
	return time.Time{}, false
}

func (s *Server) computeLogWindowRPM(c *gin.Context, isAdmin bool, orgID uint64, total int64) (float64, int64) {
	loc := s.requestLocation(c)
	nowUTC := s.now().UTC()
	nowLocal := nowUTC.In(loc)
	todayStartUTC := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc).UTC()

	startUTC, hasStart := parseV1TimeBound(c.Query("start_date"), false, loc)
	endUTC, hasEnd := parseV1TimeBound(c.Query("end_date"), true, loc)

	winEnd := nowUTC
	if hasEnd && endUTC.Before(nowUTC) {
		winEnd = endUTC
	}
	winStart := todayStartUTC
	if hasStart {
		winStart = startUTC
	} else if total > 0 {
		var earliest invocation.Invocation
		if err := s.applyV1LogFilters(c, isAdmin, orgID).Order("created_at ASC").Limit(1).Select("created_at").Take(&earliest).Error; err == nil && !earliest.CreatedAt.IsZero() {
			winStart = earliest.CreatedAt.UTC()
		}
	}
	winMinutes := max(1.0, winEnd.Sub(winStart).Minutes())
	rpm := math.Round((float64(total)/winMinutes)*100) / 100

	var liveRPM int64
	_ = s.applyV1LogFiltersBase(c, isAdmin, orgID, logListSource(c, isAdmin), false).
		Where("created_at >= ? AND created_at <= ?", nowUTC.Add(-time.Minute), nowUTC).
		Count(&liveRPM).Error
	return rpm, liveRPM
}

type logListTotals struct {
	Total, Succeeded, Failed int64
	Input, Output            int64
	Cost                     decimal.Decimal
}

// Scan the filtered set once on page one, including when it spans both
// tables. Later pages only return a count, as in the original endpoint.
func readLogListTotals(filtered *gorm.DB, first bool) (logListTotals, error) {
	q := filtered.Session(&gorm.Session{})
	var result logListTotals
	if !first {
		err := q.Count(&result.Total).Error
		return result, err
	}
	err := q.Select("COUNT(*) AS total, COUNT(CASE WHEN status = ? THEN 1 END) AS succeeded, "+
		"COALESCE(SUM(cost_usd), 0) AS cost, COALESCE(SUM(prompt_tokens), 0) AS input, "+
		"COALESCE(SUM(completion_tokens), 0) AS output", invocation.StatusSuccess).
		Scan(&result).Error
	result.Failed = result.Total - result.Succeeded
	return result, err
}

func (s *Server) v1ListLogs(c *gin.Context) {
	var callerOrgID uint64
	if cl, ok := optionalClaims(c); ok {
		callerOrgID = cl.OrgID
	}
	isStaff := s.callerIsSupportOrAbove(c) && !strings.EqualFold(strings.TrimSpace(c.Query("scope")), "self")
	if !isStaff && callerOrgID == 0 {
		fail(c, http.StatusUnauthorized, "session required")
		return
	}

	page, _ := strconv.Atoi(cmp.Or(c.Query("page"), "1"))
	page = max(1, page)
	pageSize, _ := strconv.Atoi(cmp.Or(c.Query("per_page"), c.Query("page_size"), "20"))
	pageSize = min(100, max(1, pageSize))

	dataSource := logListSource(c, isStaff)
	isArchive := dataSource == archivedLogList

	q := s.applyV1LogFilters(c, isStaff, callerOrgID)
	totals, err := readLogListTotals(q, page == 1)
	if err != nil {
		fail(c, http.StatusInternalServerError, "query logs failed")
		return
	}
	// User rows can move from hot to archived while a page is fetched.
	// Keep the owner predicate and the metadata projection in a single read.
	query := q.Session(&gorm.Session{}).Order("created_at DESC, id DESC").
		Limit(pageSize).Offset((page - 1) * pageSize)
	var pageIDs []uint64
	var rows []invocation.Invocation
	if !isStaff {
		const metadata = "id, org_id, user_id, api_key_id, request_id, model, modality, status, status_code, " +
			"is_stream, prompt_tokens, completion_tokens, cached_tokens, reasoning_tokens, cost_usd, " +
			"usage_source, frt_ms, duration_ms, error_brief, finish_reason, protocol, forward_rule_eid, " +
			"billing_rule_pid, group_name, created_at"
		if err := query.Select(metadata).Find(&rows).Error; err != nil {
			fail(c, http.StatusInternalServerError, "query logs failed")
			return
		}
	} else if err := query.Pluck("id", &pageIDs).Error; err != nil {
		// Staff views still page IDs on a single table before hydration.
		fail(c, http.StatusInternalServerError, "query logs failed")
		return
	}
	archivedAtMap := map[uint64]time.Time{}
	if len(pageIDs) > 0 {
		if isArchive {
			var archRows []invocation.InvocationArchive
			if err := invocation.ArchiveTable(s.readOnly().WithContext(c.Request.Context())).
				Where("id IN ?", pageIDs).
				Order("created_at DESC, id DESC").
				Find(&archRows).Error; err != nil {
				fail(c, http.StatusInternalServerError, "query logs failed")
				return
			}
			rows = make([]invocation.Invocation, 0, len(archRows))
			for _, ar := range archRows {
				archivedAtMap[ar.ID] = ar.ArchivedAt
				rows = append(rows, invocation.Invocation{
					ID: ar.ID, OrgID: ar.OrgID, UserID: ar.UserID, APIKeyID: ar.APIKeyID,
					RequestID: ar.RequestID, Model: ar.Model, Modality: ar.Modality,
					ChannelID: ar.ChannelID, Provider: ar.Provider, Status: ar.Status,
					StatusCode: ar.StatusCode, IsStream: ar.IsStream, Attempts: ar.Attempts,
					PromptTokens: ar.PromptTokens, CompletionTokens: ar.CompletionTokens,
					CostUSD: ar.CostUSD, UsageSource: ar.UsageSource, FRTMs: ar.FRTMs,
					DurationMs: ar.DurationMs, UpstreamRequestID: ar.UpstreamRequestID,
					ErrorBrief: ar.ErrorBrief, FinishReason: ar.FinishReason, Protocol: ar.Protocol,
					CachedTokens: ar.CachedTokens, ReasoningTokens: ar.ReasoningTokens,
					UpstreamErrorCode: ar.UpstreamErrorCode, ClientIP: ar.ClientIP,
					UserAgent: ar.UserAgent, Referer: ar.Referer,
					ForwardRuleEID: ar.ForwardRuleEID, BillingRulePID: ar.BillingRulePID,
					UpstreamCostRatio: ar.UpstreamCostRatio, GroupName: ar.GroupName,
					ChannelConfigID: ar.ChannelConfigID, Endpoint: ar.Endpoint,
					ActionType: ar.ActionType, ModelMID: ar.ModelMID,
					ChannelYID: ar.ChannelYID, ChannelGroupAID: ar.ChannelGroupAID,
					CreatedAt: ar.CreatedAt,
				})
			}
		} else {
			if err := invocation.HotTable(s.readOnly().WithContext(c.Request.Context())).
				Where("id IN ?", pageIDs).
				Order("created_at DESC, id DESC").
				Find(&rows).Error; err != nil {
				fail(c, http.StatusInternalServerError, "query logs failed")
				return
			}
		}
	}

	out := s.formatInvocationRowsForV1(c, rows, isStaff)
	if isArchive {
		for i := range out {
			if id, ok := out[i]["id"].(uint64); ok {
				if ts, exists := archivedAtMap[id]; exists && !ts.IsZero() {
					out[i]["archived_at"] = ts
					out[i]["is_archived"] = true
				}
			}
		}
	}

	var rpm float64
	var liveRPM int64
	if page == 1 {
		rpm, liveRPM = s.computeLogWindowRPM(c, isStaff, callerOrgID, totals.Total)
	}

	c.JSON(http.StatusOK, gin.H{
		"data":                    out,
		"data_source":             dataSource,
		"total":                   totals.Total,
		"page":                    page,
		"per_page":                pageSize,
		"allow_details":           true,
		"total_cost":              decFloat(totals.Cost),
		"success_count":           totals.Succeeded,
		"fail_count":              totals.Failed,
		"total_prompt_tokens":     totals.Input,
		"total_completion_tokens": totals.Output,
		"rpm":                     rpm,
		"live_rpm":                liveRPM,
	})
}

func (s *Server) resolveFilterUserTargets(ctx context.Context, raw string) ([]uint64, []uint64) {
	trimmed := strings.TrimSpace(raw)
	pat := "%" + escapeSQLLike(strings.ToLower(trimmed)) + "%"
	rdb := s.readOnly().WithContext(ctx)
	uq := rdb.Model(&identity.User{}).Where(`LOWER(email) LIKE ? ESCAPE '\' OR LOWER(display_name) LIKE ? ESCAPE '\'`, pat, pat)
	if trimmed != "" {
		uq = uq.Or("uid = ?", trimmed)
	}
	if numID, err := strconv.ParseUint(trimmed, 10, 64); err == nil && numID > 0 {
		uq = uq.Or("id = ?", numID)
	}
	userIDs := make([]uint64, 0)
	_ = uq.Pluck("id", &userIDs).Error
	orgIDs := make([]uint64, 0)
	if len(userIDs) > 0 {
		_ = rdb.Table("org_members om").
			Joins("JOIN organizations o ON o.id = om.org_id").
			Where("om.user_id IN ? AND om.role IN ? AND o.kind = ?", userIDs, identity.OwnerRoleValues(), identity.OrgKindPersonal).
			Pluck("om.org_id", &orgIDs).Error
	}
	return userIDs, orgIDs
}

func applyUserGroupFilter(q *gorm.DB, ug string) *gorm.DB {
	if strings.EqualFold(ug, "default") {
		return q.Where(`(group_name = 'default' OR (group_name = '' AND ((api_key_id > 0 AND api_key_id IN (SELECT id FROM api_keys WHERE group_name IN ('', 'default'))) OR (api_key_id = 0 AND org_id IN (SELECT id FROM organizations WHERE group_name IN ('', 'default'))))))`)
	}
	return q.Where(`(group_name = ? OR (group_name = '' AND ((api_key_id > 0 AND api_key_id IN (SELECT id FROM api_keys WHERE group_name = ?)) OR (api_key_id = 0 AND org_id IN (SELECT id FROM organizations WHERE group_name = ?)))))`, ug, ug, ug)
}

func (s *Server) collectKeywordRelatedIDs(ctx context.Context, isAdmin bool, orgID uint64, kw string) (keyIDs, chanIDs, cfgIDs []uint64) {
	rdb := s.readOnly().WithContext(ctx)
	pat := "%" + escapeSQLLike(strings.ToLower(kw)) + "%"

	kq := rdb.Model(&identity.APIKey{}).Where(`LOWER(kid) LIKE ? ESCAPE '\' OR LOWER(prefix) LIKE ? ESCAPE '\' OR LOWER(name) LIKE ? ESCAPE '\'`, pat, pat, pat)
	if !isAdmin {
		kq = kq.Where("org_id = ?", orgID)
	}
	_ = kq.Pluck("id", &keyIDs).Error

	if !isAdmin {
		return keyIDs, nil, nil
	}

	cq := rdb.Model(&relay.Channel{}).Where(`LOWER(group_aid) LIKE ? ESCAPE '\' OR LOWER(name) LIKE ? ESCAPE '\'`, pat, pat)
	aidStr := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(kw)), "a")
	if aidNum, err := strconv.ParseUint(aidStr, 10, 64); err == nil && aidNum > 0 {
		cq = cq.Or("id = ?", aidNum)
	}
	_ = cq.Pluck("id", &chanIDs).Error

	if rdb.Migrator().HasTable("channel_configs") {
		_ = rdb.Table("channel_configs").
			Where(`LOWER(yid) LIKE ? ESCAPE '\' OR LOWER(name) LIKE ? ESCAPE '\'`, pat, pat).
			Pluck("id", &cfgIDs).Error
	}
	return keyIDs, chanIDs, cfgIDs
}

type logListKind string

const (
	hotLogList      logListKind = "hot"
	archivedLogList logListKind = "archive"
	personalLogList logListKind = "combined"
)

// The original personal list and CSV include the organization's archived
// metadata. Keep administrative hot and archive queries separate.
func logListSource(c *gin.Context, staff bool) logListKind {
	scope := strings.TrimSpace(c.Query("scope"))
	if !staff && (scope == "" || strings.EqualFold(scope, "self")) {
		return personalLogList
	}
	if staff && strings.EqualFold(scope, "archive") {
		return archivedLogList
	}
	return hotLogList
}

func (s *Server) applyV1LogFilters(c *gin.Context, isAdmin bool, orgID uint64) *gorm.DB {
	return s.applyV1LogFiltersBase(c, isAdmin, orgID, logListSource(c, isAdmin), true)
}

func (s *Server) applyV1LogFiltersBase(c *gin.Context, isAdmin bool, orgID uint64, source logListKind, includeTime bool) *gorm.DB {
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)
	var q *gorm.DB
	switch source {
	case personalLogList:
		q = invocation.WithArchive(rdb)
	case archivedLogList:
		q = invocation.ArchiveTable(rdb)
	default:
		q = invocation.HotTable(rdb)
	}
	if !isAdmin {
		q = q.Where("org_id = ?", orgID)
	} else if rawOrg := strings.TrimSpace(c.Query("org_id")); rawOrg != "" {
		if parsed, err := strconv.ParseUint(rawOrg, 10, 64); err == nil {
			q = q.Where("org_id = ?", parsed)
		}
	}
	if isAdmin {
		if uidRaw := strings.TrimSpace(c.Query("user_id")); uidRaw != "" {
			uIDs, oIDs := s.resolveFilterUserTargets(ctx, uidRaw)
			switch {
			case len(uIDs) > 0 && len(oIDs) > 0:
				q = q.Where("(user_id IN ? OR (user_id IS NULL AND org_id IN ?))", uIDs, oIDs)
			case len(uIDs) > 0:
				q = q.Where("user_id IN ?", uIDs)
			default:
				q = q.Where("1 = 0")
			}
		}
	}
	if ug := strings.TrimSpace(cmp.Or(c.Query("user_group"), c.Query("group_name"))); ug != "" {
		q = applyUserGroupFilter(q, ug)
	}
	if m := strings.TrimSpace(c.Query("model")); m != "" {
		q = q.Where(`LOWER(model) LIKE ? ESCAPE '\'`, "%"+escapeSQLLike(strings.ToLower(m))+"%")
	}
	if rep := strings.ToLower(strings.TrimSpace(c.Query("router_ep"))); rep != "" {
		switch rep {
		case "messages":
			q = q.Where("protocol = ?", "anthropic")
		case "responses":
			q = q.Where("protocol = ?", "responses")
		case "gemini":
			q = q.Where("protocol = ?", "gemini")
		case "chat":
			q = q.Where("protocol IN ? AND modality IN ?", []string{"", "openai"}, []string{"", "chat"})
		case "embeddings":
			q = q.Where("modality IN ?", []string{"embedding", "embeddings"})
		case "images":
			q = q.Where("modality = ?", "image")
		case "audio":
			q = q.Where("modality IN ?", []string{"audio", "audio_speech", "audio_transcription", "music"})
		case "videos":
			q = q.Where("modality = ?", "video")
		}
	}
	if st := strings.TrimSpace(c.Query("status")); st != "" {
		switch strings.ToLower(st) {
		case "success", "succeeded":
			q = q.Where("status = ?", invocation.StatusSuccess)
		case "processing", "pending":
			q = q.Where("(status IN ? OR status_code = 0)", []string{"processing", "pending"})
		case "failed", "error", "fail":
			q = q.Where("(status NOT IN ? AND status_code <> 0)", []string{invocation.StatusSuccess, "processing", "pending"})
		}
	}
	if scRaw := strings.TrimSpace(c.Query("status_code")); scRaw != "" {
		if sc, err := strconv.Atoi(scRaw); err == nil {
			q = q.Where("status_code = ?", sc)
		}
	}
	if tt := strings.ToLower(strings.TrimSpace(c.Query("token_type"))); tt != "" {
		switch tt {
		case "ha":
			q = q.Where("api_key_id IN (SELECT id FROM api_keys WHERE high_availability = 1)")
		case "normal":
			q = q.Where("(api_key_id = 0 OR api_key_id IN (SELECT id FROM api_keys WHERE COALESCE(high_availability, 0) = 0 AND COALESCE(only_playground_2026, 0) = 0 AND name <> ?))", "创作中心2026")
		case "pg":
			q = q.Where("api_key_id IN (SELECT id FROM api_keys WHERE only_playground_2026 = 1 OR name = ?)", "创作中心2026")
		}
	}
	switch at := mapTkeActionToModality(c.Query("action_type")); at {
	case "vision":
		q = q.Where("modality IN ?", []string{"image", "video"})
	case "chat":
		q = q.Where("modality IN ?", []string{"", "chat"})
	case "embedding":
		q = q.Where("modality IN ?", []string{"embedding", "embeddings"})
	case "audio":
		q = q.Where("modality IN ?", []string{"audio", "audio_speech", "audio_transcription", "music"})
	case "other":
		q = q.Where("modality NOT IN ?", []string{"", "chat", "image", "video"})
	default:
		if at != "" {
			q = q.Where("modality = ?", at)
		} else if mod := strings.TrimSpace(c.Query("modality")); mod != "" {
			q = q.Where("modality = ?", mod)
		}
	}
	if kw := strings.TrimSpace(cmp.Or(c.Query("search_keyword"), c.Query("q"))); kw != "" {
		pat := "%" + escapeSQLLike(strings.ToLower(kw)) + "%"
		keyIDs, chanIDs, cfgIDs := s.collectKeywordRelatedIDs(ctx, isAdmin, orgID, kw)
		clauses := []string{
			`LOWER(request_id) LIKE ? ESCAPE '\'`,
			`LOWER(upstream_request_id) LIKE ? ESCAPE '\'`,
			`LOWER(model) LIKE ? ESCAPE '\'`,
		}
		args := []any{pat, pat, pat}
		if len(keyIDs) > 0 {
			clauses = append(clauses, "api_key_id IN ?")
			args = append(args, keyIDs)
		}
		if len(chanIDs) > 0 {
			clauses = append(clauses, "channel_id IN ?")
			args = append(args, chanIDs)
		}
		if len(cfgIDs) > 0 {
			clauses = append(clauses, "channel_config_id IN ?")
			args = append(args, cfgIDs)
		}
		q = q.Where("("+strings.Join(clauses, " OR ")+")", args...)
	}
	if lid := strings.TrimSpace(c.Query("log_id")); lid != "" {
		q = q.Where(`LOWER(request_id) LIKE ? ESCAPE '\'`, "%"+escapeSQLLike(strings.ToLower(lid))+"%")
	}
	if tkid := strings.TrimSpace(c.Query("token_kid")); tkid != "" {
		var keyIDs []uint64
		pat := "%" + escapeSQLLike(strings.ToLower(tkid)) + "%"
		kq := rdb.Model(&identity.APIKey{}).Where(`LOWER(kid) LIKE ? ESCAPE '\' OR LOWER(prefix) LIKE ? ESCAPE '\'`, pat, pat)
		if !isAdmin {
			kq = kq.Where("org_id = ?", orgID)
		}
		_ = kq.Pluck("id", &keyIDs).Error
		if len(keyIDs) == 0 {
			q = q.Where("1 = 0")
		} else {
			q = q.Where("api_key_id IN ?", keyIDs)
		}
	}
	if includeTime {
		loc := s.requestLocation(c)
		if startUTC, ok := parseV1TimeBound(c.Query("start_date"), false, loc); ok {
			q = q.Where("created_at >= ?", startUTC)
		}
		if endUTC, ok := parseV1TimeBound(c.Query("end_date"), true, loc); ok {
			q = q.Where("created_at < ?", endUTC)
		}
	}
	return q
}

func (s *Server) formatInvocationRowsForV1(c *gin.Context, rows []invocation.Invocation, isAdmin bool) []gin.H {
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)
	showCostRatio := s.callerIsAdmin(c)

	keyMap := map[uint64]identity.APIKey{}
	chanMap := map[uint64]relay.Channel{}
	userMap := map[uint64]identity.User{}
	if len(rows) > 0 {
		keyIDs := make([]uint64, 0, len(rows))
		userIDs := make([]uint64, 0, len(rows))
		chanIDs := make([]uint64, 0, len(rows))
		for _, r := range rows {
			if r.APIKeyID > 0 {
				keyIDs = append(keyIDs, r.APIKeyID)
			}
			if r.UserID != nil && *r.UserID > 0 {
				userIDs = append(userIDs, *r.UserID)
			}
			if isAdmin && r.ChannelID > 0 {
				chanIDs = append(chanIDs, r.ChannelID)
			}
		}
		if len(keyIDs) > 0 {
			var ks []identity.APIKey
			_ = rdb.Select("id, name, prefix, kid, group_name, high_availability, only_playground_2026").Where("id IN ?", keyIDs).Find(&ks).Error
			for _, k := range ks {
				keyMap[k.ID] = k
			}
		}
		if len(userIDs) > 0 {
			var us []identity.User
			_ = rdb.Select("id, uid, email, display_name, admin_remark").Where("id IN ?", userIDs).Find(&us).Error
			for _, u := range us {
				userMap[u.ID] = u
			}
		}
		if isAdmin && len(chanIDs) > 0 {
			var chs []relay.Channel
			_ = rdb.Select("id, name, provider, group_aid").Where("id IN ?", chanIDs).Find(&chs).Error
			for _, ch := range chs {
				chanMap[ch.ID] = ch
			}
		}
	}

	out := make([]gin.H, 0, len(rows))
	for _, inv := range rows {
		k := keyMap[inv.APIKeyID]
		streamInt := 0
		if inv.IsStream {
			streamInt = 1
		}
		tokenPG := 0
		if k.OnlyPlayground2026 == 1 || k.Name == "创作中心2026" {
			tokenPG = 1
		}
		tokenName := k.Name
		if inv.APIKeyID == 0 && (strings.HasPrefix(inv.RequestID, "probe_") || strings.HasPrefix(inv.RequestID, "tsk_probe_")) {
			tokenName = cmp.Or(tokenName, "模型拨测")
		}
		entry := gin.H{
			"id":                inv.ID,
			"log_id":            inv.RequestID,
			"request_id":        inv.RequestID,
			"api_key_id":        inv.APIKeyID,
			"token_name":        tokenName,
			"token_kid":         cmp.Or(strings.TrimSpace(k.KID), k.Prefix),
			"token_ha":          int(k.HighAvailability),
			"token_is_ha":       int(k.HighAvailability),
			"token_pg":          tokenPG,
			"user_group":        cmp.Or(strings.TrimSpace(inv.GroupName), strings.TrimSpace(k.GroupName), "default"),
			"model":             inv.Model,
			"modality":          inv.Modality,
			"action_type":       modalityToCN(inv.Modality),
			"protocol":          inv.Protocol,
			"endpoint":          protocolToEndpoint(inv.Protocol, inv.Modality),
			"status":            inv.Status,
			"status_code":       inv.StatusCode,
			"is_stream":         streamInt,
			"prompt_tokens":     inv.PromptTokens,
			"completion_tokens": inv.CompletionTokens,
			"cached_tokens":     inv.CachedTokens,
			"reasoning_tokens":  inv.ReasoningTokens,
			"cost":              decFloat(inv.CostUSD),
			"cost_usd":          inv.CostUSD,
			"usage_source":      inv.UsageSource,
			"frt_ms":            inv.FRTMs,
			"latency_ms":        inv.DurationMs,
			"duration_ms":       inv.DurationMs,
			"finish_reason":     inv.FinishReason,
			"error_brief":       inv.ErrorBrief,
			"error_message":     inv.ErrorBrief,
			"billing_pid":       inv.BillingRulePID,
			"billing_rule_pid":  inv.BillingRulePID,
			"forward_eid":       inv.ForwardRuleEID,
			"forward_rule_eid":  inv.ForwardRuleEID,
			"created_at":        inv.CreatedAt,
		}
		if inv.UserID != nil {
			u := userMap[*inv.UserID]
			entry["user_id"] = strconv.FormatUint(*inv.UserID, 10)
			entry["user_uid"] = cmp.Or(strings.TrimSpace(u.UID), strconv.FormatUint(*inv.UserID, 10))
			entry["user_nickname"] = cmp.Or(u.DisplayName, u.Email)
			if isAdmin {
				entry["user_admin_remark"] = u.AdminRemark
			}
		}
		if isAdmin {
			ch := chanMap[inv.ChannelID]
			entry["org_id"] = inv.OrgID
			entry["channel_id"] = inv.ChannelID
			entry["channel_name"] = cmp.Or(ch.Name, inv.Provider)
			entry["sub_channel_name"] = cmp.Or(ch.Name, inv.Provider)
			if inv.ChannelID > 0 {
				entry["channel_group_aid"] = cmp.Or(strings.TrimSpace(ch.GroupAID), "A"+strconv.FormatUint(inv.ChannelID, 10))
			}
			entry["provider"] = inv.Provider
			if showCostRatio {
				entry["upstream_cost_ratio"] = inv.UpstreamCostRatio
			}
			entry["upstream_request_id"] = inv.UpstreamRequestID
		}
		out = append(out, entry)
	}
	return out
}

func buildInvocationUsageFallbackJSON(inv invocation.Invocation) string {
	if inv.PromptTokens == 0 && inv.CompletionTokens == 0 && inv.CachedTokens == 0 && inv.ReasoningTokens == 0 &&
		inv.Status != invocation.StatusSuccess && (inv.StatusCode == 0 || inv.StatusCode >= http.StatusBadRequest) {
		return ""
	}
	payload := map[string]any{
		"prompt_tokens":     inv.PromptTokens,
		"completion_tokens": inv.CompletionTokens,
		"total_tokens":      inv.PromptTokens + inv.CompletionTokens,
	}
	if inv.CachedTokens > 0 {
		payload["prompt_tokens_details"] = map[string]any{"cached_tokens": inv.CachedTokens}
	}
	if inv.ReasoningTokens > 0 {
		payload["completion_tokens_details"] = map[string]any{"reasoning_tokens": inv.ReasoningTokens}
	}
	b, err := json.Marshal(map[string]any{"usage": payload})
	if err != nil {
		return ""
	}
	return string(b)
}

func buildTaskUsageMap(t task.Task) map[string]any {
	if t.ActualTokens > 0 {
		return map[string]any{
			"prompt_tokens":     int64(0),
			"completion_tokens": t.ActualTokens,
			"total_tokens":      t.ActualTokens,
		}
	}
	if t.Status == task.StatusSucceeded {
		return map[string]any{
			"prompt_tokens":     int64(0),
			"completion_tokens": int64(0),
			"total_tokens":      int64(0),
		}
	}
	if t.EstTokens > 0 {
		return map[string]any{
			"prompt_tokens":     int64(0),
			"completion_tokens": int64(0),
			"total_tokens":      int64(0),
			"estimated_tokens":  t.EstTokens,
		}
	}
	return nil
}

func buildTaskUsageFallbackJSON(t task.Task) string {
	u := buildTaskUsageMap(t)
	if u == nil {
		return ""
	}
	b, err := json.Marshal(map[string]any{"usage": u})
	if err != nil {
		return ""
	}
	return string(b)
}

func (s *Server) v1LogDetail(c *gin.Context) {
	var callerOrgID uint64
	if cl, ok := optionalClaims(c); ok {
		callerOrgID = cl.OrgID
	}
	id, ok := parseUintIDParam(c, "id")
	if !ok {
		return
	}
	rank := identity.RoleRank(s.callerRole(c))
	isStaff := rank >= identity.RoleRank(identity.PlatRoleSupport)
	if !isStaff && callerOrgID == 0 {
		fail(c, http.StatusUnauthorized, "session required")
		return
	}
	detail, found := s.readLogDetail(c, id, callerOrgID, rank)
	if !found {
		fail(c, http.StatusNotFound, "log not found")
		return
	}
	inv := detail.Invocation
	if isStaff {
		s.writeAudit(c, "invocation_detail_read", strconv.FormatUint(inv.ID, 10), "viewed log metadata "+inv.RequestID)
	}
	rows := s.formatInvocationRowsForV1(c, []invocation.Invocation{inv}, isStaff)
	out := rows[0]
	out["client_ip"] = inv.ClientIP
	out["user_agent"] = inv.UserAgent
	out["upstream_error_code"] = inv.UpstreamErrorCode
	out["is_archived"] = detail.archived
	if detail.ArchivedAt != nil {
		out["archived_at"] = detail.ArchivedAt
	}
	if isStaff && inv.UpstreamURL != "" {
		out["upstream_url"] = inv.UpstreamURL
	}
	if inv.RequestContent != "" {
		out["request_content"] = inv.RequestContent
	}
	if inv.BillingDetail != "" {
		out["billing_detail"] = inv.BillingDetail
	}
	if inv.UpstreamReqContent != "" {
		out["upstream_req_content"] = inv.UpstreamReqContent
	}
	respContent := inv.ResponseContent
	isSuperAdmin := rank >= identity.RoleRank(identity.PlatRoleSuperadmin)
	fallbackUsage := buildInvocationUsageFallbackJSON(inv)
	usageContent := invocation.ExtractUsageJSON(respContent, false)
	if usageContent == "" {
		usageContent = fallbackUsage
	}
	if usageContent != "" {
		out["usage_content"] = usageContent
	}
	if isSuperAdmin {
		if strings.TrimSpace(respContent) != "" {
			out["response_content"] = invocation.EnsureUsageInJSON(respContent, fallbackUsage)
		} else if fallbackUsage != "" {
			out["response_content"] = fallbackUsage
		}
	} else {
		if usageContent != "" {
			out["response_content"] = usageContent
		} else {
			delete(out, "response_content")
		}
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) v1ExportLogs(c *gin.Context) {
	claims := mustClaims(c)
	isAdmin := s.callerIsAdmin(c) && !strings.EqualFold(strings.TrimSpace(c.Query("scope")), "self")
	var rows []invocation.Invocation
	if err := s.applyV1LogFilters(c, isAdmin, claims.OrgID).
		Select("created_at, request_id, model, status_code, duration_ms, prompt_tokens, completion_tokens, cost_usd").
		Order("created_at DESC, id DESC").Limit(5000).Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "export logs failed")
		return
	}

	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="logs.csv"`)
	w := csv.NewWriter(c.Writer)
	_ = w.Write([]string{"time", "log_id", "model", "status_code", "latency_ms", "prompt_tokens", "completion_tokens", "cost_usd"})
	for _, r := range rows {
		_ = w.Write([]string{
			r.CreatedAt.UTC().Format(time.RFC3339), csvSafe(r.RequestID), csvSafe(r.Model),
			strconv.Itoa(r.StatusCode), strconv.Itoa(r.DurationMs),
			strconv.FormatInt(r.PromptTokens, 10), strconv.FormatInt(r.CompletionTokens, 10), r.CostUSD.String(),
		})
	}
	w.Flush()
}

func (s *Server) formatV1TaskRow(t task.Task, isAdmin bool) gin.H {
	rows := s.formatV1TaskRows(s.db, []task.Task{t}, isAdmin)
	if len(rows) > 0 {
		return rows[0]
	}
	return gin.H{}
}

func (s *Server) formatV1TaskRows(db *gorm.DB, rows []task.Task, isAdmin bool) []gin.H {
	keyMap := map[uint64]identity.APIKey{}
	chanMap := map[uint64]relay.Channel{}
	userMap := map[uint64]identity.User{}
	if len(rows) > 0 && db != nil {
		keyIDs := make([]uint64, 0, len(rows))
		userIDs := make([]uint64, 0, len(rows))
		chanIDs := make([]uint64, 0, len(rows))
		for _, r := range rows {
			if r.APIKeyID > 0 {
				keyIDs = append(keyIDs, r.APIKeyID)
			}
			if r.UserID != nil && *r.UserID > 0 {
				userIDs = append(userIDs, *r.UserID)
			}
			if isAdmin && r.ChannelID > 0 {
				chanIDs = append(chanIDs, r.ChannelID)
			}
		}
		if len(keyIDs) > 0 {
			var ks []identity.APIKey
			_ = db.Select("id, name, prefix, kid, group_name, high_availability").Where("id IN ?", keyIDs).Find(&ks).Error
			for _, k := range ks {
				keyMap[k.ID] = k
			}
		}
		if len(userIDs) > 0 {
			var us []identity.User
			_ = db.Select("id, uid, email, display_name, admin_remark").Where("id IN ?", userIDs).Find(&us).Error
			for _, u := range us {
				userMap[u.ID] = u
			}
		}
		if isAdmin && len(chanIDs) > 0 {
			var chs []relay.Channel
			_ = db.Select("id, name, provider, group_aid").Where("id IN ?", chanIDs).Find(&chs).Error
			for _, ch := range chs {
				chanMap[ch.ID] = ch
			}
		}
	}

	out := make([]gin.H, 0, len(rows))
	for _, t := range rows {
		durMs := 0
		if t.FinishedAt != nil {
			durMs = max(0, int(t.FinishedAt.Sub(t.SubmittedAt).Milliseconds()))
		}
		previews := []string{}
		if strings.TrimSpace(t.ResultURL) != "" {
			previews = []string{t.ResultURL}
		}
		statusCode := 0
		switch t.Status {
		case task.StatusSucceeded:
			statusCode = http.StatusOK
		case task.StatusFailed:
			statusCode = http.StatusInternalServerError
		case task.StatusCancelled, "canceled":
			statusCode = 499
		}
		respMap := gin.H{
			"status":     t.Status,
			"task_id":    t.TaskID,
			"result_url": t.ResultURL,
			"error":      t.FailReason,
		}
		if u := buildTaskUsageMap(t); u != nil {
			respMap["usage"] = u
		}
		respPayload, _ := json.Marshal(respMap)
		k := keyMap[t.APIKeyID]
		isCompleted := t.FinishedAt != nil
		hasVideo := strings.TrimSpace(t.ResultURL) != ""
		billingPresent := t.CostUSD.IsPositive() || t.BillingDetail != "" || t.BillingRulePID != ""
		billingFailed := t.Status == task.StatusSucceeded && t.CostUSD.IsZero() && !t.PricePerCallUSD.IsPositive() && t.ActualTokens > 0
		modality := strings.TrimSpace(t.Modality)
		if modality == "" {
			modality = "video"
			switch t.Provider {
			case "suno":
				modality = "audio"
			case "midjourney":
				modality = "image"
			}
		}
		actionType := modalityToCN(modality)
		entry := gin.H{
			"record_source":     "task",
			"row_key":           "task:" + strconv.FormatUint(t.ID, 10),
			"id":                t.ID,
			"log_id":            t.TaskID,
			"task_id":           t.TaskID,
			"api_key_id":        t.APIKeyID,
			"token_name":        k.Name,
			"token_kid":         cmp.Or(strings.TrimSpace(k.KID), k.Prefix),
			"token_ha":          int(k.HighAvailability),
			"is_ha":             int(k.HighAvailability),
			"user_group":        cmp.Or(strings.TrimSpace(t.GroupName), strings.TrimSpace(k.GroupName), "default"),
			"model":             t.Model,
			"endpoint":          protocolToEndpoint(t.Provider, modality),
			"action_type":       actionType,
			"status":            t.Status,
			"status_code":       statusCode,
			"is_completed":      isCompleted,
			"billing_present":   billingPresent,
			"billing_failed":    billingFailed,
			"has_video":         hasVideo,
			"fail_reason":       t.FailReason,
			"error_message":     t.FailReason,
			"response_content":  string(respPayload),
			"result_url":        t.ResultURL,
			"preview_urls":      previews,
			"prompt_tokens":     t.EstTokens,
			"completion_tokens": t.ActualTokens,
			"est_tokens":        t.EstTokens,
			"actual_tokens":     t.ActualTokens,
			"hold_amount_usd":   t.HoldAmountUSD,
			"cost":              decFloat(t.CostUSD),
			"cost_usd":          t.CostUSD,
			"billing_frozen":    !isCompleted && t.HoldAmountUSD.IsPositive(),
			"billing_pid":       t.BillingRulePID,
			"billing_rule_pid":  t.BillingRulePID,
			"forward_eid":       t.ForwardRuleEID,
			"forward_rule_eid":  t.ForwardRuleEID,
			"billing_detail":    t.BillingDetail,
			"features_json":     t.FeaturesJSON,
			"time_multiplier":   t.TimeMultiplier,
			"latency_ms":        durMs,
			"duration_ms":       durMs,
			"submitted_at":      t.SubmittedAt,
			"started_at":        t.StartedAt,
			"finished_at":       t.FinishedAt,
			"created_at":        t.SubmittedAt,
		}
		if t.UserID != nil {
			u := userMap[*t.UserID]
			entry["user_id"] = strconv.FormatUint(*t.UserID, 10)
			entry["user_uid"] = cmp.Or(strings.TrimSpace(u.UID), strconv.FormatUint(*t.UserID, 10))
			if u.ID > 0 {
				entry["user_nickname"] = cmp.Or(u.DisplayName, u.Email)
				if isAdmin && strings.TrimSpace(u.AdminRemark) != "" {
					entry["user_remark"] = u.AdminRemark
				}
			}
		}
		if isAdmin {
			chName := t.Provider
			chGroupAID := ""
			if ch, ok := chanMap[t.ChannelID]; ok {
				if strings.TrimSpace(ch.Name) != "" {
					chName = ch.Name
				}
				chGroupAID = strings.TrimSpace(ch.GroupAID)
			}
			if t.ChannelID > 0 {
				entry["channel_group_aid"] = cmp.Or(chGroupAID, "A"+strconv.FormatUint(t.ChannelID, 10))
			}
			entry["org_id"] = t.OrgID
			entry["channel_id"] = t.ChannelID
			entry["channel_name"] = chName
			entry["provider"] = t.Provider
			entry["upstream_task_id"] = t.UpstreamTaskID
			entry["upstream_request_id"] = t.UpstreamTaskID
		}
		out = append(out, entry)
	}
	return out
}

func (s *Server) applyV1TaskInvocationFilters(c *gin.Context, isAdmin bool, orgID uint64) *gorm.DB {
	// Task history has its own merge with the tasks table.
	source := logListSource(c, isAdmin)
	if source == personalLogList {
		source = hotLogList
	}
	q := s.applyV1LogFiltersBase(c, isAdmin, orgID, source, true)
	st := strings.ToLower(strings.TrimSpace(c.Query("status")))
	switch st {
	case "":
		q = q.Where("(status = ? OR status_code = ?)", invocation.StatusSuccess, http.StatusOK)
	case "cancelled", "canceled":
		q = q.Where("status_code = ?", 499)
	}
	if tid := strings.TrimSpace(c.Query("task_id")); tid != "" {
		pat := "%" + escapeSQLLike(strings.ToLower(tid)) + "%"
		q = q.Where(`LOWER(request_id) LIKE ? ESCAPE '\' OR LOWER(upstream_request_id) LIKE ? ESCAPE '\'`, pat, pat)
	}
	// Exclude invocation rows already represented by an async tasks row.
	if source == archivedLogList {
		q = q.Where("NOT EXISTS (SELECT 1 FROM tasks tk WHERE tk.task_id = logs_archive.request_id)")
	} else {
		q = q.Where("NOT EXISTS (SELECT 1 FROM tasks tk WHERE tk.task_id = logs.request_id)")
	}
	return q
}

func extractHTTPURLsFromJSON(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	var root any
	if json.Unmarshal([]byte(trimmed), &root) != nil {
		return []string{}
	}
	if m, ok := root.(map[string]any); ok {
		if _, hasS1 := m["stage1"]; hasS1 {
			if s2, hasS2 := m["stage2"]; hasS2 && s2 != nil {
				root = s2
			}
		}
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, 4)
	var walk func(v any)
	walk = func(v any) {
		if len(out) >= 12 {
			return
		}
		switch x := v.(type) {
		case string:
			if u := invocation.DiagnosticURL(strings.TrimSpace(x)); u != "" {
				if _, dup := seen[u]; !dup {
					seen[u] = struct{}{}
					out = append(out, u)
				}
			}
		case []any:
			for _, item := range x {
				walk(item)
			}
		case map[string]any:
			for _, item := range x {
				walk(item)
			}
		}
	}
	walk(root)
	return out
}

func (s *Server) formatInvocationRowsForTaskLogs(c *gin.Context, rows []invocation.Invocation, isStaff bool) []gin.H {
	base := s.formatInvocationRowsForV1(c, rows, isStaff)
	for i, inv := range rows {
		entry := base[i]
		entry["record_source"] = "invocation"
		entry["row_key"] = "inv:" + strconv.FormatUint(inv.ID, 10)
		entry["task_id"] = ""
		entry["is_completed"] = inv.Status != "processing" && inv.Status != "pending"
		entry["billing_present"] = inv.CostUSD.IsPositive() || inv.BillingRulePID != ""
		entry["billing_failed"] = inv.Status != invocation.StatusSuccess && inv.StatusCode >= 400
		entry["billing_frozen"] = false
		entry["preview_urls"] = []string{}
	}
	return base
}

type mergedTaskLogItem struct {
	inv *invocation.Invocation
	row gin.H
}

type historyKey struct {
	ID     uint64
	Origin int
}

// The 5,000-row CSV cap must not limit navigation. Sort only IDs and
// timestamps from both already scoped queries, then hydrate at most one
// page. Origin is a stable tie breaker for matching IDs across tables.
func (s *Server) taskLogPage(c *gin.Context, tasks, logs *gorm.DB, offset, size int, staff bool) ([]mergedTaskLogItem, error) {
	var keys []historyKey
	err := s.readOnly().WithContext(c.Request.Context()).
		Table("(? UNION ALL ?) AS history",
			tasks.Session(&gorm.Session{}).Select("id, submitted_at AS event_at, 0 AS origin"),
			logs.Session(&gorm.Session{}).Select("id, created_at AS event_at, 1 AS origin")).
		Select("id, origin").Order("event_at DESC, id DESC, origin ASC").
		Offset(offset).Limit(size).Scan(&keys).Error
	if err != nil {
		return nil, err
	}

	var taskIDs, logIDs []uint64
	for _, key := range keys {
		if key.Origin == 0 {
			taskIDs = append(taskIDs, key.ID)
		} else {
			logIDs = append(logIDs, key.ID)
		}
	}
	byKey := make(map[historyKey]mergedTaskLogItem, len(keys))
	if len(taskIDs) > 0 {
		var rows []task.Task
		if err := tasks.Where("id IN ?", taskIDs).Find(&rows).Error; err != nil {
			return nil, err
		}
		formatted := s.formatV1TaskRows(s.readOnly().WithContext(c.Request.Context()), rows, staff)
		for i, r := range rows {
			byKey[historyKey{ID: r.ID}] = mergedTaskLogItem{row: formatted[i]}
		}
	}
	if len(logIDs) > 0 {
		var rows []invocation.Invocation
		if err := logs.Where("id IN ?", logIDs).Find(&rows).Error; err != nil {
			return nil, err
		}
		formatted := s.formatInvocationRowsForTaskLogs(c, rows, staff)
		for i, r := range rows {
			byKey[historyKey{ID: r.ID, Origin: 1}] = mergedTaskLogItem{row: formatted[i], inv: &rows[i]}
		}
	}
	page := make([]mergedTaskLogItem, 0, len(keys))
	for _, key := range keys {
		if item, ok := byKey[key]; ok {
			page = append(page, item)
		}
	}
	return page, nil
}

func (s *Server) v1ListTaskLogs(c *gin.Context) {
	var callerOrgID uint64
	if cl, ok := optionalClaims(c); ok {
		callerOrgID = cl.OrgID
	}
	rank := identity.RoleRank(s.callerRole(c))
	if strings.EqualFold(c.Query("scope"), "self") {
		rank = 0
	}
	isStaff := rank >= identity.RoleRank(identity.PlatRoleSupport)
	if !isStaff && callerOrgID == 0 {
		fail(c, http.StatusUnauthorized, "session required")
		return
	}

	page, _ := strconv.Atoi(cmp.Or(c.Query("page"), "1"))
	page = max(1, page)
	pageSize, _ := strconv.Atoi(cmp.Or(c.Query("per_page"), c.Query("page_size"), "20"))
	pageSize = min(100, max(1, pageSize))

	taskQ := s.applyV1TaskFilters(c, isStaff, callerOrgID)
	var taskTotal int64
	if err := taskQ.Count(&taskTotal).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query task logs failed")
		return
	}
	invQ := s.applyV1TaskInvocationFilters(c, isStaff, callerOrgID)
	var invTotal int64
	if err := invQ.Count(&invTotal).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query task logs failed")
		return
	}
	total := taskTotal + invTotal
	out := make([]gin.H, 0, pageSize)
	if total > 0 && int64(page-1) <= (total-1)/int64(pageSize) {
		merged, err := s.taskLogPage(c, taskQ, invQ, (page-1)*pageSize, pageSize, isStaff)
		if err != nil {
			fail(c, http.StatusInternalServerError, "query task logs failed")
			return
		}
		s.attachLegacyPreviews(c, merged, rank)
		for _, item := range merged {
			out = append(out, item.row)
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"data":          out,
		"total":         total,
		"page":          page,
		"per_page":      pageSize,
		"allow_details": true,
	})
}

func (s *Server) applyV1TaskFilters(c *gin.Context, isAdmin bool, orgID uint64) *gorm.DB {
	ctx := c.Request.Context()
	rdb := s.readOnly().WithContext(ctx)
	q := rdb.Model(&task.Task{})
	if !isAdmin {
		q = q.Where("org_id = ?", orgID)
	} else if rawOrg := strings.TrimSpace(c.Query("org_id")); rawOrg != "" {
		if parsed, err := strconv.ParseUint(rawOrg, 10, 64); err == nil {
			q = q.Where("org_id = ?", parsed)
		}
	}
	if isAdmin {
		if uidRaw := strings.TrimSpace(c.Query("user_id")); uidRaw != "" {
			uIDs, oIDs := s.resolveFilterUserTargets(ctx, uidRaw)
			switch {
			case len(uIDs) > 0 && len(oIDs) > 0:
				q = q.Where("(user_id IN ? OR (user_id IS NULL AND org_id IN ?))", uIDs, oIDs)
			case len(uIDs) > 0:
				q = q.Where("user_id IN ?", uIDs)
			default:
				q = q.Where("1 = 0")
			}
		}
	}
	if ug := strings.TrimSpace(cmp.Or(c.Query("user_group"), c.Query("group_name"))); ug != "" {
		q = applyUserGroupFilter(q, ug)
	}
	if m := strings.TrimSpace(c.Query("model")); m != "" {
		q = q.Where(`LOWER(model) LIKE ? ESCAPE '\'`, "%"+escapeSQLLike(strings.ToLower(m))+"%")
	}
	if tid := strings.TrimSpace(cmp.Or(c.Query("task_id"), c.Query("log_id"))); tid != "" {
		pat := "%" + escapeSQLLike(strings.ToLower(tid)) + "%"
		q = q.Where(`LOWER(task_id) LIKE ? ESCAPE '\' OR LOWER(upstream_task_id) LIKE ? ESCAPE '\'`, pat, pat)
	}
	if st := strings.TrimSpace(c.Query("status")); st != "" {
		switch strings.ToLower(st) {
		case "pending", "processing":
			q = q.Where("status IN ?", []string{task.StatusQueued, task.StatusRunning})
		case "success", "succeeded":
			q = q.Where("status = ?", task.StatusSucceeded)
		case "fail", "failed", "error":
			q = q.Where("status = ?", task.StatusFailed)
		case "cancelled", "canceled":
			q = q.Where("status = ?", task.StatusCancelled)
		default:
			q = q.Where("status = ?", st)
		}
	}
	if at := strings.TrimSpace(c.Query("action_type")); at != "" {
		switch mapTkeActionToModality(at) {
		case "vision":
			q = q.Where("(modality IN ? OR (modality = '' AND provider <> ?))", []string{"image", "video"}, "suno")
		case "video":
			q = q.Where("(modality = ? OR (modality = '' AND provider NOT IN ?))", "video", []string{"suno", "midjourney"})
		case "image":
			q = q.Where("(modality = ? OR (modality = '' AND provider = ?))", "image", "midjourney")
		case "audio":
			q = q.Where("(modality IN ? OR (modality = '' AND provider = ?))", []string{"audio", "music"}, "suno")
		case "chat":
			q = q.Where("modality = ?", "chat")
		case "embedding":
			q = q.Where("modality IN ?", []string{"embedding", "embeddings"})
		case "rerank":
			q = q.Where("modality = ?", "rerank")
		case "other":
			q = q.Where("(modality NOT IN ? OR (modality = '' AND provider = ?))", []string{"", "chat", "image", "video"}, "suno")
		default:
			q = q.Where("1 = 0")
		}
	}
	if tkid := strings.TrimSpace(c.Query("token_kid")); tkid != "" {
		var keyIDs []uint64
		pat := "%" + escapeSQLLike(strings.ToLower(tkid)) + "%"
		kq := rdb.Model(&identity.APIKey{}).Where(`LOWER(kid) LIKE ? ESCAPE '\' OR LOWER(prefix) LIKE ? ESCAPE '\'`, pat, pat)
		if !isAdmin {
			kq = kq.Where("org_id = ?", orgID)
		}
		_ = kq.Pluck("id", &keyIDs).Error
		if len(keyIDs) == 0 {
			q = q.Where("1 = 0")
		} else {
			q = q.Where("api_key_id IN ?", keyIDs)
		}
	}
	loc := s.requestLocation(c)
	if startUTC, ok := parseV1TimeBound(c.Query("start_date"), false, loc); ok {
		q = q.Where("submitted_at >= ?", startUTC)
	}
	if endUTC, ok := parseV1TimeBound(c.Query("end_date"), true, loc); ok {
		q = q.Where("submitted_at < ?", endUTC)
	}
	if kw := strings.TrimSpace(cmp.Or(c.Query("search_keyword"), c.Query("q"))); kw != "" {
		pat := "%" + escapeSQLLike(strings.ToLower(kw)) + "%"
		keyIDs, chanIDs, cfgIDs := s.collectKeywordRelatedIDs(ctx, isAdmin, orgID, kw)
		clauses := []string{
			`LOWER(task_id) LIKE ? ESCAPE '\'`,
			`LOWER(upstream_task_id) LIKE ? ESCAPE '\'`,
			`LOWER(model) LIKE ? ESCAPE '\'`,
		}
		args := []any{pat, pat, pat}
		if len(keyIDs) > 0 {
			clauses = append(clauses, "api_key_id IN ?")
			args = append(args, keyIDs)
		}
		if len(chanIDs) > 0 {
			clauses = append(clauses, "channel_id IN ?")
			args = append(args, chanIDs)
		}
		if len(cfgIDs) > 0 {
			clauses = append(clauses, "channel_config_id IN ?")
			args = append(args, cfgIDs)
		}
		q = q.Where("("+strings.Join(clauses, " OR ")+")", args...)
	}
	return q
}

func (s *Server) v1TaskLogDetail(c *gin.Context) {
	var callerOrgID uint64
	if cl, ok := optionalClaims(c); ok {
		callerOrgID = cl.OrgID
	}
	rank := identity.RoleRank(s.callerRole(c))
	isStaff := rank >= identity.RoleRank(identity.PlatRoleSupport)
	if !isStaff && callerOrgID == 0 {
		fail(c, http.StatusUnauthorized, "session required")
		return
	}
	ref := strings.TrimSpace(c.Param("id"))
	q := s.db.WithContext(c.Request.Context()).Where("task_id = ?", ref)
	if !isStaff {
		q = q.Where("org_id = ?", callerOrgID)
	}
	var t task.Task
	err := q.First(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if numID, perr := strconv.ParseUint(ref, 10, 64); perr == nil && numID > 0 {
			qNum := s.db.WithContext(c.Request.Context()).Where("id = ?", numID)
			if !isStaff {
				qNum = qNum.Where("org_id = ?", callerOrgID)
			}
			err = qNum.First(&t).Error
		}
	}
	if err != nil {
		fail(c, http.StatusNotFound, "task not found")
		return
	}
	isSuperAdmin := rank >= identity.RoleRank(identity.PlatRoleSuperadmin)
	out := s.formatV1TaskRow(t, isStaff)
	fbUsage := buildTaskUsageFallbackJSON(t)
	rawContentResp := ""
	if content := s.readLegacyTaskContent(c, &t, rank); content.InvocationID != 0 {
		if content.RequestContent != "" {
			out["request_content"] = content.RequestContent
		}
		if content.ResponseContent != "" {
			rawContentResp = content.ResponseContent
			out["response_content"] = invocation.EnsureUsageInJSON(content.ResponseContent, fbUsage)
			if urls := extractHTTPURLsFromJSON(content.ResponseContent); len(urls) > 0 {
				existing, _ := out["preview_urls"].([]string)
				seen := make(map[string]struct{}, len(existing)+len(urls))
				merged := make([]string, 0, len(existing)+len(urls))
				for _, u := range existing {
					if u != "" {
						if _, ok := seen[u]; !ok {
							seen[u] = struct{}{}
							merged = append(merged, u)
						}
					}
				}
				for _, u := range urls {
					if _, ok := seen[u]; !ok {
						seen[u] = struct{}{}
						merged = append(merged, u)
					}
				}
				out["preview_urls"] = merged
			}
		}
		if content.BillingDetail != "" && (t.BillingDetail == "" || len(content.BillingDetail) > len(t.BillingDetail)) {
			out["billing_detail"] = content.BillingDetail
		}
	}
	usageSource := rawContentResp
	if strings.TrimSpace(usageSource) == "" {
		usageSource, _ = out["response_content"].(string)
	}
	usageContent := invocation.ExtractUsageJSON(usageSource, false)
	if usageContent == "" {
		usageContent = fbUsage
	}
	if usageContent != "" {
		out["usage_content"] = usageContent
	}
	if isSuperAdmin {
		if strings.TrimSpace(rawContentResp) != "" {
			out["response_content"] = invocation.EnsureUsageInJSON(rawContentResp, fbUsage)
		} else if existingResp, _ := out["response_content"].(string); strings.TrimSpace(existingResp) == "" && fbUsage != "" {
			out["response_content"] = fbUsage
		}
	} else {
		if usageContent != "" {
			out["response_content"] = usageContent
		} else {
			delete(out, "response_content")
		}
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) v1SyncTaskLog(c *gin.Context) {
	if s.taskService == nil {
		fail(c, http.StatusServiceUnavailable, "task service unavailable")
		return
	}
	claims := mustClaims(c)
	isAdmin := s.callerIsAdmin(c)
	t, err := s.taskService.SyncTask(c.Request.Context(), claims.OrgID, c.Param("id"), isAdmin)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "sync task failed")
		return
	}
	if isAdmin {
		s.writeAudit(c, "task_sync", t.TaskID, "synced task")
	}
	c.JSON(http.StatusOK, gin.H{"message": "task synced", "task": s.formatV1TaskRow(*t, isAdmin)})
}

func (s *Server) v1CancelTaskLog(c *gin.Context) {
	if s.taskService == nil {
		fail(c, http.StatusServiceUnavailable, "task service unavailable")
		return
	}
	claims := mustClaims(c)
	isAdmin := s.callerIsAdmin(c)
	t, err := s.taskService.CancelTask(c.Request.Context(), claims.OrgID, c.Param("id"), isAdmin)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "task not found")
		return
	}
	if errors.Is(err, task.ErrTaskNotCancellable) {
		fail(c, http.StatusConflict, "task cannot be cancelled in current state")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "cancel task failed")
		return
	}
	message := "task cancellation requested"
	if t.Status == task.StatusCancelled {
		message = "task cancelled and hold refunded"
	}
	if isAdmin {
		s.writeAudit(c, "task_cancel", t.TaskID, message)
	}
	c.JSON(http.StatusOK, gin.H{"message": message, "task": s.formatV1TaskRow(*t, isAdmin)})
}

func (s *Server) v1ExportTaskLogs(c *gin.Context) {
	claims := mustClaims(c)
	isAdmin := s.callerIsAdmin(c) && !strings.EqualFold(c.Query("scope"), "self")
	type exportItem struct {
		rowID  uint64
		ts     time.Time
		id     string
		model  string
		status string
		est    int64
		actual int64
		cost   string
	}
	items := make([]exportItem, 0, 256)
	var taskRows []task.Task
	if err := s.applyV1TaskFilters(c, isAdmin, claims.OrgID).
		Select("id, submitted_at, task_id, model, status, est_tokens, actual_tokens, cost_usd").Order("submitted_at DESC, id DESC").Limit(5000).Find(&taskRows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "export task logs failed")
		return
	}
	for _, r := range taskRows {
		items = append(items, exportItem{
			rowID: r.ID, ts: r.SubmittedAt, id: r.TaskID, model: r.Model, status: r.Status,
			est: r.EstTokens, actual: r.ActualTokens, cost: r.CostUSD.String(),
		})
	}
	var invRows []invocation.Invocation
	if err := s.applyV1TaskInvocationFilters(c, isAdmin, claims.OrgID).
		Select("id, created_at, request_id, model, status, prompt_tokens, completion_tokens, cost_usd").Order("created_at DESC, id DESC").Limit(5000).Find(&invRows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "export task logs failed")
		return
	}
	for _, r := range invRows {
		items = append(items, exportItem{
			rowID: r.ID, ts: r.CreatedAt, id: r.RequestID, model: r.Model, status: r.Status,
			est: r.PromptTokens, actual: r.CompletionTokens, cost: r.CostUSD.String(),
		})
	}
	slices.SortStableFunc(items, func(a, b exportItem) int {
		if order := b.ts.Compare(a.ts); order != 0 {
			return order
		}
		return cmp.Compare(b.rowID, a.rowID)
	})
	if len(items) > 5000 {
		items = items[:5000]
	}

	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="task_logs.csv"`)
	w := csv.NewWriter(c.Writer)
	_ = w.Write([]string{"submitted_at", "task_id", "model", "status", "est_tokens", "actual_tokens", "cost_usd"})
	for _, r := range items {
		_ = w.Write([]string{
			r.ts.UTC().Format(time.RFC3339), csvSafe(r.id), csvSafe(r.model), csvSafe(r.status),
			strconv.FormatInt(r.est, 10), strconv.FormatInt(r.actual, 10), r.cost,
		})
	}
	w.Flush()
}

func decFloat(d decimal.Decimal) float64 {
	v, _ := d.Float64()
	return v
}

func mapTkeActionToModality(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "聊天", "chat":
		return "chat"
	case "图片", "image":
		return "image"
	case "视频", "video":
		return "video"
	case "视觉", "vision":
		return "vision"
	case "音频", "audio":
		return "audio"
	case "向量", "embedding":
		return "embedding"
	case "排序", "rerank":
		return "rerank"
	case "其它", "其他", "other":
		return "other"
	default:
		return ""
	}
}

func modalityToCN(m string) string {
	switch m {
	case "image":
		return "图片"
	case "video":
		return "视频"
	case "audio", "audio_speech", "audio_transcription", "music":
		return "音频"
	case "embedding", "embeddings":
		return "向量"
	case "rerank":
		return "排序"
	default:
		return "聊天"
	}
}

func protocolToEndpoint(proto, modality string) string {
	switch proto {
	case "anthropic":
		return "/v1/messages"
	case "gemini":
		return "/v1beta/models"
	case "responses":
		return "/v1/responses"
	case "volcengine_ark_audio":
		return "/api/v3/contents/generations"
	case "volcengine_audio_gen":
		return "/api/v3/tts/create"
	case "ark", "volcengine":
		return "/api/v3/contents/generations/tasks"
	}
	switch modality {
	case "image":
		return "/v1/images/generations"
	case "video":
		return "/v1/video/generations"
	case "audio", "audio_speech":
		return "/v1/audio/speech"
	case "audio_transcription":
		return "/v1/audio/transcriptions"
	case "embedding", "embeddings":
		return "/v1/embeddings"
	case "rerank":
		return "/v1/rerank"
	default:
		return "/v1/chat/completions"
	}
}
