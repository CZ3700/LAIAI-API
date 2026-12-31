package server

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// A channel read is never authorization, even when concurrent tasks share
// it. Revoke it after the primary SELECT and before credential selection.
func TestM03ChannelRevokedDuringBatchRead(t *testing.T) {
	const jobs = 8
	var creates, polls, reads atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprintf(w, `{"id":"batch-%d"}`, creates.Add(1))
			return
		}
		polls.Add(1)
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	rig := newMediaRig(t, up.URL, 60)
	ids := make([]string, jobs)
	for i := range ids {
		ids[i] = submitVideoTask(t, rig.app, rig.key)
	}
	var channel uint64
	if err := rig.db.Raw("SELECT channel_id FROM tasks WHERE task_id=?", ids[0]).Scan(&channel).Error; err != nil || channel == 0 {
		t.Fatalf("missing channel: %v", err)
	}
	worker := rig.other.srv.taskService
	worker.PollConcurrency = jobs
	entered, release := make(chan struct{}), make(chan struct{})
	allow := sync.OnceFunc(func() { close(release) })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	defer allow()
	if err := rig.peer.Callback().Query().After("gorm:query").Register("test:revoke_after_channel", func(tx *gorm.DB) {
		if tx.Statement.Table != "channels" || tx.Error != nil || tx.RowsAffected == 0 {
			return
		}
		if reads.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}); err != nil {
		t.Fatal(err)
	}
	due := func() { mediaSQL(t, rig.db, "UPDATE task_runs SET next_due=clock_timestamp()") }
	due()
	done := make(chan int, 1)
	go func() { done <- worker.PollOnce(ctx) }()
	select {
	case <-entered:
	case n := <-done:
		t.Fatalf("did not observe a channel load, claims=%d", n)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mediaSQL(t, rig.db, "UPDATE channels SET status=0 WHERE id=?", channel)
	allow()
	if n := <-done; n != jobs || ctx.Err() != nil || polls.Load() != 0 {
		t.Fatalf("revoked batch claims=%d calls=%d error=%v", n, polls.Load(), ctx.Err())
	}
	first := reads.Load()
	mediaSQL(t, rig.db, "UPDATE channels SET status=1 WHERE id=?", channel)
	due()
	if n := worker.PollOnce(ctx); n != jobs || ctx.Err() != nil || polls.Load() != jobs || creates.Load() != jobs || reads.Load() <= first {
		t.Fatalf("fresh batch claims=%d reads=%d/%d creates=%d calls=%d error=%v", n, first, reads.Load(), creates.Load(), polls.Load(), ctx.Err())
	}
	for _, id := range ids {
		run := readRun(t, rig.db, id)
		if run.PollCount != 2 || run.Phase != "running" || run.LeaseOwner != "" {
			t.Fatalf("recovery: %+v", run)
		}
	}
	t.Logf("channel loads first=%d second=%d, queries after reactivation=%d", first, reads.Load()-first, polls.Load())
}

// The same channel can host several tasks with different reference owners.
// One is pinned before selection, one while waiting for a dispatch slot.
func TestM03PollOwnerAfterAdmission(t *testing.T) {
	t.Run("direct", func(t *testing.T) { checkPollOwner(t, false) })
	t.Run("multiple", func(t *testing.T) { checkPollOwner(t, true) })
}

func checkPollOwner(t *testing.T, multiple bool) {
	var creates, sent, admitted atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprintf(w, `{"id":"owner-%d"}`, creates.Add(1))
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/owner-3") {
			t.Errorf("native poll reached a pinned task: %s", r.URL.Path)
		}
		sent.Add(1)
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	rig := newMediaRig(t, up.URL, 60)
	first := submitVideoTask(t, rig.app, rig.key)
	waiting := submitVideoTask(t, rig.app, rig.key)
	allowed := submitVideoTask(t, rig.app, rig.key)
	if multiple {
		mediaSQL(t, rig.db, `INSERT INTO channel_credentials (channel_id,status,credential_enc)
			SELECT channel_id,2,'disabled' FROM tasks WHERE task_id=?`, allowed)
	}
	mediaSQL(t, rig.db, `INSERT INTO adapter_versions
		(digest,provider,version,operation,driver,signing_key,expires_at,host_min,host_max,package_json,submit_path,uploaded_by,uploaded_at)
		VALUES ('test-pin','fixture','v1','video.task','fixture','fixture',1,1,1,'{}','/submit','fixture',1)`)
	pin := func(id string) {
		result := rig.db.Exec(`INSERT INTO adapter_references
			(org_id,api_key_id,ref_hash,ref_kind,digest,channel_id,config_id,model,scope_hash,credential_id,expires_at)
			SELECT org_id,api_key_id,?,'task','test-pin',channel_id,channel_config_id,model,'fixture',credential_id,1
			FROM tasks WHERE task_id=?`, fmt.Sprintf("%x", sha256.Sum256([]byte(id))), id)
		if result.Error != nil || result.RowsAffected != 1 {
			t.Errorf("pin failed: %v", result.Error)
		}
	}
	pin(first)
	worker := rig.other.srv.taskService
	worker.Dispatch = dispatchProbe(func(id string) {
		admitted.Add(1)
		if id == waiting {
			pin(id)
		}
	})
	mediaSQL(t, rig.db, "UPDATE task_runs SET next_due=clock_timestamp()")
	if got := worker.PollOnce(t.Context()); got != 3 || admitted.Load() != 2 || sent.Load() != 1 {
		t.Fatalf("claimed=%d admitted=%d sent=%d", got, admitted.Load(), sent.Load())
	}
	for _, id := range []string{first, waiting, allowed} {
		run := readRun(t, rig.db, id)
		if run.LeaseOwner != "" || run.PollCount != 1 || (run.Phase == "running") != (id == allowed) {
			t.Errorf("unexpected state %+v", run)
		}
	}
}

