package v1compat

import (
	"cmp"
	"context"
	"embed"
	"strings"
	"sync"

	"gorm.io/gorm"
)

//go:embed default_docs/zh/*.md default_docs/en/*.md default_docs/ja/*.md default_docs/ko/*.md default_docs/vi/*.md default_docs/es/*.md default_docs/pt/*.md default_docs/th/*.md
var defaultDocsFS embed.FS

type presetArticle struct {
	Slug         string
	Title        string
	SortOrder    int
	Content      string
	Translations map[string]DocTranslationInput
}

type presetCategory struct {
	Slug            string
	Title           string
	Translations    map[string]string
	SortOrder       int
	DefaultExpanded bool
	Articles        []presetArticle
}

func sanitizeDocMarkdown(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "TokensByte", "LAIAI")
	s = strings.ReplaceAll(s, "https://{{domain}}", "{{baseUrl}}")
	return s
}

func readEmbeddedDoc(lang, slug string) string {
	b, err := defaultDocsFS.ReadFile("default_docs/" + lang + "/" + slug + ".md")
	if err != nil {
		return ""
	}
	return sanitizeDocMarkdown(string(b))
}

func buildPresetArticle(slug, title string, titleTr map[string]string, sortOrder int, inlineZH string, appendCommonErrors bool) presetArticle {
	zh := strings.TrimSpace(inlineZH)
	if zh == "" {
		zh = readEmbeddedDoc("zh", slug)
	} else {
		zh = sanitizeDocMarkdown(zh)
	}
	if appendCommonErrors {
		if ce := readEmbeddedDoc("zh", "common-errors"); ce != "" {
			zh = strings.TrimRight(zh, "\n") + "\n\n" + ce
		}
	}

	trs := make(map[string]DocTranslationInput, len(titleTr))
	for _, lang := range []string{"en", "ja", "ko", "vi"} {
		content := readEmbeddedDoc(lang, slug)
		if content == "" {
			continue
		}
		if appendCommonErrors && (lang == "en" || slug == "gpt-image") {
			if ce := readEmbeddedDoc(lang, "common-errors"); ce != "" {
				content = strings.TrimRight(content, "\n") + "\n\n" + ce
			}
		}
		trTitle := strings.TrimSpace(titleTr[lang])
		if trTitle == "" {
			trTitle = strings.TrimSpace(titleTr["en"])
		}
		if trTitle == "" {
			trTitle = title
		}
		trs[lang] = DocTranslationInput{
			Title:   trTitle,
			Content: content,
		}
	}
	if _, hasEN := trs["en"]; !hasEN && strings.TrimSpace(titleTr["en"]) != "" {
		trs["en"] = DocTranslationInput{
			Title:   titleTr["en"],
			Content: zh,
		}
	}

	return presetArticle{
		Slug:         slug,
		Title:        title,
		SortOrder:    sortOrder,
		Content:      zh,
		Translations: trs,
	}
}

var presetDocs = []presetCategory{
	{
		Slug:  "quickstart",
		Title: "1.快速开始",
		Translations: map[string]string{
			"en": "1. Quickstart",
			"ja": "1. クイックスタート",
			"ko": "1. 빠른 시작",
			"vi": "1. Bắt đầu nhanh",
		},
		SortOrder:       10,
		DefaultExpanded: true,
		Articles: []presetArticle{
			buildPresetArticle("auth-guide", "快速开始与鉴权", map[string]string{
				"en": "Quickstart & Auth",
				"ja": "認証とクイックスタート",
				"ko": "인증 및 빠른 시작",
				"vi": "Xác thực & Bắt đầu",
			}, 10, zhAuthGuideMD, false),
			buildPresetArticle("endpoints", "接口端点", map[string]string{
				"en": "Available Endpoints Overview",
				"ja": "エンドポイント",
				"ko": "엔드포인트",
				"vi": "Điểm cuối (Endpoints)",
			}, 20, zhEndpointsMD, false),
		},
	},
	{
		Slug:  "examples",
		Title: "2.调用示例",
		Translations: map[string]string{
			"en": "2. Examples",
			"ja": "2. コード例",
			"ko": "2. 호출 예제",
			"vi": "2. Ví dụ",
		},
		SortOrder: 15,
		Articles: []presetArticle{
			buildPresetArticle("chat", "对话补全 (Chat)", map[string]string{"en": "Chat Completions (Chat)"}, 10, "", true),
			buildPresetArticle("chat-anthropic", "对话消息 (Anthropic)", map[string]string{"en": "Chat Messages (Anthropic)"}, 15, "", true),
			buildPresetArticle("gpt-image", "GPT 图像生成", map[string]string{
				"en": "GPT Image Generation",
				"ja": "GPT 画像生成",
				"ko": "GPT 이미지 생성",
				"vi": "Tạo ảnh GPT",
			}, 20, "", true),
			buildPresetArticle("google-image", "Gemini 图像生成", map[string]string{"en": "Gemini Image Generation"}, 30, "", true),
			buildPresetArticle("volc-image", "Seedream图像生成", map[string]string{"en": "Seedream Image Generation"}, 40, "", true),
			buildPresetArticle("volc-video", "Seedance视频生成", map[string]string{"en": "Seedance Video Generation"}, 50, "", true),
			buildPresetArticle("kling-image", "Kling图像生成", map[string]string{"en": "Kling Image Generation"}, 60, "", true),
			buildPresetArticle("kling-video", "Kling视频生成", map[string]string{"en": "Kling Video Generation"}, 70, "", true),
			buildPresetArticle("wan-image", "Qwen图片生成", map[string]string{"en": "Qwen Image Generation"}, 75, "", true),
			buildPresetArticle("wan-video", "WAN视频生成", map[string]string{"en": "WAN Video Generation"}, 76, "", true),
			buildPresetArticle("vidu-video", "Vidu视频生成", map[string]string{"en": "Vidu Video Generation"}, 85, "", true),
			buildPresetArticle("minimax-video", "MiniMax视频生成", map[string]string{"en": "MiniMax Video Generation"}, 90, "", true),
		},
	},
	{
		Slug:  "openai",
		Title: "3.OpenAI 协议",
		Translations: map[string]string{
			"en": "3. OpenAI Compatible",
			"ja": "3. OpenAI 互換",
			"ko": "3. OpenAI 호환",
			"vi": "3. Chuẩn OpenAI",
		},
		SortOrder: 30,
		Articles: []presetArticle{
			buildPresetArticle("chat-completions", "对话与响应 (Chat)", map[string]string{
				"en": "Chat & Responses",
				"ja": "チャットと応答",
				"ko": "채팅 및 응답",
				"vi": "Chat & Phản hồi",
			}, 10, zhChatCompletionsMD, false),
			buildPresetArticle("images", "图像生成与编辑", map[string]string{
				"en": "Images",
				"ja": "画像生成・編集",
				"ko": "이미지 생성 및 편집",
				"vi": "Tạo & Sửa ảnh",
			}, 20, zhImagesMD, false),
			buildPresetArticle("video", "视频生成 (Video)", map[string]string{
				"en": "Video Generation",
				"ja": "動画生成 (Video)",
				"ko": "비디오 생성",
				"vi": "Tạo video",
			}, 30, zhVideoMD, false),
			buildPresetArticle("text-to-speech", "语音合成 (TTS)", map[string]string{
				"en": "Audio & TTS",
				"ja": "音声合成 (TTS)",
				"ko": "음성 합성 (TTS)",
				"vi": "Giọng nói (TTS)",
			}, 40, zhTextToSpeechMD, false),
		},
	},
	{
		Slug:  "volcengine-ark",
		Title: "4.火山方舟",
		Translations: map[string]string{
			"en": "4. Volcengine Ark",
			"ja": "4. Volcengine Ark",
			"ko": "4. Volcengine Ark",
			"vi": "4. Volcengine Ark",
		},
		SortOrder: 40,
		Articles: []presetArticle{
			buildPresetArticle("volcengine-api", "火山方舟原生接口", map[string]string{
				"en": "Ark Native API",
				"ja": "Ark ネイティブ API",
				"ko": "Ark 네이티브 API",
				"vi": "API gốc Ark",
			}, 10, "", false),
			buildPresetArticle("volcengine-mediakit", "火山 MediaKit", map[string]string{
				"en": "Volcengine MediaKit",
				"ja": "Volcengine MediaKit",
				"ko": "Volcengine MediaKit",
				"vi": "Volcengine MediaKit",
			}, 20, "", false),
		},
	},
	{
		Slug:  "ali-kling",
		Title: "5.厂商原生接口",
		Translations: map[string]string{
			"en": "5. Native APIs",
			"ja": "5. ネイティブ API",
			"ko": "5. 네이티브 API",
			"vi": "5. API gốc hãng",
		},
		SortOrder: 50,
		Articles: []presetArticle{
			buildPresetArticle("ali-dashscope", "阿里百炼 (DashScope)", map[string]string{
				"en": "Alibaba DashScope",
				"ja": "Alibaba DashScope",
				"ko": "Alibaba DashScope",
				"vi": "Alibaba DashScope",
			}, 10, zhAliDashscopeMD, false),
			buildPresetArticle("kling-ai", "可灵 AI (Kling)", map[string]string{
				"en": "Kling AI",
				"ja": "Kling AI",
				"ko": "Kling AI",
				"vi": "Kling AI",
			}, 20, zhKlingAIMD, false),
			buildPresetArticle("minimax-native", "MiniMax 原生接口", map[string]string{
				"en": "MiniMax Native",
			}, 30, zhMiniMaxNativeMD, false),
			buildPresetArticle("vidu-native", "Vidu 原生接口", map[string]string{
				"en": "Vidu Native",
			}, 40, "", false),
		},
	},
	{
		Slug:  "google-anthropic",
		Title: "6.Google & Anthropic",
		Translations: map[string]string{
			"en": "6. Google & Anthropic",
			"ja": "6. Google & Anthropic",
			"ko": "6. Google & Anthropic",
			"vi": "6. Google & Anthropic",
		},
		SortOrder: 60,
		Articles: []presetArticle{
			buildPresetArticle("google-gemini", "Google Gemini", map[string]string{
				"en": "Google Gemini",
				"ja": "Google Gemini",
				"ko": "Google Gemini",
				"vi": "Google Gemini",
			}, 10, zhGoogleGeminiMD, false),
			buildPresetArticle("anthropic-claude", "Anthropic Claude", map[string]string{
				"en": "Anthropic Claude",
				"ja": "Anthropic Claude",
				"ko": "Anthropic Claude",
				"vi": "Anthropic Claude",
			}, 20, zhAnthropicClaudeMD, false),
		},
	},
	{
		Slug:  "errors",
		Title: "7.错误码",
		Translations: map[string]string{
			"en": "7. Error Codes",
			"ja": "7. エラーコード",
			"ko": "7. 오류 코드",
			"vi": "7. Mã lỗi",
		},
		SortOrder: 70,
		Articles: []presetArticle{
			buildPresetArticle("error-codes", "网关错误码", map[string]string{
				"en": "Gateway Error Codes",
				"ja": "ゲートウェイエラー",
				"ko": "게이트웨이 오류 코드",
				"vi": "Mã lỗi Gateway",
			}, 10, "", false),
		},
	},
	{
		Slug:  "site-api",
		Title: "8.平台 API",
		Translations: map[string]string{
			"en": "8. Platform API",
			"ja": "8. プラットフォーム API",
			"ko": "8. 플랫폼 API",
			"vi": "8. API nền tảng",
		},
		SortOrder: 80,
		Articles: []presetArticle{
			buildPresetArticle("site-api-overview", "概述与认证", map[string]string{
				"en": "Overview & Auth",
				"ja": "概要と認証",
				"ko": "개요 및 인증",
				"vi": "Tổng quan & Xác thực",
			}, 10, zhSiteAPIOverviewMD, false),
			buildPresetArticle("site-api-user", "账户与钱包", map[string]string{
				"en": "Account & Wallet",
				"ja": "アカウントとウォレット",
				"ko": "계정 및 지갑",
				"vi": "Tài khoản & Ví",
			}, 20, zhSiteAPIUserMD, false),
			buildPresetArticle("site-api-tokens-logs", "令牌与日志", map[string]string{
				"en": "Tokens & Logs",
				"ja": "トークンとログ",
				"ko": "토큰 및 로그",
				"vi": "Token & Nhật ký",
			}, 30, zhSiteAPITokensLogsMD, false),
			buildPresetArticle("site-api-models", "模型列表查询", map[string]string{
				"en": "Models List",
				"ja": "モデル一覧照会",
				"ko": "모델 목록 조회",
				"vi": "Danh sách Mô hình",
			}, 40, zhSiteAPIModelsMD, false),
		},
	},
	{
		Slug:  "best-practices",
		Title: "9.最佳实践",
		Translations: map[string]string{
			"en": "9. Best Practices",
			"ja": "9. ベストプラクティス",
			"ko": "9. 모범 사례",
			"vi": "9. Thực hành tốt nhất",
		},
		SortOrder: 90,
		Articles: []presetArticle{
			buildPresetArticle("codex-claude-guide", "Codex与Claude Code", map[string]string{
				"en": "Codex & Claude Code",
				"ja": "Codex & Claude Code",
				"ko": "Codex & Claude Code",
				"vi": "Codex & Claude Code",
			}, 10, "", false),
			buildPresetArticle("workbuddy-guide", "WorkBuddy 接入指南", map[string]string{
				"en": "WorkBuddy Integration Guide",
				"ja": "WorkBuddy 連携ガイド",
				"ko": "WorkBuddy 연동 가이드",
				"vi": "Hướng dẫn tích hợp WorkBuddy",
			}, 20, "", false),
		},
	},
}

