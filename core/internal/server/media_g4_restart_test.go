//go:build unix && g4restart

package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

// Run with scripts/relay-conformance/lifecycle/restart.py. The recovered
// process serves the next case. No service in the parent advances work.
func TestG4MediaRestart(t *testing.T) {
	if os.Getenv("G4_CHILD") == "1" {
		g4Serve(t)
		return
	}
	points := strings.Split(os.Getenv("G4_POINTS"), ",")
	dsn := os.Getenv("LAIAI_PG_TEST_DSN")
	if (len(points) != 10 && len(points) != 1000) || !g4LocalDSN(dsn) {
		t.Fatal("G4_ERROR expected a generated plan and disposable socket DSN")
	}
	g4CheckPG(t, openPGTestPool(t, dsn), "")
	var active atomic.Pointer[g4Fixture]
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f := active.Load(); f != nil {
			f.serve(w, r)
			return
		}
		w.WriteHeader(404)
	}))
	defer up.Close()
	r := newMediaRig(t, up.URL, 0)
	setupMediaProvider(t, r, "volcengine")
	other, org := seedUserWithCredit(t, r.app, "second-g4@example.invalid", "5000")
	users := [2]g4Owner{{r.key, r.org}, {other, uint64(org)}}
	r.policy["org_ids"] = []uint64{r.org, uint64(org)}
	r.configure(t)
	secret, err := testKeyring(t).Encrypt(g4HookSecret)
	if err != nil {
		t.Fatal("G4_ERROR preparing hook")
	}
	mediaSQL(t, r.db, "UPDATE organizations SET notify_webhook_secret_enc=? WHERE id IN ?", secret, []uint64{r.org, uint64(org)})
	schema := g4One[string](t, r.peer, "SELECT current_schema()")
	backend := g4CheckPG(t, r.peer, schema)
	child := g4Start(t, schema, backend)
	defer func() {
		if child.close() != nil {
			t.Error("G4_ERROR failed to close test child")
		}
	}()
	for i, point := range points {
		f := &g4Fixture{name: fmt.Sprintf("g4-%04d", i+1), point: point, base: up.URL,
			blocked: make(chan struct{}), drained: make(chan struct{})}
		active.Store(f)
		c := &g4Case{g4Fixture: f, db: r.peer, owner: users[i%2], foreign: users[1-i%2].key}
		c.body = fmt.Sprintf(`{"model":"seedance-test","content":[{"type":"text","text":%q}],"callback_url":%q}`, f.name, up.URL+"/hook/"+f.name)
		c.interrupt(t, child)
		start := time.Now()
		previous := child.Backend
		child = g4Start(t, schema, backend)
		if child.Backend == previous {
			t.Fatal("G4_ERROR reused database session")
		}
		c.resume(t, child)
		row := c.verify(t, child)
		row["recovery_ms"] = time.Since(start).Milliseconds()
		data, err := json.Marshal(row)
		if err != nil {
			t.Fatal("G4_ERROR encoding evidence")
		}
		t.Logf("G4_RESULT %s", data)
	}
	if !g4One[bool](t, r.peer, `SELECT (SELECT count(*) FROM tasks)=? AND (SELECT count(*) FROM task_runs)=?
		AND (SELECT count(*) FROM ledger_holds)=? AND (SELECT count(*) FROM logs)=?
		AND NOT EXISTS(SELECT 1 FROM task_deliveries WHERE status NOT IN ('acknowledged','skipped'))
		AND NOT EXISTS(SELECT 1 FROM task_vendor_events WHERE disposition NOT IN ('late','applied'))
		AND NOT EXISTS(SELECT 1 FROM task_runs WHERE phase<>'terminal' OR lease_until IS NOT NULL)`, len(points), len(points), len(points), len(points)) {
		t.Fatal("G4_ERROR unmatched tasks, holds, logs, leases or deliveries")
	}
}

type g4Owner struct {
	key string
	org uint64
}

type g4Case struct {
	*g4Fixture
	db                *gorm.DB
	owner             g4Owner
	foreign, body, id string
	before            runState
}

func g4One[T any](t *testing.T, db *gorm.DB, stmt string, args ...any) T {
	t.Helper()
	var item T
	res := db.Raw(stmt, args...).Scan(&item)
	if res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("G4_ERROR expected a single row, found %d", res.RowsAffected)
	}
	return item
}

func g4Wait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("G4_ERROR HTTP barrier timed out")
	}
}

func (c *g4Case) create(child *g4Child) g4Response {
	return child.request("POST", mediaPath, c.owner.key, c.name, c.body)
}

