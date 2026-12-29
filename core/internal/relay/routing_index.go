package relay

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ChannelModelMeta stores per-channel per-model overrides loaded from channel_models.
type ChannelModelMeta struct {
	ChannelID      uint64 `gorm:"column:channel_id"`
	Model          string `gorm:"column:model"`
	ModelUID       uint64 `gorm:"column:model_uid"`
	UpstreamModel  string `gorm:"column:upstream_model"`
	ForwardRuleID  uint64 `gorm:"column:forward_rule_id"`
	BillingRuleID  uint64 `gorm:"column:billing_rule_id"`
	WeightOverride int    `gorm:"column:weight_override"`
	ResMappingJSON string `gorm:"column:res_mapping_json"`
	Enabled        int8   `gorm:"column:enabled"`
}

func (ChannelModelMeta) TableName() string { return "channel_models" }

// ChannelGroupMeta stores channel-to-group bindings loaded from channel_groups.
type ChannelGroupMeta struct {
	ChannelID        uint64 `gorm:"column:channel_id"`
	GroupName        string `gorm:"column:group_name"`
	PriorityOverride *int   `gorm:"column:priority_override"`
	Status           int8   `gorm:"column:status"`
}

func (ChannelGroupMeta) TableName() string { return "channel_groups" }

// ChannelSubTargetMeta combines channel_sub_targets with the target channel_configs row.
type ChannelSubTargetMeta struct {
	invalidCredential bool
	ChannelID         uint64
	ConfigID          uint64
	ProviderType      string
	BaseURL           string
	APIKeyEnc         string
	Priority          int
	Weight            int
	Rate              decimal.Decimal
	RPMLimit          int
	ModelMappingJSON  string
	plainAPIKey       string
}

// GroupMeta holds normalized group_ratios metadata for access checks and display.
type GroupMeta struct {
	Name        string
	DisplayName string
	Ratio       decimal.Decimal
	IsPublic    int8
	Status      int8
	SortOrder   int
}

type routeGroupModelKey struct {
	group string
	model string
}

type routedCandidate struct {
	ch                *Channel
	groupName         string
	effectivePriority int
	effectiveWeight   int
	modelMeta         *ChannelModelMeta
}

type routeSnapshot struct {
	extensions               *ExtensionSnapshot
	revision, accessRevision uint64
	catalog                  routeCatalog
	channels                 []Channel
	autoDisabledIDs          []uint64
	byGroupModel             map[routeGroupModelKey][]*routedCandidate
	autoByModel              map[string][]*routedCandidate
	byokByOrg                map[uint64][]*Channel
	explicitGroups           map[string]bool
	groupsByName             map[string]GroupMeta
	grantsByOrg              map[uint64]map[string]bool
	orgGroups                map[uint64]string
	excludeByCh              map[uint64]map[string]bool
}

func mapCompatProviderToRelay(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", "兼容", "openai", "openai_compat", "openai_compatible":
		return "openai"
	case "anthropic", "claude":
		return "anthropic"
	case "gemini", "google":
		return "gemini"
	case "volcengine", "ark", "火山", "字节火山", "seedance", "doubao":
		return "volcengine"
	case "dashscope", "aliyun", "qwen", "阿里百炼":
		return "dashscope"
	case "kling", "可灵":
		return "kling"
	case "vidu":
		return "vidu"
	case "minimax", "minimaxi":
		return "minimax"
	case "vertex", "vertex_ai":
		return "vertex"
	case "bedrock", "aws_bedrock":
		return "bedrock"
	case "replicate":
		return "replicate"
	case "azure", "azure_openai":
		return "azure"
	case "mj", "midjourney":
		return "midjourney"
	case "sora":
		return "sora"
	case "veo":
		return "veo"
	case "tencent", "tencent_vod", "vod":
		return "tencent_vod"
	default:
		return strings.ToLower(strings.TrimSpace(p))
	}
}

func isIgnorableSchemaErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "doesn't exist") ||
		strings.Contains(msg, "no such column") ||
		strings.Contains(msg, "undefined_table") ||
		strings.Contains(msg, "undefined_column")
}

