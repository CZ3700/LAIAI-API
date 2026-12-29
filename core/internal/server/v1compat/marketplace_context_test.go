package v1compat_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/server/v1compat"
)

func TestPublicMarketplaceContextLength(t *testing.T) {
	db := openCompatDB(t)
	if err := db.Exec(`
		INSERT INTO model_rule_bindings(model, original_id, is_listed, is_active) VALUES
		('alpha', 'same', 1, 1), ('beta', 'same', 1, 1),
		('gamma', 'mixed', 1, 1), ('delta', 'mixed', 1, 1),
		('epsilon', 'partial', 1, 1), ('zeta', 'partial', 1, 1),
		('zero', 'zero', 1, 1), ('invalid', 'invalid', 1, 1),
		('unlisted', 'same', 0, 1), ('inactive', 'same', 1, 0);
		INSERT INTO model_meta(model, context_length) VALUES
		('alpha', 128000), ('beta', 128000),
		('gamma', 64000), ('delta', 16000),
		('epsilon', 8192), ('zero', 0), ('invalid', -1),
		('unlisted', 987654), ('inactive', 987654), ('orphan', 987654);
	`).Error; err != nil {
		t.Fatal(err)
	}
	res, err := v1compat.BuildPublicMarketplace(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	// A hidden or metadata-only model must not affect the public projection.
	for _, value := range []string{"unlisted", "inactive", "orphan", "987654"} {
		if strings.Contains(string(encoded), value) {
			t.Fatalf("public response leaked %q", value)
		}
	}

	type card struct {
		ModelID       string `json:"model_id"`
		OriginalID    string `json:"original_id"`
		ContextLength *int   `json:"context_length"`
		Variants      []card `json:"variants"`
	}
	var result struct {
		Models  []card `json:"models"`
		Grouped []card `json:"grouped_models"`
	}
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatal(err)
	}
	check := func(id string, got *int, want int) {
		t.Helper()
		if want == 0 {
			if got != nil {
				t.Errorf("%s: expected no context length, got %d", id, *got)
			}
		} else if got == nil || *got != want {
			t.Errorf("%s: expected context length %d", id, want)
		}
	}
	lengths := map[string]int{
		"alpha": 128000, "beta": 128000, "gamma": 64000, "delta": 16000,
		"epsilon": 8192, "zeta": 0, "zero": 0, "invalid": 0,
	}
	if len(result.Models) != len(lengths) || len(result.Grouped) != 5 {
		t.Fatalf("unexpected model and group counts: %d, %d", len(result.Models), len(result.Grouped))
	}
	for _, model := range result.Models {
		check(model.ModelID, model.ContextLength, lengths[model.ModelID])
	}
	for _, group := range result.Grouped {
		want := 0
		if group.OriginalID == "same" {
			want = 128000
		}
		check(group.OriginalID, group.ContextLength, want)
		for _, variant := range group.Variants {
			check(variant.ModelID, variant.ContextLength, lengths[variant.ModelID])
		}
	}
}

func TestPublicMarketplaceWithoutModelMeta(t *testing.T) {
	db := openCompatDB(t)
	if err := db.Exec(`DROP TABLE model_meta; INSERT INTO model_rule_bindings(model) VALUES ('legacy')`).Error; err != nil {
		t.Fatal(err)
	}
	res, err := v1compat.BuildPublicMarketplace(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"model_id":"legacy"`) || strings.Contains(string(encoded), `"context_length"`) {
		t.Fatal("catalogues without metadata must keep the existing response shape")
	}
}
