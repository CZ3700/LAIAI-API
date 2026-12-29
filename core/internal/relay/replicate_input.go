package relay

import (
	"encoding/json"
	"strings"
)

// Only this known FLUX schema uses input and extra_fields as envelopes.
// Custom prediction models may use either name as an actual model input.
const fluxProModel = "black-forest-labs/flux-1.1-pro"

func wrappedFluxInput(obj map[string]any, model string) bool {
	_, input := obj["input"]
	_, extras := obj["extra_fields"]
	return model == fluxProModel && (input || extras)
}

func fluxParameter(key string, value any) bool {
	switch key {
	case "prompt", "aspect_ratio":
		text, ok := value.(string)
		return ok && strings.TrimSpace(text) != ""
	case "output_format":
		return value == "png" || value == "webp" || value == "jpg"
	case "prompt_upsampling":
		_, ok := value.(bool)
		return ok
	}
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	n, err := number.Int64()
	if err != nil {
		return false
	}
	switch key {
	case "seed":
		return true
	case "width", "height":
		return n >= 256 && n <= 1440 && n%32 == 0
	case "output_quality":
		return n >= 0 && n <= 100
	case "safety_tolerance":
		return n >= 1 && n <= 6
	}
	return false
}

// Decode from original bytes so duplicate fields cannot win by order, and
// large integer seeds don't pass through float64. Options are all scalars.
// The envelope must never be allowed to override model or output count.
func unpackFluxInput(data []byte) (map[string]any, *relayInputError) {
	bad := &relayInputError{"invalid or conflicting FLUX input parameters"}
	obj, ok := strictObject(data)
	if !ok {
		return nil, bad
	}
	for _, key := range []string{"n", "num_outputs", "num_images", "batch_size"} {
		if n, set := obj[key]; set && n != json.Number("1") {
			return nil, bad
		}
	}
	for _, key := range []string{"prompt", "aspect_ratio", "output_format", "prompt_upsampling", "output_quality", "seed", "safety_tolerance"} {
		if value, set := obj[key]; set && !fluxParameter(key, value) {
			return nil, bad
		}
	}
	for _, envelope := range []string{"input", "extra_fields"} {
		raw, set := obj[envelope]
		if !set {
			continue
		}
		fields, ok := raw.(map[string]any)
		if !ok {
			return nil, bad
		}
		for key, value := range fields {
			if !fluxParameter(key, value) {
				return nil, bad
			}
			if prior, found := obj[key]; found && prior != value {
				return nil, bad
			}
			obj[key] = value
		}
		delete(obj, envelope)
	}
	if !nonblank(obj["prompt"]) {
		return nil, bad
	}
	// Width and height only take effect in custom mode. Do not silently
	// discard either dimension or let a size option disagree with the ratio.
	_, w := obj["width"]
	_, h := obj["height"]
	ratio, set := obj["aspect_ratio"]
	if w || h || ratio == "custom" {
		if ratio != "custom" || !fluxParameter("width", obj["width"]) || !fluxParameter("height", obj["height"]) {
			return nil, bad
		}
	}
	if raw, given := obj["size"]; given {
		size, ok := raw.(string)
		if !ok {
			return nil, bad
		}
		if size != "" && size != "auto" {
			expected, known := replicateAspectRatio[size]
			if !known || set && expected != ratio {
				return nil, bad
			}
		}
	}
	return obj, nil
}
