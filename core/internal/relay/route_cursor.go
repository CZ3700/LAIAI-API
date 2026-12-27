package relay

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/laiai/laiai-next/core/internal/identity"
)

// A cursor is frozen for a single model in one logical request. Exclusions
// are per resource (parent, selected configuration or credential). Never
// reinterpret a transport attempt number as an index into filtered tiers.
type routeCursor struct {
	spec     attemptSpec
	effects  bool
	shadow   *Channel
	maxScans int

	relay             *Relay
	model, policy     string
	pref              *providerPref
	sticky            uint64
	affinity          affinityTarget
	strict            bool
	prefixHint        bool
	tiers             [][]*routedCandidate
	parents, targets  map[uint64]bool
	failedCredentials map[uint64]bool
	failedAccounts    map[uint64]map[string]bool
}

func newRouteCursor(r *Relay, key *identity.APIKey, s *routeSnapshot, model string, parents, targets map[uint64]bool, policy string, pref *providerPref, sticky uint64) *routeCursor {
	cursor := &routeCursor{relay: r, model: model, policy: policy, pref: pref, sticky: sticky, parents: parents, targets: targets}
	if s == nil || key == nil || !key.AllowsModel(model) || s.catalog.disabled[model] {
		return cursor
	}
	if cursor.parents == nil {
		cursor.parents = make(map[uint64]bool)
	}
	if cursor.targets == nil {
		cursor.targets = make(map[uint64]bool)
	}
	seen := make(map[uint64]bool)
	add := func(entries []*routedCandidate) {
		slices.SortStableFunc(entries, func(a, b *routedCandidate) int {
			if n := cmp.Compare(b.effectivePriority, a.effectivePriority); n != 0 {
				return n
			}
			if n := cmp.Compare(a.ch.ID, b.ch.ID); n != 0 {
				return n
			}
			return cmp.Compare(a.groupName, b.groupName)
		})
		var bucket []*routedCandidate
		for _, cand := range entries {
			if seen[cand.ch.ID] {
				continue
			}
			seen[cand.ch.ID] = true
			cursor.maxScans += max(1, len(cand.ch.subTargets), len(cand.ch.Credentials))
			if len(bucket) > 0 && cand.effectivePriority != bucket[0].effectivePriority {
				cursor.tiers = append(cursor.tiers, bucket)
				bucket = nil
			}
			bucket = append(bucket, cand)
		}
		if len(bucket) > 0 {
			cursor.tiers = append(cursor.tiers, bucket)
		}
	}
	if key.OrgID != 0 {
		var byok []*routedCandidate
		for _, ch := range s.byokByOrg[key.OrgID] {
			if ch.OwnerOrgID != key.OrgID || !ch.ServesModel(model) {
				continue
			}
			c := &routedCandidate{ch: ch, groupName: "byok", effectivePriority: ch.Priority, effectiveWeight: ch.Weight}
			if eligible := staticCandidate(c, pref); eligible != nil {
				byok = append(byok, eligible)
			}
		}
		add(byok)
	}
	add(s.eligibleCandidates(key, model, nil, nil, pref))
	return cursor
}

func (c *routeCursor) next(ctx context.Context) (*Channel, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	for _, tier := range c.tiers {
		ready := make([]*routedCandidate, 0, len(tier))
		sticky := c.sticky
		for _, cand := range tier {
			if c.parents[cand.ch.ID] {
				continue
			}
			if sel := c.remainingCandidate(cand); sel != nil {
				if c.affinity.Parent != 0 {
					if match := c.matchAffinity(sel); match != nil {
						sel = match
					} else if c.strict {
						continue
					} else if sel.ch.ID == sticky {
						sticky = 0
					}
				}
				ready = append(ready, sel)
			}
		}
		if len(ready) == 0 {
			continue
		}
		if ch := c.chooseTier(ready, sticky); ch != nil {
			for _, parent := range tier {
				if parent.ch.ID == ch.ID {
					ch.subTargets = parent.ch.subTargets
					break
				}
			}
			return ch, nil
		}
	}
	return nil, ErrNoChannel
}

