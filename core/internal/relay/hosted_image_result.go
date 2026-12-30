package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"strings"
)

func validImageResponse(ch *Channel, hosted *hostedImage, resp *http.Response) bool {
	typ := resp.Header.Get("Content-Type")
	if hosted == nil {
		return !ch.EnforcesStrictResponse() || IsLLMContentType(typ)
	}
	// A 202 receipt cannot complete the synchronous operation.
	mediaType, _, err := mime.ParseMediaType(typ)
	return resp.StatusCode == http.StatusOK && err == nil && (mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"))
}

// A URL is insufficient if its envelope or the item itself reports a
// failure or an in-progress operation.
func (h *hostedImage) complete(obj map[string]any) bool {
	if obj == nil || obj["task_id"] != nil || obj["error"] != nil || obj["errors"] != nil || obj["code"] != nil ||
		obj["success"] != nil && obj["success"] != true {
		return false
	}
	if model, exists := obj["model"]; exists && (model != h.upstream || h.upstream == "") {
		return false
	}
	for _, key := range []string{"finished", "done"} {
		if value, exists := obj[key]; exists && value != true {
			return false
		}
	}
	for _, key := range []string{"status", "task_status"} {
		if value, exists := obj[key]; exists {
			status, _ := value.(string)
			switch strings.ToLower(status) {
			case "completed", "succeeded", "success":
			default:
				return false
			}
		}
	}
	return true
}

// Synchronous bindings have no task receipt or artifact proxy. Select only
// the expected native result and never expose a provider's raw envelope.
func (h *hostedImage) resultURLs(raw []byte) []string {
	top, ok := strictObject(raw)
	if !ok || !h.complete(top) {
		return nil
	}
	if h.vendor == "doubao" {
		// The standard Seedream host requests one non-sequential image.
		items, _ := top["data"].([]any)
		if top["output"] != nil || len(items) != 1 {
			return nil
		}
		item, _ := items[0].(map[string]any)
		ref, _ := item["url"].(string)
		if !h.complete(item) || item["b64_json"] != nil || ref == "" {
			return nil
		}
		return []string{ref}
	}
	out, _ := top["output"].(map[string]any)
	if !h.complete(out) || top["data"] != nil {
		return nil
	}
	layout, err := decodeDashScopeImages(top, false, h)
	if err != nil {
		return nil
	}
	var refs []string
	for _, choice := range layout.Choices {
		for _, part := range choice.Message.Content {
			if part.Image != "" {
				refs = append(refs, part.Image)
			}
		}
	}
	return refs
}

func (r *Relay) hostedImageResult(ctx context.Context, h *hostedImage, raw []byte, allowPrivate bool) imageDelivery {
	bad := imageDelivery{state: "image_invalid"}
	if imageRefusal(raw) {
		return imageDelivery{state: "image_refused"}
	}
	refs := h.resultURLs(raw)
	if len(refs) == 0 || len(refs) > h.n {
		return bad
	}
	remaining := maxJSONResponseBytes
	var data []map[string]string
	result := imageDelivery{state: "complete"}
	for _, ref := range refs {
		if !hostedImageURL(ref, allowPrivate) {
			continue
		}
		// Only public URLs may cross this boundary. For inline delivery
		// download without caller or channel credentials and validate bytes.
		signed := strings.Contains(ref, "?")
		if h.format != "b64_json" && !signed && hostedImageURL(ref, false) {
			result.refs++
			data = append(data, map[string]string{"url": ref})
			continue
		}
		if h.format == "url" {
			continue
		}
		file, err := downloadImageBytes(ctx, r.guardedMediaClient(allowPrivate), ref)
		if err != nil {
			continue
		}
		remaining -= base64.StdEncoding.EncodedLen(len(file))
		if remaining < 0 {
			break
		}
		data = append(data, map[string]string{"b64_json": base64.StdEncoding.EncodeToString(file)})
	}
	if len(data) == 0 {
		return bad
	}
	result.raw, _ = json.Marshal(map[string]any{"created": r.Now().Unix(), "data": data})
	if len(result.raw) > maxJSONResponseBytes {
		return bad
	}
	result.count = len(data)
	if result.count < h.n {
		result.state = "partial"
	}
	return result
}
