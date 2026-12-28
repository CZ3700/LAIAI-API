package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/redis/go-redis/v9"
)

type retryGate struct {
	committed, canceled, canRebuild, safeReplay, retryable bool
	poolAllowed, targetAllowed                             bool
	calls, maxCalls                                        int
	leftMs, waitMs, minWorkMs                              int64
}

func canSendAgain(g retryGate) bool {
	return !g.committed && !g.canceled && g.canRebuild && g.safeReplay && g.retryable &&
		g.poolAllowed && g.targetAllowed && g.calls > 0 && g.calls < g.maxCalls &&
		g.waitMs >= 0 && g.minWorkMs > 0 && g.leftMs > g.waitMs && g.leftMs-g.waitMs >= g.minWorkMs
}

// Body diagnostics and replay decisions have different consumers. A numeric
// diagnostic code must never mask a typed request error in another field.
func terminalClientCode(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "context_length_exceeded", "max_tokens_exceeded", "invalid_request_error", "invalid_argument", "content_filter", "content_policy_violation", "prompt_too_long", "request_too_large":
		return true
	}
	return false
}

// A disconnect after upload is an unknown outcome even if the client has
// received nothing. Only an explicit rejection or a confirmed pre-send
// failure can be retried for requests with external effects.
func policyReplay(status int, code string, sent, effects, retryable bool) bool {
	if !retryable || terminalClientCode(code) {
		return false
	}
	switch status {
	case 0:
		return !sent
	case 401, 402, 403, 404, 429:
		return true
	case 504, 524, 408:
		return false
	default:
		return !effects && ((status >= 500 && status < 600) || (status == 400 && (code == "insufficient_quota" || code == "invalid_api_key")) || status == 409 || status == 422)
	}
}

// retryBudget is owned by one logical request, including every model in the
// fallback chain. Local admission failures never spend transport attempts.
type retryBudget struct {
	spec               attemptSpec
	trace              *attemptTrace
	tokens             *tokenWindow
	lease              *admission.Lease
	circuit            *CircuitPermit
	deadline           time.Time
	calls, limit       int
	status             int
	source             string
	adapterModelPool   string
	adapterModelDenied bool
	accountLimited     bool
	CredentialDispatch
	credentialDenied bool
	// An ineligible retry may keep the preceding supplier's HTTP status.
	// Distinguish it from a new refusal at a dispatch gate.
	admissionDenied bool
	again           bool
	waitUntil       time.Time
}

func (b *retryBudget) start(ctx context.Context, remaining time.Duration, limit int) {
	if !b.deadline.IsZero() {
		return
	}
	b.limit = maxAttempts
	if limit > 0 {
		b.limit = min(limit, maxAttempts)
	}
	b.deadline = time.Now().Add(remaining)
	if d, ok := ctx.Deadline(); ok && d.Before(b.deadline) {
		b.deadline = d
	}
}

func (b *retryBudget) eligible(ctx context.Context, w *wireWriter, delay time.Duration) bool {
	if b.calls == 0 {
		return ctx.Err() == nil && (w == nil || !w.committed) && time.Until(b.deadline) > delay
	}
	return canSendAgain(retryGate{committed: w != nil && w.committed, canceled: ctx.Err() != nil, canRebuild: true, safeReplay: b.again, retryable: b.again, poolAllowed: true, targetAllowed: true, calls: b.calls, maxCalls: b.limit, leftMs: time.Until(b.deadline).Milliseconds(), waitMs: delay.Milliseconds(), minWorkMs: 10})
}

func (b *retryBudget) prepare(ctx context.Context, w *wireWriter) bool {
	var wait time.Duration
	if b.calls != 0 {
		// Full jitter, with a 10/20 ms floor. The backoff is shared by the
		// model and channel loops. Never sleep with a capacity permit held.
		floor := 10 * time.Millisecond << min(b.calls-1, 3)
		wait = floor + rand.N(floor)
	}
	if !b.eligible(ctx, w, wait) {
		return false
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
	}
	return b.eligible(ctx, w, 0)
}

