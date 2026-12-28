package invocation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DailySyncTracker prevents duplicate automatic daily stats runs on the same local date.
type DailySyncTracker struct {
	lastYMD atomic.Int32
}

var defaultDailyTracker DailySyncTracker

func localYMD(t time.Time) int32 {
	return int32(t.Year()*10000 + int(t.Month())*100 + t.Day())
}

// SyncDailyStatsAt runs an idempotent 3-day rolling usage rollup up through today in loc.
func SyncDailyStatsAt(ctx context.Context, db *gorm.DB, loc *time.Location, now time.Time, force bool, tracker *DailySyncTracker) (int64, error) {
	if db == nil {
		return 0, nil
	}
	if tracker == nil {
		tracker = &defaultDailyTracker
	}
	loc = resolveSyncLoc(loc)
	localNow := now.In(loc)
	todayNum := localYMD(localNow)
	if !force && tracker.lastYMD.Load() == todayNum {
		return 0, nil
	}
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	start := today.AddDate(0, 0, -3)
	end := today.AddDate(0, 0, 1)
	rows, err := SyncDailyStatsRange(ctx, db, loc, start, end)
	if err != nil {
		return rows, err
	}
	tracker.lastYMD.Store(todayNum)
	return rows, nil
}

// BackfillDailyStatsOnStartup backfills missing historical days in usage_daily_stats once on leader startup.
func BackfillDailyStatsOnStartup(ctx context.Context, db *gorm.DB, loc *time.Location, now time.Time) (int64, error) {
	if db == nil {
		return 0, nil
	}
	loc = resolveSyncLoc(loc)
	localNow := now.In(loc)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	yesterday := today.AddDate(0, 0, -1)

	var latest UsageDailyStat
	err := db.WithContext(ctx).Order("stat_date DESC").Limit(1).Take(&latest).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		if isMissingDailyStatsTable(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("invocation: query latest stat_date: %w", err)
	}

	var startDay time.Time
	if err == nil && latest.StatDate != "" {
		if latest.StatDate >= yesterday.Format("2006-01-02") {
			return 0, nil
		}
		parsed, perr := time.ParseInLocation("2006-01-02", latest.StatDate, loc)
		if perr == nil {
			startDay = parsed.AddDate(0, 0, -1)
		}
	}
	if startDay.IsZero() {
		earliest, hasMin, merr := earliestInvocationTime(ctx, db)
		if merr != nil || !hasMin {
			return 0, merr
		}
		el := earliest.In(loc)
		startDay = time.Date(el.Year(), el.Month(), el.Day(), 0, 0, 0, 0, loc)
	}
	return SyncDailyStatsRange(ctx, db, loc, startDay, today.AddDate(0, 0, 1))
}

// ManualSyncUsageStats parses optional YYYY-MM-DD start/end bounds and recalculates daily rollups.
func ManualSyncUsageStats(ctx context.Context, db *gorm.DB, loc *time.Location, now time.Time, startStr, endStr string) (int64, error) {
	loc = resolveSyncLoc(loc)
	localNow := now.In(loc)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	start := today.AddDate(0, 0, -30)
	end := today
	if s := parseSyncDay(startStr, loc); !s.IsZero() {
		start = s
	}
	if e := parseSyncDay(endStr, loc); !e.IsZero() {
		end = e
	}
	if end.Before(start) {
		end = start
	}
	return SyncDailyStatsRange(ctx, db, loc, start, end.AddDate(0, 0, 1))
}

// SyncDailyStatsRange recomputes per-day rollups idempotently for local calendar days [startDay, endDay).
func SyncDailyStatsRange(ctx context.Context, db *gorm.DB, loc *time.Location, startDay, endDay time.Time) (int64, error) {
	if db == nil {
		return 0, nil
	}
	loc = resolveSyncLoc(loc)
	start := time.Date(startDay.In(loc).Year(), startDay.In(loc).Month(), startDay.In(loc).Day(), 0, 0, 0, 0, loc)
	end := time.Date(endDay.In(loc).Year(), endDay.In(loc).Month(), endDay.In(loc).Day(), 0, 0, 0, 0, loc)
	if !start.Before(end) {
		return 0, nil
	}

	var totalUpserted int64
	for cur := start; cur.Before(end); cur = cur.AddDate(0, 0, 1) {
		if ctx.Err() != nil {
			return totalUpserted, ctx.Err()
		}
		dayEnd := cur.AddDate(0, 0, 1)
		n, err := syncSingleDayStats(ctx, db, cur, cur.UTC(), dayEnd.UTC())
		if err != nil {
			return totalUpserted, err
		}
		totalUpserted += n
		if dayEnd.Before(end) {
			if err := sleepWithContext(ctx, 20*time.Millisecond); err != nil {
				return totalUpserted, err
			}
		}
	}
	return totalUpserted, nil
}

