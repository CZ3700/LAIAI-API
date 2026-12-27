package relay

import (
	"context"
	"sync"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"gorm.io/gorm"
)

// Only verified, non-executable routing metadata survives the read transaction.
// Neither this snapshot nor a positive eligibility check can authorize a send.
type extensionRoute struct {
	key                       forward.AdapterKey
	input                     *forward.Mapping
	digest, signer, publicKey string
	workerDigest              string
	approvedUntil             int64
	stream, needsWorker       bool
}

type ExtensionSnapshot struct {
	bindings map[extensionTarget]ExtensionBinding
	routes   map[extensionTarget]extensionRoute
}

// LoadExtensionSnapshot reads bindings and their manifests in the caller's
// read-only route transaction. Pin and Check revalidate live authority.
func LoadExtensionSnapshot(tx *gorm.DB) (*ExtensionSnapshot, error) {
	return NewExtensionStore(tx).snapshot(tx)
}

func (s *ExtensionStore) snapshot(tx *gorm.DB) (*ExtensionSnapshot, error) {
	snapshot := &ExtensionSnapshot{bindings: map[extensionTarget]ExtensionBinding{}, routes: map[extensionTarget]extensionRoute{}}
	if s == nil || len(s.keys) == 0 || tx.Dialector.Name() == "sqlite" && !tx.Migrator().HasTable(&ExtensionBinding{}) {
		return snapshot, nil
	}
	var bindings []ExtensionBinding
	if err := tx.Where("digest <> ''").Find(&bindings).Error; err != nil || len(bindings) == 0 {
		return snapshot, err
	}

	// A package may serve many tenants. Validate it once, and discard its
	// contents before reading the next one. A broken package cannot take down
	// unrelated native routes.
	rows, err := tx.Model(&ExtensionVersion{}).Where(`digest IN (
		SELECT digest FROM adapter_bindings WHERE digest <> ''
		UNION SELECT previous_digest FROM adapter_bindings
		WHERE digest <> '' AND previous_digest <> '' AND rollout_bps < 10000
	)`).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := map[string]extensionRoute{}
	workerReady := sync.OnceValue(s.worker.HasTrustedExecutable)
	for rows.Next() {
		var v ExtensionVersion
		if err := tx.ScanRows(rows, &v); err != nil {
			return nil, err
		}
		_, ad, err := s.checkedVersion(v, true)
		if err != nil {
			continue
		}
		versions[v.Digest] = extensionRoute{
			key: ad.manifest.AdapterKey, input: ad.input, digest: v.Digest, stream: ad.manifest.Features.Stream,
			signer: v.SigningKey, publicKey: string(s.keys[v.SigningKey]), approvedUntil: v.ApprovedUntil,
			needsWorker: ad.manifest.Driver == "js",
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, binding := range bindings {
		snapshot.bindings[binding.Target] = binding
		current, active := versions[binding.Digest]
		previous, prior := versions[binding.PreviousDigest]
		// Cohort selection only depends on provider and tenant. When the
		// unselected release expires, a cold snapshot must agree with a warm
		// one. An empty digest still rejects the expired release's own cohort.
		key := current.key
		if !active {
			key = previous.key
		}
		if key.Operation != binding.Target.Operation {
			continue
		}
		selection := forward.AdapterSelection{Key: key, Digest: current.digest, RolloutBPS: binding.RolloutBPS}
		if prior && previous.key.Provider == key.Provider && previous.key.Operation == key.Operation {
			selection.PreviousVersion, selection.PreviousDigest = previous.key.Version, previous.digest
		}
		_, digest, err := (*forward.Resolver)(nil).ResolveAdapter(binding.Target.OrgID, selection)
		if err != nil {
			continue
		}
		// Resolve the stable rollout before checking local execution support.
		// An unavailable JS worker cannot hide a selected mapping release.
		selected := versions[digest]
		if selected.needsWorker {
			if !workerReady() {
				continue
			}
			selected.workerDigest = s.worker.SHA256
		}
		snapshot.routes[binding.Target] = selected
	}
	return snapshot, nil
}

func (snapshot *ExtensionSnapshot) route(s *ExtensionStore, target extensionTarget, provider string) (extensionRoute, bool) {
	if snapshot == nil || s == nil {
		return extensionRoute{}, false
	}
	route, ok := snapshot.routes[target]
	return route, ok && route.key.Provider == provider && s.now().Unix() < route.approvedUntil &&
		string(s.keys[route.signer]) == route.publicKey && (route.workerDigest == "" || route.workerDigest == s.worker.SHA256)
}

func (r *Relay) extensionSnapshot(ctx context.Context, snap *routeSnapshot) (*ExtensionSnapshot, error) {
	if snap != nil && snap.extensions != nil {
		return snap.extensions, nil
	}
	return r.Extensions.snapshot(r.DB.WithContext(ctx))
}

// projectCandidate narrows a request-owned copy of a parent. Presence of a
// bound child never authorizes dispatch through its sibling or the parent.
func projectCandidate(cand *routedCandidate, allowed func(*Channel, uint64, string) bool) *routedCandidate {
	ch := cand.ch
	if len(ch.subTargets) == 0 {
		if allowed(ch, ch.SelectedConfigID, ch.Provider) {
			return cand
		}
		return nil
	}
	clone := *ch
	clone.subTargets = nil
	for _, sub := range ch.subTargets {
		if allowed(ch, sub.ConfigID, targetProvider(ch, sub)) {
			clone.subTargets = append(clone.subTargets, sub)
		}
	}
	if len(clone.subTargets) == 0 {
		return nil
	}
	cp := *cand
	cp.ch = &clone
	return &cp
}

// PickTaskChannel keeps the task package authoritative for built-in drivers.
// Restrict ordinary, unpinned submissions before priority and weight selection.
// Existing tasks still load their exact channel and reference directly.
func (s *ExtensionStore) PickTaskChannel(ctx context.Context, r *Relay, key *identity.APIKey, model string, exclude, failedSubs map[uint64]bool, native func(provider, converter string) bool, eligible func(*Channel) error) (*Channel, error) {
	if s == nil || s.db == nil || key == nil || native == nil {
		return nil, ErrNoChannel
	}
	var snap *routeSnapshot
	var err error
	if r != nil {
		snap, err = r.requestRoute(ctx)
	} else {
		r = &Relay{DB: s.db}
		snap, err = loadRouteSnapshotFor(s.db.WithContext(ctx), nil, s)
	}
	if err != nil {
		return nil, err
	}
	// Filter fully mapped child targets before ordering them. A visible
	// model on its own does not authorize the requested operation.
	if eligible != nil {
		var mismatch error
		view, _ := snap.operationRoutes(key, model, func(ch *Channel) bool {
			if !AllowsVendor(ctx, ch.Provider) || !native(ch.Provider, ch.Converter) {
				return false
			}
			if err := eligible(ch); err != nil {
				if mismatch == nil {
					mismatch = err
				}
				return false
			}
			return true
		})
		if view == nil {
			if mismatch != nil {
				return nil, mismatch
			}
			return nil, ErrNoChannel
		}
		return newRouteCursor(r, key, view, model, exclude, failedSubs, "", nil, 0).next(ctx)
	}
	allowed := func(ch *Channel, configID uint64, provider string) bool {
		if !AllowsVendor(ctx, provider) {
			return false
		}
		if native(provider, ch.Converter) {
			return true
		}
		if !validExtensionConfig(ch) {
			return false
		}
		target := extensionTarget{ExtensionScope: ExtensionScope{OrgID: key.OrgID, ChannelID: ch.ID, ConfigID: configID, Model: model}, Operation: "video.task"}
		_, ok := snap.extensions.route(s, target, provider)
		return ok
	}
	cursor := newRouteCursor(r, key, snap, model, exclude, failedSubs, "", nil, 0)
	for i, tier := range cursor.tiers {
		eligible := tier[:0]
		for _, cand := range tier {
			if projected := projectCandidate(cand, allowed); projected != nil {
				eligible = append(eligible, projected)
			}
		}
		cursor.tiers[i] = eligible
	}
	return cursor.next(ctx)
}
