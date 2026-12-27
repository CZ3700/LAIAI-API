package relay

import (
	"context"
	"encoding/json"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"testing"
	"time"
)

func TestR13ExactProbeEvidence(t *testing.T) {
	now := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	r := &Relay{Now: func() time.Time { return now }}
	ch := &Channel{ID: 42, Provider: "openai", BaseURL: "http://127.0.0.1:1", CredentialEnc: "fixture", routeView: &routeSnapshot{}}
	ch.routeView.catalog.bindings = map[string]*pricing.ModelRuleBinding{"alias": {ModelAlias: "deployed"}}
	probe := ProtocolProfile{Operation: ModeChat, Version: "v1", Model: "deployed", Provider: "openai", Project: "fixture", Deployment: "local", Region: "local", Features: map[string]ProtocolFeature{"text": {Level: levelNative}}}
	spec := attemptSpec{operation: "chat", model: "alias"}
	set := func() {
		t.Helper()
		p, err := ProbeProtocol(t.Context(), ch, probe, now, func(context.Context, RelayMode, string, string) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(map[string]any{"protocols": []ProtocolProfile{p}})
		if err != nil {
			t.Fatal(err)
		}
		ch.ConfigJSON = string(data)
	}
	set()
	if !r.probeAllowsExploration(ch, spec) {
		t.Fatal("verified alias did not qualify")
	}
	if r.probeAllowsExploration(ch, attemptSpec{operation: "responses", model: "alias"}) {
		t.Fatal("wrong operation")
	}
	spec.stream = true
	if r.probeAllowsExploration(ch, spec) {
		t.Fatal("stream was not verified")
	}
	probe.Features["stream"] = ProtocolFeature{Level: levelNative}
	set()
	if !r.probeAllowsExploration(ch, spec) {
		t.Fatal("verified stream did not qualify")
	}
	now = now.AddDate(0, 0, 2)
	if r.probeAllowsExploration(ch, spec) {
		t.Fatal("stale evidence")
	}
	now = now.AddDate(0, 0, -3)
	if r.probeAllowsExploration(ch, spec) {
		t.Fatal("future evidence")
	}
	now = now.AddDate(0, 0, 1)
	ch.CredentialEnc = "changed"
	if r.probeAllowsExploration(ch, spec) {
		t.Fatal("rotated account reused old evidence")
	}
	ch.CredentialEnc = "fixture"
	probe.Suspended = true
	set()
	if r.probeAllowsExploration(ch, spec) {
		t.Fatal("suspended deployment")
	}
}
