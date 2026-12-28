package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/crypto"
)

func TestE04Rotation(t *testing.T) {
	t.Run("two nodes", testCredentialLeaseNodes)
	t.Run("scopes", testCredentialLeaseScopes)
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `{"access_token":"synthetic.token","expires_in":10}`)
			return
		}
		w.WriteHeader(401)
		fmt.Fprint(w, "do-not-echo")
	}))
	defer mock.Close()
	raw, _ := testSAJSON(t, mock.URL)
	sa, err := parseGCPServiceAccount(raw)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1950000000, 0)
	if token, err := gcpAccessToken(context.Background(), sa, now); err != nil || token == "" {
		t.Fatal("initial token exchange failed")
	}
	token, err := gcpAccessToken(context.Background(), sa, now.Add(10*time.Second))
	if err == nil || token != "" {
		t.Error("expired token resurrected")
	}
	if err != nil && strings.Contains(err.Error(), "do-not-echo") {
		t.Error("upstream body escaped into error")
	}
}

func leaseFixtures(t *testing.T) (*CredentialManager, *CredentialManager, *atomic.Int64) {
	t.Helper()
	db := pickerDB(t)
	if err := db.Exec(`CREATE TABLE channel_credentials(id INTEGER PRIMARY KEY AUTOINCREMENT,channel_id INTEGER NOT NULL,status INTEGER NOT NULL,credential_enc TEXT NOT NULL,fingerprint TEXT,mode_weight INTEGER DEFAULT 1,created_at DATETIME DEFAULT CURRENT_TIMESTAMP);`).Error; err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("../../../migrations/*_adapter_drivers_pg.sql")
	if err != nil || len(files) != 1 {
		t.Fatal("missing lease migration")
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	// SQLite exercises the shared tables. TestPGExtensionLifecycle checks the trigger.
	tables, _, _ := strings.Cut(string(raw), "-- PostgreSQL route outbox")
	if err = db.Exec(tables).Error; err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring("test:"+base64.StdEncoding.EncodeToString(make([]byte, 32)), "test")
	if err != nil {
		t.Fatal(err)
	}
	clock := new(atomic.Int64)
	clock.Store(1950000000)
	first, second := NewCredentialManager(db, kr), NewCredentialManager(db, kr)
	first.now = func() time.Time { return time.Unix(clock.Load(), 0) }
	second.now = first.now
	return first, second, clock
}

func enrollFixture(t *testing.T, m *CredentialManager, provider, secret, kind, project string, owner uint64) (*Channel, CredentialTarget) {
	t.Helper()
	enc, err := m.kr.Encrypt(secret)
	if err != nil {
		t.Fatal(err)
	}
	ch := &Channel{Name: "lease", Provider: provider, CredentialEnc: enc, BaseURL: "https://fixture.invalid", Models: "m,m2", Status: 1, OwnerOrgID: owner}
	if err = m.db.Create(ch).Error; err != nil {
		t.Fatal(err)
	}
	var cid uint64
	if owner == 0 {
		if err = m.db.Exec("INSERT INTO channel_credentials(channel_id,status,credential_enc) VALUES (?,?,?)", ch.ID, 1, enc).Error; err != nil {
			t.Fatal(err)
		}
		if err = m.db.Table("channel_credentials").Select("id").Where("channel_id=?", ch.ID).Scan(&cid).Error; err != nil {
			t.Fatal(err)
		}
	}
	target := CredentialTarget{OwnerOrgID: owner, ChannelID: ch.ID, CredentialID: cid}
	if err = m.Enroll(t.Context(), target, kind, project, "account-1", 0); err != nil {
		t.Fatal(err)
	}
	return ch, target
}

func testCredentialLeaseNodes(t *testing.T) {
	a, b, clock := leaseFixtures(t)
	exerciseLeaseElection(t, a, b, clock)
}

func exerciseLeaseElection(t *testing.T, a, b *CredentialManager, clock *atomic.Int64) {
	raw, _ := testSAJSON(t, "")
	_, target := enrollFixture(t, a, "vertex", "us-central1|"+raw, "vertex_sa", "my-proj", 0)
	var requests atomic.Int32
	exchange := func(ctx context.Context, sa *gcpServiceAccount, now time.Time) (string, int64, error) {
		requests.Add(1)
		time.Sleep(8 * time.Millisecond)
		return "synthetic.jwt", 100, nil
	}
	a.exchange, b.exchange = exchange, exchange
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Go(func() {
			<-start
			mgr := a
			if i%2 == 1 {
				mgr = b
			}
			token, err := mgr.AccessToken(t.Context(), target, false)
			if token != "synthetic.jwt" || err != nil {
				t.Errorf("valid token unavailable: %v", err)
			}
		})
	}
	close(start)
	wg.Wait()
	if requests.Load() != 1 {
		t.Fatalf("100 calls across 2 nodes caused %d exchanges", requests.Load())
	}
	st, err := a.State(t.Context(), target)
	if err != nil || st.Version != 2 || st.ExpiresAt != clock.Load()+100 || st.RefreshAt <= clock.Load()+60 || st.RefreshAt >= clock.Load()+95 || st.QuotaRemaining != nil || st.UsageSource != "unknown" {
		t.Fatalf("wrong expiry or capacity metadata %#v %v", st, err)
	}
	data, _ := json.Marshal(st)
	if strings.Contains(string(data), "synthetic") || strings.Contains(string(data), "enc:") || strings.Contains(string(data), "private_key") {
		t.Fatal("state leaked credentials")
	}
	clock.Store(st.RefreshAt)
	a.exchange = func(context.Context, *gcpServiceAccount, time.Time) (string, int64, error) {
		return "", 0, errors.New("synthetic-secret")
	}
	if err := a.Refresh(t.Context(), target, st.Version-1); !errors.Is(err, ErrCredentialConflict) {
		t.Fatal("stale operator refresh accepted")
	}
	if err := a.Refresh(t.Context(), target, st.Version); err == nil || strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatal("failed refresh misreported old token as a successful exchange")
	}
	if token, err := a.AccessToken(t.Context(), target, false); err != nil || token != "synthetic.jwt" {
		t.Fatal("valid overlapping access token lost")
	}
	clock.Store(st.ExpiresAt)
	if token, err := a.AccessToken(t.Context(), target, false); err == nil || token != "" || strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatal("expired or disclosed token")
	}
	clock.Add(20)
	entered, release := make(chan struct{}), make(chan struct{})
	a.exchange = func(context.Context, *gcpServiceAccount, time.Time) (string, int64, error) {
		close(entered)
		<-release
		return "late.jwt", 100, nil
	}
	done := make(chan error, 1)
	go func() { _, err := a.AccessToken(t.Context(), target, false); done <- err }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("refresh never started")
	}
	if err = b.ChangeState(t.Context(), target, st.Version, "revoked"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err = <-done; err == nil {
		t.Fatal("stale writer won after revocation")
	}
	if token, err := b.AccessToken(t.Context(), target, true); token != "" || err == nil {
		t.Fatal("revoked token refreshed")
	}
}

