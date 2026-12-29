package v1compat_test

import (
	"encoding/json"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/server/v1compat"
)

func TestPublicMarketplaceGroupRatioPerVariant(t *testing.T) {
	db := openCompatDB(t)
	if err := db.Exec(`
		CREATE TABLE model_group_ratios(group_name TEXT, model TEXT, ratio NUMERIC);
		INSERT INTO group_ratios(name, ratio, is_public, status) VALUES
		('vip', 0.8, 1, 1), ('internal', 0.6, 0, 1), ('inactive', 0.4, 1, 0), ('other', 1, 1, 1);
		INSERT INTO model_group_ratios VALUES
		('vip', 'one', 0.5), ('vip', 'two', 1.5), ('internal', 'one', 0.9),
		('inactive', 'one', 2), ('other', 'one', 0.2), ('vip', 'three', 0);
		INSERT INTO channels(name, models, user_groups_csv) VALUES ('public', 'one,two,three', 'vip,internal,inactive');
		INSERT INTO model_prices(model, per_call_usd) VALUES ('one', 2), ('two', 2), ('three', 2);
		INSERT INTO model_rule_bindings(model, original_id) VALUES ('one', 'shared'), ('two', 'shared'), ('three', 'shared');
	`).Error; err != nil {
		t.Fatal(err)
	}
	result, err := v1compat.BuildPublicMarketplace(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	grouped := result["grouped_models"].([]v1compat.MarketplaceModel)
	if len(grouped) != 1 || len(grouped[0].Variants) != 3 {
		t.Fatalf("expected a single family with three variants, got %v", grouped)
	}
	data, err := json.Marshal(grouped[0].Variants)
	if err != nil {
		t.Fatal(err)
	}
	var cards []struct {
		ModelID string             `json:"model_id"`
		Ratios  map[string]float64 `json:"effective_group_ratios"`
	}
	if err := json.Unmarshal(data, &cards); err != nil {
		t.Fatal(err)
	}
	for _, card := range cards {
		if card.ModelID == "three" {
			if len(card.Ratios) != 0 {
				t.Fatalf("nonpositive factor should fall back to group ratio, got %v", card.Ratios)
			}
			continue
		}
		want, _ := relay.EffectiveRatioForGroup(db, 0, "vip", card.ModelID).Float64()
		if len(card.Ratios) != 1 || card.Ratios["vip"] != want {
			t.Errorf("variant %s: want vip only with ratio %v, got %v", card.ModelID, want, card.Ratios)
		}
	}
}

func TestPublicMarketplaceBindingDiscount(t *testing.T) {
	db := openCompatDB(t)
	if err := db.Exec(`
		INSERT INTO billing_rules(id, pid, name, billing_type, billing_rule, fixed_rate)
		VALUES (1, 'r', 'request', 'requests', 'fixed', 1);
		INSERT INTO model_rule_bindings(model, billing_rule_id, site_discount_enabled, site_discount, global_discount_enabled, global_discount, discount_schedule) VALUES
		('both', 1, 1, 0.8, 1, 0.9, '{"limited":{"enabled":true,"resolution_discounts":{"720p":0.5}}}'),
		('site-only', 1, 1, 0.8, 0, 0.9, ''),
		('global-only', 1, 1, 0, 1, 0.9, ''),
		('disabled', 1, 0, 0.8, 0, 0.9, ''),
		('legacy', 0, 1, 0.8, 1, 0.9, '');
		INSERT INTO model_prices(model, transcription_usd_per_call) VALUES ('legacy', 0.05);
	`).Error; err != nil {
		t.Fatal(err)
	}
	result, err := v1compat.BuildPublicMarketplace(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"both": 0.72, "site-only": 0.8, "global-only": 0.9, "disabled": 1, "legacy": 1}
	for _, field := range []string{"models", "grouped_models"} {
		data, err := json.Marshal(result[field])
		if err != nil {
			t.Fatal(err)
		}
		var cards []struct {
			ModelID  string  `json:"model_id"`
			Discount float64 `json:"binding_discount"`
		}
		if err := json.Unmarshal(data, &cards); err != nil {
			t.Fatal(err)
		}
		if len(cards) != len(want) {
			t.Fatalf("%s: got %d entries, want %d", field, len(cards), len(want))
		}
		for _, card := range cards {
			if card.Discount != want[card.ModelID] {
				t.Errorf("%s/%s: got %v, want %v", field, card.ModelID, card.Discount, want[card.ModelID])
			}
		}
	}
}

func TestPublicMarketplaceModelTypes(t *testing.T) {
	db := openCompatDB(t)
	if err := db.Exec(`
		INSERT INTO billing_rules(id, pid, name, billing_type, billing_rule, type_id) VALUES
		(1, 'a', 'audio', 'duration', 'volc_audio_gen', NULL),
		(2, 'b', 'images', 'requests', 'vidu_image', NULL),
		(3, 'c', 'tool', 'duration', 'volc_enhance_cascade', NULL),
		(4, 'd', 'reorder', 'requests', 'fixed', 6),
		(5, 'e', 'motion', 'duration', 'kling_video', NULL);
		INSERT INTO model_rule_bindings(model, billing_rule_id, type_id) VALUES
		('seed-audio', 1, 0), ('vidu-art', 2, 0), ('enhancer', 3, 0),
		('opaque-alias', 4, 0), ('explicit-type', 4, 1), ('kling-image2video', 5, 0),
		('wan2.7-image', 0, 0), ('wan2.6-t2i', 0, 0), ('kling-v3-omni-img', 0, 0),
		('bge-reranker-v2', 0, 0), ('bge-large', 0, 0), ('custom-whisper', 0, 1),
		('custom-voice', 0, 0), ('wan2.7-image-to-video', 0, 0), ('custom-rag', 0, 0);
		INSERT INTO model_meta(model, category) VALUES
		('custom-voice', '语音'), ('custom-rag', 'Rerank');
		INSERT INTO model_prices(model, transcription_usd_per_call) VALUES ('dictation', 0.05);
		INSERT INTO model_prices(model, tts_usd_per_1k_chars) VALUES ('narration', 0.02);
		INSERT INTO channels(name, models) VALUES ('public', 'dictation,narration');
	`).Error; err != nil {
		t.Fatal(err)
	}
	result, err := v1compat.BuildPublicMarketplace(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"seed-audio": "Audio", "vidu-art": "Image", "enhancer": "Encapsulation",
		"opaque-alias": "Rerank", "explicit-type": "Chat", "kling-image2video": "Video",
		"wan2.7-image": "Image", "wan2.6-t2i": "Image", "kling-v3-omni-img": "Image",
		"bge-reranker-v2": "Rerank", "bge-large": "Embedding", "custom-whisper": "Chat",
		"custom-voice": "Audio", "wan2.7-image-to-video": "Video", "custom-rag": "Rerank",
		"dictation": "Audio", "narration": "Audio",
	}
	audio := map[string]string{"dictation": "语音识别", "narration": "语音合成"}
	for _, field := range []string{"models", "grouped_models"} {
		models := result[field].([]v1compat.MarketplaceModel)
		if len(models) != len(want) {
			t.Fatalf("%s: got %d entries, want %d", field, len(models), len(want))
		}
		for _, model := range models {
			if got := model.TypeNameEn; got != want[model.ModelID] {
				t.Errorf("%s/%s: got %s, want %s", field, model.ModelID, got, want[model.ModelID])
			}
			if key := audio[model.ModelID]; key != "" && (len(model.FeatureKeys) != 1 || model.FeatureKeys[0] != key) {
				t.Errorf("%s/%s: got %v, want %s", field, model.ModelID, model.FeatureKeys, key)
			}
		}
	}
}

func TestProviderHintsAndImportedTypes(t *testing.T) {
	for _, tc := range []struct {
		model, category string
		provider, kind uint64
	}{
		{"veo3.1-fast", "", 4, 2},
		{"google/veo3", "视频", 4, 2},
		{"veo-3.1-generate", "", 4, 2},
		{"openai/o3-mini", "llm", 2, 1},
		{"o4-mini", "文本", 2, 1},
		{"happywan-3.0", "", 6, 2},
		{"wan3.0-i2v", "", 6, 2},
		{"wan3.0-t2i", "", 6, 3},
		{"bge-rerank-v2", "", 99, 6},
		{"local-thinking", "文本", 99, 1},
		{"spark-lite", "", 99, 1},
		{"studio-quality", "", 99, 1},
		{"kling-image", "image", 7, 3},
		{"custom-video-reader", "文本", 99, 1},
		{"custom", "音频", 99, 4},
		{"seed-tts-2.0", "语音", 1, 4},
		{"miniMax-tts-1", "audio", 8, 4},
	}{
		t.Run(tc.model, func(t *testing.T) {
			id, _, typ, _, _ := v1compat.InferModelProviderAndType("", tc.category, tc.model)
			if id != tc.provider || typ != tc.kind {
				t.Fatalf("provider/type = %d/%d, want %d/%d", id, typ, tc.provider, tc.kind)
			}
		})
	}
}