// These translations are read-only. Keeping them out of presetDocs prevents
// language selection from changing the database or the admin translation form.
var presetDisplayTitles = map[string]map[string]string{
	"quickstart":           {"es": "1. Primeros pasos", "pt": "1. Primeiros passos", "th": "1. เริ่มต้นใช้งาน"},
	"auth-guide":           {"es": "Primeros pasos y autenticación", "pt": "Primeiros passos e autenticação", "th": "เริ่มต้นใช้งานและยืนยันตัวตน"},
	"endpoints":            {"es": "Lista de endpoints", "pt": "Lista de endpoints", "th": "รายการปลายทาง API"},
	"examples":             {"es": "2. Ejemplos de uso", "pt": "2. Exemplos de uso", "th": "2. ตัวอย่างการเรียกใช้"},
	"chat":                 {"es": "Conversación con Chat Completions", "pt": "Conversa com Chat Completions", "th": "การสนทนาด้วย Chat Completions"},
	"chat-anthropic":       {"es": "Mensajes de chat (Anthropic)", "pt": "Mensagens de chat (Anthropic)", "th": "ข้อความสนทนา (Anthropic)"},
	"gpt-image":            {"es": "Generación de imágenes con GPT", "pt": "Geração de imagens com GPT", "th": "สร้างภาพด้วย GPT"},
	"google-image":         {"es": "Generación de imágenes con Gemini", "pt": "Geração de imagens com Gemini", "th": "สร้างภาพด้วย Gemini"},
	"volc-image":           {"es": "Generación de imágenes con Seedream", "pt": "Geração de imagens com Seedream", "th": "สร้างภาพด้วย Seedream"},
	"volc-video":           {"es": "Generación de vídeo con Seedance", "pt": "Geração de vídeo com Seedance", "th": "สร้างวิดีโอด้วย Seedance"},
	"kling-image":          {"es": "Generación de imágenes con Kling", "pt": "Geração de imagens com Kling", "th": "สร้างภาพด้วย Kling"},
	"kling-video":          {"es": "Generación de vídeo con Kling", "pt": "Geração de vídeo com Kling", "th": "สร้างวิดีโอด้วย Kling"},
	"wan-image":            {"es": "Generación de imágenes con Qwen", "pt": "Geração de imagens com Qwen", "th": "สร้างภาพด้วย Qwen"},
	"wan-video":            {"es": "Generación de vídeo con Wan", "pt": "Geração de vídeo com Wan", "th": "สร้างวิดีโอด้วย Wan"},
	"vidu-video":           {"es": "Generación de vídeo con Vidu", "pt": "Geração de vídeo com Vidu", "th": "สร้างวิดีโอด้วย Vidu"},
	"minimax-video":        {"es": "Generación de vídeo con MiniMax", "pt": "Geração de vídeo com MiniMax", "th": "สร้างวิดีโอด้วย MiniMax"},
	"openai":               {"es": "3. Compatibilidad con OpenAI", "pt": "3. Compatibilidade com a OpenAI", "th": "3. API ที่เข้ากันได้กับ OpenAI"},
	"chat-completions":     {"es": "Chat y respuestas", "pt": "Chat e respostas", "th": "การสนทนาและการตอบกลับ"},
	"images":               {"es": "Generación y edición de imágenes", "pt": "Geração e edição de imagens", "th": "สร้างและแก้ไขภาพ"},
	"video":                {"es": "Generación de vídeo", "pt": "Geração de vídeo", "th": "สร้างวิดีโอ"},
	"text-to-speech":       {"es": "Síntesis de voz (TTS)", "pt": "Síntese de voz (TTS)", "th": "แปลงข้อความเป็นเสียงพูด (TTS)"},
	"volcengine-ark":       {"es": "4. Volcengine Ark", "pt": "4. Volcengine Ark", "th": "4. Volcengine Ark"},
	"volcengine-api":       {"es": "API nativa de Ark", "pt": "API nativa do Ark", "th": "API ดั้งเดิมของ Ark"},
	"volcengine-mediakit":  {"es": "Volcengine MediaKit", "pt": "Volcengine MediaKit", "th": "Volcengine MediaKit"},
	"ali-kling":            {"es": "5. API nativas de los proveedores", "pt": "5. APIs nativas dos provedores", "th": "5. API ดั้งเดิมของผู้ให้บริการ"},
	"ali-dashscope":        {"es": "Alibaba DashScope", "pt": "Alibaba DashScope", "th": "Alibaba DashScope"},
	"kling-ai":             {"es": "Kling AI", "pt": "Kling AI", "th": "Kling AI"},
	"minimax-native":       {"es": "API nativa de MiniMax", "pt": "API nativa do MiniMax", "th": "API ดั้งเดิมของ MiniMax"},
	"vidu-native":          {"es": "API nativa de Vidu", "pt": "API nativa do Vidu", "th": "API ดั้งเดิมของ Vidu"},
	"google-anthropic":     {"es": "6. Google y Anthropic", "pt": "6. Google e Anthropic", "th": "6. Google และ Anthropic"},
	"google-gemini":        {"es": "Google Gemini", "pt": "Google Gemini", "th": "Google Gemini"},
	"anthropic-claude":     {"es": "Anthropic Claude", "pt": "Anthropic Claude", "th": "Anthropic Claude"},
	"errors":               {"es": "7. Códigos de error", "pt": "7. Códigos de erro", "th": "7. รหัสข้อผิดพลาด"},
	"error-codes":          {"es": "Códigos de error de la puerta de enlace", "pt": "Códigos de erro do gateway", "th": "รหัสข้อผิดพลาดของเกตเวย์"},
	"site-api":             {"es": "8. API de la plataforma", "pt": "8. API da plataforma", "th": "8. API ของแพลตฟอร์ม"},
	"site-api-overview":    {"es": "Introducción y autenticación", "pt": "Visão geral e autenticação", "th": "ภาพรวมและการยืนยันตัวตน"},
	"site-api-user":        {"es": "Cuenta y monedero", "pt": "Conta e carteira", "th": "บัญชีและกระเป๋าเงิน"},
	"site-api-tokens-logs": {"es": "Tokens y registros", "pt": "Tokens e registros", "th": "โทเคนและบันทึกการใช้งาน"},
	"site-api-models":      {"es": "Lista de modelos", "pt": "Lista de modelos", "th": "รายการโมเดล"},
	"best-practices":       {"es": "9. Buenas prácticas", "pt": "9. Boas práticas", "th": "9. แนวทางปฏิบัติที่แนะนำ"},
	"codex-claude-guide":   {"es": "Codex y Claude Code", "pt": "Codex e Claude Code", "th": "Codex และ Claude Code"},
	"workbuddy-guide":      {"es": "Guía de integración de WorkBuddy", "pt": "Guia de integração do WorkBuddy", "th": "คู่มือการเชื่อมต่อ WorkBuddy"},
}

