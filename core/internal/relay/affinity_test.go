package relay

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

func computeAffinityKey(session string, id uint64, model string, obj map[string]any) string {
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	if session != "" {
		req.Header.Set("X-Session-ID", session)
	}
	choice, _ := (&Relay{}).affinityFor(req, &identity.APIKey{OrgID: 1, ID: id}, model, obj)
	return choice.key
}
func (s *affinityStore) bind(ctx context.Context, key string, id uint64) {
	obs, _ := s.observe(ctx, affinityChoice{key: key, ttl: affinityTTL})
	s.commit(ctx, obs, affinityTarget{Parent: id, Digest: "synthetic"})
}
func (s *affinityStore) get(ctx context.Context, key string) (uint64, bool) {
	o, _ := s.observe(ctx, affinityChoice{key: key, ttl: affinityTTL})
	return o.target.Parent, o.hit
}

func TestComputeAffinityKey(t *testing.T) {
	t.Parallel()

	longText := strings.Repeat("a", 800) + "TAIL_DIFFERENCE"
	longText2 := strings.Repeat("a", 800) + "OTHER_TAIL"

	tests := []struct {
		name      string
		sessionID string
		keyID     uint64
		model     string
		req       map[string]any
		reqOther  map[string]any
		wantSame  bool
		wantEmpty bool
		wantPref  string
	}{
		{
			name:      "explicit X-Session-Id takes precedence",
			sessionID: "sess-xyz",
			keyID:     11,
			model:     "gpt-4o",
			req:       map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hello"}}},
			reqOther:  map[string]any{"messages": []any{map[string]any{"role": "user", "content": "world"}}},
			wantSame:  true,
			wantPref:  "s:",
		},
		{
			name:     "prompt_cache_key used when no X-Session-Id",
			keyID:    12,
			model:    "gpt-5",
			req:      map[string]any{"prompt_cache_key": "cache-abc", "messages": []any{map[string]any{"role": "user", "content": "hi"}}},
			reqOther: map[string]any{"prompt_cache_key": "cache-abc", "messages": []any{map[string]any{"role": "user", "content": "diff"}}},
			wantSame: true,
			wantPref: "c:",
		},
		{
			name:     "512B canonical prompt prefix ignores differences after 512 bytes",
			keyID:    13,
			model:    "claude-sonnet-4",
			req:      map[string]any{"messages": []any{map[string]any{"role": "system", "content": longText}}},
			reqOther: map[string]any{"messages": []any{map[string]any{"role": "system", "content": longText2}}},
			wantSame: true,
			wantPref: "p:",
		},
		{
			name:      "empty messages without session yields empty affinity key",
			keyID:     14,
			model:     "gpt-4o",
			req:       map[string]any{"messages": []any{}},
			wantEmpty: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k1 := computeAffinityKey(tc.sessionID, tc.keyID, tc.model, tc.req)
			if tc.wantEmpty {
				if k1 != "" {
					t.Fatalf("got %q, want empty affinity key", k1)
				}
				return
			}
			if !strings.HasPrefix(k1, tc.wantPref) {
				t.Fatalf("key = %q, want prefix %q", k1, tc.wantPref)
			}
			if tc.reqOther != nil {
				k2 := computeAffinityKey(tc.sessionID, tc.keyID, tc.model, tc.reqOther)
				if tc.wantSame && k1 != k2 {
					t.Fatalf("keys differ: %q vs %q", k1, k2)
				}
				if !tc.wantSame && k1 == k2 {
					t.Fatalf("keys unexpectedly collided: %q", k1)
				}
			}
		})
	}
}

