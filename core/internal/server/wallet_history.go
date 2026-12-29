package server

import (
	"math"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Keep the legacy aliases without exposing the provider's session reference.
func walletOrder(order TopupOrder) gin.H {
	return gin.H{
		"id": order.ID, "order_no": order.OrderNo, "org_id": order.OrgID,
		"provider": order.Provider, "method": order.Provider,
		"amount": order.AmountUSD, "amount_usd": order.AmountUSD,
		"pay_amount": order.PayAmount, "pay_currency": order.PayCurrency,
		"status": order.Status, "trade_no": order.TradeNo,
		"created_at": order.CreatedAt, "paid_at": order.PaidAt,
	}
}

func (s *Server) v1UserRechargeRecords(c *gin.Context) {
	page, errPage := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, errSize := strconv.Atoi(c.DefaultQuery("page_size", "100"))
	focus, provider := c.Query("focus_order"), c.Query("provider")
	status := c.Query("status")
	states := map[string]int8{"pending": topupPending, "paid": topupPaid, "failed": topupFailed, "expired": topupExpired}
	code, known := states[status]
	start, hasStart, end, hasEnd := s.parseFinanceTimeRange(c)
	if errPage != nil || errSize != nil || page < 1 || size < 1 || size > 100 || page > math.MaxInt/size ||
		(status != "" && !known) || len(focus) > 128 || len(provider) > 64 ||
		(c.Query("start_date") != "" && !hasStart) || (c.Query("end_date") != "" && !hasEnd) ||
		(hasStart && hasEnd && !start.Before(end)) {
		fail(c, http.StatusBadRequest, "invalid order filter or page")
		return
	}

	// The callback may have just committed. Use the primary and derive every
	// query, including the focused order and the filter choices, from this scope.
	org := s.db.WithContext(c.Request.Context()).Model(&TopupOrder{}).
		Where("org_id = ?", mustClaims(c).OrgID).Session(&gorm.Session{})
	q := org
	if provider != "" {
		q = q.Where("provider = ?", provider)
	}
	if status != "" {
		q = q.Where("status = ?", code)
	}
	if hasStart {
		q = q.Where("created_at >= ?", start.Unix())
	}
	if hasEnd {
		q = q.Where("created_at < ?", end.Unix())
	}
	q = q.Session(&gorm.Session{})
	var rows []TopupOrder
	if err := q.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query recharge records failed")
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, walletOrder(row))
	}
	if !c.Request.URL.Query().Has("page") && !c.Request.URL.Query().Has("page_size") && focus == "" {
		// Older clients expect at most 100 rows and the number of returned rows.
		c.JSON(http.StatusOK, gin.H{"data": items, "total": len(items)})
		return
	}

	var total int64
	providers, statuses := []string{}, []int{}
	if q.Count(&total).Error != nil ||
		org.Distinct("provider").Order("provider").Pluck("provider", &providers).Error != nil ||
		org.Distinct("status").Order("status").Pluck("status", &statuses).Error != nil {
		fail(c, http.StatusInternalServerError, "query recharge totals failed")
		return
	}
	out := gin.H{"data": items, "total": total, "page": page, "page_size": size, "providers": providers, "statuses": statuses}
	if focus != "" {
		var order TopupOrder
		result := org.Where("order_no = ?", focus).Limit(1).Find(&order)
		if result.Error != nil {
			fail(c, http.StatusInternalServerError, "query order failed")
			return
		}
		if result.RowsAffected == 1 {
			out["focused"] = walletOrder(order)
		}
	}
	c.JSON(http.StatusOK, out)
}