// A SHARE lock in our private schema stops the very first INSERT into
// task_steps. It leaves the already committed hold and reservation visible.
func (c *g4Case) waitForIntent(t *testing.T) {
	limit := time.Now().Add(5 * time.Second)
	for !g4One[bool](t, c.db, `SELECT EXISTS(SELECT 1 FROM pg_locks
		WHERE relation='task_steps'::regclass AND mode='RowExclusiveLock' AND NOT granted)`) {
		if time.Now().After(limit) {
			t.Fatal("G4_ERROR missing intent lock waiter")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (c *g4Case) interrupt(t *testing.T, child *g4Child) {
	var pending chan g4Response
	var initial map[string]any
	if c.point == "reserved" {
		tx := c.db.Begin()
		defer tx.Rollback()
		mediaSQL(t, tx, "LOCK TABLE task_steps IN SHARE MODE")
	}
	if c.point == "dispatching" || c.point == "reserved" {
		pending = make(chan g4Response, 1)
		go func() { pending <- c.create(child) }()
		if c.point == "reserved" {
			c.waitForIntent(t)
		} else {
			g4Wait(t, c.blocked)
		}
	} else {
		initial = c.create(child).object(t, 202)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(c.name)))
	c.id = g4One[string](t, c.db, "SELECT task_id FROM task_runs WHERE org_id=? AND idempotency_key=?", c.owner.org, hash)
	if c.id == "" || initial != nil && initial["id"] != c.id {
		t.Fatal("G4_ERROR initial task identity")
	}
	switch c.point {
	case "timeout":
		g4Wait(t, c.drained)
	case "running":
		c.callback(t, child, "running", "started")
	case "materializing", "delivering":
		child.step(t, "poll")
	case "terminal":
		c.callback(t, child, "succeeded", "complete")
	case "cancel_pending":
		child.request("DELETE", mediaPath+"/"+c.id, c.owner.key, "", "").check(t, 200)
	case "bound", "unknown", "reserved", "dispatching":
	default:
		t.Fatal("G4_ERROR unknown case")
	}
	if c.point == "running" || c.point == "delivering" {
		action := map[string]string{"running": "poll", "delivering": "deliver"}[c.point]
		pending = make(chan g4Response, 1)
		go func() { pending <- child.request("POST", "/_g4/"+action, "", "", "") }()
		g4Wait(t, c.blocked)
	}
	c.checkCrashPoint(t, initial)
	if pending != nil {
		select {
		case <-pending:
			t.Fatal("G4_ERROR operation finished before kill")
		default:
		}
	}
	child.crash(t)
	if pending != nil {
		(<-pending).check(t, 0)
		if c.point != "reserved" {
			g4Wait(t, c.drained)
		}
	}
}

func (c *g4Case) checkCrashPoint(t *testing.T, initial map[string]any) {
	c.before = readRun(t, c.db, c.id)
	want := c.point
	switch c.point {
	case "timeout", "unknown":
		want = "confirming"
		if initial["phase"] != "confirming" || initial["status"] == "succeeded" {
			t.Fatal("G4_ERROR unknown effect reported as accepted")
		}
	case "delivering":
		want = "terminal"
	}
	if c.before.Phase != want {
		t.Fatalf("G4_ERROR crash point %s, got %s", want, c.before.Phase)
	}
	if want == "terminal" {
		status := map[string]string{"terminal": "pending", "delivering": "sending"}[c.point]
		if !g4One[bool](t, c.db, `SELECT d.status=? AND e.status='succeeded' AND h.status=1
			FROM task_events e JOIN task_deliveries d USING(task_id,event_id)
			JOIN tasks t USING(task_id) JOIN ledger_holds h ON h.id=t.hold_id
			WHERE e.task_id=? AND e.kind='terminal' AND d.target_type='customer'`, status, c.id) {
			t.Fatal("G4_ERROR terminal transaction not committed at expected webhook boundary")
		}
		return
	}
	if !g4One[bool](t, c.db, `SELECT h.status=0 AND h.amount>0 AND h.amount=t.hold_amount_usd
		AND a.held_amount=h.amount AND h.captured_amount=0 AND NOT EXISTS(SELECT 1 FROM task_events e WHERE e.task_id=t.task_id AND kind='terminal')
		FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id WHERE t.task_id=?`, c.id) {
		t.Fatal("G4_ERROR missing hold or premature terminal event")
	}
	if want == "dispatching" && !g4One[bool](t, c.db,
		"SELECT confirmation='intent' AND upstream_id='' FROM task_steps WHERE task_id=?", c.id) {
		t.Fatal("G4_ERROR provider received POST before durable intent")
	}
}

func (c *g4Case) changeClock(t *testing.T, stmt string) {
	t.Helper()
	res := c.db.Exec(stmt, c.id)
	if res.Error != nil || res.RowsAffected != 1 {
		t.Fatal("G4_ERROR no matching isolated lease or deadline")
	}
}

// A 202 replay is only a reference to the existing job. Until the PG
// transaction commits success it must never carry a deliverable.
func (c *g4Case) checkView(t *testing.T, view map[string]any, state runState) {
	t.Helper()
	phase, reason := state.Phase, state.ReasonCode
	if phase == "dispatching" {
		phase, reason = "confirming", "acceptance_unknown"
	}
	status := g4One[string](t, c.db, "SELECT status FROM tasks WHERE task_id=? AND org_id=?", c.id, c.owner.org)
	if view["id"] != c.id || view["phase"] != phase || view["status"] != status || (reason != "" && view["reason_code"] != reason) {
		t.Fatalf("G4_ERROR unexpected client view: status=%v phase=%v reason=%v; expected %s/%s/%s", view["status"], view["phase"], view["reason_code"], status, phase, reason)
	}
	if phase != "terminal" && status != "queued" && status != "running" {
		t.Fatal("G4_ERROR nonterminal job exposed terminal status")
	}
	if status != "succeeded" {
		for _, field := range []string{"data", "artifacts", "result_url"} {
			if _, exists := view[field]; exists {
				t.Fatalf("G4_ERROR premature %s", field)
			}
		}
	}
}

func (c *g4Case) resume(t *testing.T, child *g4Child) {
	if readRun(t, c.db, c.id) != c.before {
		t.Fatal("G4_ERROR restart modified persisted task")
	}
	if slices.Contains([]string{"reserved", "dispatching", "running"}, c.point) {
		c.changeClock(t, `UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second',next_due=clock_timestamp()
			WHERE task_id=? AND lease_owner<>'' AND lease_until>clock_timestamp()`)
	}
	if c.point == "reserved" || c.point == "dispatching" {
		child.step(t, "poll")
	}
	before := readRun(t, c.db, c.id)
	replay := c.create(child).object(t, 202)
	c.checkView(t, replay, before)
	if readRun(t, c.db, c.id) != before {
		t.Fatal("G4_ERROR idempotent retry changed task")
	}
	if slices.Contains([]string{"dispatching", "timeout", "unknown"}, c.point) {
		if before.Phase != "confirming" || before.ReasonCode != "acceptance_unknown" ||
			!g4One[bool](t, c.db, `SELECT confirmation='unknown' AND upstream_id='' AND h.status=0
				FROM task_steps s JOIN tasks t USING(task_id) JOIN ledger_holds h ON h.id=t.hold_id WHERE task_id=?`, c.id) {
			t.Fatal("G4_ERROR lost unknown acceptance")
		}
	}
	switch c.point {
	case "dispatching":
		c.callback(t, child, "running", "started")
		child.step(t, "poll")
	case "bound", "running":
		child.step(t, "poll")
	case "materializing":
		c.changeClock(t, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=? AND phase='materializing'")
		child.step(t, "poll")
	case "timeout", "cancel_pending":
		c.callback(t, child, "succeeded", "complete")
	case "unknown":
		c.changeClock(t, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '1 second' WHERE task_id=? AND phase='confirming'")
		child.step(t, "poll")
	case "delivering":
		c.changeClock(t, `UPDATE task_deliveries SET lease_until=clock_timestamp()-interval '1 second'
			WHERE task_id=? AND target_type='customer' AND status='sending' AND attempt=1 AND lease_until>clock_timestamp()`)
	}
	committed := readRun(t, c.db, c.id)
	if committed.Phase != "terminal" || c.point == "running" && committed.LeaseEpoch != c.before.LeaseEpoch+1 ||
		c.before.Phase == "terminal" && c.before != committed {
		t.Fatal("G4_ERROR failed terminal transition or lease takeover")
	}
	if c.point != "reserved" {
		c.callback(t, child, "succeeded", "complete")
		c.callback(t, child, "succeeded", "complete")
		c.callback(t, child, "running", "late")
	}
	// Late receipts, retries and a second delivery scan must not
	// recreate a job, including after an unconfirmed remote timeout.
	again := c.create(child).object(t, 202)
	c.checkView(t, again, committed)
	if again["revision"] != float64(committed.Revision) {
		t.Fatal("G4_ERROR terminal retry changed task or revision")
	}
	child.step(t, "deliver")
	child.step(t, "deliver")
	child.step(t, "poll")
	if readRun(t, c.db, c.id) != committed {
		t.Fatal("G4_ERROR terminal event was mutable")
	}
}
