package server

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func (v vendorIngress) registerAlibaba() {
	if !v.enabled["alibaba"] {
		v.vg.POST(relay.DashScopeVideo, v.ts.HandleDashScopeNativeCreate)
		v.rg.POST(relay.DashScopeMultimodal, v.rl.HandleImages)
		return
	}
	providers := []string{"dashscope", "ali", "wan"}
	for _, prefix := range []string{"", "/ali", "/alibaba"} {
		for _, path := range []string{relay.DashScopeVideo, relay.DashScopeImageVideo, relay.DashScopeImage, relay.DashScopeTextImage, relay.DashScopeImageEdit} {
			v.task(http.MethodPost, path, "alibaba", providers, prefix, v.ts.HandleAlibabaCreate)
		}
		// No asynchronous inference from a model name, body or query. Keep
		// the legacy synchronous image handler when the signal is absent.
		sync := v.rl.HandleDashScopeImages
		if prefix != "" {
			sync = v.wrap("alibaba", providers, prefix, sync)
		}
		async := v.wrap("alibaba", providers, prefix, v.ts.HandleAlibabaCreate)
		v.rg.POST(prefix+relay.DashScopeMultimodal, func(c *gin.Context) {
			values := c.Request.Header.Values("X-DashScope-Async")
			if len(values) == 1 && strings.EqualFold(strings.TrimSpace(values[0]), "enable") {
				async(c)
				return
			}
			sync(c)
		})
		// /api/v1/tasks also serves MediaKit and pre-existing task clients.
		if prefix != "" {
			v.task(http.MethodGet, "/api/v1/tasks/:id", "alibaba", providers, prefix, v.ts.HandleDashScopeNativeGet)
		}
	}
}
