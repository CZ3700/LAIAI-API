package relay

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestExtensionReplaceExpiredDefaults(t *testing.T) {
	manager, _, clock := leaseFixtures(t)
	ctx := t.Context()
	ch, _ := enrollFixture(t, manager, "fixture", "synthetic", CredentialAPIKey, "fixture", 0)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	store := NewExtensionStore(manager.db)
	store.keys = map[string]ed25519.PublicKey{"publisher": public}
	store.now = func() time.Time { return time.Unix(clock.Load(), 0) }
	scope := ExtensionScope{OrgID: 2, ChannelID: ch.ID, Model: "m"}
	publish := func(version int, lifetime int64, against string) string {
		t.Helper()
		raw := strings.Replace(fixtureManifest, "1.0.0", fmt.Sprintf("%d.0.0", version), 1)
		raw = strings.Replace(raw, "/v2/generate", fmt.Sprintf("/v%d/generate", version), 1)
		pkg := SignedAdapter{KeyID: "publisher", ExpiresAt: clock.Load() + lifetime, Manifest: []byte(raw)}
		msg, err := pkg.SigningBytes()
		if err != nil {
			t.Fatal(err)
		}
		pkg.Signature = ed25519.Sign(private, msg)
		row, err := store.Upload(ctx, pkg, "publisher")
		if err != nil {
			t.Fatal(err)
		}
		proof, err := store.Trial(ctx, row.Digest, against, "tester")
		if err != nil || !proof.Passed || proof.Against != against || against != "" && !proof.Changed {
			t.Fatalf("trusted trial comparison failed: %v", err)
		}
		if err = store.Approve(ctx, row.Digest, pkg.ExpiresAt, "approver"); err != nil {
			t.Fatal(err)
		}
		return row.Digest
	}
	first := publish(1, 5, "")
	if _, err = store.Switch(ctx, first, scope, 0, 10000, false, "admin"); err != nil {
		t.Fatal(err)
	}
	second := publish(2, 10, first)
	if _, err = store.Switch(ctx, second, scope, 1, 10000, false, "admin"); err != nil {
		t.Fatal(err)
	}
	clock.Add(11)
	if _, _, err = store.load(manager.db, second, true); err == nil {
		t.Fatal("expired package was still executable")
	}
	third := publish(3, 60, second)
	if _, err = store.Switch(ctx, third, scope, 1, 10000, false, "admin"); !errors.Is(err, ErrAdapterConflict) {
		t.Fatal("replacement accepted stale revision")
	}
	next, err := store.Switch(ctx, third, scope, 2, 10000, false, "admin")
	if err != nil || next.Revision != 3 || next.PreviousDigest != second || next.Digest != third {
		t.Fatalf("replacement failed: %v", err)
	}
	if _, err = store.Switch(ctx, third, scope, 3, 10000, true, "admin"); err == nil {
		t.Fatal("rollback reactivated expired version")
	}
	events, err := store.History(ctx, third)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Action == "activate" && event.Revision == 3 && event.PreviousDigest == second && event.Actor == "admin" {
			return
		}
	}
	t.Fatal("missing replacement audit")
}
