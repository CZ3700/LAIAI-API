package relay

import (
	"github.com/laiai/laiai-next/core/internal/identity"
	"testing"
)

func TestR03OperationUsesHydratedChildren(t *testing.T) {
	parent := &Channel{ID: 1, Models: "m", Provider: "anthropic", BaseURL: "https://one.invalid", CredentialEnc: "parent", subTargets: []ChannelSubTargetMeta{
		{ConfigID: 11, ProviderType: "anthropic", BaseURL: "https://one.invalid", Priority: 20, APIKeyEnc: "one"},
		{ConfigID: 12, ProviderType: "openai", BaseURL: "https://two.invalid", Priority: 2, APIKeyEnc: "two", ModelMappingJSON: `{"m":"up-m"}`},
	}}
	parent.compile()
	c := &routedCandidate{ch: parent, groupName: "default", effectiveWeight: 37, effectivePriority: 8}
	s := &routeSnapshot{autoByModel: map[string][]*routedCandidate{"m": {c}}}
	parent.routeView = s
	key := &identity.APIKey{OrgID: 4, GroupName: "auto"}
	v, had := s.operationRoutes(key, "m", func(ch *Channel) bool {
		if ch.Provider == "openai" {
			if ch.SelectedConfigID != 12 || ch.CredentialEnc != "two" || ch.UpstreamModel("m") != "up-m" {
				t.Error("evaluated projected child before hydration")
			}
			return true
		}
		return false
	})
	if !had || v == nil {
		t.Fatal("lost authorized parent")
	}
	hit := v.autoByModel["m"][0]
	if len(parent.subTargets) != 2 || len(hit.ch.subTargets) != 1 || hit.effectiveWeight != 37 || hit.ch.subTargets[0].ConfigID != 12 || hit.ch.routeView != s {
		t.Fatal("parent mutated or sibling escaped projection")
	}
	ch, err := newRouteCursor(&Relay{}, key, v, "m", nil, nil, "", nil, 0).next(t.Context())
	if err != nil || ch.SelectedConfigID != 12 || ch.Provider != "openai" {
		t.Fatalf("target err=%v", err)
	}
}
