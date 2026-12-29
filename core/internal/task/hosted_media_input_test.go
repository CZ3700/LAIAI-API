package task

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/laiai/laiai-next/core/internal/pricing"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestE05HostedFieldValidation(t *testing.T) {
	for _, tc := range []struct{ vendor, fields string }{
		{"doubao", `{"duration":1.00000000000000001}`},
		{"sora", `{"seconds":3.9999999999999999999}`},
		{"google", `{"duration":4.000000000000000001}`},
		{"vertex-ai", `{"seed":1.00000000000000001}`},
		{"jimeng", `{"frames":121.000000000000001}`},
		{"jimeng", `{"seed":2147483647.00000001}`},
		{"xai", `{"duration":7.9999999999999999999}`},
		{"alibaba", `{"seed":4294967295.00000001}`},
		{"vidu", `{"seed":1e-99999999}`},
		{"doubao", `{"seconds":"5","duration":5}`},
		{"kling", `{"ratio":"9:16","aspect_ratio":"9:16"}`},
		{"alibaba", `{"size":"720P","resolution":"720P"}`},
		{"alibaba", `{"size":"1920x1080"}`},
		{"alibaba", `{"negative_prompt":"  "}`},
		{"vidu", `{"ratio":"nonsense"}`},
		{"vidu", `{"aspect_ratio":"4:0"}`},
		{"doubao", `{"resolution":"unknown"}`},
		{"doubao", `{"ratio":"unknown"}`},
		{"kling", `{"ratio":"abc"}`},
		{"sora", `{"size":"1080P"}`},
		{"sora", `{"duration":600}`},
	} {
		fields, err := decodeTaskMap([]byte(tc.fields), true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := hostedInput(tc.vendor, "fixture", "go", fields); err == nil {
			t.Errorf("%s accepted %s", tc.vendor, tc.fields)
		}
	}
}

func TestE05HostedInlineControls(t *testing.T) {
	for _, prompt := range []string{"go --rs 1080p", "go －－resolution=720P", "go --resolution '4k'"} {
		if _, err := hostedInput("doubao", "fixture", prompt, map[string]any{"resolution": "480p"}); err == nil {
			t.Errorf("ambiguous resolution accepted in %q", prompt)
		}
	}
	for _, prompt := range []string{"a trail -- then stars", "the word --resolution", "model--rs 720p"} {
		in, err := hostedInput("doubao", "fixture", prompt, nil)
		if err != nil || in.Params["prompt"] != prompt {
			t.Errorf("normal text changed in %q", prompt)
		}
	}
	if _, err := hostedInput("sunoapi", "suno_music", "go", map[string]any{"mv": ""}); err == nil {
		t.Error("explicit empty version must not be replaced by the vendor default")
	}
}

