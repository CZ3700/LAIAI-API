package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestReplicateFluxInput(t *testing.T) {
	const model = "black-forest-labs/flux-1.1-pro"
	build := func(t *testing.T, up string, body string) map[string]any {
		t.Helper()
		r, err := buildReplicateImagesRequest(context.Background(), &Channel{BaseURL: "https://api.replicate.com"}, "synthetic", []byte(body), up)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		obj, ok := strictObject(b)
		if !ok || len(obj) != 1 {
			t.Fatal("invalid envelope")
		}
		input, ok := obj["input"].(map[string]any)
		if !ok {
			t.Fatal("missing prediction input")
		}
		return input
	}
	for name, raw := range map[string]string{
		"flat":          `{"prompt":"a sunset","seed":37,"output_format":"png","prompt_upsampling":true}`,
		"nested":        `{"prompt":"a sunset","input":{"seed":37,"output_format":"png","prompt_upsampling":true}}`,
		"mixed":         `{"prompt":"a sunset","input":{"seed":37},"extra_fields":{"output_format":"png"},"prompt_upsampling":true}`,
		"nested_prompt": `{"input":{"prompt":"a sunset","seed":37,"output_format":"png","prompt_upsampling":true}}`,
		"repeated":      `{"prompt":"a sunset","seed":37,"input":{"prompt":"a sunset","seed":37,"output_format":"png"},"extra_fields":{"output_format":"png","prompt_upsampling":true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got := build(t, model, raw)
			if !reflect.DeepEqual(got, map[string]any{"prompt": "a sunset", "seed": json.Number("37"), "output_format": "png", "prompt_upsampling": true}) {
				t.Errorf("unexpected prediction input %v", got)
			}
		})
	}

	t.Run("precision_and_size", func(t *testing.T) {
		got := build(t, model, `{"prompt":"p","size":"1792x1024","extra_fields":{"seed":9007199254740993,"prompt_upsampling":false,"output_quality":0}}`)
		if !reflect.DeepEqual(got, map[string]any{"prompt": "p", "aspect_ratio": "16:9", "seed": json.Number("9007199254740993"), "prompt_upsampling": false, "output_quality": json.Number("0")}) {
			t.Error(got)
		}
	})

	t.Run("custom_dimensions", func(t *testing.T) {
		got := build(t, model, `{"prompt":"p","input":{"width":1024,"height":512,"aspect_ratio":"custom","safety_tolerance":1,"seed":-1}}`)
		if got["width"] != json.Number("1024") || got["height"] != json.Number("512") || got["aspect_ratio"] != "custom" || got["safety_tolerance"] != json.Number("1") || got["seed"] != json.Number("-1") {
			t.Fatal(got)
		}
	})
	t.Run("alias_seed", func(t *testing.T) {
		body, up := mappedBodyWithName([]byte(`{"model":"public","prompt":"p","extra_fields":{"seed":9223372036854775807}}`), "public", model)
		got := build(t, up, string(body))
		if got["seed"] != json.Number("9223372036854775807") {
			t.Fatal(got)
		}
	})
	t.Run("custom_unchanged", func(t *testing.T) {
		got := build(t, "custom/illustrator", `{"prompt":"p","input":{"prompt":"other"},"extra_fields":{"count":2}}`)
		if !reflect.DeepEqual(got, map[string]any{"prompt": "p", "input": map[string]any{"prompt": "other"}, "extra_fields": map[string]any{"count": json.Number("2")}}) {
			t.Error(got)
		}
	})
	for name, raw := range map[string]string{
		"count":           `{"prompt":"p","n":1,"input":{"num_outputs":2}}`,
		"alias":           `{"prompt":"p","extra_fields":{"num_images":2}}`,
		"batch":           `{"prompt":"p","input":{"batch_size":4}}`,
		"nested_model":    `{"prompt":"p","input":{"model":"other"}}`,
		"prompt":          `{"prompt":"p","input":{"prompt":"other"}}`,
		"seed":            `{"prompt":"p","seed":37,"extra_fields":{"seed":17}}`,
		"shadow":          `{"prompt":"p","input":{"seed":42},"extra_fields":{"seed":41}}`,
		"integer":         `{"prompt":"p","input":{"seed":1.25}}`,
		"null":            `{"prompt":"p","extra_fields":null}`,
		"malformed":       `{"prompt":"p","input":[]}`,
		"duplicate":       `{"prompt":"p","input":{"seed":1,"seed":2}}`,
		"case":            `{"prompt":"p","input":{"Seed":1}}`,
		"shape":           `{"prompt":"p","extra_fields":{"output_format":[]}}`,
		"wrong_type":      `{"prompt":"p","extra_fields":{"prompt_upsampling":"true"}}`,
		"unsupported":     `{"prompt":"p","extra_fields":{"other":"value"}}`,
		"conflict_object": `{"prompt":"p","seed":{"n":1},"input":{"seed":3}}`,
		"quality":         `{"prompt":"p","input":{"output_quality":101}}`,
		"out_of_range":    `{"prompt":"p","input":{"seed":9223372036854775808}}`,
		"wrong_mode":      `{"prompt":"p","input":{"width":1024,"height":512}}`,
		"dimensions":      `{"prompt":"p","input":{"aspect_ratio":"custom","width":1024}}`,
		"too_large":       `{"prompt":"p","input":{"aspect_ratio":"custom","width":2048,"height":512}}`,
		"subpixel":        `{"prompt":"p","input":{"aspect_ratio":"custom","width":1023,"height":512}}`,
		"size_ratio":      `{"prompt":"p","size":"1024x1024","input":{"aspect_ratio":"16:9"}}`,
		"size_custom":     `{"prompt":"p","size":"1024x1024","input":{"aspect_ratio":"custom","width":1024,"height":512}}`,
		"duplicate_count": `{"prompt":"p","n":2,"n":1,"input":{"seed":1}}`,
		"count_mismatch":  `{"prompt":"p","n":2,"input":{"seed":1}}`,
		"outer_count":     `{"prompt":"p","input":{"seed":1},"num_outputs":5}`,
		"outer_seed":      `{"prompt":"p","seed":[],"input":{"output_quality":50}}`,
		"outer_ratio":     `{"prompt":"p","aspect_ratio":false,"extra_fields":{"seed":2}}`,
		"unknown_size":    `{"prompt":"p","size":"99x123","extra_fields":{"seed":2}}`,
		"non_text_size":   `{"prompt":"p","size":false,"extra_fields":{"seed":2}}`,
		"bad_quality":     `{"prompt":"p","input":{"safety_tolerance":0}}`,
		"messages":        `{"input":{"messages":[]}}`,
		"no_prompt":       `{"input":{"seed":2}}`,
	} {
		t.Run("reject_"+name, func(t *testing.T) {
			req, err := buildReplicateImagesRequest(context.Background(), &Channel{BaseURL: "https://api.replicate.com"}, "synthetic", []byte(raw), model)
			var problem *relayInputError
			if req != nil || !errors.As(err, &problem) {
				t.Errorf("expected client parameter error, got %v", err)
			}
		})
	}
}
