package v1compat

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const presetStateKey = "v1_doc_preset_state_json"

// Store only the provenance of changes. The document and translations stay in
// api_docs, so clearing the library also removes the actual text.
type docPresetState struct {
	Initialized bool                     `json:"initialized"`
	Cleared     bool                     `json:"cleared,omitempty"`
	Edits       map[uint64]docPresetEdit `json:"edits,omitempty"`
	Deleted     map[string]bool          `json:"deleted,omitempty"`
}

type docPresetEdit struct {
	OriginalSlug string          `json:"slug"`
	Title        bool            `json:"title,omitempty"`
	Content      bool            `json:"content,omitempty"`
	Parent       bool            `json:"parent,omitempty"`
	Sort         bool            `json:"sort,omitempty"`
	Languages    map[string]bool `json:"languages,omitempty"`
}

// Serialize seeding and editorial writes across processes, inside the same
// transaction as the corresponding api_docs changes.
func lockDocPresetState(tx *gorm.DB) (docPresetState, error) {
	var state docPresetState
	if err := tx.Table("ext_settings").Clauses(clause.OnConflict{DoNothing: true}).
		Create(map[string]any{"name": presetStateKey, "value": "{}"}).Error; err != nil {
		return state, err
	}
	var row struct{ Value string }
	if err := tx.Table("ext_settings").Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("name = ?", presetStateKey).Take(&row).Error; err != nil {
		return state, err
	}
	if err := json.Unmarshal([]byte(row.Value), &state); err != nil {
		return state, fmt.Errorf("read doc preset state: %w", err)
	}
	return state, nil
}

func (state docPresetState) save(tx *gorm.DB) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return tx.Table("ext_settings").Where("name = ?", presetStateKey).Update("value", string(data)).Error
}

// b270bde shipped these exact endpoint bodies before the audio upload update.
// On an unmarked legacy database, other differences may be site edits.
var legacyEndpointBodies = map[string]string{
	"zh": "d6c67e17d6af64ceff5dbcb1ca8f46d496a35f2c74c8934268fe6940f59fc9d4",
	"en": "38c3d6c6081d117bd77eab7fae391771fcdd55eda52ac2f6f3f1a13fb3e0f2e6",
	"ja": "02663653eb14711c0d35014b898023b2d355dda684f0ba5e9812f2e614064b26",
	"ko": "ad2a63cef1df3e84d280220d4ee8bf7de2ee8ac1096ec5e532fe7065004da954",
	"vi": "9840f0b8c688a666fc264c8b132887589feb41803289ee686865609540fea9a8",
}

func (state *docPresetState) recordChanges(before, after APIDoc, legacy bool) {
	wasBundled := func(lang, body string) bool {
		return legacy && before.Slug == "endpoints" && legacyEndpointBodies[lang] == fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	}
	edit, ok := state.Edits[after.ID]
	if !ok {
		edit.OriginalSlug = before.Slug
	}
	edit.Title = edit.Title || before.Title != after.Title
	edit.Content = edit.Content || (before.Content != after.Content && !wasBundled("zh", after.Content))
	edit.Sort = edit.Sort || before.SortOrder != after.SortOrder
	edit.Parent = edit.Parent || (before.ParentID == nil) != (after.ParentID == nil) ||
		(before.ParentID != nil && after.ParentID != nil && *before.ParentID != *after.ParentID)
	previous := decodeTranslations(before.TranslationsJSON)
	for lang, tr := range decodeTranslations(after.TranslationsJSON) {
		if old := previous[lang]; tr == old || (old.Title == tr.Title && wasBundled(lang, tr.Content)) {
			continue
		}
		if edit.Languages == nil {
			edit.Languages = make(map[string]bool)
		}
		edit.Languages[lang] = true
	}
	if !edit.Title && !edit.Content && !edit.Sort && !edit.Parent && len(edit.Languages) == 0 && edit.OriginalSlug == after.Slug {
		return
	}
	if state.Edits == nil {
		state.Edits = make(map[uint64]docPresetEdit)
	}
	state.Edits[after.ID] = edit
}

type presetDocKey struct {
	slug  string
	isDir int8
}

func (state docPresetState) originalSlug(row APIDoc) string {
	if edit, ok := state.Edits[row.ID]; ok {
		return edit.OriginalSlug
	}
	return row.Slug
}

func (state *docPresetState) recordDeletion(row APIDoc) {
	if row.IsPreset != 1 {
		return
	}
	if state.Deleted == nil {
		state.Deleted = make(map[string]bool)
	}
	state.Deleted[state.originalSlug(row)] = true
	delete(state.Edits, row.ID)
}

// Older installs have no original-slug record. Only reuse an unrecognized
// alias when the original title or nonempty article body still matches.
func renamedLegacyPreset(byKey map[presetDocKey]APIDoc, doc APIDoc) (APIDoc, bool) {
	var match APIDoc
	for key, row := range byKey {
		if _, known := presetDisplayTitles[key.slug]; known || key.isDir != doc.IsDir {
			continue
		}
		if row.Title != doc.Title && (doc.Content == "" || row.Content != doc.Content) {
			continue
		}
		if match.ID != 0 {
			return APIDoc{}, false
		}
		match = row
	}
	if match.ID == 0 {
		return APIDoc{}, false
	}
	delete(byKey, presetDocKey{match.Slug, match.IsDir})
	return match, true
}

func (state *docPresetState) syncDoc(tx *gorm.DB, byKey map[presetDocKey]APIDoc, doc *APIDoc, bundled map[string]DocTranslationInput, force bool) error {
	doc.TranslationsJSON = encodeTranslations(bundled)
	row, ok := byKey[presetDocKey{doc.Slug, doc.IsDir}]
	if !ok && !state.Initialized {
		row, ok = renamedLegacyPreset(byKey, *doc)
	}
	if !ok {
		return tx.Create(doc).Error
	}
	doc.ID = row.ID
	updates := map[string]any{
		"title": doc.Title, "content": doc.Content, "sort_order": doc.SortOrder,
		"parent_id": doc.ParentID, "translations_json": doc.TranslationsJSON,
	}
	if force {
		updates["slug"] = doc.Slug
		updates["is_active"] = doc.IsActive
		updates["category_id"] = doc.CategoryID
		updates["default_expanded"] = doc.DefaultExpanded
	} else {
		if !state.Initialized {
			state.recordChanges(*doc, row, true)
		}
		edit := state.Edits[row.ID]
		if edit.Title {
			delete(updates, "title")
		}
		if edit.Content {
			delete(updates, "content")
		}
		if edit.Sort {
			delete(updates, "sort_order")
		}
		if edit.Parent {
			delete(updates, "parent_id")
		}
		translations := decodeTranslations(row.TranslationsJSON)
		for lang, tr := range bundled {
			if !edit.Languages[lang] {
				translations[lang] = tr
			}
		}
		updates["translations_json"] = encodeTranslations(translations)
	}
	return tx.Model(&APIDoc{}).Where("id = ?", row.ID).Updates(updates).Error
}