func presetDisplayTranslation(doc APIDoc, english DocTranslationInput, lang string) DocTranslationInput {
	if doc.IsPreset != 1 {
		return DocTranslationInput{}
	}
	title := presetDisplayTitles[doc.Slug][lang]
	if title == "" {
		return DocTranslationInput{}
	}
	// Only offer built-in copy for an unedited source. A customized English
	// or Chinese field should remain the fallback for its translated field.
	for _, cat := range presetDocs {
		if doc.IsDir == 1 {
			if cat.Slug == doc.Slug && doc.Title == cat.Title && (english.Title == "" || english.Title == cat.Translations["en"]) {
				return DocTranslationInput{Title: title}
			}
			continue
		}
		for _, art := range cat.Articles {
			if art.Slug != doc.Slug {
				continue
			}
			var result DocTranslationInput
			en := art.Translations["en"]
			if doc.Title == art.Title && (english.Title == "" || english.Title == en.Title) {
				result.Title = title
			}
			if doc.Content == art.Content && (english.Content == "" || english.Content == en.Content) {
				result.Content = readEmbeddedDoc(lang, doc.Slug)
			}
			return result
		}
	}
	return DocTranslationInput{}
}

func expectedPresetDocCount() int64 {
	var n int64
	for _, cat := range presetDocs {
		n++
		n += int64(len(cat.Articles))
	}
	return n
}

var (
	seedDocsMu      sync.Mutex
	syncedPresetDBs sync.Map // *sql.DB -> struct{}
)

// ResetPresetSyncMark 仅清除进程内缓存，数据库中保存的清空和编辑记录仍然有效。
func ResetPresetSyncMark(db *gorm.DB) {
	if db == nil {
		return
	}
	if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
		syncedPresetDBs.Delete(sqlDB)
	}
}

// EnsurePresetDocs 首次读取时升级未修改的预设，只有显式恢复才重置管理员的改动。
func EnsurePresetDocs(ctx context.Context, db *gorm.DB, forceReset bool) error {
	if db == nil {
		return nil
	}
	seedDocsMu.Lock()
	defer seedDocsMu.Unlock()

	var sqlDBKey any
	if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
		sqlDBKey = sqlDB
	}

	if !forceReset && sqlDBKey != nil {
		if _, ok := syncedPresetDBs.Load(sqlDBKey); ok {
			return nil
		}
	}

	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		state, err := lockDocPresetState(tx)
		if err != nil || (state.Cleared && !forceReset) {
			return err
		}
		var stored []APIDoc
		if err := tx.Where("is_preset = 1").Order("id ASC").Find(&stored).Error; err != nil {
			return err
		}
		if len(stored) == 0 && !forceReset {
			var total int64
			if err := tx.Model(&APIDoc{}).Count(&total).Error; err != nil {
				return err
			}
			// Existing libraries containing only manually created documents stay that way.
			if total > 0 {
				return nil
			}
		}

		// Use the original slug after a rename, so neither startup nor an
		// explicit restore creates a second copy under a different ID.
		byKey := make(map[presetDocKey]APIDoc, len(stored))
		for _, row := range stored {
			key := presetDocKey{state.originalSlug(row), row.IsDir}
			if _, ok := byKey[key]; !ok {
				byKey[key] = row
			}
		}
		for _, cat := range presetDocs {
			if !forceReset && state.Deleted[cat.Slug] {
				continue
			}
			dirTr := make(map[string]DocTranslationInput, len(cat.Translations))
			for lang, title := range cat.Translations {
				dirTr[lang] = DocTranslationInput{Title: title}
			}
			dir := APIDoc{
				Title: cat.Title, Slug: cat.Slug, IsDir: 1, SortOrder: cat.SortOrder,
				IsActive: 1, IsPreset: 1, DefaultExpanded: b2i8(cat.DefaultExpanded),
			}
			if err := state.syncDoc(tx, byKey, &dir, dirTr, forceReset); err != nil {
				return err
			}
			for _, art := range cat.Articles {
				if !forceReset && state.Deleted[art.Slug] {
					continue
				}
				doc := APIDoc{
					ParentID: &dir.ID, Title: art.Title, Slug: art.Slug,
					Content: cmp.Or(art.Content, art.Title), SortOrder: art.SortOrder,
					IsActive: 1, IsPreset: 1,
				}
				if err := state.syncDoc(tx, byKey, &doc, art.Translations, forceReset); err != nil {
					return err
				}
			}
		}
		if forceReset {
			state = docPresetState{}
		}
		state.Initialized = true
		return state.save(tx)
	})
	if err != nil {
		return err
	}
	if sqlDBKey != nil {
		syncedPresetDBs.Store(sqlDBKey, struct{}{})
	}
	return nil
}

func b2i8(v bool) int8 {
	if v {
		return 1
	}
	return 0
}

const zhAuthGuideMD = `# 快速开始 与 接口鉴权说明

欢迎使用统一 API 网关。使用下方 Base URL 与 API 密钥即可调用模型。

### 1. 基础调用地址 (Base URL)
统一的 API 基准请求地址为：
` + "```bash\n{{baseUrl}}\n```" + `
如果您在本地进行调试或私有部署，可使用系统分配的对应端口地址。

### 2. 安全鉴权方式
网关在所有 API 接口中均提供了严格的权限检查，您可以通过以下任一方式在请求中附带您的「API 密钥 (Token)」：

1. **标准 Authorization 请求头 (推荐)**
   在 HTTP 请求头部中，添加标准 Bearer 令牌：
   ` + "```http\nAuthorization: Bearer sk-your_token_string_here\n```" + `
   *(Vidu 等协议亦兼容 ` + "`Authorization: Token sk-your_token_string_here`" + `)*

2. **Anthropic / 兼容 API Key 请求头**
   若使用 Anthropic Claude SDK 或部分多协议客户端，可通过请求头传递：
   ` + "```http\nx-api-key: sk-your_token_string_here\n```" + `

3. **Google 协议兼容请求头**
   若您的客户端程序采用 Google 原生协议，可使用官方的 API Key 请求头：
   ` + "```http\nX-Goog-Api-Key: sk-your_token_string_here\n```" + `

4. **URL 参数透传**
   在部分仅支持 GET/POST 简单请求或受限的环境下，您也可以直接将密钥附在 URL 查询参数中：
   ` + "```bash\n{{baseUrl}}/v1/chat/completions?key=sk-your_token_string_here\n```" + `

> [!IMPORTANT]
> API 密钥 (Token) 是您账户的消费凭证，请妥善保管，切勿在公开的客户端（如前端 HTML/JS）中明文硬编码密钥。建议通过后端服务转发或配置环境变量保存。`

const zhEndpointsMD = `# 开放端点一览表

使用本平台 API 密钥即可调用以下端点：

### 1. OpenAI 协议路由
| 端点名称 | 路径 (Path) | 请求方式 | 协议类型 |
| :--- | :--- | :--- | :--- |
| OpenAI 聊天对话 | ` + "`/v1/chat/completions`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| Responses | ` + "`/v1/responses`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| 向量化 (Embeddings) | ` + "`/v1/embeddings`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| 重排序 (Rerank) | ` + "`/v1/rerank`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| 图像生成 (Text2Image) | ` + "`/v1/images/generations`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| 图像编辑 (Image Edit) | ` + "`/v1/images/edits`" + ` · ` + "`/v1/images/variations`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| 异步视频任务提交 | ` + "`/v1/video/generations`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| 异步视频任务状态查询 | ` + "`/v1/video/generations/{task_id}`" + ` | ` + "`GET`" + ` | OpenAI 兼容 |
| 异步视频任务取消 | ` + "`/v1/video/generations/{task_id}`" + ` | ` + "`DELETE`" + ` | OpenAI 兼容 |
| 文本语音合成 (Text-to-Speech) | ` + "`/v1/audio/speech`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| 语音转文字 (` + "`multipart/form-data`" + `, ` + "`file`" + ` + ` + "`model`" + `) | ` + "`/v1/audio/transcriptions`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| 语音翻译为英文 (` + "`multipart/form-data`" + `, ` + "`file`" + ` + ` + "`model`" + `) | ` + "`/v1/audio/translations`" + ` | ` + "`POST`" + ` | OpenAI 兼容 |
| 令牌可用额度查询 | ` + "`/v1/balance`" + ` | ` + "`GET`" + ` | 账户信息 |
| 账户总余额查询 | ` + "`/v1/user/balance`" + ` | ` + "`GET`" + ` | 账户信息 |
| 可用模型列表 | ` + "`/v1/models`" + ` · ` + "`/v1beta/models`" + ` | ` + "`GET`" + ` | 账户信息 |

### 2. 火山引擎(方舟) (Volcengine) 路由
| 端点名称 | 路径 (Path) | 请求方式 | 协议类型 |
| :--- | :--- | :--- | :--- |
| 聊天对话 (OpenAI 兼容) | ` + "`/api/v3/chat/completions`" + ` | ` + "`POST`" + ` | 火山引擎(方舟) |
| 原生响应 (Responses) | ` + "`/api/v3/responses`" + ` | ` + "`POST`" + ` | 火山引擎(方舟) |
| 多模态向量化 (Multimodal Embeddings) | ` + "`/api/v3/embeddings/multimodal`" + ` | ` + "`POST`" + ` | 火山引擎(方舟) |
| 图像生成 (Generations) | ` + "`/api/v3/images/generations`" + ` | ` + "`POST`" + ` | 火山引擎(方舟) |
| 异步视频任务提交 | ` + "`/api/v3/contents/generations/tasks`" + ` | ` + "`POST`" + ` | 火山引擎(方舟) |
| 异步视频任务查询 / 列表 | ` + "`/api/v3/contents/generations/tasks/{task_id}`" + ` · ` + "`/api/v3/contents/generations/tasks`" + ` | ` + "`GET`" + ` | 火山引擎(方舟) |
| 异步视频任务取消 | ` + "`/api/v3/contents/generations/tasks/{task_id}`" + ` | ` + "`DELETE`" + ` | 火山引擎(方舟) |
| 语音合成 (SSE 文本流) | ` + "`/api/v3/tts/unidirectional/sse`" + ` | ` + "`POST`" + ` | 火山引擎(方舟) |
| 语音合成 (Chunked 二进制) | ` + "`/api/v3/tts/unidirectional`" + ` | ` + "`POST`" + ` | 火山引擎(方舟) |
| 视频画质增强 (标准/专业) | ` + "`/api/v1/tools/enhance-video`" + ` | ` + "`POST`" + ` | 火山 MediaKit |
| 视频画质增强 (极速版) | ` + "`/api/v1/tools/enhance-video-fast`" + ` | ` + "`POST`" + ` | 火山 MediaKit |
| 视频画质增强 (大模型版) | ` + "`/api/v1/tools/enhance-video-generative`" + ` | ` + "`POST`" + ` | 火山 MediaKit |
| 视频字幕擦除 | ` + "`/api/v1/tools/erase-video-subtitle`" + ` · ` + "`/api/v1/tools/erase-video-subtitle-pro`" + ` | ` + "`POST`" + ` | 火山 MediaKit |
| 图像增强 / 背景移除 (同步) | ` + "`/api/v1/tools-sync/enhance-image`" + ` · ` + "`/api/v1/tools-sync/remove-image-background`" + ` | ` + "`POST`" + ` | 火山 MediaKit |
| 媒体任务状态查询 | ` + "`/api/v1/tasks/{task_id}`" + ` | ` + "`GET`" + ` | 火山 MediaKit |

