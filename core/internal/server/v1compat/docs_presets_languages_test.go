package v1compat

import (
	"strings"
	"testing"
)

func TestReadOnlyPresetTranslations(t *testing.T) {
	localized := map[string]string{
		"auth-guide":        "Authorization: Bearer",
		"endpoints":         "/api/v3/responses",
		"chat-completions":  "/v1/chat/completions",
		"site-api-overview": "/api/v1/auth/login",
		"site-api-models":   "/v1beta/models",
	}
	for _, lang := range []string{"es", "pt", "th"} {
		t.Run(lang, func(t *testing.T) {
			for _, cat := range presetDocs {
				dir := APIDoc{Title: cat.Title, Slug: cat.Slug, IsPreset: 1, IsDir: 1}
				got := localizeDoc(dir, map[string]DocTranslationInput{"en": {Title: cat.Translations["en"]}}, lang)
				if got.Title == "" || got.Title != presetDisplayTitles[cat.Slug][lang] {
					t.Errorf("missing %s directory title", cat.Slug)
				}
				for _, art := range cat.Articles {
					doc := APIDoc{Title: art.Title, Content: art.Content, Slug: art.Slug, IsPreset: 1}
					got := localizeDoc(doc, art.Translations, lang)
					if got.Title == "" || got.Title != presetDisplayTitles[art.Slug][lang] {
						t.Errorf("missing %s article title", art.Slug)
					}
					en := art.Translations["en"]
					if marker := localized[art.Slug]; marker != "" {
						if !strings.Contains(got.Content, marker) || got.Content == en.Content || strings.Contains(got.Content, "{{domain}}") {
							t.Errorf("missing or invalid %s body", art.Slug)
						}
					} else if got.Content != en.Content || got.Content == "" {
						t.Errorf("missing English fallback for %s", art.Slug)
					}
					if _, ok := art.Translations[lang]; ok {
						t.Errorf("%s defaults entered the database seed", art.Slug)
					}
				}
			}
		})
	}
}

func TestPresetTranslationsRespectEditedFields(t *testing.T) {
	art := presetDocs[0].Articles[0]
	doc := APIDoc{Title: art.Title, Content: art.Content, Slug: art.Slug, IsPreset: 1}
	en := art.Translations["en"]
	custom := DocTranslationInput{Title: "Equipo", Content: "Guía interna"}
	tr := map[string]DocTranslationInput{"en": en, "es": custom}
	if got := localizeDoc(doc, tr, "es"); got != custom {
		t.Fatalf("changed an explicit translation")
	}
	tr["es"] = DocTranslationInput{Title: custom.Title}
	tr["en"] = DocTranslationInput{Title: en.Title, Content: "Updated by editor"}
	if got := localizeDoc(doc, tr, "es"); got.Title != custom.Title || got.Content != tr["en"].Content {
		t.Fatalf("changed a custom title or English body")
	}
	doc.IsPreset = 0
	if got := localizeDoc(doc, art.Translations, "pt"); got != en {
		t.Fatalf("matched a custom document by slug")
	}
	doc.IsPreset = 1
	doc.Content = "自定义正文"
	if got := localizeDoc(doc, nil, "th"); got.Content != doc.Content {
		t.Fatalf("changed a custom source")
	}
}

func TestAudioEndpointsDescribeTheUploadContract(t *testing.T) {
	for _, category := range presetDocs {
		for _, article := range category.Articles {
			if article.Slug != "endpoints" {
				continue
			}
			doc := APIDoc{Title: article.Title, Content: article.Content, Slug: article.Slug, IsPreset: 1}
			for _, lang := range []string{"zh", "zh-TW", "en", "es", "pt", "ja", "ko", "th", "vi"} {
				body := localizeDoc(doc, article.Translations, normalizeDocLang(lang)).Content
				for _, route := range []string{"/v1/audio/transcriptions", "/v1/audio/translations"} {
					if count := strings.Count(body, route); count != 1 {
						t.Errorf("%s has %d entries for %s, want exactly one", lang, count, route)
					}
					found := false
					for _, row := range strings.Split(body, "\n") {
						if strings.Contains(row, route) && strings.Contains(row, "POST") && strings.Contains(row, "multipart/form-data") {
							found = true
							break
						}
					}
					if !found {
						t.Errorf("%s has no upload row for %s", lang, route)
					}
				}
			}
			return
		}
	}
	t.Fatal("endpoints preset missing")
}
