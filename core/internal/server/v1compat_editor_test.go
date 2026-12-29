package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/shopspring/decimal"
)

func TestV1ModelEditorCreateOnlyAndCopy(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)
	const path = "/api/v1/models"
	const model = "qa-price-source"
	submit := func(t *testing.T, path string, payload map[string]any, expected int) uint64 {
		t.Helper()
		w := adminDo(t, f, http.MethodPost, path, payload, true)
		if w.Code != expected {
			t.Fatalf("POST %s: want %d got %d: %s", path, expected, w.Code, w.Body.String())
		}
		if expected == http.StatusConflict {
			return 0
		}
		var out struct {
			ID uint64 `json:"id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.ID == 0 {
			t.Fatalf("expected id: %s", w.Body.String())
		}
		return out.ID
	}
	originalId := submit(t, path, map[string]any{"model_id": model, "name": "Original", "pre_deduction": "0", "description": "Kept", "input_usd_per_1m": "2", "create_only": true}, http.StatusOK)
	t.Run("new model cannot overwrite an existing model", func(t *testing.T) {
		submit(t, path, map[string]any{"model_id": model, "name": "Unexpected", "description": "Unexpected", "input_usd_per_1m": "42", "pre_deduction": "1", "create_only": true}, http.StatusConflict)
	})
	copyPath := path + "/" + strconv.FormatUint(originalId, 10) + "/copy"
	t.Run("copy receives new price primary key and resolvable id", func(t *testing.T) {
		const alias = "qa-price-copy"
		copyId := submit(t, copyPath, map[string]any{"name": alias}, http.StatusCreated)
		var copy pricing.ModelRuleBinding
		if err := db.Where("model = ?", alias).Take(&copy).Error; err != nil || copyId != copy.UID || copyId == originalId || copy.Mid == "" {
			t.Fatalf("wrong copy id %d, uid %d, err %v", copyId, copy.UID, err)
		}
		var copiedRate relay.ModelPrice
		if err := db.Where("model = ?", alias).Take(&copiedRate).Error; err != nil || !copiedRate.InputUSDPer1M.Equal(decimal.NewFromInt(2)) {
			t.Fatalf("copied rate: %s %v", copiedRate.InputUSDPer1M, err)
		}
	})
	t.Run("standalone prices also reserve a model ID", func(t *testing.T) {
		const taken = "qa-price-only"
		if err := db.Create(&relay.ModelPrice{Model: taken, InputUSDPer1M: decimal.NewFromInt(8)}).Error; err != nil {
			t.Fatal(err)
		}
		submit(t, path, map[string]any{"model_id": taken, "name": "Wrong", "create_only": true}, http.StatusConflict)
		submit(t, copyPath, map[string]any{"name": taken}, http.StatusConflict)
		var n int64
		if err := db.Model(&ModelMeta{}).Where("model = ?", taken).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("partial metadata: %d %v", n, err)
		}
	})
	var price relay.ModelPrice
	var binding pricing.ModelRuleBinding
	var meta ModelMeta
	if err := db.Where("model = ?", model).Take(&price).Error; err != nil || !price.InputUSDPer1M.Equal(decimal.NewFromInt(2)) {
		t.Fatalf("overwritten price %s %v", price.InputUSDPer1M, err)
	}
	if err := db.Where("model = ?", model).Take(&binding).Error; err != nil || binding.DisplayName != "Original" || !binding.PreDeduction.IsZero() {
		t.Fatalf("overwritten binding %v", err)
	}
	if err := db.Where("model = ?", model).Take(&meta).Error; err != nil || meta.Description != "Kept" {
		t.Fatalf("overwritten metadata %v", err)
	}
	// Legacy importers may still upsert when they do not opt into create-only.
	submit(t, path, map[string]any{"model_id": model, "name": "Updated"}, http.StatusOK)
	if err := db.Where("model = ?", model).Take(&binding).Error; err != nil || binding.DisplayName != "Updated" {
		t.Fatalf("legacy upsert: %v", err)
	}
}

func TestV1ModelTargetGuard(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)
	const path = "/api/v1/models/"
	const model = "qa-replacement"
	const id = "9501"
	if err := db.Create(&pricing.ModelRuleBinding{Model: model, DisplayName: "Unchanged", Mid: "m-qa-test", UID: 9501, IsListed: 1, IsActive: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ModelMeta{Model: model, Tags: "checked", Description: "Original"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ method, suffix string }{
		{"PUT", ""}, {"POST", "/unlist"}, {"POST", "/relist"}, {"POST", "/copy"}, {"DELETE", ""},
	} {
		t.Run(step.method+step.suffix, func(t *testing.T) {
			w := adminDo(t, f, step.method, path+id+step.suffix+"?expected_model_id=qa-deleted", map[string]any{"name": "wrong-target"}, true)
			if w.Code != http.StatusConflict {
				t.Fatalf("reused UID: got %d, want 409", w.Code)
			}
		})
	}
	t.Run("different mid", func(t *testing.T) {
		w := adminDo(t, f, "PUT", path+id+"?expected_model_id="+model+"&expected_mid=old-mid", map[string]any{"name": "wrong-mid"}, true)
		if w.Code != http.StatusConflict {
			t.Fatalf("old MID: got %d, want 409", w.Code)
		}
	})
	t.Run("row preserved", func(t *testing.T) {
		var b pricing.ModelRuleBinding
		if err := db.Where("model = ?", model).First(&b).Error; err != nil || b.DisplayName != "Unchanged" || b.IsListed != 1 {
			t.Fatalf("changed current model: %v %q", err, b.DisplayName)
		}
	})
	t.Run("nonexistent record", func(t *testing.T) {
		w := adminDo(t, f, "PUT", path+"9502?expected_model_id=qa-missing", map[string]any{"name": "wrong-create"}, true)
		if w.Code != http.StatusConflict {
			t.Fatalf("missing target: got %d, want 409", w.Code)
		}
	})
}

func TestV1ModelEditorPartialUpdateAndLegacyCopy(t *testing.T) {
	f, db, _, _, _ := setupStage2Server(t)
	const model = "legacy-image-rate"
	if err := db.Create(&relay.ModelPrice{Model: model, ImageUSD: decimal.RequireFromString("0.01172")}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ModelMeta{Model: model, Tags: "original-tags", Description: "Keep me"}).Error; err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/models/" + strconv.FormatUint(modelNumericID(model), 10)
	query := "?expected_model_id=" + model
	t.Run("price only copy", func(t *testing.T) {
		w := adminDo(t, f, "POST", path+"/copy"+query, map[string]any{"name": "legacy-copy", "as_draft": true}, true)
		if w.Code != http.StatusCreated {
			t.Fatalf("copy: got %d, want 201", w.Code)
		}
		var b pricing.ModelRuleBinding
		if err := db.Where("model=?", "legacy-copy").First(&b).Error; err != nil || b.IsActive != 0 || b.IsListed != 1 || b.UID == 0 || b.Mid == "" {
			t.Fatalf("not a disabled copy: %v", err)
		}
		var rate relay.ModelPrice
		if err := db.Where("model=?", "legacy-copy").First(&rate).Error; err != nil || rate.ImageUSD.String() != "0.01172" {
			t.Fatalf("rate lost: %v", err)
		}
	})
	t.Run("price only unlist", func(t *testing.T) {
		w := adminDo(t, f, "POST", path+"/unlist"+query, nil, true)
		if w.Code != http.StatusOK {
			t.Fatalf("unlist: got %d", w.Code)
		}
		var b pricing.ModelRuleBinding
		if err := db.Where("model=?", model).First(&b).Error; err != nil || b.IsListed != 0 || b.IsActive != 1 || b.UID == 0 {
			t.Fatalf("unlist failed: %v", err)
		}
		path = "/api/v1/models/" + strconv.FormatUint(b.UID, 10)
	})
	t.Run("update remark only", func(t *testing.T) {
		w := adminDo(t, f, "PUT", path+query, map[string]any{"remark": "updated"}, true)
		if w.Code != http.StatusOK {
			t.Fatalf("remark: got %d", w.Code)
		}
		var m ModelMeta
		if err := db.Where("model=?", model).First(&m).Error; err != nil || m.Tags != "original-tags" || m.Description != "Keep me" {
			t.Fatalf("overwrote tags/description: %v %q", err, m.Tags)
		}
	})
}
