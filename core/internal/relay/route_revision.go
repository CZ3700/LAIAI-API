package relay

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// A snapshot contains routing metadata only. It never holds identities,
// request/response bodies, prompts, tool results or generated assets.
type routeCatalog struct {
	modelRatios map[routeGroupModelKey]decimal.Decimal
	windows     map[string]int64
	rules       *forward.Snapshot
	bindings    map[string]*pricing.ModelRuleBinding
	disabled    map[string]bool
	billing     map[uint64]*pricing.BillingRule
	prices      map[string]*ModelPrice
}

type routeGeneration struct{ Revision, AccessRevision uint64 }

var ErrRouteUnavailable = errors.New("route generation unavailable")

func (g routeGeneration) valid() bool {
	return g.AccessRevision > 0 && g.AccessRevision <= g.Revision
}

func readRouteGeneration(db *gorm.DB) (routeGeneration, error) {
	if db.Dialector.Name() != "postgres" {
		return routeGeneration{}, nil
	}
	var g routeGeneration
	if err := db.Table("route_generation").Where("singleton=1").Take(&g).Error; err != nil {
		return g, err
	}
	if !g.valid() {
		return g, ErrRouteUnavailable
	}
	return g, nil
}

// PostgreSQL must have all migrations. Minimal SQLite fixtures may lack
// rule tables. Do not try a legacy schema fallback inside an aborted PG tx.
func optionalRouteTable(tx *gorm.DB, table string) bool {
	return tx.Dialector.Name() == "postgres" || tx.Migrator().HasTable(table)
}

func loadRouteSnapshotWithKeyring(db *gorm.DB, kr *crypto.Keyring) (*routeSnapshot, error) {
	return loadRouteSnapshotFor(db, kr, NewExtensionStore(db))
}

func loadRouteSnapshotFor(db *gorm.DB, kr *crypto.Keyring, extensions *ExtensionStore) (*routeSnapshot, error) {
	var next *routeSnapshot
	opts := &sql.TxOptions{}
	if db.Dialector.Name() == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
		opts.ReadOnly = true
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		gen, err := readRouteGeneration(tx)
		if err != nil {
			return err
		}
		next, err = loadRouteIndex(tx, kr)
		if err != nil {
			return err
		}
		next.revision = gen.Revision
		next.accessRevision = gen.AccessRevision
		if err := next.loadCatalog(tx); err != nil {
			return err
		}
		next.extensions, err = extensions.snapshot(tx)
		if err != nil {
			return err
		}
		for i := range next.channels {
			next.channels[i].routeView = next
		}
		return nil
	}, opts)
	if err != nil {
		return nil, err
	}
	return next, nil
}

func (s *routeSnapshot) loadCatalog(tx *gorm.DB) error {
	cat := &s.catalog
	if optionalRouteTable(tx, "model_group_ratios") {
		var rows []struct {
			GroupName string
			Model     string
			Ratio     decimal.Decimal
		}
		if err := tx.Table("model_group_ratios").Select("group_name, model, ratio").Scan(&rows).Error; err != nil {
			return err
		}
		cat.modelRatios = make(map[routeGroupModelKey]decimal.Decimal, len(rows))
		for _, row := range rows {
			if row.Ratio.IsPositive() {
				cat.modelRatios[routeGroupModelKey{row.GroupName, row.Model}] = row.Ratio
			}
		}
	}
	if optionalRouteTable(tx, "model_rule_bindings") {
		var bindings []pricing.ModelRuleBinding
		if err := tx.Find(&bindings).Error; err != nil {
			return err
		}
		cat.bindings = make(map[string]*pricing.ModelRuleBinding, len(bindings))
		cat.disabled = map[string]bool{}
		for i := range bindings {
			b := &bindings[i]
			if b.IsActive == 1 {
				cat.bindings[b.Model] = b
			} else {
				cat.disabled[b.Model] = true
			}
		}
		if optionalRouteTable(tx, "forward_rules") {
			rules, err := forward.LoadSnapshot(tx.Statement.Context, tx)
			if err != nil {
				return err
			}
			cat.rules = rules
		}
	}
	if optionalRouteTable(tx, "billing_rules") {
		var rows []pricing.BillingRule
		if err := tx.Where("is_active=1").Find(&rows).Error; err != nil {
			return err
		}
		cat.billing = make(map[uint64]*pricing.BillingRule, len(rows))
		for i := range rows {
			cat.billing[rows[i].ID] = &rows[i]
		}
	}
	if optionalRouteTable(tx, "model_meta") {
		var rows []struct {
			Model         string
			ContextLength int64
		}
		if err := tx.Table("model_meta").Select("model, context_length").Where("context_length > 0").Scan(&rows).Error; err != nil {
			return err
		}
		cat.windows = make(map[string]int64, len(rows))
		for _, row := range rows {
			cat.windows[row.Model] = row.ContextLength
		}
	}
	if optionalRouteTable(tx, "model_prices") {
		var rows []ModelPrice
		if err := tx.Find(&rows).Error; err != nil {
			return err
		}
		cat.prices = make(map[string]*ModelPrice, len(rows))
		for i := range rows {
			cat.prices[rows[i].Model] = &rows[i]
		}
	}
	// A disabled/removed direct preset cannot fall back to its old copied key.
	var presets []uint64
	for _, ch := range s.channels {
		if ch.PresetID != 0 && ch.RawProviderType != "high_availability_group" {
			presets = append(presets, ch.PresetID)
		}
	}
	if len(presets) > 0 && optionalRouteTable(tx, "channel_configs") {
		var active []uint64
		if err := tx.Table("channel_configs").Where("id IN ? AND status=1", presets).Pluck("id", &active).Error; err != nil {
			return err
		}
		live := map[uint64]bool{}
		for _, id := range active {
			live[id] = true
		}
		for i := range s.channels {
			ch := &s.channels[i]
			if ch.PresetID != 0 && ch.RawProviderType != "high_availability_group" && !live[ch.PresetID] {
				ch.credentialUnavailable = true
			}
		}
	}
	return nil
}

