package relay

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/redis/go-redis/v9"
)

func (r *Relay) UseRedisRateLimiter(cli *redis.Client) {
	if cli != nil {
		r.circuits.redis = cli
		r.windows.Redis = cli
		r.aff.useRedis(cli)
	}
}

func (r *Relay) ConfigureRates(p admission.RatePolicy, cli *redis.Client) {
	r.windows.Policy = p
	r.windows.Redis = cli
	r.windows.Lifetime = max(r.streamMaxDuration, 24*time.Hour)
}

// modelRatePolicy：返回 (是否启用, 每分钟请求上限, 每分钟 Token 上限)。带 5s 缓存。
func (r *Relay) modelRatePolicy() (enabled bool, rpm int, tpm int) {
	now := r.Now()
	r.ratePolMu.Lock()
	if now.Sub(r.ratePolAt) < 5*time.Second {
		en, rLimit, tLimit := r.rateEnabled, r.rateRPM, r.rateTPM
		r.ratePolMu.Unlock()
		return en, rLimit, tLimit
	}
	r.ratePolMu.Unlock()

	var rows []struct{ Name, Value string }
	if err := r.DB.Table("ext_settings").Where("name IN ?",
		[]string{"model_rate_limit_enabled", "model_rate_limit_rpm", "model_rate_limit_tpm"}).Find(&rows).Error; err != nil {
		return false, -1, -1
	}
	for _, row := range rows {
		switch row.Name {
		case "model_rate_limit_enabled":
			enabled = row.Value == "true"
		case "model_rate_limit_rpm":
			if n, err := strconv.Atoi(row.Value); err == nil && n > 0 {
				rpm = n
			}
		case "model_rate_limit_tpm":
			if n, err := strconv.Atoi(row.Value); err == nil && n > 0 {
				tpm = n
			}
		}
	}
	r.ratePolMu.Lock()
	r.rateEnabled, r.rateRPM, r.rateTPM, r.ratePolAt = enabled, rpm, tpm, now
	r.ratePolMu.Unlock()
	return enabled, rpm, tpm
}

func countLimit(scope string, max int) admission.Limit {
	return admission.Limit{Scope: scope, Max: int64(max), Seconds: 60}
}

func (r *Relay) keyWindow(ctx context.Context, key *identity.APIKey) (int, string, bool) {
	if key.RPSLimit <= 0 && key.RPMLimit <= 0 {
		return 0, "", true
	}
	var rules []admission.Limit
	suffix := strconv.FormatUint(key.ID, 10)
	if key.RPSLimit > 0 {
		rules = append(rules, admission.Limit{Scope: "rps:k:" + suffix, Max: int64(key.RPSLimit), Seconds: 1})
	}
	if key.RPMLimit > 0 {
		rules = append(rules, countLimit("rpm:k:"+suffix, key.RPMLimit))
	}
	_, code := r.windows.Reserve(ctx, newRequestID(), rules, 1, false)
	if code == 503 {
		return code, "rate coordinator unavailable", false
	}
	if code == 429 {
		unit := "rpm"
		if key.RPSLimit > 0 {
			unit = "rps/rpm"
		}
		return code, "this api key has exceeded its " + unit + " limit, slow down", false
	}
	return 0, "", true
}

// ModelWindow charges one distinct fallback model. The legacy bool interface
// is retained for tasks, with the code-aware interface used for HTTP errors.
func (r *Relay) ModelWindow(ctx context.Context, org uint64, model string) (int, int) {
	enabled, limit, _ := r.modelRatePolicy()
	if limit < 0 {
		return http.StatusServiceUnavailable, 0
	}
	if !enabled || limit == 0 {
		return 0, 0
	}
	_, code := r.windows.Reserve(ctx, newRequestID(), []admission.Limit{countLimit(fmt.Sprintf("m:%d:%s", org, model), limit)}, 1, false)
	return code, limit
}

func (r *Relay) allowModelRate(orgID uint64, model string) (bool, int) {
	code, rpm := r.ModelWindow(context.Background(), orgID, model)
	return code == 0, rpm
}
func (r *Relay) modelAdmission(c *gin.Context, key *identity.APIKey, model string) bool {
	code, _ := r.ModelWindow(c.Request.Context(), key.OrgID, model)
	if code == 0 {
		return true
	}
	if code == http.StatusTooManyRequests {
		c.Header("Retry-After", "60")
		relayErr(c, code, "model rate limit exceeded, slow down")
	} else {
		c.Header("Retry-After", "1")
		relayErr(c, code, "rate coordinator unavailable")
	}
	return false
}

