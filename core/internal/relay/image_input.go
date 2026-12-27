package relay

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"strconv"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/pricing"
)

// A native batch count is just as binding as n. Reject disagreement
// instead of reserving and settling one image for a larger vendor batch.
func requestedImageCount(obj map[string]any) (int, bool) {
	params, _ := obj["parameters"].(map[string]any)
	sequential, _ := obj["sequential_image_generation_options"].(map[string]any)
	var candidates any
	if raw, exists := firstMapAny(obj, "generationConfig", "generation_config"); exists {
		config, ok := raw.(map[string]any)
		_, camel := obj["generationConfig"]
		_, snake := obj["generation_config"]
		_, long := config["candidateCount"]
		_, short := config["candidate_count"]
		if !ok || camel && snake || long && short {
			return 0, false
		}
		candidates, _ = firstMapAny(config, "candidateCount", "candidate_count")
		if (long || short) && candidates == nil {
			return 0, false
		}
	}
	count := 0
	for _, v := range []any{obj["n"], params["n"], sequential["max_images"], candidates} {
		if v == nil {
			continue
		}
		n, ok := v.(float64)
		if !ok || n < 1 || n != float64(int(n)) || count != 0 && int(n) != count {
			return 0, false
		}
		count = int(n)
	}
	return max(1, count), true
}

// All image encoders see the same validated references. Only route to an
// encoder that can express this particular request without losing a control.
func checkImageConversion(m map[string]any, encoding, target string) *relayInputError {
	nativeGemini := m["contents"] != nil
	dropsMask := target == "kling" || target == "dashscope_image" && m["input"] == nil ||
		target == "gemini_image" && !nativeGemini
	if dropsMask && imageHasMask(m) {
		return &relayInputError{"this image adapter does not support masks"}
	}
	if target != "gemini_image" || nativeGemini {
		return nil
	}
	if encoding != "" && encoding != "json-inline" {
		return &relayInputError{"this image adapter requires inline images"}
	}
	input, _ := m["input"].(map[string]any)
	p, nested := strFromMap(m, "prompt"), strFromMap(input, "prompt")
	if input["messages"] != nil || p == "" && nested == "" || p != "" && nested != "" && p != nested {
		return &relayInputError{"missing or conflicting image prompt"}
	}
	size := imageOption(m, "size")
	quality := imageOption(m, "quality")
	if quality != "" && quality != "auto" || size != "" && size != "auto" && !isResolutionTierLike(size) && !strings.Contains(size, ":") {
		return &relayInputError{"this image adapter cannot preserve the requested size or quality"}
	}
	ratio := strFromMap(m, "ratio", "aspect_ratio", "aspectRatio")
	for _, key := range []string{"ratio", "aspect_ratio", "aspectRatio"} {
		if v := strFromMap(m, key); v != "" && v != ratio {
			return &relayInputError{"conflicting image aspect ratios"}
		}
	}
	resolution := imageOption(m, "resolution")
	if strings.Contains(size, ":") && ratio != "" && ratio != size || isResolutionTierLike(size) && resolution != "" && !strings.EqualFold(size, resolution) {
		return &relayInputError{"conflicting image dimensions"}
	}
	if _, exists := firstMapAny(m, "generationConfig", "generation_config"); exists {
		return &relayInputError{"generationConfig requires native image contents"}
	}
	return nil
}

// An internal type keeps the multipart reference count separate from
// untrusted JSON fields. Only the actual file parts contribute to this count.
type uploadedImages int64

// Validation and feature extraction must see the same nested reference
// fields. Traverse the original request in place, without rewriting it.
func imageSources(obj map[string]any) []map[string]any {
	sources := []map[string]any{obj}
	input, ok := obj["input"].(map[string]any)
	if !ok {
		return sources
	}
	sources = append(sources, input)
	messages, _ := input["messages"].([]any)
	for _, v := range messages {
		msg, _ := v.(map[string]any)
		parts, _ := msg["content"].([]any)
		for _, part := range parts {
			if source, ok := part.(map[string]any); ok {
				sources = append(sources, source)
			}
		}
	}
	return sources
}

