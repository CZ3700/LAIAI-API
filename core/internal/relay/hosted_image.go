package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
)

// The task service owns only the startup bindings. No asynchronous task,
// workflow or second admission is created by a synchronous image request.
type imageHosts interface {
	HostedImageVendor(model, operation string) string
}

type hostedImage struct {
	vendor  string
	upstream string
	fields  map[string]any
	n, refs int
	format  string
}

func (r *Relay) hostedImage(c *gin.Context, model string, body []byte, n int) (*hostedImage, bool) {
	hosts, ok := r.MediaResponses.(imageHosts)
	if !ok {
		return nil, true
	}
	var op string
	switch c.Request.URL.Path {
	case "/v1/images/generations":
		op = "image_generate"
	case "/v1/images/edits":
		op = "image_edit"
	default:
		return nil, true
	}
	vendor := hosts.HostedImageVendor(model, op)
	if vendor == "" {
		return nil, true
	}
	h := &hostedImage{vendor: vendor, n: n}
	typ, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	switch {
	case err == nil && typ == "application/json":
		h.fields, ok = strictObject(body)
	case err == nil && typ == "multipart/form-data" && op == "image_edit":
		h.fields, ok = hostedImageForm(body, params["boundary"])
	default:
		ok = false
	}
	if !ok || !h.validFields(model, op == "image_edit") {
		relayErr(c, http.StatusBadRequest, "unsupported image input or output options")
		return nil, false
	}
	if h.vendor == "doubao" && h.fields["size"] == nil {
		h.fields["size"] = "2k"
	}
	return h, true
}

// parseImageForm has validated every file, including its decoded format and
// dimensions. Only bound edits need to inline those bytes. Read all parts
// again so a mask or an ignored form field cannot disappear in conversion.
func hostedImageForm(body []byte, boundary string) (map[string]any, bool) {
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	fields := map[string]any{}
	var images []any
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		name := part.FormName()
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, false
		}
		if name == "image" || name == "image[]" {
			if len(images) >= 14 || part.FileName() == "" {
				return nil, false
			}
			images = append(images, "data:"+http.DetectContentType(data)+";base64,"+base64.StdEncoding.EncodeToString(data))
			continue
		}
		if fields[name] != nil || part.FileName() != "" || !utf8.Valid(data) {
			return nil, false
		}
		fields[name] = string(data)
		if name == "n" {
			fields[name] = json.Number(data)
		}
	}
	fields["image"] = images
	return fields, true
}

// Only the standard selectors with an exact mapping reach a native builder.
// The ordinary image parser already checked the image bytes. In particular,
// objects containing extra per-image controls cannot be reduced to URLs.
func (h *hostedImage) validFields(model string, edit bool) bool {
	if h.fields["model"] != model || !nonblank(h.fields["prompt"]) {
		return false
	}
	for key, value := range h.fields {
		switch key {
		case "model", "prompt":
		case "n":
			if value != json.Number(strconv.Itoa(h.n)) {
				return false
			}
		case "size":
			if !nonblank(value) {
				return false
			}
		case "response_format":
			if value != "url" && value != "b64_json" {
				return false
			}
			h.format = value.(string)
			delete(h.fields, key)
		case "image":
			refs, ok := value.([]any)
			if !ok {
				refs = []any{value}
			}
			if !edit || len(refs) == 0 || len(refs) > 14 {
				return false
			}
			for _, item := range refs {
				ref, _ := item.(string)
				if !strings.HasPrefix(ref, "data:image/") && !hostedImageURL(ref, false) {
					return false
				}
			}
			h.refs = len(refs)
		default:
			return false
		}
	}
	return !edit || h.refs != 0
}

// Use exactly the reference count and default preset sent to the vendor.
// The input map remains untouched for request capture and other dialects.
func (h *hostedImage) pricingInput(original map[string]any, rule *pricing.BillingRule) map[string]any {
	if h == nil {
		return original
	}
	size, _ := h.fields["size"].(string)
	fields := map[string]any{"size": size, "image": uploadedImages(h.refs)}
	if size != "" && rule != nil && (rule.BillingRule == "image_resolution" || rule.BillingRule == "image_resolution_io") {
		fields["resolution"] = hostedImageResolution(size, rule.PricingTiers)
	}
	return fields
}

// Presets and explicit dimensions with the same pixel area use the same
// rate. Retain the original dimensions for pixel-based rules and dispatch.
func hostedImageResolution(size, config string) string {
	pixels := imageTierPixels(size)
	if pixels == 0 {
		return size
	}
	var tiers []pricing.ResolutionTier
	if json.Unmarshal([]byte(config), &tiers) != nil {
		return size
	}
	best, resolution := int64(0), size
	for _, tier := range tiers {
		area := imageTierPixels(tier.Resolution)
		if tier.IsEnabled() && area >= pixels && (best == 0 || area < best) {
			best, resolution = area, tier.Resolution
		}
	}
	return resolution
}

func imageTierPixels(size string) int64 {
	switch strings.ToLower(size) {
	case "0.5k", "512":
		return 512 * 512
	case "1k":
		return 1024 * 1024
	case "1.5k":
		return 1536 * 1536
	case "2k":
		return 2048 * 2048
	case "3k":
		return 3072 * 3072
	case "4k":
		return 4096 * 4096
	}
	dims := imageHostDimensions.FindStringSubmatch(size)
	if dims == nil {
		return 0
	}
	w, _ := strconv.ParseInt(dims[1], 10, 64)
	h, _ := strconv.ParseInt(dims[2], 10, 64)
	return w * h
}

