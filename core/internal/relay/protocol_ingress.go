package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
)

// Every dialect enters handleProtocol once. Only conversions may replace the
// normalized payload. Credentials and request IDs never come from the payload.
type protocolEnvelope struct {
	demand                              contextDemand
	cache                               cacheRequirements
	version                             string
	inboundPath                         string
	vendor                              *vendorIngress
	limits                              conversionLimits
	ws                                  *responseTurn
	relay                               *Relay
	requestID                           string
	referenceExpiry                     int64
	parent                              *responseBinding
	target                              responseBinding
	targetProfile                       ProtocolProfile
	operation                           RelayMode
	required                            []protocolRequirement
	decisions                           map[protocolEndpoint]protocolDecision
	policy                              ProtocolPolicy
	snapshot                            *routeSnapshot
	blocks                              []protocolBlock
	previousID                          string
	store, background, prewarm, managed bool
	orgID, keyID                        uint64
	sessionRef                          *extensionReference
	chatInput                           map[string]any
	publicModel                         string
	objects                             []protocolObject
	sensitive, directory                bool
	decode                              func(*gin.Context, []byte) ([]byte, func())
}

func protocolRequestID(c *gin.Context) string {
	if id := c.GetString("relay.request.id"); id != "" {
		return id
	}
	id := requestID(c, false)
	c.Set("relay.request.id", id)
	c.Header("X-Request-Id", id)
	return id
}

func protocolIngressError(c *gin.Context, status int, msg string) {
	switch ingressProtocol(c) {
	case "anthropic":
		anthropicErr(c, status, anthropicErrTypeFor(status), msg)
	case "gemini":
		geminiErr(c, status, geminiGRPCStatusFor(status), msg)
	case "responses":
		responsesErr(c, status, responsesErrTypeFor(status), msg)
	default:
		relayErr(c, status, msg)
	}
}

// The caller takes ownership of buf on success. Both known length and chunked
// requests must pass the same bounded read, including an extra byte at the edge.
func readProtocolBody(c *gin.Context) ([]byte, *bytes.Buffer, bool) {
	protocolRequestID(c)
	var tooLarge *http.MaxBytesError
	b, buf, err := readBodyPooled(c.Request.Body, maxRequestBodySize)
	if errors.As(err, &tooLarge) {
		protocolIngressError(c, http.StatusRequestEntityTooLarge, "request body too large")
		return nil, nil, false
	}
	if err != nil {
		protocolIngressError(c, http.StatusBadRequest, "cannot read request body")
		return nil, nil, false
	}
	return b, buf, true
}

// Private fields used by converters must never be provided by public clients.
// Leave tool schemas, arguments, and vendor-specific content untouched.
func scrubInternalFields(req map[string]any, trustedThinking bool) bool {
	changed := false
	for k := range req {
		if strings.HasPrefix(k, "_") {
			delete(req, k)
			changed = true
		}
	}
	msgs, _ := req["messages"].([]any)
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		for k := range m {
			if strings.HasPrefix(k, "_") && !(trustedThinking && k == "_thinking_blocks") {
				delete(m, k)
				changed = true
			}
		}
	}
	return changed
}

// Each adapter gets an attempt-local tree. Nested overrides or provider SDKs
// mutating slices cannot contaminate a later retry or the original request.
func cloneProtocolValue(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, field := range value {
			out[k] = cloneProtocolValue(field)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = cloneProtocolValue(item)
		}
		return out
	default:
		return v
	}
}

