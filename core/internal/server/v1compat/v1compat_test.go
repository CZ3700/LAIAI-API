package v1compat_test

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const compatTestSchema = `
CREATE TABLE ext_settings (name TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE api_docs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    parent_id INTEGER DEFAULT NULL,
    title TEXT NOT NULL,
    slug TEXT NOT NULL DEFAULT '',
    content TEXT NOT NULL,
    is_dir INTEGER NOT NULL DEFAULT 0,
    sort_order INTEGER NOT NULL DEFAULT 0,
    is_active INTEGER NOT NULL DEFAULT 1,
    category_id INTEGER DEFAULT NULL,
    is_preset INTEGER NOT NULL DEFAULT 0,
    default_expanded INTEGER NOT NULL DEFAULT 0,
    translations_json TEXT NOT NULL DEFAULT '{}',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE billing_rules (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    pid TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL UNIQUE,
    provider_id INTEGER DEFAULT NULL,
    type_id INTEGER DEFAULT NULL,
    billing_type TEXT NOT NULL DEFAULT 'tokens',
    billing_rule TEXT NOT NULL DEFAULT 'standard',
    pricing_type TEXT NOT NULL DEFAULT 'standard',
    prompt_rate NUMERIC NOT NULL DEFAULT 0,
    completion_rate NUMERIC NOT NULL DEFAULT 0,
    cached_rate NUMERIC NOT NULL DEFAULT 0,
    claude_cache_creation_rate NUMERIC NOT NULL DEFAULT 0,
    claude_cache_read_rate NUMERIC NOT NULL DEFAULT 0,
    fixed_rate NUMERIC NOT NULL DEFAULT 0,
    duration_rate NUMERIC NOT NULL DEFAULT 0,
    pricing_tiers TEXT NOT NULL DEFAULT '[]',
    extended_config TEXT NOT NULL DEFAULT '{}',
    is_active INTEGER NOT NULL DEFAULT 1,
    is_system INTEGER NOT NULL DEFAULT 0,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE model_rule_bindings (
    model TEXT PRIMARY KEY,
    display_name TEXT NOT NULL DEFAULT '',
    model_alias TEXT NOT NULL DEFAULT '',
    billing_rule_id INTEGER NOT NULL DEFAULT 0,
    forward_rule_ids TEXT NOT NULL DEFAULT '[]',
    pre_deduction NUMERIC NOT NULL DEFAULT 0,
    enable_log_content INTEGER NOT NULL DEFAULT 0,
    site_discount NUMERIC NOT NULL DEFAULT 1,
    site_discount_enabled INTEGER NOT NULL DEFAULT 0,
    global_discount NUMERIC NOT NULL DEFAULT 1,
    global_discount_enabled INTEGER NOT NULL DEFAULT 0,
    discount_schedule TEXT NOT NULL DEFAULT '',
    is_listed INTEGER NOT NULL DEFAULT 1,
    is_active INTEGER NOT NULL DEFAULT 1,
    sort_order INTEGER NOT NULL DEFAULT 0,
    uid INTEGER NOT NULL DEFAULT 0,
    mid TEXT NOT NULL DEFAULT '',
    original_id TEXT NOT NULL DEFAULT '',
    provider_id INTEGER NOT NULL DEFAULT 0,
    api_provider_id INTEGER NOT NULL DEFAULT 0,
    type_id INTEGER NOT NULL DEFAULT 0,
    feature_attributes TEXT NOT NULL DEFAULT '[]',
    remark TEXT NOT NULL DEFAULT '',
    group_ratios_json TEXT NOT NULL DEFAULT '{}',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE model_prices (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    model TEXT NOT NULL UNIQUE,
    input_usd_per_1m NUMERIC NOT NULL DEFAULT 0,
    output_usd_per_1m NUMERIC NOT NULL DEFAULT 0,
    cached_input_usd_per_1m NUMERIC NOT NULL DEFAULT 0,
    image_usd NUMERIC NOT NULL DEFAULT 0,
    per_call_usd NUMERIC NOT NULL DEFAULT 0,
    tts_usd_per_1k_chars NUMERIC NOT NULL DEFAULT 0,
    transcription_usd_per_call NUMERIC NOT NULL DEFAULT 0,
    audio_input_usd_per_1m NUMERIC NOT NULL DEFAULT 0,
    audio_output_usd_per_1m NUMERIC NOT NULL DEFAULT 0
);
CREATE TABLE model_meta (
    model TEXT PRIMARY KEY,
    vendor TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT '',
    tags TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    context_length INTEGER NOT NULL DEFAULT 0,
    icon TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE channels (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL DEFAULT '',
    provider TEXT NOT NULL DEFAULT 'openai',
    base_url TEXT NOT NULL DEFAULT '',
    models TEXT NOT NULL DEFAULT '',
    status INTEGER NOT NULL DEFAULT 1,
    owner_org_id INTEGER NOT NULL DEFAULT 0,
    raw_provider_type TEXT NOT NULL DEFAULT '',
    preset_id INTEGER NOT NULL DEFAULT 0,
    group_aid TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    default_forward_rule_id INTEGER NOT NULL DEFAULT 0,
    user_groups_csv TEXT NOT NULL DEFAULT '',
    exclude_user_groups_csv TEXT NOT NULL DEFAULT '',
    config_json TEXT NOT NULL DEFAULT '{}'
);
CREATE TABLE group_ratios (
    name TEXT PRIMARY KEY,
    ratio NUMERIC NOT NULL DEFAULT 1,
    display_name TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    is_public INTEGER NOT NULL DEFAULT 1,
    status INTEGER NOT NULL DEFAULT 1,
    sort_order INTEGER NOT NULL DEFAULT 0,
    allowed_levels_json TEXT NOT NULL DEFAULT '[]',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE service_group_grants (
    org_id INTEGER NOT NULL,
    group_name TEXT NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (org_id, group_name)
);
CREATE TABLE channel_groups (
    channel_id INTEGER NOT NULL,
    group_name TEXT NOT NULL,
    priority_override INTEGER,
    status INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (channel_id, group_name)
);
CREATE TABLE channel_models (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    channel_id INTEGER NOT NULL,
    model TEXT NOT NULL,
    model_uid INTEGER NOT NULL DEFAULT 0,
    upstream_model TEXT NOT NULL DEFAULT '',
    forward_rule_id INTEGER NOT NULL DEFAULT 0,
    billing_rule_id INTEGER NOT NULL DEFAULT 0,
    weight_override INTEGER NOT NULL DEFAULT 0,
    res_mapping_json TEXT NOT NULL DEFAULT '{}',
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (channel_id, model)
);
CREATE TABLE model_classifications (
    id INTEGER NOT NULL,
    kind TEXT NOT NULL,
    name TEXT NOT NULL,
    name_en TEXT NOT NULL DEFAULT '',
    logo TEXT NOT NULL DEFAULT '',
    remark TEXT NOT NULL DEFAULT '',
    default_features TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    is_active INTEGER NOT NULL DEFAULT 1,
    is_system INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (kind, id)
);
`

func openCompatDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.Exec(compatTestSchema).Error; err != nil {
		t.Fatalf("exec schema: %v", err)
	}
	return db
}

func TestPresetDocsAndCRUD(t *testing.T) {
	ctx := t.Context()
	db := openCompatDB(t)

	tree, err := v1compat.ListDocTree(ctx, db, "zh", true)
	if err != nil {
		t.Fatalf("ListDocTree failed: %v", err)
	}
	if len(tree) == 0 || tree[0].Slug != "quickstart" {
		t.Fatalf("expected quickstart root dir, got %+v", tree)
	}
	// doc0003 should be endpoints under quickstart
	doc3, err := v1compat.GetDocDetail(ctx, db, 3, "en", false, true)
	if err != nil {
		t.Fatalf("GetDocDetail(3) failed: %v", err)
	}
	if doc3.Slug != "endpoints" || doc3.Title != "Available Endpoints Overview" {
		t.Fatalf("unexpected doc3: %+v", doc3)
	}

	// Verify full 9 categories / 33 articles, examples common-errors appendix, multi-lang & stale preset upgrade.
	if len(tree) != 9 {
		t.Fatalf("expected 9 doc categories, got %d", len(tree))
	}
	countNodes := 0
	for _, cat := range tree {
		for _, child := range cat.Children {
			countNodes++
			detail, derr := v1compat.GetDocDetail(ctx, db, child.ID, "zh", false, true)
			if derr != nil || strings.TrimSpace(detail.Content) == "" {
				t.Fatalf("doc %s missing zh content: %v", child.Slug, derr)
			}
			if cat.Slug == "examples" && !strings.Contains(detail.Content, "常见错误码与问题排查") {
				t.Fatalf("examples doc %s missing common-errors appendix", child.Slug)
			}
			if child.Slug == "volc-video" && len(detail.Content) < 6000 {
				t.Fatalf("expected full volc-video doc >=6000 bytes, got %d", len(detail.Content))
			}
			if child.Slug == "error-codes" && len(detail.Content) < 3500 {
				t.Fatalf("expected full error-codes doc >=3500 bytes, got %d", len(detail.Content))
			}
			if child.Slug == "site-api-user" && !strings.Contains(detail.Content, "/api/v1/user/affiliate/transfer") {
				t.Fatalf("expected site-api-user doc to document /api/v1/user/affiliate/transfer")
			}
			if child.Slug == "endpoints" && !strings.Contains(detail.Content, "/api/v3/responses") {
				t.Fatalf("expected endpoints doc to include full volcengine/vendor routes")
			}
			if cat.Slug == "examples" {
				enDet, eerr := v1compat.GetDocDetail(ctx, db, child.ID, "en", false, true)
				if eerr != nil || !strings.Contains(enDet.Content, "Common Error Codes") {
					t.Fatalf("examples doc %s missing EN common-errors appendix: %v", child.Slug, eerr)
				}
			}
		}
	}
	if countNodes != 33 {
		t.Fatalf("expected 33 preset articles, got %d", countNodes)
	}
	if jaTree, jerr := v1compat.ListDocTree(ctx, db, "ja", true); jerr != nil || len(jaTree) == 0 || jaTree[0].Title != "1. クイックスタート" {
		t.Fatalf("expected Japanese root category translation, got err=%v tree=%+v", jerr, jaTree)
	}

	// Simulate stale preset content + admin is_active override and verify EnsurePresetDocs upgrades content while preserving is_active.
	if err := db.Model(&v1compat.APIDoc{}).Where("is_preset = 1 AND slug = ?", "volc-video").Updates(map[string]any{
		"content":    "stale placeholder",
		"sort_order": 999,
		"is_active":  0,
	}).Error; err != nil {
		t.Fatalf("seed stale preset: %v", err)
	}
	v1compat.ResetPresetSyncMark(db)
	if err := v1compat.EnsurePresetDocs(ctx, db, false); err != nil {
		t.Fatalf("EnsurePresetDocs upgrade failed: %v", err)
	}
	var upgraded v1compat.APIDoc
	if err := db.Where("is_preset = 1 AND slug = ?", "volc-video").First(&upgraded).Error; err != nil {
		t.Fatalf("reload upgraded preset: %v", err)
	}
	if len(upgraded.Content) < 6000 || upgraded.SortOrder != 50 {
		t.Fatalf("expected preset upgrade (len=%d, sort_order=%d)", len(upgraded.Content), upgraded.SortOrder)
	}
	if upgraded.IsActive != 0 {
		t.Fatalf("expected non-force preset upgrade to preserve is_active=0, got %d", upgraded.IsActive)
	}
	if err := v1compat.EnsurePresetDocs(ctx, db, true); err != nil {
		t.Fatalf("EnsurePresetDocs forceReset failed: %v", err)
	}
	if err := db.Where("is_preset = 1 AND slug = ?", "volc-video").First(&upgraded).Error; err != nil || upgraded.IsActive != 1 {
		t.Fatalf("expected forceReset to restore is_active=1, got %+v err=%v", upgraded, err)
	}

	// Admin CRUD + cycle protection
	customDir, err := v1compat.CreateDoc(ctx, db, v1compat.DocMutationRequest{
		Title:    "自定义目录",
		Slug:     "custom-dir",
		IsDir:    1,
		IsActive: 1,
	})
	if err != nil {
		t.Fatalf("CreateDoc dir failed: %v", err)
	}
	if _, err := v1compat.UpdateDoc(ctx, db, customDir.ID, v1compat.DocMutationRequest{
		ParentID: &customDir.ID,
		Title:    "循环目录",
		Slug:     "custom-dir",
		IsActive: 1,
	}); err == nil {
		t.Fatalf("expected cycle error when setting self as parent")
	}
	if err := v1compat.SetDocDefaultExpanded(ctx, db, customDir.ID, true); err != nil {
		t.Fatalf("SetDocDefaultExpanded failed: %v", err)
	}
	if err := v1compat.DeleteDoc(ctx, db, customDir.ID); err != nil {
		t.Fatalf("DeleteDoc failed: %v", err)
	}
}

