package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
)

type signedVideoRig struct {
	rig                  *mediaRig
	f                    *extensionFixture
	id                   string
	target               relay.CredentialTarget
	submits, polls, gets atomic.Int32
}

func newSignedVideoRig(t *testing.T) *signedVideoRig {
	t.Helper()
	x := &signedVideoRig{}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer upstream-key-1":
		default:
			t.Error("unexpected identity")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/jobs":
			x.submits.Add(1)
			fmt.Fprint(w, `{"id":"job-1"}`)
		case "GET /v1/jobs/job-1":
			x.polls.Add(1)
			fmt.Fprint(w, `{"id":"job-1","phase":"succeeded","artifact":"artifact-1","tokens":1}`)
		case "GET /v1/jobs/artifact-1/content":
			x.gets.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, "mock-only")
		default:
			t.Error("unexpected action")
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(mock.Close)
	x.rig, x.f = newPGAdapterRig(t, mock.URL)
	f := x.f
	f.activateSigned(t, f.mappedTaskPackage(t, nil), nil)
	var cred relay.ChannelCredential
	if err := f.db.Where("channel_id=?", f.channel).Take(&cred).Error; err != nil {
		t.Fatal(err)
	}
	x.target = relay.CredentialTarget{ChannelID: f.channel, CredentialID: cred.ID}
	if err := f.srv.srv.credentialLeases.Enroll(t.Context(), x.target, relay.CredentialAPIKey, "demo", "known-account", 0); err != nil {
		t.Fatal(err)
	}
	w, result := mediaReq(x.rig.app, "POST", "/v1/video/generations", x.rig.key, signedVideoRequest, map[string]string{"Idempotency-Key": "isolated"})
	if w.Code != 202 || result["id"] == nil || x.submits.Load() != 1 {
		t.Fatalf("initial submit HTTP %d count=%d", w.Code, x.submits.Load())
	}
	x.id = result["id"].(string)
	return x
}

func (x *signedVideoRig) complete(t *testing.T) string {
	t.Helper()
	r, err := x.rig.other.srv.taskService.SyncTask(t.Context(), x.rig.org, x.id, false)
	if err != nil || r == nil || r.Status != "succeeded" || r.WorkflowVersion != 2 || x.polls.Load() != 1 || x.submits.Load() != 1 {
		t.Fatalf("unable to continue submitted task posts=%d poll=%d err=%v", x.submits.Load(), x.polls.Load(), err)
	}
	return mediaArtifacts(t, x.rig, x.id, "video")[0]
}
func (x *signedVideoRig) rotate(t *testing.T) {
	t.Helper()
	path := fmt.Sprintf("/api/admin/channels/%d/credential-leases/rotate", x.f.channel)
	w, res := x.f.srv.doAdmin(t, "POST", path, map[string]any{"credential_id": x.target.CredentialID, "version": 1, "overlap_seconds": 3600, "api_key": "synthetic-same-account-v2"})
	if w.Code != 200 || res["state"] != "active" {
		t.Fatalf("rotate HTTP %d state=%v", w.Code, res["state"])
	}
	var live int
	if err := x.rig.db.Raw("SELECT count(*) FROM credential_leases WHERE credential_id=? AND state='active' AND previous_enc<>'' AND previous_until>EXTRACT(EPOCH FROM clock_timestamp())", x.target.CredentialID).Scan(&live).Error; err != nil || live != 1 {
		t.Fatalf("overlap not active %v", err)
	}
}

func TestE04SignedTaskRotation(t *testing.T) {
	t.Run("poll", func(t *testing.T) {
		x := newSignedVideoRig(t)
		x.rotate(t)
		x.complete(t)
	})
	t.Run("download", func(t *testing.T) {
		x := newSignedVideoRig(t)
		path := x.complete(t)
		x.rotate(t)
		w, _ := mediaReq(x.rig.app, "GET", path, x.rig.key, "", nil)
		if w.Code != 200 || x.gets.Load() != 1 || x.submits.Load() != 1 || x.polls.Load() != 1 {
			t.Fatalf("overlap download HTTP %d, posts=%d polls=%d gets=%d", w.Code, x.submits.Load(), x.polls.Load(), x.gets.Load())
		}
	})
}

func TestE04SignedOverlapExpired(t *testing.T) {
	x := newSignedVideoRig(t)
	path := x.complete(t)
	x.rotate(t)
	mediaSQL(t, x.rig.db, "UPDATE credential_leases SET previous_until=1 WHERE credential_id=?", x.target.CredentialID)
	if w, _ := mediaReq(x.rig.app, "GET", path, x.rig.key, "", nil); w.Code < 400 || x.gets.Load() != 0 {
		t.Fatalf("expired predecessor downloaded, HTTP %d", w.Code)
	}
}

