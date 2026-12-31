package relay

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
)

// operationRoutes narrows the already-authorized set before even the pricing
// selector runs. Keep the original parent weight, route view and child
// identities. An empty result is different from an unsupported operation.
func (s *routeSnapshot) operationRoutes(key *identity.APIKey, model string, accepts func(*Channel) bool) (view *routeSnapshot, hadRoutes bool) {
	cursor := newRouteCursor(nil, key, s, model, nil, nil, "", nil, 0)
	if len(cursor.tiers) == 0 {
		return nil, false
	}
	out := *s
	out.byGroupModel = make(map[routeGroupModelKey][]*routedCandidate)
	out.autoByModel = make(map[string][]*routedCandidate)
	out.byokByOrg = make(map[uint64][]*Channel)
	for _, tier := range cursor.tiers {
		for _, c := range tier {
			candidate := c
			if len(c.ch.subTargets) == 0 {
				if !accepts(c.ch) {
					continue
				}
			} else {
				narrowed := *c.ch
				narrowed.subTargets = nil
				for _, sub := range c.ch.subTargets {
					if target := hydrateSubTarget(c.ch, sub, c); target != nil && accepts(target) {
						narrowed.subTargets = append(narrowed.subTargets, sub)
					}
				}
				if len(narrowed.subTargets) == 0 {
					continue
				}
				cp := *c
				cp.ch = &narrowed
				candidate = &cp
			}
			if candidate.ch.OwnerOrgID != 0 {
				out.byokByOrg[key.OrgID] = append(out.byokByOrg[key.OrgID], candidate.ch)
			} else {
				k := routeGroupModelKey{candidate.groupName, model}
				out.byGroupModel[k] = append(out.byGroupModel[k], candidate)
				out.autoByModel[model] = append(out.autoByModel[model], candidate)
			}
		}
	}
	if len(out.autoByModel) == 0 && len(out.byokByOrg) == 0 {
		return nil, true
	}
	return &out, true
}

// The admission check must match the image meter. A precharge is never
// evidence that an output can actually be billed on this channel.
func (r *Relay) imagePriced(ch *Channel, model string, hosted *hostedImage, raw map[string]any) bool {
	if ch == nil || ch.routeView == nil {
		return false
	}
	_, rule := r.resolveBillingRuleForChannel(ch, model)
	if rule == nil {
		price := ch.routeView.catalog.prices[model]
		return price != nil && price.ImageUSD.IsPositive()
	}
	if raw == nil {
		return rule.HasImageRate()
	}
	if !AllowsDashScopeImagePrice(rule, nil) {
		return false
	}
	// Check the unrounded rate. A low per-image price may round down
	// individually but yield a billable amount for the entire batch.
	features := extractImageFeaturesFromMap(hosted.pricingInput(raw, rule), 1)
	cost, _ := pricing.ComputeCostRaw(rule, pricing.UsageTokens{}, decimal.NewFromInt(1), features)
	return cost.IsPositive()
}

type modeDemand struct {
	model      string
	mode       RelayMode
	embedding  *embeddingRequest
	operation  *nativeOperation
	image      *hostedImage
	imageInput map[string]any
	// Validate the resolved route before selecting rates, freezing funds
	// or consuming a dispatch attempt. A lower priority route may qualify.
	check func(ch *Channel, upstream, target string) *relayInputError
}

func (r *Relay) pinMode(c *gin.Context, key *identity.APIKey, finish func(string, int, string), demand modeDemand) *routeSnapshot {
	s := r.pinInbound(c, finish)
	if s == nil {
		return nil
	}
	ctx, path := c.Request.Context(), c.Request.URL.Path
	category := inferInboundCategory(path)
	if demand.mode == ModeImagesEdits || demand.mode == ModeImagesVariations {
		category = "图片"
	}
	var configFailure bool
	var parameterError string
	view, hadRoutes := s.operationRoutes(key, demand.model, func(ch *Channel) bool {
		if usesOperationExtension(c, ch) || !AllowsVendor(ctx, ch.Provider) {
			return false
		}
		upstream := r.ResolveUpstreamModel(ch, demand.model)
		if op := demand.operation; op != nil {
			return op.allowed(ch, key.OrgID, upstream)
		}
		fwd, err := r.resolveForwardRuleForChannel(ctx, ch, demand.model, category, path)
		if err != nil {
			configFailure = true
			return false
		}
		switch demand.mode {
		case ModeImagesGenerations, ModeImagesEdits, ModeImagesVariations:
			raw := demand.imageInput
			native := path == DashScopeMultimodal && VendorFamily(ctx) == "alibaba"
			if native {
				raw = dashScopeSyncPricing(raw)
			}
			if !r.imagePriced(ch, demand.model, demand.image, raw) {
				parameterError = "pricing unavailable: image requests require an image rate"
				return false
			}
			if demand.image != nil {
				return demand.image.accepts(ch, upstream, fwd)
			}
			if native {
				return AllowsDashScopeRoute(path, fwd)
			}
		}
		// A native image transform names the wire dialect, not a channel
		// provider. The vendor filter above already constrained the latter.
		if VendorFamily(ctx) == "doubao" && demand.mode == ModeImagesGenerations && fwd != nil {
			return !fwd.IsCascade && fwd.UpstreamPath == "/api/v3/images/generations" &&
				(fwd.AuthType == "" || fwd.AuthType == forward.AuthBearer) &&
				(fwd.TargetType == "volcengine_image" || fwd.TargetType == "" || fwd.TargetType == "openai")
		}
		if fwd != nil && fwd.TargetType != "" && fwd.TargetType != "openai" && !AllowsVendor(ctx, fwd.TargetType) {
			return false
		}
		if fwd == nil || fwd.UpstreamPath == "" {
			if _, err := modeUpstreamSpec(ch, demand.mode, upstream); err != nil {
				if err != modeUnsupportedErr(demand.mode) {
					configFailure = true
				}
				return false
			}
		}
		if demand.check != nil {
			target := ""
			if fwd != nil {
				target = strings.ToLower(strings.TrimSpace(fwd.TargetType))
			}
			if problem := demand.check(ch, upstream, target); problem != nil {
				parameterError = problem.message
				return false
			}
		}
		if req := demand.embedding; req != nil {
			grant := mediaCapabilityFor(ch, key.OrgID, upstream, "retrieval-v1", "embeddings", req.kind, req.Encoding)
			if problem := req.checkGrant(grant); problem != nil {
				parameterError = problem.message
				return false
			}
		}
		return true
	})
	if view != nil {
		c.Request = c.Request.WithContext(context.WithValue(ctx, routeContextKey{r}, view))
		return view
	}
	status, code, message := invocation.StatusNoChannel, http.StatusServiceUnavailable, "no upstream available for this model"
	if hadRoutes && !configFailure && demand.operation == nil {
		status, code, message = invocation.StatusUpstreamError, http.StatusBadRequest, "provider does not support "+string(demand.mode)
		if parameterError != "" {
			message = parameterError
		}
	}
	if finish != nil {
		finish(status, code, message)
	}
	relayErr(c, code, message)
	return nil
}
