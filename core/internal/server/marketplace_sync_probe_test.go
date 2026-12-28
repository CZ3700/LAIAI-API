package server

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
	"github.com/shopspring/decimal"
)

func TestSyncMarketplaceExcludesArtsSyncsIconsBillingAndForwardRules(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)
	if err := RunRoutingMaintenance(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	_ = db.Exec(`
		CREATE TABLE IF NOT EXISTS model_meta (
			model TEXT PRIMARY KEY,
			vendor TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT '',
			tags TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			context_length INTEGER NOT NULL DEFAULT 0,
			icon TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL DEFAULT 0
		);
	`).Error

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "mktsync@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "mktsync@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "mktsync@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)
	if adminTok == "" {
		t.Fatal("missing admin token")
	}

	validSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M2 2h20v20H2z" fill="#006EFF"/></svg>`
	xssSVG := `<svg onload="alert(1)"><script>alert(1)</script></svg>`
	if _, ok := sanitizeSVGContent([]byte(xssSVG)); ok {
		t.Fatal("sanitizeSVGContent must reject SVG containing script or inline event handler")
	}

	mockMkt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/marketplace/public":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"enabled": true,
				"providers": [
					{"id": 1, "logo": "volcengine", "name": "火山引擎", "name_en": "Volcengine"},
					{"id": 5, "logo": "alibabacloud", "name": "阿里云", "name_en": "Aliyun"},
					{"id": 39, "logo": "tencentcloud", "name": "腾讯云", "name_en": "Qcloud"},
					{"id": 86, "logo": "kling", "name": "可灵 AI", "name_en": "King"},
					{"id": 173, "logo": "zai", "name": "GLM", "name_en": ""},
					{"id": 347, "logo": "assemblyai", "name": "自研", "name_en": ""},
					{"id": 352, "logo": "assemblyai", "name": "Artsintl", "name_en": ""},
					{"id": 348, "logo": "novita", "name": "原版", "name_en": ""},
					{"id": 354, "logo": "nextbit", "name": "特价", "name_en": "Special offer"}
				],
				"types": [
					{"id": 1, "logo": "chatgpt", "name": "聊天", "name_en": "Chat"},
					{"id": 2, "logo": "midjourney", "name": "图片", "name_en": "Image"},
					{"id": 3, "logo": "sora", "name": "视频", "name_en": "Video"},
					{"id": 8, "logo": "suno", "name": "音频", "name_en": "Audio"},
					{"id": 53, "logo": null, "name": "向量", "name_en": "Embedding"}
				],
				"icon_versions": {
					"volcengine": "2026-09-22T05:24:46.741Z",
					"kling": "2026-09-22T05:24:46.741Z",
					"zai": "2026-10-21T13:26:41.702Z"
				},
				"models": [
					{
						"id": 1, "model_id": "artsdance-2-5-flash-261101", "name": "artsdance-2-5-flash-261101",
						"provider_id": 347, "provider_name": "自研", "provider_logo": "assemblyai",
						"type_id": 3, "type_name": "视频", "logo": "assemblyai", "feature_attributes": "[\"文生视频\"]",
						"billing": {"billing_type": "tokens", "billing_rule": "seedance2.0", "extended_config": "{\"resolution_rates\":{\"720p\":{\"with_video\":18,\"without_video\":30}}}"}
					},
					{
						"id": 2, "model_id": "artsdance2-0-mini-intl-260701", "name": "artsdance2-0-mini-intl-260701",
						"provider_id": 352, "provider_name": "Artsintl", "provider_logo": "assemblyai",
						"type_id": 3, "type_name": "视频", "logo": "assemblyai", "feature_attributes": "[]",
						"billing": {"billing_type": "tokens", "billing_rule": "standard", "prompt_rate": 10}
					},
					{
						"id": 3, "model_id": "artsdance-tx-pro", "name": "artsdance-tx-pro",
						"provider_id": 39, "provider_name": "腾讯云", "provider_logo": "tencentcloud",
						"type_id": 3, "type_name": "视频", "logo": "tencentcloud", "feature_attributes": "[]",
						"billing": {"billing_type": "duration", "billing_rule": "standard", "duration_rate": 0.5}
					},
					{
						"id": 10, "model_id": "doubao-seedance-2-5-260628", "name": "doubao-seedance-2-5-260628",
						"provider_id": 1, "provider_name": "火山引擎", "provider_logo": "volcengine",
						"type_id": 3, "type_name": "视频", "logo": "doubao", "sort_order": 99,
						"feature_attributes": "[\"文生视频\",\"图生视频\"]",
						"site_discount": 0.7, "site_discount_enabled": 1,
						"global_discount": 0.8, "global_discount_enabled": 1,
						"discount_schedule": "{\"enabled\":true}",
						"billing": {"billing_type": "tokens", "billing_rule": "seedance2.0", "extended_config": "{\"resolution_rates\":{\"720p\":{\"with_video\":42,\"without_video\":70}}}"}
					},
					{
						"id": 11, "model_id": "doubao-seed-audio-1-5-261128", "name": "Doubao-音频生成-1.5",
						"provider_id": 1, "provider_name": "火山引擎", "provider_logo": "volcengine",
						"type_id": 8, "type_name": "音频", "logo": "doubao",
						"feature_attributes": "[\"音频生成\"]",
						"billing": {"billing_type": "duration", "billing_rule": "volc_audio_gen", "duration_rate": 6, "extended_config": "{\"duration_unit\":\"minute\",\"price_table\":{\"text\":1.0,\"ref_video\":6.0}}"}
					},
					{
						"id": 12, "model_id": "kling-3.0-omni", "name": "kling-3.0-omni",
						"provider_id": 354, "provider_name": "特价", "provider_logo": "nextbit",
						"type_id": 3, "type_name": "视频", "logo": "kling",
						"billing": {"billing_type": "duration", "billing_rule": "kling_video", "extended_config": "{\"price_table\":{\"std|off|no\":0.6}}"}
					},
					{
						"id": 13, "model_id": "kling-3.0-omni", "name": "kling-3.0-omni",
						"provider_id": 86, "provider_name": "可灵 AI", "provider_logo": "kling",
						"type_id": 3, "type_name": "视频", "logo": "kling",
						"billing": {"billing_type": "duration", "billing_rule": "kling_video", "extended_config": "{\"price_table\":{\"std|off|no\":0.6}}"}
					},
					{
						"id": 14, "model_id": "glm-5.3", "name": "glm-5.3",
						"provider_id": 173, "provider_name": "GLM", "provider_logo": "zai",
						"type_id": 1, "type_name": "聊天", "logo": "zai",
						"billing": {"billing_type": "tokens", "billing_rule": "glm_5_3", "prompt_rate": 2.4, "completion_rate": 9.6}
					},
					{
						"id": 15, "model_id": "hy-image-v3", "name": "hy-image-v3",
						"provider_id": 39, "provider_name": "腾讯云", "provider_logo": "tencentcloud",
						"type_id": 2, "type_name": "图片", "logo": "tencentcloud",
						"billing": {"billing_type": "requests", "billing_rule": "image_resolution", "pricing_tiers": "[{\"resolution\":\"1k\",\"rate\":0.2}]"}
					},
					{
						"id": 16, "model_id": "text-embedding-v4", "name": "text-embedding-v4",
						"provider_id": 5, "provider_name": "阿里云", "provider_logo": "alibabacloud",
						"type_id": 53, "type_name": "向量", "logo": "qwen",
						"billing": {"billing_type": "tokens", "billing_rule": "multimodal", "prompt_rate": 0.5, "extended_config": "{\"image_prompt_rate\":0.5}"}
					}
				]
			}`))
		default:
			if strings.HasPrefix(r.URL.Path, "/assets/icons/lobe/") && strings.HasSuffix(r.URL.Path, ".svg") {
				if strings.Contains(r.URL.Path, "xss") {
					w.Header().Set("Content-Type", "image/svg+xml")
					_, _ = w.Write([]byte(xssSVG))
					return
				}
				w.Header().Set("Content-Type", "image/svg+xml")
				_, _ = w.Write([]byte(validSVG))
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer mockMkt.Close()

	f.srv.upstreamHTTP = mockMkt.Client()

	wSync, syncOut := f.do(t, http.MethodPost, "/api/v1/models/sync-marketplace", adminTok, map[string]any{
		"source_url": mockMkt.URL + "/models",
	})
	if wSync.Code != http.StatusOK || syncOut["success"] != true {
		t.Fatalf("sync-marketplace = %d body=%s", wSync.Code, wSync.Body.String())
	}
	syncData := syncOut["data"].(map[string]any)
	if int(syncData["skipped_arts_models"].(float64)) != 3 {
		t.Fatalf("expected 3 skipped arts models, got %v", syncData["skipped_arts_models"])
	}
	if int(syncData["deduplicated_models"].(float64)) != 6 {
		t.Fatalf("expected 6 deduplicated models, got %v", syncData["deduplicated_models"])
	}
	if int(syncData["synced_icons"].(float64)) == 0 {
		t.Fatalf("expected SVG icons synced, got %v", syncData["synced_icons"])
	}

	// Verify dynamic SVG endpoint serves synced SVG and public icon search lists it.
	wSVG := f.doRaw(t, http.MethodGet, "/assets/icons/lobe/volcengine.svg", "")
	if wSVG.Code != http.StatusOK || !strings.Contains(wSVG.Header().Get("Content-Type"), "image/svg+xml") || !strings.Contains(wSVG.Body.String(), "<svg") {
		t.Fatalf("GET /assets/icons/lobe/volcengine.svg = %d ct=%q body=%q", wSVG.Code, wSVG.Header().Get("Content-Type"), wSVG.Body.String())
	}
	wIcons := f.doRaw(t, http.MethodGet, "/api/v1/plugins/site-icons/public?q=volcengine", "")
	if wIcons.Code != http.StatusOK || !strings.Contains(wIcons.Body.String(), `"volcengine"`) {
		t.Fatalf("GET /api/v1/plugins/site-icons/public = %d body=%s", wIcons.Code, wIcons.Body.String())
	}

	// 1. Immediately after sync (with no active channels), synced models live in Model Repository (is_listed=0)
	// and are NOT displayed on /api/v1/marketplace/public.
	wPub, pubOut := f.do(t, http.MethodGet, "/api/v1/marketplace/public", "", nil)
	if wPub.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/marketplace/public = %d", wPub.Code)
	}
	pubModels, _ := pubOut["models"].([]any)
	if len(pubModels) != 0 {
		t.Fatalf("expected 0 public marketplace models before any active channel binding, got %d", len(pubModels))
	}
	wListedAdmin, listedAdminOut := f.do(t, http.MethodGet, "/api/v1/models", adminTok, nil)
	if wListedAdmin.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/models = %d", wListedAdmin.Code)
	}
	if listedRows, _ := listedAdminOut["data"].([]any); len(listedRows) != 0 {
		t.Fatalf("expected 0 active listed models before channel binding, got %d", len(listedRows))
	}
	wLibAdmin, libAdminOut := f.do(t, http.MethodGet, "/api/v1/models?source=library", adminTok, nil)
	if wLibAdmin.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/models?source=library = %d", wLibAdmin.Code)
	}
	libRows, _ := libAdminOut["data"].([]any)
	if len(libRows) != 6 {
		t.Fatalf("expected 6 repository (unlisted) models after sync, got %d", len(libRows))
	}
	for _, item := range libRows {
		m := item.(map[string]any)
		mid := strings.ToLower(m["model_id"].(string))
		if strings.HasPrefix(mid, "arts") {
			t.Fatalf("forbidden arts entry leaked into model repository: %v", m)
		}
		if int(m["is_listed"].(float64)) != 0 || m["library_kind"] != "unlisted" {
			t.Fatalf("synced repository model %s must be unlisted repository item, got is_listed=%v library_kind=%v", mid, m["is_listed"], m["library_kind"])
		}
		if m["billing_rule"] == nil {
			t.Fatalf("expected non-nil billing_rule on synced repository model %s", mid)
		}
	}

	// Verify brand + type forward rule matching on synced bindings.
	var fwdRules []forward.ForwardRule
	_ = db.Find(&fwdRules).Error
	fwdEIDByID := make(map[uint64]string, len(fwdRules))
	for _, fr := range fwdRules {
		fwdEIDByID[fr.ID] = fr.EID
	}
	wantFwdEID := map[string]string{
		"doubao-seedance-2-5-260628":  "13712", // 火山方舟 视频生成
		"doubao-seed-audio-1-5-261128": "15885", // 火山方舟 音频生成 1.5
		"kling-3.0-omni":              "19306", // 可灵 Omni 视频 3.0（推荐）
		"hy-image-v3":                 "11857", // 腾讯云 TokenHub 混元生图 3.0
		"text-embedding-v4":           "12407", // 阿里百炼 DashScope 文本向量
	}
	for modelID, wantEID := range wantFwdEID {
		var b pricing.ModelRuleBinding
		if err := db.Where("model = ?", modelID).First(&b).Error; err != nil {
			t.Fatalf("query binding %s: %v", modelID, err)
		}
		ids := v1compat.ParseRuleIDList(b.ForwardRuleIDs)
		if len(ids) == 0 || fwdEIDByID[ids[0]] != wantEID {
			t.Fatalf("model %s bound to forward rule IDs=%v (eid=%q), want eid=%q", modelID, ids, func() string {
				if len(ids) > 0 {
					return fwdEIDByID[ids[0]]
				}
				return ""
			}(), wantEID)
		}
		if modelID == "doubao-seedance-2-5-260628" {
			one := decimal.NewFromInt(1)
			if !b.SiteDiscount.Equal(one) || b.SiteDiscountEnabled != 0 || !b.GlobalDiscount.Equal(one) || b.GlobalDiscountEnabled != 0 || b.DiscountSchedule != "" {
				t.Fatalf("expected marketplace sync to skip upstream discounts for %s, got site=%s(%d) global=%s(%d) schedule=%q",
					modelID, b.SiteDiscount, b.SiteDiscountEnabled, b.GlobalDiscount, b.GlobalDiscountEnabled, b.DiscountSchedule)
			}
		}
		if modelID == "kling-3.0-omni" {
			// Must resolve to 可灵 provider (not 特价).
			if b.ProviderID != 7 {
				t.Fatalf("kling-3.0-omni provider_id = %d, want 7 (快手可灵)", b.ProviderID)
			}
		}
	}

	// 2. Binding models to a disabled public channel must NOT expose them on /api/v1/marketplace/public.
	disabledStatus := 0
	wDisCh, disChOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "disabled-embed-ch",
		"provider_type": "openai",
		"base_url":      "https://dashscope.aliyuncs.com/compatible-mode/v1",
		"api_key":       "sk-dis-1",
		"models":        []string{"text-embedding-v4"},
		"status":        disabledStatus,
	})
	if wDisCh.Code != http.StatusCreated {
		t.Fatalf("create disabled channel = %d body=%v", wDisCh.Code, disChOut)
	}
	disChID := uint64(disChOut["data"].(map[string]any)["id"].(float64))

	wPubDis, pubDisOut := f.do(t, http.MethodGet, "/api/v1/marketplace/public", "", nil)
	if wPubDis.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/marketplace/public = %d", wPubDis.Code)
	}
	if pm, _ := pubDisOut["models"].([]any); len(pm) != 0 {
		t.Fatalf("expected 0 public marketplace models after disabled channel, got %d", len(pm))
	}

	// 3. Binding models to an active public channel promotes only those bound models into active usage & marketplace.
	activeStatus := 1
	wActCh, actChOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "active-video-ch",
		"provider_type": "openai",
		"base_url":      "https://ark.cn-beijing.volces.com/api/v3",
		"api_key":       "sk-act-1",
		"models":        []string{"doubao-seedance-2-5-260628", "kling-3.0-omni"},
		"status":        activeStatus,
	})
	if wActCh.Code != http.StatusCreated {
		t.Fatalf("create active channel = %d body=%v", wActCh.Code, actChOut)
	}

	wPubAct, pubActOut := f.do(t, http.MethodGet, "/api/v1/marketplace/public", "", nil)
	if wPubAct.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/marketplace/public = %d", wPubAct.Code)
	}
	pubActModels, _ := pubActOut["models"].([]any)
	if len(pubActModels) != 2 {
		t.Fatalf("expected 2 public marketplace models after active channel, got %d", len(pubActModels))
	}
	for _, item := range pubActModels {
		m := item.(map[string]any)
		mid := m["model_id"].(string)
		pName := m["provider_name"].(string)
		if mid != "doubao-seedance-2-5-260628" && mid != "kling-3.0-omni" {
			t.Fatalf("unexpected model %s promoted into public marketplace", mid)
		}
		if strings.HasPrefix(strings.ToLower(mid), "arts") || pName == "自研" || pName == "Artsintl" || pName == "特价" || pName == "原版" {
			t.Fatalf("forbidden arts or promo entry leaked into public marketplace: %v", m)
		}
		if m["billing"] == nil {
			t.Fatalf("expected non-nil billing on promoted model %s", mid)
		}
	}
	_, listedAfterAct := f.do(t, http.MethodGet, "/api/v1/models", adminTok, nil)
	if rows, _ := listedAfterAct["data"].([]any); len(rows) != 2 {
		t.Fatalf("expected 2 active listed models after active channel, got %d", len(rows))
	}
	_, libAfterAct := f.do(t, http.MethodGet, "/api/v1/models?source=library", adminTok, nil)
	if rows, _ := libAfterAct["data"].([]any); len(rows) != 4 {
		t.Fatalf("expected 4 remaining unlisted repository models, got %d", len(rows))
	}

	// 4. Enabling the previously disabled channel promotes its bound model into active usage & marketplace.
	wEnCh, enChOut := f.do(t, http.MethodPut, "/api/v1/channels/"+strconv.FormatUint(disChID, 10), adminTok, map[string]any{
		"status": 1,
	})
	if wEnCh.Code != http.StatusOK {
		t.Fatalf("enable disabled channel = %d body=%v", wEnCh.Code, enChOut)
	}
	wPubEn, pubEnOut := f.do(t, http.MethodGet, "/api/v1/marketplace/public", "", nil)
	if wPubEn.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/marketplace/public = %d", wPubEn.Code)
	}
	if pm, _ := pubEnOut["models"].([]any); len(pm) != 3 {
		t.Fatalf("expected 3 public marketplace models after enabling second channel, got %d", len(pm))
	}
	// Re-syncing marketplace must preserve active promotion for bound models, keep unbound models unlisted,
	// and preserve locally configured model discounts even when overwrite_existing is true.
	const localSchedule = `{"enabled":true,"slots":[]}`
	if err := db.Model(&pricing.ModelRuleBinding{}).Where("model = ?", "doubao-seedance-2-5-260628").Updates(map[string]any{
		"site_discount":           decimal.RequireFromString("0.65"),
		"site_discount_enabled":   1,
		"global_discount":         decimal.RequireFromString("0.75"),
		"global_discount_enabled": 1,
		"discount_schedule":       localSchedule,
	}).Error; err != nil {
		t.Fatalf("set local custom discounts: %v", err)
	}
	wReSync, _ := f.do(t, http.MethodPost, "/api/v1/models/sync-marketplace", adminTok, map[string]any{
		"source_url":         mockMkt.URL + "/models",
		"overwrite_existing": true,
	})
	if wReSync.Code != http.StatusOK {
		t.Fatalf("re-sync marketplace = %d", wReSync.Code)
	}
	_, pubReSync := f.do(t, http.MethodGet, "/api/v1/marketplace/public", "", nil)
	if pm, _ := pubReSync["models"].([]any); len(pm) != 3 {
		t.Fatalf("expected 3 public marketplace models after re-sync, got %d", len(pm))
	}
	var reSyncedB pricing.ModelRuleBinding
	if err := db.Where("model = ?", "doubao-seedance-2-5-260628").First(&reSyncedB).Error; err != nil {
		t.Fatalf("reload doubao-seedance-2-5-260628 after re-sync: %v", err)
	}
	if !reSyncedB.SiteDiscount.Equal(decimal.RequireFromString("0.65")) ||
		reSyncedB.SiteDiscountEnabled != 1 ||
		!reSyncedB.GlobalDiscount.Equal(decimal.RequireFromString("0.75")) ||
		reSyncedB.GlobalDiscountEnabled != 1 ||
		reSyncedB.DiscountSchedule != localSchedule {
		t.Fatalf("expected local discounts preserved on overwrite re-sync, got site=%s(%d) global=%s(%d) schedule=%q",
			reSyncedB.SiteDiscount, reSyncedB.SiteDiscountEnabled, reSyncedB.GlobalDiscount, reSyncedB.GlobalDiscountEnabled, reSyncedB.DiscountSchedule)
	}

	// Opt-in reset_existing_discounts clears previously synced upstream discounts back to 1.0 / disabled.
	wResetSync, _ := f.do(t, http.MethodPost, "/api/v1/models/sync-marketplace", adminTok, map[string]any{
		"source_url":               mockMkt.URL + "/models",
		"overwrite_existing":       true,
		"reset_existing_discounts": true,
	})
	if wResetSync.Code != http.StatusOK {
		t.Fatalf("reset-discount re-sync marketplace = %d", wResetSync.Code)
	}
	if err := db.Where("model = ?", "doubao-seedance-2-5-260628").First(&reSyncedB).Error; err != nil {
		t.Fatalf("reload doubao-seedance-2-5-260628 after reset re-sync: %v", err)
	}
	one := decimal.NewFromInt(1)
	if !reSyncedB.SiteDiscount.Equal(one) ||
		reSyncedB.SiteDiscountEnabled != 0 ||
		!reSyncedB.GlobalDiscount.Equal(one) ||
		reSyncedB.GlobalDiscountEnabled != 0 ||
		reSyncedB.DiscountSchedule != "" {
		t.Fatalf("expected discounts reset to 1.0/disabled with reset_existing_discounts=true, got site=%s(%d) global=%s(%d) schedule=%q",
			reSyncedB.SiteDiscount, reSyncedB.SiteDiscountEnabled, reSyncedB.GlobalDiscount, reSyncedB.GlobalDiscountEnabled, reSyncedB.DiscountSchedule)
	}
}

func TestProbeModelsAutoMatchesBrandAndTypeForwardProtocol(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)
	if err := RunRoutingMaintenance(t.Context(), db); err != nil {
		t.Fatal(err)
	}

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "probeproto@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "probeproto@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "probeproto@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"object": "list",
			"data": [
				{"id": "doubao-seedance-2-5-260628", "owned_by": "volcengine"},
				{"id": "kling-3.0-omni", "owned_by": "kling"},
				{"id": "viduq3-pro", "owned_by": "vidu"},
				{"id": "qwen-max", "owned_by": "aliyun"},
				{"id": "claude-sonnet-4-5", "owned_by": "anthropic"},
				{"id": "gemini-2.5-pro", "owned_by": "google"},
				{"id": "doubao-seedream-5-5", "owned_by": "volcengine"},
				{"id": "doubao-seed-audio-1-5-261128", "owned_by": "volcengine"},
				{"id": "text-embedding-v4", "owned_by": "aliyun"},
				{"id": "qwen3-vl-rerank", "owned_by": "aliyun"}
			]
		}`))
	}))
	defer mockUp.Close()
	f.srv.upstreamHTTP = mockUp.Client()

	wProbe := adminDo(t, f, http.MethodPost, "/api/v1/channels/probe-models", map[string]any{
		"base_url": mockUp.URL,
		"api_key":  "sk-proto-probe",
	}, true)
	if wProbe.Code != http.StatusOK {
		t.Fatalf("probe-models = %d body=%s", wProbe.Code, wProbe.Body.String())
	}
	var resp struct {
		Success bool `json:"success"`
		Data    []struct {
			ModelID                string `json:"model_id"`
			ProviderName           string `json:"provider_name"`
			TypeName               string `json:"type_name"`
			SuggestedForwardRuleID uint64 `json:"suggested_forward_rule_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wProbe.Body.Bytes(), &resp); err != nil || !resp.Success {
		t.Fatalf("unexpected probe response: err=%v body=%s", err, wProbe.Body.String())
	}

	var fwdRules []forward.ForwardRule
	_ = db.Find(&fwdRules).Error
	fwdEIDByID := make(map[uint64]string, len(fwdRules))
	for _, fr := range fwdRules {
		fwdEIDByID[fr.ID] = fr.EID
	}

	wantEID := map[string]string{
		"doubao-seedance-2-5-260628":  "13712",
		"kling-3.0-omni":              "19306",
		"viduq3-pro":                  "17133",
		"qwen-max":                    "18992", // generic /v1 aggregator preserves OpenAI compat chat
		"claude-sonnet-4-5":           "14132",
		"gemini-2.5-pro":              "11574",
		"doubao-seedream-5-5":         "17682",
		"doubao-seed-audio-1-5-261128": "15885",
		"text-embedding-v4":           "12407",
		"qwen3-vl-rerank":             "19582",
	}
	gotCount := 0
	for _, item := range resp.Data {
		if want, ok := wantEID[item.ModelID]; ok {
			gotCount++
			got := fwdEIDByID[item.SuggestedForwardRuleID]
			if got != want {
				t.Errorf("model %s (%s/%s): suggested forward EID = %q (id=%d), want %q",
					item.ModelID, item.ProviderName, item.TypeName, got, item.SuggestedForwardRuleID, want)
			}
		}
	}
	if gotCount != len(wantEID) {
		t.Fatalf("expected %d probed models verified, checked %d (adminTok len=%d)", len(wantEID), gotCount, len(adminTok))
	}

	// Direct / empty-URL (marketplace sync) & official vendor URLs select vendor-native chat rules.
	_, dashDirect := f.srv.matchRulesForProviderAndType("阿里百炼", "聊天", "qwen-max", "", "", nil, fwdRules)
	_, dashURL := f.srv.matchRulesForProviderAndType("阿里百炼", "聊天", "qwen-max", "https://dashscope.aliyuncs.com", "", nil, fwdRules)
	_, arkURL := f.srv.matchRulesForProviderAndType("字节火山", "聊天", "doubao-seed-2-0", "https://ark.cn-beijing.volces.com/api/v3", "", nil, fwdRules)
	_, arkThirdParty := f.srv.matchRulesForProviderAndType("智谱 GLM", "聊天", "glm-5-4-261123", "https://ark.cn-beijing.volces.com", "", nil, fwdRules)
	if fwdEIDByID[dashDirect] != "11659" || fwdEIDByID[dashURL] != "11659" {
		t.Fatalf("expected Aliyun DashScope chat EID 11659, got direct=%q url=%q", fwdEIDByID[dashDirect], fwdEIDByID[dashURL])
	}
	if fwdEIDByID[arkURL] != "16252" || fwdEIDByID[arkThirdParty] != "16252" {
		t.Fatalf("expected Volcengine Ark chat EID 16252, got ark=%q thirdParty=%q", fwdEIDByID[arkURL], fwdEIDByID[arkThirdParty])
	}
	_, audio10Fwd := f.srv.matchRulesForProviderAndType("字节火山", "音频", "seed-audio-1.0", "https://openspeech.bytedance.com", "volc_audio_gen", nil, fwdRules)
	_, audio15Fwd := f.srv.matchRulesForProviderAndType("字节火山", "音频", "doubao-seed-audio-1-5-261128", "https://ark.cn-beijing.volces.com/api/v3", "volc_audio_gen", nil, fwdRules)
	if fwdEIDByID[audio10Fwd] != "15884" {
		t.Fatalf("expected seed-audio-1.0 forward EID 15884, got %q", fwdEIDByID[audio10Fwd])
	}
	if fwdEIDByID[audio15Fwd] != "15885" {
		t.Fatalf("expected doubao-seed-audio-1-5-261128 forward EID 15885, got %q", fwdEIDByID[audio15Fwd])
	}
}

func TestParseTieredBillingExpr(t *testing.T) {
	cases := []struct {
		name      string
		expr      string
		wantOK    bool
		wantCount int
		wantCap0  string
	}{
		{
			name:      "single tier linear claude",
			expr:      `tier("standard", p * 3 + cr * 0.3 + cc * 3.75 + cc1h * 6 + c * 15)`,
			wantOK:    true,
			wantCount: 1,
			wantCap0:  "0",
		},
		{
			name:      "two tiers <= 272k",
			expr:      `len <= 272000 ? tier("standard", p * 0.2 + c * 1.2 + cr * 0.02 + cc * 0.25) : tier("long_context", p * 0.4 + c * 1.8 + cr * 0.04 + cc * 0.5)`,
			wantOK:    true,
			wantCount: 2,
			wantCap0:  "272",
		},
		{
			name:      "flipped > threshold with leading dot and reversed product",
			expr:      `len > 100000 ? tier("100k_plus", .8 * p + 4 * c) : tier("0_100k", 0.4 * p + 2 * c + cc1h * 0.5)`,
			wantOK:    true,
			wantCount: 2,
			wantCap0:  "100",
		},
		{
			name:      "three nested tiers",
			expr:      `(len <= 100000 ? tier("t1", p * 1 + c * 2) : (len <= 200000 ? tier("t2", p * 2 + c * 4) : tier("t3", p * 3 + c * 6)))`,
			wantOK:    true,
			wantCount: 3,
			wantCap0:  "100",
		},
		{
			name:      "multimodal image and video variables",
			expr:      `tier("standard", img * 5 + img_cr * 1.25 + img_o * 40 + ai * 2 + ao * 8 + vo * 17.5 + cc12h * 9)`,
			wantOK:    true,
			wantCount: 1,
			wantCap0:  "0",
		},
		{
			name:   "invalid expression rejected cleanly",
			expr:   `unsupported_fn(x) - 5`,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tiers, ok := parseTieredBillingExpr(tc.expr)
			if ok != tc.wantOK {
				t.Fatalf("parseTieredBillingExpr ok = %v, want %v (tiers=%+v)", ok, tc.wantOK, tiers)
			}
			if !tc.wantOK {
				return
			}
			if len(tiers) != tc.wantCount {
				t.Fatalf("len(tiers) = %d, want %d", len(tiers), tc.wantCount)
			}
			if !tiers[0].MaxPromptTokens.Equal(decimal.RequireFromString(tc.wantCap0)) {
				t.Fatalf("tiers[0].MaxPromptTokens = %s, want %s", tiers[0].MaxPromptTokens, tc.wantCap0)
			}
			if len(tiers) > 1 && !tiers[len(tiers)-1].MaxPromptTokens.IsZero() {
				t.Fatalf("last tier should be unlimited (0), got %s", tiers[len(tiers)-1].MaxPromptTokens)
			}
		})
	}
}

func TestSyncMarketplaceNewAPIMuxPricingIgnoresGroupPricing(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)
	_ = db.Exec(`
		CREATE TABLE IF NOT EXISTS model_meta (
			model TEXT PRIMARY KEY,
			vendor TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT '',
			tags TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			context_length INTEGER NOT NULL DEFAULT 0,
			icon TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL DEFAULT 0
		);
	`).Error

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "muxsync@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "muxsync@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "muxsync@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)
	if adminTok == "" {
		t.Fatal("missing admin token")
	}

	mockMux := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"quota_per_unit":500000,"usd_exchange_rate":7.3}`))
		case "/api/pricing":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"success": true,
				"vendors": [
					{"id": 1, "name": "Anthropic", "icon": "Claude.Color"},
					{"id": 6, "name": "OpenAI", "icon": "OpenAI"},
					{"id": 7, "name": "讯飞", "icon": "Spark.Color"},
					{"id": 8, "name": "Google", "icon": "Gemini.Color"},
					{"id": 99, "name": "UnusedVendor", "icon": "DeepSeek.Color"}
				],
				"group_ratio": {"default": 2, "VIP": 5, "Claude-Mix": 3.5},
				"usable_group": {"default": "默认高倍", "VIP": "高倍VIP", "Claude-Mix": "分组定价"},
				"auto_groups": ["VIP", "default"],
				"data": [
					{
						"model_name": "gpt-5-pro",
						"quota_type": 0,
						"model_ratio": 7.5,
						"model_price": 0,
						"completion_ratio": 8,
						"enable_groups": ["VIP"],
						"supported_endpoint_types": ["openai"],
						"vendor_id": 6
					},
					{
						"model_name": "o4-mini",
						"quota_type": 0,
						"model_ratio": 0.55,
						"model_price": 0,
						"completion_ratio": 4,
						"cache_ratio": 0.25,
						"enable_groups": ["VIP"],
						"supported_endpoint_types": ["openai"]
					},
					{
						"model_name": "gpt-image-1",
						"quota_type": 0,
						"model_ratio": 2.5,
						"model_price": 0,
						"completion_ratio": 8,
						"cache_ratio": 0.25,
						"image_ratio": 2,
						"enable_groups": ["VIP"],
						"supported_endpoint_types": ["image-generation", "openai"],
						"vendor_id": 6
					},
					{
						"model_name": "claude-sonnet-4-5-20250929",
						"quota_type": 0,
						"model_ratio": 37.5,
						"model_price": 0,
						"completion_ratio": 5,
						"billing_mode": "tiered_expr",
						"billing_expr": "tier(\"standard\", p * 3 + cr * 0.3 + cc * 3.75 + cc1h * 6 + c * 15)",
						"enable_groups": ["Claude-Mix", "default"],
						"supported_endpoint_types": ["anthropic", "openai"],
						"vendor_id": 1
					},
					{
						"model_name": "gpt-5.6-luna",
						"quota_type": 0,
						"model_ratio": 37.5,
						"model_price": 0,
						"completion_ratio": 6,
						"cache_ratio": 0.1,
						"create_cache_ratio": 1.25,
						"billing_mode": "tiered_expr",
						"billing_expr": "len <= 272000 ? tier(\"standard\", p * 0.2 + c * 1.2 + cr * 0.02 + cc * 0.25) : tier(\"long_context\", p * 0.4 + c * 1.8 + cr * 0.04 + cc * 0.5)",
						"enable_groups": ["VIP"],
						"supported_endpoint_types": ["openai"],
						"vendor_id": 6
					},
					{
						"model_name": "claude-haiku-5-5",
						"quota_type": 0,
						"model_ratio": 37.5,
						"billing_mode": "tiered_expr",
						"billing_expr": "len <= 100000 ? tier(\"0_100k\", p * 0.1 + c * 0.5 + cr * 0.01 + cc * 0.125 + cc1h * 0.2) : tier(\"100k_plus\", p * 0.2 + c * 1 + cr * 0.02 + cc * 0.25 + cc1h * 0.4)",
						"enable_groups": ["Claude-Mix"],
						"supported_endpoint_types": ["anthropic"],
						"vendor_id": 1
					},
					{
						"model_name": "gpt-image-1.5",
						"quota_type": 0,
						"model_ratio": 37.5,
						"billing_mode": "tiered_expr",
						"billing_expr": "tier(\"standard\", p * 5 + cr * 1.25 + img * 8 + img_cr * 2 + img_o * 32)",
						"enable_groups": ["VIP"],
						"supported_endpoint_types": ["image-generation"],
						"vendor_id": 6
					},
					{
						"model_name": "gemini-omni-flash-preview",
						"quota_type": 1,
						"model_ratio": 0,
						"model_price": 0.1,
						"billing_mode": "tiered_expr",
						"billing_expr": "tier(\"standard\", p * 1.5 + c * 9 + vo * 17.5)",
						"billing_plugin_variants": [{"plugin_key": "vertex-ai", "billing_expr": ""}],
						"enable_groups": ["VIP"],
						"supported_endpoint_types": ["gemini", "openai"],
						"vendor_id": 8
					},
					{
						"model_name": "fixed-request-image",
						"quota_type": 1,
						"model_ratio": 0,
						"model_price": 0.05,
						"enable_groups": ["VIP"],
						"supported_endpoint_types": ["image-generation"],
						"vendor_id": 7
					}
				]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMux.Close()

	f.srv.upstreamHTTP = mockMux.Client()

	wSync, syncOut := f.do(t, http.MethodPost, "/api/v1/models/sync-marketplace", adminTok, map[string]any{
		"source_url": mockMux.URL + "/pricing",
	})
	if wSync.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/models/sync-marketplace = %d body=%s", wSync.Code, wSync.Body.String())
	}
	dataMap, _ := syncOut["data"].(map[string]any)
	if gotFmt, _ := dataMap["detected_format"].(string); gotFmt != "newapi" {
		t.Fatalf("detected_format = %q, want newapi", gotFmt)
	}
	if created, _ := dataMap["created_models"].(float64); int(created) != 9 {
		t.Fatalf("created_models = %v, want 9 (body=%s)", created, wSync.Body.String())
	}
	if tieredCnt, _ := dataMap["tiered_models"].(float64); int(tieredCnt) != 2 {
		t.Fatalf("tiered_models = %v, want 2", tieredCnt)
	}

	// Group pricing must NOT be synced at all.
	var grCount int64
	if err := db.Model(&GroupRatio{}).Where("name IN ?", []string{"VIP", "Claude-Mix"}).Count(&grCount).Error; err != nil {
		t.Fatalf("count group_ratios: %v", err)
	}
	if grCount != 0 {
		t.Fatalf("expected 0 upstream groups in group_ratios, got %d", grCount)
	}

	var bindings []pricing.ModelRuleBinding
	if err := db.Find(&bindings).Error; err != nil {
		t.Fatalf("find bindings: %v", err)
	}
	bindingMap := make(map[string]pricing.ModelRuleBinding, len(bindings))
	for _, b := range bindings {
		bindingMap[b.Model] = b
		if b.GroupRatiosJSON != "{}" {
			t.Fatalf("model %s unexpectedly got group_ratios_json=%q", b.Model, b.GroupRatiosJSON)
		}
		if b.IsListed != 0 {
			t.Fatalf("model %s must land unlisted in library (is_listed=0), got %d", b.Model, b.IsListed)
		}
	}

	ruleByID := make(map[uint64]pricing.BillingRule)
	var allRules []pricing.BillingRule
	if err := db.Find(&allRules).Error; err != nil {
		t.Fatalf("find billing rules: %v", err)
	}
	for _, r := range allRules {
		ruleByID[r.ID] = r
	}

	// Verify exact base & tiered rates in fetched upstream USD (NOT multiplied by 5x VIP or 7.3x CNY).
	checkDec := func(label string, got, want string) {
		t.Helper()
		if !decimal.RequireFromString(got).Equal(decimal.RequireFromString(want)) {
			t.Fatalf("%s: got %s, want %s", label, got, want)
		}
	}

	gpt5Rule := ruleByID[bindingMap["gpt-5-pro"].BillingRuleID]
	if gpt5Rule.BillingRule != "standard" {
		t.Fatalf("gpt-5-pro billing_rule = %q, want standard", gpt5Rule.BillingRule)
	}
	checkDec("gpt-5-pro prompt", gpt5Rule.PromptRate.String(), "15")
	checkDec("gpt-5-pro completion", gpt5Rule.CompletionRate.String(), "120")

	o4Rule := ruleByID[bindingMap["o4-mini"].BillingRuleID]
	checkDec("o4-mini prompt", o4Rule.PromptRate.String(), "1.1")
	checkDec("o4-mini completion", o4Rule.CompletionRate.String(), "4.4")
	checkDec("o4-mini cached", o4Rule.CachedRate.String(), "0.275")

	gptImg1Rule := ruleByID[bindingMap["gpt-image-1"].BillingRuleID]
	if gptImg1Rule.BillingRule != "gpt_billing" || !strings.Contains(gptImg1Rule.ExtendedConfig, `"input_image"`) {
		t.Fatalf("gpt-image-1 unexpected rule=%q ext=%s", gptImg1Rule.BillingRule, gptImg1Rule.ExtendedConfig)
	}

	claude45Rule := ruleByID[bindingMap["claude-sonnet-4-5-20250929"].BillingRuleID]
	if claude45Rule.BillingRule != "claude" {
		t.Fatalf("claude-sonnet-4-5-20250929 billing_rule = %q, want claude", claude45Rule.BillingRule)
	}
	checkDec("claude-sonnet-4-5 prompt (not placeholder 37.5)", claude45Rule.PromptRate.String(), "3")
	checkDec("claude-sonnet-4-5 completion", claude45Rule.CompletionRate.String(), "15")
	checkDec("claude-sonnet-4-5 cache creation 5m", claude45Rule.ClaudeCacheCreationRate.String(), "3.75")
	checkDec("claude-sonnet-4-5 cache read", claude45Rule.ClaudeCacheReadRate.String(), "0.3")
	if !strings.Contains(claude45Rule.ExtendedConfig, `"claude_cache_creation_1h_rate":"6"`) {
		t.Fatalf("claude-sonnet-4-5 missing 1h cache write rate in ext=%s", claude45Rule.ExtendedConfig)
	}

	lunaRule := ruleByID[bindingMap["gpt-5.6-luna"].BillingRuleID]
	if lunaRule.BillingRule != "tiered" {
		t.Fatalf("gpt-5.6-luna billing_rule = %q, want tiered", lunaRule.BillingRule)
	}
	var lunaTiers []pricing.PricingTier
	if err := json.Unmarshal([]byte(lunaRule.PricingTiers), &lunaTiers); err != nil || len(lunaTiers) != 2 {
		t.Fatalf("gpt-5.6-luna tiers decode err=%v tiers=%s", err, lunaRule.PricingTiers)
	}
	checkDec("luna tier1 cap", lunaTiers[0].MaxPromptTokens.String(), "272")
	checkDec("luna tier1 prompt", lunaTiers[0].PromptRate.String(), "0.2")
	checkDec("luna tier1 cache write", lunaTiers[0].CacheWriteRate.String(), "0.25")
	checkDec("luna tier2 cap (unlimited=0)", lunaTiers[1].MaxPromptTokens.String(), "0")
	checkDec("luna tier2 prompt", lunaTiers[1].PromptRate.String(), "0.4")
	checkDec("luna tier2 completion", lunaTiers[1].CompletionRate.String(), "1.8")

	omniRule := ruleByID[bindingMap["gemini-omni-flash-preview"].BillingRuleID]
	if omniRule.BillingRule != "standard" || !strings.Contains(omniRule.ExtendedConfig, `"video_output_rate":"17.5"`) {
		t.Fatalf("gemini-omni-flash-preview unexpected rule=%q ext=%s", omniRule.BillingRule, omniRule.ExtendedConfig)
	}
	checkDec("omni prompt", omniRule.PromptRate.String(), "1.5")
	checkDec("omni completion", omniRule.CompletionRate.String(), "9")

	fixedRule := ruleByID[bindingMap["fixed-request-image"].BillingRuleID]
	if fixedRule.BillingType != pricing.BillingTypeRequests || fixedRule.BillingRule != "per_image" {
		t.Fatalf("fixed-request-image unexpected type=%q rule=%q", fixedRule.BillingType, fixedRule.BillingRule)
	}
	checkDec("fixed-request-image rate", fixedRule.FixedRate.String(), "0.05")
}

