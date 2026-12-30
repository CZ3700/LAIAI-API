package forward

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestStudioMediaRoutes(t *testing.T) {
	for _, tc := range []struct{ name, category, path, config, want string }{
		{"preset", "音频", "/v1/audio/generations", `{"path_rewrites":[{"old":"/v1/audio/speech","new":"/api/v3/contents/generations"}]}`, "/api/v3/contents/generations"},
		{"explicit generation", "音频", "/v1/audio/generations", `{"path_rewrites":[{"old":"/v1/audio/speech","new":"/speech"},{"old":"/v1/audio/generations","new":"/generate"}]}`, "/generate"},
		{"explicit passthrough", "音频", "/v1/audio/generations", `{"path_passthrough":["/v1/audio/generations"],"path_rewrites":[{"old":"/v1/audio/speech","new":"/speech"}]}`, "/v1/audio/generations"},
		{"unrelated operation", "音频", "/v1/audio/generations", `{"path_rewrites":[{"old":"/v1/audio/transcriptions","new":"/asr"}]}`, ""},
		{"official edit", "图片", "/v1/images/edits", `{"target_type":"gpt","path_rewrite":{"old":"/v1/images/generations","new":"/v1/images/generations"}}`, "/v1/images/edits"},
		{"unsupported edit", "图片", "/v1/images/edits", `{"target_type":"volcengine_image","path_rewrite":{"old":"/v1/images/generations","new":"/api/v3/images/generations"}}`, ""},
		{"compatible ASR", "音频", "/v1/audio/transcriptions", `{"path_rewrite":{"old":"/v1/audio/speech","new":"/v1/audio/speech"}}`, "/v1/audio/transcriptions"},
		{"explicit ASR", "音频", "/v1/audio/transcriptions", `{"path_rewrites":[{"old":"/v1/audio/speech","new":"/v1/audio/speech"},{"old":"/v1/audio/transcriptions","new":"/recognize"}]}`, "/recognize"},
		{"speech only", "音频", "/v1/audio/transcriptions", `{"path_rewrite":{"old":"/v1/audio/speech","new":"/api/v3/tts/create"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := ParseForwardConfig(tc.config, CategoryEndpoint(tc.category), tc.path, "test", 1, "studio", "test-model")
			if tc.want == "" {
				if !errors.Is(err, ErrUnmatchedPath) {
					t.Fatalf("unexpected fallback: %q, %v", out.UpstreamPath, err)
				}
			} else if err != nil || out.UpstreamPath != tc.want {
				t.Fatalf("got %q (%v), want %q", out.UpstreamPath, err, tc.want)
			}
		})
	}
}

func TestR02AliasPathParity(t *testing.T) {
	db := setupForwardTestDB(t)
	rule := ForwardRule{Category: "向量", Name: "dual", EID: "r02", IsActive: 1, ConfigJSON: `{"path_rewrites":[{"old":"/v1/rerank","new":"/bad"},{"old":"/v1/embeddings","new":"/v1beta/models/${model}:embedContent"},{"old":"/v1beta/models/{model}:embedContent","new":"/api/{model}/embed"}]}`}
	if err := db.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO model_rule_bindings (model,forward_rule_ids) VALUES (?,?)", "vision-pro", fmt.Sprintf("[%d]", rule.ID)).Error; err != nil {
		t.Fatal(err)
	}
	r := NewResolver(time.Minute)
	for _, tier := range []struct{ cm, channel uint64 }{{0, 0}, {rule.ID, 0}, {0, rule.ID}} {
		for _, tc := range []struct{ path, want string }{
			{"/v1/embeddings", "/v1beta/models/vendor-v3:embedContent"},
			{"/v1beta/models/vision-pro:embedContent", "/api/vendor-v3/embed"},
		} {
			out, err := r.ResolveRoute(t.Context(), db, RouteRequest{Model: "vision-pro", UpstreamModel: "vendor-v3", Category: "嵌入", Path: tc.path, ModelRule: tier.cm, ChannelRule: tier.channel})
			if err != nil || out == nil || out.Model != "vision-pro" || out.UpstreamPath != tc.want {
				t.Fatalf("tier=%+v path=%s result=%v err=%v", tier, tc.path, out, err)
			}
		}
		_, err := r.ResolveRoute(t.Context(), db, RouteRequest{Model: "vision-pro", Category: "向量", Path: "/unmatched", ModelRule: tier.cm, ChannelRule: tier.channel})
		if !errors.Is(err, ErrUnmatchedPath) {
			t.Errorf("unmatched entry used first template: %v", err)
		}
	}
}
