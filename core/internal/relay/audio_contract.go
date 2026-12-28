package relay

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"regexp"
	"strings"
	"unicode/utf8"
)

func audioText(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if text, ok := m[k].(string); ok && strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

// Every supplied TTS alias must agree with the exact text used for the
// hold, including whitespace. A mapping may not change the charged text.
func matchesSpeechText(m map[string]any, billed string) bool {
	if extractInboundAudioText(m) != billed || (hasNonEmptyContentArray(m) && speechContentText(m) != billed) {
		return false
	}
	params, _ := m["req_params"].(map[string]any)
	return cmp.Or(audioText(m, "input"), billed) == billed &&
		cmp.Or(audioText(m, "prompt"), billed) == billed &&
		cmp.Or(audioText(m, "text_prompt"), billed) == billed &&
		cmp.Or(audioText(params, "text"), billed) == billed
}

func speechOutputFormat(m map[string]any) string {
	params, _ := m["req_params"].(map[string]any)
	audio, _ := params["audio_params"].(map[string]any)
	return cmp.Or(strFromMap(audio, "format"), strFromMap(m, "response_format", "output_format"), "mp3")
}

// Native and compatible selectors can coexist when they describe the same
// request. A partially specified native envelope is completed by the encoder.
func validateTTSOptions(m map[string]any) *relayInputError {
	params, ok := m["req_params"].(map[string]any)
	if !ok && m["req_params"] != nil {
		return &relayInputError{"invalid req_params"}
	}
	audio, ok := params["audio_params"].(map[string]any)
	if !ok && params["audio_params"] != nil {
		return &relayInputError{"invalid audio_params"}
	}
	want := speechOutputFormat(m)
	for _, value := range []any{m["response_format"], m["output_format"], audio["format"]} {
		if value == nil {
			continue
		}
		v, ok := value.(string)
		if !ok || !strings.EqualFold(strings.TrimSpace(v), want) {
			return &relayInputError{"conflicting speech output formats"}
		}
	}
	if voice, speaker := strFromMap(m, "voice"), strFromMap(params, "speaker"); voice != "" && speaker != "" && voice != speaker {
		return &relayInputError{"conflicting speech voices"}
	}
	return nil
}

func audioLimitError(limit int) *relayInputError {
	return &relayInputError{message: fmt.Sprintf("audio input exceeds the limit of %d characters", limit)}
}

func speechCharacterLimit(target, model string, capability *mediaCapability) int {
	limit := 0
	switch {
	case target == "volcengine_ark_audio", strings.Contains(model, "seed-audio-1-5"), strings.Contains(model, "seed-audio-1.5"):
		limit = volcArkAudioMaxPromptRunes
	case target == "volcengine_audio_gen", model == "seed-audio-1.0":
		limit = 3000
	}
	if capability != nil && capability.MaxChars > 0 && (limit == 0 || capability.MaxChars < limit) {
		limit = capability.MaxChars
	}
	return limit
}

// The mapped request can carry a native text_prompt or req_params.text
// in addition to the compatibility input. A short alias cannot bypass the
// verified limit of the field that the vendor actually consumes.
func speechExceedsLimit(body []byte, chars int64, limit int) bool {
	if chars > int64(limit) {
		return true
	}
	var fields struct {
		Text   string `json:"text_prompt"`
		Params struct {
			Text string `json:"text"`
		} `json:"req_params"`
	}
	return json.Unmarshal(body, &fields) != nil || utf8.RuneCountInString(fields.Text) > limit || utf8.RuneCountInString(fields.Params.Text) > limit
}

// Parse the whole form before dispatch so duplicate model/format fields,
// truncated files, or an empty upload cannot be forwarded with a guessed price.
func speechForm(body []byte, ct string) (model, format string, ok bool) {
	typ, params, err := mime.ParseMediaType(ct)
	if err != nil || typ != "multipart/form-data" || params["boundary"] == "" {
		return
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	file := false
	for {
		part, e := reader.NextRawPart()
		if e == io.EOF {
			break
		}
		if e != nil {
			return
		}
		switch part.FormName() {
		case "file":
			n, err := io.Copy(io.Discard, part)
			if err != nil || n == 0 || file || part.FileName() == "" {
				return
			}
			file = true
		case "model", "response_format":
			data, err := readResponseBody(part, 65536)
			if err != nil || part.FileName() != "" || !utf8.Valid(data) {
				return
			}
			value := strings.TrimSpace(string(data))
			if value == "" {
				return
			}
			if part.FormName() == "model" {
				if model != "" {
					return
				}
				model = value
			} else {
				if format != "" {
					return
				}
				format = value
			}
		}
	}
	if format == "" {
		format = "json"
	}
	return model, format, file && model != ""
}

func supportedTranscription(ch *Channel, org uint64, model, action, format string) bool {
	switch format {
	case "text", "json", "verbose_json", "srt", "vtt":
	default:
		return false
	}
	// Keep known synchronous formats. New provider/format pairs can be
	// admitted only by the exact model, org and configuration that passed.
	switch model {
	case "whisper-1":
		return true
	case "gpt-4o-transcribe", "gpt-4o-mini-transcribe":
		return action == "transcriptions" && (format == "text" || format == "json")
	}
	return format == "json" || format == "text" || mediaCapabilityFor(ch, org, model, "stt-v1", action, "multipart", format) != nil
}

var (
	srtCue = regexp.MustCompile(`(?m)^\d+\r?\n\d{2,}:\d{2}:\d{2},\d{3} --> \d{2,}:\d{2}:\d{2},\d{3}`)
	vttCue = regexp.MustCompile(`(?m)^(\d{2,}:)?\d{2}:\d{2}\.\d{3} --> (\d{2,}:)?\d{2}:\d{2}\.\d{3}`)
)

func validTranscription(raw []byte, ct, format string) bool {
	data := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if len(data) == 0 || !utf8.Valid(data) {
		return false
	}
	typ, _, _ := mime.ParseMediaType(ct)
	isJSON := typ == "application/json" || strings.HasSuffix(typ, "+json")
	switch format {
	case "json", "verbose_json":
		var env map[string]json.RawMessage
		var text *string
		if !isJSON || json.Unmarshal(data, &env) != nil || mediaBusinessError(env) || json.Unmarshal(env["text"], &text) != nil || text == nil {
			return false
		}
		if format == "verbose_json" {
			var segments []json.RawMessage
			return json.Unmarshal(env["segments"], &segments) == nil && segments != nil || json.Unmarshal(env["words"], &segments) == nil && segments != nil
		}
		return true
	case "text":
		if typ != "text/plain" || bytes.HasPrefix(data, []byte("<html")) {
			return false
		}
		var envelope map[string]json.RawMessage
		return data[0] != '{' || json.Unmarshal(data, &envelope) != nil || !mediaBusinessError(envelope)
	case "srt":
		return (typ == "application/x-subrip" || typ == "text/plain" || typ == "text/srt") && srtCue.Match(data)
	case "vtt":
		return (typ == "text/vtt" || typ == "text/plain") && bytes.HasPrefix(data, []byte("WEBVTT")) && vttCue.Match(data)
	}
	return false
}