func TestLiveMuxLaPricingSync(t *testing.T) {
	if os.Getenv("LAIAI_LIVE_MUX_TEST") != "1" {
		t.Skip("set LAIAI_LIVE_MUX_TEST=1 to run live mux.la sync verification")
	}

	f, db, _, _, _ := setupStage2Server(t)
	_ = db.Exec(`
		CREATE TABLE IF NOT EXISTS model_meta (
			model TEXT PRIMARY KEY,
			vendor TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT '',
			tags TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			context_length INTEGER NOT NULL DEFAULT 0,
			icon TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL DEFAULT 0
		);
	`).Error

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "livemux@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "livemux@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "livemux@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)
	if adminTok == "" {
		t.Fatal("missing admin token")
	}

	var beforeGRCount int64
	_ = db.Model(&GroupRatio{}).Count(&beforeGRCount).Error

	// Use real outbound HTTP client (including validateUpstreamTargetURL).
	f.srv.upstreamHTTP = nil

	wSync, syncOut := f.do(t, http.MethodPost, "/api/v1/models/sync-marketplace", adminTok, map[string]any{
		"source_url": "https://mux.la/pricing",
	})
	if wSync.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/models/sync-marketplace = %d body=%s", wSync.Code, wSync.Body.String())
	}
	t.Logf("API message: %v", syncOut["message"])
	t.Logf("API data: %+v", syncOut["data"])

	dataMap, _ := syncOut["data"].(map[string]any)
	if gotFmt, _ := dataMap["detected_format"].(string); gotFmt != "newapi" {
		t.Fatalf("detected_format = %q, want newapi", gotFmt)
	}
	if created, _ := dataMap["created_models"].(float64); int(created) < 50 {
		t.Fatalf("unexpectedly low created_models=%v", created)
	}
	if fallbackLegacy, _ := dataMap["fallback_legacy"].(float64); int(fallbackLegacy) > 0 {
		t.Errorf("fallback_legacy = %v (some tiered_expr failed to parse!)", fallbackLegacy)
	}

	var afterGRCount int64
	_ = db.Model(&GroupRatio{}).Count(&afterGRCount).Error
	if afterGRCount != beforeGRCount {
		t.Fatalf("group_ratios count changed (%d -> %d); must ignore upstream group pricing", beforeGRCount, afterGRCount)
	}

	var bindings []pricing.ModelRuleBinding
	if err := db.Find(&bindings).Error; err != nil {
		t.Fatalf("find bindings: %v", err)
	}
	var allRules []pricing.BillingRule
	if err := db.Find(&allRules).Error; err != nil {
		t.Fatalf("find rules: %v", err)
	}
	ruleByID := make(map[uint64]pricing.BillingRule, len(allRules))
	for _, r := range allRules {
		ruleByID[r.ID] = r
	}

	byRuleKind := map[string]int{}
	bindingMap := make(map[string]pricing.ModelRuleBinding, len(bindings))
	zeroRateModels := []string{}
	for _, b := range bindings {
		bindingMap[b.Model] = b
		if b.GroupRatiosJSON != "{}" {
			t.Fatalf("model %s unexpectedly got group_ratios_json=%q", b.Model, b.GroupRatiosJSON)
		}
		if b.IsListed != 0 {
			t.Fatalf("model %s must land unlisted in library, got is_listed=%d", b.Model, b.IsListed)
		}
		r, ok := ruleByID[b.BillingRuleID]
		if !ok {
			t.Fatalf("model %s has missing billing_rule_id=%d", b.Model, b.BillingRuleID)
		}
		key := r.BillingType + "/" + r.BillingRule
		byRuleKind[key]++
		if r.BillingType == pricing.BillingTypeTokens &&
			r.BillingRule != "gpt_billing" &&
			r.BillingRule != "tiered" &&
			!r.PromptRate.IsPositive() &&
			!r.CompletionRate.IsPositive() {
			zeroRateModels = append(zeroRateModels, b.Model)
		}
		// Spot-check placeholder 37.5*2=75 leak on Claude models.
		if strings.Contains(strings.ToLower(b.Model), "claude") && r.PromptRate.Equal(decimal.RequireFromString("75")) {
			t.Errorf("model %s leaked placeholder ratio 75! rule=%+v", b.Model, r)
		}
	}
	t.Logf("Synced %d models, %d billing_rules. Breakdown by rule: %+v", len(bindings), len(allRules), byRuleKind)
	if len(zeroRateModels) > 0 {
		t.Logf("Models with 0 prompt & completion rate: %v", zeroRateModels)
	}

	// Print sample models' exact synced rules
	typesMap := map[uint64]string{}
	for _, tp := range f.srv.listModelTypesData() {
		typesMap[tp.ID] = tp.Name
	}
	byType := map[string]int{}
	for _, b := range bindings {
		byType[cmp.Or(typesMap[b.TypeID], strconv.FormatUint(b.TypeID, 10))]++
	}
	t.Logf("Breakdown by model type: %+v", byType)

	samples := []string{
		"gpt-5-pro",
		"o4-mini",
		"gpt-image-1",
		"gpt-image-1.5",
		"claude-sonnet-4-5-20250929",
		"claude-haiku-5-5",
		"gpt-5.6-luna",
		"gpt-6.3-astra",
		"gemini-omni-flash-preview",
		"gemini-2.5-flash-preview-tts",
		"text-embedding-3-small",
	}
	for _, name := range samples {
		b, ok := bindingMap[name]
		if !ok {
			t.Logf("SAMPLE %-28s NOT FOUND", name)
			continue
		}
		r := ruleByID[b.BillingRuleID]
		t.Logf("SAMPLE %-28s type=%s rule=%s/%s prompt=%s comp=%s cached=%s claude_cc=%s claude_cr=%s fixed=%s tiers=%s ext=%s",
			name, typesMap[b.TypeID], r.BillingType, r.BillingRule, r.PromptRate, r.CompletionRate, r.CachedRate,
			r.ClaudeCacheCreationRate, r.ClaudeCacheReadRate, r.FixedRate, r.PricingTiers, r.ExtendedConfig)
	}

	// Log synced providers
	providers := f.srv.listModelProvidersData()
	provNames := make([]string, 0, len(providers))
	for _, p := range providers {
		provNames = append(provNames, p.Name+"("+p.Logo+")")
	}
	t.Logf("Providers (%d): %s", len(provNames), strings.Join(provNames, ", "))
}

