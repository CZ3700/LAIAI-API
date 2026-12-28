package relay

import (
	"net/http"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/shopspring/decimal"
)

func TestE06DispatchRouteRetainsLastAdmittedFields(t *testing.T) {
	for _, local := range []bool{false, true} {
		// After a real upstream attempt an ineligible retry can inherit 429
		// without a new quota rejection. Don't infer its source from HTTP alone.
		sent := invocation.Invocation{
			Attempts: 1, ChannelID: 12, ChannelConfigID: 13, Provider: "first", GroupName: "old", ForwardRuleEID: "applied",
			UpstreamCostRatio: decimal.NewFromInt(2), UpstreamErrorCode: "rate_limit",
		}
		route := dispatchedRoute(&sent)
		route.limited = local
		row := sent
		row.ChannelID, row.ChannelConfigID, row.Provider = 23, 24, "backup"
		row.GroupName, row.ForwardRuleEID, row.UpstreamCostRatio = "other", "pending", decimal.NewFromInt(3)
		status, brief := route.rejection(&row, http.StatusTooManyRequests)
		if status != invocation.StatusUpstreamError || strings.HasPrefix(brief, "local ") != local ||
			row.ChannelID != sent.ChannelID || row.ChannelConfigID != sent.ChannelConfigID || row.Provider != sent.Provider ||
			row.GroupName != sent.GroupName || row.ForwardRuleEID != sent.ForwardRuleEID || !row.UpstreamCostRatio.Equal(sent.UpstreamCostRatio) ||
			row.UpstreamErrorCode != sent.UpstreamErrorCode || row.Attempts != 1 {
			t.Fatalf("limited=%v route=%d/%d status=%s brief=%q", local, row.ChannelID, row.ChannelConfigID, status, brief)
		}
	}
}
