package relay

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/crypto"
	"github.com/laiai/laiai-next/core/internal/identity"
	"gorm.io/gorm"
)

// A peer can enroll a previously direct slot while an unrelated grant
// change is being reconciled. The dispatch decision must use a fresh read.
func TestE10PGDispatchEnrollment(t *testing.T) {
	db, peer := credentialTestPools(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	org := identity.Organization{Name: "dispatch", Slug: "dispatch", Group: "default", Status: identity.StatusActive}
	must(db.Create(&org).Error)
	issue := func() *identity.APIKey {
		t.Helper()
		_, key, err := identity.IssueKey(db, identity.IssueKeyInput{OrgID: org.ID, GroupName: "default"})
		must(err)
		return key
	}
	key, other := issue(), issue()
	kr, err := crypto.NewKeyring("test:"+base64.StdEncoding.EncodeToString(make([]byte, 32)), "test")
	must(err)
	enc, err := kr.Encrypt("fixture-only")
	must(err)
	ch := &Channel{Name: "single", Provider: "openai", BaseURL: "https://fixture.invalid", Status: 1, CredentialEnc: enc}
	must(db.Create(ch).Error)
	child := ChannelCredential{ChannelID: ch.ID, Status: CredentialActive, CredentialEnc: enc}
	must(db.Create(&child).Error)
	ch.Credentials = []ChannelCredential{child}
	r := &Relay{DB: db, Now: time.Now}
	pin := func() routeGeneration {
		t.Helper()
		g, err := readRouteGeneration(db)
		must(err)
		key.VerifiedAccessRevision = g.AccessRevision
		ch.routeView = &routeSnapshot{revision: g.Revision, accessRevision: g.AccessRevision}
		return g
	}
	pinned := pin()
	id, selected, ok := CredentialForDispatch(ctx, db, ch, org.ID, 0, "m")
	if !ok || id != child.ID || selected != enc {
		t.Fatal("single slot selection failed")
	}
	target := credentialTarget(ch, id)
	cred := attemptCredential{id: id, model: "m", enc: selected}
	var budget retryBudget
	check := func() error {
		return r.checkAttemptSource(ctx, ctx, key, ch, cred, &budget)
	}
	checkDirect := func() {
		t.Helper()
		must(check())
		if budget.unmanaged != target {
			t.Fatal("expected a direct dispatch observation")
		}
	}
	checkDirect()

	must(peer.Exec("UPDATE api_keys SET status=2 WHERE id=?", other.ID).Error)
	next, err := readRouteGeneration(peer)
	must(err)
	if next.AccessRevision <= pinned.AccessRevision {
		t.Fatal("missing grant update")
	}
	// No background invalidator in this fixture. Confirm the unrelated
	// change alone still permits the original request on its pinned view.
	r.routeState.required.Store(next.Revision)
	checkDirect()

	manager := NewCredentialManager(peer, kr)
	const hook = "relay:test:enroll_during_grant_check"
	observed := 0
	must(db.Callback().Row().After("gorm:row").Register(hook, func(tx *gorm.DB) {
		if !strings.Contains(tx.Statement.SQL.String(), "FROM route_revisions ev") {
			return
		}
		observed++
		must(manager.Enroll(ctx, target, CredentialAPIKey, "local", "account-1", 0))
		must(manager.ChangeState(ctx, target, 1, "paused"))
	}))
	err = check()
	must(db.Callback().Row().Remove(hook))
	if observed != 1 || !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("expected one grant interval and a paused slot, observed=%d err=%v", observed, err)
	}
	if budget.CredentialDispatch != (CredentialDispatch{}) {
		t.Fatal("retained a pre-enrollment observation")
	}

	must(manager.ChangeState(ctx, target, 2, "active"))
	pin()
	must(check())
	if budget.CredentialDispatch != (CredentialDispatch{}) {
		t.Fatal("managed slot marked as unleased")
	}
}
