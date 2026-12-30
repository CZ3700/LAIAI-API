package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// The first response belongs to the unleased dispatch, even if another
// operator enrolls that slot before the upstream sends its reply. Its quota
// sample must not change the state of the newly managed account.
func TestPGDirectResponseDuringEnrollment(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, db, `INSERT INTO ext_settings(name,value) VALUES ('email_verification_enabled','false') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	srv := mediaServer(t, db, "all")
	ctx := t.Context()
	var calls atomic.Int32
	enroll := make(chan relay.CredentialTarget, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value := "11"
		if calls.Add(1) == 1 {
			if err := srv.srv.credentialLeases.Enroll(ctx, <-enroll, relay.CredentialAPIKey, "test", "fixture", 0); err != nil {
				t.Errorf("enroll: %v", err)
				w.WriteHeader(503)
				return
			}
			value = "0"
		}
		w.Header().Set("X-RateLimit-Remaining", value)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-observe","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":10}}`))
	}))
	t.Cleanup(up.Close)
	setupChannelAndPrice(t, srv, up.URL)
	key, _ := seedUserWithCredit(t, srv, "observe-dispatch@example.com", "10")
	var cred relay.ChannelCredential
	if err := db.Select("id, channel_id").First(&cred).Error; err != nil {
		t.Fatal(err)
	}
	target := relay.CredentialTarget{ChannelID: cred.ChannelID, CredentialID: cred.ID}
	enroll <- target
	for i := 1; i <= 2; i++ {
		w, _ := srv.do(t, "POST", "/v1/chat/completions", key, map[string]any{"model": "test-model", "messages": []map[string]string{{"role": "user", "content": "hi"}}})
		if w.Code != 200 || int(calls.Load()) != i {
			t.Fatalf("call %d status %d observed %d", i, w.Code, calls.Load())
		}
		var lease struct {
			LastSuccess    int64
			QuotaRemaining *int64
		}
		if err := db.Table("credential_leases").Select("last_success,quota_remaining").Where("channel_id=? AND credential_id=?", cred.ChannelID, cred.ID).Take(&lease).Error; err != nil {
			t.Fatal(err)
		}
		if i == 1 && (lease.LastSuccess != 0 || lease.QuotaRemaining != nil) {
			t.Error("late unmanaged response changed a newly enrolled account")
		}
		if i == 2 && (lease.LastSuccess == 0 || lease.QuotaRemaining == nil || *lease.QuotaRemaining != 11) {
			t.Error("managed response was not observed")
		}
	}
}
