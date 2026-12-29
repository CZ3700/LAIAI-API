package task

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const taskQuoteVersion = 1

var errBillingSnapshot = errors.New("task billing snapshot unavailable")

// Keep the existing feature JSON readable by draft consumers. The separate
// marker in request_meta_json distinguishes a damaged quote from a task
// submitted by older writers that only recorded a PID.
type taskBillingFeatures struct {
	pricing.ExtractedFeatures
	ImageUSD *decimal.Decimal `json:"image_usd,omitempty"`
	QuoteEnc string           `json:"billing_snapshot_enc,omitempty"`
}

// Preserve the pricing engine's complete rule, including tiers, channel
// overrides and time configuration. Only the two effective discounts from a
// model binding take part in task settlement.
type taskRuleQuote struct {
	TaskID, Model, FeaturesHash  string
	OrgID, APIKeyID              uint64
	Rule                         pricing.BillingRule
	SiteDiscount, GlobalDiscount decimal.Decimal
	SiteEnabled, GlobalEnabled   int8
}

func (s *Service) pinTaskRule(t *Task, b *pricing.ModelRuleBinding, rule *pricing.BillingRule) error {
	var snapshot taskBillingFeatures
	if err := json.Unmarshal([]byte(t.FeaturesJSON), &snapshot.ExtractedFeatures); err != nil {
		return errBillingSnapshot
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	meta.BillingVersion = 0
	if rule != nil {
		if rule.PID == "" || rule.PID != t.BillingRulePID || s.Keyring == nil {
			return errBillingSnapshot
		}
		quote := taskRuleQuote{
			TaskID: t.TaskID, OrgID: t.OrgID, APIKeyID: t.APIKeyID, Model: t.Model,
			FeaturesHash: digest(encodeFeaturesSnapshot(snapshot.ExtractedFeatures)), Rule: *rule,
		}
		if b != nil {
			quote.SiteDiscount, quote.SiteEnabled = b.SiteDiscount, b.SiteDiscountEnabled
			quote.GlobalDiscount, quote.GlobalEnabled = b.GlobalDiscount, b.GlobalDiscountEnabled
		}
		raw, err := json.Marshal(quote)
		if err != nil {
			return errBillingSnapshot
		}
		snapshot.QuoteEnc, err = s.Keyring.Encrypt(string(raw))
		if err != nil {
			return errBillingSnapshot
		}
		meta.BillingVersion = taskQuoteVersion
	}
	features, err := json.Marshal(snapshot)
	if err != nil {
		return errBillingSnapshot
	}
	metadata, err := json.Marshal(meta)
	if err != nil {
		return errBillingSnapshot
	}
	t.FeaturesJSON, t.RequestMetaJSON = string(features), string(metadata)
	return nil
}

func (s *Service) settlementRule(t *Task) (*pricing.ModelRuleBinding, *pricing.BillingRule, error) {
	version := parseTaskRequestMeta(t.RequestMetaJSON).BillingVersion
	var snapshot taskBillingFeatures
	if t.FeaturesJSON != "" && json.Unmarshal([]byte(t.FeaturesJSON), &snapshot) != nil {
		return nil, nil, errBillingSnapshot
	}
	if version == 0 && snapshot.QuoteEnc == "" {
		if t.BillingRulePID == "" {
			return nil, nil, nil
		}
		// Historical rows have no immutable rates. Resolve only their own
		// PID, never silently substitute another rule or the zero static rate.
		ctx := context.Background()
		b, rule, err := pricing.ResolveModelRuleContext(ctx, s.DB, t.Model)
		if err != nil {
			return nil, nil, errBillingSnapshot
		}
		if rule == nil || rule.PID != t.BillingRulePID {
			rule, err = pricing.ResolveBillingRuleByPIDContext(ctx, s.DB, t.BillingRulePID)
			if err != nil || rule == nil {
				return nil, nil, errBillingSnapshot
			}
		}
		return b, rule, nil
	}
	if version != taskQuoteVersion || snapshot.QuoteEnc == "" || s.Keyring == nil {
		return nil, nil, errBillingSnapshot
	}
	raw, err := s.Keyring.Decrypt(snapshot.QuoteEnc)
	var q taskRuleQuote
	if err != nil || json.Unmarshal([]byte(raw), &q) != nil ||
		q.TaskID != t.TaskID || q.OrgID != t.OrgID || q.APIKeyID != t.APIKeyID || q.Model != t.Model ||
		q.Rule.PID == "" || q.Rule.PID != t.BillingRulePID || q.FeaturesHash != digest(encodeFeaturesSnapshot(snapshot.ExtractedFeatures)) {
		return nil, nil, errBillingSnapshot
	}
	binding := &pricing.ModelRuleBinding{
		SiteDiscount: q.SiteDiscount, SiteDiscountEnabled: q.SiteEnabled,
		GlobalDiscount: q.GlobalDiscount, GlobalDiscountEnabled: q.GlobalEnabled,
	}
	return binding, &q.Rule, nil
}

// An authenticated successful receipt remains pending and retryable. Do not
// issue an invocation, expose artifacts or settle with a different price.
func (s *Service) deferInvalidQuote(t *Task) {
	t.transitionErr = errBillingSnapshot
	if s.Log != nil {
		s.Log.Error("task billing snapshot unavailable", "task", t.TaskID)
	}
	if t.WorkflowVersion != 2 {
		return
	}
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		r, err := lockRun(tx, t, t.owned)
		if err != nil {
			return err
		}
		updates := clearLease()
		updates["next_due"] = gorm.Expr("LEAST(deadline,clock_timestamp()+interval '30 seconds')")
		return advanceRun(tx, r, r.Phase, "billing_snapshot_invalid", updates)
	})
	if err != nil {
		t.transitionErr = err
	}
}