func TestBuildPublicMarketplacePrivacyAndBilling(t *testing.T) {
	ctx := t.Context()
	db := openCompatDB(t)

	rule := pricing.BillingRule{
		PID:          "60001",
		Name:         "Seedance 2.0",
		BillingType:  pricing.BillingTypeDuration,
		BillingRule:  "seedance2.0",
		PricingType:  "tiers",
		DurationRate: decimal.RequireFromString("0.08"),
		IsActive:     1,
	}
	if err := db.Create(&rule).Error; err != nil {
		t.Fatalf("create rule: %v", err)
	}
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:         "doubao-seedance-2-0-260128",
		DisplayName:   "Seedance 2.0",
		BillingRuleID: rule.ID,
		IsListed:      1,
		IsActive:      1,
		SortOrder:     100,
	}).Error; err != nil {
		t.Fatalf("create listed binding: %v", err)
	}
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:         "internal-hidden-model",
		DisplayName:   "Hidden",
		BillingRuleID: rule.ID,
		IsListed:      0,
		IsActive:      1,
	}).Error; err != nil {
		t.Fatalf("create unlisted binding: %v", err)
	}
	if err := db.Exec(`INSERT INTO channels(name, provider, base_url, models, status, owner_org_id) VALUES('secret-upstream', 'volcengine', 'https://secret.example.com', 'doubao-seedance-2-0-260128,gpt-4o', 1, 0)`).Error; err != nil {
		t.Fatalf("insert channel: %v", err)
	}
	if err := db.Create(&relay.ModelPrice{
		Model:          "gpt-4o",
		InputUSDPer1M:  decimal.RequireFromString("2.5"),
		OutputUSDPer1M: decimal.RequireFromString("10"),
	}).Error; err != nil {
		t.Fatalf("insert price: %v", err)
	}

	res, err := v1compat.BuildPublicMarketplace(ctx, db)
	if err != nil {
		t.Fatalf("BuildPublicMarketplace failed: %v", err)
	}
	models := res["models"].([]v1compat.MarketplaceModel)
	if len(models) != 2 {
		t.Fatalf("expected 2 listed models (seedance + gpt-4o), got %d", len(models))
	}
	if models[0].ModelID != "doubao-seedance-2-0-260128" || models[0].TypeName != "视频" {
		t.Fatalf("expected sorted seedance first with 视频 category, got %+v", models[0])
	}
}

