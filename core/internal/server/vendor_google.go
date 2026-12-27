package server

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// Gin already owns POST /v1beta/models/*action. Keep the original handler
// unless this is the exact, explicitly enabled one-segment video operation.
func (v vendorIngress) googleOrGemini() gin.HandlerFunc {
	if !v.enabled["google"] {
		return v.rl.HandleGeminiNative
	}
	submit := v.wrap("google", []string{"veo"}, "", v.ts.HandleGoogleVideo)
	return func(c *gin.Context) {
		segment := strings.TrimPrefix(c.Param("action"), "/")
		model, method, _ := strings.Cut(segment, ":")
		if method == "predictLongRunning" && model != "" && !strings.Contains(model, "/") {
			submit(c)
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
