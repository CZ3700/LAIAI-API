package task

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openAssetFailoverTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("unwrap sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	stmts := []string{
		`CREATE TABLE organizations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			slug TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL DEFAULT '',
			group_name TEXT NOT NULL DEFAULT 'default',
			credit_shards INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE TABLE ledger_accounts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			org_id INTEGER NOT NULL,
			type TEXT NOT NULL,
			shard INTEGER NOT NULL DEFAULT 0,
			posted_balance NUMERIC NOT NULL DEFAULT 0,
			held_amount NUMERIC NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(org_id, type, shard)
		)`,
		`CREATE TABLE ledger_journal (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			idempotency_key TEXT NOT NULL UNIQUE,
			account_id INTEGER NOT NULL,
			kind TEXT NOT NULL,
			delta NUMERIC NOT NULL,
			balance_after NUMERIC NOT NULL,
			hold_id INTEGER,
			ref_type TEXT NOT NULL DEFAULT '',
			ref_id TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE ledger_holds (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			idempotency_key TEXT NOT NULL UNIQUE,
			account_id INTEGER NOT NULL,
			amount NUMERIC NOT NULL,
			captured_amount NUMERIC NOT NULL DEFAULT 0,
			status INTEGER NOT NULL DEFAULT 0,
			ref_type TEXT NOT NULL DEFAULT '',
			ref_id TEXT NOT NULL DEFAULT '',
			expires_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE api_keys (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			org_id INTEGER NOT NULL,
			user_id INTEGER,
			name TEXT NOT NULL DEFAULT '',
			prefix TEXT NOT NULL DEFAULT '',
			kid TEXT NOT NULL DEFAULT '',
			key_hash TEXT NOT NULL UNIQUE,
			scopes TEXT NOT NULL DEFAULT '',
			status INTEGER NOT NULL DEFAULT 1,
			expires_at DATETIME,
			quota_limit NUMERIC NOT NULL DEFAULT 0,
			used_amount NUMERIC NOT NULL DEFAULT 0,
			daily_quota_limit NUMERIC NOT NULL DEFAULT -1,
			daily_quota_used NUMERIC NOT NULL DEFAULT 0,
			weekly_quota_limit NUMERIC NOT NULL DEFAULT -1,
			weekly_quota_used NUMERIC NOT NULL DEFAULT 0,
			monthly_quota_limit NUMERIC NOT NULL DEFAULT -1,
			monthly_quota_used NUMERIC NOT NULL DEFAULT 0,
			last_reset_day TEXT NOT NULL DEFAULT '',
			last_reset_week TEXT NOT NULL DEFAULT '',
			last_reset_month TEXT NOT NULL DEFAULT '',
			model_limits TEXT NOT NULL DEFAULT '',
			allow_ips TEXT NOT NULL DEFAULT '',
			rps_limit INTEGER NOT NULL DEFAULT 0,
			rpm_limit INTEGER NOT NULL DEFAULT 0,
			tpm_limit INTEGER NOT NULL DEFAULT 0,
			route_policy TEXT NOT NULL DEFAULT '',
			group_name TEXT NOT NULL DEFAULT '',
			last_used_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE channels (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL DEFAULT '',
			provider TEXT NOT NULL DEFAULT 'volcengine',
			base_url TEXT NOT NULL DEFAULT '',
			credential_enc TEXT NOT NULL DEFAULT '',
			models TEXT NOT NULL DEFAULT '',
			weight INTEGER NOT NULL DEFAULT 1,
			priority INTEGER NOT NULL DEFAULT 0,
			max_concurrent_tasks INTEGER NOT NULL DEFAULT 3,
			strict_response INTEGER NOT NULL DEFAULT 1,
			model_mapping TEXT NOT NULL DEFAULT '',
			proxy TEXT NOT NULL DEFAULT '',
			param_override TEXT NOT NULL DEFAULT '',
			header_override TEXT NOT NULL DEFAULT '',
			credential_mode TEXT NOT NULL DEFAULT 'random',
			converter TEXT NOT NULL DEFAULT '',
			upstream_path TEXT NOT NULL DEFAULT '',
			model_sync_enabled INTEGER NOT NULL DEFAULT 0,
			last_sync_at DATETIME,
			detected_models TEXT NOT NULL DEFAULT '',
			ignored_models TEXT NOT NULL DEFAULT '',
			owner_org_id INTEGER NOT NULL DEFAULT 0,
			suggest_disable_reason TEXT NOT NULL DEFAULT '',
			suggest_disabled_at DATETIME,
			status INTEGER NOT NULL DEFAULT 1,
			thinking_to_content INTEGER NOT NULL DEFAULT 0,
			category_id INTEGER NOT NULL DEFAULT 0,
			upstream_cost_ratio NUMERIC NOT NULL DEFAULT 1,
			config_cid TEXT NOT NULL DEFAULT '',
			sub_channels_json TEXT NOT NULL DEFAULT '[]',
			quota_limit_usd NUMERIC NOT NULL DEFAULT -1,
			used_quota_usd NUMERIC NOT NULL DEFAULT 0,
			remark TEXT NOT NULL DEFAULT '',
			raw_provider_type TEXT NOT NULL DEFAULT '',
			preset_id INTEGER NOT NULL DEFAULT 0,
			group_aid TEXT NOT NULL DEFAULT '',
			sort_order INTEGER NOT NULL DEFAULT 0,
			default_forward_rule_id INTEGER NOT NULL DEFAULT 0,
			user_groups_csv TEXT NOT NULL DEFAULT '',
			exclude_user_groups_csv TEXT NOT NULL DEFAULT '',
			config_json TEXT NOT NULL DEFAULT '{}'
		)`,
		`CREATE TABLE channel_credentials (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			channel_id INTEGER NOT NULL,
			credential_enc TEXT NOT NULL,
			fingerprint TEXT NOT NULL DEFAULT '',
			status INTEGER NOT NULL DEFAULT 1,
			disabled_reason TEXT NOT NULL DEFAULT '',
			disabled_at DATETIME,
			last_used_at DATETIME,
			mode_weight INTEGER NOT NULL DEFAULT 1
		)`,
		`CREATE TABLE channel_groups (
			channel_id INTEGER NOT NULL,
			group_name TEXT NOT NULL,
			priority_override INTEGER,
			status INTEGER NOT NULL DEFAULT 1,
			PRIMARY KEY (channel_id, group_name)
		)`,
		`CREATE TABLE channel_models (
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
			UNIQUE (channel_id, model)
		)`,
		`CREATE TABLE group_ratios (
			name TEXT PRIMARY KEY,
			ratio NUMERIC NOT NULL DEFAULT 1,
			display_name TEXT NOT NULL DEFAULT '',
			description TEXT NOT NULL DEFAULT '',
			is_public INTEGER NOT NULL DEFAULT 1,
			status INTEGER NOT NULL DEFAULT 1,
			sort_order INTEGER NOT NULL DEFAULT 0,
			allowed_levels_json TEXT NOT NULL DEFAULT '[]'
		)`,
		`CREATE TABLE model_prices (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			model TEXT NOT NULL UNIQUE,
			input_usd_per_1m NUMERIC NOT NULL DEFAULT 0,
			output_usd_per_1m NUMERIC NOT NULL DEFAULT 10,
			image_usd NUMERIC NOT NULL DEFAULT 0,
			cached_input_usd_per_1m NUMERIC NOT NULL DEFAULT 0,
			per_call_usd NUMERIC NOT NULL DEFAULT 0,
			tts_usd_per_1k_chars NUMERIC NOT NULL DEFAULT 0,
			transcription_usd_per_call NUMERIC NOT NULL DEFAULT 0,
			audio_input_usd_per_1m NUMERIC NOT NULL DEFAULT 0,
			audio_output_usd_per_1m NUMERIC NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE forward_rules (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			eid TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL DEFAULT '',
			rule_type TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT '',
			config_json TEXT NOT NULL DEFAULT '{}',
			description TEXT NOT NULL DEFAULT '',
			remark TEXT NOT NULL DEFAULT '',
			is_active INTEGER NOT NULL DEFAULT 1,
			is_system INTEGER NOT NULL DEFAULT 0,
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE model_rule_bindings (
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
			discount_schedule TEXT NOT NULL DEFAULT '{}',
			is_listed INTEGER NOT NULL DEFAULT 1,
			is_active INTEGER NOT NULL DEFAULT 1,
			sort_order INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id TEXT NOT NULL UNIQUE,
			org_id INTEGER NOT NULL,
			user_id INTEGER,
			api_key_id INTEGER NOT NULL DEFAULT 0,
			model TEXT NOT NULL,
			upstream_model TEXT NOT NULL DEFAULT '',
			modality TEXT NOT NULL DEFAULT 'video',
			action TEXT NOT NULL DEFAULT 'generate',
			channel_id INTEGER NOT NULL DEFAULT 0,
			provider TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'queued',
			progress INTEGER NOT NULL DEFAULT 0,
			fail_reason TEXT NOT NULL DEFAULT '',
			upstream_task_id TEXT NOT NULL DEFAULT '',
			result_url TEXT NOT NULL DEFAULT '',
			result_ref TEXT NOT NULL DEFAULT '',
			hold_id INTEGER NOT NULL DEFAULT 0,
			credential_id INTEGER NOT NULL DEFAULT 0,
			est_tokens INTEGER NOT NULL DEFAULT 0,
			actual_tokens INTEGER NOT NULL DEFAULT 0,
			cost_usd NUMERIC NOT NULL DEFAULT 0,
			upstream_cost_ratio NUMERIC NOT NULL DEFAULT 1,
			price_out_usd_per_1m NUMERIC NOT NULL DEFAULT 0,
			price_per_call_usd NUMERIC NOT NULL DEFAULT 0,
			hold_amount_usd NUMERIC NOT NULL DEFAULT 0,
			group_ratio NUMERIC NOT NULL DEFAULT 1,
			submitted_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			started_at DATETIME,
			finished_at DATETIME,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			forward_rule_eid TEXT NOT NULL DEFAULT '',
			billing_rule_pid TEXT NOT NULL DEFAULT '',
			features_json TEXT NOT NULL DEFAULT '{}',
			request_meta_json TEXT NOT NULL DEFAULT '{}',
			time_multiplier NUMERIC NOT NULL DEFAULT 1,
			billing_detail TEXT NOT NULL DEFAULT '',
			poll_attempts INTEGER NOT NULL DEFAULT 0,
			group_name TEXT NOT NULL DEFAULT '',
			channel_config_id INTEGER NOT NULL DEFAULT 0
		)`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("exec ddl failed: %v\nsql: %s", err, stmt)
		}
	}

	if err := db.Exec(`INSERT INTO organizations (id, slug, name, group_name, credit_shards) VALUES (1, 'org-1', 'Org 1', 'default', 1)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO api_keys (id, org_id, name, prefix, key_hash, status, quota_limit, used_amount, group_name) VALUES (1, 1, 'k-auto', 'sk-laiai-', 'hash-auto', 1, 100, 0, 'auto')`).Error; err != nil {
		t.Fatal(err)
	}
	acc, err := ledger.EnsureAccount(db, 1, ledger.AccountUserCredit)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ledger.Post(db, ledger.PostInput{
		IdempotencyKey: "topup:asset-failover",
		AccountID:      acc.ID,
		Kind:           ledger.KindCredit,
		Delta:          decimal.NewFromInt(100),
		RefType:        "topup",
		RefID:          "ord-asset",
		Reason:         "test topup",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO model_prices (model, output_usd_per_1m) VALUES ('doubao-seedance-2-0-260128', 10)`).Error; err != nil {
		t.Fatal(err)
	}
	for _, g := range []string{"volc-cn", "volc-intl"} {
		if err := db.Exec(`INSERT INTO group_ratios (name, ratio, is_public, status) VALUES (?, 1, 1, 1)`, g).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func extractContentImageURL(body map[string]any) string {
	arr, _ := body["content"].([]any)
	for _, item := range arr {
		m, _ := item.(map[string]any)
		if iu, ok := m["image_url"].(map[string]any); ok {
			if u, ok := iu["url"].(string); ok {
				return u
			}
		}
	}
	return ""
}

func rewriteContentImageURL(body map[string]any, nextURL string) {
	arr, _ := body["content"].([]any)
	for _, item := range arr {
		m, _ := item.(map[string]any)
		if iu, ok := m["image_url"].(map[string]any); ok {
			iu["url"] = nextURL
		}
	}
}

func newMockTaskServer(t *testing.T, handler func(body map[string]any) (int, string)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		code, resp := handler(body)
		if code == http.StatusServiceUnavailable {
			w.Header().Set("X-Task-Accepted", "false") // explicit decline, no remote side effect
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSubmitAssetFailoverReconversionAndCache(t *testing.T) {
	const (
		origURL     = "https://example.com/ref.png"
		cnAssetURL  = "asset://asset-cn-1"
		intAssetURL = "asset://asset-intl-1"
		modelName   = "doubao-seedance-2-0-260128"
	)

	makeForwardRules := func(t *testing.T, db *gorm.DB) (cnRuleID, intlRuleID, noConvRuleID uint64) {
		t.Helper()
		cnRule := forward.ForwardRule{
			EID:      "17884",
			Name:     "Volc CN Asset",
			RuleType: "volcengine",
			Category: "视频",
			IsActive: 1,
			ConfigJSON: `{
				"target_type": "volcengine",
				"auth_type": "bearer",
				"path_rewrite": {"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"},
				"asset_convert": true,
				"asset_convert_ns": "asset_manager"
			}`,
		}
		intlRule := forward.ForwardRule{
			EID:      "18143",
			Name:     "Volc Intl Asset",
			RuleType: "volcengine",
			Category: "视频",
			IsActive: 1,
			ConfigJSON: `{
				"target_type": "volcengine",
				"auth_type": "bearer",
				"path_rewrite": {"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"},
				"asset_convert": true,
				"asset_convert_ns": "asset_manager_intl"
			}`,
		}
		noConvRule := forward.ForwardRule{
			EID:      "13712",
			Name:     "Volc Direct",
			RuleType: "volcengine",
			Category: "视频",
			IsActive: 1,
			ConfigJSON: `{
				"target_type": "volcengine",
				"auth_type": "bearer",
				"path_rewrite": {"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"}
			}`,
		}
		for _, r := range []*forward.ForwardRule{&cnRule, &intlRule, &noConvRule} {
			if err := db.Create(r).Error; err != nil {
				t.Fatal(err)
			}
		}
		return cnRule.ID, intlRule.ID, noConvRule.ID
	}

	seedChannel := func(t *testing.T, db *gorm.DB, kr *crypto.Keyring, name, baseURL, group string, prio int, fwdRuleID uint64) {
		t.Helper()
		enc, err := kr.Encrypt("sk-upstream")
		if err != nil {
			t.Fatal(err)
		}
		ch := relay.Channel{
			Name:                 name,
			Provider:             "volcengine",
			BaseURL:              baseURL,
			CredentialEnc:        enc,
			Models:               modelName,
			Weight:               1,
			Priority:             prio,
			MaxConcurrentTasks:   5,
			Status:               1,
			DefaultForwardRuleID: fwdRuleID,
			UserGroupsCSV:        group,
		}
		if err := db.Create(&ch).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO channel_groups (channel_id, group_name, status) VALUES (?, ?, 1)`, ch.ID, group).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO channel_models (channel_id, model, forward_rule_id, enabled) VALUES (?, ?, ?, 1)`, ch.ID, modelName, fwdRuleID).Error; err != nil {
			t.Fatal(err)
		}
	}

	t.Run("CN 503 failover to Intl reconverts from original URL", func(t *testing.T) {
		db := openAssetFailoverTestDB(t)
		kr, err := crypto.NewKeyring("k1:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "k1")
		if err != nil {
			t.Fatal(err)
		}
		cnRuleID, intlRuleID, _ := makeForwardRules(t, db)

		var mu sync.Mutex
		var cnSawURL, intlSawURL string
		cnUp := newMockTaskServer(t, func(body map[string]any) (int, string) {
			mu.Lock()
			cnSawURL = extractContentImageURL(body)
			mu.Unlock()
			return http.StatusServiceUnavailable, `{"error":{"code":"ServiceUnavailable","message":"busy"}}`
		})
		intlUp := newMockTaskServer(t, func(body map[string]any) (int, string) {
			mu.Lock()
			intlSawURL = extractContentImageURL(body)
			mu.Unlock()
			return http.StatusOK, `{"id":"cgt-intl-1"}`
		})

		seedChannel(t, db, kr, "volc-cn-ch", cnUp.URL, "volc-cn", 100, cnRuleID)
		seedChannel(t, db, kr, "volc-intl-ch", intlUp.URL, "volc-intl", 50, intlRuleID)

		var convCalls []string
		svc := NewService(db, kr, slog.New(slog.NewTextHandler(io.Discard, nil)))
		svc.Forward = forward.NewResolver(0)
		svc.AssetConverter = func(_ context.Context, fwd *forward.ResolvedForward, _ uint64, _ uint64, body map[string]any) ([]string, error) {
			inURL := extractContentImageURL(body)
			mu.Lock()
			convCalls = append(convCalls, fmt.Sprintf("%s:%s", fwd.AssetConvertNS, inURL))
			mu.Unlock()
			if fwd.AssetConvertNS == "asset_manager_intl" {
				rewriteContentImageURL(body, intAssetURL)
				return []string{"intl->asset-intl-1"}, nil
			}
			rewriteContentImageURL(body, cnAssetURL)
			return []string{"cn->asset-cn-1"}, nil
		}

		origInput := SubmitInput{
			OrgID:     1,
			APIKeyID:  1,
			GroupName: "auto",
			Model:     modelName,
			Content: []any{
				map[string]any{"type": "text", "text": "animate"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": origURL}},
			},
			Params: map[string]any{"duration": float64(5), "resolution": "720p"},
		}
		tk, err := svc.Submit(t.Context(), origInput)
		if err != nil {
			t.Fatalf("Submit failed: %v", err)
		}

		if cnSawURL != cnAssetURL {
			t.Fatalf("CN upstream saw %q, want %q", cnSawURL, cnAssetURL)
		}
		if intlSawURL != intAssetURL {
			t.Fatalf("Intl upstream saw %q, want %q", intlSawURL, intAssetURL)
		}
		wantCalls := []string{"asset_manager:" + origURL, "asset_manager_intl:" + origURL}
		if !slices.Equal(convCalls, wantCalls) {
			t.Fatalf("AssetConverter calls = %v, want %v", convCalls, wantCalls)
		}
		if tk.ForwardRuleEID != "18143" || tk.UpstreamTaskID != "cgt-intl-1" {
			t.Fatalf("unexpected task result: fwd=%q upstream=%q", tk.ForwardRuleEID, tk.UpstreamTaskID)
		}
		if tk.BillingDetail != "素材转换: intl->asset-intl-1" {
			t.Fatalf("task BillingDetail = %q, want intl detail", tk.BillingDetail)
		}
		if callerURL := extractContentImageURL(map[string]any{"content": origInput.Content}); callerURL != origURL {
			t.Fatalf("caller SubmitInput mutated: got %q, want %q", callerURL, origURL)
		}
	})

	t.Run("CN 503 failover to non-asset fallback preserves original URL and clears billing_detail", func(t *testing.T) {
		db := openAssetFailoverTestDB(t)
		kr, err := crypto.NewKeyring("k1:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "k1")
		if err != nil {
			t.Fatal(err)
		}
		cnRuleID, _, noConvRuleID := makeForwardRules(t, db)

		var fallbackURL string
		cnUp := newMockTaskServer(t, func(map[string]any) (int, string) {
			return http.StatusServiceUnavailable, `{"error":{"code":"ServiceUnavailable","message":"busy"}}`
		})
		fbUp := newMockTaskServer(t, func(body map[string]any) (int, string) {
			fallbackURL = extractContentImageURL(body)
			return http.StatusOK, `{"id":"cgt-direct-1"}`
		})

		seedChannel(t, db, kr, "volc-cn-ch", cnUp.URL, "volc-cn", 100, cnRuleID)
		seedChannel(t, db, kr, "volc-direct-ch", fbUp.URL, "volc-intl", 50, noConvRuleID)

		svc := NewService(db, kr, slog.New(slog.NewTextHandler(io.Discard, nil)))
		svc.Forward = forward.NewResolver(0)
		svc.AssetConverter = func(_ context.Context, fwd *forward.ResolvedForward, _ uint64, _ uint64, body map[string]any) ([]string, error) {
			rewriteContentImageURL(body, cnAssetURL)
			return []string{"cn->asset-cn-1"}, nil
		}

		tk, err := svc.Submit(t.Context(), SubmitInput{
			OrgID:     1,
			APIKeyID:  1,
			GroupName: "auto",
			Model:     modelName,
			RawBody: map[string]any{
				"model": modelName,
				"content": []any{
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": origURL}},
				},
			},
			Params: map[string]any{"duration": float64(5), "resolution": "720p"},
		})
		if err != nil {
			t.Fatalf("Submit failed: %v", err)
		}
		if fallbackURL != origURL {
			t.Fatalf("fallback upstream saw %q, want unpolluted %q", fallbackURL, origURL)
		}
		var reloaded Task
		if err := db.First(&reloaded, tk.ID).Error; err != nil {
			t.Fatal(err)
		}
		if reloaded.BillingDetail != "" || reloaded.ForwardRuleEID != "13712" {
			t.Fatalf("expected cleared billing_detail & rule 13712, got detail=%q fwd=%q", reloaded.BillingDetail, reloaded.ForwardRuleEID)
		}
	})

	t.Run("same namespace retry reuses cached conversion without extra converter calls", func(t *testing.T) {
		db := openAssetFailoverTestDB(t)
		kr, err := crypto.NewKeyring("k1:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=", "k1")
		if err != nil {
			t.Fatal(err)
		}
		cnRuleID, _, _ := makeForwardRules(t, db)

		var saw1, saw2 string
		cnUp1 := newMockTaskServer(t, func(body map[string]any) (int, string) {
			saw1 = extractContentImageURL(body)
			return http.StatusServiceUnavailable, `{"error":{"code":"ServiceUnavailable","message":"busy"}}`
		})
		cnUp2 := newMockTaskServer(t, func(body map[string]any) (int, string) {
			saw2 = extractContentImageURL(body)
			return http.StatusOK, `{"id":"cgt-cn-2"}`
		})

		seedChannel(t, db, kr, "volc-cn-1", cnUp1.URL, "volc-cn", 100, cnRuleID)
		seedChannel(t, db, kr, "volc-cn-2", cnUp2.URL, "volc-cn", 50, cnRuleID)

		convCount := 0
		svc := NewService(db, kr, slog.New(slog.NewTextHandler(io.Discard, nil)))
		svc.Forward = forward.NewResolver(0)
		svc.AssetConverter = func(_ context.Context, _ *forward.ResolvedForward, _ uint64, _ uint64, body map[string]any) ([]string, error) {
			convCount++
			rewriteContentImageURL(body, cnAssetURL)
			return []string{"cn->asset-cn-1"}, nil
		}

		tk, err := svc.Submit(t.Context(), SubmitInput{
			OrgID:     1,
			APIKeyID:  1,
			GroupName: "auto",
			Model:     modelName,
			Content: []any{
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": origURL}},
			},
			Params: map[string]any{"duration": float64(5)},
		})
		if err != nil {
			t.Fatalf("Submit failed: %v", err)
		}
		if convCount != 1 {
			t.Fatalf("expected 1 AssetConverter call via cache reuse, got %d", convCount)
		}
		if saw1 != cnAssetURL || saw2 != cnAssetURL || tk.UpstreamTaskID != "cgt-cn-2" {
			t.Fatalf("unexpected urls or id: saw1=%q saw2=%q id=%q", saw1, saw2, tk.UpstreamTaskID)
		}
	})
}
