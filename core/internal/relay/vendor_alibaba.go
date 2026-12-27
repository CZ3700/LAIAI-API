package relay

import (
	"net/url"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
)

const (
	dashScopeRoot       = "/api/v1/services/aigc/"
	DashScopeVideo      = dashScopeRoot + "video-generation/video-synthesis"
	DashScopeImageVideo = dashScopeRoot + "image2video/video-synthesis"
	DashScopeImage      = dashScopeRoot + "image-generation/generation"
	DashScopeImageEdit  = dashScopeRoot + "image2image/image-synthesis"
	DashScopeTextImage  = dashScopeRoot + "text2image/image-synthesis"
	DashScopeMultimodal = dashScopeRoot + "multimodal-generation/generation"
)

// DashScopeBaseURL removes the OpenAI-compatible suffix from a DashScope
// channel. Preserve custom reverse proxy prefixes and the selected origin.
func DashScopeBaseURL(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.RawPath != "" {
		return base
	}
	path := strings.TrimRight(u.Path, "/")
	for _, suffix := range []string{"/compatible-mode/v1", "/api/v1"} {
		if path, ok := strings.CutSuffix(path, suffix); ok {
			u.Path = path
			return u.String()
		}
	}
	return base
}

func ValidDashScopeID(id string) bool { return mediaTaskID.MatchString(id) }

func IsDashScopeImage(path string) bool {
	switch path {
	case DashScopeImage, DashScopeImageEdit, DashScopeTextImage, DashScopeMultimodal:
		return true
	}
	return false
}

// Aliases narrow the transport to an explicit native path. A video default
// inferred from the host name is not a valid replacement for an image request.
func AllowsDashScopeRoute(path string, fwd *forward.ResolvedForward) bool {
	if fwd == nil {
		return true
	}
	if fwd.IsCascade || fwd.UpstreamPath != path || fwd.AuthType != "" && fwd.AuthType != forward.AuthBearer {
		return false
	}
	if IsDashScopeImage(path) {
		return fwd.TargetType == "dashscope_image"
	}
	switch fwd.TargetType {
	case "dashscope", "ali", "wan":
		return true
	}
	return false
}

// DecodeDashScope keeps the exact JSON numbers on the wire. Validate selectors
// before resolving a model or reserving any money. Extension fields not used
// for admission remain in the original object.
func DecodeDashScope(raw []byte) (map[string]any, bool) {
	obj, ok := strictObject(raw)
	if !ok || !nonblank(obj["model"]) {
		return nil, false
	}
	input, ok := obj["input"].(map[string]any)
	if !ok || len(input) == 0 {
		return nil, false
	}
	params, has := obj["parameters"].(map[string]any)
	if _, exists := obj["parameters"]; exists && !has {
		return nil, false
	}
	for k := range obj {
		switch strings.ToLower(k) {
		case "model", "input", "parameters", "callback_url":
			if k != strings.ToLower(k) {
				return nil, false
			}
		case "draft_task_id", "content", "n", "duration", "resolution", "max_images":
			return nil, false
		}
	}
	for k := range params {
		switch strings.ToLower(k) {
		case "n", "duration", "resolution", "max_images", "size", "audio", "enable_sequential", "stream", "enable_interleave", "prompt_extend", "layer_decomposition", "quality":
			if k != strings.ToLower(k) {
				return nil, false
			}
		case "callback_url", "draft_task_id", "model":
			return nil, false
		}
	}
	if _, has := obj["callback_url"]; has && !nonblank(obj["callback_url"]) {
		return nil, false
	}
	return obj, true
}
