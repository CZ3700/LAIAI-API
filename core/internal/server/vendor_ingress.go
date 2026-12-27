package server

import (
	"fmt"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/task"
)

// VendorIngress contains only the extra opt-in public routes. Existing
// provider routes keep their previous registration, including when empty.
type VendorIngress map[string]bool

var vendorIngressNames = []string{"doubao", "vidu", "hailuo", "kling", "alibaba", "jimeng", "xai", "google", "vertex-ai"}

func ParseVendorIngress(raw string) (VendorIngress, error) {
	enabled := VendorIngress{}
	if strings.TrimSpace(raw) == "" {
		return enabled, nil
	}
	for _, entry := range strings.Split(raw, ",") {
		family := strings.TrimSpace(entry)
		if !slices.Contains(vendorIngressNames, family) {
			return nil, fmt.Errorf("unknown vendor ingress %q", family)
		}
		enabled[family] = true
	}
	return enabled, nil
}

type vendorIngress struct {
	enabled VendorIngress
	rg, vg  *gin.RouterGroup
	rl      *relay.Relay
	ts      *task.Service
}

// wrap canonicalizes only a statically registered prefix. Do not re-enter
// the router or run the capacity, auth or request ID middleware twice.
func (v vendorIngress) wrap(family string, providers []string, prefix string, handler gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		req := c.Request
		path, ok := strings.CutPrefix(req.URL.Path, prefix)
		if !ok || !strings.HasPrefix(path, "/") {
			c.AbortWithStatus(404)
			return
		}
		ctx := relay.WithVendorIngress(req.Context(), family, providers...)
		canonical := req.WithContext(ctx)
		u := *req.URL
		u.Path, u.RawPath = path, ""
		canonical.URL = &u
		canonical.RequestURI = u.RequestURI()
		c.Request = canonical
		handler(c)
	}
}

func (v vendorIngress) task(method, path, family string, providers []string, prefix string, handler gin.HandlerFunc) {
	if v.enabled[family] {
		v.vg.Handle(method, prefix+path, v.wrap(family, providers, prefix, handler))
	}
}
func (v vendorIngress) model(method, path, family string, providers []string, prefix string, handler gin.HandlerFunc) {
	if v.enabled[family] {
		v.rg.Handle(method, prefix+path, v.wrap(family, providers, prefix, handler))
	}
}

func (v vendorIngress) register() {
	v.registerVideoV1()
	v.registerXAI()
	for _, prefix := range []string{"", "/jimeng"} {
		for _, action := range []string{"submit_task_v2", "get_result_v2"} {
			v.task("POST", "/api/common/v3/"+action, "jimeng", []string{"jimeng_video", "jimeng_gateway"}, prefix, v.ts.HandleJimengNative)
		}
	}
	v.registerGoogle()
	ark := []string{"volcengine", "modelark", "atp_video"}
	v.task("POST", "/api/v3/contents/generations/tasks", "doubao", ark, "/doubao", v.ts.HandleArkNativeCreate)
	v.task("GET", "/api/v3/contents/generations/tasks/:id", "doubao", ark, "/doubao", v.ts.HandleArkNativeGet)
	v.model("POST", "/api/v3/images/generations", "doubao", []string{"volcengine", "modelark"}, "/doubao", v.rl.HandleImages)
	for _, action := range []string{"text2video", "img2video", "start-end2video", "reference2video"} {
		v.task("POST", "/ent/v2/"+action, "vidu", []string{"vidu"}, "/vidu", v.ts.HandleViduNativeCreate)
	}
	v.task("GET", "/ent/v2/tasks/:id/creations", "vidu", []string{"vidu"}, "/vidu", v.ts.HandleViduNativeGet)
	v.task("POST", "/v2/video_generation", "hailuo", []string{"minimax_video"}, "/hailuo", v.ts.HandleMiniMaxV2NativeCreate)
	v.task("GET", "/v2/query/video_generation/:id", "hailuo", []string{"minimax_video"}, "/hailuo", v.ts.HandleMiniMaxV2NativeGet)
	for _, action := range []string{"text-to-video", "image-to-video", "omni-video"} {
		v.task("POST", "/"+action+"/:model_id", "kling", []string{"kling_video"}, "/kling", v.ts.HandleKlingV3NativeCreate)
	}
	v.task("GET", "/tasks", "kling", []string{"kling_video"}, "/kling", v.ts.HandleKlingV3NativeList)
	ali := []string{"dashscope", "ali", "wan"}
	for _, prefix := range []string{"/ali", "/alibaba"} {
		v.task("POST", "/api/v1/services/aigc/video-generation/video-synthesis", "alibaba", ali, prefix, v.ts.HandleDashScopeNativeCreate)
		v.task("GET", "/api/v1/tasks/:id", "alibaba", ali, prefix, v.ts.HandleDashScopeNativeGet)
	}
}
