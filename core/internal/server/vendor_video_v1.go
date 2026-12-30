package server

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/task"
)

func (v vendorIngress) registerVideoV1() {
	for _, prefix := range []string{"", "/hailuo"} {
		providers := []string{"hailuo"}
		v.task("POST", "/v1/video_generation", "hailuo", providers, prefix, v.ts.HandleVideoV1Create)
		v.task("GET", "/v1/query/video_generation", "hailuo", providers, prefix, v.ts.HandleVideoV1Get)
		v.task("GET", "/v1/files/retrieve", "hailuo", providers, prefix, v.ts.HandleVideoV1Get)
	}
	v.task("GET", "/v1/query/video_generation/:id", "hailuo", []string{"hailuo"}, "/hailuo", v.ts.HandleVideoV1Get)
	for _, action := range []string{"text2video", "image2video"} {
		path := "/v1/videos/" + action
		for _, prefix := range []string{"", "/kling"} {
			v.task("POST", path, "kling", []string{"kling"}, prefix, v.ts.HandleVideoV1Create)
		}
		v.task("GET", path+"/:id", "kling", []string{"kling"}, "/kling", v.ts.HandleVideoV1Get)
	}
}

// Gin's existing GET wildcard owns all /v1/videos/* paths. Intercept only
// the two exact legacy query shapes. Keep /:id, /content and aliases intact.
func (v vendorIngress) videoGet() gin.HandlerFunc {
	fallback := v.ts.HandleVideosWildcardGet
	if !v.enabled["kling"] {
		return fallback
	}
	kling := v.wrap("kling", []string{"kling"}, "", v.ts.HandleVideoV1Get)
	return func(c *gin.Context) {
		action, id, ok := strings.Cut(strings.TrimPrefix(c.Param("rest"), "/"), "/")
		if ok && id != "" && id != "content" && !strings.Contains(id, "/") && (action == "text2video" || action == "image2video") {
			c.Params = append(c.Params, gin.Param{Key: "id", Value: id})
			kling(c)
			return
		}
		fallback(c)
	}
}

func (v vendorIngress) xaiAlias(next gin.HandlerFunc) gin.HandlerFunc {
	if v.enabled["xai"] {
		return task.XAIVideoAliases(next)
	}
	return next
}

func (v vendorIngress) registerXAI() {
	providers := []string{"xai_video"}
	for _, op := range []string{"generations", "edits", "extensions"} {
		v.task("POST", "/v1/videos/"+op, "xai", providers, "/xai", v.ts.HandleXAICreate)
	}
	v.task("GET", "/v1/videos/:id", "xai", providers, "/xai", v.ts.HandleGet)
}
