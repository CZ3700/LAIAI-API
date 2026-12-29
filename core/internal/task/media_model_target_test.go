package task

import (
	"encoding/json"
	"testing"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestMediaTargetResolution(t *testing.T) {
	for _, tc := range []struct{ name, mapping, want string }{
		{"identity", `{"public":"public"}`, "public"},
		{"prefix", `{"pub*":"public"}`, "public"},
		{"regex", `{"re:^pub":"public"}`, "public"},
		{"one channel mapping", `{"public":"mapped","mapped":"unexpected"}`, "mapped"},
		{"billing fallback", `{"alias":"unexpected"}`, "alias"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := &relay.Channel{BaseURL: "https://fixture.invalid", ModelMapping: tc.mapping}
			binding := &pricing.ModelRuleBinding{ModelAlias: "alias"}
			if got := resolveTaskUpstreamModel(channel, binding, "public"); got != tc.want {
				t.Errorf("stored target %q want %q", got, tc.want)
			}
			in := applyTaskUpstreamModel(channel, binding, SubmitInput{Model: "public", Content: []any{map[string]any{"type": "text", "text": "synthetic"}}})
			fwd := &forward.ResolvedForward{UpstreamPath: "/create/{model}"}
			for _, ad := range []Adaptor{volcengineTask{}, soraTask{}, openaiVideoTask{}} {
				req, err := buildTaskSubmitRequest(t.Context(), ad, channel, fwd, "test", in)
				if err != nil {
					t.Fatal(err)
				}
				var payload struct{ Model string }
				err = json.NewDecoder(req.Body).Decode(&payload)
				req.Body.Close()
				if err != nil || payload.Model != tc.want || req.URL.Path != "/create/"+tc.want {
					t.Errorf("%T target path=%q body=%q err=%v want %q", ad, req.URL.Path, payload.Model, err, tc.want)
				}
			}
		})
	}
}
