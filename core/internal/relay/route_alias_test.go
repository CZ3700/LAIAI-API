package relay

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestR02StableMapping(t *testing.T) {
	pairs := []string{`"vision-*":"v1"`, `"vision-pro":"vendor-v2"`, `"v*":"short"`, `"re:.*":"last"`, `"re[1]:^custom":"early"`, `"re[2]:^c":"second"`, `"re:^a":"alpha"`, `"keep":"keep"`}
	rng := rand.New(rand.NewPCG(23, 57))
	for i := range 1000 {
		rng.Shuffle(len(pairs), func(a, b int) { pairs[a], pairs[b] = pairs[b], pairs[a] })
		ch := &Channel{ModelMapping: "{" + strings.Join(pairs, ",") + "}", Models: "vision-pro,vision-lite,custom,keep", modelRuleMap: map[string]ChannelModelMeta{"vision-pro": {UpstreamModel: "vendor-v2"}}}
		ch.compile()
		var sub = hydrateSubTarget(ch, ChannelSubTargetMeta{ConfigID: 9, APIKeyEnc: "synthetic", ModelMappingJSON: `{"vision-pro":"vendor-v3"}`}, &routedCandidate{ch: ch})
		for model, want := range map[string]string{"vision-pro": "vendor-v3", "vision-lite": "v1", "v": "short", "custom": "early", "case": "second", "keep": "keep", "anything": "last"} {
			if got := sub.UpstreamModel(model); got != want {
				t.Fatalf("iteration %d model %s = %q, want %q", i, model, got, want)
			}
		}
		if ch.UpstreamModel("vision-pro") != "vendor-v2" {
			t.Fatal("child changed parent")
		}
	}
	for _, raw := range []string{`{"re:[":"x"}`, `{"re[no]:z":"y"}`, `{"model":"x","model":"y"}`, `{"broken":""}`, `{`} {
		if err := ValidateModelMapping(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	parent := &Channel{Models: "alpha,alps", ModelMapping: `{"re:^al":"wild","re:^a":"base"}`}
	parent.compile()
	if got := fmt.Sprint(parent.MappingConflicts()); got != "[alpha alps]" {
		t.Fatalf("overlap=%v", got)
	}
	if model, ok := (&Channel{ModelMapping: `{"keep":"keep"}`}).mappedModel("keep"); !ok || model != "keep" {
		t.Fatal("identity must beat binding alias")
	}
}