// A credential rejection may try a sibling key on the same target. This
// does not change the shared channel's weight or mutate the snapshot.
func (c *routeCursor) fail(ch *Channel, credID uint64, credentialOnly bool) {
	// Repeated references to an upstream must not revive a rejected
	// account. A different explicit account on that upstream is still valid.
	if cfg := finalConfigID(ch); credentialOnly && cfg != 0 {
		enc := ch.CredentialEnc
		if len(ch.Credentials) > 0 {
			idx := slices.IndexFunc(ch.Credentials, func(k ChannelCredential) bool { return k.ID == credID })
			if idx < 0 {
				c.parents[ch.ID] = true
				return
			}
			enc = ch.Credentials[idx].CredentialEnc
		}
		if c.failedAccounts == nil {
			c.failedAccounts = make(map[uint64]map[string]bool)
		}
		if c.failedAccounts[cfg] == nil {
			c.failedAccounts[cfg] = make(map[string]bool)
		}
		c.failedAccounts[cfg][credentialDigest(enc)] = true
		return
	}
	if credentialOnly && credID != 0 && ch.SelectedConfigID == 0 {
		if c.failedCredentials == nil {
			c.failedCredentials = map[uint64]bool{}
		}
		c.failedCredentials[credID] = true
		for _, cred := range ch.Credentials {
			if !c.failedCredentials[cred.ID] && cred.Status == CredentialActive {
				return
			}
		}
	}
	MarkAttemptFailed(ch, c.parents, c.targets)
}

// Static checks apply to the actual provider and credential scope. Neither
// instantaneous overload nor breaker state removes a model from discovery.
func staticCandidate(c *routedCandidate, pref *providerPref) *routedCandidate {
	if c == nil || c.ch == nil {
		return nil
	}
	ch := c.ch
	if len(ch.subTargets) == 0 {
		if ch.hasSubRelations || ch.credentialUnavailable || !pref.allows(ch.Provider) {
			return nil
		}
		return c
	}
	cp := *ch
	cp.subTargets = make([]ChannelSubTargetMeta, 0, len(ch.subTargets))
	seen := make(map[uint64]bool)
	for _, s := range ch.subTargets {
		if s.ConfigID == 0 || seen[s.ConfigID] || !hasTargetIdentity(ch, s) {
			continue
		}
		if !pref.allows(targetProvider(ch, s)) {
			continue
		}
		seen[s.ConfigID] = true
		cp.subTargets = append(cp.subTargets, s)
	}
	if len(cp.subTargets) == 0 {
		return nil
	}
	out := *c
	out.ch = &cp
	return &out
}

func targetProvider(parent *Channel, s ChannelSubTargetMeta) string {
	if strings.TrimSpace(s.ProviderType) != "" {
		return mapCompatProviderToRelay(s.ProviderType)
	}
	return parent.Provider
}

func candidateForAttempt(c *routedCandidate, pref *providerPref, targets, credentials map[uint64]bool) *routedCandidate {
	cursor := routeCursor{pref: pref, targets: targets, failedCredentials: credentials}
	return cursor.remainingCandidate(c)
}

func (c *routeCursor) rejectedAccount(cfg uint64, enc string) bool {
	rejected := c.failedAccounts[cfg]
	return len(rejected) > 0 && rejected[credentialDigest(enc)]
}