func TestM03BuiltinPollScope(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	store := relay.NewExtensionStore(db)
	ch := &relay.Channel{ID: 9, OwnerOrgID: 7, Provider: "fixture", BaseURL: "original", CredentialEnc: "mirror"}
	mediaSQL(t, db, `CREATE TABLE channels (id bigint, owner_org_id bigint, provider text, base_url text, status smallint, credential_enc text)`)
	mediaSQL(t, db, `CREATE TABLE channel_credentials (id bigint, channel_id bigint, status smallint, credential_enc text)`)
	mediaSQL(t, db, `CREATE TABLE credential_leases (channel_id bigint)`)
	mediaSQL(t, db, `INSERT INTO channels VALUES (9,7,'fixture','original',1,'mirror')`)
	prepare := func(pin uint64) (*relay.BuiltinPoll, error) {
		return store.PrepareBuiltinPoll(t.Context(), db, ch, 7, 3, "job", pin)
	}
	if p, err := prepare(0); err == nil || p != nil {
		t.Fatal("unreadable reference table did not block selection")
	}
	mediaSQL(t, db, `CREATE TABLE adapter_references (org_id bigint, api_key_id bigint, ref_kind text, ref_hash text)`)
	requireSlot := func(t *testing.T, pin, want uint64) *relay.BuiltinPoll {
		t.Helper()
		p, err := prepare(pin)
		if err != nil || p == nil {
			t.Fatalf("missing direct slot: %v", err)
		}
		id, enc := p.Credential()
		if id != want || enc != "mirror" {
			t.Fatal("wrong credential selected")
		}
		return p
	}
	legacy := requireSlot(t, 0, 0)
	var observation relay.CredentialDispatch
	if err := legacy.Validate(t.Context(), &observation); err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, db, `INSERT INTO channel_credentials VALUES (5,9,1,'mirror')`)
	if err := legacy.Validate(t.Context(), &observation); err == nil || observation != (relay.CredentialDispatch{}) {
		t.Fatal("legacy selection followed a new child during admission")
	}
	requireSlot(t, 0, 5)
	pinned := requireSlot(t, 5, 5)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pinned.Validate(cancelled, &observation); err == nil {
		t.Fatal("accepted cancelled attempt")
	}
	ch.SelectedConfigID = 8
	if err := pinned.Validate(t.Context(), &observation); err == nil {
		t.Fatal("accepted a different target")
	}
	ch.SelectedConfigID = 0
	if p, err := prepare(4); p != nil || err == nil {
		t.Fatal("accepted a different credential pin")
	}
	if p, err := store.PrepareBuiltinPoll(t.Context(), db, ch, 8, 3, "job", 5); p != nil || err == nil {
		t.Fatal("accepted another organization's channel")
	}
	if p, err := store.PrepareBuiltinPoll(t.Context(), db.WithContext(t.Context()), ch, 7, 3, "job", 5); p != nil || err != nil {
		t.Fatal("different stores must use the independent lookups")
	}
	for _, tc := range []struct {
		name, change, restore string
		fallback              bool
	}{
		{"disabled", "UPDATE channel_credentials SET status=2", "UPDATE channel_credentials SET status=1", false},
		{"replaced", "UPDATE channel_credentials SET credential_enc='changed'", "UPDATE channel_credentials SET credential_enc='mirror'", false},
		{"endpoint", "UPDATE channels SET base_url='changed'", "UPDATE channels SET base_url='original'", false},
		{"ambiguous", "INSERT INTO channel_credentials VALUES (6,9,2,'mirror')", "DELETE FROM channel_credentials WHERE id=6", true},
		{"managed", "INSERT INTO credential_leases VALUES (9)", "DELETE FROM credential_leases", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := requireSlot(t, 5, 5)
			mediaSQL(t, db, tc.change)
			defer mediaSQL(t, db, tc.restore)
			if err := p.Validate(t.Context(), &observation); err == nil {
				t.Fatal("stale selection passed the final check")
			}
			if got, err := prepare(0); got != nil || (err == nil) != tc.fallback {
				t.Fatalf("unexpected preflight fallback: %v", err)
			}
		})
	}
}
