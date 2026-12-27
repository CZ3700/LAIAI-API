package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
)

type responseTarget struct {
	ch              *Channel
	binding         *responseBinding
	profile         ProtocolProfile
	fwd             *forward.ResolvedForward
	enc, credential string
	orgID           uint64
}

func responseForwardScope(fwd *forward.ResolvedForward) string {
	if fwd == nil {
		return ""
	}
	return protocolDigest(fwd.RuleID, fwd.EID, fwd.UpstreamPath, fwd.AuthType, fwd.PollPath, fwd.CancelPath)
}

func (r *Relay) responseTarget(ctx context.Context, key *identity.APIKey, b *responseBinding) (*responseTarget, *protocolProblem) {
	if !r.relayModelAllowed(ctx, key, b.Model) {
		return nil, bindingNotFound()
	}
	snap, err := loadRouteSnapshotWithKeyring(r.DB.WithContext(ctx), r.Keyring)
	if err != nil {
		return nil, bindingUnavailable()
	}
	env := &protocolEnvelope{operation: ModeResponses, parent: b, policy: r.protocolPolicy(), publicModel: b.Model, orgID: key.OrgID, keyID: key.ID}
	// Draining rejects *new* bindings, not retrieval of an existing response.
	env.policy.StopNewBindings = false
	env.require("store", "store")
	if b.Background {
		env.require("background", "background")
	}
	snap, d := r.protocolRoutes(snap, key, b.Model, nil, env)
	if d.missing == "availability" {
		return nil, bindingUnavailable()
	}
	ch, err := r.pickRoutedChannel(ctx, key, snap, b.Model, 0, nil, nil, key.RoutePolicy, nil, b.ChannelID)
	if err != nil || ch == nil {
		return nil, bindingNotFound()
	}
	_, enc, pre, ok := r.selectProtocolCredential(ctx, env, ch)
	if !ok {
		return nil, bindingNotFound()
	}
	credential, err := r.decryptChannelCredential(enc, pre)
	if err != nil {
		return nil, bindingUnavailable()
	}
	fwd := r.resolveForwardRuleForChannel(ctx, ch, b.Model, inferInboundCategory("/v1/responses"), "/v1/responses")
	if b.Forward != responseForwardScope(fwd) {
		return nil, bindingNotFound()
	}
	return &responseTarget{ch: ch, binding: b, profile: env.decisions[endpointOf(ch)].profile, fwd: fwd, enc: enc, credential: credential, orgID: key.OrgID}, nil
}

func (r *Relay) validateResponseCredential(ctx context.Context, t *responseTarget) error {
	id, enc, ok := r.boundCredential(ctx, t.ch, t.orgID, t.binding.CredentialID, t.binding.Model)
	if !ok || enc != t.enc || !t.binding.matches(t.ch, t.profile, id, enc) {
		return ErrNoChannel
	}
	return nil
}
func (r *Relay) recordResponseCredential(_ context.Context, t *responseTarget, resp *http.Response) {
	if resp == nil {
		return
	}
	switch resp.StatusCode {
	case 401, 429:
		r.noteKeyFailure(t.binding.CredentialID, t.ch.ID, "response credential rejected")
	default:
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			r.resetKeyFailures(t.binding.CredentialID)
		}
	}
}

type responseResult struct {
	response *nativeResponse
	data     []byte
	status   int
	err      error
}

// doResponseControl is the sole network send for background work (create,
// retrieve and cancel). Never follow redirects, replay a POST or pass through
// arbitrary upstream errors. The caller owns a bounded slot and, for mutable
// operations, the durable lease. No database lock crosses the network.
func (r *Relay) doResponseControl(t *responseTarget, req *http.Request, id string) responseResult {
	bad := responseResult{status: 502, err: errResponseUnknown}
	if err := r.validateResponseCredential(req.Context(), t); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return responseResult{status: 503, err: errResponseRejected}
	}
	client := *r.clientFor(t.ch)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req.GetBody = nil
	resp, err := client.Do(req)
	if err != nil {
		r.breakerNote(t.ch.ID, false)
		return bad
	}
	r.recordResponseCredential(req.Context(), t, resp)
	r.breakerNote(t.ch.ID, resp.StatusCode < 500)
	body := wrapCompressedBody(resp)
	defer body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		switch resp.StatusCode {
		case 400, 401, 403, 404, 413, 422, 429:
			return responseResult{status: resp.StatusCode, err: errResponseRejected}
		}
		return bad
	}
	if t.ch.EnforcesStrictResponse() && !IsLLMContentType(resp.Header.Get("Content-Type")) {
		return bad
	}
	raw, err := readResponseBody(body, maxJSONResponseBytes)
	if err != nil || !utf8.Valid(raw) {
		return bad
	}
	var res nativeResponse
	if json.Unmarshal(raw, &res) != nil || res.Object != "response" || !validResponseID(res.ID) || id != "" && id != res.ID {
		return bad
	}
	issue := res.validate(&protocolEnvelope{operation: ModeResponses, background: t.binding.Background})
	if issue != nil && !errors.Is(issue, errResponseIncomplete) && !(res.Status == "failed" && errors.Is(issue, errUpstreamReported)) {
		return bad
	}
	if _, err := res.usage(); err != nil {
		return bad
	}
	data, err := publicResponse(raw, t.binding.Model)
	if err != nil {
		return bad
	}
	if res.Status == "failed" {
		data, _ = json.Marshal(gin.H{"id": res.ID, "object": "response", "model": t.binding.Model, "status": "failed", "output": []any{}, "error": gin.H{"code": "upstream_error", "message": "upstream response failed"}})
	}
	return responseResult{response: &res, data: data, status: resp.StatusCode}
}