func TestPresetForwardRulesAllValidAndCascadeVisible(t *testing.T) {
	ctx := t.Context()
	db := openCompatDB(t)
	if err := db.Exec(`
		CREATE TABLE IF NOT EXISTS forward_rules (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			eid TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL UNIQUE,
			rule_type TEXT NOT NULL DEFAULT 'openai',
			category TEXT NOT NULL DEFAULT '聊天',
			config_json TEXT NOT NULL DEFAULT '{}',
			description TEXT NOT NULL DEFAULT '',
			remark TEXT NOT NULL DEFAULT '',
			is_active INTEGER NOT NULL DEFAULT 1,
			is_system INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`).Error; err != nil {
		t.Fatalf("create forward_rules: %v", err)
	}
	if err := v1compat.EnsurePresetRules(ctx, db); err != nil {
		t.Fatalf("EnsurePresetRules: %v", err)
	}
	var rules []forward.ForwardRule
	if err := db.Find(&rules).Error; err != nil {
		t.Fatalf("find forward_rules: %v", err)
	}
	if len(rules) < 50 {
		t.Fatalf("expected >=50 preset forward rules, got %d", len(rules))
	}
	var foundCascade bool
	for _, r := range rules {
		if err := forward.ValidateConfigJSON(r.ConfigJSON); err != nil {
			t.Fatalf("preset forward rule %s (%s) invalid config_json: %v", r.EID, r.Name, err)
		}
		if r.EID == "12184" {
			foundCascade = true
			if v1compat.ShouldHidePluginGatedForwardRule(r) {
				t.Fatalf("cascade forward rule 12184 (%s) must be visible", r.Name)
			}
		}
	}
	if !foundCascade {
		t.Fatal("missing cascade forward rule 12184")
	}
}

