package relay

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/shopspring/decimal"
)

const (
	volcArkAudioMaxPromptRunes = 10000
	volcArkAudioAttemptTimeout = 11 * time.Minute
	volcArkAudioDownloadLimit  = 64 << 20
)

var standardOpenAIVoiceNames = map[string]bool{
	"alloy": true, "ash": true, "ballad": true, "coral": true,
	"echo": true, "fable": true, "onyx": true, "nova": true,
	"sage": true, "shimmer": true, "verse": true,
}

// Resolve every advertised output selector before converting aliases.
// Defaults apply only when no format was requested.
func volcAudioOutputFormat(m map[string]any, fallback string) (string, error) {
	ac, _ := m["audio_config"].(map[string]any)
	var selected string
	for _, field := range []any{m["output_format"], m["response_format"], m["format"], ac["format"]} {
		if field == nil {
			continue
		}
		v, _ := field.(string)
		format := strings.ToLower(strings.TrimSpace(v))
		switch format {
		case "wav", "mp3", "pcm", "ogg_opus":
		case "opus":
			format = "ogg_opus"
		default:
			return "", &relayInputError{message: "unsupported generation audio format"}
		}
		if selected != "" && selected != format {
			return "", &relayInputError{message: "conflicting generation audio formats"}
		}
		selected = format
	}
	return cmp.Or(selected, fallback), nil
}

func normalizeVolcArkSampleRate(raw int, outFmt string) int {
	if outFmt == "ogg_opus" {
		return 48000
	}
	switch raw {
	case 8000, 16000, 24000, 32000, 44100, 48000:
		return raw
	default:
		return 44100
	}
}

func clampIntRange(v, minVal, maxVal int) int {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func hasNonEmptyContentArray(rawMap map[string]any) bool {
	if rawMap == nil {
		return false
	}
	arr, ok := rawMap["content"].([]any)
	return ok && len(arr) > 0
}

func extractInboundAudioText(rawMap map[string]any) string {
	if rawMap == nil {
		return ""
	}
	if s := audioText(rawMap, "input", "text_prompt", "prompt"); s != "" {
		return s
	}
	if rp, ok := rawMap["req_params"].(map[string]any); ok {
		if s := audioText(rp, "text"); s != "" {
			return s
		}
	}
	return speechContentText(rawMap)
}

// Adjacent native text parts carry no separator on the wire. Adding one
// would reserve more characters than the adapter actually submits.
func speechContentText(m map[string]any) string {
	parts, _ := m["content"].([]any)
	var text strings.Builder
	for _, part := range parts {
		item, _ := part.(map[string]any)
		if strings.EqualFold(strFromMap(item, "type"), "text") {
			s, _ := item["text"].(string)
			text.WriteString(s)
		}
	}
	return text.String()
}

func extractArkAudioPreHoldFeatures(rawMap map[string]any) pricing.ExtractedFeatures {
	var feat pricing.ExtractedFeatures
	if rawMap == nil {
		feat.Version = "text"
		return feat
	}
	if arr, ok := rawMap["content"].([]any); ok && len(arr) > 0 {
		for _, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role := strings.ToLower(strFromMap(m, "role"))
			tp := strings.ToLower(strFromMap(m, "type"))
			switch role {
			case "dubbing_video":
				feat.Version = "dubbing"
				feat.HasVideo = true
			case "separate_audio":
				feat.Version = "separate"
				feat.HasAudio = true
			case "reference_video":
				feat.HasVideo = true
			case "reference_audio":
				feat.HasAudio = true
			case "reference_image":
				feat.HasImageRef = true
			default:
				if tp == "video_url" {
					feat.HasVideo = true
				} else if tp == "audio_url" {
					feat.HasAudio = true
				} else if tp == "image_url" {
					feat.HasImageRef = true
				}
			}
		}
	} else {
		if _, hasDub := rawMap["dubbing_config"].(map[string]any); hasDub {
			feat.Version = "dubbing"
			feat.HasVideo = true
		}
		if arr, ok := rawMap["video_urls"].([]any); ok && len(arr) > 0 {
			feat.HasVideo = true
		} else if extractURLStringFromItem(rawMap["video_url"]) != "" {
			feat.HasVideo = true
		}
		if arr, ok := rawMap["audio_urls"].([]any); ok && len(arr) > 0 {
			feat.HasAudio = true
		} else if arr, ok := rawMap["audio_references"].([]any); ok && len(arr) > 0 {
			feat.HasAudio = true
		}
		if refs, ok := rawMap["references"].([]any); ok {
			for _, item := range refs {
				rm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if strFromMap(rm, "audio_url", "audio_data", "speaker") != "" {
					feat.HasAudio = true
				}
				if strFromMap(rm, "image_url", "image_data") != "" {
					feat.HasImageRef = true
				}
			}
		}
		if v := strings.TrimSpace(strFromMap(rawMap, "voice")); v != "" && !standardOpenAIVoiceNames[strings.ToLower(v)] {
			feat.HasAudio = true
		}
	}
	if feat.Version == "" {
		switch {
		case feat.HasVideo:
			feat.Version = "ref_video"
		case feat.HasAudio || feat.HasImageRef:
			feat.Version = "ref_no_video"
		default:
			feat.Version = "text"
		}
	}
	for _, k := range []string{"duration", "duration_seconds"} {
		if f, ok := float64FromAny(rawMap[k]); ok && f > 0 {
			d := decimal.NewFromFloat(f)
			feat.DurationSeconds = &d
			break
		}
	}
	return feat
}