func poolID(q *http.Request) string {
	// Coalesce API versions, aliases, keys, paths and sub-configs sharing
	// the same origin. Never put provider URLs or credentials into Redis.
	origin, ok := redirectOrigin(q.URL)
	if !ok {
		return "unknown"
	}
	digest := sha256.Sum256([]byte(origin.host + "|" + strconv.Itoa(int(origin.port))))
	return hex.EncodeToString(digest[:12])
}

// Model-scoped rejections use the resolved deployment. Hash stable
// route IDs and the resolved deployment, never the
// credential or the public alias. Managed account aliases are checked by E04.
func adapterModelPool(q *http.Request, ch *Channel, credentialID uint64, deployment string) string {
	scope := strings.Join([]string{poolID(q), strconv.FormatUint(ch.ID, 10), strconv.FormatUint(ch.SelectedConfigID, 10), strconv.FormatUint(credentialID, 10), deployment}, "/")
	digest := sha256.Sum256([]byte(scope))
	return "model:" + hex.EncodeToString(digest[:12])
}

func (b *retryBudget) denyPool(remaining time.Duration) (bool, bool) {
	b.admissionDenied = true
	if remaining <= 0 {
		b.status = http.StatusServiceUnavailable
		b.again = false
		return false, false
	}
	until := time.Now().Add(remaining)
	if b.waitUntil.IsZero() || b.waitUntil.After(until) {
		b.waitUntil = until
	}
	if b.status == 0 {
		b.status = http.StatusTooManyRequests
	}
	return false, true
}

func (b *retryBudget) take(ctx context.Context, r *Relay, w *wireWriter, q *http.Request) (bool, bool) {
	if !b.eligible(ctx, w, 0) || q.Context().Err() != nil {
		r.metrics.denied.budget.Add(1)
		return false, false
	}
	id := poolID(q)
	op := retrySpend
	if b.calls == 0 {
		op = retryCredit
	}
	allowed, remaining, modelDenied := r.retryTokensFor(ctx, id, op, 0, b.adapterModelPool)
	b.adapterModelDenied = modelDenied
	if !allowed {
		switch {
		case remaining > 0:
			r.metrics.denied.cooldown.Add(1)
		case op == retryCredit:
			// An initial credit never consumes or exhausts retry tokens.
			r.metrics.denied.firstPool.Add(1)
		default:
			r.metrics.denied.retryPool.Add(1)
		}
		return b.denyPool(remaining)
	}
	if b.calls > 0 && (!b.eligible(ctx, w, 0) || q.Context().Err() != nil) {
		r.metrics.denied.budget.Add(1)
		r.retryTokens(context.WithoutCancel(ctx), id, retryRefund, 0)
		return false, false
	}
	b.source = id
	b.calls++
	b.again = false
	b.status = 0
	return true, false
}

func (b *retryBudget) reject(ctx context.Context, r *Relay, resp *http.Response, code string, disposition upstreamDisposition, effects bool) {
	b.status = resp.StatusCode
	b.again = policyReplay(b.status, code, true, effects, disposition.Retryable)
	if b.status == 400 && disposition.AccountRejected && disposition.Retryable {
		b.again = true
	}
	if b.status < 400 || b.status > 599 {
		b.status = http.StatusBadGateway
		b.again = false
	}
	if b.status == http.StatusTooManyRequests {
		wait := r.applyThrottle(ctx, b.source, b.adapterModelPool, resp, b.accountLimited)
		b.waitUntil = time.Now().Add(wait)
	}
}

// The transport budget remains origin-wide. Only cooldown can be
// narrowed, and only a persisted lease observation can isolate an account.
func (r *Relay) applyThrottle(ctx context.Context, source, model string, resp *http.Response, accountLimited bool) time.Duration {
	wait := retryAfter(resp.Header.Get("Retry-After"), time.Now())
	if wait <= 0 {
		wait = time.Second
	}
	if r != nil && !accountLimited {
		if !isModelThrottle(resp) {
			model = ""
		}
		r.retryTokensFor(context.WithoutCancel(ctx), source, retryCool, wait, model)
	}
	return wait
}