func TestBuildPublicMarketplaceDiscountsAndDefaultGroup(t *testing.T) {
	ctx := t.Context()
	db := openCompatDB(t)

	rule := pricing.BillingRule{
		PID:            "60002",
		Name:           "Seedance 2.0",
		BillingType:    pricing.BillingTypeTokens,
		BillingRule:    "seedance2.0",
		PricingType:    "tiers",
		ExtendedConfig: `{"resolution_rates":{"480p":{"with_video":20,"without_video":32},"720p":{"with_video":28,"without_video":46}}}`,
		IsActive:       1,
	}
	if err := db.Create(&rule).Error; err != nil {
		t.Fatalf("create rule: %v", err)
	}
	chatRule := pricing.BillingRule{
		PID:            "60003",
		Name:           "Standard Chat",
		BillingType:    pricing.BillingTypeTokens,
		BillingRule:    "standard",
		PricingType:    "standard",
		PromptRate:     decimal.RequireFromString("6"),
		CompletionRate: decimal.RequireFromString("24"),
		IsActive:       1,
	}
	if err := db.Create(&chatRule).Error; err != nil {
		t.Fatalf("create chat rule: %v", err)
	}
	if err := db.Exec(`INSERT INTO group_ratios(name, ratio, display_name, is_public, status, sort_order) VALUES ('default', 1, '默认分组', 1, 1, 100), ('vip', 0.8, 'VIP分组', 1, 1, 90)`).Error; err != nil {
		t.Fatalf("insert group_ratios: %v", err)
	}

	// 1. Legacy site_discount=1 + site_discount_enabled=1 with global_discount=0.75 + unbound model -> default group.
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:                 "doubao-seed-evolving",
		DisplayName:           "doubao-seed-evolving",
		BillingRuleID:         chatRule.ID,
		SiteDiscount:          decimal.RequireFromString("1"),
		SiteDiscountEnabled:   1,
		GlobalDiscount:        decimal.RequireFromString("0.75"),
		GlobalDiscountEnabled: 1,
		IsListed:              1,
		IsActive:              1,
		SortOrder:             200,
	}).Error; err != nil {
		t.Fatalf("create chat binding: %v", err)
	}

	// 2. Active limited resolution_discounts overriding base global_discount=0.85, bound only to vip channel.
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:                 "doubao-seedance-2-0-260128",
		DisplayName:           "doubao-seedance-2-0-260128",
		BillingRuleID:         rule.ID,
		SiteDiscount:          decimal.RequireFromString("0.5"),
		SiteDiscountEnabled:   1,
		GlobalDiscount:        decimal.RequireFromString("0.85"),
		GlobalDiscountEnabled: 1,
		DiscountSchedule:      `{"enabled":false,"slots":[],"limited":{"enabled":true,"resolution_discounts":{"480P":0.6,"720p":0.73}}}`,
		IsListed:              1,
		IsActive:              1,
		SortOrder:             100,
	}).Error; err != nil {
		t.Fatalf("create seedance binding: %v", err)
	}
	if err := db.Exec(`INSERT INTO channels(name, provider, base_url, models, user_groups_csv, status, owner_org_id) VALUES('vip-ch', 'volcengine', 'https://example.com', 'doubao-seedance-2-0-260128', 'vip', 1, 0)`).Error; err != nil {
		t.Fatalf("insert vip channel: %v", err)
	}

	res, err := v1compat.BuildPublicMarketplace(ctx, db)
	if err != nil {
		t.Fatalf("BuildPublicMarketplace: %v", err)
	}
	models := res["models"].([]v1compat.MarketplaceModel)
	if len(models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(models))
	}

	byID := make(map[string]v1compat.MarketplaceModel, len(models))
	for _, m := range models {
		byID[m.ModelID] = m
	}

	chat := byID["doubao-seed-evolving"]
	if chat.GlobalDiscount != 0.75 || chat.SiteDiscountEnabled != 0 {
		t.Fatalf("expected legacy floor disabled and global=0.75, got global=%v site_en=%d", chat.GlobalDiscount, chat.SiteDiscountEnabled)
	}
	if len(chat.Groups) != 1 || chat.Groups[0] != "default" {
		t.Fatalf("expected unbound model in default group, got %v", chat.Groups)
	}

	sd := byID["doubao-seedance-2-0-260128"]
	if sd.BaseGlobalDiscount == nil || *sd.BaseGlobalDiscount != 0.85 {
		t.Fatalf("expected base_global_discount=0.85, got %v", sd.BaseGlobalDiscount)
	}
	if sd.GlobalDiscount != 0.6 {
		t.Fatalf("expected global_discount=0.6 (min resolution discount), got %v", sd.GlobalDiscount)
	}
	if sd.ResolutionDiscounts["480p"] != 0.6 || sd.ResolutionDiscounts["720p"] != 0.73 {
		t.Fatalf("expected normalized resolution_discounts, got %v", sd.ResolutionDiscounts)
	}
	if len(sd.Groups) != 1 || sd.Groups[0] != "vip" {
		t.Fatalf("expected vip channel model strictly in vip group, got %v", sd.Groups)
	}
}

