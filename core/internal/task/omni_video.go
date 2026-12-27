package task

import (
	"math"
	"strconv"
	"strings"
)

const (
	omniVideoVersion = "vertex-omni-v1beta1"
	omniVideoAction  = "text_to_video"
)

// This is a priced, durable video action. The client supplies no project,
// object-store destination, tool calls, interaction ID or retention policy.
func omniVideoInput(model, prompt string, fields map[string]any) (SubmitInput, error) {
	var empty SubmitInput
	if err := validateVendorFields(fields, "duration ratio resolution size seed"); err != nil {
		return empty, err
	}
	duration := 8
	if v, ok := fields["duration"]; ok {
		n, valid := hostedSeconds(v)
		if !valid || n < 3 || n > 15 || model != "gemini-omni-1.2-flash" && n > 10 {
			return empty, unsupportedField("duration")
		}
		duration = n
	}
	ratio, res := "16:9", "720p"
	if size, ok := fields["size"].(string); ok {
		if fields["ratio"] != nil || fields["resolution"] != nil {
			return empty, unsupportedField("size")
		}
		switch size {
		case "640x360", "360x640":
			res = "360p"
		case "1280x720", "720x1280":
		case "1920x1080", "1080x1920":
			res = "1080p"
		case "3840x2160", "2160x3840":
			res = "4k"
		default:
			return empty, unsupportedField("size")
		}
		switch size {
		case "360x640", "720x1280", "1080x1920", "2160x3840":
			ratio = "9:16"
		}
	}
	if explicit, ok := fields["ratio"].(string); ok {
		if explicit != "16:9" && explicit != "9:16" {
			return empty, unsupportedField("ratio")
		}
		ratio = explicit
	}
	if explicit, ok := fields["resolution"].(string); ok {
		res = strings.ToLower(explicit)
		switch res {
		case "360p", "720p", "1080p", "4k":
		default:
			return empty, unsupportedField("resolution")
		}
	}
	if model == "gemini-omni-flash-preview" && res != "720p" {
		return empty, unsupportedField("resolution")
	}
	params := map[string]any{"duration": float64(duration), "resolution": res, "ratio": ratio}
	config := map[string]any{"video_config": map[string]any{"task": omniVideoAction}}
	if v, ok := fields["seed"]; ok {
		n, valid := hostedExactNumber(v)
		if !valid || n < 0 || n > math.MaxUint32 || n != math.Trunc(n) || model != "gemini-omni-1.2-flash" {
			return empty, unsupportedField("seed")
		}
		config["seed"], params["seed"] = n, n
	}
	format := map[string]any{"type": "video", "delivery": "inline", "aspect_ratio": ratio, "resolution": res, "duration": strconv.Itoa(duration) + "s"}
	content := []any{map[string]any{"type": "text", "text": prompt}}
	body := map[string]any{"model": model, "input": content, "response_format": []any{format}, "generation_config": config, "store": true, "background": true}
	return SubmitInput{Model: model, Action: "generate", Params: params, Content: content, RawBody: body}, nil
}

func (a *nativeVeoTask) interactionName(body map[string]any) string {
	if v, ok := body["object"]; ok && v != "interaction" {
		return ""
	}
	if v, ok := body["model"]; ok && v != a.model {
		return ""
	}
	id, _ := body["id"].(string)
	return a.target.Resource + "/" + id
}

func cleanOmniResult(obj map[string]any) bool {
	if obj["error"] != nil || obj["success"] == false {
		return false
	}
	if obj["errors"] == nil {
		return true
	}
	list, ok := obj["errors"].([]any)
	return ok && len(list) == 0
}

func completeOmniOutput(obj map[string]any) bool {
	return cleanOmniResult(obj) && (obj["status"] == nil || obj["status"] == "completed") &&
		(obj["finished"] == nil || obj["finished"] == true)
}

// Only a completed model output can supply an artifact. In particular an
// echoed input, thought, foreign operation or partial result cannot settle it.
func (a *nativeVeoTask) interactionResult(body map[string]any) (QueryResult, string, error) {
	name := a.interactionName(body)
	if name != a.operation || !a.accepts(name) || body["error"] != nil {
		return QueryResult{}, "", errRemoteConflict
	}
	status, _ := body["status"].(string)
	// Only a declared failure may carry the provider's error list.
	if status == "completed" {
		if !completeOmniOutput(body) {
			return QueryResult{}, "", errRemoteConflict
		}
	} else if status != "failed" && !cleanOmniResult(body) {
		return QueryResult{}, "", errRemoteConflict
	}
	steps, valid := body["steps"].([]any)
	if !valid && body["steps"] != nil {
		return QueryResult{}, "", errRemoteConflict
	}
	var data string
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			return QueryResult{}, "", errRemoteConflict
		}
		if step["type"] != "model_output" {
			continue
		}
		if !completeOmniOutput(step) {
			return QueryResult{}, "", errRemoteConflict
		}
		content, ok := step["content"].([]any)
		if !ok {
			return QueryResult{}, "", errRemoteConflict
		}
		for _, v := range content {
			part, ok := v.(map[string]any)
			if !ok || !completeOmniOutput(part) {
				return QueryResult{}, "", errRemoteConflict
			}
			if part["type"] != "video" {
				continue
			}
			clip, _ := part["data"].(string)
			if data != "" || clip == "" || status != "completed" || part["mime_type"] != "video/mp4" || part["uri"] != nil {
				return QueryResult{}, "", errRemoteConflict
			}
			data = clip
		}
	}
	switch status {
	case "in_progress", "queued":
		return QueryResult{Status: StatusRunning}, "", nil
	case "failed":
		return QueryResult{Status: StatusFailed, FailReason: "upstream video generation failed"}, "", nil
	case "cancelled":
		return QueryResult{Status: StatusCancelled, ProviderCancelled: true}, "", nil
	case "completed":
		return inlineVertexVideo(name, "video/mp4", data, decodeOmniVideo)
	default:
		return QueryResult{}, "", errRemoteConflict
	}
}