func numFromAnyOk(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case int64:
		return int(x), true
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return int(n), true
		}
	}
	return 0, false
}

func float64FromAny(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return f, true
		}
	}
	return 0, false
}

func extractURLStringFromItem(item any) string {
	switch x := item.(type) {
	case string:
		return strings.TrimSpace(x)
	case map[string]any:
		return strFromMap(x, "url", "audio_url", "video_url", "image_url")
	}
	return ""
}

// buildVolcArkAudio15Body translates native Ark 1.5, OpenAI /v1/audio/speech, and 1.0 Seed-Audio payloads
// into strict Volcengine Ark Seed-Audio 1.5 (/api/v3/contents/generations) request JSON.
func buildVolcArkAudio15Body(rawMap map[string]any, upModel string, preferMP3 bool, orig []byte) ([]byte, string, pricing.ExtractedFeatures, int64, error) {
	var feat pricing.ExtractedFeatures
	if rawMap == nil {
		return orig, "wav", feat, 0, errors.New("invalid audio request payload")
	}
	defaultFmt := "wav"
	if preferMP3 {
		defaultFmt = "mp3"
	}

	outFmt, formatErr := volcAudioOutputFormat(rawMap, defaultFmt)
	if formatErr != nil {
		return orig, defaultFmt, feat, 0, formatErr
	}
	if rawContent, ok := rawMap["content"].([]any); ok && len(rawContent) > 0 {
		cloned := maps.Clone(rawMap)
		cloned["model"] = upModel

		feat = extractArkAudioPreHoldFeatures(rawMap)
		var chars int64
		sanitizedContent := make([]any, 0, len(rawContent))
		for _, item := range rawContent {
			m, ok := item.(map[string]any)
			if !ok {
				sanitizedContent = append(sanitizedContent, item)
				continue
			}
			cm := maps.Clone(m)
			tp := strings.ToLower(strFromMap(cm, "type"))
			if tp == "text" {
				txt, valid := cm["text"].(string)
				if !valid {
					return orig, defaultFmt, feat, 0, &relayInputError{message: "invalid text in content"}
				}
				if feat.Version == "dubbing" && txt != "" {
					return orig, defaultFmt, feat, 0, &relayInputError{message: "dubbing does not support text input"}
				}
				chars += int64(utf8.RuneCountInString(txt))
				if chars > volcArkAudioMaxPromptRunes {
					return orig, defaultFmt, feat, chars, audioLimitError(volcArkAudioMaxPromptRunes)
				}
				cm["text"] = txt
			}
			sanitizedContent = append(sanitizedContent, cm)
		}
		cloned["content"] = sanitizedContent

		var audioCfg map[string]any
		if ac, ok := cloned["audio_config"].(map[string]any); ok {
			audioCfg = maps.Clone(ac)
		}
		cloned["output_format"] = outFmt
		delete(cloned, "response_format")
		delete(cloned, "format")

		if audioCfg != nil {
			delete(audioCfg, "format")
			if sr, ok := numFromAnyOk(audioCfg["sample_rate"]); ok {
				audioCfg["sample_rate"] = normalizeVolcArkSampleRate(sr, outFmt)
			} else if sr, ok := numFromAnyOk(cloned["sample_rate"]); ok {
				audioCfg["sample_rate"] = normalizeVolcArkSampleRate(sr, outFmt)
			}
			if feat.Version == "separate" || feat.Version == "dubbing" {
				delete(audioCfg, "speech_rate")
				delete(audioCfg, "loudness_rate")
				delete(audioCfg, "pitch_rate")
			}
			if len(audioCfg) > 0 {
				cloned["audio_config"] = audioCfg
			} else {
				delete(cloned, "audio_config")
			}
		} else if sr, ok := numFromAnyOk(cloned["sample_rate"]); ok {
			cloned["audio_config"] = map[string]any{
				"sample_rate": normalizeVolcArkSampleRate(sr, outFmt),
			}
		}
		delete(cloned, "sample_rate")

		if wmMap, ok := cloned["watermark"].(map[string]any); ok {
			if b, ok := wmMap["aigc_watermark"].(bool); ok {
				cloned["watermark"] = b
			} else {
				delete(cloned, "watermark")
			}
		}

		b, err := json.Marshal(cloned)
		if err != nil {
			return orig, outFmt, feat, chars, err
		}
		return b, outFmt, feat, chars, nil
	}

	// Translate OpenAI /v1/audio/speech or Seed-Audio 1.0 payload into 1.5 Ark content[] structure.
	text := extractInboundAudioText(rawMap)
	chars := int64(utf8.RuneCountInString(text))
	if chars > volcArkAudioMaxPromptRunes {
		return orig, defaultFmt, feat, chars, audioLimitError(volcArkAudioMaxPromptRunes)
	}

	content := make([]map[string]any, 0, 4)
	audioRefs := 0
	hasImgRef := false
	hasVidRef := false
	invalidRef := false
	addAudioRef := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" || audioRefs >= 6 {
			invalidRef = true
			return
		}
		content = append(content, map[string]any{
			"type":      "audio_url",
			"audio_url": map[string]any{"url": u},
			"role":      "reference_audio",
		})
		audioRefs++
	}
	addImageRef := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" || hasImgRef {
			invalidRef = true
			return
		}
		content = append(content, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": u},
			"role":      "reference_image",
		})
		hasImgRef = true
	}
	addVideoRef := func(u, role string) {
		u = strings.TrimSpace(u)
		if u == "" || hasVidRef {
			invalidRef = true
			return
		}
		content = append(content, map[string]any{
			"type":      "video_url",
			"video_url": map[string]any{"url": u},
			"role":      role,
		})
		hasVidRef = true
	}

	if voice := strings.TrimSpace(strFromMap(rawMap, "voice")); voice != "" {
		lowV := strings.ToLower(voice)
		switch {
		case strings.HasPrefix(lowV, "speaker://"),
			strings.HasPrefix(lowV, "file://"),
			strings.HasPrefix(lowV, "http://"),
			strings.HasPrefix(lowV, "https://"),
			strings.HasPrefix(lowV, "data:audio/"):
			addAudioRef(voice)
		case !standardOpenAIVoiceNames[lowV]:
			addAudioRef("speaker://" + voice)
		}
	}

	for _, key := range []string{"references", "audio_urls", "audio_references", "video_urls"} {
		if _, valid := rawMap[key].([]any); rawMap[key] != nil && !valid {
			invalidRef = true
		}
	}
	if refs, ok := rawMap["references"].([]any); ok {
		for _, item := range refs {
			rm, _ := item.(map[string]any)
			fields := 0
			for _, k := range []string{"audio_url", "audio_data", "speaker", "image_url", "image_data"} {
				if rm[k] != nil {
					fields++
				}
			}
			if fields != 1 || strFromMap(rm, "audio_url", "audio_data", "speaker", "image_url", "image_data") == "" {
				invalidRef = true
				continue
			}
			if au := strFromMap(rm, "audio_url"); au != "" {
				addAudioRef(au)
			} else if ad := strFromMap(rm, "audio_data"); ad != "" {
				if !strings.HasPrefix(ad, "data:") {
					ad = "data:audio/wav;base64," + ad
				}
				addAudioRef(ad)
			} else if sp := strFromMap(rm, "speaker"); sp != "" {
				if !strings.HasPrefix(strings.ToLower(sp), "speaker://") {
					sp = "speaker://" + sp
				}
				addAudioRef(sp)
			}
			if iu := strFromMap(rm, "image_url"); iu != "" {
				addImageRef(iu)
			} else if idata := strFromMap(rm, "image_data"); idata != "" {
				if !strings.HasPrefix(idata, "data:") {
					idata = "data:image/jpeg;base64," + idata
				}
				addImageRef(idata)
			}
		}
	}
	for _, key := range []string{"audio_urls", "audio_references"} {
		if arr, ok := rawMap[key].([]any); ok {
			for _, item := range arr {
				addAudioRef(extractURLStringFromItem(item))
			}
		}
	}
	vidRole := "reference_video"
	if _, hasDub := rawMap["dubbing_config"].(map[string]any); hasDub {
		vidRole = "dubbing_video"
	}
	if arr, ok := rawMap["video_urls"].([]any); ok {
		for _, item := range arr {
			addVideoRef(extractURLStringFromItem(item), vidRole)
		}
	}
	if rawMap["video_url"] != nil {
		addVideoRef(extractURLStringFromItem(rawMap["video_url"]), vidRole)
	}
	if invalidRef {
		return orig, defaultFmt, feat, chars, &relayInputError{message: "invalid or excessive generation references"}
	}
	if hasImgRef && (audioRefs > 0 || hasVidRef) {
		return orig, defaultFmt, feat, chars, &relayInputError{message: "seed-audio 1.5 does not allow mixing reference_image with audio or video references"}
	}

	if text != "" && vidRole == "dubbing_video" {
		return orig, defaultFmt, feat, chars, &relayInputError{message: "dubbing does not support text input"}
	}
	if text != "" {
		content = append(content, map[string]any{
			"type": "text",
			"text": text,
		})
	}
	if len(content) == 0 {
		return orig, defaultFmt, feat, chars, &relayInputError{message: "content or input text is required"}
	}

	feat = pricing.ExtractedFeatures{
		HasVideo:    hasVidRef,
		HasAudio:    audioRefs > 0,
		HasImageRef: hasImgRef,
	}
	switch {
	case vidRole == "dubbing_video":
		feat.Version = "dubbing"
	case feat.HasVideo:
		feat.Version = "ref_video"
	case feat.HasAudio || feat.HasImageRef:
		feat.Version = "ref_no_video"
	default:
		feat.Version = "text"
	}

	inAC, _ := rawMap["audio_config"].(map[string]any)
	inSR := numFromAny(rawMap["sample_rate"])
	if inSR <= 0 && inAC != nil {
		inSR = numFromAny(inAC["sample_rate"])
	}
	audioCfg := map[string]any{
		"sample_rate": normalizeVolcArkSampleRate(inSR, outFmt),
	}
	if feat.Version != "dubbing" && feat.Version != "separate" {
		if sr, ok := numFromAnyOk(rawMap["speech_rate"]); ok {
			audioCfg["speech_rate"] = clampIntRange(sr, -50, 100)
		} else if inAC != nil {
			if sr, ok := numFromAnyOk(inAC["speech_rate"]); ok {
				audioCfg["speech_rate"] = clampIntRange(sr, -50, 100)
			}
		} else if sp, ok := float64FromAny(rawMap["speed"]); ok && sp > 0 {
			// Map OpenAI speed [0.25..4.0] (1.0=normal) to Seed-Audio 1.5 speech_rate [-50..100] (0=normal).
			audioCfg["speech_rate"] = clampIntRange(int(math.Round((sp-1.0)*100)), -50, 100)
		}
		if lr, ok := numFromAnyOk(rawMap["loudness_rate"]); ok {
			audioCfg["loudness_rate"] = clampIntRange(lr, -50, 100)
		} else if inAC != nil {
			if lr, ok := numFromAnyOk(inAC["loudness_rate"]); ok {
				audioCfg["loudness_rate"] = clampIntRange(lr, -50, 100)
			}
		}
		if pr, ok := numFromAnyOk(rawMap["pitch_rate"]); ok {
			audioCfg["pitch_rate"] = clampIntRange(pr, -12, 12)
		} else if inAC != nil {
			if pr, ok := numFromAnyOk(inAC["pitch_rate"]); ok {
				audioCfg["pitch_rate"] = clampIntRange(pr, -12, 12)
			}
		}
	}

	out := map[string]any{
		"model":         upModel,
		"content":       content,
		"output_format": outFmt,
		"audio_config":  audioCfg,
	}
	if inc, ok := rawMap["include"]; ok && inc != nil {
		out["include"] = inc
	}
	if dc, ok := rawMap["dubbing_config"]; ok && dc != nil {
		out["dubbing_config"] = dc
	}
	if wm, ok := rawMap["watermark"].(bool); ok {
		out["watermark"] = wm
	} else if wmMap, ok := rawMap["watermark"].(map[string]any); ok {
		if b, ok := wmMap["aigc_watermark"].(bool); ok {
			out["watermark"] = b
		}
	}
	for _, k := range []string{"duration", "duration_seconds"} {
		if f, ok := float64FromAny(rawMap[k]); ok && f > 0 {
			d := decimal.NewFromFloat(f)
			feat.DurationSeconds = &d
			break
		}
	}

	b, mErr := json.Marshal(out)
	if mErr != nil {
		return orig, outFmt, feat, chars, mErr
	}
	return b, outFmt, feat, chars, nil
}

