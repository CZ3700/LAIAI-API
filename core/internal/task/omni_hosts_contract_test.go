package task

import (
	"fmt"
	"testing"
)

func TestVertexOmniHostOwnership(t *testing.T) {
	for _, model := range []string{"gemini-omni-1.2-flash", "gemini-omni-1.1-flash-preview", "gemini-omni-flash-preview"} {
		t.Run(model, func(t *testing.T) {
			good := fmt.Sprintf(`[{"model":%q,"vendor":"vertex-ai","operations":["responses","video"]}]`, model)
			bindings, err := ParseMediaHosts(good)
			if err != nil || bindings.vendor(model, "responses") != "vertex-ai" || bindings.vendor(model, "video") != "vertex-ai" {
				t.Fatalf("valid Vertex binding rejected: %v", err)
			}
			for _, wrong := range []struct{ vendor, operation string }{
				{"google", "responses"},
				{"doubao", "video"},
				{"alibaba", "image_generate"},
				{"doubao", "image_edit"},
			} {
				raw := fmt.Sprintf(`[{"model":%q,"vendor":%q,"operations":[%q]}]`, model, wrong.vendor, wrong.operation)
				if _, err := ParseMediaHosts(raw); err == nil {
					t.Errorf("reserved model accepted for %s/%s", wrong.vendor, wrong.operation)
				}
			}
		})
	}
}
