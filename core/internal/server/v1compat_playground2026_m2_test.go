package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const pg2026M2SkillsSchema = `
CREATE TABLE IF NOT EXISTS playground_2026_skill_categories (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    name_en TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    is_system INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS playground_2026_skills (
    id TEXT PRIMARY KEY,
    user_id INTEGER,
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    body_md TEXT NOT NULL DEFAULT '',
    applies_to TEXT NOT NULL DEFAULT '[]',
    trigger_words TEXT NOT NULL DEFAULT '[]',
    source TEXT NOT NULL DEFAULT 'user',
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
INSERT INTO playground_2026_skill_categories (id, name, name_en, sort_order, is_system) VALUES
  ('chat', '聊天', 'Chat', 10, 1),
  ('image', '图片', 'Image', 20, 1),
  ('video', '视频', 'Video', 30, 1),
  ('audio', '声音', 'Audio', 40, 1);
INSERT INTO playground_2026_skills (id, user_id, slug, name, description, body_md, applies_to, trigger_words, source, enabled) VALUES
  ('pg2026-skill-prompt-rewriter', NULL, 'prompt-rewriter', '提示词改写', '官方改写助手', '你是提示词改写助手', '["chat","image"]', '[]', 'official', 1);
`

func setupPG2026M2Tables(t *testing.T, db *gorm.DB) {
	t.Helper()
	setupPG2026Tables(t, db)
	if err := db.Exec(pg2026M2SkillsSchema).Error; err != nil {
		t.Fatalf("pg2026 m2 schema: %v", err)
	}
}