func visitImageRefs(obj map[string]any, visit func(any, bool) bool) bool {
	masks := 0
	for _, source := range imageSources(obj) {
		for _, key := range []string{"image", "images", "image_url", "image_urls", "img_url", "image[]", "mask"} {
			v := source[key]
			if v == nil {
				continue
			}
			list, ok := v.([]any)
			if !ok {
				list = []any{v}
			}
			if len(list) == 0 {
				return false
			}
			if key == "mask" {
				masks += len(list)
				if masks > 1 {
					return false
				}
			}
			for _, ref := range list {
				if !visit(ref, key == "mask") {
					return false
				}
			}
		}
	}
	return true
}

// Native and compatibility fields can coexist. If both describe the same
// option they must agree before selecting a value for the hold or delivery.
func consistentImageOptions(obj map[string]any) bool {
	params, _ := obj["parameters"].(map[string]any)
	for _, key := range []string{"size", "resolution", "quality", "response_format"} {
		a, b := strFromMap(obj, key), strFromMap(params, key)
		if a == "" || b == "" || strings.EqualFold(a, b) {
			continue
		}
		if key == "size" && len(a) <= 32 && len(b) <= 32 && !strings.ContainsAny(a+b, "eE") {
			if pixels := pricing.NormalizePixelSize(a); pixels != "" && pixels == pricing.NormalizePixelSize(b) {
				continue
			}
		}
		return false
	}
	return true
}

func imageInputEncoding(obj map[string]any) (string, bool) {
	if !consistentImageOptions(obj) {
		return "", false
	}
	encoding := ""
	valid := visitImageRefs(obj, func(item any, mask bool) bool {
		ref, _ := forward.ParseMediaItem(item, "")
		kind := "json-url"
		if strings.HasPrefix(ref, "data:") {
			typ, data, found := strings.Cut(strings.TrimPrefix(ref, "data:"), ";base64,")
			if !found || !strings.HasPrefix(typ, "image/") || !validImageBase64(data, typ) {
				return false
			}
			kind = "json-inline"
		} else if !validMediaURL(ref) {
			if !validImageBase64(ref, "") {
				return false
			}
			kind = "json-base64"
		}
		if encoding == "" {
			encoding = kind
		} else if encoding != kind {
			encoding = "json-mixed"
		}
		return true
	})
	return encoding, valid
}

// Reuse the validated traversal when an adapter rebuilds the request.
// Preserve caller order and repeated inputs, excluding the separate mask.
func imageReferences(obj map[string]any) []string {
	var refs []string
	visitImageRefs(obj, func(item any, mask bool) bool {
		if !mask {
			ref, _ := forward.ParseMediaItem(item, "")
			refs = append(refs, ref)
		}
		return true
	})
	return refs
}

func clearImageAliases(obj map[string]any) {
	for _, key := range []string{"image", "images", "image_url", "image_urls", "img_url", "image[]"} {
		delete(obj, key)
	}
}

func imageHasMask(obj map[string]any) bool {
	for _, source := range imageSources(obj) {
		if source["mask"] != nil {
			return true
		}
	}
	return false
}

func imageOption(obj map[string]any, key string) string {
	if params, ok := obj["parameters"].(map[string]any); ok {
		if s := strFromMap(params, key); s != "" {
			return s
		}
	}
	return strFromMap(obj, key)
}

func parseImageForm(body []byte, ct string) (map[string]any, int, bool) {
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		return nil, 0, false
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	fields := map[string]any{}
	n, images, masks := 1, 0, 0
	for {
		part, e := reader.NextRawPart()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, 0, false
		}
		name := part.FormName()
		value, e := io.ReadAll(part)
		if e != nil {
			return nil, 0, false
		}
		switch name {
		case "image", "image[]", "mask":
			if !validImageBytes(value, part.Header.Get("Content-Type")) {
				return nil, 0, false
			}
			if name == "mask" {
				masks++
			} else {
				images++
			}
		case "model", "n", "size", "quality", "response_format":
			if part.FileName() != "" || fields[name] != nil {
				return nil, 0, false
			}
			fields[name] = strings.TrimSpace(string(value))
			if name == "n" {
				n, e = strconv.Atoi(fields[name].(string))
				if e != nil || n < 1 {
					return nil, 0, false
				}
			}
		}
	}
	fields["image"] = uploadedImages(images)
	return fields, n, images > 0 && masks <= 1 && strFromMap(fields, "model") != ""
}