func syncSingleDayStats(ctx context.Context, db *gorm.DB, localDay time.Time, startUTC, endUTC time.Time) (int64, error) {
	type aggRow struct {
		OrgID            uint64          `gorm:"column:org_id"`
		UserID           uint64          `gorm:"column:user_id"`
		Model            string          `gorm:"column:model"`
		APIKeyID         uint64          `gorm:"column:api_key_id"`
		ChannelID        uint64          `gorm:"column:channel_id"`
		Modality         string          `gorm:"column:modality"`
		ActionType       string          `gorm:"column:action_type"`
		RequestCount     int64           `gorm:"column:request_count"`
		SuccessCount     int64           `gorm:"column:success_count"`
		PromptTokens     int64           `gorm:"column:prompt_tokens"`
		CompletionTokens int64           `gorm:"column:completion_tokens"`
		CachedTokens     int64           `gorm:"column:cached_tokens"`
		ReasoningTokens  int64           `gorm:"column:reasoning_tokens"`
		CostUSD          decimal.Decimal `gorm:"column:cost_usd"`
	}
	var aggs []aggRow
	err := WithArchive(db.WithContext(ctx)).
		Select(`org_id, COALESCE(user_id, 0) AS user_id, model, api_key_id, channel_id, modality, action_type,
			COUNT(*) AS request_count,
			SUM(CASE WHEN status = ? THEN 1 ELSE 0 END) AS success_count,
			COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens,
			COALESCE(SUM(completion_tokens), 0) AS completion_tokens,
			COALESCE(SUM(cached_tokens), 0) AS cached_tokens,
			COALESCE(SUM(reasoning_tokens), 0) AS reasoning_tokens,
			COALESCE(SUM(cost_usd), 0) AS cost_usd`, StatusSuccess).
		// Background Responses enter the rollup exactly once at settlement.
		Where("created_at >= ? AND created_at < ? AND status <> 'pending'", startUTC, endUTC).
		Group("org_id, COALESCE(user_id, 0), model, api_key_id, channel_id, modality, action_type").
		Scan(&aggs).Error
	if err != nil {
		return 0, fmt.Errorf("invocation: aggregate day %s: %w", localDay.Format("2006-01-02"), err)
	}
	if len(aggs) == 0 {
		return 0, nil
	}
	statDate := localDay.Format("2006-01-02")
	merged := make(map[dailyStatKey]*UsageDailyStat, len(aggs))
	nowTS := time.Now().UTC()
	for _, r := range aggs {
		act := ActionTypeFor(r.Modality, r.ActionType)
		key := dailyStatKey{
			date:       statDate,
			orgID:      r.OrgID,
			userID:     r.UserID,
			model:      r.Model,
			apiKeyID:   r.APIKeyID,
			channelID:  r.ChannelID,
			actionType: act,
		}
		failCnt := max(int64(0), r.RequestCount-r.SuccessCount)
		totTok := r.PromptTokens + r.CompletionTokens
		if cur, ok := merged[key]; ok {
			cur.RequestCount += r.RequestCount
			cur.SuccessCount += r.SuccessCount
			cur.FailCount += failCnt
			cur.PromptTokens += r.PromptTokens
			cur.CompletionTokens += r.CompletionTokens
			cur.CachedTokens += r.CachedTokens
			cur.ReasoningTokens += r.ReasoningTokens
			cur.TotalTokens += totTok
			cur.CostUSD = cur.CostUSD.Add(r.CostUSD)
		} else {
			merged[key] = &UsageDailyStat{
				StatDate:         statDate,
				OrgID:            r.OrgID,
				UserID:           r.UserID,
				Model:            r.Model,
				APIKeyID:         r.APIKeyID,
				ChannelID:        r.ChannelID,
				ActionType:       act,
				RequestCount:     r.RequestCount,
				SuccessCount:     r.SuccessCount,
				FailCount:        failCnt,
				PromptTokens:     r.PromptTokens,
				CompletionTokens: r.CompletionTokens,
				CachedTokens:     r.CachedTokens,
				ReasoningTokens:  r.ReasoningTokens,
				TotalTokens:      totTok,
				CostUSD:          r.CostUSD,
				CreatedAt:        nowTS,
			}
		}
	}
	var written int64
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Use the writer's key order. New keys arriving after this read are
		// never deleted. A concurrent insert for the same key aborts the
		// transaction instead of overwriting a delta we did not inspect.
		var previous []UsageDailyStat
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("stat_date = ?", statDate).
			Order("org_id, user_id, model, api_key_id, channel_id, action_type").
			Find(&previous).Error; err != nil {
			return err
		}
		ids := retainIncomplete(previous, merged)
		if len(merged) == 0 {
			return nil
		}
		for batch := range slices.Chunk(ids, 500) {
			res := tx.Where("stat_date = ? AND id IN ?", statDate, batch).Delete(&UsageDailyStat{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != int64(len(batch)) {
				return errors.New("daily rollup changed during reconciliation")
			}
		}
		stats := sortDailyStatMap(merged)
		if err := tx.CreateInBatches(&stats, 500).Error; err != nil {
			return err
		}
		written = int64(len(stats))
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("invocation: sync replace day %s: %w", statDate, err)
	}
	return written, nil
}

func earliestInvocationTime(ctx context.Context, db *gorm.DB) (time.Time, bool, error) {
	var first Invocation
	err := WithArchive(db.WithContext(ctx)).Select("created_at").Order("created_at ASC, id ASC").Limit(1).Take(&first).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("invocation: query earliest invocation: %w", err)
	}
	return first.CreatedAt.UTC(), true, nil
}

func parseSyncDay(raw string, loc *time.Location) time.Time {
	v := cmp.Or(raw, "")
	if len(v) > 10 {
		v = v[:10]
	}
	t, err := time.ParseInLocation("2006-01-02", v, loc)
	if err != nil {
		return time.Time{}
	}
	return t
}

func resolveSyncLoc(loc *time.Location) *time.Location {
	if loc != nil {
		return loc
	}
	l, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return l
}