// buildVolcAudio10Body keeps backward compatibility for Seed-Audio 1.0 (openspeech POST /api/v3/tts/create).
func buildVolcAudio10Body(rawMap map[string]any, upModel string, orig []byte) ([]byte, string, error) {
	ac, _ := rawMap["audio_config"].(map[string]any)
	native := strFromMap(rawMap, "text_prompt") != ""
	if native && rawMap["output_format"] == nil && rawMap["response_format"] == nil && rawMap["format"] == nil {
		// The 1.0 native audio_config already uses the upstream dialect.
		out := maps.Clone(rawMap)
		out["model"] = upModel
		body, err := json.Marshal(out)
		return body, cmp.Or(strFromMap(ac, "format"), "mp3"), err
	}
	outFmt, err := volcAudioOutputFormat(rawMap, "mp3")
	if err != nil {
		return orig, "", err
	}
	var out map[string]any
	config := maps.Clone(ac)
	if config == nil {
		config = make(map[string]any)
	}
	if native {
		out = maps.Clone(rawMap)
	} else {
		out = map[string]any{"text_prompt": extractInboundAudioText(rawMap)}
		parts, _ := rawMap["content"].([]any)
		for _, part := range parts {
			m, _ := part.(map[string]any)
			if !strings.EqualFold(strFromMap(m, "type"), "text") {
				return orig, "", &relayInputError{message: "unsupported generation content"}
			}
		}
		for _, key := range []string{"references", "audio_urls", "audio_references", "video_url", "video_urls"} {
			if rawMap[key] != nil {
				return orig, "", &relayInputError{message: "unsupported generation references"}
			}
		}
		if config["sample_rate"] == nil {
			sr := numFromAny(rawMap["sample_rate"])
			if sr <= 0 {
				sr = 44100
			}
			config["sample_rate"] = sr
		}
		// The studio sends signed adjustments at the top level for both
		// Seed-Audio versions. Preserve explicit native audio_config values.
		for _, field := range []struct {
			key      string
			min, max int
		}{
			{"speech_rate", -50, 100},
			{"loudness_rate", -50, 100},
			{"pitch_rate", -12, 12},
		} {
			if config[field.key] == nil {
				value, _ := numFromAnyOk(rawMap[field.key])
				config[field.key] = clampIntRange(value, field.min, field.max)
			}
		}
	}
	out["model"] = upModel
	config["format"] = outFmt
	out["audio_config"] = config
	delete(out, "format")
	delete(out, "output_format")
	delete(out, "response_format")
	b, err := json.Marshal(out)
	return b, outFmt, err
}