// CheckAdapterCooldown does not spend retry credits. Task creation has
// independent admission counters and cannot be retried on an unknown POST.
func (r *Relay) CheckAdapterCooldown(ctx context.Context, req *http.Request, ch *Channel, id uint64, deployment string) (bool, time.Duration) {
	ok, wait, _ := r.retryTokensFor(ctx, poolID(req), retryCheck, 0, adapterModelPool(req, ch, id, deployment))
	return ok, wait
}

func (r *Relay) RecordAdapterThrottle(ctx context.Context, req *http.Request, ch *Channel, id uint64, deployment string, resp *http.Response, accountLimited bool) time.Duration {
	if resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		return 0
	}
	return r.applyThrottle(ctx, poolID(req), adapterModelPool(req, ch, id, deployment), resp, accountLimited)
}

func (b *retryBudget) transportFailure(sent bool) {
	b.status = http.StatusBadGateway
	b.again = policyReplay(0, "", sent, true, true)
}

func (b *retryBudget) applyWait(h http.Header) {
	if (b.status == http.StatusTooManyRequests || b.status == http.StatusServiceUnavailable) && !b.waitUntil.IsZero() {
		h.Set("Retry-After", strconv.Itoa(max(1, int((time.Until(b.waitUntil)+time.Second-1)/time.Second))))
	}
}

func retryAfter(s string, now time.Time) time.Duration {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseUint(s, 10, 63); err == nil {
		return time.Duration(min(n, uint64(86400*30))) * time.Second
	}
	if t, err := http.ParseTime(s); err == nil && t.After(now) {
		return min(t.Sub(now), 30*24*time.Hour)
	}
	return 0
}

func sendOnce(client *http.Client, req *http.Request) (*http.Response, bool, error) {
	once := *client
	once.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req.GetBody = nil
	// With a non-empty streaming POST, a nil GetBody also closes net/http's
	// automatic replay path. A transport that emits no trace is not evidence
	// of non-delivery.
	var dialing, sent atomic.Bool
	trace := &httptrace.ClientTrace{
		GetConn:      func(string) { dialing.Store(true) },
		WroteHeaders: func() { sent.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { sent.Store(true) },
	}
	resp, err := once.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	return resp, resp != nil || sent.Load() || !dialing.Load(), err
}

// Read after the headers, before cancellation. Partial evidence is never
// passed to the key-disabling classifier. The request already carries the
// overall deadline; the timer can only shorten it.
func readRejection(resp *http.Response, cancel context.CancelFunc) ([]byte, bool) {
	timer := time.AfterFunc(250*time.Millisecond, cancel)
	defer timer.Stop()
	defer cancel()
	body := wrapCompressedBody(resp)
	if body == nil {
		return nil, true
	}
	defer body.Close()
	buf, err := io.ReadAll(io.LimitReader(body, maxErrorBodyBytes+1))
	if err != nil || len(buf) > maxErrorBodyBytes {
		return nil, true
	}
	return buf, false
}

type retryAction int

const (
	retryCheck retryAction = iota
	retryCredit
	retrySpend
	retryCool
	retryRefund
)

type retryPool struct {
	mu        sync.Mutex
	local     map[string]retryBucket
	lastSweep time.Time
}
type retryBucket struct {
	units          int
	until, touched time.Time
}

// Tenths of a retry token. Only actual first attempts refill the pool.
// Debit the receiving origin, checking its cooldown in the same operation.
var sharedRetry = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1])*1000 + math.floor(tonumber(t[2])/1000)
local v = redis.call('HMGET', KEYS[1], 'u', 'c')
local units = tonumber(v[1]) or 100
local untilms = tonumber(v[2]) or 0
local op = tonumber(ARGV[1])
local model = ARGV[3]
-- Keep the original key, balance and origin-wide cooldown. A scoped wait is
-- another hash field, so checking both and spending is one Cluster operation.
local function retain(deadline)
 local ttl = math.max(3600000,deadline-now+1000)
 if ttl > redis.call('PTTL',KEYS[1]) then redis.call('PEXPIRE',KEYS[1],ttl) end