func testCredentialLeaseScopes(t *testing.T) {
	a, b, clock := leaseFixtures(t)
	ctx := t.Context()
	ch, target := enrollFixture(t, a, "openai", "initial", "api_key", "project-a", 0)
	foreign, _ := enrollFixture(t, a, "openai", "customer", "api_key", "project-a", 7)
	project, _ := enrollFixture(t, a, "openai", "other", "api_key", "project-b", 0)
	same, _ := enrollFixture(t, a, "openai", "peer", "api_key", "project-a", 0)
	if _, _, ok := a.selectForDispatch(ctx, foreign, 8, 0, "m"); ok {
		t.Fatal("foreign customer authorized")
	}
	if _, _, ok := a.selectForDispatch(ctx, project, 8, target.CredentialID, "m"); ok {
		t.Fatal("identity switch on resume")
	}
	if err := a.Rotate(ctx, target, 1, "next", clock.Load()+300, 60); err != nil {
		t.Fatal(err)
	}
	if err := b.Rotate(ctx, target, 1, "late", clock.Load()+300, 60); err == nil {
		t.Fatal("late rotation overwrote latest key")
	}
	_, enc, ok := b.selectForDispatch(ctx, ch, 8, target.CredentialID, "m")
	if !ok || enc == ch.CredentialEnc {
		t.Fatal("new version unavailable")
	}
	if err := a.validate(ctx, ch, 8, target.CredentialID, "m", ch.CredentialEnc); err != nil {
		t.Fatal("overlap window rejected")
	}
	if err := a.Rollback(ctx, target, 2); err != nil {
		t.Fatal(err)
	}
	if err := a.Rotate(ctx, target, 3, "next-version", clock.Load()+300, 60); err != nil {
		t.Fatal(err)
	}
	clock.Add(60)
	if err := a.validate(ctx, ch, 8, target.CredentialID, "m", ch.CredentialEnc); err == nil {
		t.Fatal("old key still dispatches at boundary")
	}
	_, enc, ok = b.selectForDispatch(ctx, ch, 8, target.CredentialID, "m")
	if !ok {
		t.Fatal("rotated key not found")
	}
	quota := &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"10"}}}
	quota.Header.Set("X-RateLimit-Scope", "model")
	if _, err := a.record(ctx, ch, target.CredentialID, "m", enc, quota); err != nil {
		t.Fatal(err)
	}
	state, err := b.State(ctx, target)
	raw, _ := json.Marshal(state)
	if err != nil || !strings.Contains(string(raw), `"model_resets":[{"model":"m","reset_at":`) {
		t.Error("model reset omitted from credential state")
	}
	if _, _, ok = b.selectForDispatch(ctx, same, 8, 0, "m"); ok {
		t.Fatal("account/model cooldown bypassed")
	}
	for _, tc := range []struct {
		ch    *Channel
		org   uint64
		model string
	}{{same, 8, "m2"}, {foreign, 7, "m"}, {project, 8, "m"}} {
		if _, _, ok := b.selectForDispatch(ctx, tc.ch, tc.org, 0, tc.model); !ok {
			t.Error("unrelated capacity blocked")
		}
	}
	clock.Add(10)
	state, err = b.State(ctx, target)
	raw, _ = json.Marshal(state)
	if err != nil || strings.Contains(string(raw), `"model_resets":`) {
		t.Error("expired model cooldown reported as live")
	}
	if _, _, ok = b.selectForDispatch(ctx, same, 8, 0, "m"); !ok {
		t.Fatal("cooldown did not reset")
	}
	if _, err := a.record(ctx, ch, target.CredentialID, "m", enc, &http.Response{StatusCode: 401}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok = b.selectForDispatch(ctx, ch, 8, 0, "m"); ok {
		t.Fatal("401 credential still active")
	}
	if _, _, ok = b.selectForDispatch(ctx, same, 8, 0, "m"); !ok {
		t.Fatal("401 paused another key")
	}
	quota.Header.Set("X-RateLimit-Scope", "account")
	if _, err = a.record(ctx, same, target.CredentialID, "m", enc, quota); err != nil {
		t.Fatal(err)
	}
	id, peerSecret, ok := b.selectForDispatch(ctx, same, 8, 0, "m")
	if !ok {
		t.Fatal("unrelated key response changed account")
	}
	if _, err = a.record(ctx, same, id, "m", peerSecret, quota); err != nil {
		t.Fatal(err)
	}
	if _, _, ok = b.selectForDispatch(ctx, same, 8, 0, "m2"); ok {
		t.Fatal("account cooldown not shared across models")
	}
	if _, _, ok = b.selectForDispatch(ctx, foreign, 7, 0, "m2"); !ok {
		t.Fatal("platform cooldown leaked to BYOK")
	}

}