func TestWarehouseModelBindByMIDPromotesToListed(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "whbind@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "whbind@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "whbind@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	const (
		modelID = "deepseek-v4-flash-ga-260731"
		mid     = "m-118"
		uid     = uint64(118)
	)
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:       modelID,
		DisplayName: modelID,
		Mid:         mid,
		UID:         uid,
		OriginalID:  "deepseek-v4-flash",
		IsListed:    0,
		IsActive:    1,
	}).Error; err != nil {
		t.Fatalf("seed warehouse model: %v", err)
	}

	wCh, _ := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "ark-warehouse-bind",
		"provider_type": "volcengine",
		"base_url":      "https://ark.cn-beijing.volces.com/api/v3",
		"api_key":       "sk-test-warehouse",
		"status":        1,
		"models":        []string{mid},
	})
	if wCh.Code != http.StatusOK && wCh.Code != http.StatusCreated {
		t.Fatalf("create channel failed: %d %s", wCh.Code, wCh.Body.String())
	}

	var ch relay.Channel
	if err := db.Where("name = ?", "ark-warehouse-bind").First(&ch).Error; err != nil {
		t.Fatalf("load channel: %v", err)
	}
	if !strings.Contains(ch.Models, modelID) {
		t.Fatalf("expected channel models to resolve %s -> %s, got %q", mid, modelID, ch.Models)
	}

	var b pricing.ModelRuleBinding
	if err := db.Where("model = ?", modelID).First(&b).Error; err != nil {
		t.Fatalf("reload binding: %v", err)
	}
	if b.IsListed != 1 || b.IsActive != 1 {
		t.Fatalf("expected warehouse model promoted (is_listed=1, is_active=1), got is_listed=%d is_active=%d", b.IsListed, b.IsActive)
	}
}