end
if op < 3 and untilms > now then return untilms-now end
if model ~= '' and op ~= 4 then
 local deadline = tonumber(redis.call('HGET',KEYS[1],model)) or 0
 if op == 3 then
  deadline = math.max(deadline,now+tonumber(ARGV[2]))
  redis.call('HSET',KEYS[1],model,deadline)
  retain(deadline)
  return 0
 end
 -- -1 denotes exhausted retry tokens. Values below -1 are scoped waits.
 if deadline > now then return now-deadline-1 end
 if deadline > 0 then redis.call('HDEL',KEYS[1],model) end
end
if op == 0 or op == 1 then
 if op == 0 then return 0 end
 units = math.min(100, units+1)
elseif op == 2 then
 if units < 10 then return -1 end
 units = units-10
elseif op == 3 then
 untilms = math.max(untilms, now+tonumber(ARGV[2]))
elseif op == 4 then
 units = math.min(100,units+10)
end
redis.call('HSET',KEYS[1],'u',units,'c',untilms)
retain(untilms)
return 0
`)

func (r *Relay) retryTokens(ctx context.Context, id string, op retryAction, wait time.Duration) (bool, time.Duration) {
	allowed, remaining, _ := r.retryTokensFor(ctx, id, op, wait, "")
	return allowed, remaining
}

// The last result identifies a model-only block. Before sending, another
// account on this channel can still serve an unpinned request.
func (r *Relay) retryTokensFor(ctx context.Context, id string, op retryAction, wait time.Duration, model string) (allowed bool, remaining time.Duration, modelDenied bool) {
	if r.invRedis != nil {
		ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		defer cancel()
		v, err := sharedRetry.Run(ctx, r.invRedis, []string{"laiai:retry:v1:" + id}, int(op), wait.Milliseconds(), model).Int64()
		if err != nil {
			return false, 0, false
		}
		if v < -1 {
			return false, time.Duration(-v-1) * time.Millisecond, true
		}
		return v == 0, time.Duration(max(v, 0)) * time.Millisecond, false
	}
	p := &r.retries
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.local == nil {
		p.local = make(map[string]retryBucket)
	}
	now := time.Now()
	if now.Sub(p.lastSweep) > time.Minute {
		for k, v := range p.local {
			if now.After(v.until) && now.Sub(v.touched) > time.Hour {
				delete(p.local, k)
			}
		}
		p.lastSweep = now
	}
	if op == retryCheck || op == retryCredit || op == retrySpend {
		if until := p.local[id].until; until.After(now) {
			return false, until.Sub(now), false
		}
		if model != "" {
			if until := p.local[id+"/"+model].until; until.After(now) {
				return false, until.Sub(now), true
			}
		}
	}
	if op == retryCool && model != "" {
		id += "/" + model
	}
	b, found := p.local[id]
	if !found {
		b.units = 100
	}
	switch op {
	case retryCheck:
		return true, 0, false
	case retryCredit:
		b.units = min(100, b.units+1)
	case retrySpend:
		if b.units < 10 {
			return false, 0, false
		}
		b.units -= 10
	case retryRefund:
		b.units = min(100, b.units+10)
	case retryCool:
		if u := now.Add(wait); u.After(b.until) {
			b.until = u
		}
	}
	b.touched = now
	p.local[id] = b
	return true, 0, false
}

// A managed service can execute tools or mutate stored conversation state.
// The gateway cannot assume that a 5xx means that those effects rolled back.
func hasManagedEffect(req map[string]any) bool {
	for _, key := range []string{"store", "background"} {
		if v, _ := req[key].(bool); v {
			return true
		}
	}
	for _, key := range []string{"previous_response_id", "conversation", "web_search_options", "computer", "mcp_servers"} {
		if req[key] != nil {
			return true
		}
	}
	if raw := req["tools"]; raw != nil {
		tools, ok := raw.([]any)
		if !ok {
			return true
		}
		for _, t := range tools {
			m, _ := t.(map[string]any)
			if m["type"] != "function" {
				return true
			}
		}
	}
	return false
}

// ConfigureDispatchLimit is called once, before the gateway starts serving.
// One provides a rollback path that keeps validation but disables retries.
func (r *Relay) ConfigureDispatchLimit(n int) {
	if n > 0 {
		r.dispatchLimit = min(n, maxAttempts)
	}
}
