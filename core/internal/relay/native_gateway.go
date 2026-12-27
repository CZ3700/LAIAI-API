package relay

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// The public model owns the price and quota; only the selected account's
// model is placed on the wire. No operation here registers a new tariff.
func (r *Relay) serveNativeOperation(c *gin.Context, key *identity.APIKey, op *nativeOperation) {
	start := time.Now()
	ctx := c.Request.Context()
	inv := &invocation.Invocation{RequestID: requestID(c, false), OrgID: key.OrgID, UserID: key.UserID, APIKeyID: key.ID, Model: op.model, Protocol: op.protocol, Modality: op.name, IsStream: op.stream}
	setClientMeta(inv, c)
	finish := func(status string, code int, brief string) {
		r.finishForward(c, inv, status, code)
		inv.Status, inv.StatusCode, inv.ErrorBrief = status, code, brief
		inv.DurationMs = int(time.Since(start).Milliseconds())
		if r.Rec != nil {
			r.Rec.Record(inv)
		}
	}
	fail := func(code int, text string) {
		status := invocation.StatusUpstreamError
		if code == 402 {
			status = invocation.StatusInsufficientBalance
		}
		finish(status, code, text)
		if !c.Writer.Written() && ctx.Err() == nil {
			relayErr(c, code, text)
		}
	}
	binding, rule := r.peekHoldBillingRule(ctx, key, op.model)
	group := r.prepareGroupRatio(key, inv, op.model)
	factor := decimal.NewFromInt(1)
	var price *ModelPrice
	var reserve decimal.Decimal
	if rule != nil {
		if rule.BillingType != pricing.BillingTypeRequests && (op.perCall || rule.BillingType != pricing.BillingTypeTokens) {
			fail(400, "operation price unavailable")
			return
		}
		inv.BillingRulePID = rule.PID
		factor = pricing.ResolveTimeMultiplierAt(rule, r.Now(), cstZone)
		reserve = computeBillingRuleHold(binding, rule, op.estimated, op.output, group, factor, "")
	} else {
		var err error
		price, err = r.routePrice(ctx, op.model)
		if err != nil || price == nil || op.perCall && !price.PerCallUSD.IsPositive() {
			fail(400, "operation price unavailable")
			return
		}
		reserve = price.ChatCost(op.estimated, 0, op.output).Mul(group)
	}
	reserve = reserve.Round(8)
	if !reserve.IsPositive() {
		fail(400, "operation price unavailable")
		return
	}
	var hold *ledger.Hold
	err := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var e error
		hold, _, e = ledger.CreateHoldSharded(tx, key.OrgID, ledger.AccountUserCredit, inv.RequestID, ledger.HoldInput{
			IdempotencyKey: "op:" + inv.RequestID, Amount: reserve, RefType: "usage", RefID: op.model,
		})
		return e
	})
	if err != nil {
		if errors.Is(err, ledger.ErrInsufficientBalance) {
			fail(402, "insufficient balance")
		} else {
			fail(500, "reservation unavailable")
		}
		return
	}
	if !r.reserveKeyQuota(key, reserve) {
		r.release(hold.ID)
		fail(402, "key quota exhausted")
		return
	}
	settled := false
	defer func() {
		if !settled {
			r.releaseKeyQuotaReservation(key, reserve)
		}
	}()
	defer closeForward(c)
	opts := forwardOpts{dispatchClass: "interactive", key: key, hold: hold, model: op.model, policy: resolveRoutePolicy(c, key), modality: op.name, logLabel: op.name, boundInput: op.estimated}
	if op.stream {
		opts.dispatchClass = "long"
		opts.attemptTimeout = r.streamMaxDuration
	}
	opts.eligible = func(ch *Channel) bool {
		if !op.allowed(ch, key.OrgID, r.ResolveUpstreamModel(ch, op.model)) {
			return false
		}
		_, winner, p, _ := r.settleBillingContext(ch, op.model, rule, factor, price, nil)
		if winner != nil {
			return winner.BillingType == pricing.BillingTypeRequests || !op.perCall && winner.BillingType == pricing.BillingTypeTokens
		}
		return p != nil && (!op.perCall || p.PerCallUSD.IsPositive())
	}
	opts.build = func(ctx context.Context, ch *Channel, cred string) (*http.Request, error) {
		mapped := r.ResolveUpstreamModel(ch, op.model)
		c.Set(respModelKey, op.model)
		c.Set(respUpstreamModelKey, mapped)
		return op.build(ctx, ch, cred, mapped)
	}
	resp, ch, aborted := r.forwardWithFailover(c, inv, finish, opts)
	if aborted {
		return
	}
	u, bytes, data, err := r.nativeReply(c, ch, op, resp, start)
	if err != nil && !u.completed {
		r.release(hold.ID)
		if ctx.Err() != nil || errors.Is(err, errClientDelivery) {
			fail(499, "client disconnected")
		} else {
			fail(502, "invalid upstream result")
		}
		return
	}
	inv.UsageSource = invocation.UsageSourceUpstream
	if !u.Present || u.missingInput {
		u.PromptTokens = op.estimated
		inv.UsageSource = invocation.UsageSourceEstimated
	}
	if !u.Present || u.missingOutput {
		u.CompletionTokens = (bytes + 3) / 4
		if bytes > 0 {
			inv.UsageSource = invocation.UsageSourceEstimated
		}
	}
	byok := r.byokFactor(ch, key.OrgID)
	binding, rule, price, factor = r.settleBillingContext(ch, op.model, rule, factor, price, inv)
	var actual decimal.Decimal
	if rule != nil {
		actual, _ = computeBillingRuleActual(binding, rule, u, 0, 0, 0, group, byok, factor, "")
	} else {
		actual = price.ChatCost(u.PromptTokens, u.Cached(), u.CompletionTokens).Mul(group).Mul(byok)
	}
	actual = actual.Round(8)
	inv.CostUSD, inv.PromptTokens, inv.CachedTokens, inv.CompletionTokens, inv.FinishReason = actual, u.PromptTokens, u.Cached(), u.CompletionTokens, u.FinishReason
	feeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	err = r.DB.WithContext(feeCtx).Transaction(func(tx *gorm.DB) error {
		_, err := ledger.SettleHoldExact(tx, hold.ID, actual, "usage", op.model, op.name)
		return err
	})
	// An uncertain settlement keeps its reservation for reconciliation.
	settled = true
	if err != nil {
		r.Log.Error("operation settlement pending", "request", inv.RequestID, "hold", hold.ID)
		fail(500, "settlement pending")
		return
	}
	r.settleKeyQuota(feeCtx, key, reserve, actual)
	if !op.stream {
		c.Data(http.StatusOK, "application/json", data)
	}
	finish(invocation.StatusSuccess, http.StatusOK, "")
}