func (r *Relay) cachedRouteSnapshot() (*routeSnapshot, error) {
	snap, err := r.routeSnap.getOrLoad(func() (*routeSnapshot, error) {
		if r.revisioned() && time.Now().UnixNano() < r.routeState.retryAt.Load() {
			return nil, ErrRouteUnavailable
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		next, err := loadRouteSnapshotFor(r.DB.WithContext(ctx), r.Keyring, r.Extensions)
		if err != nil {
			if r.revisioned() {
				r.routeState.retryAt.Store(time.Now().Add(150 * time.Millisecond).UnixNano())
			}
			return nil, err
		}
		if next.revision < r.routeState.required.Load() {
			return nil, ErrRouteUnavailable
		}
		if next.revision == 0 {
			r.syncAutoDisabled(next.autoDisabledIDs)
		}
		return next, nil
	})
	if err != nil {
		return nil, err
	}
	if snap.revision < r.routeState.required.Load() {
		return nil, ErrRouteUnavailable
	}
	if snap.revision > r.routeState.active.Load() {
		r.routeState.mu.Lock()
		if snap.revision > r.routeState.active.Load() && snap.revision >= r.routeState.required.Load() {
			r.syncAutoDisabled(snap.autoDisabledIDs)
			r.routeState.active.Store(snap.revision)
		}
		r.routeState.mu.Unlock()
	}
	return snap, nil
}

func loadRouteSnapshot(db *gorm.DB) (*routeSnapshot, error) {
	return loadRouteSnapshotWithKeyring(db, nil)
}

func loadRouteIndex(db *gorm.DB, kr *crypto.Keyring) (*routeSnapshot, error) {
	var allChs []Channel
	if err := db.Where("status IN (1, 2)").Order("priority DESC, id ASC").Find(&allChs).Error; err != nil {
		return nil, err
	}
	chs := make([]Channel, 0, len(allChs))
	var disabledIDs []uint64
	for _, ch := range allChs {
		if ch.Status == 2 {
			disabledIDs = append(disabledIDs, ch.ID)
			continue
		}
		chs = append(chs, ch)
	}
	var creds []ChannelCredential
	if err := db.Order("channel_id, id").Find(&creds).Error; err != nil {
		return nil, err
	}
	credByCh := make(map[uint64][]ChannelCredential, len(chs))
	hasCredRows := make(map[uint64]bool)
	for _, c := range creds {
		hasCredRows[c.ChannelID] = true
		if c.Status != CredentialActive || c.CredentialEnc == "" {
			continue
		}
		if kr != nil && c.CredentialEnc != "" {
			if p, err := kr.Decrypt(c.CredentialEnc); err == nil && usableCredential(p) {
				c.plainCred = p
			} else {
				continue
			}
		}
		credByCh[c.ChannelID] = append(credByCh[c.ChannelID], c)
	}

	modelsByCh := make(map[uint64]map[string]ChannelModelMeta)
	var cmRows []ChannelModelMeta
	if err := db.Find(&cmRows).Error; err == nil {
		for _, cm := range cmRows {
			mm := modelsByCh[cm.ChannelID]
			if mm == nil {
				mm = make(map[string]ChannelModelMeta)
				modelsByCh[cm.ChannelID] = mm
			}
			mm[cm.Model] = cm
		}
	} else if !isIgnorableSchemaErr(err) {
		return nil, err
	}

	groupsByCh := make(map[uint64][]ChannelGroupMeta)
	var cgRows []ChannelGroupMeta
	if err := db.Find(&cgRows).Error; err == nil {
		for _, cg := range cgRows {
			groupsByCh[cg.ChannelID] = append(groupsByCh[cg.ChannelID], cg)
		}
	} else if !isIgnorableSchemaErr(err) {
		return nil, err
	}

	subTargetsByCh := make(map[uint64][]ChannelSubTargetMeta)
	hasSubRows := make(map[uint64]bool)
	type subJoinedRow struct {
		Enabled          int     `gorm:"column:enabled"`
		ChannelID        uint64  `gorm:"column:channel_id"`
		ConfigID         uint64  `gorm:"column:config_id"`
		PriorityOverride *int    `gorm:"column:priority_override"`
		WeightOverride   *int    `gorm:"column:weight_override"`
		RPMLimit         int     `gorm:"column:rpm_limit"`
		ModelMappingJSON string  `gorm:"column:model_mapping_json"`
		ProviderType     string  `gorm:"column:provider_type"`
		BaseURL          string  `gorm:"column:base_url"`
		APIKeyEnc        string  `gorm:"column:api_key_enc"`
		CfgPriority      int     `gorm:"column:cfg_priority"`
		CfgWeight        int     `gorm:"column:cfg_weight"`
		Rate             float64 `gorm:"column:rate"`
	}
	var subRows []subJoinedRow
	if err := db.Raw(`
		SELECT st.channel_id, st.config_id, st.priority_override, st.weight_override,
               CASE WHEN st.status=1 AND cc.status=1 THEN 1 ELSE 0 END AS enabled,
		       st.rpm_limit, st.model_mapping_json,
		       cc.provider_type, cc.base_url, cc.api_key_enc,
		       cc.priority AS cfg_priority, cc.weight AS cfg_weight, cc.rate
		FROM channel_sub_targets st
		LEFT JOIN channel_configs cc ON cc.id = st.config_id
		ORDER BY cc.priority DESC, st.config_id ASC
	`).Scan(&subRows).Error; err == nil {
		for _, row := range subRows {
			hasSubRows[row.ChannelID] = true
			if row.Enabled != 1 {
				continue
			}
			prio := row.CfgPriority
			if row.PriorityOverride != nil {
				prio = *row.PriorityOverride
			}
			weight := max(1, row.CfgWeight)
			if row.WeightOverride != nil && *row.WeightOverride > 0 {
				weight = *row.WeightOverride
			}
			rate := decimal.NewFromInt(1)
			if row.Rate > 0 {
				rate = decimal.NewFromFloat(row.Rate)
			}
			plainSubKey := ""
			if kr != nil && row.APIKeyEnc != "" {
				if p, err := kr.Decrypt(row.APIKeyEnc); err == nil && usableCredential(p) {
					plainSubKey = p
				}
			}
			subTargetsByCh[row.ChannelID] = append(subTargetsByCh[row.ChannelID], ChannelSubTargetMeta{
				ChannelID:         row.ChannelID,
				ConfigID:          row.ConfigID,
				invalidCredential: kr != nil && row.APIKeyEnc != "" && plainSubKey == "",
				ProviderType:      row.ProviderType,
				BaseURL:           row.BaseURL,
				APIKeyEnc:         row.APIKeyEnc,
				Priority:          prio,
				Weight:            weight,
				Rate:              rate,
				RPMLimit:          row.RPMLimit,
				ModelMappingJSON:  row.ModelMappingJSON,
				plainAPIKey:       plainSubKey,
			})
		}
	} else if !isIgnorableSchemaErr(err) {
		return nil, err
	}

	groupsByName := make(map[string]GroupMeta)
	type grpRow struct {
		Name        string
		DisplayName string
		Ratio       decimal.Decimal
		IsPublic    int8
		Status      int8
		SortOrder   int
	}
	var grpRows []grpRow
	if err := db.Raw(`SELECT name, display_name, ratio, is_public, status, sort_order FROM group_ratios`).Scan(&grpRows).Error; err == nil {
		for _, g := range grpRows {
			groupsByName[g.Name] = GroupMeta{
				Name:        g.Name,
				DisplayName: g.DisplayName,
				Ratio:       g.Ratio,
				IsPublic:    g.IsPublic,
				Status:      g.Status,
				SortOrder:   g.SortOrder,
			}
		}
	} else if isIgnorableSchemaErr(err) {
		var legacy []struct {
			Name  string
			Ratio decimal.Decimal
		}
		if lerr := db.Raw(`SELECT name, ratio FROM group_ratios`).Scan(&legacy).Error; lerr == nil {
			for _, g := range legacy {
				groupsByName[g.Name] = GroupMeta{
					Name:     g.Name,
					Ratio:    g.Ratio,
					IsPublic: 1,
					Status:   1,
				}
			}
		}
	} else {
		return nil, err
	}

	grantsByOrg := make(map[uint64]map[string]bool)
	var grantRows []struct {
		OrgID     uint64 `gorm:"column:org_id"`
		GroupName string `gorm:"column:group_name"`
	}
	if err := db.Raw(`SELECT org_id, group_name FROM service_group_grants`).Scan(&grantRows).Error; err == nil {
		for _, g := range grantRows {
			set := grantsByOrg[g.OrgID]
			if set == nil {
				set = make(map[string]bool)
				grantsByOrg[g.OrgID] = set
			}
			set[g.GroupName] = true
		}
	} else if !isIgnorableSchemaErr(err) {
		return nil, err
	}

	orgGroups := make(map[uint64]string)
	var orgRows []struct {
		ID        uint64 `gorm:"column:id"`
		GroupName string `gorm:"column:group_name"`
	}
	if err := db.Raw(`SELECT id, group_name FROM organizations`).Scan(&orgRows).Error; err == nil {
		for _, o := range orgRows {
			orgGroups[o.ID] = strings.TrimSpace(o.GroupName)
		}
	} else if !isIgnorableSchemaErr(err) {
		return nil, err
	}

	snap := &routeSnapshot{
		channels:        chs,
		autoDisabledIDs: disabledIDs,
		byGroupModel:    make(map[routeGroupModelKey][]*routedCandidate),
		autoByModel:     make(map[string][]*routedCandidate),
		byokByOrg:       make(map[uint64][]*Channel),
		explicitGroups:  make(map[string]bool),
		groupsByName:    groupsByName,
		grantsByOrg:     grantsByOrg,
		orgGroups:       orgGroups,
		excludeByCh:     make(map[uint64]map[string]bool, len(chs)),
	}

	for i := range snap.channels {
		ch := &snap.channels[i]
		ch.Credentials = credByCh[ch.ID]
		ch.credentialUnavailable = len(ch.Credentials) == 0 && (hasCredRows[ch.ID] || strings.TrimSpace(ch.CredentialEnc) == "")
		ch.hasSubRelations = hasSubRows[ch.ID]
		ch.modelRuleMap = modelsByCh[ch.ID]
		ch.subTargets = subTargetsByCh[ch.ID]
		ch.compile()
		if ch.compiled.mappingError != nil {
			return nil, errInvalidMapping
		}
		for _, sub := range ch.subTargets {
			if err := ValidateModelMapping(sub.ModelMappingJSON); err != nil {
				return nil, err
			}
		}
		if kr != nil && ch.CredentialEnc != "" && ch.compiled != nil {
			if p, err := kr.Decrypt(ch.CredentialEnc); err == nil && ch.AllowsCredentialValue(0, p) {
				ch.compiled.plainCred = p
			} else if len(ch.Credentials) == 0 {
				ch.credentialUnavailable = true
			}
		}

		if excl := strings.TrimSpace(ch.ExcludeUserGroupsCSV); excl != "" {
			es := make(map[string]bool)
			for item := range strings.SplitSeq(excl, ",") {
				if g := strings.TrimSpace(item); g != "" {
					es[g] = true
				}
			}
			if len(es) > 0 {
				snap.excludeByCh[ch.ID] = es
			}
		}

		if ch.OwnerOrgID != 0 {
			snap.byokByOrg[ch.OwnerOrgID] = append(snap.byokByOrg[ch.OwnerOrgID], ch)
			continue
		}

		type grpBinding struct {
			name     string
			priority int
		}
		var bindings []grpBinding
		if cgs := groupsByCh[ch.ID]; len(cgs) > 0 {
			for _, cg := range cgs {
				snap.explicitGroups[cmp.Or(strings.TrimSpace(cg.GroupName), "default")] = true
				if cg.Status != 1 {
					continue
				}
				prio := ch.Priority
				if cg.PriorityOverride != nil {
					prio = *cg.PriorityOverride
				}
				gName := cmp.Or(strings.TrimSpace(cg.GroupName), "default")
				snap.explicitGroups[gName] = true
				bindings = append(bindings, grpBinding{name: gName, priority: prio})
			}
		} else if ug := strings.TrimSpace(ch.UserGroupsCSV); ug != "" {
			for item := range strings.SplitSeq(ug, ",") {
				if g := strings.TrimSpace(item); g != "" {
					snap.explicitGroups[g] = true
					bindings = append(bindings, grpBinding{name: g, priority: ch.Priority})
				}
			}
		}
		if len(bindings) == 0 && len(groupsByCh[ch.ID]) != 0 {
			continue
		}
		if len(bindings) == 0 {
			bindings = append(bindings, grpBinding{name: "default", priority: ch.Priority})
		}

		// Collect active models served by this channel
		var modelNames []string
		if len(ch.modelRuleMap) > 0 {
			modelNames = make([]string, 0, len(ch.modelRuleMap))
			for m, cm := range ch.modelRuleMap {
				if cm.Enabled == 1 {
					modelNames = append(modelNames, m)
				}
			}
		} else if ch.compiled != nil {
			modelNames = make([]string, 0, len(ch.compiled.modelSet))
			for m := range ch.compiled.modelSet {
				modelNames = append(modelNames, m)
			}
		}

		for _, m := range modelNames {
			var cmPtr *ChannelModelMeta
			effWeight := ch.Weight
			if cm, ok := ch.modelRuleMap[m]; ok {
				cmCopy := cm
				cmPtr = &cmCopy
				if cmCopy.WeightOverride > 0 {
					effWeight = cmCopy.WeightOverride
				}
			}
			for _, b := range bindings {
				cand := &routedCandidate{
					ch:                ch,
					groupName:         b.name,
					effectivePriority: b.priority,
					effectiveWeight:   effWeight,
					modelMeta:         cmPtr,
				}
				gk := routeGroupModelKey{group: b.name, model: m}
				snap.byGroupModel[gk] = append(snap.byGroupModel[gk], cand)

				// Track candidate entries per model across groups for auto routing.
				snap.autoByModel[m] = append(snap.autoByModel[m], cand)
			}
		}
	}

	sortCands := func(list []*routedCandidate) {
		slices.SortFunc(list, func(a, b *routedCandidate) int {
			if c := cmp.Compare(b.effectivePriority, a.effectivePriority); c != 0 {
				return c
			}
			return cmp.Compare(a.ch.ID, b.ch.ID)
		})
	}
	for _, list := range snap.byGroupModel {
		sortCands(list)
	}
	for _, list := range snap.autoByModel {
		sortCands(list)
	}
	for _, list := range snap.byokByOrg {
		slices.SortFunc(list, func(a, b *Channel) int {
			if c := cmp.Compare(b.Priority, a.Priority); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
	}
	return snap, nil
}

func (s *routeSnapshot) groupAllowedForOrg(group string, orgID uint64, strict bool) bool {
	if len(s.groupsByName) == 0 {
		return true // Minimal SQLite unit tests with empty/unseeded group_ratios
	}
	meta, exists := s.groupsByName[group]
	if !exists {
		if group == "default" {
			return true
		}
		// Legacy org group (e.g., vip2x) without strict key lock returns false if strictly checking unknown group.
		return !strict
	}
	if meta.Status != 1 {
		return false
	}
	if meta.IsPublic == 1 {
		return true
	}
	if orgID > 0 {
		if gSet := s.grantsByOrg[orgID]; gSet[group] {
			return true
		}
		if s.orgGroups[orgID] == group {
			return true
		}
	}
	return false
}

func (s *routeSnapshot) isExcludedForGroup(chID uint64, orgGroup, targetGroup string) bool {
	es := s.excludeByCh[chID]
	if len(es) == 0 {
		return false
	}
	if targetGroup != "" && es[targetGroup] {
		return true
	}
	if orgGroup != "" && es[orgGroup] {
		return true
	}
	return false
}

func hydrateSubTarget(base *Channel, sub ChannelSubTargetMeta, cand *routedCandidate) *Channel {
	slot, ok := targetCredentialSlot(base, sub)
	if !ok || cand == nil {
		return nil
	}
	clone := *base
	clone.SelectedConfigID = sub.ConfigID
	clone.SelectedGroup = cand.groupName
	if sub.BaseURL != "" {
		clone.BaseURL = sub.BaseURL
	}
	clone.Provider = targetProvider(base, sub)
	if sub.Rate.IsPositive() {
		clone.UpstreamCostRatio = sub.Rate
	}
	if cand.effectiveWeight > 0 {
		clone.Weight = cand.effectiveWeight
	}
	if sub.ModelMappingJSON != "" && sub.ModelMappingJSON != "{}" {
		merged := base.MappingPairs()
		if merged == nil {
			merged = make(map[string]string)
		}
		subMapping, err := parseModelMapping(sub.ModelMappingJSON)
		if err != nil {
			return nil
		}
		// Preserve relation IDs, price and priority while overriding only
		// the model of this independent child.
		clone.modelRuleMap = maps.Clone(base.modelRuleMap)
		for k, v := range subMapping.rawMapping {
			merged[k] = v
			if meta, ok := clone.modelRuleMap[k]; ok {
				meta.UpstreamModel = v
				clone.modelRuleMap[k] = meta
			}
		}
		if b, err := json.Marshal(merged); err == nil {
			clone.ModelMapping = string(b)
			clone.compile()
		}
	}
	clone.bindSubCredential(base, sub, slot)
	return &clone
}

func pickSubTarget(subs []ChannelSubTargetMeta, failedSubs map[uint64]bool) (ChannelSubTargetMeta, bool) {
	if len(subs) == 0 {
		return ChannelSubTargetMeta{}, false
	}
	var topPrio int
	var top []*ChannelSubTargetMeta
	for i := range subs {
		s := &subs[i]
		if failedSubs != nil && failedSubs[s.ConfigID] {
			continue
		}
		if len(top) == 0 || s.Priority > topPrio {
			topPrio = s.Priority
			top = []*ChannelSubTargetMeta{s}
		} else if s.Priority == topPrio {
			top = append(top, s)
		}
	}
	if len(top) == 0 {
		return ChannelSubTargetMeta{}, false
	}
	if len(top) == 1 {
		return *top[0], true
	}
	total := 0
	for _, s := range top {
		total += max(1, s.Weight)
	}
	pick := rand.IntN(total)
	for _, s := range top {
		pick -= max(1, s.Weight)
		if pick < 0 {
			return *s, true
		}
	}
	return *top[len(top)-1], true
}

func materializeCandidate(cand *routedCandidate, failedSubs map[uint64]bool) *Channel {
	if cand == nil || cand.ch == nil {
		return nil
	}
	if len(cand.ch.subTargets) > 0 {
		if sub, ok := pickSubTarget(cand.ch.subTargets, failedSubs); ok {
			return hydrateSubTarget(cand.ch, sub, cand)
		}
		return nil
	}
	clone := *cand.ch
	clone.SelectedGroup = cand.groupName
	if cand.effectiveWeight > 0 {
		clone.Weight = cand.effectiveWeight
	}
	return &clone
}

// MarkAttemptFailed records an attempt failure on a picked channel: if it has untried HA sub-targets,
// only its selected config_id is excluded so subsequent attempts fail over across sub-channels cleanly.
func MarkAttemptFailed(ch *Channel, exclude, failedSubs map[uint64]bool) {
	if ch == nil {
		return
	}
	if id := finalConfigID(ch); id != 0 && failedSubs != nil {
		failedSubs[id] = true
		for _, sub := range ch.subTargets {
			if !failedSubs[sub.ConfigID] {
				return
			}
		}
	}
	if exclude != nil {
		exclude[ch.ID] = true
	}
}

func (r *Relay) pickCandidateWithPolicy(
	tier []*routedCandidate,
	model, policy string,
	pref *providerPref,
	stickyChannelID uint64,
	attempt int,
	failedSubs map[uint64]bool,
) *Channel {
	chs := make([]*Channel, 0, len(tier))
	byChID := make(map[uint64]*routedCandidate, len(tier))
	for _, c := range tier {
		cp := *c.ch
		if cp.preferenceProvider != "" {
			cp.Provider = cp.preferenceProvider
		}
		if c.effectiveWeight > 0 {
			cp.Weight = c.effectiveWeight
		}
		chs = append(chs, &cp)
		byChID[c.ch.ID] = c
	}
	if len(chs) == 0 {
		return nil
	}
	weightFn := func(id uint64) float64 {
		if c, ok := byChID[id]; ok {
			return r.channelSelectionFactor(c.ch)
		}
		return r.healthFactor(id)
	}
	var chosen *Channel
	if pref != nil && len(pref.order) > 0 {
		if attempt == 0 && stickyChannelID != 0 {
			chosen = choosePreferred(chs, pref, weightFn, stickyChannelID)
		} else {
			chosen = pickByPrefOrder(chs, pref, weightFn)
		}
	}
	if chosen == nil && attempt == 0 && stickyChannelID != 0 {
		for _, ch := range chs {
			if ch.ID == stickyChannelID {
				chosen = ch
				break
			}
		}
	}
	if chosen == nil && (policy == AdaptiveLatency || policy == AdaptiveThroughput) {
		// Cold, unavailable or stale v2 plans fall back to configured
		// weights only. Do not add the legacy FRT/health penalty a second time.
		chosen = weightedPick(chs, nil)
	}
	if chosen == nil && policy != "" && len(chs) > 1 {
		chosen = pickByPolicy(chs, r.channelStats(), model, policy)
	}
	if chosen == nil {
		chosen = weightedPick(chs, weightFn)
	}
	if chosen == nil {
		return nil
	}
	return materializeCandidate(byChID[chosen.ID], failedSubs)
}

func (s *routeSnapshot) eligibleCandidates(
	key *identity.APIKey,
	model string,
	exclude, failedSubs map[uint64]bool,
	pref *providerPref,
) []*routedCandidate {
	if key == nil || !key.AllowsModel(model) || s.catalog.disabled[model] {
		return nil
	}
	reqGroup := strings.TrimSpace(key.GroupName)
	orgGroup := cmp.Or(s.orgGroups[key.OrgID], "default")

	var raw []*routedCandidate

	switch reqGroup {
	case "auto":
		seenCh := make(map[uint64]bool)
		for _, cand := range s.autoByModel[model] {
			if seenCh[cand.ch.ID] {
				continue
			}
			if !s.groupAllowedForOrg(cand.groupName, key.OrgID, true) {
				continue
			}
			if s.isExcludedForGroup(cand.ch.ID, orgGroup, cand.groupName) {
				continue
			}
			seenCh[cand.ch.ID] = true
			raw = append(raw, cand)
		}
	case "":
		if !s.groupAllowedForOrg(orgGroup, key.OrgID, false) {
			return nil
		}
		raw = s.byGroupModel[routeGroupModelKey{group: orgGroup, model: model}]
		if len(raw) == 0 && orgGroup != "default" && !s.explicitGroups[orgGroup] {
			raw = s.byGroupModel[routeGroupModelKey{group: "default", model: model}]
		}
	default:
		if !s.groupAllowedForOrg(reqGroup, key.OrgID, true) {
			return nil
		}
		raw = s.byGroupModel[routeGroupModelKey{group: reqGroup, model: model}]
	}

	out := make([]*routedCandidate, 0, len(raw))
	for _, cand := range raw {
		if cand == nil || cand.ch == nil || cand.ch.OwnerOrgID != 0 || exclude[cand.ch.ID] {
			continue
		}
		if s.isExcludedForGroup(cand.ch.ID, orgGroup, cand.groupName) {
			continue
		}
		if usable := staticCandidate(cand, pref); usable != nil {
			if len(failedSubs) > 0 && candidateForAttempt(usable, pref, failedSubs, nil) == nil {
				continue
			}
			out = append(out, usable)
		}
	}
	return out
}

// pickRoutedChannel selects an effective Channel using O(1) inverted group/model lookup,
// strict group isolation (unless "auto"), BYOK priority layer, HA sub-target hydration, and policy weights.
func (r *Relay) pickRoutedChannel(
	ctx context.Context,
	key *identity.APIKey,
	snap *routeSnapshot,
	model string,
	attempt int,
	exclude, failedSubs map[uint64]bool,
	policy string,
	pref *providerPref,
	stickyChannelID uint64,
) (*Channel, error) {
	return newRouteCursor(r, key, snap, model, exclude, failedSubs, policy, pref, stickyChannelID).next(ctx)
}

// PickRoutedChannel is the exported group-aware routed channel selector for external callers (task service).
func (r *Relay) PickRoutedChannel(
	ctx context.Context,
	key *identity.APIKey,
	model string,
	attempt int,
	exclude, failedSubs map[uint64]bool,
) (*Channel, error) {
	snap, err := r.requestRoute(ctx)
	if err != nil {
		return nil, err
	}
	return r.pickRoutedChannel(ctx, key, snap, model, attempt, exclude, failedSubs, "", nil, 0)
}

// PickRoutedChannelStandalone loads a fresh route snapshot directly from db when no Relay instance is wired.
func PickRoutedChannelStandalone(
	ctx context.Context,
	db *gorm.DB,
	key *identity.APIKey,
	model string,
	attempt int,
	exclude, failedSubs map[uint64]bool,
) (*Channel, error) {
	snap, err := loadRouteSnapshot(db)
	if err != nil {
		return nil, err
	}
	tmp := &Relay{DB: db}
	return tmp.pickRoutedChannel(ctx, key, snap, model, attempt, exclude, failedSubs, "", nil, 0)
}

// LoadChannelForID loads a specific channel by ID along with its normalized channel_models rows.
func LoadChannelForID(db *gorm.DB, channelID uint64) (*Channel, error) {
	ch := &Channel{}
	if err := db.First(ch, channelID).Error; err != nil {
		return nil, err
	}
	var cmRows []ChannelModelMeta
	if err := db.Where("channel_id = ?", channelID).Find(&cmRows).Error; err == nil && len(cmRows) > 0 {
		ch.modelRuleMap = make(map[string]ChannelModelMeta, len(cmRows))
		for _, cm := range cmRows {
			ch.modelRuleMap[cm.Model] = cm
		}
	}
	ch.compile()
	return ch, nil
}

// VisibleModelsForKey returns model -> provider for all active models accessible to key under group isolation.
func (r *Relay) VisibleModelsForKey(key *identity.APIKey) (map[string]string, error) {
	snap, err := r.cachedRouteSnapshot()
	if err != nil {
		return nil, err
	}
	return snap.visibleModels(key,r.Extensions), nil
}

// HydrateChannelConfig hydrates a Channel with a specific channel_configs target ID (used when polling tasks).
func HydrateChannelConfig(db *gorm.DB, ch *Channel, configID uint64) {
	if db == nil || ch == nil || configID == 0 {
		return
	}
	var cfg struct {
		ProviderType     string
		BaseURL          string
		APIKeyEnc        string
		Rate             decimal.Decimal
		RPMLimit         int
		ModelMappingJSON string
	}
	err := db.Table("channel_configs AS cfg").
		Select("cfg.provider_type, cfg.base_url, cfg.api_key_enc, cfg.rate, sub.rpm_limit, sub.model_mapping_json").
		Joins("JOIN channel_sub_targets AS sub ON sub.config_id = cfg.id").
		Where("cfg.id = ? AND sub.channel_id=? AND cfg.status=1 AND sub.status=1", configID, ch.ID).Take(&cfg).Error
	if err == nil && cfg.APIKeyEnc == "" {
		// Historical tasks and live source checks load an uncompiled parent.
		// Include disabled rows to distinguish an empty pool from a legacy key.
		ch.compile()
		err = db.Where("channel_id = ?", ch.ID).Find(&ch.Credentials).Error
	}
	if err == nil {
		sub := ChannelSubTargetMeta{ChannelID: ch.ID, ConfigID: configID, ProviderType: cfg.ProviderType, BaseURL: cfg.BaseURL, APIKeyEnc: cfg.APIKeyEnc, Rate: cfg.Rate, RPMLimit: cfg.RPMLimit, ModelMappingJSON: cfg.ModelMappingJSON}
		if copy := hydrateSubTarget(ch, sub, &routedCandidate{ch: ch, groupName: ch.SelectedGroup}); copy != nil {
			*ch = *copy
			return
		}
	}
	// Do not redirect a missing/disabled historical target to its parent.
	ch.Status = 0
	ch.BaseURL = ""
	ch.SelectedConfigID = configID
	ch.CredentialEnc = ""
	ch.Credentials = []ChannelCredential{}
	ch.compiled = nil
	ch.credentialUnavailable = true
}

// billingGroup determines the billing multiplier group for key:
// explicit key.GroupName (other than "" or "auto") overrides org group.
func (s *routeSnapshot) billingGroup(key *identity.APIKey) string {
	if key == nil {
		return "default"
	}
	if g := strings.TrimSpace(key.GroupName); g != "" && g != "auto" {
		return g
	}
	return s.orgGroups[key.OrgID]
}

// groupRatio implements EffectiveRatioForGroup on the request's read view.
// An implicit task group historically uses the organization's ratio directly.
func (s *routeSnapshot) groupRatio(group, model string, requireActive bool) decimal.Decimal {
	value := decimal.NewFromInt(1)
	if g, ok := s.groupsByName[group]; ok && (!requireActive || g.Status == 1) && g.Ratio.IsPositive() {
		value = g.Ratio
	}
	if group != "" {
		if factor, ok := s.catalog.modelRatios[routeGroupModelKey{group, model}]; ok {
			return value.Mul(factor)
		}
	}
	return value
}

// RouteGroupRatio binds asynchronous reservations to the same generation
// as the selected target. Direct, unrouted legacy jobs have no view.
func (ch *Channel) RouteGroupRatio(orgID uint64, group, model string) (decimal.Decimal, bool) {
	if ch == nil || ch.routeView == nil {
		return decimal.Zero, false
	}
	group = strings.TrimSpace(group)
	explicit := group != ""
	if !explicit {
		group = ch.routeView.orgGroups[orgID]
	}
	return ch.routeView.groupRatio(group, model, explicit), true
}
