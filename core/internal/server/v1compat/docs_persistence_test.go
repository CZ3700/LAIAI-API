package v1compat_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/server/v1compat"
)

func TestClearDocsUntilExplicitRestore(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	tree, err := v1compat.ListDocTree(ctx, db, "zh", false)
	if err != nil || len(tree) != 9 {
		t.Fatalf("first read: %d roots, err=%v", len(tree), err)
	}
	if err := v1compat.ClearAllDocs(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, restart := range []bool{false, true} {
		if restart {
			v1compat.ResetPresetSyncMark(db)
		}
		tree, err = v1compat.ListDocTree(ctx, db, "zh", restart)
		if err != nil || len(tree) != 0 {
			t.Errorf("cleared library repopulated (restart=%t): %d roots, err=%v", restart, len(tree), err)
		}
	}

	manual, err := v1compat.CreateDoc(ctx, db, v1compat.DocMutationRequest{Title: "手写文档", IsActive: 1})
	if err != nil {
		t.Fatal(err)
	}
	v1compat.ResetPresetSyncMark(db)
	tree, err = v1compat.ListDocTree(ctx, db, "zh", false)
	if err != nil || len(tree) != 1 || tree[0].ID != manual.ID {
		t.Errorf("expected just the manual document, got %d roots, err=%v", len(tree), err)
	}
	if err := v1compat.EnsurePresetDocs(ctx, db, true); err != nil {
		t.Fatal(err)
	}
	v1compat.ResetPresetSyncMark(db)
	tree, err = v1compat.ListDocTree(ctx, db, "zh", true)
	if err != nil || len(tree) != 10 || tree[0].ID != manual.ID || tree[1].Slug != "quickstart" {
		t.Fatalf("explicit restore should keep the manual doc and restore all presets: %d roots, err=%v", len(tree), err)
	}
}

func TestEditedPresetSurvivesUntilExplicitRestore(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	tree, err := v1compat.ListDocTree(ctx, db, "zh", true)
	if err != nil || len(tree) == 0 || len(tree[0].Children) == 0 {
		t.Fatalf("load presets: %v", err)
	}
	dir, article := tree[0], tree[0].Children[0]
	for _, node := range []v1compat.DocTreeNode{dir, article} {
		_, err := v1compat.UpdateDoc(ctx, db, node.ID, v1compat.DocMutationRequest{
			Title: "自定义标题", Content: "站点正文", ParentID: node.ParentID,
			Slug: node.Slug, SortOrder: 137, IsActive: 1,
			Translations: map[string]v1compat.DocTranslationInput{"en": {Title: "Site title", Content: "Site copy"}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	v1compat.ResetPresetSyncMark(db)
	for _, node := range []v1compat.DocTreeNode{dir, article} {
		detail, err := v1compat.GetDocDetail(ctx, db, node.ID, "zh", true, false)
		if err != nil || detail.Title != "自定义标题" || detail.Content != "站点正文" || detail.SortOrder != 137 ||
			detail.Translations["en"].Title != "Site title" || detail.Translations["en"].Content != "Site copy" {
			t.Errorf("edited preset %s overwritten after restart, err=%v", node.Slug, err)
		}
	}
	if err := v1compat.EnsurePresetDocs(ctx, db, true); err != nil {
		t.Fatal(err)
	}
	for _, node := range []v1compat.DocTreeNode{dir, article} {
		detail, err := v1compat.GetDocDetail(ctx, db, node.ID, "zh", true, false)
		if err != nil || detail.Title != node.Title || detail.Content == "站点正文" || detail.SortOrder != node.SortOrder ||
			detail.Translations["en"].Title == "Site title" || detail.Translations["en"].Content == "Site copy" {
			t.Errorf("explicit restore did not reset preset %s, err=%v", node.Slug, err)
		}
	}
}

func TestRenamedPresetDoesNotDuplicate(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	tree, err := v1compat.ListDocTree(ctx, db, "zh", true)
	if err != nil || len(tree) == 0 || len(tree[0].Children) == 0 {
		t.Fatalf("load presets: %v", err)
	}
	node := tree[0].Children[0]
	for _, slug := range []string{"site-guide", "site-guide-latest"} {
		if _, err := v1compat.UpdateDoc(ctx, db, node.ID, v1compat.DocMutationRequest{
			Title: "自定义标题", Content: "站点正文", ParentID: node.ParentID, Slug: slug, SortOrder: node.SortOrder, IsActive: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, force := range []bool{false, true} {
		v1compat.ResetPresetSyncMark(db)
		if err := v1compat.EnsurePresetDocs(ctx, db, force); err != nil {
			t.Fatal(err)
		}
		slug := "site-guide-latest"
		if force {
			slug = node.Slug
		}
		detail, err := v1compat.GetDocDetail(ctx, db, node.ID, "zh", false, true)
		if err != nil || detail.Slug != slug {
			t.Errorf("want slug %s on same preset ID, err=%v", slug, err)
		}
		var count int64
		if err := db.Model(&v1compat.APIDoc{}).Where("is_preset = 1").Count(&count).Error; err != nil || count != 42 {
			t.Errorf("renaming a preset caused duplicates (force=%t): %d presets, err=%v", force, count, err)
		}
	}
}

func TestSavedBodyOnlyTranslationInheritsTitle(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	req := v1compat.DocMutationRequest{
		Title: "标题", Content: "正文", IsActive: 1,
		Translations: map[string]v1compat.DocTranslationInput{
			"en": {Title: "Title"},
			"ko": {Title: "   ", Content: "한국어"},
		},
	}
	doc, err := v1compat.CreateDoc(ctx, db, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Translations = map[string]v1compat.DocTranslationInput{"zh-TW": {Content: "繁體中文"}}
	if _, err := v1compat.UpdateDoc(ctx, db, doc.ID, req); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ lang, title, body string }{{"ko", "Title", "한국어"}, {"zh-TW", "标题", "繁體中文"}} {
		detail, err := v1compat.GetDocDetail(ctx, db, doc.ID, tc.lang, true, true)
		if err != nil || detail.Title != tc.title || detail.Content != tc.body || detail.Translations[tc.lang].Title != "" {
			t.Errorf("body-only translation in %s lost fallback: %+v, err=%v", tc.lang, detail, err)
		}
	}
}

func TestLegacyPresetsKeepSiteChangesAndUpgradeBundledEndpoints(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	tree, err := v1compat.ListDocTree(ctx, db, "zh", false)
	if err != nil || len(tree) == 0 || len(tree[0].Children) != 2 {
		t.Fatalf("load presets: %v", err)
	}
	custom, endpoints := tree[0].Children[0], tree[0].Children[1]
	if err := db.Model(&v1compat.APIDoc{}).Where("id = ?", custom.ID).Updates(map[string]any{
		"title": "旧站标题", "content": "旧站正文", "sort_order": 89,
		"translations_json": `{"en":{"title":"Old title","content":"Old copy"},"es":{"content":"Sitio"}}`,
	}).Error; err != nil {
		t.Fatal(err)
	}
	// Recreate the exact pre-upgrade endpoint overview in every bundled language.
	oldBody := func(body string, zh bool) string {
		var lines []string
		for _, line := range strings.Split(body, "\n") {
			if strings.Contains(line, "/v1/audio/translations") {
				continue
			}
			if strings.Contains(line, "/v1/audio/transcriptions") {
				if !zh {
					continue
				}
				line = "| 语音转写 (STT) | `/v1/audio/transcriptions` | `POST` | OpenAI 兼容 |"
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n")
	}
	row, err := v1compat.GetDocDetail(ctx, db, endpoints.ID, "zh", true, false)
	if err != nil {
		t.Fatal(err)
	}
	for lang, tr := range row.Translations {
		tr.Content = oldBody(tr.Content, false)
		row.Translations[lang] = tr
	}
	raw, err := json.Marshal(row.Translations)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&v1compat.APIDoc{}).Where("id = ?", endpoints.ID).Updates(map[string]any{
		"content": oldBody(row.Content, true), "translations_json": string(raw),
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("DELETE FROM ext_settings").Error; err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		v1compat.ResetPresetSyncMark(db)
		detail, err := v1compat.GetDocDetail(ctx, db, custom.ID, "zh", true, false)
		if err != nil || detail.Title != "旧站标题" || detail.Content != "旧站正文" || detail.SortOrder != 89 ||
			detail.Translations["en"].Content != "Old copy" || detail.Translations["es"].Content != "Sitio" || detail.Translations["ja"].Title == "" {
			t.Errorf("legacy content lost or missing locale not populated on startup %d, err=%v", i, err)
		}
		for _, lang := range []string{"zh", "en", "ja", "ko", "vi"} {
			detail, err := v1compat.GetDocDetail(ctx, db, endpoints.ID, lang, false, true)
			if err != nil || !strings.Contains(detail.Content, "/v1/audio/translations") {
				t.Errorf("legacy %s endpoints not upgraded on startup %d, err=%v", lang, i, err)
			}
		}
	}
}

func TestPresetChangesRollbackWithSyncState(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	tree, err := v1compat.ListDocTree(ctx, db, "zh", true)
	if err != nil || len(tree) == 0 {
		t.Fatalf("load presets: %v", err)
	}
	blockStateWrite := func() {
		t.Helper()
		if err := db.Exec("CREATE TRIGGER fail_state BEFORE UPDATE ON ext_settings BEGIN SELECT RAISE(ABORT, 'state unavailable'); END").Error; err != nil {
			t.Fatal(err)
		}
	}
	blockStateWrite()
	if _, err := v1compat.UpdateDoc(ctx, db, tree[0].ID, v1compat.DocMutationRequest{Title: "未保存"}); err == nil {
		t.Fatal("reported success when edit metadata could not be saved")
	}
	if err := v1compat.ClearAllDocs(ctx, db); err == nil {
		t.Fatal("reported success when clear metadata could not be saved")
	}
	detail, err := v1compat.GetDocDetail(ctx, db, tree[0].ID, "zh", false, true)
	if err != nil || detail.Title != tree[0].Title {
		t.Fatalf("failed clear or edit modified the library, err=%v", err)
	}
	if err := db.Exec("DROP TRIGGER fail_state").Error; err != nil {
		t.Fatal(err)
	}
	if err := v1compat.ClearAllDocs(ctx, db); err != nil {
		t.Fatal(err)
	}
	blockStateWrite()
	if err := v1compat.EnsurePresetDocs(ctx, db, true); err == nil {
		t.Fatal("reported success when restore metadata could not be saved")
	}
	v1compat.ResetPresetSyncMark(db)
	tree, err = v1compat.ListDocTree(ctx, db, "zh", false)
	if err != nil || len(tree) != 0 {
		t.Fatalf("failed restore modified the library, err=%v", err)
	}
}

func TestPresetKeepsMoveAndStillUpgradesUntouchedFields(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	tree, err := v1compat.ListDocTree(ctx, db, "zh", true)
	if err != nil || len(tree) < 2 || len(tree[0].Children) == 0 {
		t.Fatalf("load presets: %v", err)
	}
	node := tree[0].Children[0]
	doc, err := v1compat.GetDocDetail(ctx, db, node.ID, "zh", true, true)
	if err != nil {
		t.Fatal(err)
	}
	doc.Translations["en"] = v1compat.DocTranslationInput{Title: "Edited"}
	_, err = v1compat.UpdateDoc(ctx, db, doc.ID, v1compat.DocMutationRequest{
		Title: doc.Title, Slug: doc.Slug, Content: doc.Content, ParentID: &tree[1].ID,
		IsActive: 0, SortOrder: 456, Translations: doc.Translations,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&v1compat.APIDoc{}).Where("id = ?", doc.ID).Update("content", "outdated").Error; err != nil {
		t.Fatal(err)
	}
	v1compat.ResetPresetSyncMark(db)
	current, err := v1compat.GetDocDetail(ctx, db, node.ID, "zh", true, false)
	if err != nil || current.Content != doc.Content || current.SortOrder != 456 || current.Translations["en"].Title != "Edited" ||
		current.IsActive != 0 || current.ParentID == nil || *current.ParentID != tree[1].ID {
		t.Fatalf("startup did not distinguish moved and untouched fields, err=%v", err)
	}
}

func TestLegacyRenamedPresetsKeepIdentity(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	tree, err := v1compat.ListDocTree(ctx, db, "zh", false)
	if err != nil || len(tree) == 0 || len(tree[0].Children) == 0 {
		t.Fatalf("load presets: %v", err)
	}
	nodes := []v1compat.DocTreeNode{tree[0], tree[0].Children[0]}
	for _, node := range nodes {
		if err := db.Model(&v1compat.APIDoc{}).Where("id = ?", node.ID).Update("slug", "old-"+node.Slug).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("DELETE FROM ext_settings").Error; err != nil {
		t.Fatal(err)
	}
	for _, force := range []bool{false, false, true} {
		v1compat.ResetPresetSyncMark(db)
		if err := v1compat.EnsurePresetDocs(ctx, db, force); err != nil {
			t.Fatal(err)
		}
		for _, node := range nodes {
			want := "old-" + node.Slug
			if force {
				want = node.Slug
			}
			detail, err := v1compat.GetDocDetail(ctx, db, node.ID, "zh", true, true)
			if err != nil || detail.Slug != want {
				t.Errorf("expected legacy ID %d to have slug %s, err=%v", node.ID, want, err)
			}
		}
		var count int64
		if err := db.Model(&v1compat.APIDoc{}).Count(&count).Error; err != nil || count != 42 {
			t.Errorf("legacy preset duplicated (force=%t): %d presets, err=%v", force, count, err)
		}
	}
}

func TestDeletedPresetsStayDeletedUntilExplicitRestore(t *testing.T) {
	ctx, db := t.Context(), openCompatDB(t)
	tree, err := v1compat.ListDocTree(ctx, db, "zh", false)
	if err != nil || len(tree) < 2 || len(tree[0].Children) < 2 {
		t.Fatalf("load presets: %v", err)
	}
	article, dir := tree[0].Children[0], tree[1]
	manual, err := v1compat.CreateDoc(ctx, db, v1compat.DocMutationRequest{Title: "保留文章", IsActive: 1, ParentID: &dir.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v1compat.UpdateDoc(ctx, db, article.ID, v1compat.DocMutationRequest{
		Title: article.Title, Slug: "previous-alias", IsActive: 1, ParentID: article.ParentID,
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint64{article.ID, dir.ID} {
		if err := v1compat.DeleteDoc(ctx, db, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, force := range []bool{false, true} {
		v1compat.ResetPresetSyncMark(db)
		if err := v1compat.EnsurePresetDocs(ctx, db, force); err != nil {
			t.Fatal(err)
		}
		var count int64
		want := int64(0)
		if force {
			want = 2
		}
		if err := db.Model(&v1compat.APIDoc{}).Where("slug IN ?", []string{article.Slug, dir.Slug}).Count(&count).Error; err != nil || count != want {
			t.Errorf("expected %d of the deleted presets (force=%t), got %d, err=%v", want, force, count, err)
		}
		doc, err := v1compat.GetDocDetail(ctx, db, manual.ID, "zh", false, true)
		if err != nil || doc.ParentID != nil || doc.Title != "保留文章" {
			t.Fatalf("custom child lost after deleting preset directory, err=%v", err)
		}
	}
}
