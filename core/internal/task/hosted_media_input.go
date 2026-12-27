package task

import (
	"maps"
	"math"
	"strconv"
	"strings"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// A media generation is a single prompt. Neither prior assistant output
// nor a tool invocation can be safely flattened into that prompt.
func mediaPrompt(input any) (string, bool) {
	if text, ok := input.(string); ok {
		return text, strings.TrimSpace(text) != ""
	}
	list, ok := input.([]any)
	if !ok || len(list) == 0 || len(list) > 128 {
		return "", false
	}
	var parts []string
	textPart := func(item any) bool {
		part, ok := item.(map[string]any)
		text, valid := part["text"].(string)
		if !ok || len(part) != 2 || part["type"] != "input_text" || !valid || strings.TrimSpace(text) == "" {
			return false
		}
		parts = append(parts, text)
		return true
	}
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			return "", false
		}
		if textPart(item) {
			continue
		}
		if obj["role"] != "user" || validateVendorFields(obj, "role type content") != nil {
			return "", false
		}
		if tag, ok := obj["type"]; ok && tag != "message" {
			return "", false
		}
		switch content := obj["content"].(type) {
		case string:
			if strings.TrimSpace(content) == "" {
				return "", false
			}
			parts = append(parts, content)
		case []any:
			if len(content) == 0 || len(content) > 128 {
				return "", false
			}
			for _, entry := range content {
				if !textPart(entry) {
					return "", false
				}
			}
		default:
			return "", false
		}
	}
	return strings.Join(parts, "\n"), len(parts) > 0
}

func hostedSeconds(field any) (int, bool) {
	if text, ok := field.(string); ok {
		n, err := strconv.Atoi(text)
		return n, err == nil && n > 0 && n <= 600 && text == strconv.Itoa(n)
	}
	n, ok := jsonFloat(field)
	return int(n), ok && n >= 1 && n <= 600 && math.Trunc(n) == n
}

func hostedInput(vendor, model, prompt string, fields map[string]any) (SubmitInput, error) {
	var empty SubmitInput
	if strings.TrimSpace(prompt) == "" {
		return empty, unsupportedField("prompt")
	}
	fields = maps.Clone(fields)
	if fields == nil {
		fields = map[string]any{}
	}
	// One semantic input has exactly one spelling after conversion.
	for _, alias := range [][2]string{{"seconds", "duration"}, {"aspect_ratio", "ratio"}} {
		if v, ok := fields[alias[0]]; ok {
			if _, exists := fields[alias[1]]; exists {
				return empty, unsupportedField(alias[0])
			}
			fields[alias[1]] = v
			delete(fields, alias[0])
		}
	}
	if v, ok := fields["duration"]; ok {
		n, valid := hostedSeconds(v)
		if !valid {
			return empty, unsupportedField("duration")
		}
		fields["duration"] = float64(n)
	}
	for _, field := range []string{"size", "resolution", "ratio"} {
		if value, ok := fields[field]; ok {
			s, valid := value.(string)
			if !valid || len(s) > 64 || strings.TrimSpace(s) == "" {
				return empty, unsupportedField(field)
			}
		}
	}
	switch vendor {
	case "sunoapi":
		if model != "suno_music" && model != "suno_lyrics" {
			return empty, errUnsupportedAction
		}
		if validateVendorFields(fields, "make_instrumental gpt_description_prompt tags negative_tags title mv") != nil {
			return empty, errUnsupportedAction
		}
		fields["prompt"] = prompt
		in, ok := decodeSuno(strings.TrimPrefix(model, "suno_"), fields)
		if !ok {
			return empty, errUnsupportedAction
		}
		return in, nil
	case "google", "vertex-ai":
		if vendor == "vertex-ai" && relay.IsVertexOmni(model) {
			return omniVideoInput(model, prompt, fields)
		}
		names := map[string]string{"ratio": "aspectRatio", "duration": "durationSeconds", "resolution": "resolution", "seed": "seed", "negative_prompt": "negativePrompt", "generate_audio": "generateAudio"}
		params := map[string]any{}
		for k, v := range fields {
			if names[k] == "" {
				return empty, unsupportedField(k)
			}
			params[names[k]] = v
		}
		op := videoOperation{model: model, version: googleVideoVersion}
		if vendor == "vertex-ai" {
			op.version = vertexVideoVersion
		}
		in, ok := op.input(map[string]any{"instances": []any{map[string]any{"prompt": prompt}}, "parameters": params})
		if !ok {
			return empty, errUnsupportedAction
		}
		in.Action = "generate"
		return in, nil
	case "xai":
		if validateVendorFields(fields, "duration ratio resolution") != nil {
			return empty, errUnsupportedAction
		}
		if ratio, exists := fields["ratio"]; exists {
			fields["aspect_ratio"] = ratio
			delete(fields, "ratio")
		}
		fields["model"], fields["prompt"] = model, prompt
		return xaiInput("/v1/videos/generations", fields)
	case "jimeng":
		if validateVendorFields(fields, "frames ratio seed") != nil {
			return empty, errUnsupportedAction
		}
		if ratio, exists := fields["ratio"]; exists {
			fields["aspect_ratio"] = ratio
			delete(fields, "ratio")
		}
		fields["req_key"], fields["prompt"] = model, prompt
		in, err := jimengInput(fields)
		in.Action = "generate"
		return in, err
	}
	allowed, known := map[string]string{
		"sora":    "duration size",
		"doubao":  "duration resolution ratio seed generate_audio watermark",
		"alibaba": "duration resolution size seed watermark negative_prompt",
		"vidu":    "duration resolution ratio seed",
		"kling":   "duration ratio",
		"hailuo":  "duration resolution",
	}[vendor]
	if !known {
		return empty, errUnsupportedAction
	}
	if err := validateVendorFields(fields, allowed); err != nil {
		return empty, err
	}
	for _, k := range []string{"generate_audio", "watermark"} {
		if v, exists := fields[k]; exists {
			if _, ok := v.(bool); !ok {
				return empty, unsupportedField(k)
			}
		}
	}
	if v, exists := fields["seed"]; exists {
		n, ok := jsonFloat(v)
		if !ok || n < -1 || n > math.MaxUint32 || math.Trunc(n) != n {
			return empty, unsupportedField("seed")
		}
	}
	if v, exists := fields["negative_prompt"]; exists {
		if _, ok := v.(string); !ok {
			return empty, unsupportedField("negative_prompt")
		}
	}
	content := []any{map[string]any{"type": "text", "text": prompt}}
	fields["prompt"] = prompt
	return SubmitInput{Action: "generate", Model: model, Content: content, Params: fields, RawBody: maps.Clone(fields)}, nil
}
