package playground

import (
	"testing"

	"github.com/laiai/laiai-next/core/internal/pricing"
)

func TestMatchSchemeAudioAndModes(t *testing.T) {
	t.Parallel()
	schemes := OfficialSchemes17()

	cases := []struct {
		name     string
		modelID  string
		typeName string
		wantID   string
	}{
		{name: "qwen tts flash", modelID: "qwen-audio-3.1-tts-flash", typeName: "语音合成", wantID: "qwen_tts_3"},
		{name: "qwen tts plus", modelID: "qwen-audio-3.1-tts-plus", typeName: "音频", wantID: "qwen_tts_3"},
		{name: "qwen audio next gen", modelID: "qwen-audio-3.1-tts-next", typeName: "音频", wantID: "qwen_audio_gen"},
		{name: "doubao seed audio gen", modelID: "doubao-seed-audio-1-5-261128", typeName: "音频", wantID: "doubao_audio_1"},
		{name: "doubao tts 2", modelID: "seed-tts-2.0", typeName: "语音合成", wantID: "doubao_tts_2"},
		{name: "seedream 5.0 pro", modelID: "doubao-seedream-5-0-pro-260628", typeName: "图片", wantID: "seedream_5_0"},
		{name: "seedance 2.5", modelID: "doubao-seedance-2-5-260628", typeName: "视频", wantID: "seedance2.0"},
		{name: "whisper", modelID: "whisper-1", typeName: "音频", wantID: "audio_transcription"},
		{name: "transcribe", modelID: "gpt-4o-transcribe", wantID: "audio_transcription"},
		{name: "ASR", modelID: "qwen-asr-flash", wantID: "audio_transcription"},
		{name: "recording", modelID: "x", typeName: "录音转文字", wantID: "audio_transcription"},
		{name: "Veo", modelID: "veo-3.0-generate", wantID: "openai_video"},
		{name: "enhance video", modelID: "vve-sd", typeName: "媒体工具", wantID: "video_enhance"},
		{name: "enhance image", modelID: "enhance-image", typeName: "媒体工具", wantID: "image_enhance"},
		{name: "remove background", modelID: "remove-image-background", wantID: "image_remove_background"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := MatchScheme(tc.modelID, tc.typeName, schemes)
			if got.ID != tc.wantID {
				t.Fatalf("MatchScheme(%q, %q) = %q, want %q", tc.modelID, tc.typeName, got.ID, tc.wantID)
			}
		})
	}
}

func TestBuildModelViewWithOverrideSkipsNonGenerativeModels(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		model string
		kind  string
	}{
		{name: "embedding model", model: "text-embedding-3-large"},
		{name: "reranking model", model: "bge-reranker-v2"},
		{name: "vector type", model: "custom-id", kind: "向量"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			view, ok := BuildModelViewWithOverride(
				pricing.ModelRuleBinding{Model: tc.model},
				tc.kind,
				"",
				OfficialSchemes17(),
				nil,
				true,
			)
			if ok {
				t.Fatalf("non-generative model %q advertised as %q", tc.model, view.SchemeType)
			}
		})
	}
}

func TestBuildModelViewWithOverrideRequiresAvailableScheme(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		model     string
		available []Scheme
		override  *ModelOverride
	}{
		{name: "empty catalog", model: "gpt-4", available: []Scheme{}},
		{name: "missing text scheme", model: "gpt-4", available: []Scheme{{ID: "seedream_5_5", Type: "image"}}},
		{name: "missing image scheme", model: "image-model", available: []Scheme{{ID: "chat_standard", Type: "chat"}}},
		{
			name: "removed override", model: "gpt-4", available: OfficialSchemes17(),
			override: &ModelOverride{SchemeID: "removed"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			view, ok := BuildModelViewWithOverride(
				pricing.ModelRuleBinding{Model: tc.model},
				"",
				"",
				tc.available,
				tc.override,
				true,
			)
			if ok {
				t.Fatalf("missing scheme silently replaced by %q", view.SchemeID)
			}
		})
	}
}
