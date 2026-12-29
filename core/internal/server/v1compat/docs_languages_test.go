package v1compat_test

import (
	"testing"

	"github.com/laiai/laiai-next/core/internal/server/v1compat"
)

func TestPublicDocLanguageFallback(t *testing.T) {
	ctx := t.Context()
	db := openCompatDB(t)
	doc, err := v1compat.CreateDoc(ctx, db, v1compat.DocMutationRequest{
		Title: "标题", Content: "正文", IsActive: 1,
		Translations: map[string]v1compat.DocTranslationInput{
			"en":    {Title: "Title", Content: "English"},
			"zh-TW": {Title: "標題"},
			"pt":    {Title: "Título", Content: "   "},
			"ja":    {Title: "見出し", Content: "日本語"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ lang, title, content string }{
		{"zh", "标题", "正文"},
		{"zh-TW", "標題", "正文"},
		{"zhTW", "標題", "正文"},
		{"en", "Title", "English"},
		{"es", "Title", "English"},
		{"pt", "Título", "English"},
		{"ja", "見出し", "日本語"},
		{"th", "Title", "English"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			tree, err := v1compat.ListDocTree(ctx, db, tc.lang, true)
			if err != nil {
				t.Fatal(err)
			}
			var title string
			for _, item := range tree {
				if item.ID == doc.ID {
					title = item.Title
				}
			}
			detail, err := v1compat.GetDocDetail(ctx, db, doc.ID, tc.lang, false, true)
			if err != nil {
				t.Fatal(err)
			}
			if title != tc.title || detail.Title != tc.title || detail.Content != tc.content || detail.Translations != nil {
				t.Fatalf("tree title %q, detail %+v", title, detail)
			}
		})
	}

	// Existing content-only translations must keep their body and inherit a title.
	if err := db.Model(doc).Update("translations_json", `{"ko":{"content":"한국어"},"en":{"title":"Title"}}`).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ lang, want string }{{"ko", "한국어"}, {"vi", "正文"}} {
		detail, err := v1compat.GetDocDetail(ctx, db, doc.ID, tc.lang, false, true)
		if err != nil || detail.Title != "Title" || detail.Content != tc.want {
			t.Fatalf("%s: detail %+v, error %v", tc.lang, detail, err)
		}
	}
	raw, err := v1compat.GetDocDetail(ctx, db, doc.ID, "", true, false)
	if err != nil || raw.Title != "标题" || raw.Content != "正文" || raw.Translations["ko"].Content != "한국어" {
		t.Fatalf("admin source changed: %+v, error %v", raw, err)
	}
}
