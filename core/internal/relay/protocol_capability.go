package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
)

// ProtocolProfile is scoped to one *materialized* endpoint and one operation.
// Store these in channels.config_json.protocols. A single probe run verifies the
// whole set, so each feature inherits its evidence version/date atomically.
type ProtocolProfile struct {
	ObjectGrants     []ProtocolObjectGrant      `json:"object_grants,omitempty"`
	ConfigID         uint64                     `json:"config_id"`
	Provider         string                     `json:"provider"`
	Project          string                     `json:"project"`
	Region           string                     `json:"region"`
	Deployment       string                     `json:"deployment"`
	Model            string                     `json:"model"`
	Version          string                     `json:"version"`
	Operation        RelayMode                  `json:"operation"`
	Features         map[string]ProtocolFeature `json:"features"`
	StoreOrgs        []uint64                   `json:"store_orgs,omitempty"`
	RetentionSeconds int                        `json:"retention_seconds,omitempty"`
	MaxStreams       int                        `json:"max_streams,omitempty"`
	Suspended        bool                       `json:"suspended,omitempty"`
	Evidence         ProtocolEvidence           `json:"evidence"`
}
type ProtocolFeature struct {
	Level   string   `json:"level"`
	Depends []string `json:"depends,omitempty"`
}
type ProtocolEvidence struct {
	Version     string `json:"version"`
	Date        string `json:"date"`
	Fingerprint string `json:"fingerprint"`
}

const (
	levelNative          = "native"
	levelConverted       = "converted"
	levelUnsupported     = "unsupported"
	levelUnknown         = "unknown"
	protocolProbeVersion = "relay-synthetic-v3"
)

// ProtocolPolicy only narrows a verified configuration. Store is always opt-in
// per project, per organization, and per request.
type ProtocolPolicy struct {
	DisableInteractions bool
	DisableCount        bool
	DisableCacheMapping bool
	ProbeMode           string
	DisableDirectory    bool
	DisableNative       bool
	DisableCompact      bool
	DisableAutoCompact  bool
	DisableWebSocket    bool
	DisablePrewarm      bool
	DisableMultiplex    bool
	StopNewBindings     bool
}

type protocolState struct {
	capacity    atomic.Pointer[ResponseCapacity]
	mu          sync.Mutex
	connections map[uint64]int
	policy      atomic.Pointer[ProtocolPolicy]
}

func (r *Relay) SetProtocolPolicy(policy ProtocolPolicy) { r.protocol.policy.Store(&policy) }
func (r *Relay) protocolPolicy() ProtocolPolicy {
	if p := r.protocol.policy.Load(); p != nil {
		return *p
	}
	return ProtocolPolicy{}
}

func protocolVersion(op RelayMode) string {
	switch op {
	case ModeGeminiCount, ModeGeminiGenerate, ModeInteractions:
		return "v1beta"
	case ModeMessagesCount:
		return anthropicVersion
	case ModeChat, ModeResponses, ModeResponsesCompact, ModeResponsesWS:
		return "v1"
	case ModeArkResponses:
		return "v3"
	}
	return ""
}

