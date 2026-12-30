package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// PostgreSQL row locks, unique constraints, and DB time are part of the
// dispatch contract. Exercise them in a private, freshly migrated schema.
func TestPGExtensionLifecycle(t *testing.T) {
	ctx := t.Context()
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	kr := testKeyring(t)
	enc, err := kr.Encrypt("synthetic-key")
	if err != nil {
		t.Fatal(err)
	}
	ch := &relay.Channel{ID: 1, Name: "synthetic", Provider: "fixture", BaseURL: "https://fixture.invalid", Status: 1, CredentialEnc: enc, Models: "fx-model"}
	if err = db.Exec("INSERT INTO channels(id,name,provider,base_url,models,credential_enc,status) VALUES(?,?,?,?,?,?,1)", ch.ID, ch.Name, ch.Provider, ch.BaseURL, ch.Models, enc).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec("INSERT INTO channel_credentials(id,channel_id,credential_enc,status) VALUES(1,1,?,1)", enc).Error; err != nil {
		t.Fatal(err)
	}

	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := json.Marshal(map[string]ed25519.PublicKey{"release": pub})
	t.Setenv("LAIAI_ADAPTER_PUBLIC_KEYS", string(keys))
	f := extensionFixture{private: private}
	versions := relay.NewExtensionStore(db)
	pkg := f.pkg(t, "1.0.0", "mapping", "", false)
	v, err := versions.Upload(ctx, pkg, "publisher")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = versions.Trial(ctx, v.Digest, "", "tester"); err != nil {
		t.Fatal(err)
	}
	if err = versions.Approve(ctx, v.Digest, time.Now().Add(time.Hour).Unix(), "reviewer"); err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := db.Raw("SELECT revision FROM route_generation WHERE singleton=1").Scan(&before).Error; err != nil {
		t.Fatal(err)
	}
	scope := relay.ExtensionScope{OrgID: 12, ChannelID: 1, Model: "fx-model"}
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Go(func() {
			_, err := relay.NewExtensionStore(db).Switch(ctx, v.Digest, scope, 0, 10000, false, "operator")
			results <- err
		})
	}
	wg.Wait()
	close(results)
	accepted, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, relay.ErrAdapterConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if accepted != 1 || conflicts != 1 {
		t.Fatal("release compare-and-set did not serialize")
	}
	var activations int64
	if err := db.Raw("SELECT COUNT(*) FROM route_revisions WHERE scope='adapter_bindings' AND revision=? AND access_revision=revision AND published_at IS NULL", before+1).Scan(&activations).Error; err != nil || activations != 1 {
		t.Fatalf("expected one atomic route invalidation, got %d %v", activations, err)
	}
	var snapshot *relay.ExtensionSnapshot
	if err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		snapshot, err = relay.LoadExtensionSnapshot(tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	pin, err := versions.Pin(ctx, snapshot, ch, 12, 42, "fx-model", "chat.text", "session", false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Close()
	if err = pin.Check(ctx, ch, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = versions.Pin(ctx, snapshot, ch, 13, 42, "fx-model", "chat.text", "session", false, false); err == nil {
		t.Fatal("extension crossed org")
	}
	if _, err = versions.Switch(ctx, v.Digest, scope, 1, 10000, true, "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err = versions.Pin(ctx, snapshot, ch, 12, 42, "fx-model", "chat.text", "fresh", false, false); err == nil {
		t.Error("stale snapshot revived a withdrawn version")
	}
	if _, err = versions.Pin(ctx, nil, ch, 12, 42, "fx-model", "chat.text", "fresh", false, false); err == nil {
		t.Fatal("withdrawn version accepted new requests")
	}
	continued, err := versions.Pin(ctx, nil, ch, 12, 42, "fx-model", "chat.text", "session", false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer continued.Close()
	if err = continued.Check(ctx, ch, 1); err != nil {
		t.Fatal(err)
	}
	rows, err := versions.Versions(ctx)
	if err != nil || len(rows) != 1 || rows[0].References != 1 {
		t.Fatalf("reference counts not reported: count=%d err=%v", len(rows), err)
	}
	events, err := versions.History(ctx, v.Digest)
	if err != nil || len(events) != 5 {
		t.Fatalf("expected 5 committed audit events, got %d %v", len(events), err)
	}
	raw, _ := json.Marshal(rows)
	if strings.Contains(string(raw), "synthetic-key") || strings.Contains(string(raw), "signature") {
		t.Fatal("private data exposed")
	}

	mgr := relay.NewCredentialManager(db, kr)
	target := relay.CredentialTarget{ChannelID: 1, CredentialID: 1}
	if err = mgr.Enroll(ctx, target, relay.CredentialAPIKey, "fixture", "synthetic-account", 0); err != nil {
		t.Fatal(err)
	}
	if err = mgr.Rotate(ctx, target, 1, "synthetic-next", 0, 90); err != nil {
		t.Fatal(err)
	}
	if err = relay.ValidateDispatchCredential(ctx, db, ch, 12, 1, "fx-model", enc); err != nil {
		t.Fatal("overlap unexpectedly denied")
	}
	if err = mgr.Rollback(ctx, target, 2); err != nil {
		t.Fatal(err)
	}
	_, selected, ok := relay.CredentialForDispatch(ctx, db, ch, 12, 1, "fx-model")
	if !ok || enc != selected {
		t.Fatal("rollback changed identity")
	}
	success := &http.Response{StatusCode: 200, Header: http.Header{}}
	success.Header.Set("X-RateLimit-Remaining", "9")
	relay.RecordCredentialResponse(ctx, db, ch, 1, "fx-model", enc, success)
	states, err := mgr.List(ctx, 1, 0)
	if err != nil || len(states) != 1 || states[0].QuotaRemaining == nil || *states[0].QuotaRemaining != 9 || states[0].UsageSource != "response_headers" {
		t.Fatal("missing authoritative quota")
	}
	for _, delay := range []string{"90", "1"} {
		limited := &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {delay}}}
		limited.Header.Set("X-RateLimit-Scope", "model")
		relay.RecordCredentialResponse(ctx, db, ch, 1, "fx-model", enc, limited)
	}
	if _, _, ok = relay.CredentialForDispatch(ctx, db, ch, 12, 1, "fx-model"); ok {
		t.Fatal("model cooldown ignored")
	}
	if _, _, ok = relay.CredentialForDispatch(ctx, db, ch, 12, 1, "other"); !ok {
		t.Fatal("model cooldown leaked")
	}
	if err = mgr.ChangeState(ctx, target, 3, "revoked"); err != nil {
		t.Fatal(err)
	}
	if err = relay.ValidateDispatchCredential(ctx, db, ch, 12, 1, "other", enc); err == nil {
		t.Fatal("revoked credential available")
	}
}

// Both channels can select the old preset before enrollment. Only one
// channel may subsequently hold and rotate its managed credential.
func TestPGCredentialConfigAuthority(t *testing.T) {
	ctx := t.Context()
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	kr := testKeyring(t)
	enc, err := kr.Encrypt("synthetic-child")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO channel_configs(id,name,provider_type,base_url,api_key_enc,status) VALUES(5,'child','openai','https://fixture.invalid',?,1)", enc).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{1, 2} {
		if err := db.Exec("INSERT INTO channels(id,name,provider,base_url,models,credential_enc,status) VALUES(?,?,'openai','https://parent.invalid','m','',1)", id, fmt.Sprintf("parent-%d", id)).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("INSERT INTO channel_sub_targets(channel_id,config_id,status) VALUES(?,5,1)", id).Error; err != nil {
			t.Fatal(err)
		}
	}
	var wins [2]bool
	var wg sync.WaitGroup
	for i := range wins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			target := relay.CredentialTarget{ChannelID: uint64(i + 1), ConfigID: 5}
			manager := relay.NewCredentialManager(db, kr)
			wins[i] = manager.Enroll(ctx, target, "api_key", "fixture", "test", 0) == nil
		}()
	}
	wg.Wait()
	if wins[0] == wins[1] {
		t.Fatal("shared configuration did not get exactly one authority")
	}
	for i, want := range wins {
		ch, err := relay.LoadChannelForID(db, uint64(i+1))
		if err != nil {
			t.Fatal(err)
		}
		relay.HydrateChannelConfig(db, ch, 5)
		if _, _, got := relay.CredentialForDispatch(ctx, db, ch, 10, 0, "m"); got != want {
			t.Fatal("configuration eligible outside the managing channel")
		}
	}
	winner, other := uint64(1), uint64(2)
	if wins[1] {
		winner, other = other, winner
	}
	target := relay.CredentialTarget{ChannelID: winner, ConfigID: 5}
	if err := db.Exec("DELETE FROM channels WHERE id=?", winner).Error; err == nil {
		t.Fatal("direct delete bypassed managed configuration cleanup")
	}
	detach := func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := relay.EraseCredentialLeases(tx, relay.CredentialTarget{ChannelID: winner}); err != nil {
				return err
			}
			return tx.Exec("DELETE FROM channels WHERE id=?", winner).Error
		})
	}
	if err := detach(); err == nil {
		t.Fatal("shared preset detached without unlinking")
	}
	if err := db.Exec("DELETE FROM channel_sub_targets WHERE channel_id=? AND config_id=5", other).Error; err != nil {
		t.Fatal(err)
	}
	if err := detach(); err != nil {
		t.Fatal(err)
	}
	manager := relay.NewCredentialManager(db, kr)
	state, err := manager.State(ctx, target)
	if err != nil || state.State != "paused" || manager.AllowsUnmanagedAccess(ctx, 0, 5) {
		t.Fatal("removed owner unlocked managed preset")
	}
	if err := manager.ChangeState(ctx, target, state.Version, "active"); err == nil {
		t.Fatal("missing parent restored managed preset")
	}
}