func TestLegacyCredentialContinuation(t *testing.T) {
	m, _, _ := leaseFixtures(t)
	ctx := t.Context()
	ch, slot := enrollFixture(t, m, "openai", "original", "api_key", "project", 0)
	other, err := m.kr.Encrypt("other-account")
	if err != nil {
		t.Fatal(err)
	}
	if err = m.db.Exec("INSERT INTO channel_credentials(channel_id,status,credential_enc) VALUES(?,1,?)", ch.ID, other).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		id, enc, ok := CredentialForContinuation(ctx, m.db, ch, 9, 0, "m")
		if !ok || id != slot.CredentialID || enc != ch.CredentialEnc {
			t.Fatal("continuation did not use original mirror")
		}
	}
	if err = m.ChangeState(ctx, slot, 1, "revoked"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := CredentialForContinuation(ctx, m.db, ch, 9, 0, "m"); ok {
		t.Fatal("revoked legacy continuation switched accounts")
	}
	if _, _, ok := CredentialForDispatch(ctx, m.db, ch, 9, 0, "m"); !ok {
		t.Fatal("unrelated new requests lost other account")
	}
	if err = m.db.Exec("DELETE FROM channel_credentials WHERE id = ?", slot.CredentialID).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, ok := CredentialForContinuation(ctx, m.db, ch, 9, 0, "m"); ok {
		t.Fatal("removed legacy continuation switched accounts")
	}
}

