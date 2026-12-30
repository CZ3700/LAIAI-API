package forward

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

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