func TestAffinityPickBYOKAndEviction(t *testing.T) {
	t.Parallel()

	now := time.Now
	r := &Relay{
		Now: now,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	r.aff.init(now)

	ch1 := Channel{ID: 1, Name: "c1", Provider: "openai", Models: "gpt-4o", Weight: 100, Priority: 10, Status: 1}
	ch2 := Channel{ID: 2, Name: "c2", Provider: "openai", Models: "gpt-4o", Weight: 1, Priority: 10, Status: 1}
	ch3 := Channel{ID: 3, Name: "c3-byok-org99", Provider: "openai", Models: "gpt-4o", Weight: 100, Priority: 10, Status: 1, OwnerOrgID: 99}
	ch1.compile()
	ch2.compile()
	ch3.compile()
	snap := []Channel{ch1, ch2, ch3}

	ctx := context.Background()
	affKey := computeAffinityKey("sess-sticky", 1, "gpt-4o", nil)
	r.aff.bind(ctx, affKey, ch2.ID)

	stickyID, ok := r.aff.get(ctx, affKey)
	if !ok || stickyID != ch2.ID {
		t.Fatalf("stickyID=%d ok=%v, want ch2=%d", stickyID, ok, ch2.ID)
	}

	// Sticky binding selects ch2 deterministically over higher-weight ch1 in same tier.
	for i := range 20 {
		picked, err := r.pickSnapshotPolicyWithAffinity(snap, "gpt-4o", 0, nil, "", 1, nil, stickyID)
		if err != nil {
			t.Fatalf("run %d pick error: %v", i, err)
		}
		if picked.ID != ch2.ID {
			t.Fatalf("run %d picked channel %d, want sticky channel %d", i, picked.ID, ch2.ID)
		}
	}

	// BYOK org isolation must never be bypassed by a sticky channel ID belonging to another org.
	pickedOtherOrg, err := r.pickSnapshotPolicyWithAffinity(snap, "gpt-4o", 0, nil, "", 1, nil, ch3.ID)
	if err != nil {
		t.Fatalf("pick other org: %v", err)
	}
	if pickedOtherOrg.ID == ch3.ID {
		t.Fatalf("org 1 request leaked onto org 99 BYOK channel %d via sticky ID", ch3.ID)
	}

	// Evicting ch2 clears sticky mapping immediately.
	r.aff.evictChannel(ctx, ch2.ID)
	if got, found := r.aff.get(ctx, affKey); found || got != 0 {
		t.Fatalf("after evictChannel, got=%d found=%v, want cleared", got, found)
	}

	// Evict via breaker opening or disableChannel helper also clears local entries.
	r.aff.bind(ctx, affKey, ch2.ID)
	for range breakerThreshold {
		permit, _, err := r.AdmitTarget(ctx, &ch2)
		if err != nil || permit == nil {
			t.Fatalf("premature circuit denial %v", err)
		}
		permit.Finish(CircuitFailure)
	}
	if got, found := r.aff.get(ctx, affKey); found || got != 0 {
		t.Fatalf("after breaker tripped, got=%d found=%v, want evicted", got, found)
	}
}

func TestR11StrictVsSoft(t *testing.T) {
	rules, err := ParseAffinityRules(`[{"path":"/v1/chat/completions","model":"team-chat","header":"X-Session-ID","ttl_seconds":300,"strict":true}]`)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`[{"header":"Authorization"}]`,
		`[{"header":"x-api-key"}]`,
		`[{"field":"messages.0.content"}]`,
		`[{"field":"metadata.password"}]`,
		`[{"strict":true,"prefix":true}]`,
		`[{"ttl_seconds":9999999}]`,
	} {
		if _, e := ParseAffinityRules(invalid); e == nil {
			t.Errorf("unsafe rule accepted %s", invalid)
		}
	}
	r := &Relay{affinityRules: rules}
	r.aff.init(time.Now)
	k := &identity.APIKey{ID: 9, OrgID: 4}
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	if _, err := r.affinityFor(req, k, "team-chat", nil); err == nil {
		t.Fatal("strict implicit session")
	}
	req.Header.Set("X-Session-ID", "demo-1")
	a, err := r.affinityFor(req, k, "team-chat", nil)
	if err != nil || !a.strict || a.ttl != 300*time.Second || strings.Contains(a.key, "demo-1") || strings.Contains(a.key, "team-chat") {
		t.Fatalf("key %+v %v", a, err)
	}
	k.OrgID = 5
	b, _ := r.affinityFor(req, k, "team-chat", nil)
	if a.key == b.key {
		t.Fatal("shared between organizations")
	}
	k.OrgID = 4
	r.affinityRules = nil
	explicit, _ := r.affinityFor(req, k, "team-chat", nil)
	req.Header.Del("X-Session-ID")
	cache, _ := r.affinityFor(req, k, "team-chat", map[string]any{"prompt_cache_key": "demo-1"})
	if explicit.key == cache.key || cache.key == "" {
		t.Fatal("cache key and session namespace collided")
	}
	if choice, _ := r.affinityFor(req, k, "team-chat", map[string]any{"previous_response_id": "opaque", "prompt_cache_key": "demo-1"}); choice.key != "" {
		t.Fatal("strong continuation must not use a soft hint")
	}

	ch := &Channel{ID: 5, Provider: "openai", Models: "team-chat", Weight: 1, subTargets: []ChannelSubTargetMeta{{ConfigID: 11, Priority: 2, APIKeyEnc: "a"}, {ConfigID: 12, Priority: 2, APIKeyEnc: "b"}}}
	cand := &routedCandidate{ch: ch, groupName: "default", effectiveWeight: 1}
	snap := &routeSnapshot{byGroupModel: map[routeGroupModelKey][]*routedCandidate{{group: "default", model: "team-chat"}: {cand}}}
	target := affinityTargetFor(hydrateSubTarget(ch, ch.subTargets[0], cand), 0, "a", "team-chat")
	for _, strict := range []bool{false, true} {
		c := newRouteCursor(r, k, snap, "team-chat", nil, nil, "", nil, 0)
		c.pinAffinity(target, strict)
		first, e := c.next(t.Context())
		if e != nil || first.SelectedConfigID != 11 {
			t.Fatalf("wanted config 11 %+v %v", first, e)
		}
		c.fail(first, 0, false)
		second, e := c.next(t.Context())
		if strict && (e == nil || second != nil) {
			t.Fatal("strict account fell back")
		}
		if !strict && (e != nil || second.SelectedConfigID != 12) {
			t.Fatalf("soft fallback %+v %v", second, e)
		}
	}
	ch.subTargets[0].APIKeyEnc = "rotated"
	c := newRouteCursor(r, k, snap, "team-chat", nil, nil, "", nil, 0)
	c.pinAffinity(target, true)
	if _, e := c.next(t.Context()); e == nil {
		t.Fatal("account changed without revalidation")
	}
}

