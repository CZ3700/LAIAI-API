package relay

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

const ModeMessagesCount RelayMode = "messages.count_tokens"
const ModeGeminiCount RelayMode = "gemini.count_tokens"

func isCounter(op RelayMode) bool { return op == ModeMessagesCount || op == ModeGeminiCount }
func countFamily(op RelayMode) string {
	if op == ModeGeminiCount {
		return "gemini"
	}
	return "anthropic"
}

// An unverified counter must never fall through to model generation.
// The counter result describes an input, not consumption in the ledger.
func (r *Relay) HandleMessagesCount(c *gin.Context) {
	c.Set(ingressProtocolKey, "anthropic")
	r.handleNativeCount(c, ModeMessagesCount, "")
}

func countField(op RelayMode) string {
	if op == ModeMessagesCount {
		return "input_tokens"
	}
	return "totalTokens"
}

func countReply(data []byte, op RelayMode) (int64, bool) {
	obj, ok := strictObject(data)
	if !ok || obj["error"] != nil || obj["content"] != nil || obj["candidates"] != nil || obj["usage"] != nil {
		return 0, false
	}
	return vendorInteger(obj, countField(op), 0, 1<<42)
}

func (v *vendorIngress) countRequest(ctx context.Context, ch *Channel, cred, mapped string) (*http.Request, error) {
	if v.family == "gemini" {
		return v.googleRequest(ctx, ch, cred, mapped, true)
	}
	return v.messagesRequest(ctx, ch, cred, mapped, true)
}

func countProbeTarget(ch *Channel, p ProtocolProfile, mode string) (*probeTarget, error) {
	if len(p.Features) != 1 || p.Features["text"].Level != levelNative {
		return nil, ErrProbeTarget
	}
	v := vendorIngress{family: countFamily(p.Operation), version: p.Version, input: map[string]any{}}
	req, err := v.countRequest(context.Background(), ch, "", p.Model)
	if err != nil {
		return nil, err
	}
	defer req.Body.Close()
	cli, err := probeClient(mode, req.URL.String())
	if err != nil {
		return nil, err
	}
	return &probeTarget{ch: ch, profile: p, path: protocolIngressPath(p.Operation, p.Model, p.Version), client: cli}, nil
}

func (t *probeTarget) checkCount(ctx context.Context, credential string) error {
	v := vendorIngress{family: countFamily(t.profile.Operation), version: t.profile.Version, input: map[string]any{"messages": []any{gin.H{"role": "user", "content": "Count this synthetic input: " + newRequestID()}}}}
	if v.family == "gemini" {
		v.input = map[string]any{"contents": []any{gin.H{"role": "user", "parts": []any{gin.H{"text": "synthetic " + newRequestID()}}}}}
	}
	req, err := v.countRequest(ctx, t.ch, credential, t.profile.Model)
	if err != nil {
		return ErrProbeTarget
	}
	data, err := t.fetch(req, false)
	if err != nil {
		return err
	}
	if n, ok := countReply(data, t.profile.Operation); !ok || n == 0 {
		return ErrProbeFailed
	}
	return nil
}