func TestPlayground2026M2SkillsPromptOptimizeAndAdminConfig(t *testing.T) {
	f, db := setupRelayServer(t)
	setupPG2026M2Tables(t, db)

	// Register admin & two normal users
	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "m2adm@test.com", "password": "longenough1"})
	db.Model(&identity.User{}).Where("email_canonical = ?", "m2adm@test.com").Update("role", identity.PlatRoleSuperadmin)
	_, admLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "m2adm@test.com", "password": "longenough1"})
	admTok, _ := admLogin["token"].(string)

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "m2u1@test.com", "password": "longenough1"})
	_, u1Login := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "m2u1@test.com", "password": "longenough1"})
	u1Tok, _ := u1Login["token"].(string)
	var u1 identity.User
	db.Where("email_canonical = ?", "m2u1@test.com").First(&u1)
	var u1Org identity.OrgMember
	db.Where("user_id = ?", u1.ID).First(&u1Org)

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "m2u2@test.com", "password": "longenough1"})
	_, u2Login := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "m2u2@test.com", "password": "longenough1"})
	u2Tok, _ := u2Login["token"].(string)

	// 1. Skills categories & official seed + CRUD + RBAC + isolation
	wCats, catsOut := f.do(t, http.MethodGet, "/api/v1/playground-2026/skill-categories", u1Tok, nil)
	if wCats.Code != http.StatusOK || len(catsOut["data"].([]any)) != 4 {
		t.Fatalf("skill-categories = %d %v", wCats.Code, catsOut)
	}
	wSkills, skList := f.do(t, http.MethodGet, "/api/v1/playground-2026/skills?category=image", u1Tok, nil)
	if wSkills.Code != http.StatusOK || len(skList["data"].([]any)) != 1 {
		t.Fatalf("official skill list = %d %v", wSkills.Code, skList)
	}
	// Editing/deleting official skill -> 403
	wOffEdit, _ := f.do(t, http.MethodPatch, "/api/v1/playground-2026/skills/pg2026-skill-prompt-rewriter", u1Tok, map[string]any{"name": "hack"})
	if wOffEdit.Code != http.StatusForbidden {
		t.Fatalf("expected 403 editing official skill, got %d", wOffEdit.Code)
	}
	// Create custom skill for u1
	wCreate, createdSk := f.do(t, http.MethodPost, "/api/v1/playground-2026/skills", u1Tok, map[string]any{
		"enabled":    0,
		"name":       "电商海报专家",
		"body_md":    "输出高转化海报提示词",
		"applies_to": []string{"chat", "image"},
	})
	if wCreate.Code != http.StatusCreated || createdSk["enabled"] != float64(0) {
		t.Fatalf("create skill = %d %v", wCreate.Code, createdSk)
	}
	skID, _ := createdSk["id"].(string)
	// u2 cannot edit/delete u1's skill -> 404
	wCross, _ := f.do(t, http.MethodDelete, "/api/v1/playground-2026/skills/"+skID, u2Tok, nil)
	if wCross.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant delete skill, got %d", wCross.Code)
	}
	// u1 can update & delete own skill
	wUpd, _ := f.do(t, http.MethodPatch, "/api/v1/playground-2026/skills/"+skID, u1Tok, map[string]any{"description": "updated"})
	if wUpd.Code != http.StatusOK {
		t.Fatalf("update skill = %d", wUpd.Code)
	}
	wDel, _ := f.do(t, http.MethodDelete, "/api/v1/playground-2026/skills/"+skID, u1Tok, nil)
	if wDel.Code != http.StatusOK {
		t.Fatalf("delete skill = %d", wDel.Code)
	}

	// 2. Non-admin gets 403 on admin playground config
	wForbid, _ := f.do(t, http.MethodGet, "/api/v1/admin/playground-2026/config", u1Tok, nil)
	if wForbid.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on admin pg2026 config for regular user, got %d", wForbid.Code)
	}

	// 3. Admin seeds 17 official schemes, overrides models, sets default quota & space grant
	if err := f.srv.warmCaches(t.Context(), func() {}); err != nil {
		t.Fatal(err)
	}
	wSeed, seedOut := f.do(t, http.MethodPost, "/api/v1/admin/playground-2026/schemes/seed-official", admTok, map[string]any{"reset": true})
	if wSeed.Code != http.StatusOK || int(seedOut["seeded_count"].(float64)) < 17 {
		t.Fatalf("seed-official = %d %v", wSeed.Code, seedOut)
	}
	t.Run("restore missing schemes without changing customized parameters", func(t *testing.T) {
		const schemes = "/api/v1/admin/playground-2026/schemes"
		custom := map[string]any{
			"name": "Custom image", "type": "image", "endpoint": "/v1/images/generations", "params": []any{},
		}
		w, _ := f.do(t, http.MethodPut, schemes+"/seedream_5_5", admTok, custom)
		if w.Code != http.StatusOK {
			t.Fatalf("customize scheme = %d", w.Code)
		}
		w, _ = f.do(t, http.MethodDelete, schemes+"/audio_transcription", admTok, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("delete scheme = %d", w.Code)
		}
		w, out := f.do(t, http.MethodPost, schemes+"/seed-official", admTok, map[string]any{"reset": false})
		if w.Code != http.StatusOK {
			t.Fatalf("seed missing = %d", w.Code)
		}
		byID := map[string]map[string]any{}
		for _, item := range out["data"].([]any) {
			row := item.(map[string]any)
			byID[row["id"].(string)] = row
		}
		image := byID["seedream_5_5"]
		if image["name"] != custom["name"] || image["image_special_params"] != nil || image["max_reference_images"] != nil {
			t.Errorf("custom scheme changed: name=%v refs=%v", image["name"], image["max_reference_images"])
		}
		if byID["audio_transcription"]["endpoint"] != "/v1/audio/transcriptions" {
			t.Error("missing transcription scheme")
		}
	})
	bRule := pricing.BillingRule{
		PID: "bill-m2-chat", Name: "M2 Chat", BillingType: pricing.BillingTypeTokens,
		BillingRule: "standard", PromptRate: decimal.NewFromInt(1), CompletionRate: decimal.NewFromInt(2), IsActive: 1,
	}
	db.Create(&bRule)
	db.Create(&pricing.ModelRuleBinding{
		Model: "m2-chat-opt", Mid: "m-m2-chat", DisplayName: "M2 Chat Opt", UID: 9961,
		BillingRuleID: bRule.ID, IsListed: 1, IsActive: 1, SiteDiscount: decimal.NewFromInt(1), GlobalDiscount: decimal.NewFromInt(1),
	})
	db.Create(&pricing.ModelRuleBinding{
		Model: "m2-hidden-img", Mid: "m-m2-hidden", DisplayName: "M2 Hidden", UID: 9962, SortOrder: 100,
		BillingRuleID: bRule.ID, IsListed: 1, IsActive: 1, SiteDiscount: decimal.NewFromInt(1), GlobalDiscount: decimal.NewFromInt(1),
	})

	db.Create(&pricing.ModelRuleBinding{
		Model: "m2-no-route", Mid: "m-m2-no-route", DisplayName: "No route", UID: 9963, SortOrder: 90,
		BillingRuleID: bRule.ID, IsListed: 1, IsActive: 1,
		SiteDiscount: decimal.NewFromInt(1), GlobalDiscount: decimal.NewFromInt(1),
	})

	disabled := false
	wPutCfg, _ := f.do(t, http.MethodPut, "/api/v1/admin/playground-2026/config", admTok, map[string]any{
		"default_quota_mb": 250,
		"model_overrides": map[string]any{
			"m-m2-hidden": map[string]any{"enabled": disabled},
		},
		"error_mappings": []map[string]string{
			{"pattern": "boom_err", "message": "服务繁忙，请稍后再试"},
		},
	})
	if wPutCfg.Code != http.StatusOK {
		t.Fatalf("admin put config = %d", wPutCfg.Code)
	}
	wPub, pubOut := f.do(t, http.MethodGet, "/api/v1/playground-2026/public-config", u1Tok, nil)
	if wPub.Code != http.StatusOK || strings.Contains(wPub.Body.String(), "m2-hidden-img") {
		t.Fatalf("after config save, status=%d, quota=%v, disabled model visible=%v",
			wPub.Code, pubOut["default_quota_mb"], strings.Contains(wPub.Body.String(), "m2-hidden-img"))
	}
	if !strings.Contains(wPub.Body.String(), "boom_err") {
		t.Fatalf("expected custom error mapping in public-config")
	}
	t.Run("reject_invalid_quota_without_writing_part_of_the_config", func(t *testing.T) {
		payload := map[string]any{"default_quota_mb": -1, "error_mappings": []any{}}
		w, _ := f.do(t, http.MethodPut, "/api/v1/admin/playground-2026/config", admTok, payload)
		if w.Code != http.StatusBadRequest || !strings.Contains(f.srv.getSetting(pg2026KeyErrorMappings), "boom_err") {
			t.Fatalf("invalid quota wrote other settings or returned %d", w.Code)
		}
	})
	// Default quota 250MB applies to u2 (no grant); u1 gets explicit 500MB grant
	wStats2, st2 := f.do(t, http.MethodGet, "/api/v1/playground-2026/storage-stats", u2Tok, nil)
	if wStats2.Code != http.StatusOK || int64(st2["quota_bytes"].(float64)) != 250*1024*1024 {
		t.Fatalf("expected default quota 250MB for u2, got %d %v", wStats2.Code, st2)
	}
	t.Run("grants require an existing user", func(t *testing.T) {
		const path = "/api/v1/admin/playground-2026/space-grants"
		payload := map[string]int{"user_id": 999999, "quota_mb": 25}
		w, _ := f.do(t, http.MethodPost, path, admTok, payload)
		if w.Code != http.StatusNotFound {
			t.Fatalf("unassigned user ID grant = %d", w.Code)
		}
	})
	wGrant, _ := f.do(t, http.MethodPost, "/api/v1/admin/playground-2026/space-grants", admTok, map[string]any{
		"user_query": "m2u1@test.com",
		"quota_mb":   500,
		"remark":     "vip",
	})
	if wGrant.Code != http.StatusOK {
		t.Fatalf("upsert space grant = %d", wGrant.Code)
	}
	t.Run("admin settings and quota page agree", func(t *testing.T) {
		const base = "/api/v1/admin/playground-2026/"
		for _, tc := range []struct{ name, key string }{
			{"config", "space_grants"},
			{"space-grants", "data"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				w, out := f.do(t, http.MethodGet, base+tc.name, admTok, nil)
				rows, _ := out[tc.key].([]any)
				if w.Code != http.StatusOK || len(rows) != 1 {
					t.Fatalf("get %s returned %d with %d grants", tc.name, w.Code, len(rows))
				}
				grant := rows[0].(map[string]any)
				if grant["user_id"] != float64(u1.ID) || grant["quota_mb"] != float64(500) {
					t.Fatal("admin view shows a different grant")
				}
			})
		}
	})
	wStats1, st1 := f.do(t, http.MethodGet, "/api/v1/playground-2026/storage-stats", u1Tok, nil)
	if wStats1.Code != http.StatusOK || int64(st1["quota_bytes"].(float64)) != 500*1024*1024 {
		t.Fatalf("expected granted quota 500MB for u1, got %d %v", wStats1.Code, st1)
	}
	wDelGrant, _ := f.do(t, http.MethodDelete, "/api/v1/admin/playground-2026/space-grants/"+strconv.FormatUint(u1.ID, 10), admTok, nil)
	if wDelGrant.Code != http.StatusOK {
		t.Fatalf("delete space grant = %d", wDelGrant.Code)
	}

	// 4. Prompt optimize calls internal chat relay with managed zero-plaintext key
	_ = db.Transaction(func(tx *gorm.DB) error {
		acc, err := ledger.EnsureAccount(tx, u1Org.OrgID, ledger.AccountUserCredit)
		if err != nil {
			return err
		}
		_, _, err = ledger.Post(tx, ledger.PostInput{
			IdempotencyKey: "m2-opt-credit",
			AccountID:      acc.ID,
			Kind:           ledger.KindCredit,
			Delta:          decimal.NewFromInt(20),
			RefType:        "topup",
			RefID:          "m2-test",
			Reason:         "m2 test credit",
		})
		return err
	})
	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-opt-1","object":"chat.completion","model":"m2-chat-opt","choices":[{"index":0,"message":{"role":"assistant","content":"电影级暖光下的极简大理石香水静物摄影，8K高清"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":15,"total_tokens":35}}`))
	}))
	defer mockUp.Close()
	f.srv.upstreamHTTP = mockUp.Client()
	f.do(t, http.MethodPost, "/api/v1/channels", admTok, map[string]any{
		"name": "m2-mock-ch", "provider_type": "openai", "base_url": mockUp.URL + "/v1",
		"api_key": "sk-m2", "models": []string{"m2-chat-opt"}, "status": 1,
	})
	t.Run("do not substitute an explicitly selected unavailable model", func(t *testing.T) {
		const path = "/api/v1/playground-2026/prompt-optimize"
		payload := map[string]string{"prompt": "sample", "model_id": "m-m2-no-route"}
		w, _ := f.do(t, http.MethodPost, path, u1Tok, payload)
		if w.Code != http.StatusBadRequest {
			t.Errorf("explicit unavailable route: %d", w.Code)
		}
	})
	wOpt, optOut := f.do(t, http.MethodPost, "/api/v1/playground-2026/prompt-optimize", u1Tok, map[string]any{
		"prompt":   "桌上一瓶香水",
		"modality": "image",
	})
	if wOpt.Code != http.StatusOK {
		t.Fatalf("prompt-optimize = %d %v", wOpt.Code, optOut)
	}
	if optOut["model"] != "m2-chat-opt" || !strings.Contains(optOut["optimized_prompt"].(string), "大理石香水") {
		t.Fatalf("unexpected optimized_prompt: %v", optOut)
	}
	f.srv.relay.Rec.Close()
	var invCount int64
	db.Model(&invocation.Invocation{}).Where("model = ?", "m2-chat-opt").Count(&invCount)
	if invCount == 0 {
		t.Fatalf("expected invocation logged for prompt-optimize")
	}
}