func TestPresetDocsKeepAdditionalLocalesAcrossRestart(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	tree, err := v1compat.ListDocTree(ctx, db, "zh", true)
	if err != nil || len(tree) == 0 || len(tree[0].Children) == 0 {
		t.Fatalf("load presets: %v", err)
	}
	dir, article := tree[0].ID, tree[0].Children[0].ID
	for _, id := range []uint64{dir, article} {
		row, err := v1compat.GetDocDetail(ctx, db, id, "zh", false, true)
		if err != nil {
			t.Fatal(err)
		}
		_, err = v1compat.UpdateDoc(ctx, db, id, v1compat.DocMutationRequest{
			Title: row.Title, Slug: row.Slug, ParentID: row.ParentID, Content: row.Content,
			IsActive: 1, IsDir: row.IsDir, SortOrder: row.SortOrder,
			Translations: map[string]v1compat.DocTranslationInput{"es": {Title: "Inicio", Content: "Primeros pasos"}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	v1compat.ResetPresetSyncMark(db)
	tree, err = v1compat.ListDocTree(ctx, db, "es", true)
	if err != nil || len(tree) == 0 || tree[0].Title != "Inicio" {
		t.Errorf("lost directory translation on restart: %v", err)
	}
	detail, err := v1compat.GetDocDetail(ctx, db, article, "es", true, true)
	if err != nil || detail.Title != "Inicio" || detail.Content != "Primeros pasos" {
		t.Errorf("lost article translation on restart: %v", err)
	}
	if err := v1compat.EnsurePresetDocs(ctx, db, true); err != nil {
		t.Fatal(err)
	}
	detail, err = v1compat.GetDocDetail(ctx, db, article, "es", true, true)
	if err != nil || detail.Title == "Inicio" {
		t.Fatalf("explicit reset did not restore preset translations: %v", err)
	}
}
