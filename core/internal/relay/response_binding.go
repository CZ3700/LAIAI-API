package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/redis/go-redis/v9"
)

const localResponseRetention = 24 * time.Hour

// No provider ID, endpoint, prompt, output, plaintext key or credential is
// stored here. The Redis hash tag co-locates both keys in a cluster.
type responseBinding struct {
	Model         string `json:"model"`
	UpstreamModel string `json:"upstream_model"`
	ChannelID     uint64 `json:"channel_id"`
	ConfigID      uint64 `json:"config_id"`
	CredentialID  uint64 `json:"credential_id"`
	Forward       string `json:"forward,omitempty"`
	Protocol      string `json:"protocol"`
	Scope         string `json:"scope"`
	Revision      string `json:"revision"`
	Registration  string `json:"registration"`
	Ready         bool   `json:"ready"`
	Background    bool   `json:"background"`
}

func (r *Relay) bindingRedis() *redis.Client {
	if r.invRedis != nil {
		return r.invRedis
	}
	if counter, ok := r.rate.(redisRateCounter); ok {
		return counter.cli
	}
	return nil
}
func responseReference(orgID, keyID uint64, id string) string {
	return protocolDigest("responses", orgID, keyID, id)
}
func responseBindingKeys(orgID, keyID uint64, model, id string) []string {
	prefix := "laiai:response:{" + responseReference(orgID, keyID, id) + "}:"
	return []string{prefix + "model", prefix + protocolDigest(model)}
}

func responseScope(ch *Channel, p ProtocolProfile, credID uint64, enc string) string {
	return protocolDigest(ch.ID, ch.SelectedConfigID, ch.OwnerOrgID, ch.Provider, ch.BaseURL, ch.UpstreamPath, ch.DefaultForwardRuleID, ch.HeaderOverride, p.Project, p.Region, p.Deployment, p.Version, p.Model, credID, enc)
}

func newResponseBinding(e *protocolEnvelope, ch *Channel, p ProtocolProfile, id uint64, enc string) responseBinding {
	return responseBinding{
		Model: e.publicModel, UpstreamModel: p.Model, ChannelID: ch.ID, ConfigID: ch.SelectedConfigID, CredentialID: id,
		Protocol: p.Version, Scope: responseScope(ch, p, id, enc), Revision: p.Evidence.Fingerprint, Registration: e.requestID, Background: e.background,
	}
}
func (b *responseBinding) matches(ch *Channel, p ProtocolProfile, credID uint64, enc string) bool {
	return b.ChannelID == ch.ID && b.ConfigID == ch.SelectedConfigID && (b.CredentialID == 0 || b.CredentialID == credID) && b.UpstreamModel == p.Model && b.Protocol == p.Version && b.Scope == responseScope(ch, p, b.CredentialID, enc)
}

// Only pending -> ready for this exact registration is writable. A duplicate
// upstream ID, including across public models, must not refresh or take over a
// live binding. Neither reading nor branching consumes a parent.
var registerResponseScript = redis.NewScript(`
local prior = redis.call('GET',KEYS[1])
local value = redis.call('GET',KEYS[2])
if not prior and not value then
    redis.call('SET',KEYS[1],ARGV[1],'PX',ARGV[4])
    redis.call('SET',KEYS[2],ARGV[3],'PX',ARGV[4])
    return 1
end
if prior ~= ARGV[1] or not value then return 0 end
if value == ARGV[3] then return 1 end
if value ~= ARGV[2] then return 0 end
redis.call('SET',KEYS[2],ARGV[3],'KEEPTTL')
return 1
`)

var errBindingConflict = errors.New("relay: conflicting response reference")

func (r *Relay) putResponseBinding(ctx context.Context, e *protocolEnvelope, id string, ready bool) error {
	if !e.store || !validResponseID(id) {
		return nil
	}
	storageCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	ttl, err := r.reserveResponseReference(storageCtx, e, id)
	if err != nil {
		if errors.Is(err, errBindingConflict) {
			r.Log.Warn("response reference conflict", "request_id", e.requestID)
		}
		return err
	}
	cli := r.bindingRedis()
	if cli == nil {
		if e.background {
			return nil
		}
		return errors.New("relay: response store unavailable")
	}
	b := e.target
	b.Ready = false
	pending, _ := json.Marshal(b)
	b.Ready = ready
	value, _ := json.Marshal(b)
	keys := responseBindingKeys(e.orgID, e.keyID, e.publicModel, id)
	result, err := registerResponseScript.Run(storageCtx, cli, keys, e.publicModel, pending, value, ttl.Milliseconds()).Int()
	if err != nil {
		if e.background {
			return nil
		}
		return err
	}
	if result != 1 {
		r.Log.Warn("response reference conflict", "request_id", e.requestID)
		return errBindingConflict
	}
	return nil
}

func bindingNotFound() *protocolProblem {
	return &protocolProblem{http.StatusNotFound, "previous_response_not_found", "previous_response_id", "previous response not found"}
}
func bindingUnavailable() *protocolProblem {
	return &protocolProblem{http.StatusServiceUnavailable, "service_unavailable", "", "response store unavailable, retry later"}
}