type routeContextKey struct{ relay *Relay }

// PinRoute retains a successful immutable snapshot across model fallback,
// hold estimation, dispatch and settlement. Authorization is still rechecked
// when obtaining a new dispatch permit.
func (r *Relay) PinRoute(ctx context.Context) (context.Context, error) {
	if err := ctx.Err(); err != nil {
		return ctx, err
	}
	if ctx.Value(routeContextKey{r}) != nil {
		return ctx, nil
	}
	s, err := r.cachedRouteSnapshot()
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, routeContextKey{r}, s), nil
}

func (r *Relay) requestRoute(ctx context.Context) (*routeSnapshot, error) {
	if s, ok := ctx.Value(routeContextKey{r}).(*routeSnapshot); ok {
		return s, nil
	}
	return r.cachedRouteSnapshot()
}

func (r *Relay) pinInbound(c *gin.Context, finish func(string, int, string)) *routeSnapshot {
	ctx, err := r.PinRoute(c.Request.Context())
	if err != nil {
		if finish != nil {
			finish(invocation.StatusUpstreamError, http.StatusServiceUnavailable, "route unavailable")
		}
		relayErr(c, http.StatusServiceUnavailable, "route unavailable")
		return nil
	}
	c.Request = c.Request.WithContext(ctx)
	view, _ := ctx.Value(routeContextKey{r}).(*routeSnapshot)
	return view
}

func (ch *Channel) RouteRevision() uint64 {
	if ch == nil || ch.routeView == nil {
		return 0
	}
	return ch.routeView.revision
}
func (r *Relay) routePrice(ctx context.Context, model string) (*ModelPrice, error) {
	if s, ok := ctx.Value(routeContextKey{r}).(*routeSnapshot); ok && s.catalog.prices != nil {
		if price, ok := s.catalog.prices[model]; ok {
			return price, nil
		}
		return nil, ErrModelNotPriced
	}
	return r.cachedPrice(model)
}

func (s *routeSnapshot) binding(model string, override uint64) (*pricing.ModelRuleBinding, *pricing.BillingRule) {
	b := s.catalog.bindings[strings.TrimSpace(model)]
	if override > 0 {
		if over := s.catalog.billing[override]; over != nil {
			return b, over
		}
	}
	if b == nil {
		return nil, nil
	}
	return b, s.catalog.billing[b.BillingRuleID]
}

// ResolveChannelRule exposes the pinned forwarding decision to other
// dispatchers. Route lookup never opens a second transaction for this channel.
func (r *Relay) ResolveChannelRule(ctx context.Context, ch *Channel, model, category, path string) (*forward.ResolvedForward, error) {
	return r.resolveForwardRuleForChannel(ctx, ch, model, category, path)
}

// PinnedTarget resolves a draft or follow-up against the same authorized
// candidate set as a fresh request. Never fall back to a raw channel lookup.
func (r *Relay) PinnedTarget(ctx context.Context, key *identity.APIKey, model string, parent, config uint64) (*Channel, error) {
	view, err := r.requestRoute(ctx)
	if err != nil {
		return nil, err
	}
	c := newRouteCursor(r, key, view, model, nil, nil, "", nil, 0)
	for _, tier := range c.tiers {
		for _, entry := range tier {
			if entry.ch.ID != parent {
				continue
			}
			if len(entry.ch.subTargets) == 0 {
				if config == 0 || entry.ch.PresetID == config {
					return materializeCandidate(entry, nil), nil
				}
				continue
			}
			for _, sub := range entry.ch.subTargets {
				if sub.ConfigID == config {
					if target := hydrateSubTarget(entry.ch, sub, entry); target != nil {
						return target, nil
					}
				}
			}
		}
	}
	return nil, ErrNoChannel
}

func (ch *Channel) RouteBilling(model string) (*pricing.ModelRuleBinding, *pricing.BillingRule, bool) {
	if ch == nil || ch.routeView == nil {
		return nil, nil, false
	}
	b, r := ch.routeView.binding(model, ch.ModelBillingRuleID(model))
	return b, r, true
}
func (r *Relay) RoutePrice(ctx context.Context, model string) (*ModelPrice, error) {
	return r.routePrice(ctx, model)
}

// CatalogModel is a detached projection. No caller receives a pointer to
// a shared price or binding, and pricing and visibility cannot come from
// different database replicas or different route revisions.
type CatalogModel struct{ Provider, DisplayName string }

func (r *Relay) PricedModelsForKey(ctx context.Context, key *identity.APIKey) (map[string]CatalogModel, error) {
	s, err := r.requestRoute(ctx)
	if err != nil {
		return nil, err
	}
	if err := r.checkViewAccess(ctx, key, s); err != nil {
		return nil, err
	}
	visible := s.visibleModels(key, r.Extensions)
	out := make(map[string]CatalogModel, len(visible))
	for name, provider := range visible {
		b := s.catalog.bindings[name]
		if b == nil && s.catalog.prices[name] == nil {
			continue
		}
		m := CatalogModel{Provider: provider}
		if b != nil {
			m.DisplayName = strings.TrimSpace(b.DisplayName)
		}
		out[name] = m
	}
	return out, nil
}
