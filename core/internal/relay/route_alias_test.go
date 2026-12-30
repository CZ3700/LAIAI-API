package relay

import (
	"context"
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

func TestR02EffectiveLegacyConflicts(t *testing.T) {
	ch := &Channel{Models: "a,ab,ac,ad,ae,az", ModelMapping: `{"re:^a":"one","re:a":"two","ab":"ab","ac*":"prefix","re[1]:^ad":"explicit"}`}
	ch.modelRuleMap = map[string]ChannelModelMeta{"az": {UpstreamModel: "alias"}}
	ch.compile()
	if got := fmt.Sprint(ch.MappingConflicts()); got != "[a ae]" {
		t.Fatalf("legacy matches hidden by stronger rules %v", got)
	}
}

func TestR02ConflictReportHydratedTarget(t *testing.T) {
	ch := Channel{ID: 2, Models: "alpha,beta", hasSubRelations: true, ModelMapping: `{"re:^a":"one","re:^al":"two"}`}
	ch.subTargets = []ChannelSubTargetMeta{
		{ChannelID: 2, ConfigID: 13, APIKeyEnc: "synthetic", ModelMappingJSON: `{"alpha":"one"}`},
		{ChannelID: 2, ConfigID: 11, APIKeyEnc: "synthetic", ModelMappingJSON: `{"re:^a":"two"}`},
		{ChannelID: 2, ConfigID: 12, APIKeyEnc: "synthetic", ModelMappingJSON: `{"re:^a":"three"}`},
	}
	ch.compile()
	r := new(Relay)
	view := &routeSnapshot{revision: 12, channels: []Channel{ch}}
	ctx := context.WithValue(t.Context(), routeContextKey{r}, view)
	report, err := r.MappingReport(ctx, 0, 10)
	if err != nil || report.Revision != 12 || report.Scanned != 1 || len(report.Conflicts) != 1 || report.Conflicts[0].ConfigID != 12 || fmt.Sprint(report.Conflicts[0].Models) != "[alpha]" {
		t.Fatalf("report %+v err %v", report, err)
	}
	if got := view.channels[0].MappingPairs()["re:^a"]; got != "one" {
		t.Fatal("modified live snapshot")
	}
}
