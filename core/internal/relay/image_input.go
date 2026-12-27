package relay

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"strconv"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
)

// A native batch count is just as binding as n. Reject disagreement
// instead of reserving and settling one image for a larger vendor batch.
func requestedImageCount(obj map[string]any) (int, bool) {
	params, _ := obj["parameters"].(map[string]any)
	sequential, _ := obj["sequential_image_generation_options"].(map[string]any)
	count := 0
	for _, v := range []any{obj["n"], params["n"], sequential["max_images"]} {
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

// Tagged references may be strings, {url: ...} or {image_url: ...}.
// Do not flatten, sort or deduplicate the request's original array.
func imageInputEncoding(obj map[string]any) (string, bool) {
	encoding := ""
	for _, key := range []string{"image", "images", "image_url", "image_urls", "image[]", "mask"} {
		v, exists := obj[key]
		if !exists || v == nil {
			continue
		}
		list, ok := v.([]any)
		if !ok {
			list = []any{v}
		}
		if len(list) == 0 || key == "mask" && len(list) != 1 {
			return "", false
		}
		for _, item := range list {
			ref, _ := forward.ParseMediaItem(item, "")
			kind := "json-url"
			if strings.HasPrefix(ref, "data:") {
				mimeType, data, found := strings.Cut(strings.TrimPrefix(ref, "data:"), ";base64,")
				if !found || !strings.HasPrefix(mimeType, "image/") || !validImageBase64(data, mimeType) {
					return "", false
				}
				kind = "json-inline"
			} else if !validMediaURL(ref) {
				if !validImageBase64(ref, "") {
					return "", false
				}
				kind = "json-base64"
			}
			if encoding == "" {
				encoding = kind
			} else if encoding != kind {
				encoding = "json-mixed"
			}
		}
	}
	return encoding, true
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
	return fields, n, images > 0 && masks <= 1 && strFromMap(fields, "model") != ""
}