### 3. 其他厂商原生路由
| 厂商名称 | 端点名称 | 路径 (Path) | 请求方式 |
| :--- | :--- | :--- | :--- |
| 阿里百炼 | 万相视频生成 (提交) | ` + "`/api/v1/services/aigc/video-generation/video-synthesis`" + ` | ` + "`POST`" + ` |
| 阿里百炼 | 万相生图任务 (提交) | ` + "`/api/v1/services/aigc/multimodal-generation/generation`" + ` | ` + "`POST`" + ` |
| 阿里百炼 | 异步任务查询 (通用) | ` + "`/api/v1/tasks/{task_id}`" + ` | ` + "`GET`" + ` |
| 阿里百炼 | 文本向量化 | ` + "`/compatible-mode/v1/embeddings`" + ` | ` + "`POST`" + ` |
| 阿里百炼 | 文档重排序 (Rerank) | ` + "`/compatible-api/v1/reranks`" + ` · ` + "`/api/v1/services/rerank/text-rerank/text-rerank`" + ` | ` + "`POST`" + ` |
| 可灵 AI | 文生视频 (官方原生) | ` + "`/text-to-video/{model_id}`" + ` | ` + "`POST`" + ` |
| 可灵 AI | 图生视频 (官方原生) | ` + "`/image-to-video/{model_id}`" + ` | ` + "`POST`" + ` |
| 可灵 AI | Omni 视频 (官方原生) | ` + "`/omni-video/{model_id}`" + ` | ` + "`POST`" + ` |
| 可灵 AI | 视频任务状态查询 (官方原生) | ` + "`/tasks`" + ` | ` + "`GET`" + ` |
| 可灵 AI | 生图与图像任务查询 (官方原生) | ` + "`/v1/images/omni-image`" + ` · ` + "`/v1/images/multi-image2image`" + ` · ` + "`/v1/images/{endpoint}/{task_id}`" + ` | ` + "`POST`/`GET`" + ` |
| Google | Gemini 内容生成 (官方原生) | ` + "`/v1/models/{model}:generateContent`" + ` | ` + "`POST`" + ` |
| Google | Gemini 流式生成 (官方原生) | ` + "`/v1/models/{model}:streamGenerateContent`" + ` | ` + "`POST`" + ` |
| Google | Gemini 内容生成 (v1beta) | ` + "`/v1beta/models/{model}:generateContent`" + ` | ` + "`POST`" + ` |
| Google | Gemini 流式生成 (v1beta) | ` + "`/v1beta/models/{model}:streamGenerateContent`" + ` | ` + "`POST`" + ` |
| Google | Gemini Interactions 交互 (官方原生) | ` + "`/v1/interactions`" + ` | ` + "`POST`" + ` |
| Google | Gemini Interactions 交互 (v1beta) | ` + "`/v1beta/interactions`" + ` | ` + "`POST`" + ` |
| Anthropic | Claude 原生消息 | ` + "`/v1/messages`" + ` · ` + "`/api/compatible/v1/messages`" + ` | ` + "`POST`" + ` |
| MiniMax | Anthropic 兼容 Messages | ` + "`/anthropic/v1/messages`" + ` | ` + "`POST`" + ` |
| MiniMax | 视频生成 / 状态查询 | ` + "`/v2/video_generation`" + ` · ` + "`/v2/query/video_generation/{task_id}`" + ` | ` + "`POST`/`GET`" + ` |
| Vidu | 文生视频 (官方原生) | ` + "`/ent/v2/text2video`" + ` | ` + "`POST`" + ` |
| Vidu | 图生视频 (官方原生) | ` + "`/ent/v2/img2video`" + ` | ` + "`POST`" + ` |
| Vidu | 首尾帧生视频 (官方原生) | ` + "`/ent/v2/start-end2video`" + ` | ` + "`POST`" + ` |
| Vidu | 参考生视频 (官方原生) | ` + "`/ent/v2/reference2video`" + ` | ` + "`POST`" + ` |
| Vidu | 任务状态查询 (官方原生) | ` + "`/ent/v2/tasks/{task_id}/creations`" + ` | ` + "`GET`" + ` |`

const zhChatCompletionsMD = `# 聊天与响应接口

OpenAI 兼容聊天接口。按下方示例接入即可。

### 1. 聊天对话接口 (Chat Completions)
* **路径**: ` + "`/v1/chat/completions`" + `
* **请求方式**: ` + "`POST`" + `