func (r *Relay) planProtocol(c *gin.Context, key *identity.APIKey, e *protocolEnvelope, model string, pref *providerPref) (*routeSnapshot, *protocolProblem) {
	e.inboundPath = c.Request.URL.Path
	if e.ws != nil {
		e.publicModel = model
		if issue := e.ws.validate(e); issue != nil {
			return nil, issue
		}
		snap, err := loadRouteSnapshotWithKeyring(r.DB.WithContext(c.Request.Context()), r.Keyring)
		if err != nil {
			return nil, bindingUnavailable()
		}
		e.snapshot = snap
	}
	if e.snapshot == nil {
		snap, err := r.requestRoute(c.Request.Context())
		if err != nil {
			return nil, &protocolProblem{503, "service_unavailable", "", "upstream configuration unavailable"}
		}
		e.snapshot = snap
	}
	e.publicModel = model
	if issue := r.planContinuation(c.Request.Context(), key, e, model); issue != nil {
		return nil, issue
	}
	if session := strings.TrimSpace(c.GetHeader("X-Session-Id")); session != "" && e.sessionRef == nil {
		ref, err := r.Extensions.activeReference(c.Request.Context(), key.OrgID, key.ID, "session", session)
		if err != nil {
			return nil, &protocolProblem{503, "service_unavailable", "", "adapter session unavailable"}
		}
		e.sessionRef = ref
	}
	snap, d := r.protocolRoutes(e.snapshot, key, model, pref, e)
	if len(e.decisions) > 0 {
		if e.demand.limited {
			c.Header("X-LAIAI-Context-Check", "estimated")
		}
		if e.ws != nil {
			if issue := e.ws.admit(d.profile); issue != nil {
				return nil, issue
			}
		}
		if e.store && !e.background && e.operation != ModeResponsesWS {
			cli := r.bindingRedis()
			if cli == nil {
				return nil, bindingUnavailable()
			}
			checkCtx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
			defer cancel()
			if cli.Ping(checkCtx).Err() != nil {
				return nil, bindingUnavailable()
			}
		}
		return snap, nil
	}
	if e.sessionRef != nil {
		return nil, &protocolProblem{503, "service_unavailable", "", "adapter session unavailable"}
	}
	if e.parent != nil && (e.ws == nil || d.missing == "") {
		return nil, bindingNotFound()
	}
	if e.demand.oversized && d.missing != "availability" {
		return nil, windowExceeded()
	}
	if d.missing == "" && len(e.objects) > 0 {
		return nil, unavailableFeature(e.objects[0].param)
	}
	if d.missing == "availability" {
		return nil, &protocolProblem{503, "service_unavailable", "", "requested feature temporarily unavailable"}
	}
	// No candidate for this model is a routing miss. Allow the existing
	// authorized fallback chain to continue. A concrete capability rejection
	// still fails immediately without dispatching a degraded request.
	if d.missing != "" || e.operation != ModeResponses && e.operation != ModeArkResponses && e.operation != ModeChat {
		return nil, unavailableFeature(d.missing)
	}
	return snap, nil
}

func (p *chatPayload) build(ctx context.Context, ch *Channel, fwd *forward.ResolvedForward, credential string, req map[string]any, raw []byte, stream bool) (*http.Request, adapter, error) {
	e := p.protocol
	if ch.Converter == ConverterToOllama && (fwd != nil || e != nil && (e.vendor != nil || e.operation != ModeChat)) {
		return nil, nil, unavailableFeature("operation")
	}
	if fwd != nil && e != nil && e.decisions[endpointOf(ch)].profile.Evidence.Fingerprint != "" {
		return nil, nil, unavailableFeature("operation")
	}
	if e != nil && e.vendor != nil && e.decisions[endpointOf(ch)].level == levelNative {
		return e.vendor.build(ctx, ch, fwd, credential, req, e)
	}
	if e != nil {
		ad := adapterForChannel(ch)
		if fwd != nil {
			ad = adapterForTarget(fwd.TargetType, ch)
		}
		if field := e.cloudMissing(ch, stringValue(req["model"]), ad, req); field != "" {
			return nil, nil, unavailableFeature(field)
		}
		level := e.decisions[endpointOf(ch)].level
		if e.operation == ModeChat {
			if _, native := ad.(openaiAdapter); !native {
				level = levelConverted
			}
		}
		if param := e.conversionMissing(ad, level); param != "" {
			return nil, nil, unavailableFeature(param)
		}
		if level == levelConverted {
			if err := e.encodeOrderedBlocks(req); err != nil {
				return nil, nil, err
			}
		}
	}
	if e == nil || e.operation == ModeChat {
		return buildForwardAwareRequestWithRaw(ctx, ch, fwd, credential, req, raw, stream)
	}
	d, ok := e.decisions[endpointOf(ch)]
	if !ok || req["model"] == nil {
		return nil, nil, ErrNoChannel
	}
	if d.level == levelNative {
		e.target.Forward = responseForwardScope(fwd)
		if e.parent != nil && e.parent.Forward != e.target.Forward {
			return nil, nil, ErrNoChannel
		}
		ad := &nativeResponsesAdapter{env: e, profile: d.profile}
		up, err := ad.buildRequest(ctx, ch, credential, req, stream)
		if err == nil {
			err = applyForwardRuleOverlay(ch.BaseURL, fwd, credential, up)
		}
		return up, ad, err
	}
	if d.level != levelConverted || (e.operation != ModeResponses && e.operation != ModeArkResponses) {
		return nil, nil, ErrNoChannel
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, nil, err
	}
	if err := e.checkEffective(req, b); err != nil {
		return nil, nil, err
	}
	chat, err := bridgeChatRequest(b)
	if err != nil {
		return nil, nil, err
	}
	up, ad, err := buildForwardAwareRequestWithRaw(ctx, ch, fwd, credential, chat, nil, stream)
	return up, responsesBridge{adapter: ad, model: e.publicModel, controls: bridgeControls(req)}, err
}

// Use the dispatch projection at preflight as well. A backend-specific
// control must not disappear in a second conversion.
func bridgeChatRequest(raw []byte) (map[string]any, error) {
	normalized, _, err := responsesToOpenAIRequest(raw)
	if err != nil {
		return nil, err
	}
	var chat map[string]any
	if err := parseProtocolRequest(normalized, &chat, nil); err != nil {
		return nil, err
	}
	return chat, nil
}