// A domain reference is passed through, never resolved on behalf of the
// caller. Downloads of provider results also enforce the dial-time guard.
var imageDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

func hostedImageURL(ref string, allowPrivate bool) bool {
	if strings.ContainsAny(ref, " \t\r\n\\#") {
		return false
	}
	u, err := url.Parse(ref)
	origin, ok := redirectOrigin(u)
	if err != nil || !ok {
		return false
	}
	host := strings.TrimSuffix(origin.host, ".")
	if ip := net.ParseIP(host); ip != nil {
		return blockUpstreamIP(ip, allowPrivate) == ""
	}
	return len(host) <= 253 && imageDomain.MatchString(host) && !strings.HasSuffix(host, ".localhost") &&
		!strings.HasSuffix(host, ".internal") && !strings.HasSuffix(host, ".local")
}

const arkGenerationPath = "/api/v3/images/generations"

// Resolve limits against the physical model. A public alias may map to
// different upstream capabilities on different children of one channel.
func (h *hostedImage) accepts(ch *Channel, upstream string, rule *forward.ResolvedForward) bool {
	if ch.Converter != "" {
		return false
	}
	size := strFromMap(h.fields, "size")
	switch h.vendor {
	case "doubao":
		if ch.Provider != "volcengine" && ch.Provider != "modelark" || h.n != 1 {
			return false
		}
		if rule != nil && (rule.IsCascade || rule.TargetType != "volcengine_image" || rule.UpstreamPath != arkGenerationPath ||
			rule.AuthType != "" && rule.AuthType != forward.AuthBearer) {
			return false
		}
		switch upstream {
		case "doubao-seedream-4-0-250828":
			return imageHostSize(size, 921600, 16777216, 16, "1K", "2K", "4K")
		case "doubao-seedream-4-5-251128":
			return imageHostSize(size, 3686400, 16777216, 16, "2K", "4K")
		case "doubao-seedream-5-0-lite-260128", "doubao-seedream-5-0-260128":
			return imageHostSize(size, 3686400, 16777216, 16, "2K", "3K", "4K")
		case "doubao-seedream-5-0-pro-260628", "doubao-seedream-5-0-flash-260915", "doubao-seedream-5-5-261028":
			return h.refs <= 10 && imageHostSize(size, 921600, 4624220, 16, "1K", "1.5K", "2K")
		}
	case "alibaba":
		if ch.Provider != "dashscope" && ch.Provider != "wan" || !AllowsDashScopeRoute(DashScopeMultimodal, rule) ||
			!imageHostSize(size, 512*512, 2048*2048, 8) {
			return false
		}
		switch upstream {
		case "qwen-image", "qwen-image-plus", "qwen-image-max":
			return h.refs == 0 && h.n == 1
		case "qwen-image-edit":
			return h.refs > 0 && h.refs <= 3 && h.n == 1
		case "qwen-image-edit-plus", "qwen-image-edit-max":
			return h.refs > 0 && h.refs <= 3 && h.n <= 6
		case "qwen-image-2.0", "qwen-image-2.0-pro", "qwen-image-3.0", "qwen-image-3.0-pro":
			return h.refs <= 3 && h.n <= 6
		}
	}
	return false
}

var imageHostDimensions = regexp.MustCompile(`^([1-9][0-9]{0,4})x([1-9][0-9]{0,4})$`)

func imageHostSize(size string, minPixels, maxPixels, ratio int, presets ...string) bool {
	if size == "" {
		return true
	}
	for _, preset := range presets {
		if strings.EqualFold(size, preset) {
			return true
		}
	}
	dims := imageHostDimensions.FindStringSubmatch(size)
	if dims == nil {
		return false
	}
	w, _ := strconv.Atoi(dims[1])
	h, _ := strconv.Atoi(dims[2])
	return w <= 16384 && h <= 16384 && w*h >= minPixels && w*h <= maxPixels && w <= ratio*h && h <= ratio*w
}

func (h *hostedImage) request(ctx context.Context, ch *Channel, credential, model string, rule *forward.ResolvedForward, inv *invocation.Invocation) (*http.Request, error) {
	if !h.accepts(ch, model, rule) {
		return nil, errImagesUnsupported
	}
	var body []byte
	if h.vendor == "alibaba" {
		ch, rule = dashScopeSyncRoute(ch, rule)
		body = buildDashScopeImageBody(model, h.fields, nil, h.n)
	} else {
		if rule == nil {
			rule = &forward.ResolvedForward{UpstreamPath: arkGenerationPath, AuthType: forward.AuthBearer}
		}
		body = buildVolcengineImageBody(model, h.fields, nil, h.n)
	}
	if len(body) == 0 {
		return nil, errImagesUnsupported
	}
	inv.ForwardRuleEID = rule.EID
	req, err := buildForwardModeRequest(ctx, ch, rule, credential, "application/json", body, nil)
	if err != nil {
		return nil, err
	}
	applyHeaderOverrideGuarded(req, ch.HeaderOverride, credential, map[string]bool{
		"Content-Type": true, "Authorization": true, "X-Dashscope-Async": true, "X-Dashscope-Sse": true,
	})
	// The last successfully built attempt determines the physical model.
	h.upstream = model
	return req, nil
}