func TestPGCredentialConcurrentRejections(t *testing.T) {
	ctx := t.Context()
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	kr := testKeyring(t)
	old, err := kr.Encrypt("synthetic-old")
	if err != nil {
		t.Fatal(err)
	}
	ch := &relay.Channel{ID: 1, Name: "fixture", Provider: "openai", BaseURL: "https://fixture.invalid", Models: "m", Status: 1, CredentialEnc: old}
	if err = db.Exec("INSERT INTO channels(id,name,provider,base_url,models,credential_enc,status) VALUES(?,?,?,?,?,?,1)", ch.ID, ch.Name, ch.Provider, ch.BaseURL, ch.Models, old).Error; err != nil {
		t.Fatal(err)
	}
	mgr := relay.NewCredentialManager(db, kr)
	target := relay.CredentialTarget{ChannelID: ch.ID}
	if err = mgr.Enroll(ctx, target, relay.CredentialAPIKey, "fixture", "synthetic-account", 0); err != nil {
		t.Fatal(err)
	}
	if err = mgr.Rotate(ctx, target, 1, "synthetic-current", 0, 300); err != nil {
		t.Fatal(err)
	}
	_, current, ok := relay.CredentialForDispatch(ctx, db, ch, 12, 0, "m")
	if !ok || current == "" || old == current {
		t.Fatal("rotation unavailable")
	}
	if err = relay.ValidateDispatchCredential(ctx, db, ch, 12, 0, "m", old); err != nil {
		t.Fatal("overlap unavailable")
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 5 {
		for _, enc := range []string{current, old} {
			wg.Go(func() {
				<-start
				relay.RecordCredentialResponse(ctx, db, ch, 0, "m", enc, &http.Response{StatusCode: http.StatusUnauthorized})
			})
		}
	}
	close(start)
	wg.Wait()
	state, err := mgr.State(ctx, target)
	if err != nil || state.State != "paused" || state.Version != 4 || state.PreviousUntil != 0 {
		t.Fatalf("rejections lost or applied twice (%+v %v)", state, err)
	}
	if mgr.Rollback(ctx, target, state.Version) == nil {
		t.Fatal("rollback revived a rejected credential")
	}
}