func (r *Relay) lookupResponseBinding(ctx context.Context, key *identity.APIKey, model, id string) (*responseBinding, *protocolProblem) {
	if !validResponseID(id) {
		return nil, bindingNotFound()
	}
	cli := r.bindingRedis()
	if cli == nil {
		return nil, bindingUnavailable()
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	keys := responseBindingKeys(key.OrgID, key.ID, model, id)
	if model == "" {
		var err error
		model, err = cli.Get(ctx, keys[0]).Result()
		if errors.Is(err, redis.Nil) {
			return nil, bindingNotFound()
		}
		if err != nil {
			return nil, bindingUnavailable()
		}
		keys = responseBindingKeys(key.OrgID, key.ID, model, id)
	}
	values, err := cli.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, bindingUnavailable()
	}
	if len(values) != 2 || values[0] != model || values[1] == nil {
		return nil, bindingNotFound()
	}
	raw, ok := values[1].(string)
	var record responseBinding
	if !ok || len(raw) > 8192 || json.Unmarshal([]byte(raw), &record) != nil || record.Model != model || record.ChannelID == 0 || record.Scope == "" || record.Registration == "" {
		return nil, bindingUnavailable()
	}
	return &record, nil
}

// A continuation always rechecks the exact credential against live authority.
// A disabled last credential is not permission to reuse the legacy mirror.
func (r *Relay) boundCredential(ctx context.Context, ch *Channel, orgID, credentialID uint64, model string) (uint64, string, bool) {
	if ch.OwnerOrgID != 0 && ch.OwnerOrgID != orgID {
		return 0, "", false
	}
	if credentialID == 0 {
		if ch.SelectedConfigID != 0 {
			return 0, ch.CredentialEnc, ch.CredentialEnc != ""
		}
		var n int64
		if err := r.DB.WithContext(ctx).Model(&ChannelCredential{}).Where("channel_id=?", ch.ID).Count(&n).Error; err != nil || n != 0 {
			return 0, "", false
		}
		return 0, ch.CredentialEnc, ch.CredentialEnc != ""
	}
	var cred ChannelCredential
	err := r.DB.WithContext(ctx).Where("id=? AND channel_id=? AND status=?", credentialID, ch.ID, CredentialActive).First(&cred).Error
	if err != nil || cred.CredentialEnc == "" {
		return 0, "", false
	}
	return cred.ID, cred.CredentialEnc, true
}

func (r *Relay) selectProtocolCredential(ctx context.Context, e *protocolEnvelope, ch *Channel) (uint64, string, string, bool) {
	if e.decisions[endpointOf(ch)].profile.Evidence.Fingerprint != "" && !r.currentProtocolAccounts(ctx, ch) {
		return 0, "", "", false
	}
	if e.parent == nil {
		return r.selectCredentialResolved(ch)
	}
	id, enc, ok := r.boundCredential(ctx, ch, e.orgID, e.parent.CredentialID, e.publicModel)
	return id, enc, "", ok && e.parent.matches(ch, e.decisions[endpointOf(ch)].profile, id, enc)
}

func (r *Relay) planContinuation(ctx context.Context, key *identity.APIKey, e *protocolEnvelope, model string) *protocolProblem {
	if e.operation == ModeChat || e.operation == ModeResponsesWS {
		return nil
	}
	// Ordinary stateless calls require no Redis or additional database reads.
	if !e.store && e.previousID == "" {
		return nil
	}
	snap, err := loadRouteSnapshotWithKeyring(r.DB.WithContext(ctx), r.Keyring)
	if err != nil {
		return bindingUnavailable()
	}
	e.snapshot = snap
	if e.previousID == "" {
		return nil
	}
	if r.bindingRedis() == nil {
		// Preserve the original stateless-only error on a legacy deployment.
		_, d := r.protocolRoutes(snap, key, model, nil, e)
		if d.level != levelNative {
			return unavailableFeature("previous_response_id")
		}
	}
	b, _, problem := r.authorizedResponse(ctx, key, model, e.previousID)
	if problem != nil {
		return problem
	}
	if !b.Ready {
		return bindingNotFound()
	}
	e.parent = b
	return nil
}

func (a *nativeResponsesAdapter) recordBinding(c context.Context, res *nativeResponse) error {
	if !a.env.store || a.env.operation == ModeResponsesWS {
		return nil
	}
	return a.env.relay.putResponseBinding(c, a.env, res.ID, res.Status == "completed")
}

// The durable registration decides which source is authoritative. A missing
// synchronous cache entry is not permission to recreate the binding. A
// background reference never relies on the availability or contents of Redis.
func (r *Relay) authorizedResponse(ctx context.Context, key *identity.APIKey, model, id string) (*responseBinding, *responseJob, *protocolProblem) {
	if !validResponseID(id) {
		return nil, nil, bindingNotFound()
	}
	owner, err := responseOwner(r.DB.WithContext(ctx), key.OrgID, key.ID, id)
	if err != nil {
		return nil, nil, bindingUnavailable()
	}
	if owner == nil || !owner.Background {
		b, issue := r.lookupResponseBinding(ctx, key, model, id)
		if issue != nil {
			return nil, nil, issue
		}
		if owner == nil || b.Background || b.Registration != owner.Registration {
			return nil, nil, bindingNotFound()
		}
		return b, nil, nil
	}
	job, err := r.findResponse(ctx, key, id)
	if err != nil {
		return nil, nil, bindingUnavailable()
	}
	if job == nil || owner.Registration != job.RequestID {
		return nil, nil, bindingNotFound()
	}
	bound, err := job.binding()
	if err != nil {
		return nil, nil, bindingUnavailable()
	}
	if model != "" && bound.Model != model {
		return nil, nil, bindingNotFound()
	}
	return bound, job, nil
}
