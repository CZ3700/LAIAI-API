package playground

import "testing"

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