func TestImportProbedQwenOpenAICompatOverrideAndChannelTest(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)

	f.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "qwenoverride@test.com", "password": "longenough1"})
	if err := db.Model(&identity.User{}).Where("email_canonical = ?", "qwenoverride@test.com").Update("role", identity.PlatRoleSuperadmin).Error; err != nil {
		t.Fatalf("promote superadmin: %v", err)
	}
	_, adminLogin := f.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "qwenoverride@test.com", "password": "longenough1"})
	adminTok, _ := adminLogin["token"].(string)

	if err := f.srv.EnsureForwardRulePresetsAndMigrations(context.Background()); err != nil {
		t.Fatalf("ensure forward rules: %v", err)
	}
	var dashRule, openAIRule forward.ForwardRule
	if err := db.Where("eid = ?", "11659").First(&dashRule).Error; err != nil {
		t.Fatalf("load DashScope chat rule 11659: %v", err)
	}
	if err := db.Where("eid = ?", "18992").First(&openAIRule).Error; err != nil {
		t.Fatalf("load OpenAI compat chat rule 18992: %v", err)
	}

	const modelID = "qwen-max"
	globalFwds := "[" + strconv.FormatUint(dashRule.ID, 10) + "]"
	if err := db.Create(&pricing.ModelRuleBinding{
		Model:          modelID,
		DisplayName:    modelID,
		Mid:            "m-9901",
		UID:            9901,
		OriginalID:     modelID,
		ForwardRuleIDs: globalFwds,
		IsListed:       1,
		IsActive:       1,
	}).Error; err != nil {
		t.Fatalf("seed qwen-max binding: %v", err)
	}

	var hitPath string
	mockUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-test","object":"chat.completion","model":"qwen-max","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer mockUp.Close()
	f.srv.upstreamHTTP = mockUp.Client()

	// 1. Without channel_id (new-channel probe & bind), response still reports forward_rule_id override.
	wNew, newOut := f.do(t, http.MethodPost, "/api/v1/channels/import-probed-models", adminTok, map[string]any{
		"models": []map[string]any{{
			"model_id":        modelID,
			"name":            modelID,
			"forward_rule_id": openAIRule.ID,
		}},
	})
	if wNew.Code != http.StatusOK {
		t.Fatalf("import without channel_id failed: %d %s", wNew.Code, wNew.Body.String())
	}
	modelsSlice, _ := newOut["models"].([]any)
	if len(modelsSlice) != 1 {
		t.Fatalf("expected 1 imported model result, got %v", newOut)
	}
	firstModel, _ := modelsSlice[0].(map[string]any)
	if got := uint64(firstModel["forward_rule_id"].(float64)); got != openAIRule.ID {
		t.Fatalf("new-channel import forward_rule_id = %d, want %d", got, openAIRule.ID)
	}

	// 2. With channel_id, channel_models persists override while global model_rule_bindings stays [11659].
	wCh, chOut := f.do(t, http.MethodPost, "/api/v1/channels", adminTok, map[string]any{
		"name":          "qwen-openai-compat",
		"provider_type": "openai",
		"base_url":      mockUp.URL + "/v1",
		"api_key":       "sk-qwen-compat",
		"status":        1,
		"models":        []string{},
	})
	if wCh.Code != http.StatusOK && wCh.Code != http.StatusCreated {
		t.Fatalf("create channel failed: %d %s", wCh.Code, wCh.Body.String())
	}
	chData, _ := chOut["data"].(map[string]any)
	chID := uint64(chData["id"].(float64))

	wImp, _ := f.do(t, http.MethodPost, "/api/v1/channels/import-probed-models", adminTok, map[string]any{
		"channel_id": chID,
		"models": []map[string]any{{
			"model_id":        modelID,
			"name":            modelID,
			"forward_rule_id": openAIRule.ID,
		}},
	})
	if wImp.Code != http.StatusOK {
		t.Fatalf("import with channel_id failed: %d %s", wImp.Code, wImp.Body.String())
	}

	var cm relay.ChannelModelMeta
	if err := db.Where("channel_id = ? AND model = ?", chID, modelID).First(&cm).Error; err != nil {
		t.Fatalf("load channel_models: %v", err)
	}
	if cm.ForwardRuleID != openAIRule.ID {
		t.Fatalf("channel_models.forward_rule_id = %d, want %d", cm.ForwardRuleID, openAIRule.ID)
	}

	var globalB pricing.ModelRuleBinding
	if err := db.Where("model = ?", modelID).First(&globalB).Error; err != nil {
		t.Fatalf("reload global binding: %v", err)
	}
	if globalB.ForwardRuleIDs != globalFwds {
		t.Fatalf("global forward_rule_ids clobbered: got %q, want %q", globalB.ForwardRuleIDs, globalFwds)
	}

	wList, listOut := f.do(t, http.MethodGet, "/api/v1/channels", adminTok, nil)
	if wList.Code != http.StatusOK {
		t.Fatalf("list channels failed: %d %s", wList.Code, wList.Body.String())
	}
	var listedFwd uint64
	if arr, ok := listOut["data"].([]any); ok {
		for _, item := range arr {
			row, _ := item.(map[string]any)
			if uint64(row["id"].(float64)) == chID {
				mf, _ := row["model_forward_rules"].(map[string]any)
				if v, ok := mf[modelID].(float64); ok {
					listedFwd = uint64(v)
				}
			}
		}
	}
	if listedFwd != openAIRule.ID {
		t.Fatalf("GET /api/v1/channels model_forward_rules[%s] = %d, want %d", modelID, listedFwd, openAIRule.ID)
	}

	wTest, testOut := f.do(t, http.MethodPost, "/api/v1/channels/"+strconv.FormatUint(chID, 10)+"/test", adminTok, map[string]any{
		"model": modelID,
	})
	if wTest.Code != http.StatusOK {
		t.Fatalf("channel test failed: %d %s", wTest.Code, wTest.Body.String())
	}
	if ok, _ := testOut["success"].(bool); !ok {
		t.Fatalf("expected channel test success=true, body=%s", wTest.Body.String())
	}
	mr, _ := testOut["matched_rule"].(map[string]any)
	if gotEID, _ := mr["eid"].(string); gotEID != "18992" {
		t.Fatalf("channel test matched_rule.eid = %q, want 18992 (body=%s)", gotEID, wTest.Body.String())
	}
	if hitPath != "/v1/chat/completions" {
		t.Fatalf("upstream hit path = %q, want /v1/chat/completions", hitPath)
	}

	// 3. Multi-rule global list [11659, 18992]: overriding to 18992 still records channel_models.forward_rule_id.
	multiFwds := "[" + strconv.FormatUint(dashRule.ID, 10) + "," + strconv.FormatUint(openAIRule.ID, 10) + "]"
	if err := db.Model(&pricing.ModelRuleBinding{}).Where("model = ?", modelID).Update("forward_rule_ids", multiFwds).Error; err != nil {
		t.Fatalf("update multi forward rules: %v", err)
	}
	if err := db.Model(&relay.ChannelModelMeta{}).Where("channel_id = ? AND model = ?", chID, modelID).Update("forward_rule_id", 0).Error; err != nil {
		t.Fatalf("reset channel_models.forward_rule_id: %v", err)
	}
	wImp2, _ := f.do(t, http.MethodPost, "/api/v1/channels/import-probed-models", adminTok, map[string]any{
		"channel_id": chID,
		"models": []map[string]any{{
			"model_id":        modelID,
			"name":            modelID,
			"forward_rule_id": openAIRule.ID,
		}},
	})
	if wImp2.Code != http.StatusOK {
		t.Fatalf("multi-rule import failed: %d %s", wImp2.Code, wImp2.Body.String())
	}
	if err := db.Where("channel_id = ? AND model = ?", chID, modelID).First(&cm).Error; err != nil {
		t.Fatalf("reload channel_models: %v", err)
	}
	if cm.ForwardRuleID != openAIRule.ID {
		t.Fatalf("multi-rule channel_models.forward_rule_id = %d, want %d", cm.ForwardRuleID, openAIRule.ID)
	}
}
