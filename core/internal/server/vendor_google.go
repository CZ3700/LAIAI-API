package server

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
)

const geminiBetaAction = "/v1beta/models/*action"

// POST already belongs to a wildcard. Scope just the enabled one-segment
// video method before trace and capacity classification, so the same
// decision controls admission and dispatch. Never re-enter the router.
func (v vendorIngress) relayTrace() gin.HandlerFunc {
	trace := echoTraceHeaders()
	if !v.enabled["google"] {
		return trace
	}
	video := v.wrap("google", []string{"veo"}, "", trace)
	return func(c *gin.Context) {
		if c.FullPath() == geminiBetaAction {
			model, method, _ := strings.Cut(strings.TrimPrefix(c.Param("action"), "/"), ":")
			if method == "predictLongRunning" && model != "" && !strings.Contains(model, "/") {
				video(c)
				return
			}
		}
		trace(c)
	}
}

func (v vendorIngress) googleOrGemini() gin.HandlerFunc {
	if !v.enabled["google"] {
		return v.rl.HandleGeminiNative
	}
	return func(c *gin.Context) {
		if relay.VendorFamily(c.Request.Context()) == "google" {
			v.ts.HandleGoogleVideo(c)
			return
		}
		v.rl.HandleGeminiNative(c)
	}
}

func (v vendorIngress) registerGoogle() {
	// Gin requires :id to match the name of the existing GET /models/:id.
	const models = "/v1beta/models/"
	for _, prefix := range []string{"", "/google"} {
		v.task("GET", models+":id/operations/:task_id", "google", []string{"veo"}, prefix, v.ts.HandleGoogleVideo)
	}
	v.task("POST", models+":model", "google", []string{"veo"}, "/google", v.ts.HandleGoogleVideo)
	for _, prefix := range []string{"", "/vertex-ai"} {
		for _, ver := range []string{"v1", "v1beta1"} {
			v.task("POST", "/"+ver+"/projects/:project/locations/:location/publishers/google/models/:model",
				"vertex-ai", []string{"vertex"}, prefix, v.ts.HandleGoogleVideo)
		}
	}
}
