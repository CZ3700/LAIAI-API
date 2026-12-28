package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// Exercise two real gateway instances on one private database. The first
// upstream response belongs to a dispatch made before enrollment. Only a
// later poll using the managed identity may publish its quota observation.
func TestPGMediaResponseDuringEnrollment(t *testing.T) {
	for _, test := range []struct {
		name   string
		pool   bool
		submit bool
	}{
		{"submit", false, true}, {"poll", false, false},
		{"pool_submit", true, true}, {"pool_poll", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			enroll := make(chan func() error, 1)
			var transition atomic.Bool
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				submit := r.Method == "POST"
				if submit == test.submit && transition.CompareAndSwap(false, true) {
					if err := (<-enroll)(); err != nil {
						t.Error(err)
						w.WriteHeader(503)
						return
					}
					w.Header().Set("X-RateLimit-Remaining", "0")
				} else if !submit {
					w.Header().Set("X-RateLimit-Remaining", "11")
				}
				if submit {
					fmt.Fprint(w, `{"id":"one-task"}`)
					return
				}
				fmt.Fprint(w, `{"status":"running"}`)
			}))
			defer up.Close()
			r := newMediaRig(t, up.URL, 10)
			var cred relay.ChannelCredential
			if err := r.db.Select("id,channel_id").First(&cred).Error; err != nil {
				t.Fatal(err)
			}
			target := relay.CredentialTarget{ChannelID: cred.ChannelID, CredentialID: cred.ID}
			if test.pool {
				// A disabled sibling prevents the single-slot optimization.
				mediaSQL(t, r.db, `INSERT INTO channel_credentials(channel_id,credential_enc,status) VALUES(?,'disabled-fixture',0)`, cred.ChannelID)
			}
			enroll <- func() error {
				return r.other.srv.credentialLeases.Enroll(t.Context(), target, relay.CredentialAPIKey, "test", "fixture", 0)
			}
			task := submitVideoTask(t, r.app, r.key)
			poll := func() {
				t.Helper()
				mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() - interval '1 second' WHERE task_id=?", task)
				r.other.srv.taskService.PollOnce(t.Context())
			}
			if !test.submit {
				poll()
			}
			if !transition.Load() {
				t.Fatal("no dispatch at enrollment")
			}
			for i := 0; i < 2; i++ {
				var state struct {
					LastSuccess    int64
					QuotaRemaining *int64
				}
				if err := r.db.Table("credential_leases").Select("last_success,quota_remaining").Where("channel_id=? AND credential_id=?", cred.ChannelID, cred.ID).Take(&state).Error; err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					if state.QuotaRemaining != nil || state.LastSuccess != 0 {
						t.Error("late unmanaged task response applied after enrollment")
					}
					before := calls.Load()
					poll()
					if calls.Load() != before+1 {
						t.Errorf("managed poll dispatches %d want 1", calls.Load()-before)
					}
				} else if state.LastSuccess == 0 || state.QuotaRemaining == nil || *state.QuotaRemaining != 11 {
					t.Error("missing subsequent managed quota observation")
				}
			}
		})
	}
}