func TestR11CrossNodeEviction(t *testing.T) {
	ctx := t.Context()
	cli := testredis.Start(t)
	var a, b affinityStore
	for _, s := range []*affinityStore{&a, &b} {
		s.init(time.Now)
		s.useRedis(cli)
	}
	key := "s:67e6bd037448"
	hint := affinityChoice{key: key, ttl: 5 * time.Minute}
	target := affinityTarget{Parent: 8, Config: 11, Digest: "aaaa"}
	old, err := a.observe(ctx, hint)
	if err != nil || old.hit {
		t.Fatalf("first %+v %v", old, err)
	}
	if !a.commit(ctx, old, target) {
		t.Fatal("first bind")
	}
	for i := range 100 {
		s := []*affinityStore{&a, &b}[i%2]
		current, err := s.observe(ctx, hint)
		if err != nil || !current.hit || current.target != target {
			t.Fatalf("lookup %d %+v %v", i, current, err)
		}
		if !s.commit(ctx, current, target) {
			t.Fatalf("refresh %d", i)
		}
	}
	stale, _ := a.observe(ctx, hint)
	b.evictChannel(ctx, 8)
	if a.commit(ctx, stale, target) || a.commit(ctx, old, target) {
		t.Fatal("stale writer resurrected an evicted binding")
	}
	for _, s := range []*affinityStore{&a, &b} {
		got, e := s.observe(ctx, hint)
		if e != nil || got.hit {
			t.Fatalf("stale hit %+v %v", got, e)
		}
	}
	fresh, _ := b.observe(ctx, hint)
	next := affinityTarget{Parent: 8, Config: 12, Digest: "bbbb"}
	if !b.commit(ctx, fresh, next) || a.commit(ctx, stale, target) {
		t.Fatal("stale owner overwrote newer selection")
	}
	stored, err := a.observe(ctx, hint)
	if err != nil || stored.target != next {
		t.Fatalf("expected 12 got %+v %v", stored, err)
	}
}