func TestE05HostedProviderWire(t *testing.T) {
	for _, tc := range []struct{ vendor, provider, model, fields, wire string }{
		{"alibaba", "wan", "wan2.6-t2v", `{"size":" 1080p ","seconds":"5","seed":-1,"watermark":false,"negative_prompt":"rain"}`,
			`{"model":"wan2.6-t2v","input":{"prompt":"go","negative_prompt":"rain"},"parameters":{"duration":5,"resolution":"1080P","seed":-1,"watermark":false}}`},
		{"doubao", "volcengine", "seedance", `{"duration":5e0,"aspect_ratio":"16:9","resolution":" 720P ","seed":4294967295,"watermark":false,"generate_audio":true}`,
			`{"model":"seedance","content":[{"type":"text","text":"go"}],"duration":5,"ratio":"16:9","resolution":"720p","seed":4294967295,"watermark":false,"generate_audio":true,"execution_expires_after":3600}`},
		{"vidu", "vidu", "viduq2", `{"duration":5.0,"aspect_ratio":" 1:1 ","resolution":"720P","seed":0}`,
			`{"model":"viduq2","prompt":"go","duration":5,"aspect_ratio":"1:1","resolution":"720p","seed":0}`},
		{"kling", "kling", "kling-v2-6", `{"seconds":10,"ratio":"16:9"}`,
			`{"model_name":"kling-v2-6","prompt":"go","duration":"10","aspect_ratio":"16:9","mode":"std"}`},
		{"kling", "kling_video", "kling-v3", `{"duration":8,"ratio":"9:16"}`,
			`{"prompt":"go","settings":{"duration":8,"aspect_ratio":"9:16","resolution":"720p","audio":"off"}}`},
		{"hailuo", "hailuo", "MiniMax-Hailuo-2.3", `{}`,
			`{"model":"MiniMax-Hailuo-2.3","prompt":"go","duration":6,"resolution":"768P"}`},
		{"hailuo", "hailuo", "T2V-01", `{}`,
			`{"model":"T2V-01","prompt":"go","duration":6,"resolution":"720P"}`},
		{"hailuo", "minimax_video", "MiniMax-H3", `{"seconds":5,"resolution":"768p"}`,
			`{"model":"MiniMax-H3","content":[{"type":"text","text":"go"}],"duration":5,"resolution":"768P","ratio":"16:9"}`},
		{"jimeng", "jimeng_gateway", "jimeng_t2v_v30", `{"ratio":"4:3","frames":241.0,"seed":-1}`,
			`{"req_key":"jimeng_t2v_v30","prompt":"go","frames":241,"aspect_ratio":"4:3","seed":-1}`},
		{"google", "veo", "veo-3.1-generate-001", `{"seconds":"6","ratio":"16:9","resolution":"720P","seed":1,"negative_prompt":"rain","generate_audio":false}`,
			`{"instances":[{"prompt":"go"}],"parameters":{"durationSeconds":6,"sampleCount":1,"aspectRatio":"16:9","resolution":"720p","seed":1,"negativePrompt":"rain","generateAudio":false}}`},
		{"vertex-ai", "vertex", "veo-3.1-generate-001", `{"duration":8,"generate_audio":true,"seed":123.0}`,
			`{"instances":[{"prompt":"go"}],"parameters":{"durationSeconds":8,"sampleCount":1,"seed":123,"generateAudio":true}}`},
		{"sora", "sora", "sora-2", `{"duration":8,"size":"1280x720"}`,
			`{"model":"sora-2","prompt":"go","seconds":"8","size":"1280x720"}`},
		{"sunoapi", "suno", "suno_lyrics", `{}`,
			`{"prompt":"go","make_instrumental":false}`},
		{"sunoapi", "suno", "suno_music", `{"mv":"v1","make_instrumental":true,"tags":"quiet","title":"Clouds","negative_tags":"loud","gpt_description_prompt":"wind"}`,
			`{"prompt":"go","mv":"v1","make_instrumental":true,"tags":"quiet","title":"Clouds","negative_tags":"loud","gpt_description_prompt":"wind"}`},
		{"xai", "xai_video", "grok-imagine-video", `{"seconds":"6","resolution":"720p","ratio":"16:9"}`,
			`{"model":"grok-imagine-video","prompt":"go","duration":6,"resolution":"720p","aspect_ratio":"16:9"}`},
	} {
		t.Run(tc.provider+"/"+tc.model, func(t *testing.T) {
			fields, err := decodeTaskMap([]byte(tc.fields), true)
			if err != nil {
				t.Fatal(err)
			}
			in, err := hostedInput(tc.vendor, tc.model, "go", fields)
			if err != nil {
				t.Fatal(err)
			}
			in.host = &hostProjection{Vendor: tc.vendor, Operation: "responses"}
			in.versioned = true
			in.InboundPath = "/v1/responses"
			in.OrgID = 1
			ch := &relay.Channel{ID: 1, Provider: tc.provider, BaseURL: "http://127.0.0.1"}
			ctx := relay.WithVendorIngress(t.Context(), tc.vendor, tc.provider)
			ad, err := adaptorFor(tc.provider)
			if a, ok := googleVideoAdapter(ctx, ch, nil); ok {
				a.target = veoOperationFixture(tc.provider).target
				ad = a
			} else if err != nil {
				t.Fatal(err)
			}
			policy := mediaPolicy{OrgIDs: []uint64{1}, Models: map[string]modelPolicy{tc.model: {}}}
			if tc.provider == xaiProvider {
				policy.Capabilities = []videoCapability{{Provider: tc.provider, Model: tc.model, ChannelID: ch.ID, ChannelConfigID: &ch.SelectedConfigID,
					Version: xaiVersion, Action: in.Action, Input: "json", Output: "json", Reference: "none"}}
			}
			plan := func(input *SubmitInput) error {
				if err := planNativeProtocol(input, ad, tc.provider, tc.model, policy); err != nil {
					return err
				}
				return (&Service{}).prepareVideoAction(ctx, policy, input, ch, tc.model, ad)
			}
			blocked := cloneSubmitInput(in)
			if err := plan(&in); err != nil {
				t.Fatal(err)
			}
			if in.protocol.Version == "" || in.protocol.Action == "" {
				t.Fatal("missing adapter identity")
			}
			policy.DisabledAdapters = []string{tc.provider + "/" + in.protocol.Action + "/" + in.protocol.Version}
			if err := plan(&blocked); err != errUnsupportedAction {
				t.Fatalf("disabled adapter allowed: %v", err)
			}
			req, err := buildTaskSubmitRequest(ctx, ad, ch, nil, "synthetic", in)
			if err != nil {
				t.Fatal(err)
			}
			defer req.Body.Close()
			var got, want map[string]any
			if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.wire), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("wire=%v want=%v", got, want)
			}
		})
	}
}

