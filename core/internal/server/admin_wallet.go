package server

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type walletJournalEntry struct {
	ID        uint64
	Kind      string
	Delta     decimal.Decimal
	RefType   string
	RefID     string
	Reason    string
	CreatedAt time.Time
}

func walletEntries(query *gorm.DB, offset, size int) ([]gin.H, error) {
	var rows []walletJournalEntry
	if err := query.Select("j.id, j.kind, j.delta, j.ref_type, j.ref_id, j.reason, j.created_at").
		Order("j.id DESC").Offset(offset).Limit(size).Scan(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]gin.H, 0, len(rows))
	for _, jr := range rows {
		items = append(items, gin.H{
			"id": jr.ID, "order_no": jr.RefID, "ref_type": jr.RefType,
			"recharge_type": mapLedgerKindToRechargeType(jr.Kind, jr.RefType, jr.Delta),
			"amount":        jr.Delta.InexactFloat64(), "created_at": jr.CreatedAt.UTC().Format(time.RFC3339),
			"remark": jr.Reason,
		})
	}
	return items, nil
}

// An omitted tab preserves the original three-list response. The selected tab
// may request a smaller page without limiting the statistics for any list.
func (s *Server) adminGetUserWalletDetails(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	tab := c.Query("tab")
	page, e1 := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, e2 := strconv.Atoi(c.DefaultQuery("page_size", "200"))
	if e1 != nil || e2 != nil || size < 1 || size > 200 || page < 1 || page > math.MaxInt/size ||
		(tab != "" && tab != "system" && tab != "gift" && tab != "commission") {
		fail(c, http.StatusBadRequest, "invalid wallet page or tab")
		return
	}
	ctx := c.Request.Context()
	row, err := s.queryAdminUserRowByID(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "query user failed")
		return
	}

	start, hasStart, end, hasEnd := s.parseFinanceTimeRange(c)
	inPeriod := func(q *gorm.DB, column string) *gorm.DB {
		if hasStart {
			q = q.Where(column+" >= ?", start)
		}
		if hasEnd {
			q = q.Where(column+" < ?", end)
		}
		return q
	}
	// Use the same source as queryAdminUserRowByID, even immediately after
	// adjusting a balance. The platform ledger (org_id=0) never belongs to a user.
	db := s.db.WithContext(ctx)
	credit := db.Table("ledger_journal j").Joins("JOIN ledger_accounts a ON a.id = j.account_id").
		Where("a.org_id = ? AND a.org_id > 0", row.OrgID)
	journal := inPeriod(credit, "j.created_at").Session(&gorm.Session{})
	system := journal.Where("a.type = ? AND j.kind IN ('credit','grant','debit') AND COALESCE(j.ref_type,'') NOT IN ?",
		ledger.AccountUserCredit, append([]string{"video", "task", "rebalance"}, giftLedgerRefTypes...)).Session(&gorm.Session{})
	gift := journal.Where("a.type = ? AND j.ref_type IN ?", ledger.AccountUserCredit, giftLedgerRefTypes).Session(&gorm.Session{})
	commission := journal.Where("a.type = ?", ledger.AccountUserCommission).Session(&gorm.Session{})

	var sys struct {
		Total    int64
		Recharge decimal.Decimal
	}
	var promo struct {
		Total            int64
		Gift, Redemption decimal.Decimal
	}
	var comm struct {
		Total                      int64
		Earned, Transfer, Clawback decimal.Decimal
	}
	var spend decimal.Decimal
	history := invocation.WithArchive(db).Where("org_id = ? AND org_id > 0", row.OrgID)
	if system.Select(`COUNT(*) AS total,
            COALESCE(SUM(CASE WHEN COALESCE(j.ref_type,'') NOT IN ('ark_video_consume','ark_video_refund') THEN j.delta ELSE 0 END),0) AS recharge`).Scan(&sys).Error != nil ||
		gift.Select(`COUNT(*) AS total,COALESCE(SUM(j.delta),0) AS gift,
            COALESCE(SUM(CASE WHEN j.ref_type IN ('redemption','redemption_refund') THEN j.delta ELSE 0 END),0) AS redemption`).Scan(&promo).Error != nil ||
		commission.Select(`COUNT(*) AS total,
            COALESCE(SUM(CASE WHEN j.delta>0 THEN j.delta ELSE 0 END),0) AS earned,
            COALESCE(SUM(CASE WHEN j.delta<0 AND LOWER(COALESCE(j.ref_type,'')) LIKE '%transfer%' THEN -j.delta ELSE 0 END),0) AS transfer,
            COALESCE(SUM(CASE WHEN j.delta<0 AND LOWER(COALESCE(j.ref_type,'')) NOT LIKE '%transfer%' THEN -j.delta ELSE 0 END),0) AS clawback`).Scan(&comm).Error != nil ||
		inPeriod(history, "created_at").Select("COALESCE(SUM(cost_usd),0)").Scan(&spend).Error != nil {
		fail(c, http.StatusInternalServerError, "query wallet totals failed")
		return
	}

	response := gin.H{
		"user": row, "system_total": sys.Total, "gift_total": promo.Total, "commission_total": comm.Total,
		"summary": gin.H{
			"balance":                    row.Balance.InexactFloat64(),
			"commission_balance":         row.CommissionBalance.InexactFloat64(),
			"total_spend":                row.Spend.InexactFloat64(),
			"period_spend":               spend.InexactFloat64(),
			"period_recharge":            sys.Recharge.InexactFloat64(),
			"period_gift":                promo.Gift.InexactFloat64(),
			"total_gift":                 row.GiftReceived.InexactFloat64(),
			"period_redemption":          promo.Redemption.InexactFloat64(),
			"period_admin_gift":          promo.Gift.Sub(promo.Redemption).InexactFloat64(),
			"period_commission_earned":   comm.Earned.InexactFloat64(),
			"period_commission_clawback": comm.Clawback.InexactFloat64(),
			"period_commission_transfer": comm.Transfer.InexactFloat64(),
		},
	}
	for name, query := range map[string]*gorm.DB{"system": system, "gift": gift, "commission": commission} {
		entries := []gin.H{}
		if tab == "" || name == tab {
			entries, err = walletEntries(query, (page-1)*size, size)
			if err != nil {
				fail(c, http.StatusInternalServerError, "query wallet entries failed")
				return
			}
		}
		response[name+"_entries"] = entries
	}
	c.JSON(http.StatusOK, response)
}
