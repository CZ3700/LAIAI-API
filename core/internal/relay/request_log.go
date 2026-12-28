package relay

import (
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/shopspring/decimal"
)

// requestLog is owned by the request goroutine. Mark ownership transferred
// before passing the row to the asynchronous recorder. A deferred rejection
// must never inspect or change a row that the recorder already owns.
type requestLog struct {
	r     *Relay
	c     *gin.Context
	key   *identity.APIKey
	inv   *invocation.Invocation
	start time.Time
	done  bool
}

func (r *Relay) authenticatedLog(c *gin.Context, key *identity.APIKey, modality, protocol string, media bool, start time.Time) *requestLog {
	inv := &invocation.Invocation{OrgID: key.OrgID, UserID: key.UserID, APIKeyID: key.ID, RequestID: requestID(c, media), Modality: modality, Protocol: protocol}
	setClientMeta(inv, c)
	c.Header("X-Request-Id", inv.RequestID)
	return &requestLog{r: r, c: c, key: key, inv: inv, start: start}
}

func (l *requestLog) finish(status string, code int, brief string) {
	if l.done {
		return
	}
	l.done = true
	inv := l.inv
	delivery := l.r.finishForward(l.c, inv, status, code)
	// Retrieval results have already been validated and metered. Keep
	// the upstream outcome intact, but don't log a failed write as success.
	if status == invocation.StatusSuccess && (delivery == "failed" || delivery == "canceled") &&
		(inv.Modality == invocation.ModalityEmbeddings || inv.Modality == invocation.ModalityRerank) {
		status, code, brief = invocation.StatusUpstreamError, 499, "client disconnected"
	}
	inv.Status, inv.StatusCode, inv.ErrorBrief = status, code, brief
	inv.DurationMs = int(l.r.Now().Sub(l.start).Milliseconds())
	l.r.prepareInvocation(l.c.Request.Context(), l.key, inv)
	l.r.recordInvocation(inv)
}

// Account for an unavailable sink at the same ownership boundary as a
// normal enqueue. Authentication failures have no aggregate to lose.
func (r *Relay) recordInvocation(inv *invocation.Invocation) {
	if r.Rec == nil {
		r.metrics.missingLogs.Add(1)
		return
	}
	r.Rec.Record(inv)
}

// Only authenticated HTTP failures that have not already settled. Do not
// write the original payload, query, vendor details or authentication data.
func (l *requestLog) rejected() {
	if l.done {
		return
	}
	code := l.c.Writer.Status()
	if code < 400 {
		return
	}
	inv := l.inv
	if len(inv.Model) > 255 || !utf8.ValidString(inv.Model) || strings.IndexFunc(inv.Model, unicode.IsControl) >= 0 {
		inv.Model = ""
	}
	status, brief := rejectionRecord(inv, code)
	l.finish(status, code, brief)
}

// Preserve the upstream category for a real attempt. A local admission
// failure carries neither a supplier failure nor an upstream retry signal.
func rejectionRecord(inv *invocation.Invocation, code int) (string, string) {
	if code == http.StatusTooManyRequests && inv.Attempts == 0 && inv.UpstreamErrorCode == "" {
		return invocation.StatusNoChannel, "local capacity or rate limit"
	}
	if code == http.StatusPaymentRequired && inv.Attempts == 0 {
		return invocation.StatusInsufficientBalance, "request rejected"
	}
	return invocation.StatusUpstreamError, "request rejected"
}

// Candidate selection and request construction update the draft log before
// admission. A refusal must not attach the last untried candidate to a log.
type dispatchAttribution struct {
	channel, config       uint64
	provider, group, rule string
	ratio                 decimal.Decimal
	local                 bool
}

func dispatchedRoute(inv *invocation.Invocation) dispatchAttribution {
	return dispatchAttribution{
		channel: inv.ChannelID, config: inv.ChannelConfigID, provider: inv.Provider,
		group: inv.GroupName, rule: inv.ForwardRuleEID, ratio: inv.UpstreamCostRatio,
	}
}

func (d dispatchAttribution) rejection(inv *invocation.Invocation, code int) (string, string) {
	if code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable {
		inv.ChannelID, inv.ChannelConfigID, inv.Provider = d.channel, d.config, d.provider
		inv.GroupName, inv.ForwardRuleEID, inv.UpstreamCostRatio = d.group, d.rule, d.ratio
		if inv.Attempts == 0 {
			if code == http.StatusServiceUnavailable {
				return invocation.StatusNoChannel, "local route unavailable"
			}
			return rejectionRecord(inv, code)
		}
		if d.local {
			if code == http.StatusServiceUnavailable {
				return invocation.StatusUpstreamError, "local route unavailable after upstream attempt"
			}
			return invocation.StatusUpstreamError, "local capacity or rate limit after upstream attempt"
		}
	}
	return invocation.StatusUpstreamError, fmt.Sprintf("upstream status %d after %d attempts", code, inv.Attempts)
}