func (r *Relay) handleNativeCount(c *gin.Context, op RelayMode, model string) {
	id := protocolRequestID(c)
	c.Header("Cache-Control", "private, no-store")
	ctx, stop := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer stop()
	key, err := identity.VerifyKey(r.DB.WithContext(ctx), ExtractAPIKey(c), r.Now())
	if err != nil {
		protocolIngressError(c, 401, "invalid api key")
		return
	}
	entry := r.authenticatedLog(c, key, "count_tokens", countFamily(op), false, r.Now())
	defer entry.rejected()
	body, buf, ok := readProtocolBody(c)
	if !ok {
		return
	}
	defer releaseBodyBuffer(buf)
	v := vendorIngress{family: countFamily(op), model: model}
	v.input, ok = strictObject(body)
	ok = ok && vendorControlsAllowed(v.input, v.family)
	if ok && op == ModeGeminiCount {
		v.version = googleVersion(c.Request.URL.Path)
		ok = v.inspectCount()
	} else if ok {
		ok = v.inspectMessages(c, true)
		model = stringValue(v.input["model"])
	}
	if !ok {
		protocolIngressError(c, 400, "invalid count request")
		return
	}
	entry.inv.Model = model
	if code, msg, allowed := r.gateRelayKey(ctx, key, c.ClientIP(), model); !allowed {
		protocolIngressError(c, code, msg)
		return
	}
	if code, _ := r.ModelWindow(ctx, key.OrgID, model); code != 0 {
		protocolIngressError(c, code, "model request limit exceeded")
		return
	}
	rpm := r.windows.Policy.CountRPM
	if rpm == 0 {
		rpm = 60
	}
	limit := countLimit(fmt.Sprintf("count:%s:%d", v.family, key.OrgID), rpm)
	if _, code := r.windows.Reserve(ctx, newRequestID(), []admission.Limit{limit}, 1, false); code != 0 {
		if code == 429 {
			c.Header("Retry-After", "60")
		}
		protocolIngressError(c, code, "token counter unavailable")
		return
	}
	policy := r.protocolPolicy()
	if policy.DisableNative || policy.DisableCount {
		protocolIngressError(c, 400, "token counter disabled")
		return
	}
	snap, err := r.requestRoute(ctx)
	if err != nil {
		protocolIngressError(c, 503, "counter configuration unavailable")
		return
	}
	e := &protocolEnvelope{version: v.version, inboundPath: c.Request.URL.Path, operation: op, policy: policy, orgID: key.OrgID, keyID: key.ID, publicModel: model}
	view, available := r.protocolRoutes(snap, key, model, nil, e)
	if len(e.decisions) == 0 {
		if available.missing == "availability" {
			protocolIngressError(c, 503, "counter unavailable")
			return
		}
		protocolIngressError(c, 400, "native token counting unavailable for this model")
		return
	}
	ch, err := r.pickRoutedChannel(ctx, key, view, model, 0, nil, nil, resolveRoutePolicy(c, key), nil, 0)
	if err != nil || ch == nil {
		protocolIngressError(c, 503, "counter unavailable")
		return
	}
	decision := e.decisions[endpointOf(ch)]
	if decision.level != levelNative || decision.profile.Version != v.version || decision.profile.Evidence.Fingerprint == "" || ch.Converter != "" || usesExtension(ch) {
		protocolIngressError(c, 400, "unsupported counter version")
		return
	}
	if fwd, err := r.resolveForwardRuleForChannel(ctx, ch, model, inferInboundCategory(c.Request.URL.Path), c.Request.URL.Path); err != nil || fwd != nil {
		protocolIngressError(c, 503, "counter forwarding is not supported")
		return
	}
	credID, enc, pre, ok := r.selectProtocolCredential(ctx, e, ch, 0)
	if !ok {
		protocolIngressError(c, 503, "counter unavailable")
		return
	}
	cred, err := r.decryptChannelCredential(enc, pre)
	if err != nil {
		protocolIngressError(c, 503, "counter unavailable")
		return
	}
	req, err := v.countRequest(ctx, ch, cred, decision.profile.Model)
	if err != nil {
		protocolIngressError(c, 400, "invalid token counter target")
		return
	}
	defer req.Body.Close()
	b := retryBudget{spec: attemptSpec{operation: "count_tokens", protocol: v.family, model: model}}
	wire := trackWire(c)
	defer wire.idle()
	b.start(ctx, 15*time.Second, 1)
	if allowed, _ := r.admitAttempt(ctx, key, ch, &b, wire, req, id, "interactive"); !allowed {
		status := b.status
		if status < 400 {
			status = 503
		}
		protocolIngressError(c, status, "counter unavailable")
		return
	}
	defer b.finishTrace()
	defer b.lease.Close()
	defer b.circuit.Finish(CircuitCanceled)
	if ValidateDispatchCredential(req.Context(), r.DB, ch, key.OrgID, credID, model, enc) != nil {
		protocolIngressError(c, 503, "counter unavailable")
		return
	}
	inv := entry.inv
	inv.ChannelID, inv.ChannelConfigID, inv.Provider, inv.Attempts = ch.ID, ch.SelectedConfigID, ch.Provider, 1
	defer func() {
		if !entry.done {
			code := c.Writer.Status()
			if code < 400 {
				code = 502
				if c.Request.Context().Err() != nil {
					code = 499
				}
			}
			entry.finish(invocation.StatusUpstreamError, code, "token count failed")
		}
	}()
	resp, sent, err := sendOnce(r.clientFor(ch), req)
	if err != nil {
		b.trace.fail(sent, 0, ctx.Err() == context.DeadlineExceeded, false)
		if c.Request.Context().Err() == nil {
			b.circuit.Finish(CircuitFailure)
			protocolIngressError(c, 502, "token count failed")
		}
		return
	}
	defer resp.Body.Close()
	RecordCredentialResponse(ctx, r.DB, ch, credID, model, enc, resp)
	if resp.StatusCode != 200 {
		b.trace.fail(true, resp.StatusCode, false, false)
		b.circuit.Rejected(resp.StatusCode)
		code := 502
		if resp.StatusCode == 400 || resp.StatusCode == 429 {
			code = resp.StatusCode
		}
		protocolIngressError(c, code, "token count rejected")
		return
	}
	raw, err := readResponseBody(resp.Body, 256<<10)
	n, valid := countReply(raw, op)
	if err != nil || !valid || !strings.EqualFold(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]), "application/json") {
		b.circuit.Finish(CircuitFailure)
		b.trace.fail(true, 502, false, false)
		protocolIngressError(c, 502, "invalid token count")
		return
	}
	b.circuit.Finish(CircuitSuccess)
	c.JSON(200, gin.H{countField(op): n})
	result := resolveAttempt(usage{completed: true}, nil, wire, c.Request.Context().Err())
	b.trace.complete(result, 200, 0, false)
	if result.delivery == "delivered" {
		entry.finish(invocation.StatusSuccess, http.StatusOK, "")
	}
}