func (cursor *routeCursor) remainingCandidate(c *routedCandidate) *routedCandidate {
	ch := c.ch
	cfg := finalConfigID(ch)
	if len(ch.subTargets) == 0 {
		if cfg != 0 && cursor.targets[cfg] {
			return nil
		}
		if len(ch.Credentials) == 0 && cursor.rejectedAccount(cfg, ch.CredentialEnc) {
			return nil
		}
		if len(cursor.failedCredentials) == 0 && len(cursor.failedAccounts[cfg]) == 0 {
			return c
		}
	}
	pref := cursor.pref
	view := *ch
	first := false
	if len(ch.subTargets) > 0 {
		rank := 0
		var best ChannelSubTargetMeta
		view.subTargets = make([]ChannelSubTargetMeta, 0, len(ch.subTargets))
		for _, sub := range ch.subTargets {
			if cursor.targets[sub.ConfigID] || cursor.rejectedAccount(sub.ConfigID, cmp.Or(sub.APIKeyEnc, ch.CredentialEnc)) {
				continue
			}
			provider := targetProvider(ch, sub)
			order := 0
			if pref != nil {
				order = pref.rank(provider)
			}
			if !first || order < rank {
				view.subTargets = view.subTargets[:0]
				best, rank, first = sub, order, true
			}
			if order != rank {
				continue
			}
			if sub.Priority > best.Priority {
				best = sub
			}
			view.subTargets = append(view.subTargets, sub)
		}
		if !first {
			return nil
		}
		// Preference sorting is performed on providers, never on the name of
		// a high-availability group. Hydration still uses the real parent.
		if pref != nil && len(pref.order) > 0 {
			view.preferenceProvider = targetProvider(ch, best)
		}
	} else if len(ch.Credentials) > 0 {
		view.Credentials = make([]ChannelCredential, 0, len(ch.Credentials))
		for _, cred := range ch.Credentials {
			if !cursor.failedCredentials[cred.ID] && !cursor.rejectedAccount(cfg, cred.CredentialEnc) {
				view.Credentials = append(view.Credentials, cred)
			}
		}
		if len(view.Credentials) == 0 {
			return nil
		}
	}
	selected := *c
	selected.ch = &view
	return &selected
}

// Directory lookups cannot start a worker or pick a random backend. Walk
// accessible tiers in order and project each parent onto authorized children.
func (s *routeSnapshot) directoryCandidate(key *identity.APIKey, model string, store *ExtensionStore) *Channel {
	allowed := func(ch *Channel, configID uint64, provider string) bool {
		if ch.Converter != "" {
			return ValidConverter(ch.Converter)
		}
		if nativeProvider(provider) {
			return true
		}
		if !validExtensionConfig(ch) {
			return false
		}
		scope := ExtensionScope{OrgID: key.OrgID, ChannelID: ch.ID, ConfigID: configID, Model: model}
		for _, op := range []string{"chat.text", "video.task"} {
			if _, ok := s.extensions.route(store, extensionTarget{ExtensionScope: scope, Operation: op}, provider); ok {
				return true
			}
		}
		return false
	}
	cursor := newRouteCursor(nil, key, s, model, nil, nil, "", nil, 0)
	for _, tier := range cursor.tiers {
		for _, candidate := range tier {
			if target := projectCandidate(candidate, allowed); target != nil {
				return target.ch
			}
		}
	}
	return nil
}

func (s *routeSnapshot) visibleModels(key *identity.APIKey, store *ExtensionStore) map[string]string {
	out := make(map[string]string)
	if key == nil {
		return out
	}
	models := make(map[string]struct{}, len(s.autoByModel))
	for m := range s.autoByModel {
		models[m] = struct{}{}
	}
	for _, ch := range s.byokByOrg[key.OrgID] {
		for m := range ch.modelRuleMap {
			models[m] = struct{}{}
		}
		if ch.compiled != nil {
			for m := range ch.compiled.modelSet {
				models[m] = struct{}{}
			}
		}
	}
	for m := range models {
		ch := s.directoryCandidate(key, m, store)
		if ch == nil {
			continue
		}
		provider := ch.Provider
		if len(ch.subTargets) > 0 {
			best := ch.subTargets[0]
			for _, sub := range ch.subTargets[1:] {
				if sub.Priority > best.Priority || sub.Priority == best.Priority && sub.ConfigID < best.ConfigID {
					best = sub
				}
			}
			provider = targetProvider(ch, best)
		}
		out[m] = provider
	}
	return out
}
