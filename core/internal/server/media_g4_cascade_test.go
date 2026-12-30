//go:build unix && g4restart

package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// A single order must survive a lost draft receipt, competing clients, a
// worker restart, a stale poll and two attempts to finish the same draft.
// The parent injects provider faults. Only child processes run the job.
func TestG4CascadeJourney(t *testing.T) {
	requireJourneyPG(t)
	r := setupMediaCascade(t, 1)
	// Let the normal provider fixture validate and accept the draft. Drop
	// the response before any byte reaches the gateway, including headers.
	draft := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "POST" {
			r.origin.Config.Handler.ServeHTTP(w, req)
			return
		}
		r.origin.Config.Handler.ServeHTTP(httptest.NewRecorder(), req)
		c, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error("unable to drop draft receipt")
			return
		}
		_ = c.Close()
	}))
	t.Cleanup(draft.Close)
	release := sync.OnceFunc(func() { close(r.release) })
	mediaSQL(t, r.db, "UPDATE channels SET base_url=? WHERE name='ark'", draft.URL)
	other, _ := seedUserWithCredit(t, r.app, "cascade-peer@example.invalid", "10")
	schema := g4One[string](t, r.peer, "SELECT current_schema()")
	parent := g4CheckPG(t, r.peer, schema)
	// g4Start uses t.Context. Close before the test context is cancelled
	// so a teardown failure is distinguishable from the injected crash.
	var children []*g4Child
	defer func() {
		release()
		for _, c := range children {
			if c.close() != nil {
				t.Error("G4_ERROR failed to close cascade child")
			}
		}
	}()
	start := func() *g4Child {
		c := g4Start(t, schema, parent)
		children = append(children, c)
		return c
	}
	first, peer := start(), start()
	body := strings.TrimSuffix(cascadeMediaBody, "}") + fmt.Sprintf(`,"callback_url":%q}`, r.origin.URL+"/webhook")
	create := func(c *g4Child) g4Response {
		return c.request("POST", "/v1/video/generations", r.key, "cascade-recovery", body)
	}
	view := create(first).object(t, 202)
	id, _ := view["id"].(string)
	if id == "" || view["phase"] != "confirming" || r.stage1.Load() != 1 || r.stage2.Load() != 0 {
		t.Fatalf("expected one unconfirmed create, phase=%v posts=%d/%d", view["phase"], r.stage1.Load(), r.stage2.Load())
	}
	replay := func(a, b *g4Child, phase string) {
		t.Helper()
		start := make(chan struct{})
		results := make(chan g4Response, 8)
		for i := range cap(results) {
			c := []*g4Child{a, b}[i%2]
			go func() { <-start; results <- create(c) }()
		}
		close(start)
		for range cap(results) {
			obj := (<-results).object(t, 202)
			if obj["id"] != id || obj["phase"] != phase {
				t.Fatalf("replay identity or phase changed: want %s, got %v", phase, obj["phase"])
			}
		}
		r.count(t, "SELECT count(*) FROM tasks", 1)
		if r.stage1.Load() != 1 {
			t.Fatal("client retry resubmitted draft")
		}
	}
	replay(first, peer, "confirming")
	first.crash(t)
	fresh := start()
	if fresh.Backend == first.Backend {
		t.Fatal("reused a process session")
	}
	fresh.step(t, "poll")
	replay(fresh, peer, "confirming")
	if r.stage2.Load() != 0 {
		t.Fatal("unconfirmed draft caused enhancement")
	}
	fresh.request("GET", mediaPath+"/"+id, other, "", "").check(t, 404)
	path, sid := signedMediaEvent(t, r.mediaRig, id)
	callback := func(status, extra string) {
		t.Helper()
		payload := fmt.Sprintf(`{"id":"draft-1","status":%q,"safety_identifier":%q%s}`, status, sid, extra)
		peer.request("POST", path, "", "", payload).check(t, 200)
	}
	callback("running", "")
	mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
	r.pause.Store(true)
	done := make(chan g4Response, 1)
	go func() { done <- fresh.request("POST", "/_g4/poll", "", "", "") }()
	g4Wait(t, r.entered)
	// The failing HTTP poll has started. A signed success wins first.
	const result = `,"content":{"video_url":"https://example.invalid/hidden?sig=private"},"usage":{"completion_tokens":100}`
	callback("succeeded", result)
	before := readRun(t, r.peer, id)
	release()
	(<-done).check(t, 204)
	if before.Stage != 2 || before.Phase != "reserved" || readRun(t, r.peer, id) != before {
		t.Fatal("stale draft result changed enhancement intent")
	}
	callback("succeeded", result)
	r.count(t, "SELECT count(*) FROM task_events WHERE kind='terminal'", 0)
	r.count(t, "SELECT count(*) FROM task_artifacts WHERE visibility='customer'", 0)
	r.count(t, "SELECT count(*) FROM task_artifacts WHERE visibility='internal'", 1)
	if r.stage2.Load() != 0 || r.deliveries.Load() != 0 {
		t.Fatal("premature delivery or second stage")
	}
	fresh.step(t, "poll")
	if r.stage2.Load() != 1 {
		t.Fatal("expected one enhancement request")
	}
	peer.step(t, "poll")
	assertTerminal(t, r.mediaRig, id, "succeeded")
	callback("succeeded", result)
	replay(fresh, peer, "terminal")
	fresh.step(t, "deliver")
	peer.step(t, "deliver")
	url := "/v1/tasks/" + id + "/artifacts/1/content"
	fresh.request("GET", url, other, "", "").check(t, 404)
	if got := peer.request("GET", url, r.key, "", "").check(t, 200); string(got) != "final enhanced fixture" {
		t.Fatal("wrong artifact")
	}
	if r.stage2.Load() != 1 || r.deliveries.Load() != 1 {
		t.Fatalf("enhancements=%d deliveries=%d", r.stage2.Load(), r.deliveries.Load())
	}
	sent := r.delivery.Load().(string)
	if strings.Contains(sent, "hidden") || strings.Contains(sent, "private") || !strings.Contains(sent, id) {
		t.Fatal("unexpected completion receipt")
	}
	r.count(t, "SELECT count(*) FROM task_steps WHERE task_id=? AND confirmation='accepted' AND upstream_id IN ('draft-1','enhance-1')", 2, id)
	r.count(t, "SELECT count(*) FROM task_artifacts WHERE visibility='customer'", 1)
	r.count(t, `SELECT count(*) FROM tasks t JOIN task_runs r USING(task_id)
          JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id
          JOIN api_keys k ON k.id=t.api_key_id
          JOIN task_events e USING(task_id) JOIN task_deliveries d USING(task_id,event_id)
          WHERE t.task_id=? AND h.status=1 AND h.captured_amount=t.cost_usd AND t.cost_usd>0
          AND k.used_amount=t.cost_usd AND a.posted_balance=5000-t.cost_usd AND a.held_amount=0
          AND e.kind='terminal' AND d.target_type='customer' AND d.status='acknowledged'
          AND r.lease_until IS NULL AND d.lease_until IS NULL
          AND (SELECT count(*) FROM ledger_journal WHERE hold_id=h.id AND kind='capture')=1`, 1, id)
	t.Log("G4_CASCADE crash=1 retries=24 drafts=1 enhancements=1 completion=1 capture=1 held=0")
}
