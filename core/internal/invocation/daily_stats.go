package invocation

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// UsageDailyStat stores multi-dimensional daily usage rollups aligned with tkeapi (Option B).
type UsageDailyStat struct {
	ID               uint64          `gorm:"primaryKey;column:id"`
	StatDate         string          `gorm:"column:stat_date"`
	OrgID            uint64          `gorm:"column:org_id"`
	UserID           uint64          `gorm:"column:user_id"`
	Model            string          `gorm:"column:model"`
	APIKeyID         uint64          `gorm:"column:api_key_id"`
	ChannelID        uint64          `gorm:"column:channel_id"`
	ActionType       string          `gorm:"column:action_type"`
	RequestCount     int64           `gorm:"column:request_count"`
	SuccessCount     int64           `gorm:"column:success_count"`
	FailCount        int64           `gorm:"column:fail_count"`
	PromptTokens     int64           `gorm:"column:prompt_tokens"`
	CompletionTokens int64           `gorm:"column:completion_tokens"`
	CachedTokens     int64           `gorm:"column:cached_tokens"`
	ReasoningTokens  int64           `gorm:"column:reasoning_tokens"`
	TotalTokens      int64           `gorm:"column:total_tokens"`
	CostUSD          decimal.Decimal `gorm:"column:cost_usd"`
	CreatedAt        time.Time       `gorm:"column:created_at;autoCreateTime"`
}

func (UsageDailyStat) TableName() string { return "usage_daily_stats" }

// ActionTypeFor maps modality or raw action_type to normalized Chinese labels aligned with tkeapi.
func ActionTypeFor(modality, actionType string) string {
	at := strings.TrimSpace(actionType)
	if at != "" {
		return at
	}
	switch strings.ToLower(strings.TrimSpace(modality)) {
	case "", ModalityChat:
		return "聊天"
	case ModalityImage:
		return "图片"
	case ModalityVideo:
		return "视频"
	case ModalityAudioSpeech, ModalityAudioSTT, ModalityMusic, "audio":
		return "音频"
	case ModalityEmbeddings, "embedding":
		return "向量"
	case ModalityRerank:
		return "排序"
	case ModalityRealtime:
		return "实时"
	default:
		return "其它"
	}
}

type dailyStatKey struct {
	date       string
	orgID      uint64
	userID     uint64
	model      string
	apiKeyID   uint64
	channelID  uint64
	actionType string
}

func foldDailyStatsInto(acc map[dailyStatKey]*UsageDailyStat, batch []*Invocation, loc *time.Location) {
	loc = resolveSyncLoc(loc)
	for _, inv := range batch {
		if inv == nil {
			continue
		}
		ts := inv.CreatedAt
		if ts.IsZero() {
			ts = time.Now().In(loc)
		} else {
			ts = ts.In(loc)
		}
		var uid uint64
		if inv.UserID != nil {
			uid = *inv.UserID
		}
		act := ActionTypeFor(inv.Modality, inv.ActionType)
		key := dailyStatKey{
			date:       ts.Format("2006-01-02"),
			orgID:      inv.OrgID,
			userID:     uid,
			model:      inv.Model,
			apiKeyID:   inv.APIKeyID,
			channelID:  inv.ChannelID,
			actionType: act,
		}
		row, ok := acc[key]
		if !ok {
			row = &UsageDailyStat{
				StatDate:   key.date,
				OrgID:      key.orgID,
				UserID:     key.userID,
				Model:      key.model,
				APIKeyID:   key.apiKeyID,
				ChannelID:  key.channelID,
				ActionType: key.actionType,
				CreatedAt:  time.Now().UTC(),
			}
			acc[key] = row
		}
		row.RequestCount++
		if inv.Status == StatusSuccess {
			row.SuccessCount++
		} else {
			row.FailCount++
		}
		row.PromptTokens += inv.PromptTokens
		row.CompletionTokens += inv.CompletionTokens
		row.CachedTokens += inv.CachedTokens
		row.ReasoningTokens += inv.ReasoningTokens
		row.TotalTokens += inv.PromptTokens + inv.CompletionTokens
		row.CostUSD = row.CostUSD.Add(inv.CostUSD)
	}
}

func sortDailyStatMap(acc map[dailyStatKey]*UsageDailyStat) []UsageDailyStat {
	if len(acc) == 0 {
		return nil
	}
	out := make([]UsageDailyStat, 0, len(acc))
	for _, row := range acc {
		out = append(out, *row)
	}
	slices.SortFunc(out, func(a, b UsageDailyStat) int {
		return cmp.Or(
			cmp.Compare(a.StatDate, b.StatDate),
			cmp.Compare(a.OrgID, b.OrgID),
			cmp.Compare(a.UserID, b.UserID),
			cmp.Compare(a.Model, b.Model),
			cmp.Compare(a.APIKeyID, b.APIKeyID),
			cmp.Compare(a.ChannelID, b.ChannelID),
			cmp.Compare(a.ActionType, b.ActionType),
		)
	})
	return out
}

// AggregateDailyStats folds a batch of logs into sorted 7-dimension daily rollup rows.
func AggregateDailyStats(batch []*Invocation, loc ...*time.Location) []UsageDailyStat {
	if len(batch) == 0 {
		return nil
	}
	var useLoc *time.Location
	if len(loc) > 0 {
		useLoc = loc[0]
	}
	acc := make(map[dailyStatKey]*UsageDailyStat, len(batch))
	foldDailyStatsInto(acc, batch, useLoc)
	return sortDailyStatMap(acc)
}

// UpsertDailyStatRows persists pre-aggregated daily rollup rows atomically.
func UpsertDailyStatRows(db *gorm.DB, rows []UsageDailyStat) error {
	if len(rows) == 0 || db == nil {
		return nil
	}
	err := db.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "stat_date"}, {Name: "org_id"}, {Name: "user_id"},
			{Name: "model"}, {Name: "api_key_id"}, {Name: "channel_id"}, {Name: "action_type"},
		},
		DoUpdates: clause.Assignments(map[string]any{
			"request_count":     gorm.Expr("usage_daily_stats.request_count + excluded.request_count"),
			"success_count":     gorm.Expr("usage_daily_stats.success_count + excluded.success_count"),
			"fail_count":        gorm.Expr("usage_daily_stats.fail_count + excluded.fail_count"),
			"prompt_tokens":     gorm.Expr("usage_daily_stats.prompt_tokens + excluded.prompt_tokens"),
			"completion_tokens": gorm.Expr("usage_daily_stats.completion_tokens + excluded.completion_tokens"),
			"cached_tokens":     gorm.Expr("usage_daily_stats.cached_tokens + excluded.cached_tokens"),
			"reasoning_tokens":  gorm.Expr("usage_daily_stats.reasoning_tokens + excluded.reasoning_tokens"),
			"total_tokens":      gorm.Expr("usage_daily_stats.total_tokens + excluded.total_tokens"),
			"cost_usd":          gorm.Expr("usage_daily_stats.cost_usd + excluded.cost_usd"),
		}),
	}).Create(&rows).Error
	if err != nil {
		return fmt.Errorf("invocation: upsert daily stats: %w", err)
	}
	return nil
}

// UpsertDailyStats accumulates daily rollups atomically across PostgreSQL and SQLite.
func UpsertDailyStats(db *gorm.DB, batch []*Invocation) error {
	return UpsertDailyStatRows(db, AggregateDailyStats(batch))
}

func isMissingDailyStatsTable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "does not exist")
}
