package relay

import (
	"math/rand/v2"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
)

func TestR04TierCursor(t *testing.T) {
	r := &Relay{}
	key := &identity.APIKey{OrgID: 1}
	group := routeGroupModelKey{group: "default", model: "m"}
	rng := rand.New(rand.NewPCG(5, 306))
	for i := range 10000 {
		var all []*routedCandidate
		for id := 1; id <= 3; id++ {
			ch := &Channel{ID: uint64(id), Provider: "openai", Models: "m", Priority: 4 - id, Weight: 1, CredentialEnc: "fake"}
			if i%2 == 1 && id == 1 {
				ch.subTargets = []ChannelSubTargetMeta{{ConfigID: 10, Priority: 10, APIKeyEnc: "one"}, {ConfigID: 11, Priority: 5, APIKeyEnc: "two"}, {ConfigID: 10, Priority: 10, APIKeyEnc: "one"}}
			}
			c := &routedCandidate{ch: ch, groupName: "default", effectivePriority: ch.Priority, effectiveWeight: ch.Weight}
			all = append(all, c, c)
		}
		rng.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		s := &routeSnapshot{byGroupModel: map[routeGroupModelKey][]*routedCandidate{group: all}, byokByOrg: map[uint64][]*Channel{2: {{ID: 4, OwnerOrgID: 2, Models: "m", Priority: 999}}}}
		want := [][2]uint64{{1, 0}, {2, 0}, {3, 0}}
		if i%2 == 1 {
			want = [][2]uint64{{1, 10}, {1, 11}, {2, 0}, {3, 0}}
		}
		parents, subs := map[uint64]bool{}, map[uint64]bool{}
		for attempt, exp := range want {
			ch, err := r.pickRoutedChannel(t.Context(), key, s, "m", attempt, parents, subs, "", nil, 0)
			if err != nil || ch == nil {
				t.Fatalf("case=%d attempt=%d missing %v", i, attempt, err)
			}
			if [2]uint64{ch.ID, ch.SelectedConfigID} != exp {
				t.Fatalf("case=%d attempt=%d got %d/%d want %v", i, attempt, ch.ID, ch.SelectedConfigID, exp)
			}
			MarkAttemptFailed(ch, parents, subs)
		}
		for _, model := range []string{"m", "other"} {
			if _, err := r.pickRoutedChannel(t.Context(), key, s, model, len(want), parents, subs, "", nil, 0); err == nil {
				t.Fatalf("extra dispatch for %s", model)
			}
		}
	}
}

func TestR03ChildScopes(t *testing.T) {
	base := &Channel{ID: 1, Provider: "openai", BaseURL: "https://parent.test", CredentialEnc: "wrong", Models: "m", subTargets: []ChannelSubTargetMeta{
		{ConfigID: 101, ProviderType: "gemini", BaseURL: "https://bad.test", Priority: 30},
		{ConfigID: 102, ProviderType: "anthropic", BaseURL: "https://second.test", Priority: 20, APIKeyEnc: "two"},
		{ConfigID: 103, ProviderType: "gemini", BaseURL: "https://third.test", Priority: 10, APIKeyEnc: "three"},
	}}
	base.compile()
	cand := &routedCandidate{ch: base, groupName: "default", effectiveWeight: 1}
	s := &routeSnapshot{autoByModel: map[string][]*routedCandidate{"m": {cand}}}
	key := &identity.APIKey{OrgID: 4, GroupName: "auto"}
	for _, p := range []struct {
		pref *providerPref
		id   uint64
		enc  string
	}{
		{nil, 102, "two"},
		{&providerPref{order: []string{"gemini"}}, 103, "three"},
		{&providerPref{only: map[string]bool{"gemini": true}}, 103, "three"},
	} {
		cursor := newRouteCursor(&Relay{}, key, s, "m", nil, nil, "", p.pref, 0)
		got, err := cursor.next(t.Context())
		if err != nil || got.SelectedConfigID != p.id || got.CredentialEnc != p.enc {
			t.Fatalf("wanted %d %v", p.id, err)
		}
		cursor.fail(got, 0, false)
		next, err := cursor.next(t.Context())
		if p.pref != nil && len(p.pref.only) > 0 {
			if err == nil {
				t.Fatalf("escaped provider filter: %d", next.SelectedConfigID)
			}
		} else if err != nil || next.SelectedConfigID == p.id {
			t.Fatal("untried sibling was lost")
		}
	}
	if owned := s.visibleModels(key, nil)["m"]; owned != "anthropic" {
		t.Errorf("reported parent instead of selected provider: %q", owned)
	}
	base.subTargets = nil
	base.hasSubRelations = true
	if _, found := s.visibleModels(key, nil)["m"]; found {
		t.Error("disabled children restored the parent")
	}
}

func TestR04SiblingCredentials(t *testing.T) {
	ch := &Channel{ID: 5, Provider: "openai", Models: "m", Credentials: []ChannelCredential{cred(5, 5, 1), cred(6, 5, 1)}}
	cand := &routedCandidate{ch: ch, groupName: "default"}
	snap := &routeSnapshot{autoByModel: map[string][]*routedCandidate{"m": {cand, cand}}}
	cursor := newRouteCursor(&Relay{}, &identity.APIKey{GroupName: "auto"}, snap, "m", nil, nil, "", nil, 0)
	cursor.fail(ch, 5, true)
	out, err := cursor.next(t.Context())
	if err != nil || len(out.Credentials) != 1 || out.Credentials[0].ID != 6 || len(ch.Credentials) != 2 {
		t.Fatal("credential exclusions leaked")
	}
	cursor.fail(out, 6, true)
	if _, err := cursor.next(t.Context()); err == nil {
		t.Fatal("credentials exhausted")
	}
}
