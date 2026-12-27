package relay

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type primaryReadCount struct {
	logger.Interface
	reads atomic.Int64
}

func (q *primaryReadCount) Trace(context.Context, time.Time, func() (string, int64), error) {
	q.reads.Add(1)
}

func TestE10DispatchPrimaryAuthority(t *testing.T) {
	db, peer := credentialTestPools(t)
	exec := func(query string) {
		t.Helper()
		if err := peer.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO channels(id,name,provider,base_url,credential_enc,status,owner_org_id) VALUES
		(20,'legacy','openai','https://fixture.invalid','legacy',1,0),
		(21,'single','openai','https://fixture.invalid','mirror',1,0),
		(22,'owned','openai','https://fixture.invalid','mirror',1,42)`)
	exec(`INSERT INTO channel_credentials(id,channel_id,credential_enc,status) VALUES
		(421,21,'first',1),(422,22,'second',1)`)
	q := &primaryReadCount{Interface: logger.Discard}
	r := &Relay{DB: db.Session(&gorm.Session{Logger: q}), Now: time.Now}
	ctx := t.Context()
	var budget retryBudget
	pin := func(id uint64) (*Channel, *identity.APIKey, attemptCredential) {
		t.Helper()
		var ch Channel
		if err := db.Take(&ch, id).Error; err != nil {
			t.Fatal(err)
		}
		g, err := readRouteGeneration(db)
		if err != nil {
			t.Fatal(err)
		}
		ch.routeView = &routeSnapshot{revision: g.Revision, accessRevision: g.AccessRevision}
		key := &identity.APIKey{OrgID: 42, VerifiedAccessRevision: g.AccessRevision}
		cred, enc, ok := CredentialForDispatch(ctx, db, &ch, key.OrgID, 0, "m")
		if !ok {
			t.Fatal("no eligible fixture")
		}
		return &ch, key, attemptCredential{cred, "m", enc}
	}
	for _, id := range []uint64{20, 21, 22} {
		ch, key, cred := pin(id)
		q.reads.Store(0)
		if err := r.checkAttemptSource(ctx, ctx, key, ch, cred, &budget); err != nil || q.reads.Load() != 1 {
			t.Errorf("channel %d: expected one final read, got %d err=%v", id, q.reads.Load(), err)
		}
		if budget.unmanaged != credentialTarget(ch, cred.id) {
			t.Fatal("missing exact dispatch target")
		}
		for _, item := range []struct {
			id   uint64
			code int
			read bool
		}{{cred.id, 200, false}, {cred.id, 204, false}, {cred.id + 1, 200, true}, {cred.id, 401, true}, {cred.id, 429, true}} {
			q.reads.Store(0)
			limited := budget.recordCredentialResponse(ctx, r.DB, ch, item.id, cred.model, cred.enc, &http.Response{StatusCode: item.code})
			if limited || (q.reads.Load() != 0) != item.read {
				t.Errorf("credential=%d status=%d limited=%t reads=%d", item.id, item.code, limited, q.reads.Load())
			}
		}
		for _, bad := range []attemptCredential{{cred.id + 1, "m", cred.enc}, {cred.id, "m", "stale"}, {cred.id, "m", ""}} {
			if !errors.Is(r.checkAttemptSource(ctx, ctx, key, ch, bad, &budget), ErrCredentialUnavailable) {
				t.Fatal("changed credential was allowed")
			}
			if budget.unmanaged.ChannelID != 0 {
				t.Fatal("rejected attempt retained the previous source")
			}
		}
		if id == 22 {
			key.OrgID++
			if !errors.Is(r.checkAttemptSource(ctx, ctx, key, ch, cred, &budget), ErrCredentialUnavailable) {
				t.Fatal("changed organization")
			}
			key.OrgID--
		}
		ch.BaseURL = "https://different.invalid"
		if r.checkAttemptSource(ctx, ctx, key, ch, cred, &budget) == nil {
			t.Fatal("changed endpoint")
		}
	}
	ch, key, cred := pin(21)
	check := func(reason string) {
		t.Helper()
		if r.checkAttemptSource(ctx, ctx, key, ch, cred, &budget) == nil {
			t.Fatal("allowed " + reason)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if r.checkAttemptSource(canceled, ctx, key, ch, cred, &budget) == nil || r.checkAttemptSource(ctx, canceled, key, ch, cred, &budget) == nil {
		t.Fatal("ignored cancellation")
	}
	expired := time.Now().Add(-time.Minute)
	key.ExpiresAt = &expired
	check("expired key")
	key.ExpiresAt = nil
	r.draining.Store(true)
	check("draining gateway")
	r.draining.Store(false)
	// This isolated reader has no cache worker or outbox consumer. Require
	// the real slow path to reject a missing authorization interval.
	r.routeState.required.Store(ch.routeView.revision)
	old := key.VerifiedAccessRevision
	key.VerifiedAccessRevision = 0
	q.reads.Store(0)
	check("missing key watermark")
	if q.reads.Load() < 2 {
		t.Fatal("stale authorization bypassed ordinary dispatch checks")
	}
	key.VerifiedAccessRevision = old
	ch.routeView.accessRevision = 0
	check("missing request watermark")
	ch.routeView.accessRevision = old
	ch.Provider = "different"
	check("changed provider")
	ch.Provider = "openai"
	exec(`UPDATE channel_credentials SET credential_enc='rotated' WHERE id=421`)
	check("stale permit after rotation")
	ch, key, cred = pin(21)
	if cred.enc != "rotated" {
		t.Fatal("rotation not visible on peer")
	}
	exec(`INSERT INTO channel_credentials(id,channel_id,credential_enc,status) VALUES(423,21,'other',0)`)
	ch, key, cred = pin(21)
	q.reads.Store(0)
	if err := r.checkAttemptSource(ctx, ctx, key, ch, cred, &budget); err != nil || q.reads.Load() <= 1 {
		t.Fatalf("multiple rows did not take full path: %v reads=%d", err, q.reads.Load())
	}
	if budget.unmanaged.ChannelID != 0 {
		t.Fatal("multiple slots marked unmanaged")
	}
	ch, key, cred = pin(20)
	exec(`UPDATE channels SET status=0 WHERE id=20`)
	check("disabled parent")
	ch, key, cred = pin(22)
	exec(`UPDATE route_generation SET access_revision=0`)
	check("invalid primary generation")
	exec(`DELETE FROM route_generation`)
	check("missing primary generation")
}