func TestE04SignedTaskDownloadBreaker(t *testing.T) {
	x := newSignedVideoRig(t)
	path := x.complete(t)
	guard := x.rig.app.srv.relay
	ch, err := relay.LoadChannelForID(x.rig.db, x.f.channel)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		p, _, err := guard.AdmitTarget(t.Context(), ch)
		if err != nil || p == nil {
			t.Fatalf("cannot prepare breaker %v", err)
		}
		p.Finish(relay.CircuitFailure)
	}
	p, st, err := guard.AdmitTarget(t.Context(), ch)
	if err != nil || p != nil || !st.Melted || st.Remaining < 1 {
		t.Fatalf("target not blocked %v %v", err, st)
	}
	w, _ := mediaReq(x.rig.app, "GET", path, x.rig.key, "", nil)
	if w.Code < 400 || x.gets.Load() != 0 {
		t.Errorf("signed artifact dispatched through open circuit: HTTP %d, downloads=%d", w.Code, x.gets.Load())
	}
	_, n, err := guard.ResetCircuit(t.Context(), ch, st.Revision)
	if err != nil || n != 1 {
		t.Fatalf("reset %d %v", n, err)
	}
	before := x.gets.Load()
	w, _ = mediaReq(x.rig.app, "GET", path, x.rig.key, "", nil)
	if w.Code != 200 || x.gets.Load() != before+1 || w.Body.String() != "mock-only" {
		t.Errorf("positive control HTTP %d", w.Code)
	}
}

func TestR06SignedTaskThrottle(t *testing.T) {
	var attempts atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("X-Task-Accepted", "false")
		w.Header().Set("Retry-After", "90")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer mock.Close()
	rig, f := newPGAdapterRig(t, mock.URL)
	f.activateSigned(t, f.mappedTaskPackage(t, nil), map[string]string{"429": "rate_limit"})
	shareAdapterPool(t, rig)
	for i, g := range []*gin999{rig.app, rig.other} {
		w, _ := mediaReq(g, "POST", "/v1/video/generations", rig.key, signedVideoRequest, map[string]string{"Idempotency-Key": fmt.Sprintf("explicit-rejection-%d", i)})
		if i == 0 && attempts.Load() != 1 {
			t.Fatal("first request did not dispatch")
		}
		wait, _ := strconv.Atoi(w.Header().Get("Retry-After"))
		if attempts.Load() != 1 || w.Code != 429 || wait < 80 || wait > 90 {
			t.Errorf("request %d: HTTP %d retry_after=%q calls=%d", i+1, w.Code, w.Header().Get("Retry-After"), attempts.Load())
		}
	}
	var releases, attemptsRecorded int
	if err := rig.peer.Raw("SELECT count(*) FROM ledger_holds WHERE ref_type='task' AND status=?", ledger.HoldReleased).Scan(&releases).Error; err != nil || releases != 2 {
		t.Fatalf("released=%d err=%v", releases, err)
	}
	if err := rig.peer.Raw("SELECT count(*) FROM task_steps WHERE dispatch_id<>''").Scan(&attemptsRecorded).Error; err != nil || attemptsRecorded != 1 {
		t.Fatalf("recorded attempts=%d err=%v", attemptsRecorded, err)
	}
}

func TestE04SignedPausedTaskFallback(t *testing.T) {
	x := newSignedVideoRig(t)
	ark := newMockArk(t)
	mediaSQL(t, x.rig.db, `UPDATE channels SET priority=150, base_url=?, models='fx-model,seedance-test' WHERE provider='volcengine'`, ark.srv.URL)
	mediaSQL(t, x.rig.db, "UPDATE channels SET priority=300 WHERE id=?", x.f.channel)
	if err := x.f.srv.srv.credentialLeases.ChangeState(t.Context(), x.target, 1, "paused"); err != nil {
		t.Fatal(err)
	}
	x.f.srv.srv.relay.InvalidateCache(relay.KindAll, "")
	submit := func(key string) int {
		w, _ := mediaReq(x.rig.app, "POST", "/v1/video/generations", x.rig.key, signedVideoRequest, map[string]string{"Idempotency-Key": key})
		return w.Code
	}
	if code := submit("unbound"); code != 202 || ark.submits.Load() != 1 || x.submits.Load() != 1 {
		t.Errorf("paused high-priority signed channel suppressed a healthy fallback, HTTP %d signed=%d native=%d", code, x.submits.Load(), ark.submits.Load())
	}
	mediaSQL(t, x.rig.db, "UPDATE channels SET priority=100 WHERE id=?", x.f.channel)
	x.f.srv.srv.relay.InvalidateCache(relay.KindAll, "")
	before := ark.submits.Load()
	if code := submit("native-control"); code != 202 || ark.submits.Load() != before+1 || x.submits.Load() != 1 {
		t.Fatalf("native control HTTP %d signed=%d native=%d", code, x.submits.Load(), ark.submits.Load())
	}
}

func TestE04SignedTaskRevocation(t *testing.T) {
	x := newSignedVideoRig(t)
	x.rotate(t)
	if err := x.f.srv.srv.credentialLeases.ChangeState(t.Context(), x.target, 2, "revoked"); err != nil {
		t.Fatal(err)
	}
	if _, err := x.rig.other.srv.taskService.SyncTask(t.Context(), x.rig.org, x.id, false); err != nil {
		t.Fatal(err)
	}
	w, result := mediaReq(x.rig.other, "POST", "/v1/video/generations", x.rig.key, signedVideoRequest, map[string]string{"Idempotency-Key": "isolated"})
	if w.Code != 202 || result["id"] != x.id || x.submits.Load() != 1 || x.polls.Load() != 0 || x.gets.Load() != 0 {
		t.Fatalf("revocation failed to stop new remote work or preserve idempotent receipt: HTTP %d calls=%d/%d/%d", w.Code, x.submits.Load(), x.polls.Load(), x.gets.Load())
	}
}