func protocolDigest(fields ...any) string {
	data, _ := json.Marshal(fields)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (p ProtocolProfile) fingerprint(ch *Channel) string {
	p.Evidence.Fingerprint = ""
	p.Suspended = false // draining a route cannot promote an unverified profile
	return protocolDigest(p, ch.ID, ch.SelectedConfigID, ch.OwnerOrgID, ch.Provider, ch.Converter, ch.BaseURL, ch.UpstreamPath, ch.DefaultForwardRuleID, ch.ModelMapping, ch.ParamOverride, ch.HeaderOverride, ch.CredentialEnc, ch.Proxy, ch.CredentialMode, activeProtocolAccounts(ch))
}

func (p ProtocolProfile) validate(ch *Channel) error {
	if p.Provider != ch.Provider || p.ConfigID != ch.SelectedConfigID || strings.TrimSpace(p.Model) == "" || p.Version == "" || !supportedProtocolVersion(p.Operation, p.Version) || p.Project == "" || p.Region == "" || p.Deployment == "" {
		return errors.New("protocol profile does not identify an endpoint")
	}
	profile, known := ProfileFor(ch.Provider)
	if !known || profile.TaskOnly || ch.Provider == ProviderAdvancedCustom {
		return errors.New("unsupported protocol provider")
	}
	if p.Operation == ModeArkResponses && profile.Adapter != "volcengine" {
		return errors.New("wrong Ark provider")
	}
	if p.Operation == ModeGeminiGenerate {
		if profile.Adapter != "gemini" || p.Features["text"].Level != levelNative || len(activeProtocolAccounts(ch)) != 1 {
			return errors.New("invalid GenerateContent resource profile")
		}
		for k, f := range p.Features {
			if f.Level == levelNative && k != "text" && k != "stream" {
				return errors.New("invalid GenerateContent resource feature")
			}
		}
	} else if p.Operation == ModeInteractions {
		if profile.Adapter != "gemini" || p.Features["text"].Level != levelNative {
			return errors.New("invalid Interactions profile")
		}
		if p.Features["previous_interaction_id"].Level == levelNative && p.Features["store"].Level != levelNative {
			return errors.New("interaction continuation requires storage")
		}
	} else if isCounter(p.Operation) {
		if profile.Adapter != countFamily(p.Operation) || len(p.Features) != 1 || p.Features["text"].Level != levelNative {
			return errors.New("invalid token counting profile")
		}
	} else if p.Operation != ModeChat && p.Operation != ModeArkResponses && profile.Adapter != "openai-responses" && profile.Adapter != "openai" {
		return errors.New("wrong Responses provider")
	}
	if len(p.ObjectGrants) > 4096 {
		return errors.New("too many protocol object grants")
	}
	for _, g := range p.ObjectGrants {
		if b, err := hex.DecodeString(g.Digest); err != nil || len(b) != sha256.Size || g.OrgID == 0 || g.KeyID == 0 || strings.TrimSpace(g.Type) == "" {
			return errors.New("invalid protocol object grant")
		}
	}
	if len(p.Features) == 0 || len(p.Features) > 128 || p.RetentionSeconds < 0 || p.RetentionSeconds > 365*86400 || p.MaxStreams < 0 || p.MaxStreams > 1024 {
		return errors.New("invalid protocol limits")
	}
	base := p.Features["text"].Level
	if base != levelNative && base != levelConverted {
		return errors.New("missing protocol text contract")
	}
	if base == levelConverted && p.Operation != ModeResponses && p.Operation != ModeChat {
		return errors.New("operation requires native transport")
	}
	visiting, done := map[string]bool{}, map[string]bool{}
	var check func(string) error
	check = func(name string) error {
		if done[name] {
			return nil
		}
		f, ok := p.Features[name]
		if visiting[name] || !ok || name == "" || len(name) > 96 || len(f.Depends) > 16 {
			return errors.New("invalid feature dependency")
		}
		switch f.Level {
		case levelNative, levelConverted:
			if f.Level != base {
				return errors.New("mixed transports in protocol profile")
			}
		case levelUnsupported, levelUnknown:
		default:
			return errors.New("invalid feature support level")
		}
		visiting[name] = true
		for _, dep := range f.Depends {
			if err := check(dep); err != nil {
				return err
			}
			if f.Level == base && p.Features[dep].Level != base {
				return errors.New("unavailable protocol dependency")
			}
		}
		delete(visiting, name)
		done[name] = true
		return nil
	}
	for name, f := range p.Features {
		if err := check(name); err != nil {
			return err
		}
		if f.Level != base {
			continue
		}
		if strings.HasPrefix(name, "tools.") && p.Features["tools"].Level != base {
			return errors.New("missing tools dependency")
		}
		if name == "background" && (p.Operation != ModeResponses || p.Features["store"].Level != levelNative) {
			return errors.New("background requires storage")
		}
		if name == "store" && (len(p.StoreOrgs) == 0 || p.RetentionSeconds == 0 || slices.Contains(p.StoreOrgs, 0)) {
			return errors.New("storage requires an explicit project policy")
		}
		if name == "multiplex" && (p.MaxStreams < 2 || p.Operation != ModeResponsesWS) {
			return errors.New("invalid multiplex limit")
		}
		if name == "prewarm" && p.Operation != ModeResponsesWS {
			return errors.New("invalid prewarm operation")
		}
		if base == levelConverted && !bridgeFeature(name) {
			return errors.New("unsupported bridge feature")
		}
	}
	return nil
}

// ProbeProtocol runs a supplied synthetic verifier for every offered capability.
// Only names go to the verifier. It receives no request, key, endpoint, or
// history. It must check the fixture's wire result and fail on any discrepancy.
// A failed/partial run never returns a usable profile.
func ProbeProtocol(ctx context.Context, ch *Channel, p ProtocolProfile, now time.Time, verify func(context.Context, RelayMode, string, string) error) (ProtocolProfile, error) {
	if ch == nil || verify == nil || now.IsZero() {
		return ProtocolProfile{}, errors.New("protocol verification required")
	}
	if err := p.validate(ch); err != nil {
		return ProtocolProfile{}, err
	}
	names := make([]string, 0, len(p.Features))
	for name, f := range p.Features {
		if f.Level == levelNative || f.Level == levelConverted {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return ProtocolProfile{}, err
		}
		if err := verify(ctx, p.Operation, p.Model, name); err != nil {
			return ProtocolProfile{}, fmt.Errorf("probe %s: %w", name, err)
		}
	}
	p.Evidence = ProtocolEvidence{Version: protocolProbeVersion, Date: now.UTC().Format(time.DateOnly)}
	p.Evidence.Fingerprint = p.fingerprint(ch)
	return p, nil
}

func bridgeFeature(feature string) bool {
	switch feature {
	case "text", "stream", "tools", "json_schema", "reasoning_effort", "image", "image_detail", "parallel_tool_calls", "metadata", "service_tier":
		return true
	}
	return false
}

func supportedProtocolVersion(op RelayMode, version string) bool {
	return version != "" && (version == protocolVersion(op) || version == anthropicModernVersion && op == ModeMessagesCount || version == "v1" && (op == ModeGeminiCount || op == ModeGeminiGenerate || op == ModeInteractions))
}

func lookupProfile(ch *Channel, model string, op RelayMode) (ProtocolProfile, bool) {
	return lookupProfileVersion(ch, model, op, protocolVersion(op))
}
func lookupProfileVersion(ch *Channel, model string, op RelayMode, version string) (ProtocolProfile, bool) {
	var cfg struct {
		Protocols []ProtocolProfile `json:"protocols"`
	}
	if ch.ConfigJSON == "" || ch.ConfigJSON == "{}" {
		return ProtocolProfile{}, false
	}
	if err := json.Unmarshal([]byte(ch.ConfigJSON), &cfg); err != nil || len(cfg.Protocols) > 512 {
		return ProtocolProfile{}, true
	}
	var found *ProtocolProfile
	for i := range cfg.Protocols {
		p := &cfg.Protocols[i]
		if p.ConfigID != ch.SelectedConfigID || p.Model != model || p.Operation != op || p.Version != version && supportedProtocolVersion(op, p.Version) {
			continue
		}
		if found != nil || p.validate(ch) != nil || p.Evidence.Version != protocolProbeVersion || p.fingerprint(ch) != p.Evidence.Fingerprint {
			return ProtocolProfile{}, true
		}
		if _, err := time.Parse(time.DateOnly, p.Evidence.Date); err != nil {
			return ProtocolProfile{}, true
		}
		found = p
	}
	if found != nil {
		return *found, true
	}
	return ProtocolProfile{}, false
}

type protocolRequirement struct {
	feature string
	param   string
}
type protocolDecision struct {
	level   string
	missing string
	profile ProtocolProfile
}
type protocolEndpoint struct{ channel, config uint64 }

func endpointOf(ch *Channel) protocolEndpoint { return protocolEndpoint{ch.ID, ch.SelectedConfigID} }

func (r *Relay) protocolDecisionFor(ch *Channel, model string, key *identity.APIKey, env *protocolEnvelope) protocolDecision {
	if AppChatProvider(ch.Provider) {
		if _, found := env.chatInput["user"]; found && (ch.AppUserMode() != scopedAppUser || key == nil || key.ID == 0 || key.OrgID == 0 || len(r.affinitySecret) == 0) {
			return protocolDecision{level: levelUnsupported, missing: "user"}
		}
	}
	if ch.fixedChatTarget() && (env.operation != ModeChat || env.vendor != nil || !ch.admitsFixedChat(model)) {
		return protocolDecision{level: levelUnsupported, missing: "operation"}
	}
	if LegacyTextConverter(ch.Converter) {
		if _, missing := projectLegacyText(ch.Converter, r.ResolveUpstreamModel(ch, model), env.chatInput); missing != "" {
			return protocolDecision{level: levelUnsupported, missing: missing}
		}
	}
	if ch.Provider == ProviderSparkWS {
		if _, missing := projectSpark(r.ResolveUpstreamModel(ch, model), env.chatInput); missing != "" {
			return protocolDecision{level: levelUnsupported, missing: missing}
		}
	}
	if v := env.vendor; v != nil {
		if v.interactions {
			return r.interactionDecision(ch, model, key, env)
		}
		if v.family == "gemini" {
			return r.googleResourceDecision(ch, model, key, env)
		}
		return v.decision(ch, env)
	}
	op := env.operation
	if isCounter(op) && env.policy.DisableCount || op == ModeInteractions && env.policy.DisableInteractions {
		return protocolDecision{level: levelUnsupported, missing: "operation"}
	}
	version := env.version
	if version == "" {
		version = protocolVersion(op)
	}
	p, configured := lookupProfileVersion(ch, r.ResolveUpstreamModel(ch, model), op, version)
	if configured && p.Evidence.Fingerprint != "" && !r.directProtocolTarget(ch, model, p, env.inboundPath) {
		return protocolDecision{level: levelUnknown, missing: "operation"}
	}
	level := p.Features["text"].Level
	if ch.fixedChatTarget() && configured && (level != levelConverted || env.directory) {
		return protocolDecision{level: levelUnknown, missing: "operation"}
	}
	if env.policy.DisableNative && op != ModeChat {
		configured = false
	}
	if !configured {
		switch op {
		case ModeChat:
			level = levelNative
			if _, ok := adapterForChannel(ch).(openaiAdapter); !ok {
				level = levelConverted
			}
		case ModeResponses, ModeArkResponses:
			// Existing clients also use /api/v3/responses as a stateless
			// compatibility URL. This never advertises native Ark support.
			level = levelConverted
		default:
			return protocolDecision{level: levelUnknown, missing: "operation"}
		}
		// Legacy dispatch knows a lossless compatibility subset. That alone
		// is not evidence about a specific account's feature support.
		if env.directory {
			if level == levelConverted {
				for _, req := range env.required {
					if !bridgeFeature(req.feature) {
						return protocolDecision{level: levelUnsupported, missing: req.param}
					}
				}
			}
			return protocolDecision{level: levelUnknown, missing: "operation"}
		}
		p = ProtocolProfile{}
	}
	if level == "" {
		return protocolDecision{level: levelUnknown, missing: "operation"}
	}
	// A previous response is scoped to the original storage grant. Draining
	// new bindings leaves existing ones readable, revocation never does.
	if env.parent != nil && op != ModeResponsesWS {
		original := p
		if op == ModeResponsesCompact {
			original, _ = lookupProfile(ch, env.parent.UpstreamModel, ModeResponses)
			if !r.directProtocolTarget(ch, model, original, "") {
				return protocolDecision{level: levelUnsupported, missing: "previous_response_id"}
			}
		}
		if original.Features["store"].Level != levelNative || !slices.Contains(original.StoreOrgs, key.OrgID) || original.Suspended {
			return protocolDecision{level: levelUnsupported, missing: "previous_response_id"}
		}
	}
	result := protocolDecision{level: level, profile: p}
	if op == ModeResponsesCompact && env.policy.DisableCompact || op == ModeResponsesWS && env.policy.DisableWebSocket {
		return protocolDecision{level: levelUnsupported, missing: "operation"}
	}
	if param := env.conversionMissing(adapterForChannel(ch), level); param != "" {
		return protocolDecision{level: levelUnsupported, missing: param}
	}
	for _, req := range env.required {
		supported := p.Features[req.feature].Level == level
		if !configured {
			supported = bridgeFeature(req.feature) || op == ModeChat && level == levelNative && isNativeChatFeature(req.feature)
		}
		if req.feature == "reasoning_effort" && p.Features["reasoning"].Level == level {
			supported = true
		}
		switch req.feature {
		case "previous_interaction_id":
			supported = supported && slices.Contains(p.StoreOrgs, key.OrgID)
		case "store", "background":
			supported = supported && slices.Contains(p.StoreOrgs, key.OrgID) && !env.policy.StopNewBindings
		case "prewarm":
			supported = supported && !env.policy.DisablePrewarm
		case "multiplex":
			supported = supported && !env.policy.DisableMultiplex
		case "context_management", "compact_threshold", "item.compaction_trigger":
			supported = supported && !env.policy.DisableAutoCompact
		}
		if !supported {
			return protocolDecision{level: levelUnsupported, missing: req.param}
		}
	}
	for _, obj := range env.objects {
		grant := ProtocolObjectGrant{OrgID: key.OrgID, KeyID: key.ID, Type: obj.kind, Digest: obj.digest}
		if !slices.Contains(p.ObjectGrants, grant) {
			return protocolDecision{level: levelUnsupported, missing: obj.param}
		}
	}
	return result
}

// Restrict a private projection, never the shared routing cache. Filter *each*
// hydrated HA target, then hand the surviving parents and their weights back to
// the existing policy picker. No union across providers, credentials or groups.
func (r *Relay) protocolRoutes(s *routeSnapshot, key *identity.APIKey, model string, pref *providerPref, e *protocolEnvelope) (*routeSnapshot, protocolDecision) {
	view := *s
	view.byGroupModel = make(map[routeGroupModelKey][]*routedCandidate)
	view.byokByOrg = make(map[uint64][]*Channel)
	view.autoByModel = make(map[string][]*routedCandidate)
	e.decisions = make(map[protocolEndpoint]protocolDecision)
	best := protocolDecision{level: levelUnknown}
	var unavailable bool
	e.demand.oversized = false
	e.demand.limited = false
	consider := func(ch *Channel) {
		if ch == nil || pref != nil && !pref.allows(ch.Provider) {
			return
		}
		if !r.acceptsChatCandidate(s, key, model, e, ch) {
			unavailable = true
			return
		}
		d := r.protocolDecisionFor(ch, model, key, e)
		if d.level == levelNative || d.level == levelConverted {
			if field := e.cloudMissing(ch, r.ResolveUpstreamModel(ch, model), adapterForChannel(ch), e.demand.body); field != "" {
				d = protocolDecision{level: levelUnsupported, missing: field}
			}
		}
		if d.level != levelNative && d.level != levelConverted {
			if best.level == levelUnknown || best.level == levelUnsupported && best.missing == "operation" {
				best = d
			}
			return
		}
		if e.parent != nil && (ch.ID != e.parent.ChannelID || ch.SelectedConfigID != e.parent.ConfigID || d.level != levelNative) {
			return
		}
		if d.profile.Suspended {
			unavailable = true
			return
		}
		if e.demand.body != nil {
			physical := r.ResolveUpstreamModel(ch, model)
			output := e.demand.output
			// Native vendor requests keep their original payload, so a Chat
			// converter's defaults and suffix rewrite do not apply.
			if e.vendor == nil || d.level != levelNative {
				var field string
				output, field = e.demand.effectiveOutput(ch, physical)
				if field != "" {
					if best.level == levelUnknown || best.level == levelUnsupported {
						best = protocolDecision{level: levelUnsupported, missing: field}
					}
					return
				}
			}
			if !e.demand.fits(s, ch, physical, output) {
				return
			}
		}
		if best.level != levelNative || d.level == levelNative && best.profile.Evidence.Date < d.profile.Evidence.Date {
			best = d
		}
		e.decisions[endpointOf(ch)] = d
	}
	// Prefer a verified native Responses route to any compatibility
	// bridge. Apply the normal routing policy among the eligible native
	// endpoints, including individual hydrated sub-targets.
	candidates := s.eligibleCandidates(key, model, nil, nil, nil)
	byok := make([]*routedCandidate, 0, len(s.byokByOrg[key.OrgID]))
	for _, ch := range s.byokByOrg[key.OrgID] {
		if key.OrgID != 0 && ch.ServesModel(model) {
			byok = append(byok, &routedCandidate{ch: ch, groupName: "byok"})
		}
	}
	evaluate := func(cand *routedCandidate) {
		if len(cand.ch.subTargets) == 0 {
			consider(cand.ch)
			return
		}
		for _, sub := range cand.ch.subTargets {
			consider(hydrateSubTarget(cand.ch, sub, cand))
		}
	}
	for _, cand := range candidates {
		evaluate(cand)
	}
	for _, cand := range byok {
		evaluate(cand)
	}
	if (e.operation == ModeResponses || e.operation == ModeArkResponses || e.vendor != nil) && best.level == levelNative {
		for endpoint, d := range e.decisions {
			if d.level != levelNative {
				delete(e.decisions, endpoint)
			}
		}
	}
	project := func(cand *routedCandidate) *routedCandidate {
		return projectCandidate(cand, func(ch *Channel, configID uint64, _ string) bool {
			_, ok := e.decisions[protocolEndpoint{ch.ID, configID}]
			return ok
		})
	}
	for _, c := range candidates {
		if hit := project(c); hit != nil {
			k := routeGroupModelKey{group: c.groupName, model: model}
			view.byGroupModel[k] = append(view.byGroupModel[k], hit)
			view.autoByModel[model] = append(view.autoByModel[model], hit)
		}
	}
	for _, candidate := range byok {
		if hit := project(candidate); hit != nil {
			view.byokByOrg[key.OrgID] = append(view.byokByOrg[key.OrgID], hit.ch)
		}
	}
	if len(e.decisions) == 0 && unavailable {
		best = protocolDecision{level: levelUnknown, missing: "availability"}
	}
	return &view, best
}

func (r *Relay) HandleCapabilities(c *gin.Context) {
	protocolRequestID(c)
	c.Header("Cache-Control", "private, no-store")
	policy := r.protocolPolicy()
	if policy.DisableDirectory {
		relayErr(c, http.StatusNotFound, "not found")
		return
	}
	key, err := identity.VerifyKey(r.DB.WithContext(c.Request.Context()), ExtractAPIKey(c), r.Now())
	if err != nil {
		relayErr(c, http.StatusUnauthorized, "invalid api key")
		return
	}
	entry := r.authenticatedLog(c, key, "capabilities", "openai", false, r.Now())
	defer entry.rejected()
	model := strings.TrimSpace(c.Query("model"))
	entry.inv.Model = model
	op := RelayMode(c.Query("operation"))
	if model == "" || len(model) > 256 || len(op) > 64 || len(c.Query("requires")) > 1024 {
		relayErr(c, 400, "invalid capability query")
		return
	}
	if !key.AllowsModel(model) || !key.AllowsIP(c.ClientIP()) {
		relayErr(c, 403, "model is not allowed")
		return
	}
	// A capability proof is bound to the live target, including its current
	// credential. Check its price, reachability and evidence on one fresh
	// primary snapshot, even during a missed invalidation.
	ctx := c.Request.Context()
	snap, err := loadRouteSnapshotFor(r.DB.WithContext(ctx), r.Keyring, r.Extensions)
	if err != nil || r.checkViewAccess(ctx, key, snap) != nil {
		relayErr(c, 503, "model catalog unavailable")
		return
	}
	if (snap.catalog.prices[model] == nil && snap.catalog.bindings[model] == nil) ||
		snap.directoryCandidate(key, model, r.Extensions) == nil {
		relayErr(c, 404, "model not found")
		return
	}
	version := c.DefaultQuery("version", protocolVersion(op))
	if c.Query("version") != "" && !supportedProtocolVersion(op, version) {
		relayErr(c, 400, "unsupported protocol version")
		return
	}
	e := &protocolEnvelope{operation: op, policy: policy, directory: true, version: version}
	for f := range strings.SplitSeq(c.Query("requires"), ",") {
		if name := strings.TrimSpace(f); name != "" {
			e.require(name, name)
		}
	}
	_, d := r.protocolRoutes(snap, key, model, nil, e)
	limits := gin.H{}
	if d.profile.MaxStreams > 0 && d.profile.Features["multiplex"].Level == levelNative && !policy.DisableMultiplex {
		limits["max_streams"] = min(d.profile.MaxStreams, 8)
	}
	if slices.Contains(d.profile.StoreOrgs, key.OrgID) && d.profile.RetentionSeconds > 0 && d.profile.Features["store"].Level == levelNative && !policy.StopNewBindings {
		limits["retention_seconds"] = min(d.profile.RetentionSeconds, 86400)
	}
	c.JSON(200, gin.H{"model": model, "operation": op, "support": d.level, "verified": d.profile.Evidence.Date != "", "evidence_date": d.profile.Evidence.Date, "limits": limits})
}