func (r *Relay) CreationWindow(ctx context.Context, org uint64, model string, limit int) (int, int) {
	return r.TaskCreationWindow(ctx, org, model, limit, "")
}

// Keyed calls here can only use the coordinator. The task service uses
// PlanCreationRates to spend local grants under the elected PG claim.
func (r *Relay) TaskCreationWindow(ctx context.Context, org uint64, model string, limit int, taskID string) (int, int) {
	rates, ok := r.PlanCreationRates(org, model, limit)
	if !ok {
		return http.StatusServiceUnavailable, 0
	}
	code, _ := rates.Reserve(ctx, taskID)
	return code, rates.OrgRPM
}

// CreationRates fixes the policy before PG takes a lock. A local grant and
// its Redis fallback must cover the same counters and limits.
type CreationRates struct {
	OrgRPM  int
	windows *admission.Windows
	rules   []admission.Limit
}

func (r *Relay) PlanCreationRates(org uint64, model string, limit int) (CreationRates, bool) {
	enabled, rpm, _ := r.modelRatePolicy()
	if rpm < 0 {
		return CreationRates{}, false
	}
	if !enabled {
		rpm = 0
	}
	var rules []admission.Limit
	if rpm > 0 {
		rules = append(rules, countLimit(fmt.Sprintf("m:%d:%s", org, model), rpm))
	}
	if limit > 0 {
		rules = append(rules, countLimit("vm:"+model, limit))
	}
	return CreationRates{OrgRPM: rpm, windows: &r.windows, rules: rules}, true
}

func (p CreationRates) LocalGrant() *admission.TaskGrant {
	return p.windows.LocalTaskCreationGrant(p.rules)
}

// FreshCreation may discover that a concurrent refill just supplied
// local credit. The task owner still has to fence its use in PG.
func (p CreationRates) FreshCreation(ctx context.Context, taskID string) (*admission.TaskGrant, int, bool) {
	return p.windows.AcquireTaskCreation(ctx, taskID, p.rules, true)
}

// Reserve accepts a server-elected task ID, or an empty ID for a fresh
// unkeyed operation. A degraded batch rejection is externally a 429, but
// the coordinator may have committed and the claim must survive a retry.
func (p CreationRates) Reserve(ctx context.Context, taskID string) (status int, uncertain bool) {
	if len(p.rules) == 0 {
		return 0, false
	}
	if taskID != "" {
		return p.windows.ReserveTaskCreation(ctx, taskID, p.rules)
	}
	_, code := p.windows.Reserve(ctx, newRequestID(), p.rules, 1, false)
	return code, false
}

func (r *Relay) AllowModelCreateRPM(model string, limit int) bool {
	if limit <= 0 {
		return true
	}
	_, code := r.windows.Reserve(context.Background(), newRequestID(), []admission.Limit{countLimit("vm:"+model, limit)}, 1, false)
	return code == 0
}

// DispatchWindow is independent of ingress. Rejected candidates do not
// consume other providers' budgets. Return unused reservations on a veto
// before transport. The random operation suffix isolates retried candidates.
func (r *Relay) DispatchWindow(ctx context.Context, ch *Channel, requestID string, attempt int) (*admission.Receipt, int) {
	var rules []admission.Limit
	provider := strings.ToLower(strings.TrimSpace(ch.Provider))
	if max := r.windows.Policy.ProviderRPM[provider]; max > 0 {
		rules = append(rules, countLimit("provider:"+provider, max))
	}
	if ch.TargetRPM > 0 {
		target, _ := circuitTarget(ch)
		rules = append(rules, countLimit("target:"+target, ch.TargetRPM))
	}
	if len(rules) == 0 {
		return nil, 0
	}
	return r.windows.Reserve(ctx, requestID+":"+strconv.Itoa(attempt)+":"+newRequestID(), rules, 1, false)
}

func (r *Relay) reserveTokens(ctx context.Context, requestID string, key *identity.APIKey, model string, units int64) (*admission.Receipt, int) {
	enabled, _, limit := r.modelRatePolicy()
	if limit < 0 {
		return nil, 503
	}
	var rules []admission.Limit
	if key.TPMLimit > 0 {
		rules = append(rules, countLimit(fmt.Sprint("tpm:k:", key.ID), key.TPMLimit))
	}
	if enabled && limit > 0 {
		rules = append(rules, countLimit(fmt.Sprintf("tpm:m:%d:%s", key.OrgID, model), limit))
	}
	return r.windows.Reserve(ctx, requestID, rules, max(int64(1), units), true)
}