func writeResponseResult(c *gin.Context, result responseResult) {
	if c.Request.Context().Err() != nil || c.Writer.Written() {
		return
	}
	if result.err != nil {
		if errors.Is(result.err, errResponseLease) {
			c.Header("Retry-After", "1")
			(&protocolProblem{409, "response_busy", "", "response is being updated, retry shortly"}).write(c)
			return
		}
		status := result.status
		if status < 400 || status == 401 || status == 403 {
			status = 502
		}
		(&protocolProblem{status, "upstream_error", "", "upstream response unavailable"}).write(c)
		return
	}
	c.Data(result.status, "application/json", result.data)
}

func (r *Relay) submitResponse(c *gin.Context, key *identity.APIKey, inv *invocation.Invocation, payload *chatPayload, ch *Channel, req map[string]any, budget int64, funds responseFunds) bool {
	ctx, cancel := context.WithTimeout(c.Request.Context(), responseNetworkBudget)
	defer cancel()
	if ch == nil || !r.breakerAllow(ch.ID) {
		bindingUnavailable().write(c)
		return false
	}
	release, ok := r.tryAcquireChannelSlot(ch)
	if !ok {
		protocolIngressError(c, 429, "upstream channel busy, retry shortly")
		return false
	}
	defer release()
	e := payload.protocol
	id, enc, pre, ok := r.selectProtocolCredential(ctx, e, ch)
	if !ok {
		if e.parent != nil {
			bindingNotFound().write(c)
		} else {
			bindingUnavailable().write(c)
		}
		return false
	}
	credential, err := r.decryptChannelCredential(enc, pre)
	if err != nil {
		bindingUnavailable().write(c)
		return false
	}
	fwd := r.resolveForwardRuleForChannel(ctx, ch, e.publicModel, inferInboundCategory(c.Request.URL.Path), c.Request.URL.Path)
	e.targetProfile = e.decisions[endpointOf(ch)].profile
	e.target = newResponseBinding(e, ch, e.targetProfile, id, enc)
	target := &responseTarget{ch: ch, binding: &e.target, profile: e.targetProfile, fwd: fwd, enc: enc, credential: credential, orgID: key.OrgID}
	attempt := cloneProtocolValue(req).(map[string]any)
	attempt["model"] = e.target.UpstreamModel
	attempt, _ = prepareAttemptRequestTracked(attempt, ch, e.target.UpstreamModel, budget)
	up, _, err := payload.build(ctx, ch, fwd, credential, attempt, nil, false)
	if err != nil {
		bindingUnavailable().write(c)
		return false
	}
	applyHeaderOverrideChannel(up, ch, credential)
	inv.ChannelID, inv.ChannelConfigID, inv.Provider, inv.Attempts = ch.ID, ch.SelectedConfigID, ch.Provider, 1
	inv.UpstreamCostRatio = ch.EffectiveUpstreamCostRatio()
	if ch.SelectedGroup != "" {
		inv.GroupName = ch.SelectedGroup
	}
	if fwd != nil {
		inv.ForwardRuleEID = fwd.EID
	}
	funds.Byok = r.byokFactor(ch, key.OrgID)
	j, err := r.stageResponse(ctx, key, inv, e, funds)
	if err != nil {
		_ = up.Body.Close()
		if errors.Is(err, ledger.ErrInsufficientBalance) || errors.Is(err, errResponseQuota) {
			protocolIngressError(c, 402, "insufficient balance or quota")
		} else {
			bindingUnavailable().write(c)
		}
		return false
	}
	e.managed = true
	// The SDK must not automatically repeat a chargeable POST after a
	// gateway error, even if persistence of the first receipt failed.
	c.Header("X-Should-Retry", "false")
	result := r.doResponseControl(target, up, "")
	saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer stop()
	if result.response != nil && r.bindingRedis() != nil {
		// Pre-register only pending. The database, not the cache, decides
		// whether this background response can be continued.
		if err := r.putResponseBinding(saveCtx, e, result.response.ID, false); errors.Is(err, errBindingConflict) {
			result = responseResult{status: 502, err: errBindingConflict}
		}
	}
	unknown := result.response == nil && !errors.Is(result.err, errResponseRejected)
	if err := r.observeResponse(saveCtx, j, result.response, result.status, result.err); err != nil {
		r.Log.Error("background response observation needs reconciliation", "request_id", j.RequestID)
		result = responseResult{status: 503, err: err}
	}
	if unknown {
		if c.Request.Context().Err() == nil {
			(&protocolProblem{result.status, invocation.ResponseAcceptanceUnknown, "", "background response acceptance unknown, do not resubmit, use the request ID for follow-up"}).write(c)
		}
	} else {
		writeResponseResult(c, result)
	}
	return true
}