func TestR11ConcurrentStrictFirstUse(t *testing.T) {
	ctx := t.Context()
	cli := testredis.Start(t)
	var a, b affinityStore
	for _, s := range []*affinityStore{&a, &b} {
		s.init(time.Now)
		s.useRedis(cli)
	}
	hint := affinityChoice{key: "s:abc", ttl: time.Minute, strict: true}
	_, l, code := a.begin(ctx, hint)
	if code != 0 || l == nil {
		t.Fatalf("first %d", code)
	}
	defer l.Close()
	if _, second, status := b.begin(ctx, hint); status != 429 || second != nil {
		t.Fatalf("second %d", status)
	}
	l.Close()
	seen, next, status := b.begin(ctx, hint)
	if status != 0 || next == nil {
		t.Fatalf("retry %d", status)
	}
	defer next.Close()
	target := affinityTarget{Parent: 1, Config: 11, Digest: "test"}
	b.save(next.Context, seen, target)
	next.Close()
	after, lease, status := a.begin(ctx, hint)
	if status != 0 || lease != nil || after.target != target {
		t.Fatalf("next %+v, %d", after, status)
	}
}

func TestR11ScopedInvalidation(t *testing.T) {
	for _, shared := range []bool{false, true} {
		name := "local"
		if shared {
			name = "shared"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			first := new(affinityStore)
			first.init(time.Now)
			second := first
			if shared {
				cli := testredis.Start(t)
				second = new(affinityStore)
				second.init(time.Now)
				first.useRedis(cli)
				second.useRedis(cli)
			}
			a := affinityTarget{Parent: 9, Config: 11, Digest: "a"}
			b := affinityTarget{Parent: 9, Config: 12, Digest: "b"}
			session := affinityChoice{key: "s:one", ttl: 5 * time.Minute, strict: true}
			start, err := first.observe(ctx, session)
			if err != nil {
				t.Fatal(err)
			}
			second.evictTarget(ctx, 9, 11)
			if first.commit(ctx, start, a) {
				t.Error("stale writer resurrected 11")
			}
			if !first.commit(ctx, start, b) {
				t.Fatal("could not establish successful binding after 11 failed")
			}
			before, err := first.observe(ctx, session)
			if err != nil || !before.hit || before.target != b {
				t.Fatal("lost binding")
			}
			second.evictTarget(ctx, 9, 11)
			if !first.commit(ctx, before, b) {
				t.Fatal("sibling invalidated refresh")
			}
			stale, err := first.observe(ctx, session)
			if err != nil || !stale.hit || stale.target != b {
				t.Fatal("sibling invalidated lookup")
			}
			second.evictTarget(ctx, 8, 12)
			if first.commit(ctx, stale, b) {
				t.Error("shared final config resurrected by another parent")
			}
			if _, err := first.observe(ctx, session); err == nil {
				t.Error("eviction silently unpinned strict session")
			}
			if !shared {
				session.key = "s:two"
				start, _ = first.observe(ctx, session)
				first.clearLocal()
				if first.commit(ctx, start, b) {
					t.Error("old writer survived full reload")
				}
			}
		})
	}
}