func TestManagedVertexDispatchAuthority(t *testing.T) {
	a, b, clock := leaseFixtures(t)
	raw, _ := testSAJSON(t, "")
	ch, target := enrollFixture(t, a, "vertex", "us-central1|"+raw, CredentialVertex, "my-proj", 0)
	ctx := t.Context()
	_, sa, err := parseVertexCred("us-central1|" + raw)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	a.exchange = func(context.Context, *gcpServiceAccount, time.Time) (string, int64, error) {
		n := calls.Add(1)
		return fmt.Sprintf("synthetic-%d", n), 10, nil
	}
	if err = a.Test(ctx, target); err != nil || calls.Load() != 0 {
		t.Fatal("local credential test must not exchange a token")
	}
	if err = a.validate(ctx, ch, 7, target.CredentialID, "m", ch.CredentialEnc); err == nil {
		t.Error("service-account secret was usable without a short-lived token")
	}
	r := &Relay{CredentialLeases: a}
	acquire := func() context.Context {
		t.Helper()
		granted := r.credentialContext(ctx, ch, target.CredentialID)
		token, managed, err := managedVertexToken(granted, sa)
		if err != nil || !managed || token == "" {
			t.Fatalf("grant failed: %v", err)
		}
		if err = a.validate(granted, ch, 7, target.CredentialID, "m", ch.CredentialEnc); err != nil {
			t.Fatalf("fresh grant rejected: %v", err)
		}
		return granted
	}
	old := acquire()
	clock.Add(10)
	if err = a.validate(old, ch, 7, target.CredentialID, "m", ch.CredentialEnc); err == nil {
		t.Error("expired token accepted at dispatch")
	}
	current := acquire()
	if err = a.validate(old, ch, 7, target.CredentialID, "m", ch.CredentialEnc); err == nil {
		t.Error("old token inherited new version")
	}
	unauthorized := func(origin context.Context) {
		req := httptest.NewRequestWithContext(origin, http.MethodPost, "https://fixture.invalid", nil)
		if _, err = b.record(ctx, ch, target.CredentialID, "m", ch.CredentialEnc, &http.Response{Request: req, StatusCode: 401}); err != nil {
			t.Fatal(err)
		}
	}
	unauthorized(old)
	if _, _, ok := b.selectForDispatch(ctx, ch, 7, target.CredentialID, "m"); !ok {
		t.Fatal("delayed 401 paused a different token")
	}
	unauthorized(current)
	if _, _, ok := a.selectForDispatch(ctx, ch, 7, target.CredentialID, "m"); ok {
		t.Fatal("invalid token was not paused")
	}
	st, err := a.State(ctx, target)
	if err != nil || st.ExpiresAt != 0 || st.RefreshAt != 0 {
		t.Fatal("invalid token still cached")
	}
	if err = b.ChangeState(ctx, target, st.Version, "active"); err != nil {
		t.Fatal(err)
	}
	_ = acquire()
	if calls.Load() != 3 {
		t.Fatal("resume reused an invalid token")
	}
	if err = a.db.Exec("UPDATE channels SET base_url=? WHERE id=?", "https://changed.invalid", ch.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = a.AccessToken(ctx, target, true); err == nil || calls.Load() != 3 {
		t.Fatal("refresh ignored a changed authority")
	}
}

func TestCredentialOwnerDrift(t *testing.T) {
	a, _, _ := leaseFixtures(t)
	ch, target := enrollFixture(t, a, "openai", "original", CredentialAPIKey, "project", 0)
	if err := a.ChangeState(t.Context(), target, 1, "revoked"); err != nil {
		t.Fatal(err)
	}
	if err := a.db.Exec("UPDATE channels SET owner_org_id=9 WHERE id=?", ch.ID).Error; err != nil {
		t.Fatal(err)
	}
	ch.OwnerOrgID = 9
	if _, _, ok := a.selectForDispatch(t.Context(), ch, 9, target.CredentialID, "m"); ok {
		t.Error("owner change bypassed revocation during selection")
	}
	if err := a.validate(t.Context(), ch, 9, target.CredentialID, "m", ch.CredentialEnc); err == nil {
		t.Error("owner change bypassed revocation at dispatch")
	}
}

func TestCredentialQuotaEvidence(t *testing.T) {
	a, b, clock := leaseFixtures(t)
	ch, target := enrollFixture(t, a, "openai", "initial", "api_key", "project-a", 0)
	ctx := t.Context()
	reply := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
	reply.Header.Set("X-RateLimit-Remaining", "0")
	record := func() CredentialState {
		t.Helper()
		if _, err := a.record(ctx, ch, target.CredentialID, "m", ch.CredentialEnc, reply); err != nil {
			t.Fatal(err)
		}
		state, err := b.State(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	if state := record(); state.ResetAt != 0 || state.QuotaRemaining == nil || *state.QuotaRemaining != 0 {
		t.Fatal("invented a quota reset when only the remaining capacity was reported")
	}
	if _, _, ok := b.selectForDispatch(ctx, ch, 7, 0, "m"); ok {
		t.Fatal("zero capacity ignored")
	}
	clock.Add(60)
	if state, err := b.State(ctx, target); err != nil || state.QuotaRemaining != nil || state.UsageSource != "unknown" {
		t.Fatal("stale capacity did not age out")
	}
	if _, _, ok := b.selectForDispatch(ctx, ch, 7, 0, "m"); !ok {
		t.Fatal("missing reset caused permanent disablement")
	}
	reply.Header.Set("Retry-After", "10")
	if state := record(); state.ResetAt != clock.Load()+10 {
		t.Fatal("authoritative reset ignored")
	}
}

func TestCredentialOverlapUnauthorized(t *testing.T) {
	for _, currentFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("current_first=%t", currentFirst), func(t *testing.T) {
			m, other, _ := leaseFixtures(t)
			ctx := t.Context()
			ch, target := enrollFixture(t, m, "openai", "old-version", CredentialAPIKey, "test", 0)
			if err := m.Rotate(ctx, target, 1, "new-version", 0, 300); err != nil {
				t.Fatal(err)
			}
			id, current, ok := other.selectForDispatch(ctx, ch, 2, target.CredentialID, "m")
			if !ok || current == ch.CredentialEnc {
				t.Fatal("missing current credential")
			}
			versions := []string{ch.CredentialEnc, current}
			if currentFirst {
				versions[0], versions[1] = versions[1], versions[0]
			}
			for _, enc := range versions {
				if _, err := m.record(ctx, ch, id, "m", enc, &http.Response{StatusCode: 401}); err != nil {
					t.Fatal(err)
				}
			}
			state, err := other.State(ctx, target)
			if err != nil || state.State != "paused" || state.PreviousUntil != 0 {
				t.Fatalf("both versions must be unavailable: %v", err)
			}
			if err := other.Rollback(ctx, target, state.Version); err == nil {
				t.Fatal("rolled back to an unauthorized version")
			}
			if _, _, ok := m.selectForDispatch(ctx, ch, 2, id, "m"); ok {
				t.Fatal("rejected credential can be dispatched")
			}
			if err := m.Rotate(ctx, target, state.Version, "replacement", 0, 300); err != nil {
				t.Fatal(err)
			}
			if err := other.Rollback(ctx, target, state.Version+1); err == nil {
				t.Fatal("rotation restored the rejected version as its overlap predecessor")
			}
		})
	}
}