func (t *responseTarget) controlRequest(ctx context.Context, id string, cancel bool) (*http.Request, error) {
	if !validResponseID(id) {
		return nil, errBindingConflict
	}
	spec, err := modeUpstreamSpec(t.ch, ModeResponses, t.binding.UpstreamModel)
	if err != nil {
		return nil, err
	}
	method := http.MethodGet
	if cancel {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, spec.URL, nil)
	if err != nil {
		return nil, err
	}
	spec.applyAuth(req, t.credential)
	if err := applyForwardRuleOverlay(t.ch.BaseURL, t.fwd, t.credential, req); err != nil {
		return nil, err
	}
	req.URL.Path = strings.TrimSuffix(req.URL.Path, "/") + "/" + id
	req.URL.RawPath = ""
	if cancel {
		req.URL.Path += "/cancel"
		req.Header.Set("Content-Type", "application/json")
		req.Body = http.NoBody
		req.Header.Del("Idempotency-Key")
		req.Header.Del("X-Idempotency-Key")
	}
	applyHeaderOverrideChannel(req, t.ch, t.credential)
	return req, nil
}

func (r *Relay) retrieveResponse(ctx context.Context, t *responseTarget, j *responseJob, id string, cancel bool) responseResult {
	if j != nil && j.canSettle() {
		if err := r.settleResponse(ctx, j); err != nil {
			return responseResult{status: 503, err: err}
		}
	}
	if cancel && j != nil && j.State == "cancelled" {
		// A repeated cancellation never reaches the provider. Only the status
		// is reconstructed locally. Output retrieval remains an authenticated GET.
		body, _ := json.Marshal(gin.H{"id": id, "model": t.binding.Model, "status": j.State, "object": "response", "output": []any{}})
		return responseResult{status: 200, data: body}
	}
	if !r.breakerAllow(t.ch.ID) {
		return responseResult{status: 503, err: ErrNoChannel}
	}
	release, ok := r.tryAcquireChannelSlot(t.ch)
	if !ok {
		return responseResult{status: 429, err: ErrNoChannel}
	}
	defer release()
	sendCancel := cancel && j != nil && !j.terminal() && !j.CancelSent
	ctx, stop := context.WithTimeout(ctx, responseNetworkBudget)
	defer stop()
	req, err := t.controlRequest(ctx, id, sendCancel)
	if err != nil {
		return responseResult{status: 503, err: err}
	}
	if j != nil && !j.Settled {
		if err := r.claimResponse(ctx, j, sendCancel); err != nil {
			return responseResult{status: 503, err: err}
		}
	}
	result := r.doResponseControl(t, req, id)
	if j == nil {
		return result
	}
	if j.Settled {
		if result.response != nil && result.response.Status != j.State {
			return responseResult{status: 502, err: errBindingConflict}
		}
		return result
	}
	saveCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer finish()
	if err := r.observeResponse(saveCtx, j, result.response, result.status, result.err); err != nil {
		return responseResult{status: 503, err: err}
	}
	return result
}

func (r *Relay) HandleResponseLookup(c *gin.Context) {
	protocolRequestID(c)
	c.Set(ingressProtocolKey, "responses")
	c.Header("Cache-Control", "private, no-store")
	ctx := c.Request.Context()
	key, err := identity.VerifyKey(r.DB.WithContext(ctx), ExtractAPIKey(c), r.Now())
	if err != nil {
		protocolIngressError(c, 401, "invalid api key")
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		protocolIngressError(c, 403, "this api key is not allowed from your ip address")
		return
	}
	// A held quota must not prevent its owner from cancelling or checking an
	// already admitted task. Apply request rate limits, never reserve tokens.
	if !r.allowKeyRPS(key.ID, key.RPSLimit) || !r.allowKeyRate(key.ID, key.RPMLimit) {
		protocolIngressError(c, 429, "request rate limit exceeded")
		return
	}
	if c.Request.URL.RawQuery != "" {
		invalidField("query").write(c)
		return
	}
	if c.Request.Body != nil {
		body, buf, ok := readProtocolBody(c)
		if !ok {
			return
		}
		defer releaseBodyBuffer(buf)
		if v := bytes.TrimSpace(body); len(v) > 0 && !bytes.Equal(v, []byte("{}")) {
			invalidField("body").write(c)
			return
		}
	}
	id := c.Param("id")
	binding, j, problem := r.authorizedResponse(ctx, key, "", id)
	if problem != nil {
		problem.write(c)
		return
	}
	t, problem := r.responseTarget(ctx, key, binding)
	if problem != nil {
		problem.write(c)
		return
	}
	cancel := c.Request.Method == http.MethodPost
	if cancel && j == nil {
		unavailableFeature("cancel").write(c)
		return
	}
	writeResponseResult(c, r.retrieveResponse(ctx, t, j, id, cancel))
}
