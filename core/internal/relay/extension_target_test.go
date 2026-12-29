package relay

import (
	"testing"

	"github.com/laiai/laiai-next/core/internal/pricing"
)

func TestExtensionTargetMatchesMeasuredDeployment(t *testing.T) {
	view := &routeSnapshot{revision: 8, catalog: routeCatalog{bindings: map[string]*pricing.ModelRuleBinding{
		"public":     {ModelAlias: "deployment"},
		"deployment": {ModelAlias: "double"},
	}}}
	ch := &Channel{ID: 7, Provider: "signed", BaseURL: "https://example.invalid", routeView: view}
	first := extensionScopeHash(ch, "public")
	if got := ch.UpstreamModel("public"); got != "deployment" {
		t.Errorf("channel target %q", got)
	}
	if got := measuredTarget(ch, "public"); got.revision != 8 || got.tokenizer != "signed\x00deployment" {
		t.Fatalf("measurement used a different target: %+v", got)
	}
	view.catalog.bindings["public"].ModelAlias = "other"
	if first == extensionScopeHash(ch, "public") {
		t.Error("different deployment reused signed session scope")
	}
	ch.ModelMapping = `{"public":"public"}`
	if got := ch.UpstreamModel("public"); got != "public" {
		t.Errorf("explicit identity mapping lost: %q", got)
	}
	if got := measuredTarget(ch, "public"); got.tokenizer != "signed\x00public" {
		t.Error("measured target ignored explicit identity mapping")
	}
}
