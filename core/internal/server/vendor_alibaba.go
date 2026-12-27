package server

import (
	"net/http"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func (v vendorIngress) registerAlibaba() {
	if !v.enabled["alibaba"] {
		v.vg.POST(relay.DashScopeVideo, v.ts.HandleDashScopeNativeCreate)
		return
	}
	providers := []string{"dashscope", "ali", "wan"}
	for _, prefix := range []string{"", "/ali", "/alibaba"} {
		for _, path := range []string{relay.DashScopeVideo, relay.DashScopeImageVideo} {
			v.task(http.MethodPost, path, "alibaba", providers, prefix, v.ts.HandleAlibabaCreate)
		}
		// /api/v1/tasks also serves MediaKit and pre-existing task clients.
		if prefix != "" {
			v.task(http.MethodGet, "/api/v1/tasks/:id", "alibaba", providers, prefix, v.ts.HandleDashScopeNativeGet)
		}
	}
}
