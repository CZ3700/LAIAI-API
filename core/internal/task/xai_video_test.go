package task

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestE05XAIWire(t *testing.T) {
	const model15 = "grok-imagine-video-1.5"
	const legacy = "grok-imagine-video"
	const lite = "grok-imagine-video-1.5-lite"
	src := map[string]any{"url": "https://cdn.example.org/a"}
	frames := func(n int) []any {
		a := []any{}
		for i := 1; i <= n; i++ {
			a = append(a, map[string]any{"timestamp_s": float64(i), "image": src})
		}
		return a
	}
	refs := func(n int) []any {
		a := []any{}
		for i := 0; i < n; i++ {
			a = append(a, src)
		}
		return a
	}
	voices := func(n int) []any {
		a := []any{}
		for i := 0; i < n; i++ {
			a = append(a, map[string]any{"voice_id": "eve"})
		}
		return a
	}
	for _, tc := range []struct {
		name, model, reference string
		fields                 map[string]any
		ok                     bool
	}{
		{"wide", lite, "none", map[string]any{"aspect_ratio": "21:9"}, true},
		{"banner", model15, "none", map[string]any{"aspect_ratio": "5:2"}, true},
		{"frames", model15, "image", map[string]any{"image": src, "last_frame": src, "keyframes": frames(4)}, true},
		{"frames-too-many", model15, "image", map[string]any{"keyframes": frames(5)}, false},
		{"frames-on-incompatible-model", legacy, "image", map[string]any{"last_frame": src}, false},
		{"frames-on-lite", lite, "image", map[string]any{"keyframes": frames(1)}, false},
		{"14-plus-voices-and-pin", model15, "references", map[string]any{"image": src, "reference_images": refs(14), "reference_audios": voices(3), "duration": float64(15)}, true},
		{"too-many-refs", model15, "references", map[string]any{"reference_images": refs(15)}, false},
		{"voices", model15, "references", map[string]any{"reference_audios": voices(1)}, true},
		{"reject-custom", model15, "references", map[string]any{"reference_audios": []any{map[string]any{"voice_id": "org-private"}}}, false},
		{"voices-limit", model15, "references", map[string]any{"reference_audios": voices(4)}, false},
		{"voices-type", model15, "references", map[string]any{"reference_audios": []any{src}}, false},
		{"7", legacy, "references", map[string]any{"reference_images": refs(7), "duration": "10"}, true},
		{"8", legacy, "references", map[string]any{"reference_images": refs(8)}, false},
		{"refs-seconds", legacy, "references", map[string]any{"reference_images": refs(2), "seconds": "11"}, false},
		{"refs-resolution", model15, "references", map[string]any{"reference_images": refs(2), "resolution": "1080p"}, false},
		{"refs-lite", lite, "references", map[string]any{"reference_images": refs(1)}, false},
		{"conflicting-time", legacy, "none", map[string]any{"duration": float64(7), "seconds": "7"}, false},
		{"unknown-input", model15, "none", map[string]any{"storage_options": map[string]any{}}, false},
		{"ambiguous-time", model15, "none", map[string]any{"duration": 3.5}, false},
		{"unknown-url", model15, "image", map[string]any{"image": map[string]any{"url": "file:///private"}}, false},
		{"unknown-param", model15, "image", map[string]any{"image": map[string]any{"url": "https://example.org", "other": true}}, false},
		{"at-last", model15, "image", map[string]any{"keyframes": frames(3), "duration": float64(3)}, false},
		{"4k", model15, "none", map[string]any{"resolution": "4k"}, false},
		{"1080p", model15, "none", map[string]any{"resolution": "1080p"}, true},
		{"unsupported-hd", legacy, "none", map[string]any{"resolution": "1080p"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.fields["model"], tc.fields["prompt"] = "customer", "go"
			in, err := xaiInput("/v1/videos/generations", tc.fields)
			if err == nil {
				in.versioned = true
				in.OrgID = 10
				cfg := uint64(7)
				ch := &relay.Channel{ID: 5, Provider: xaiProvider, SelectedConfigID: cfg}
				policy := mediaPolicy{OrgIDs: []uint64{10}, Models: map[string]modelPolicy{"customer": {CreateRPM: 10}}, Capabilities: []videoCapability{{Provider: xaiProvider, ChannelID: 5, ChannelConfigID: &cfg, Version: xaiVersion, Model: tc.model, Action: "generate", Input: "json", Output: "json", Reference: tc.reference}}}
				err = planXAI(relay.WithVendorIngress(t.Context(), "xai", xaiProvider), policy, &in, ch, tc.model)
				if tc.ok && err == nil {
					ch.SelectedConfigID = 6
					if err := planXAI(relay.WithVendorIngress(t.Context(), "xai", xaiProvider), policy, &in, ch, tc.model); err == nil {
						t.Error("capability applies to wrong config")
					}
				}
			}
			if (err == nil) != tc.ok {
				t.Errorf("accepted=%v want=%v err=%v", err == nil, tc.ok, err)
			}
		})
	}
}

func TestE05XAIReceipts(t *testing.T) {
	api := xaiVideoTask{}
	response := func(body string) *http.Response {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
	}
	for _, raw := range []string{`{"request_id":"../escape"}`, `{"request_id":"one","request_id":"two"}`, `{"id":"other","request_id":"one"}`, `{"request_id":"one","error":{}}`, `{"request_id":"one","REQUEST_ID":"two"}`} {
		if _, err := api.ParseSubmit(response(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []string{`{"status":"done","video":{"url":"https://cdn.example/ok.mp4"}}`, `{"request_id":"different","status":"failed"}`, `{"status":"done","video":{"respect_moderation":true}}`, `{"status":"done","status":"failed"}`} {
		if _, err := api.ParseQueryFor(response(raw), "real"); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	r, err := api.ParseQueryFor(response(`{"status":"pending","progress":42}`), "real")
	if err != nil || r.Status != StatusRunning || r.VendorProgress != 42 {
		t.Fatalf("pending %+v %v", r, err)
	}
	r, err = api.ParseQueryFor(response(`{"status":"unknown-provider"}`), "real")
	if err != nil || r.UnknownStatusHash == "" || r.Status == StatusSucceeded {
		t.Fatalf("unknown %+v %v", r, err)
	}
	r, err = api.ParseQueryFor(response(`{"status":"failed","usage":{"cost_in_usd_ticks":9007199254740993}}`), "real")
	if err != nil || r.Status != StatusFailed || r.VendorCostTicks != 9007199254740993 {
		t.Fatalf("billing evidence %+v %v", r, err)
	}
}
