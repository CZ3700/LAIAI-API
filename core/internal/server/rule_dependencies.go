package server

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Rule mutations and new references must observe each other. Readers of the
// rule row hold FOR SHARE until the binding and its generation commit.
var errRuleConflict = errors.New("active compatible rule required")

func lockActiveRules(tx *gorm.DB, table string, ids []uint64) error {
	ids = compactUintIDs(ids)
	if len(ids) == 0 {
		return nil
	}
	var found []uint64
	if err := tx.Table(table).Clauses(clause.Locking{Strength: "SHARE"}).Where("id IN ? AND is_active=1", ids).Order("id").Pluck("id", &found).Error; err != nil {
		return err
	}
	if len(ids) != len(found) {
		return errRuleConflict
	}
	return nil
}
func lockChannelRules(tx *gorm.DB, def uint64, fwd, bill map[string]uint64) error {
	fs, bs := []uint64{def}, []uint64{}
	for _, id := range fwd {
		fs = append(fs, id)
	}
	for _, id := range bill {
		bs = append(bs, id)
	}
	if err := lockActiveRules(tx, "forward_rules", fs); err != nil {
		return err
	}
	return lockActiveRules(tx, "billing_rules", bs)
}

// Binding writes use an explicit column allowlist. A label edit must not
// change routing, diagnostic consent, internal identifiers or rates.
func upsertBindingPatch(tx *gorm.DB, b *pricing.ModelRuleBinding, fields map[string]json.RawMessage, v1 bool) error {
	columns := []string{}
	add := func(src, dst string) {
		if raw, ok := fields[src]; ok && (string(raw) != "null" || v1 && (src == "provider_id" || src == "api_provider_id" || src == "type_id")) && !slices.Contains(columns, dst) {
			columns = append(columns, dst)
		}
	}
	for _, key := range []string{"model_alias", "billing_rule_id", "forward_rule_ids", "pre_deduction", "enable_log_content", "site_discount", "site_discount_enabled", "global_discount", "global_discount_enabled", "discount_schedule", "is_listed", "is_active", "sort_order"} {
		add(key, key)
	}
	if v1 {
		add("name", "display_name")
		add("model_id_alias", "model_alias")
		add("group_ratios", "group_ratios_json")
		for _, key := range []string{"original_id", "provider_id", "api_provider_id", "type_id", "feature_attributes", "remark"} {
			add(key, key)
		}
	} else {
		add("display_name", "display_name")
	}
	if slices.Contains(columns, "forward_rule_ids") {
		var ids []uint64
		if json.Unmarshal([]byte(b.ForwardRuleIDs), &ids) != nil || slices.Contains(ids, uint64(0)) {
			return errRuleConflict
		}
		if err := lockActiveRules(tx, "forward_rules", ids); err != nil {
			return err
		}
	}
	if slices.Contains(columns, "billing_rule_id") {
		if err := lockActiveRules(tx, "billing_rules", []uint64{b.BillingRuleID}); err != nil {
			return err
		}
	}
	on := clause.OnConflict{Columns: []clause.Column{{Name: "model"}}}
	if len(columns) == 0 {
		on.DoNothing = true
	} else {
		on.DoUpdates = clause.AssignmentColumns(append(columns, "updated_at"))
	}
	if err := tx.Clauses(on).Create(b).Error; err != nil {
		return err
	}
	var stored pricing.ModelRuleBinding
	if err := tx.Where("model=?", b.Model).Take(&stored).Error; err != nil {
		return err
	}
	*b = stored
	return nil
}

type ruleResolution struct {
	Replacement uint64 `json:"replacement_rule_id"`
	Disable     bool   `json:"disable_dependents"`
}

type ruleReferences struct {
	Models    []string                   `json:"models"`
	Channels  []uint64                   `json:"channel_ids"`
	Overrides []relay.ChannelModelMeta   `json:"-"`
	Bindings  []pricing.ModelRuleBinding `json:"-"`
}