// The operator can bind the same public name to different physical models.
// The original reservation survives a replacement, so its pricing inputs
// must remain valid even when both channels are authorized.
func TestE05HostedReplacementPricing(t *testing.T) {
	for _, tc := range []struct{ vendor, provider, model, other string }{
		{"jimeng", "jimeng_gateway", "jimeng_t2v_v30_720p", "jimeng_t2v_v30_1080p"},
		{"google", "veo", "veo-3.1-generate-preview", "veo-3.1-fast-generate-preview"},
		{"hailuo", "hailuo", "MiniMax-Hailuo-2.3", "T2V-01"},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			fields := map[string]any{}
			if tc.vendor == "google" {
				fields["resolution"] = "4k"
			}
			in, err := hostedInput(tc.vendor, tc.model, "go", fields)
			if err != nil {
				t.Fatal(err)
			}
			in.host = &hostProjection{Vendor: tc.vendor, Operation: "video"}
			in.InboundPath = "/v1/videos"
			in.versioned = true
			ctx := relay.WithVendorIngress(t.Context(), tc.vendor, tc.provider)
			candidate := func(model string) *submitCandidate {
				ch := &relay.Channel{Provider: tc.provider, BaseURL: "http://127.0.0.1"}
				ad, err := adaptorFor(tc.provider)
				if a, ok := googleVideoAdapter(ctx, ch, nil); ok {
					ad = a
				} else if err != nil {
					t.Fatal(err)
				}
				return &submitCandidate{channel: ch, adaptor: ad, binding: &pricing.ModelRuleBinding{ModelAlias: model}}
			}
			ad := candidate(tc.model).adaptor
			if err := planNativeProtocol(&in, ad, tc.provider, tc.model, mediaPolicy{}); err != nil {
				t.Fatal(err)
			}
			task := &Task{Model: tc.model, WorkflowVersion: 2, EstTokens: ad.EstimateOutputTokens(in.Model, in.Content, in.Params)}
			service := &Service{}
			if err := service.prepareReplacement(ctx, nil, task, candidate(tc.model), in, mediaPolicy{}, false); err != nil {
				t.Fatalf("equivalent replacement rejected: %v", err)
			}
			if err := service.prepareReplacement(ctx, nil, task, candidate(tc.other), in, mediaPolicy{}, false); err != errUnsupportedAction {
				t.Errorf("changed estimate or tier accepted: %v", err)
			}
		})
	}
}

func TestE05HostedLegacyIsolation(t *testing.T) {
	for _, tc := range []struct{ provider, disabled string }{
		{"hailuo", "hailuo/generation/hailuo-v1"},
		{"kling", "kling/text2video/kling-v1"},
		{"sora", "sora/generate/sora-v1"},
	} {
		in := SubmitInput{Action: "generate", Model: "legacy", InboundPath: "/v1/videos", versioned: true, Params: map[string]any{"prompt": "go", "duration": float64(7)}}
		before := cloneSubmitInput(in)
		policy := mediaPolicy{DisabledAdapters: []string{tc.disabled}}
		if err := planNativeProtocol(&in, taskAdaptors[tc.provider], tc.provider, in.Model, policy); err != nil || in.protocol.Native || !reflect.DeepEqual(in.Params, before.Params) {
			t.Errorf("unconfigured %s changed: %v", tc.provider, err)
		}
	}
}

func TestE05HostedReplacementCapabilities(t *testing.T) {
	for _, tc := range []struct{ vendor, provider, model, version, wire, reference string }{
		{"xai", xaiProvider, "grok-imagine-video", xaiVersion, "json", "none"},
		{"sora", "sora", "sora-2", "sora-v1", "multipart", "file"},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			in, err := hostedInput(tc.vendor, tc.model, "go", nil)
			if err != nil {
				t.Fatal(err)
			}
			in.host = &hostProjection{Vendor: tc.vendor, Operation: "video"}
			in.InboundPath = "/v1/videos"
			in.versioned = true
			in.OrgID = 1
			if tc.reference == "file" {
				in.parts = []videoPart{{Name: "input_reference", Filename: "fixture.png", Data: []byte("fixture")}}
			}
			ctx := relay.WithVendorIngress(t.Context(), tc.vendor, tc.provider)
			ch := &relay.Channel{ID: 2, Provider: tc.provider, BaseURL: "http://127.0.0.1"}
			next := &submitCandidate{channel: ch, adaptor: taskAdaptors[tc.provider]}
			task := &Task{Model: tc.model, WorkflowVersion: 2, EstTokens: next.adaptor.EstimateOutputTokens(in.Model, in.Content, in.Params)}
			p := mediaPolicy{OrgIDs: []uint64{1}, Models: map[string]modelPolicy{tc.model: {}}, Capabilities: []videoCapability{
				{Provider: tc.provider, Model: tc.model, ChannelID: 1, ChannelConfigID: &ch.SelectedConfigID,
					Version: tc.version, Action: "generate", Input: tc.wire, Output: tc.wire, Reference: tc.reference},
			}}
			service := &Service{}
			if err := service.prepareReplacement(ctx, nil, task, next, in, p, false); err != errUnsupportedAction {
				t.Fatalf("replacement borrowed another channel grant: %v", err)
			}
			p.Capabilities[0].ChannelID = ch.ID
			if err := service.prepareReplacement(ctx, nil, task, next, in, p, false); err != nil || next.input.protocol.Version != tc.version {
				t.Fatalf("authorized replacement: version=%q err=%v", next.input.protocol.Version, err)
			}
		})
	}
}