#### 核心请求参数说明
| 参数名 | 类型 | 必填 | 说明 |
| :--- | :--- | :--- | :--- |
| ` + "`model`" + ` | ` + "`string`" + ` | 是 | 目标模型名称，例如 ` + "`gpt-4o`" + `, ` + "`claude-3-5-sonnet-20241022`" + `, ` + "`gemini-1.5-pro`" + ` |
| ` + "`messages`" + ` | ` + "`array`" + ` | 是 | 历史对话消息数组，如 ` + "`[{\"role\": \"user\", \"content\": \"你好\"}]`" + ` |
| ` + "`stream`" + ` | ` + "`boolean`" + ` | 否 | 是否以 SSE 事件流（流式逐字返回）方式返回（默认 ` + "`false`" + `） |
| ` + "`temperature`" + ` | ` + "`number`" + ` | 否 | 采样温度 (0~2)，数值越高随机性越强，建议 ` + "`0.7`" + ` ~ ` + "`1.0`" + ` |
| ` + "`max_tokens`" + ` | ` + "`integer`" + ` | 否 | 模型最大生成 Token 数量限制 |
| ` + "`tools`" + ` | ` + "`array`" + ` | 否 | 模型可调用的工具（Function Calling）列表 |

#### 终端调用示例 (Curl)
` + "```bash\ncurl -X POST {{baseUrl}}/v1/chat/completions \\\n  -H \"Authorization: Bearer sk-your_token\" \\\n  -H \"Content-Type: application/json\" \\\n  -d '{\n    \"model\": \"gpt-4o\",\n    \"messages\": [\n      {\"role\": \"system\", \"content\": \"You are a helpful assistant.\"},\n      {\"role\": \"user\", \"content\": \"请解释什么是量子纠缠。\"}\n    ],\n    \"stream\": false\n  }'\n```" + `

### 2. Responses 接口
* **路径**: ` + "`/v1/responses`" + `
* **请求方式**: ` + "`POST`" + `

> [!NOTE]
> 若客户端已使用 Responses 请求体格式，可调用 ` + "`/v1/responses`" + `。计费、配额与用量日志仍生效。

#### 请求示例
` + "```json\n{\n  \"model\": \"gpt-4o\",\n  \"input\": [\n    {\"role\": \"user\", \"content\": \"透传请求内容\"}\n  ],\n  \"stream\": false\n}\n```" + ``

const zhImagesMD = `# 图像生成与编辑接口

OpenAI 兼容生图接口。按下方参数与示例调用即可。

### 1. 图像生成 (Image Generations)
* **路径**: ` + "`/v1/images/generations`" + `
* **请求方式**: ` + "`POST`" + `

#### 主要请求参数说明
| 参数名 | 类型 | 必填 | 说明 |
| :--- | :--- | :--- | :--- |
| ` + "`model`" + ` | ` + "`string`" + ` | 是 | 图像生成模型名，如 ` + "`gpt-image-2.5-flare`" + ` (OpenAI), ` + "`doubao-seedream-5-0-flash-260915`" + ` (火山引擎), ` + "`qwen-image-3.0-pro`" + ` (阿里千问) |
| ` + "`prompt`" + ` | ` + "`string`" + ` | 是 | 描述画面的文本提示词 |
| ` + "`n`" + ` | ` + "`integer`" + ` | 否 | 生成张数（默认 ` + "`1`" + `。注：火山 Seedream 5.0 Flash / Pro 仅支持单图 ` + "`n=1`" + `，组图需使用 ` + "`seedream-5.0-lite`" + ` 或 4.5） |
| ` + "`size`" + ` | ` + "`string`" + ` | 否 | 分辨率（例如 ` + "`1024x1024`" + `），可与 ` + "`resolution`" + ` 二选一 |
| ` + "`resolution`" + ` | ` + "`string`" + ` | 否 | 分辨率选项（如 ` + "`1k`" + ` / ` + "`2k`" + `），与 ` + "`size`" + ` 二选一 |
| ` + "`response_format`" + ` | ` + "`string`" + ` | 否 | ` + "`url`" + `（默认）或 ` + "`b64_json`" + `。网关会自动适配上游并按指定格式返回图片 URL 或 Base64 数据 |
| ` + "`output_format`" + ` | ` + "`string`" + ` | 否 | 图片编码，如 ` + "`png`" + ` / ` + "`jpeg`" + ` / ` + "`webp`" + ` |
| ` + "`watermark`" + ` | ` + "`boolean`" + ` | 否 | 是否加水印 |
| ` + "`web_search`" + ` | ` + "`boolean`" + ` | 否 | 是否启用联网搜索（默认 ` + "`false`" + `；火山/Gemini 等生效，万相忽略） |
| ` + "`ratio`" + ` | ` + "`string`" + ` | 否 | 宽高比选项（如 ` + "`16:9`" + `, ` + "`3:4`" + `，主要用于 Gemini/Kling 等支持比例的生图模型） |
| ` + "`image`" + ` | ` + "`string / array`" + ` | 否 | 图生图参考图 URL 或 URL 数组 (OpenAI 协议扩展，可传入网络图片链接，支持单张或多张) |
| ` + "`image_urls`" + ` | ` + "`array`" + ` | 否 | 图生图参考图 URL 数组。用于指定多个参考图时使用，必须为数组格式 |

> 阿里千问图像（` + "`qwen-image-3.0-pro`" + `）详见 **「Qwen图片生成」**（slug: ` + "`wan-image`" + `）。

#### Curl 生图调用示例 (文生图)
` + "```bash\ncurl -X POST {{baseUrl}}/v1/images/generations \\\n  -H \"Authorization: Bearer sk-your_token\" \\\n  -H \"Content-Type: application/json\" \\\n  -d '{\n    \"model\": \"gpt-image-2.5-flare\",\n    \"prompt\": \"一只在太空中漂浮的宇航员猫，写实赛博朋克风格\",\n    \"size\": \"1024x1024\",\n    \"n\": 1\n  }'\n```" + `

#### 返回示例 (直接返回图片 URL)
` + "```json\n{\n  \"created\": 1719441600,\n  \"data\": [\n    {\n      \"url\": \"https://example.com/output/img_abc123.png\"\n    }\n  ]\n}\n```" + `

### 2. 图像编辑与局部重绘 (Image Edits / Variations)
* **路径**: ` + "`/v1/images/edits`" + `（图像变体兼容 ` + "`/v1/images/variations`" + `）
* **请求方式**: ` + "`POST`" + `

支持传入底图（Image）与遮罩蒙版（Mask），配合提示词进行局部擦除与重绘。兼容以下两种传参方式：

#### A. 极简 JSON 传参方式 (直接传网络图片 URL)
这是网关为简化开发额外扩展的特性。您不需要处理繁琐的 multipart 文件流上传，可以直接在 JSON Payload 中传入图片的网络 URL。
*调用示例：*
` + "```bash\ncurl -X POST {{baseUrl}}/v1/images/edits \\\n  -H \"Authorization: Bearer sk-your_token\" \\\n  -H \"Content-Type: application/json\" \\\n  -d '{\n    \"model\": \"gpt-image-2.5-flare\",\n    \"image\": \"https://example.com/assets/base_image.png\",\n    \"mask\": \"https://example.com/assets/mask_image.png\",\n    \"prompt\": \"在遮罩涂抹的区域加上一顶红色针织帽，并保持与背景环境光影一致\",\n    \"size\": \"1024x1024\",\n    \"n\": 1\n  }'\n```" + `

#### B. OpenAI 标准 Form-Data 传参方式 (上传本地二进制文件)
完全兼容 OpenAI 官方原生规范，适用于客户端直接上传本地图片的场景。
*调用示例：*
` + "```bash\ncurl -X POST {{baseUrl}}/v1/images/edits \\\n  -H \"Authorization: Bearer sk-your_token\" \\\n  -F \"model=gpt-image-2.5-flare\" \\\n  -F \"image=@/path/to/base_image.png\" \\\n  -F \"mask=@/path/to/mask_image.png\" \\\n  -F \"prompt=在遮罩涂抹的区域加上一顶红色针织帽，并保持与背景环境光影一致\" \\\n  -F \"size=1024x1024\" \\\n  -F \"n=1\"\n```" + `

### 3. 图生图 (Image-to-Image) 与多图参考生图
可通过 ` + "`image`" + ` 或 ` + "`image_urls`" + ` 传入参考图做图生图 / 多图参考（` + "`role`" + ` 与 ` + "`type`" + ` 等价）：

* **单图图生图**（仅传入 1 张图片）：
  作为单图参考进行图生图。
  *调用示例：*
  ` + "```json\n{\n  \"model\": \"gpt-image-2.5-flare\",\n  \"prompt\": \"将这只猫的毛发颜色变成金黄色，写实风格\",\n  \"image\": \"https://example.com/assets/cat.png\"\n}\n```" + `

* **多图/主体参考生图**（传入多张图片）：
  作为多图参考 / 主体参考。
  *调用示例：*
  ` + "```json\n{\n  \"model\": \"gpt-image-2.5-flare\",\n  \"prompt\": \"将图一中的角色融入到图二的赛博朋克街景中\",\n  \"image_urls\": [\n    \"https://example.com/character.png\",\n    \"https://example.com/background.png\"\n  ]\n}\n```" + `

* **显式图片角色声明 (可选)**：
  如果您想精准指明图片用途，可将元素传入为带 ` + "`role`" + ` 或等价的 ` + "`type`" + ` 字段的对象：
  *调用示例：*
  ` + "```json\n{\n  \"model\": \"gpt-image-2.5-flare\",\n  \"prompt\": \"参考图一人物重绘画面\",\n  \"image_urls\": [\n    {\n      \"url\": \"https://example.com/character.png\",\n      \"type\": \"reference_image\"\n    }\n  ]\n}\n```" + ``

const zhVideoMD = `# 视频生成接口

OpenAI 兼容异步视频接口 ` + "`/v1/video/generations`" + `。多数视频模型为异步：先**提交任务**，再**轮询结果**。

### 1. 提交视频任务
* **路径**: ` + "`/v1/video/generations`" + `
* **请求方式**: ` + "`POST`" + `

#### 核心参数说明
| 参数名 | 类型 | 必填 | 说明 |
| :--- | :--- | :--- | :--- |
| ` + "`model`" + ` | ` + "`string`" + ` | 是 | 视频生成模型名称，如 ` + "`doubao-seedance-2-5`" + `, ` + "`kling-v3-omni`" + `, ` + "`wan3.0-video`" + ` (阿里万相) |
| ` + "`prompt`" + ` | ` + "`string`" + ` | 是 | 描述视频 motion 与画面的提示词文本 |
| ` + "`negative_prompt`" + ` | ` + "`string`" + ` | 否 | 负向提示词，用于规避不需要的画面元素 |
| ` + "`images`" + ` / ` + "`image_urls`" + ` | ` + "`array`" + ` | 否 | 参考底图对象/链接数组（` + "`image_urls`" + ` 与 ` + "`images`" + ` 效果完全相同）。支持 HTTP URL 或 Base64。单张通常作为首帧，双张支持指定首尾帧，三张及以上用于多图参考（可灵/火山等） |
| ` + "`videos`" + ` | ` + "`array`" + ` | 否 | 参考视频链接数组，用于视频生成视频或视频控制（如可灵 Omni 视频参考/Bytefor 视频参考） |
| ` + "`audios`" + ` | ` + "`array`" + ` | 否 | 参考音频链接数组，用于提供配乐或参考音频（如火山引擎(方舟)/Bytefor等） |
| ` + "`files`" + ` | ` + "`array`" + ` | 否 | 参考文件 URL（万相等；默认 role ` + "`file`" + `） |
| ` + "`links`" + ` | ` + "`array`" + ` | 否 | 参考网页 URL（万相等；默认 role ` + "`link`" + `） |
| ` + "`resolution`" + ` | ` + "`string`" + ` | 否 | 目标分辨率（如 ` + "`1080p`" + `, ` + "`720p`" + `, ` + "`480p`" + `），系统会自动将尺寸传译并适配到对应厂商支持的规格（如可灵 ` + "`1080p`" + ` 自动映射为 ` + "`pro`" + ` 模式，` + "`720p`" + ` 映射为 ` + "`std`" + ` 模式） |
| ` + "`ratio`" + ` | ` + "`string`" + ` | 否 | 宽高比（如 ` + "`16:9`" + `, ` + "`9:16`" + `, ` + "`adaptive`" + `）。Seedance 2.5 首帧/编辑/延长须 ` + "`adaptive`" + ` |
| ` + "`duration`" + ` | ` + "`integer`" + ` | 否 | 时长（秒）。Seedance 2.5 为 ` + "`4`" + `–` + "`30`" + ` 或 ` + "`-1`" + `；2.0 为 ` + "`4`" + `–` + "`15`" + ` 或 ` + "`-1`" + ` |
| ` + "`generate_audio`" + ` | ` + "`boolean`" + ` | 否 | 是否同步生成匹配的视频背景音效/配音（默认 ` + "`false`" + `） |
| ` + "`watermark`" + ` | ` + "`boolean`" + ` | 否 | 是否在生成的视频中添加水印（支持火山引擎(方舟)、阿里百炼等部分通道） |
| ` + "`web_search`" + ` | ` + "`boolean`" + ` | 否 | 是否启用联网搜索（默认 ` + "`false`" + `；火山/Gemini 等生效，万相忽略） |
| ` + "`seed`" + ` | ` + "`integer`" + ` | 否 | 随机数种子（用于控制视频生成的确定性） |

> 阿里万相视频（` + "`wan3.0-video`" + `）及 ` + "`files`" + `/` + "`links`" + ` 详见 **「WAN视频生成」**（slug: ` + "`wan-video`" + `）。

#### 提交任务示例
` + "```bash\ncurl -X POST {{baseUrl}}/v1/video/generations \\\n  -H \"Authorization: Bearer sk-your_token\" \\\n  -H \"Content-Type: application/json\" \\\n  -d '{\n    \"model\": \"doubao-seedance-2-5-260628\",\n    \"prompt\": \"推开欧式古典大门，展现眼前的奇幻云海城堡，航拍视角，4k 级细节\",\n    \"resolution\": \"1080p\",\n    \"duration\": 5\n  }'\n```" + `

#### 提交响应 (获取 Task ID)
` + "```json\n{\n  \"id\": \"video_task_abc123xyz789\",\n  \"task_id\": \"video_task_abc123xyz789\",\n  \"status\": \"pending\",\n  \"message\": \"Task submitted successfully\"\n}\n```" + `

### 2. 轮询获取任务结果
* **路径**: ` + "`/v1/video/generations/{task_id}`" + ` 或 ` + "`/v1/tasks/{task_id}`" + `
* **请求方式**: ` + "`GET`" + `

#### 查询响应示例 (生成成功)
` + "```json\n{\n  \"id\": \"video_task_abc123xyz789\",\n  \"task_id\": \"video_task_abc123xyz789\",\n  \"status\": \"completed\",\n  \"data\": [\n    {\n      \"url\": \"https://example.com/output/generated_video.mp4\"\n    }\n  ]\n}\n```" + `

### 3. 取消视频任务
* **路径**: ` + "`/v1/video/generations/{task_id}`" + ` 或 ` + "`/v1/tasks/{task_id}`" + `
* **请求方式**: ` + "`DELETE`" + `
* **说明**: 取消尚未完成的任务；若已经生成成功，取消失败并照常扣费。火山引擎(方舟)请使用原生 ` + "`DELETE /api/v3/contents/generations/tasks/{task_id}`" + `

` + "```bash\ncurl -X DELETE {{baseUrl}}/v1/video/generations/video_task_abc123xyz789 \\\n  -H \"Authorization: Bearer sk-your_token\"\n```" + `

### 4. 多模态图片（images）指定图片类型说明
在进行「图生视频」或「多图参考视频」时，网关提供了极具弹性的 OpenAI 兼容多模态接口。您可以通过 ` + "`images`" + `（或 ` + "`image_urls`" + `）参数输入单张或多张图片，并支持以下两种方式来指定图片在视频生成中的角色（如首帧、尾帧、参考图）：

#### ① 智能数量推断模式（极简模式）
如果您只传入**纯图片 URL 字符串列表**，网关将根据您传入的图片数量，自动智能推断其类型：
* **仅传入 1 张图片**：系统自动将其识别为**视频首帧（First Frame / Start Frame）**。
* **正好传入 2 张图片**：第一张图自动识别为**视频首帧**，第二张图自动识别为**视频尾帧（Last Frame / End Frame）**。
* **传入 3 张及以上图片**：全部自动识别为**多图参考图（Reference Image）**。

*调用示例：*
` + "```json\n{\n  \"model\": \"doubao-seedance-2-5-260628\",\n  \"prompt\": \"画面从第一张图平滑过渡到第二张图的古风场景\",\n  \"images\": [\n    \"https://example.com/first_frame.png\",\n    \"https://example.com/last_frame.png\"\n  ]\n}\n```" + `

#### ② 显式角色声明模式（高级模式）
如果您想精确控制图片的角色，或在只传入 1 张图片时将其指定为尾帧或参考图，可以将数组元素写为**带有 ` + "`role`" + `（或 ` + "`type`" + `）字段的对象**：
* **首帧指定**：` + "`\"role\": \"first_frame\"`" + ` 或 ` + "`\"role\": \"first\"`" + `
* **中间帧指定**：` + "`\"role\": \"middle_frame\"`" + `（多关键帧生成模式，如 Kling 4.0）
* **尾帧指定**：` + "`\"role\": \"last_frame\"`" + `, ` + "`\"role\": \"last\"`" + ` 或 ` + "`\"role\": \"tail\"`" + `（首选 ` + "`\"last_frame\"`" + `）
* **参考图指定**：` + "`\"role\": \"refer_image\"`" + ` 或 ` + "`\"role\": \"reference_image\"`" + `

*调用示例：*
` + "```json\n{\n  \"model\": \"doubao-seedance-2-5-260628\",\n  \"prompt\": \"一只奔跑的哈士奇\",\n  \"images\": [\n    {\n      \"url\": \"https://example.com/dog_reference.png\",\n      \"role\": \"reference_image\"\n    }\n  ]\n}\n```" + `
按上方角色约定传入即可。`

const zhTextToSpeechMD = `# 语音合成接口 (Text-to-Speech)

OpenAI 兼容语音合成：` + "`POST /v1/audio/speech`" + `。

### 1. 语音合成接口
* **路径**: ` + "`/v1/audio/speech`" + `
* **请求方式**: ` + "`POST`" + `

#### 请求参数说明
| 参数名 | 类型 | 必填 | 说明 |
| :--- | :--- | :--- | :--- |
| ` + "`model`" + ` | ` + "`string`" + ` | 是 | 语音合成模型名，如 ` + "`tts-1`" + ` (OpenAI), ` + "`seed-tts-2.0`" + ` (火山语音大模型) |
| ` + "`input`" + ` | ` + "`string`" + ` | 是 | 待合成的文本内容，长度上限通常由具体模型规格决定 |
| ` + "`voice`" + ` | ` + "`string`" + ` | 是 | 音色标识，如火山引擎(方舟)需传入 speaker ID（例如 ` + "`zh_female_vv_uranus_bigtts`" + `） |
| ` + "`response_format`" + ` | ` + "`string`" + ` | 否 | 音频流返回格式，可选：` + "`mp3`" + ` (默认), ` + "`opus`" + `, ` + "`aac`" + `, ` + "`flac`" + `, ` + "`wav`" + `, ` + "`pcm`" + ` |
| ` + "`speed`" + ` | ` + "`number`" + ` | 否 | 语速调节倍数（` + "`0.25`" + ` ~ ` + "`4.0`" + `，默认 ` + "`1.0`" + `） |

#### 调用示例
` + "```bash\ncurl -X POST {{baseUrl}}/v1/audio/speech \\\n  -H \"Authorization: Bearer sk-your_token\" \\\n  -H \"Content-Type: application/json\" \\\n  -o output.mp3 \\\n  -d '{\n    \"model\": \"seed-tts-2.0\",\n    \"input\": \"您好，欢迎使用统一智能语音合成系统，请在下方输入您希望合成的文本内容。\",\n    \"voice\": \"zh_female_vv_uranus_bigtts\",\n    \"response_format\": \"mp3\"\n  }'\n```" + `

> [!NOTE]
> 网关在此接口中会返回纯二进制的音频数据流（HTTP 二进制响应，Content-Type 为 ` + "`audio/mpeg`" + ` 或对应的音频格式类型）。返回音频二进制流，可直接保存为文件播放。`

const zhAliDashscopeMD = `# 阿里百炼 (DashScope) 原生接口说明

阿里云百炼兼容路径。OpenAI 兼容示例见 **` + "`wan-image`" + `（Qwen图片生成）**、**` + "`wan-video`" + `（WAN视频生成）**；此处仅列原生路径与其它能力。[图片生成 API](https://help.aliyun.com/zh/model-studio/developer-reference/text-to-image-api-reference) | [视频生成 API](https://help.aliyun.com/zh/model-studio/developer-reference/text-to-video-api-reference)

### 1. 图像 / 视频原生路径
| 能力 | 路径 |
| :--- | :--- |
| 图像提交 | ` + "`POST /api/v1/services/aigc/multimodal-generation/generation`" + ` |
| 视频提交 | ` + "`POST /api/v1/services/aigc/video-generation/video-synthesis`" + ` |
| 任务查询 | ` + "`GET /api/v1/tasks/{task_id}`" + ` |

异步任务需请求头 ` + "`X-DashScope-Async: enable`" + `。请求体含 ` + "`input`" + `/` + "`parameters`" + ` 时网关原样透传。

### 2. 文本向量化 (Embeddings) 与 Rerank
* **向量化**: ` + "`/compatible-mode/v1/embeddings`" + ` (` + "`POST`" + `)，如 ` + "`text-embedding-v4`" + `
* **重排**:
  * 兼容路径: ` + "`/compatible-api/v1/reranks`" + `（如 qwen3-rerank）
  * 原生路径: ` + "`/api/v1/services/rerank/text-rerank/text-rerank`" + `（如 gte-rerank-v2）`

const zhKlingAIMD = `# 可灵 AI (Kling) 原生协议说明

可灵官方原生协议路径。使用本平台 API 密钥调用即可。[图片生成 API](https://klingai.com/document-api/apiReference/model/OmniImage) | [视频生成 API](https://klingai.com/document-api/apiReference/model/OmniVideo)

### 1. 视频模型接口 (官方原生)
* **文生视频**: ` + "`/text-to-video/{model_id}`" + ` (` + "`POST`" + `)
* **图生视频**: ` + "`/image-to-video/{model_id}`" + ` (` + "`POST`" + `)
* **Omni 视频参考生视频**: ` + "`/omni-video/{model_id}`" + ` (` + "`POST`" + `)
* **任务状态查询**: ` + "`/tasks?task_ids={task_id}`" + ` (` + "`GET`" + `)

*注：查询接口支持通过 URL query 参数 ` + "`task_ids`" + ` 批量或单个查询任务状态。*

### 2. 图像模型接口
* **标准文/图生图**: ` + "`/v1/images/generations`" + ` (` + "`POST`" + `)
* **多图生图**: ` + "`/v1/images/multi-image2image`" + ` (` + "`POST`" + `)
* **Omni 生图**: ` + "`/v1/images/omni-image`" + ` (` + "`POST`" + `)
* **任务状态查询**: ` + "`/v1/images/{endpoint}/{task_id}`" + ` (` + "`GET`" + `)

### 3. 可灵官方文档参考
详细的请求载荷结构（例如 ` + "`camera_control`" + ` 镜头控制、` + "`aspect_ratio`" + ` 比例控制、首尾帧图片等）请对照官方标准。您可以从这里跳转官方文档说明：
* [可灵 OmniVideo 官方规范](https://klingai.com/document-api/apiReference/model/OmniVideo)
* [可灵 OmniImage 官方规范](https://klingai.com/document-api/apiReference/model/OmniImage)`

const zhMiniMaxNativeMD = `# MiniMax 视频原生接口说明

若客户端已使用 MiniMax 官方视频请求体，可直接把 Base URL 改为本平台，并继续使用 MiniMax 的原生路径与字段。[视频生成 API](https://platform.minimax.cn/docs/api-reference/video-generation-v2-create)

### 1. 提交视频任务
* **路径**: ` + "`/v2/video_generation`" + `
* **请求方式**: ` + "`POST`" + `

支持官方 ` + "`content`" + ` 多模态数组，以及 ` + "`resolution`" + `、` + "`ratio`" + `、` + "`duration`" + `、` + "`callback_url`" + `、` + "`aigc_watermark`" + ` 等原生字段。

### 2. 查询任务状态
* **路径**: ` + "`/v2/query/video_generation/{task_id}`" + `
* **请求方式**: ` + "`GET`" + `

### 3. 兼容说明
* 若您使用 OpenAI SDK，继续走 ` + "`/v1/video/generations`" + `
* 若您已接入 MiniMax 官方 SDK / 请求体，直接走 ` + "`/v2/video_generation`" + `
* 两种入口复用同一套模型权限、渠道路由、计费与日志`

const zhGoogleGeminiMD = `# Google Gemini 原生接口说明

若使用 Google SDK 或 Gemini 请求格式，按下方路径并以本平台 API 密钥调用即可。[Gemini API 官方文档](https://ai.google.dev/gemini-api/docs/generate-content/image-generation?hl=zh-cn)

### 1. 文本生成 (Non-stream)
* **官方原生路径**: ` + "`/v1/models/{model}:generateContent`" + ` (兼容 ` + "`/v1beta/models/{model}:generateContent`" + `)
* **请求方式**: ` + "`POST`" + `

### 2. 流式生成 (Streaming)
* **官方原生路径**: ` + "`/v1/models/{model}:streamGenerateContent`" + ` (兼容 ` + "`/v1beta/models/{model}:streamGenerateContent`" + `)
* **请求方式**: ` + "`POST`" + `

#### 核心请求载荷示例
` + "```json\n{\n  \"contents\": [\n    {\n      \"role\": \"user\",\n      \"parts\": [\n        {\n          \"text\": \"请扮演我的私人旅行助手，规划一份 3 天的京都赏樱路线。\"\n        }\n      ]\n    }\n  ],\n  \"systemInstruction\": {\n    \"parts\": [\n      {\n        \"text\": \"你是一个专业的旅行规划师，语气亲切幽默。\"\n      }\n    ]\n  },\n  \"generationConfig\": {\n    \"temperature\": 0.4,\n    \"maxOutputTokens\": 2000,\n    \"responseMimeType\": \"text/plain\"\n  }\n}\n```" + `

### 3. Interactions 统一交互接口 (v1 / v1beta)
* **官方原生路径**: ` + "`/v1/interactions`" + ` (兼容 ` + "`/v1beta/interactions`" + `)
* **请求方式**: ` + "`POST`" + `

Google Gemini 全新统一交互接口，支持直接指定 ` + "`model`" + `（或 ` + "`agent`" + `）与 ` + "`input`" + `（文本、多模态或多轮交互），并支持 ` + "`system_instruction`" + `、` + "`tools`" + `、` + "`response_format`" + ` 等原生参数。

#### 核心请求载荷示例
` + "```json\n{\n  \"model\": \"gemini-2.5-flash\",\n  \"input\": \"请帮我制定一份 3 天的京都赏樱路线。\",\n  \"system_instruction\": \"你是一个专业的旅行规划师，语气亲切幽默。\",\n  \"stream\": false\n}\n```" + `

#### 鉴权方式（三选一）
* 标准头: ` + "`Authorization: Bearer sk-your_token`" + `
* Google 头: ` + "`X-Goog-Api-Key: sk-your_token`" + `
* URL 尾部参数: ` + "`?key=sk-your_token`" + ``

const zhAnthropicClaudeMD = `# Anthropic Claude 原生接口说明

Anthropic Messages 兼容路径。可直接发送 Claude 请求体（如 ` + "`claude-3-5-sonnet-20241022`" + `）。[Messages API 官方文档](https://docs.anthropic.com/en/api/messages)

### 1. 消息生成对话 (Messages API)
* **请求路径**: ` + "`/v1/messages`" + `（兼容 ` + "`/anthropic/v1/messages`" + ` 与 ` + "`/api/compatible/v1/messages`" + `）
* **请求方式**: ` + "`POST`" + `

#### 核心请求参数说明
* **model** (string, 必填)
  指定 Claude 模型名，如 ` + "`claude-3-5-sonnet-20241022`" + `。
* **messages** (array, 必填)
  历史对话数据数组，结构如 ` + "`[{\"role\": \"user\", \"content\": \"你好\"}]`" + `。
* **max_tokens** (integer, 必填)
  生成的最大 Token 限制。注意：Anthropic 官方协议要求此参数必须填写。
* **system** (string, 可选)
  系统提示词（System Prompt），用于设定模型的角色和行为。
* **stream** (boolean, 可选)
  是否以 SSE（Server-Sent Events）流式格式返回。可选值为 ` + "`true`" + ` 或 ` + "`false`" + `。
* **temperature** (number, 可选)
  采样温度，介于 ` + "`0.0`" + ` 到 ` + "`1.0`" + ` 之间。

#### 调用示例 (Curl)
` + "```bash\ncurl -X POST {{baseUrl}}/v1/messages \\\n  -H \"x-api-key: sk-your_token\" \\\n  -H \"anthropic-version: 2023-06-01\" \\\n  -H \"Content-Type: application/json\" \\\n  -d '{\n    \"model\": \"claude-3-5-sonnet-20241022\",\n    \"max_tokens\": 1024,\n    \"messages\": [\n      {\"role\": \"user\", \"content\": \"你好，请用一句话描述你自己的核心特征。\"}\n    ]\n  }'\n```" + `

### 2. 接口鉴权方式
调用原生 Claude 接口时，网关支持以下两种鉴权请求头：
1. **统一 Bearer Token 鉴权 (推荐)**:
   ` + "```http\nAuthorization: Bearer sk-your_token\n```" + `
2. **Anthropic 官方 API Key 键**:
   ` + "```http\nx-api-key: sk-your_token\n```" + ``

const zhSiteAPIOverviewMD = `# 站点 API 概述与认证方式

欢迎使用 LAIAI 平台功能 API。除了通过统一的 AI 路由调用各大模型厂商外，平台还开放了余额查询、可用模型列表拉取，以及管理 API 令牌、查询使用日志、账户与钱包等接口。

### 1. 两类接口与鉴权方式对照
平台 API 按调用场景分为以下两类鉴权方式：

| 接口类型 | 适用路径 | 鉴权方式 | 典型场景 |
| :--- | :--- | :--- | :--- |
| **API 密钥直查接口** | ` + "`/v1/balance`" + `、` + "`/v1/user/balance`" + `、` + "`/v1/models`" + `、` + "`/api/v3/models`" + `、` + "`/v1beta/models`" + ` | 直接使用 **API Key (` + "`sk-xxx`" + `)**（无需登录） | 客户端工具或业务脚本在运行时实时查询剩余配额、账户余额及可用模型列表 |
| **控制台管理接口** | ` + "`/api/v1/*`" + ` | 登录获取 **JWT 令牌**（` + "`Authorization: Bearer <JWT>`" + `） | 二次开发或自动化后台管理个人资料、钱包流水、API 令牌增删改查与调用日志 |

### 2. 控制台管理 API 身份认证流程（JWT）
除公开或注册接口外，` + "`/api/v1/*`" + ` 下的站点管理 API 均需要经过 JSON Web Token (JWT) 身份校验：

#### 第一步：登录并获取临时 JWT 令牌
* **请求路径**: ` + "`/api/v1/auth/login`" + `
* **请求方式**: ` + "`POST`" + `
* **请求体示例**:
` + "```json\n{\n  \"email\": \"您的登录邮箱\",\n  \"username\": \"您的用户名或邮箱\",\n  \"password\": \"您的登录密码\",\n  \"login_type\": \"email\"\n}\n```" + `
* 支持传入 ` + "`email`" + ` 或 ` + "`username`" + `（` + "`login_type`" + ` 为可选字段，默认按邮箱/用户名匹配）。

* **响应体示例**:
` + "```json\n{\n  \"token\": \"eyJhbGciOi...\",\n  \"user\": {\n    \"id\": 1,\n    \"username\": \"user1\",\n    \"role\": \"user\",\n    \"email\": \"user@example.com\",\n    \"is_active\": true\n  }\n}\n```" + `

#### 第二步：在 HTTP 请求头部携带 JWT 令牌
在后续所有 ` + "`/api/v1/*`" + ` 管理请求中，于 HTTP 请求头部添加标准的 Authorization 令牌：
` + "```http\nAuthorization: Bearer 您的_JWT_token_字符串\n```" + `

> [!IMPORTANT]
> 登录返回的 JWT 令牌具有时效性，仅用于 ` + "`/api/v1/*`" + ` 管理接口。若您需要在客户端或业务代码中查询配额、模型列表或调用大模型，请直接使用长期静态的 **API 密钥 (` + "`sk-xxx`" + `)**。`

const zhSiteAPIUserMD = `# 账户与钱包 API

本节包含**使用 API 密钥 (` + "`sk-xxx`" + `) 免登录直接查询额度**与**使用控制台 JWT 令牌管理个人账户与钱包**两部分接口。

---

## 一、使用 API 密钥直接查询余额（免登录，适合客户端运行时调用）

客户端或业务服务在运行期间无需登录获取 JWT，只需在请求头携带对应的 API 密钥（` + "`Authorization: Bearer sk-your_token`" + `）即可实时查询令牌配额与所属账户总余额。

### 1. 查询当前令牌配额 (Token Balance)
查询当前单个 API 密钥（Token）自身的剩余可用子配额与已用额度。
* **路径**: ` + "`/v1/balance`" + `
* **请求方式**: ` + "`GET`" + `
* **请求头**: ` + "`Authorization: Bearer sk-your_token`" + `
* **调用示例 (Curl)**:
` + "```bash\ncurl -X GET {{baseUrl}}/v1/balance \\\n  -H \"Authorization: Bearer sk-your_token\"\n```" + `
* **响应体示例**:
` + "```json\n{\n  \"success\": true,\n  \"remain_balance\": 985.42,\n  \"used_balance\": 14.58,\n  \"unlimited_quota\": false\n}\n```" + `
* **字段说明**:
  * ` + "`remain_balance`" + `: 当前令牌剩余可用额度；当令牌被设定为**无限配额**时，该字段返回 ` + "`-1`" + `。
  * ` + "`used_balance`" + `: 当前令牌累计已消耗的额度。
  * ` + "`unlimited_quota`" + `: 是否为无限配额令牌（` + "`true`" + ` 表示无限额度，` + "`false`" + ` 表示固定额度上限）。

### 2. 查询所属用户总账户余额 (User Balance)
获取当前 API 密钥所属用户的全局账户综合可用总额度（包含充值余额、赠送金与授信可用额，而非单个令牌的子配额限制）。
* **路径**: ` + "`/v1/user/balance`" + `
* **请求方式**: ` + "`GET`" + `
* **请求头**: ` + "`Authorization: Bearer sk-your_token`" + `
* **调用示例 (Curl)**:
` + "```bash\ncurl -X GET {{baseUrl}}/v1/user/balance \\\n  -H \"Authorization: Bearer sk-your_token\"\n```" + `
* **响应体示例**:
` + "```json\n{\n  \"success\": true,\n  \"remain_balance\": 500.00,\n  \"used_balance\": 24.50,\n  \"unlimited_quota\": false\n}\n```" + `

---

## 二、控制台账户与钱包管理（需登录 JWT 鉴权）

以下接口需在请求头携带登录获取的 JWT 令牌（` + "`Authorization: Bearer <JWT>`" + `），用于查询个人资料、钱包统计、充值记录及佣金划转。

### 1. 获取个人资料 (Profile)
* **路径**: ` + "`/api/v1/user/profile`" + `
* **请求方式**: ` + "`GET`" + `
* **响应体示例**:
` + "```json\n{\n  \"id\": 1,\n  \"username\": \"user1\",\n  \"email\": \"user@example.com\",\n  \"mobile\": \"\",\n  \"role\": \"user\",\n  \"user_group\": \"default\",\n  \"is_active\": true,\n  \"created_at\": \"2026-06-01T12:00:00Z\"\n}\n```" + `

### 2. 获取钱包统计与余额 (Wallet)
* **路径**: ` + "`/api/v1/user/wallet`" + `
* **请求方式**: ` + "`GET`" + `
* **响应体示例**:
` + "```json\n{\n  \"balance\": 500.00,\n  \"held\": 0,\n  \"spent\": 24.50,\n  \"total_recharged\": 100.00,\n  \"total_consumed\": 24.50,\n  \"affiliate_commission\": 15.00,\n  \"user_level\": \"default\",\n  \"discount_rate\": 1.0\n}\n```" + `

### 3. 获取充值历史记录
* **路径**: ` + "`/api/v1/user/recharge_records`" + `
* **请求方式**: ` + "`GET`" + `
* **响应体示例**:
` + "```json\n{\n  \"data\": [\n    {\n      \"id\": 1001,\n      \"order_no\": \"TOPUP20260615001\",\n      \"amount\": 100.00,\n      \"amount_usd\": 100.00,\n      \"method\": \"wechat\",\n      \"provider\": \"wechat\",\n      \"status\": \"paid\",\n      \"created_at\": \"2026-06-15T09:30:00Z\"\n    }\n  ],\n  \"total\": 1\n}\n```" + `

### 4. 提取/划转佣金
将推荐奖励/佣金钱包可用余额划转至账户消费余额。
* **路径**: ` + "`/api/v1/user/affiliate/transfer`" + `
* **请求方式**: ` + "`POST`" + `
* **请求体示例**:
` + "```json\n{\n  \"amount\": 10.00\n}\n```" + `
* **响应体示例**:
` + "```json\n{\n  \"message\": \"Commission transferred successfully\",\n  \"new_balance\": 510.00,\n  \"remaining_commission\": 5.00\n}\n```" + ``

const zhSiteAPITokensLogsMD = `# 令牌与使用日志 API

用于对您名下的 API 令牌（API Keys）进行增删改查，以及查询大模型调用日志或异步任务执行状态。

### 1. 查询令牌列表
* **路径**: ` + "`/api/v1/tokens`" + `
* **请求方式**: ` + "`GET`" + `
* **响应体示例**:
` + "```json\n{\n  \"data\": [\n    {\n      \"id\": 5,\n      \"name\": \"测试Key\",\n      \"kid\": \"001987\",\n      \"quota_limit\": 1000.0,\n      \"used_quota\": 5.23,\n      \"is_active\": 1,\n      \"created_at\": \"2026-06-20T10:00:00Z\"\n    }\n  ],\n  \"total\": 1\n}\n```" + `

### 2. 创建 API 令牌
* **路径**: ` + "`/api/v1/tokens`" + `
* **请求方式**: ` + "`POST`" + `
* **请求体参数说明**:
  * ` + "`name`" + `: 令牌名称 (长度限24字内)
  * ` + "`quota_limit`" + `: 额度上限 (可选，为空或 ` + "`0`" + ` 表示无限)
  * ` + "`daily_quota_limit`" + ` / ` + "`weekly_quota_limit`" + ` / ` + "`monthly_quota_limit`" + `: 日/周/月周期额度上限 (可选)
  * ` + "`allowed_models`" + `: 允许调用的模型列表 (可选，` + "`[\"gpt-4o\"]`" + `)
  * ` + "`allowed_ips`" + `: 绑定的白名单 IP (可选，逗号分隔)
  * ` + "`rps_limit`" + ` / ` + "`rpm_limit`" + `: 每秒/每分钟请求限频 (可选)
* **请求体示例**:
` + "```json\n{\n  \"name\": \"生图Key\",\n  \"quota_limit\": 500.0,\n  \"allowed_models\": [\"gpt-4o\", \"claude-3-5-sonnet-20241022\"],\n  \"allowed_ips\": \"192.168.1.1,10.0.0.1\",\n  \"rps_limit\": 10,\n  \"rpm_limit\": 100\n}\n```" + `
* **响应体示例**:
` + "```json\n{\n  \"id\": 6,\n  \"name\": \"生图Key\",\n  \"key\": \"sk-laiai-...\",\n  \"token_key\": \"sk-laiai-...\",\n  \"quota_limit\": 500.0,\n  \"is_active\": 1\n}\n```" + `
*注：为保障密钥安全，平台仅存储密钥哈希，完整明文 Key（` + "`key`" + ` / ` + "`token_key`" + `）仅在创建成功时返回一次，请务必立即保存；` + "`POST /api/v1/tokens/{id}/reveal`" + ` 接口按安全基线固定返回 ` + "`403`" + ` 拒绝二次读取明文。*

### 3. 清零令牌已用额度
* **路径**: ` + "`/api/v1/tokens/{id}/reset-usage`" + `
* **请求方式**: ` + "`POST`" + `
* **响应体示例**:
` + "```json\n{\n  \"message\": \"已清零令牌已用额度\",\n  \"used_quota\": 0\n}\n```" + `

### 4. 删除 API 令牌
* **路径**: ` + "`/api/v1/tokens/{id}`" + `
* **请求方式**: ` + "`DELETE`" + `

### 5. 查询大模型使用日志
* **路径**: ` + "`/api/v1/logs`" + `
* **请求方式**: ` + "`GET`" + `
* **常用 Query 参数**: ` + "`page`" + `, ` + "`per_page`" + `, ` + "`model`" + `, ` + "`status`" + ` (` + "`success`" + `/` + "`fail`" + `), ` + "`start_date`" + `, ` + "`end_date`" + `
* **响应体示例**:
` + "```json\n{\n  \"data\": [\n    {\n      \"log_id\": \"log_xyz123\",\n      \"model\": \"gpt-4o\",\n      \"prompt_tokens\": 15,\n      \"completion_tokens\": 20,\n      \"cost\": 0.0007,\n      \"status_code\": 200,\n      \"created_at\": \"2026-06-21T15:20:00Z\"\n    }\n  ],\n  \"total\": 1,\n  \"total_cost\": 0.0007,\n  \"success_count\": 1,\n  \"fail_count\": 0\n}\n```" + `

### 6. 查询异步任务日志 (视频/画质等)
* **路径**: ` + "`/api/v1/task_logs`" + `
* **请求方式**: ` + "`GET`" + `
* **接口操作**: 支持调用 ` + "`POST /api/v1/task_logs/{log_id}/sync`" + ` 手动同步任务状态，或 ` + "`POST /api/v1/task_logs/{log_id}/cancel`" + ` 取消执行中的异步任务。`

const zhSiteAPIModelsMD = `# 模型列表查询 API

客户端工具或第三方应用可通过以下接口动态获取当前 API 密钥（API Key）可用的平台模型列表（系统会自动过滤可用渠道、令牌模型白名单及用户等级可见范围）。同时支持 **OpenAI 标准协议** 与 **Google Gemini 原生协议**。

### 1. 选择 OpenAI 协议
* **请求方式**：` + "`GET {baseUrl}/v1/models`" + `（如果填入的接口地址末尾已带 ` + "`/v1`" + ` 则不会重复拼接，例如 ` + "`{{baseUrl}}`" + ` 会请求 ` + "`{{baseUrl}}/v1/models`" + `；同时兼容火山方舟路径 ` + "`GET /api/v3/models`" + `）
* **请求头**：
` + "```http\nAuthorization: Bearer <API Key>\n```" + `
* **调用示例 (Curl)**：
` + "```bash\ncurl -X GET {{baseUrl}}/v1/models \\\n  -H \"Authorization: Bearer sk-your_token\"\n```" + `
* **响应解析**：读取返回 JSON 中的 ` + "`data`" + ` 数组，提取每一项的 ` + "`id`" + ` 字段（即标准 OpenAI ` + "`/v1/models`" + ` 返回格式 ` + "`{ \"data\": [{ \"id\": \"model-name\" }] }`" + `）：
` + "```json\n{\n  \"object\": \"list\",\n  \"data\": [\n    {\n      \"id\": \"gpt-4o\",\n      \"object\": \"model\",\n      \"created\": 1719441600,\n      \"owned_by\": \"OpenAI\"\n    },\n    {\n      \"id\": \"gemini-2.5-flash\",\n      \"object\": \"model\",\n      \"created\": 1719441600,\n      \"owned_by\": \"Google\"\n    }\n  ]\n}\n```" + `

### 2. 选择 Gemini 协议
* **请求方式**：` + "`GET {baseUrl}/v1beta/models`" + `（若地址末尾已带 ` + "`/v1`" + ` 或 ` + "`/v1beta`" + ` 则直接拼接 ` + "`/models`" + `，例如请求 ` + "`{{baseUrl}}/v1beta/models`" + ` 或携带 ` + "`x-goog-api-key`" + ` 请求 ` + "`{{baseUrl}}/v1/models`" + `）
* **请求头**：
` + "```http\nx-goog-api-key: <API Key>\nContent-Type: application/json\n```" + `
*（注：访问 ` + "`/v1beta/models`" + ` 时同样兼容 ` + "`?key=<API Key>`" + ` 查询参数或 ` + "`Authorization: Bearer <API Key>`" + ` 请求头）*
* **调用示例 (Curl)**：
` + "```bash\ncurl -X GET {{baseUrl}}/v1beta/models \\\n  -H \"x-goog-api-key: sk-your_token\" \\\n  -H \"Content-Type: application/json\"\n```" + `
* **响应解析**：读取返回 JSON 中的 ` + "`models`" + ` 数组，提取每一项的 ` + "`name`" + ` 字段并去掉开头的 ` + "`models/`" + ` 前缀（即 Google Gemini 原生格式 ` + "`{ \"models\": [{ \"name\": \"models/gemini-...\" }] }`" + `）：
` + "```json\n{\n  \"models\": [\n    {\n      \"name\": \"models/gemini-2.5-flash\",\n      \"baseModelId\": \"gemini-2.5-flash\",\n      \"displayName\": \"Gemini 2.5 Flash\",\n      \"description\": \"Google Gemini 2.5 Flash 多模态模型\",\n      \"supportedGenerationMethods\": [\n        \"generateContent\",\n        \"streamGenerateContent\"\n      ]\n    }\n  ]\n}\n```" + ``