func ruleDependents(tx *gorm.DB, id uint64, billing bool) (ruleReferences, error) {
	ref := ruleReferences{Models: []string{}, Channels: []uint64{}}
	var bindings []pricing.ModelRuleBinding
	q := tx.Select("model,forward_rule_ids").Clauses(clause.Locking{Strength: "UPDATE"}).Order("model")
	if billing {
		q = q.Where("billing_rule_id=? AND is_listed=1", id)
	} else {
		q = q.Where("is_active=1 AND forward_rule_ids <> '' AND forward_rule_ids <> '[]'")
	}
	if err := q.Find(&bindings).Error; err != nil {
		return ref, err
	}
	for _, b := range bindings {
		if !billing {
			var ids []uint64
			if err := json.Unmarshal([]byte(b.ForwardRuleIDs), &ids); err != nil {
				return ref, err
			}
			if !slices.Contains(ids, id) {
				continue
			}
		}
		ref.Models = append(ref.Models, b.Model)
		ref.Bindings = append(ref.Bindings, b)
	}
	col := "forward_rule_id"
	if billing {
		col = "billing_rule_id"
	} else {
		if err := tx.Model(&relay.Channel{}).Clauses(clause.Locking{Strength: "UPDATE"}).Where("default_forward_rule_id=? AND status=1", id).Order("id").Pluck("id", &ref.Channels).Error; err != nil {
			return ref, err
		}
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(col+"=? AND enabled=1", id).Order("channel_id,model").Find(&ref.Overrides).Error; err != nil {
		return ref, err
	}
	for _, cm := range ref.Overrides {
		ref.Models = append(ref.Models, cm.Model)
		ref.Channels = append(ref.Channels, cm.ChannelID)
	}
	slices.Sort(ref.Models)
	ref.Models = slices.Compact(ref.Models)
	slices.Sort(ref.Channels)
	ref.Channels = slices.Compact(ref.Channels)
	return ref, nil
}

// Lock both rule IDs in the same order for concurrent A→B and B→A requests.
func lockRuleChange(tx *gorm.DB, id uint64, billing bool, r ruleResolution) error {
	if id == r.Replacement || (r.Disable && r.Replacement != 0) {
		return errRuleConflict
	}
	want := []uint64{id}
	if r.Replacement > 0 {
		want = append(want, r.Replacement)
	}
	q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", want).Order("id")
	if billing {
		var rows []pricing.BillingRule
		if err := q.Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != len(want) {
			return errRuleConflict
		}
		if r.Replacement != 0 {
			if rows[0].BillingType != rows[1].BillingType {
				return errRuleConflict
			}
			for _, row := range rows {
				if row.ID == r.Replacement && row.IsActive != 1 {
					return errRuleConflict
				}
			}
		}
		return nil
	}
	var rows []forward.ForwardRule
	if err := q.Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) != len(want) {
		return errRuleConflict
	}
	if r.Replacement != 0 {
		if strings.TrimSpace(rows[0].Category) != strings.TrimSpace(rows[1].Category) {
			return errRuleConflict
		}
		for _, row := range rows {
			if row.ID == r.Replacement && (row.IsActive != 1 || forward.ValidateConfigJSON(row.ConfigJSON) != nil) {
				return errRuleConflict
			}
		}
	}
	return nil
}

func (ref *ruleReferences) resolve(tx *gorm.DB, id uint64, billing bool, r ruleResolution) error {
	if len(ref.Models)+len(ref.Channels) == 0 {
		return nil
	}
	if !r.Disable && r.Replacement == 0 {
		return errRuleConflict
	}
	for _, b := range ref.Bindings {
		up := map[string]any{}
		switch {
		case r.Disable:
			up["is_active"] = 0
			up["is_listed"] = 0
		case billing:
			up["billing_rule_id"] = r.Replacement
		default:
			var ids []uint64
			if err := json.Unmarshal([]byte(b.ForwardRuleIDs), &ids); err != nil {
				return err
			}
			for i, v := range ids {
				if v == id {
					ids[i] = r.Replacement
				}
			}
			raw, _ := json.Marshal(deduplicateUint64s(ids))
			up["forward_rule_ids"] = string(raw)
		}
		if err := tx.Model(&pricing.ModelRuleBinding{}).Where("model=?", b.Model).Updates(up).Error; err != nil {
			return err
		}
	}
	col := "forward_rule_id"
	if billing {
		col = "billing_rule_id"
	} else {
		up := map[string]any{"default_forward_rule_id": r.Replacement}
		if r.Disable {
			up = map[string]any{"status": 2}
		}
		if err := tx.Model(&relay.Channel{}).Where("default_forward_rule_id=? AND status=1", id).Updates(up).Error; err != nil {
			return err
		}
	}
	up := map[string]any{col: r.Replacement}
	if r.Disable {
		up = map[string]any{"enabled": 0}
	}
	return tx.Model(&relay.ChannelModelMeta{}).Where(col+"=? AND enabled=1", id).Updates(up).Error
}

func (s *Server) changeReferencedRule(c *gin.Context, id uint64, billing bool, r ruleResolution, updates map[string]any) bool {
	var ref ruleReferences
	err := s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := lockRuleChange(tx, id, billing, r); err != nil {
			return err
		}
		if updates == nil || updates["is_active"] == int8(0) {
			var err error
			ref, err = ruleDependents(tx, id, billing)
			if err != nil {
				return err
			}
			if err := ref.resolve(tx, id, billing, r); err != nil {
				return err
			}
		} else if r.Replacement != 0 || r.Disable {
			return errRuleConflict
		}
		var obj any = &forward.ForwardRule{}
		if billing {
			obj = &pricing.BillingRule{}
		}
		if updates == nil {
			return tx.Where("id=? AND is_system<>1", id).Delete(obj).Error
		}
		return tx.Model(obj).Where("id=?", id).Updates(updates).Error
	})
	if err != nil {
		if errors.Is(err, errRuleConflict) {
			resp := gin.H{"error": "rule in use or incompatible replacement", "dependencies": ref}
			if billing {
				resp["listed_models_using_rule"] = ref.Models
			}
			c.JSON(409, resp)
		} else {
			fail(c, 500, "rule change failed")
		}
		return false
	}
	if r.Disable || r.Replacement != 0 {
		s.invalidateCache(relay.KindAll, "")
	}
	return true
}
