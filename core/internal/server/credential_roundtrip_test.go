package server

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Count actual driver calls without collecting SQL or bound values.
type dispatchQueryCount struct {
	logger.Interface
	statements atomic.Int64
}

func (q *dispatchQueryCount) Trace(_ context.Context, _ time.Time, _ func() (string, int64), _ error) {
	q.statements.Add(1)
}

func TestE10DispatchReadsLiveSlot(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS(filepath.Join("..", "..", "..", "migrations"))); err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, db, `INSERT INTO channels(id,name,provider,base_url,credential_enc,status,owner_org_id) VALUES
      (20,'legacy','openai','https://fixture.invalid','legacy',1,0),
      (21,'single','openai','https://fixture.invalid','mirror',1,0),
      (22,'byok','openai','https://fixture.invalid','mirror',1,42)`)
	mediaSQL(t, db, `INSERT INTO channel_credentials(id,channel_id,credential_enc,status) VALUES
        (421,21,'first',1),(422,22,'second',1)`)
	tracer := &dispatchQueryCount{Interface: logger.Discard}
	observed := db.Session(&gorm.Session{Logger: tracer})
	ctx := t.Context()
	for _, tc := range []struct {
		name          string
		id, org, slot uint64
	}{
		{"legacy", 20, 77, 0}, {"single", 21, 77, 421}, {"byok", 22, 42, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ch relay.Channel
			if err := db.Take(&ch, tc.id).Error; err != nil {
				t.Fatal(err)
			}
			if tc.slot != 0 {
				if err := db.Where("channel_id=?", tc.id).Find(&ch.Credentials).Error; err != nil {
					t.Fatal(err)
				}
			}
			tracer.statements.Store(0)
			id, wrapped, ok := relay.CredentialForDispatch(ctx, observed, &ch, tc.org, 0, "checks")
			selected := tracer.statements.Swap(0)
			if !ok || id != tc.slot || wrapped == "" {
				t.Fatalf("selection id=%d ok=%t", id, ok)
			}
			validate := func() error {
				return relay.ValidateDispatchCredential(ctx, observed, &ch, tc.org, id, "checks", wrapped)
			}
			if err := validate(); err != nil {
				t.Fatal(err)
			}
			checked := tracer.statements.Swap(0)
			t.Logf("selection=%d validation=%d", selected, checked)
			if selected != 1 || checked != 1 {
				t.Errorf("expected separate single-statement reads for selection and dispatch")
			}
			if _, _, ok := relay.CredentialForDispatch(ctx, db, &ch, tc.org, 999, "checks"); ok {
				t.Fatal("changed pin accepted")
			}
			if tc.id == 22 {
				if _, _, ok := relay.CredentialForDispatch(ctx, db, &ch, 55, id, "checks"); ok {
					t.Fatal("wrong organization")
				}
			}
			mediaSQL(t, db, `UPDATE channels SET base_url='https://new.invalid' WHERE id=?`, tc.id)
			if validate() == nil {
				t.Fatal("target replacement invisible to final dispatch")
			}
			mediaSQL(t, db, `UPDATE channels SET base_url='https://fixture.invalid',status=0 WHERE id=?`, tc.id)
			if validate() == nil {
				t.Fatal("disabled parent")
			}
			mediaSQL(t, db, "UPDATE channels SET status=1 WHERE id=?", tc.id)
			if err := validate(); err != nil {
				t.Fatal(err)
			}
			// Enrolling or revoking the same slot after selection must
			// invalidate the independent check even if the envelope matches.
			mediaSQL(t, db, `INSERT INTO credential_leases
              (channel_id,live_channel_id,config_id,credential_id,owner_org_id,provider,project,
              account_ref,scope_hash,kind,state,version,issued_at,expires_at,credential_enc)
              VALUES(?,?,0,?,?,'openai','fixture','local','unavailable','api_key','revoked',1,1,0,?)`,
				tc.id, tc.id, tc.slot, ch.OwnerOrgID, wrapped)
			if validate() == nil {
				t.Fatal("managed revocation after selection was ignored")
			}
			if _, _, ok := relay.CredentialForDispatch(ctx, db, &ch, tc.org, id, "checks"); ok {
				t.Fatal("revoked slot selected")
			}
			mediaSQL(t, db, "DELETE FROM credential_leases WHERE channel_id=?", tc.id)
			if err := validate(); err != nil {
				t.Fatal(err)
			}
			if id == 0 {
				mediaSQL(t, db, `INSERT INTO channel_credentials(channel_id,credential_enc,status) VALUES (?,'retired',0)`, tc.id)
			} else {
				mediaSQL(t, db, `UPDATE channel_credentials SET status=0 WHERE id=?`, id)
			}
			if validate() == nil {
				t.Fatal("retired slot accepted")
			}
			if _, _, ok := relay.CredentialForDispatch(ctx, db, &ch, tc.org, 0, "checks"); ok {
				t.Fatal("fell back to channel mirror")
			}
			if id != 0 {
				mediaSQL(t, db, `UPDATE channel_credentials SET status=1,credential_enc='changed' WHERE id=?`, id)
				if validate() == nil {
					t.Fatal("key change missed")
				}
				newID, changed, ok := relay.CredentialForDispatch(ctx, db, &ch, tc.org, id, "checks")
				if !ok || newID != id || changed != "changed" {
					t.Fatal("new request failed to see replacement")
				}
				mediaSQL(t, db, `INSERT INTO channel_credentials(channel_id,credential_enc,status) VALUES (?,'new',1)`, tc.id)
				other, _, ok := relay.CredentialForDispatch(ctx, db, &ch, tc.org, id, "checks")
				if !ok || other != tc.slot {
					t.Fatal("lost original pin after expansion")
				}
			}
		})
	}
}
