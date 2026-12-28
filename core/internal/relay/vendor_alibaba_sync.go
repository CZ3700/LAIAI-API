package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
)

// The original unprefixed handler accepts non-DashScope inputs and channels.
// Enable the native response extension there only on a configured DashScope
// route. Aliases require a native route and never use the OpenAI fallback.
func (r *Relay) HandleDashScopeImages(c *gin.Context) {
	r.handleImages(c, true)
}

// "ali" is a reserved native task provider, not a chat profile. The
// registry prohibits extensions from owning it. Only this opt-in native
// operation may use that alias without a converter.
func usesOperationExtension(c *gin.Context, ch *Channel) bool {
	if ch != nil && ch.Provider == "ali" && ch.Converter == "" &&
		c.Request.URL.Path == DashScopeMultimodal && VendorFamily(c.Request.Context()) == "alibaba" {
		return false
	}
	return usesExtension(ch)
}

func nativeDashScopeSync(ch *Channel, fwd *forward.ResolvedForward) bool {
	if fwd == nil || !AllowsDashScopeRoute(DashScopeMultimodal, fwd) {
		return false
	}
	switch ch.Provider {
	case "dashscope", "wan", "ali":
		return true
	}
	return false
}

func dashScopeSyncCount(c *gin.Context, raw []byte) (map[string]any, int, bool) {
	obj, ok := DecodeDashScope(raw)
	if !ok {
		return nil, 0, false
	}
	if _, exists := obj["callback_url"]; exists {
		return nil, 0, false
	}
	if opts, _ := obj["options"].(map[string]any); opts["callback_url"] != nil {
		return nil, 0, false
	}
	n, ok := DashScopeImageCount(obj, true)
	params, _ := obj["parameters"].(map[string]any)
	sseRequested := len(c.Request.Header.Values("X-DashScope-Sse")) != 0
	if !ok || sseRequested && (!dashScopeSSE(c) || params["enable_interleave"] != true) {
		return nil, 0, false
	}
	return obj, n, true
}

// Mirror nested pricing options only into the estimator's input. The native
// body is encoded separately and never receives compatibility fields.
func dashScopeSyncPricing(raw map[string]any) map[string]any {
	opts, _ := raw["parameters"].(map[string]any)
	p := maps.Clone(raw)
	for _, key := range []string{"prompt_extend", "layer_decomposition"} {
		if v, ok := opts[key]; ok {
			p[key] = v
		}
	}
	return p
}

func dashScopeSyncRoute(ch *Channel, rule *forward.ResolvedForward) (*Channel, *forward.ResolvedForward) {
	target := *ch
	target.BaseURL = DashScopeBaseURL(ch.BaseURL)
	if rule == nil {
		rule = &forward.ResolvedForward{TargetType: "dashscope_image", AuthType: forward.AuthBearer, UpstreamPath: DashScopeMultimodal}
	}
	return &target, rule
}

// A synchronous response has no durable task for a content proxy. Keep
// public image links, but download signed assets under the media guard
// without forwarding the caller's or channel's credentials.
func dashScopeSyncImages(ctx context.Context, client *http.Client, layout *DashScopeImages, limit int) (int, error) {
	remaining := maxJSONResponseBytes
	used := 0
	return layout.MapImages(func(ref string) (string, error) {
		if used >= limit {
			return "", errDashScopeImage
		}
		used++
		if !strings.ContainsAny(ref, "?#") {
			return ref, nil
		}
		b, err := downloadImageBytes(ctx, client, ref)
		if err != nil {
			return "", err
		}
		remaining -= base64.StdEncoding.EncodedLen(len(b))
		if remaining < 0 {
			return "", errDashScopeImage
		}
		return "data:" + http.DetectContentType(b) + ";base64," + base64.StdEncoding.EncodeToString(b), nil
	})
}

func (r *Relay) classifyDashScopeSync(ctx context.Context, id string, raw []byte, want int, allowPrivate bool) imageDelivery {
	bad := imageDelivery{state: "invalid_image_response"}
	layout, err := ParseDashScopeImages(raw)
	if err != nil {
		return bad
	}
	n, err := dashScopeSyncImages(ctx, r.guardedMediaClient(allowPrivate), layout, want)
	if err != nil || n == 0 {
		return bad
	}
	body, err := json.Marshal(gin.H{"request_id": id, "output": layout.PublicOutput(), "usage": layout.Usage(int64(n))})
	if err != nil || len(body) > maxJSONResponseBytes {
		return bad
	}
	state := "complete"
	if n < want {
		state = "partial"
	}
	return imageDelivery{raw: body, count: n, refs: n, state: state}
}