// ParseVolcArkAudio15Response parses Volcengine Ark Seed-Audio 1.5 synchronous JSON responses and rounds duration_ms up to whole seconds.
func ParseVolcArkAudio15Response(raw []byte) (respID, firstAudioURL string, multiOrVideo bool, durationSec *decimal.Decimal, upstreamErr string) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return "", "", false, nil, ""
	}
	if errObj, ok := m["error"].(map[string]any); ok && errObj != nil {
		msg := strFromMap(errObj, "message", "code")
		if msg == "" {
			msg = "upstream audio generation error"
		}
		return "", "", false, nil, msg
	}
	if code, ok := numFromAnyOk(m["code"]); ok && code != 0 {
		return "", "", false, nil, cmp.Or(strFromMap(m, "message"), fmt.Sprintf("upstream error code=%d", code))
	}

	respID = strFromMap(m, "id", "request_id")
	if contentMap, ok := m["content"].(map[string]any); ok && contentMap != nil {
		if vu := strFromMap(contentMap, "video_url"); vu != "" {
			multiOrVideo = true
		}
		if subs, ok := contentMap["subtitles"].([]any); ok && len(subs) > 0 {
			multiOrVideo = true
		}
		if audios, ok := contentMap["audios"].([]any); ok && len(audios) > 0 {
			if len(audios) > 1 {
				multiOrVideo = true
			}
			if a0, ok := audios[0].(map[string]any); ok {
				firstAudioURL = strFromMap(a0, "url")
			}
		}
	}
	if firstAudioURL == "" {
		firstAudioURL = strFromMap(m, "url")
	}

	if u, ok := m["usage"].(map[string]any); ok && u != nil {
		for _, k := range []string{"duration_ms", "final_duration_ms"} {
			if f, ok := float64FromAny(u[k]); ok && f > 0 {
				d := decimal.NewFromFloat(math.Ceil(f / 1000.0))
				durationSec = &d
				break
			}
		}
	}
	if durationSec == nil {
		for _, k := range []string{"original_duration", "duration"} {
			if f, ok := float64FromAny(m[k]); ok && f > 0 {
				d := decimal.NewFromFloat(f)
				durationSec = &d
				break
			}
		}
	}
	return respID, firstAudioURL, multiOrVideo, durationSec, ""
}

func (r *Relay) downloadGeneratedAudio(ctx context.Context, audioURL string) ([]byte, string, error) {
	if !validMediaURL(audioURL) {
		return nil, "", errors.New("invalid audio url")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, audioURL, nil)
	if err != nil {
		return nil, "", err
	}
	client := r.guardedMediaClient(r.advancedAllowPrivate() || ByokAllowPrivateForTest)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	body := wrapCompressedBody(resp)
	defer body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("download generated audio failed: HTTP %d", resp.StatusCode)
	}
	data, err := readResponseBody(body, volcArkAudioDownloadLimit)
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", errInvalidOutput
	}
	return data, strings.TrimSpace(resp.Header.Get("Content-Type")), nil
}
