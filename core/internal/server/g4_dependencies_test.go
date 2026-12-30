//go:build unix && g4restart && g4deps

package server

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// This suite starts its own Unix-only stores. Use dependencies/run.py to
// check the complete test inventory and independently verify the report.
func TestG4Dependencies(t *testing.T) {
	if os.Getenv("G4_DEPS_CHILD") == "1" {
		depServe(t)
		return
	}
	pg := depPG(t)
	for _, name := range []string{"redis", "postgres"} {
		t.Run(name, func(t *testing.T) { depOutage(t, name, pg) })
	}
	for _, name := range []string{"redis-renewal", "postgres-renewal"} {
		t.Run(name, func(t *testing.T) { depRenewal(t, name, pg) })
	}
}

type depOrigin struct {
	active          atomic.Pointer[g4Fixture]
	other           map[string]string
	rejected        atomic.Int32
	canceled        chan time.Time
	first, release  chan struct{}
	second, advance chan struct{}
	replied         chan bool
}

// The original poll fails after its successor wins ownership but before
// that successor can commit any progress. The third query returns the file.
func (o *depOrigin) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	f := o.active.Load()
	if f == nil {
		w.WriteHeader(404)
		return
	}
	// Replay each genuine signed callback against the other tenant's
	// receiver. Then pass the very same bytes to the intended receiver.
	if req.Method == "POST" && req.URL.Path == "/hook/"+f.name {
		raw, err := io.ReadAll(io.LimitReader(req.Body, 1<<20))
		other := &g4Fixture{hookSecret: o.other[f.name]}
		other.webhook(req, raw)
		if err != nil || other.hookSecret == "" || other.hookSecret == f.hookSecret || !other.bad {
			w.WriteHeader(400)
			return
		}
		o.rejected.Add(1)
		req.Body = io.NopCloser(bytes.NewReader(raw))
	}
	// Record the actual creation before letting the gateway read the ACK.
	if f.name == "deps-postgres-b" && req.Method == "POST" && strings.HasSuffix(req.URL.Path, "/contents/generations/tasks") {
		ack := httptest.NewRecorder()
		f.serve(ack, req)
		f.mu.Lock()
		first := f.posts == 1
		f.mu.Unlock()
		if first {
			close(f.blocked)
			select {
			case <-f.drained:
			case <-req.Context().Done():
				return
			}
		}
		w.WriteHeader(ack.Code)
		w.Write(ack.Body.Bytes())
		return
	}
	if req.Method == "GET" && strings.HasSuffix(f.name, "-a") && strings.HasSuffix(req.URL.Path, "/contents/generations/tasks/remote-"+f.name) {
		f.mu.Lock()
		n := f.polls + 1
		if n == 1 || n == 2 && o.canceled == nil {
			f.polls++
		}
		f.mu.Unlock()
		switch n {
		case 1:
			close(o.first)
			if o.canceled != nil {
				<-req.Context().Done()
				o.canceled <- time.Now()
				return
			}
			select {
			case <-o.release:
				_, err := io.WriteString(w, f.result("failed", ""))
				o.replied <- err == nil && req.Context().Err() == nil
			case <-req.Context().Done():
				o.replied <- false
			}
			return
		case 2:
			if o.canceled != nil {
				f.serve(w, req)
				return
			}
			close(o.second)
			select {
			case <-o.advance:
				io.WriteString(w, f.result("running", ""))
			case <-req.Context().Done():
			}
			return
		}
	}
	f.serve(w, req)
}

func depUsage(t *testing.T, db *gorm.DB, cli *redis.Client, want int) (int, int) {
	t.Helper()
	pg := g4One[int](t, db, `SELECT coalesce(sum(used),0) FROM task_create_windows WHERE bucket='model:seedance-test'`)
	// Sum all live windows even when the test straddles a UTC minute.
	scope := sha256.Sum256([]byte("vm:seedance-test"))
	keys, err := cli.Keys(t.Context(), fmt.Sprintf("laiai:{rate}:v2:%x:*", scope[:16])).Result()
	hotRequire(t, err)
	used := 0
	for _, key := range keys {
		n, err := cli.Get(t.Context(), key).Int()
		hotRequire(t, err)
		used += n
	}
	if pg != want || used != want {
		t.Fatalf("G4_ERROR model create allocations: PG=%d Redis=%d want=%d", pg, used, want)
	}
	return pg, used
}

type depNodes [2]*g4Child

func (nodes depNodes) probe(t *testing.T, path string, want int, reason string) [2]int {
	t.Helper()
	var codes [2]int
	for i, node := range nodes {
		res := node.request("GET", path, "", "", "")
		data := res.object(t, want)
		codes[i] = res.status
		status := "ready"
		if path == "/healthz" {
			status = "ok"
		}
		if reason != "" {
			status = "not_ready"
		}
		if data["status"] != status || (reason != "" && data["reason"] != reason) {
			t.Fatalf("G4_ERROR %s node %d: status=%v reason=%v", path, i, data["status"], data["reason"])
		}
	}
	return codes
}

func (nodes depNodes) rejectNew(t *testing.T, c *g4Case) [2]int {
	t.Helper()
	var blocked [2]int
	for i, node := range nodes {
		res := c.create(node)
		failure := res.object(t, 503)
		if failure["error"] == nil || failure["id"] != nil || failure["status"] != nil {
			t.Fatal("G4_ERROR failure exposed a false acceptance")
		}
		blocked[i] = res.status
	}
	return blocked
}

// A lost window reply may have consumed the Redis allowance. M02 retains
// only the idempotency claim in that case. It cannot own a live lease, a
// charge, an upstream attempt or a customer-visible task.
func depReservation(t *testing.T, c *g4Case, row map[string]any, previous string, epoch int) string {
	t.Helper()
	if row["reason"] == "database" {
		if g4One[int](t, c.db, "SELECT count(*) FROM task_runs") != 1 {
			t.Fatal("G4_ERROR unavailable PG admitted a reservation")
		}
		return ""
	}
	type claim struct {
		TaskID string
		Epoch  int
		Live   int
		Spent  int
	}
	r := g4One[claim](t, c.db, `SELECT r.task_id,r.lease_epoch AS epoch,
            (r.lease_until>clock_timestamp())::int AS live,r.admitted::int AS spent
        FROM task_runs r JOIN api_keys k ON k.id=r.api_key_id AND k.org_id=r.org_id
        WHERE r.org_id=? AND k.key_hash=? AND r.idempotency_key=? AND k.used_amount=0
          AND r.phase='reserved' AND r.stage=1 AND r.attempt=0 AND r.poll_count=0
          AND r.lease_until IS NOT NULL AND r.bind_deadline>clock_timestamp()
          AND NOT EXISTS(SELECT 1 FROM tasks WHERE task_id=r.task_id)
          AND NOT EXISTS(SELECT 1 FROM task_steps WHERE task_id=r.task_id)
          AND NOT EXISTS(SELECT 1 FROM asset_claims WHERE dispatch_task_id=r.task_id)
          AND (SELECT count(*) FROM task_runs)=2 AND (SELECT count(*) FROM tasks)=1
          AND (SELECT count(*) FROM ledger_holds)=1`, c.owner.org, identity.KeyHash(c.owner.key),
		fmt.Sprintf("%x", sha256.Sum256([]byte(c.name))))
	if r.TaskID == "" || previous != "" && r.TaskID != previous || r.Epoch != epoch || r.Live != 0 || r.Spent != 0 {
		t.Fatal("G4_ERROR invalid pre-admission reservation, lease or debit")
	}
	epochs, _ := row["reservation_epochs"].([]int)
	row["reservation_epochs"] = append(epochs, r.Epoch)
	row["reservation_live"], row["reservation_admitted"] = r.Live, r.Spent
	return r.TaskID
}

func (nodes depNodes) checkDetached(t *testing.T, c *g4Case, id string, row map[string]any) {
	t.Helper()
	if id != "" {
		view := nodes[1].request("GET", mediaPath+"/"+id, c.owner.key, "", "")
		view.check(t, 404)
		row["reservation_view"] = view.status
	}
}

func depAccept(t *testing.T, c *g4Case, nodes depNodes) int {
	t.Helper()
	result := c.create(nodes[0])
	view := result.object(t, 202)
	c.id, _ = view["id"].(string)
	if c.id == "" || view["phase"] != "bound" || view["status"] == "succeeded" {
		t.Fatal("G4_ERROR false initial acceptance")
	}
	c.checkCrashPoint(t, view)
	c.checkView(t, view, c.before)
	depReplay(t, c, nodes[1])
	return result.status
}

func depReplay(t *testing.T, c *g4Case, node *g4Child) {
	t.Helper()
	before := readRun(t, c.db, c.id)
	replay := c.create(node).object(t, 202)
	c.checkView(t, replay, before)
	if readRun(t, c.db, c.id) != before {
		t.Fatal("G4_ERROR replay changed task")
	}
	node.request("GET", mediaPath+"/"+c.id, c.foreign, "", "").check(t, 404)
}

func depFinish(t *testing.T, c *g4Case, nodes depNodes) map[string]any {
	t.Helper()
	nodes[1].step(t, "poll")
	terminal := readRun(t, c.db, c.id)
	if terminal.Phase != "terminal" {
		t.Fatalf("G4_ERROR unfinished task: %s", terminal.Phase)
	}
	c.callback(t, nodes[0], "succeeded", "complete")
	c.callback(t, nodes[1], "succeeded", "complete")
	c.callback(t, nodes[1], "running", "late")
	nodes[0].step(t, "deliver")
	nodes[1].step(t, "deliver")
	depReplay(t, c, nodes[0])
	if readRun(t, c.db, c.id) != terminal {
		t.Fatal("G4_ERROR repeated terminal transition")
	}
	return c.verify(t, nodes[1])
}

// The upstream has already created the job. With both commit paths down
// the only safe client result is the original task ID, still unconfirmed.
func depReceipt(t *testing.T, c *g4Case, nodes depNodes, link *depLink, row map[string]any) (int, map[string]any) {
	t.Helper()
	pending := make(chan g4Response, 1)
	release := sync.OnceFunc(func() { close(c.drained) })
	defer release()
	go func() { pending <- c.create(nodes[0]) }()
	g4Wait(t, c.blocked)
	c.mu.Lock()
	c.point = "dispatching"
	c.mu.Unlock()
	c.id = g4One[string](t, c.db, "SELECT task_id FROM task_runs WHERE org_id=? AND phase='dispatching'", c.owner.org)
	c.checkCrashPoint(t, nil)
	row["receipt_stored"] = c.before.Phase
	start := time.Now()
	row["receipt_sockets"] = link.cut()
	release()
	res := <-pending
	data := res.object(t, 202)
	if data["id"] != c.id || data["status"] == "succeeded" || data["phase"] != "confirming" ||
		data["reason_code"] != "acceptance_unknown" || data["result_url"] != nil {
		t.Fatal("G4_ERROR ambiguous receipt is not marked as confirming")
	}
	row["receipt_phase"], row["receipt_reason"] = data["phase"], data["reason_code"]
	row["receipt_ready"] = nodes.probe(t, "/readyz", 503, "database")
	row["receipt_refused"] = link.restore()
	row["receipt_ms"] = time.Since(start).Milliseconds()
	row["receipt_recovered"] = nodes.probe(t, "/readyz", 200, "")
	get := nodes[0].request("GET", mediaPath+"/"+c.id, c.owner.key, "", "").object(t, 200)
	retry := c.create(nodes[1]).object(t, 202)
	for _, view := range []map[string]any{data, get, retry} {
		c.checkView(t, view, c.before)
	}
	depPending(t, c)
	row["receipt_get"] = []any{get["status"], get["phase"], get["reason_code"]}
	row["receipt_retry"] = []any{retry["status"], retry["phase"], retry["reason_code"]}
	// Reuse the lifecycle checks for unknown intent, signed callback
	// reconciliation, late events and final accounting on the other process.
	c.resume(t, nodes[1])
	depReplay(t, c, nodes[0])
	return res.status, c.verify(t, nodes[0])
}

func depCases(t *testing.T, dir, name, base string) (depNodes, *g4Case, *g4Case) {
	t.Helper()
	rig := newMediaRig(t, base, 2)
	setupMediaProvider(t, rig, "volcengine")
	other, org := seedUserWithCredit(t, rig.app, "deps-b@example.invalid", "5000")
	rig.policy["org_ids"] = []uint64{rig.org, uint64(org)}
	if name == "redis-renewal" {
		// This is a binding deadline for the unaccepted request. The live
		// worker's PG and Redis leases still use the production TTLs.
		rig.policy["models"] = map[string]any{"seedance-test": map[string]any{"create_rpm": 2, "bind_seconds": 22}}
	}
	rig.configure(t)
	db := rig.peer
	secrets := map[uint64]string{rig.org: rand.Text(), uint64(org): rand.Text()}
	for owner, key := range secrets {
		ciphertext, err := testKeyring(t).Encrypt(key)
		hotRequire(t, err)
		mediaSQL(t, db, "UPDATE organizations SET notify_webhook_secret_enc=? WHERE id=?", ciphertext, owner)
	}
	cfg := depConfig{Dir: dir, Schema: g4One[string](t, db, "SELECT current_schema()"), Parent: os.Getpid()}
	nodes := depNodes{depStart(t, cfg), depStart(t, cfg)}
	if nodes[0].Backend == nodes[1].Backend || nodes[0].cmd.Process.Pid == nodes[1].cmd.Process.Pid {
		t.Fatal("G4_ERROR expected independent gateway processes and database sessions")
	}
	makeCase := func(suffix string, owner g4Owner, foreign string) *g4Case {
		f := &g4Fixture{name: "deps-" + name + "-" + suffix, point: "bound", base: base, hookSecret: secrets[owner.org], blocked: make(chan struct{}), drained: make(chan struct{})}
		c := &g4Case{g4Fixture: f, db: db, owner: owner, foreign: foreign}
		c.body = fmt.Sprintf(`{"model":"seedance-test","content":[{"type":"text","text":%q}],"callback_url":%q}`, c.name, base+"/hook/"+c.name)
		return c
	}
	a := makeCase("a", g4Owner{rig.key, rig.org}, other)
	b := makeCase("b", g4Owner{other, uint64(org)}, rig.key)
	return nodes, a, b
}

func depSetup(t *testing.T, name, pg string, o *depOrigin) (*redis.Client, *depLink, string, depNodes, *g4Case, *g4Case) {
	t.Helper()
	cli := testredis.Start(t)
	if cli.Options().Network != "unix" {
		t.Fatal("G4_ERROR require redis-server on a private socket")
	}
	dir := depTemp(t)
	database := depProxy(t, filepath.Join(dir, depPGSocket), pg)
	cache := depProxy(t, filepath.Join(dir, "redis.sock"), cli.Options().Addr)
	link, reason := cache, "coordinator"
	if strings.HasPrefix(name, "postgres") {
		link, reason = database, "database"
	}
	up := httptest.NewServer(o)
	t.Cleanup(up.Close)
	nodes, a, b := depCases(t, dir, name, up.URL)
	o.other = map[string]string{a.name: b.hookSecret, b.name: a.hookSecret}
	return cli, link, reason, nodes, a, b
}

// Key usage reserves the same amount as the ledger hold before capture.
// The posted balance stays at the synthetic opening credit until delivery.
func depPending(t *testing.T, c *g4Case) {
	t.Helper()
	if !g4One[bool](t, c.db, `SELECT t.status='queued'
        AND h.status=0 AND h.amount>0 AND h.captured_amount=0 AND a.held_amount=h.amount
        AND t.hold_amount_usd=h.amount AND a.posted_balance=5000 AND k.used_amount=h.amount
        AND NOT EXISTS(SELECT 1 FROM ledger_journal WHERE hold_id=h.id AND delta<0)
        AND NOT EXISTS(SELECT 1 FROM task_events WHERE task_id=t.task_id AND kind='terminal')
        FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id
        JOIN api_keys k ON k.id=t.api_key_id WHERE t.task_id=? AND t.org_id=?`, c.id, c.owner.org) {
		t.Fatal("G4_ERROR unexpected pending state, quota reservation or ledger balance")
	}
}

func depOutage(t *testing.T, name, pg string) {
	o := &depOrigin{first: make(chan struct{}), release: make(chan struct{}), replied: make(chan bool, 1), second: make(chan struct{}), advance: make(chan struct{})}
	cli, link, reason, nodes, a, b := depSetup(t, name, pg, o)
	db := a.db
	advance := sync.OnceFunc(func() { close(o.advance) })
	defer advance()
	release := sync.OnceFunc(func() { close(o.release) })
	defer release()
	row := map[string]any{"name": name, "reason": reason}
	row["initial"] = nodes.probe(t, "/readyz", 200, "")
	o.active.Store(a.g4Fixture)
	first := depAccept(t, a, nodes)
	depPending(t, a)
	pgBefore, redisBefore := depUsage(t, db, cli, 1)
	pending := make(chan g4Response, 1)
	go func() { pending <- nodes[0].request("POST", "/_g4/poll", "", "", "") }()
	g4Wait(t, o.first)
	before := readRun(t, db, a.id)
	if before.LeaseOwner == "" || before.Phase != "bound" || before.PollCount != 0 {
		t.Fatal("G4_ERROR first poll not owned")
	}

	active, err := cli.ZCard(t.Context(), hotPrefix+"total").Result()
	hotRequire(t, err)
	if active != 1 {
		t.Fatalf("G4_ERROR expected one live poll lease, got %d", active)
	}
	row["live_poll"] = active
	cut := time.Now()
	row["sockets"] = link.cut()
	row["live"] = nodes.probe(t, "/healthz", 200, "")
	row["ready"] = nodes.probe(t, "/readyz", 503, reason)
	row["blocked"] = nodes.rejectNew(t, b)
	detached := depReservation(t, b, row, "", 2)
	if !g4One[bool](t, db, `SELECT (SELECT count(*) FROM tasks)=1
        AND (SELECT count(*) FROM ledger_holds)=1 AND NOT EXISTS(SELECT 1 FROM task_events WHERE kind='terminal')`) ||
		readRun(t, db, a.id) != before {
		t.Fatal("G4_ERROR outage mutated durable state")
	}
	row["refused"] = link.restore()
	restored := time.Now()
	row["cut_ms"] = restored.Sub(cut).Milliseconds()
	row["recovered"] = nodes.probe(t, "/readyz", 200, "")
	nodes.checkDetached(t, b, detached, row)
	depReplay(t, a, nodes[1])
	pgAfter, redisAfter := depUsage(t, db, cli, 1)

	a.changeClock(t, `UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second',next_due=clock_timestamp()
        WHERE task_id=? AND lease_owner<>'' AND lease_until>clock_timestamp()`)
	secondPoll := make(chan g4Response, 1)
	go func() { secondPoll <- nodes[1].request("POST", "/_g4/poll", "", "", "") }()
	g4Wait(t, o.second)
	takeover := readRun(t, db, a.id)
	if takeover.LeaseEpoch != before.LeaseEpoch+1 || takeover.LeaseOwner == "" || takeover.LeaseOwner == before.LeaseOwner ||
		takeover.Revision != before.Revision || takeover.PollCount != before.PollCount || takeover.Phase != before.Phase {
		t.Fatal("G4_ERROR takeover must change only the lease before new progress")
	}
	row["epoch_delta"] = takeover.LeaseEpoch - before.LeaseEpoch
	row["revision_delta"] = takeover.Revision - before.Revision
	release()
	(<-pending).check(t, 204)
	if !<-o.replied || readRun(t, db, a.id) != takeover {
		t.Fatal("G4_ERROR missing stale reply or stale mutation before new worker commit")
	}
	depPending(t, a)
	row["stale_writes"] = g4One[int](t, db, "SELECT count(*) FROM task_events WHERE task_id=? AND kind='terminal'", a.id)
	advance()
	(<-secondPoll).check(t, 204)
	current := readRun(t, db, a.id)
	if current.Phase != "running" || current.LeaseOwner != "" || current.LeaseEpoch != takeover.LeaseEpoch ||
		current.Revision != takeover.Revision+1 || current.PollCount != 1 {
		t.Fatal("G4_ERROR new worker did not commit one progress update")
	}
	a.changeClock(t, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=? AND phase='running'")
	resultA := depFinish(t, a, nodes)
	committedA := a.evidence(t)
	o.active.Store(b.g4Fixture)
	reversed := depNodes{nodes[1], nodes[0]}
	var second int
	var resultB map[string]any
	if name == "postgres" {
		second, resultB = depReceipt(t, b, reversed, link, row)
	} else {
		second = depAccept(t, b, reversed)
		if b.id != detached || !g4One[bool](t, db, "SELECT admitted AND lease_epoch=3 FROM task_runs WHERE task_id=?", b.id) {
			t.Fatal("G4_ERROR recovered creation did not reuse the reserved ID")
		}
		row["reservation_resolution"] = "reused"
		resultB = depFinish(t, b, reversed)
	}
	committedB := b.evidence(t)
	nodes[0].step(t, "poll")
	nodes[1].step(t, "deliver")
	if a.evidence(t) != committedA || b.evidence(t) != committedB {
		t.Fatal("G4_ERROR final task evidence changed")
	}
	row["accepted"] = []int{first, second}
	pgFinal, redisFinal := depUsage(t, db, cli, 2)
	row["pg_usage"] = []int{pgBefore, pgAfter, pgFinal}
	row["redis_usage"] = []int{redisBefore, redisAfter, redisFinal}
	depReport(t, a, cli, o, row, restored, resultA, resultB)
}

// Re-read all attempts after the final delivery. A later request must not
// change an earlier successful task's effect, ledger or notification state.
func depReport(t *testing.T, a *g4Case, cli *redis.Client, o *depOrigin, row map[string]any, restored time.Time, results ...map[string]any) {
	t.Helper()
	for _, result := range results {
		if result["effect"] != "accepted" || result["posts"] != 1 {
			t.Fatal("G4_ERROR wrong creation effect or request count")
		}
	}
	for _, key := range []string{"posts", "polls", "attempts", "downloads", "events", "hooks", "captures", "status", "artifact", "effect", "event_hash"} {
		values := make([]any, len(results))
		for i, result := range results {
			values[i] = result[key]
		}
		if key == "event_hash" {
			key = "event_hashes"
		}
		row[key] = values
	}
	depDrained(t, a.db, cli, o, row, len(results))
	row["recovery_ms"] = time.Since(restored).Milliseconds()
	data, err := json.Marshal(row)
	hotRequire(t, err)
	t.Logf("G4_DEP %s", data)
}

func depDrained(t *testing.T, db *gorm.DB, cli *redis.Client, o *depOrigin, row map[string]any, want int) {
	t.Helper()
	rejected := o.rejected.Load()
	if int(rejected) != want {
		t.Fatal("G4_ERROR missing foreign signature rejection")
	}
	row["wrong_signatures_rejected"] = rejected
	backlog := g4One[int](t, db, `SELECT
        (SELECT count(*) FROM task_runs WHERE phase<>'terminal' OR lease_until IS NOT NULL)
        +(SELECT count(*) FROM task_deliveries WHERE status NOT IN ('acknowledged','skipped') OR lease_until IS NOT NULL)
        +(SELECT count(*) FROM ledger_holds WHERE status=0)`)
	if !g4One[bool](t, db, `SELECT (SELECT count(*) FROM tasks)=? AND (SELECT count(*) FROM task_runs)=?
        AND (SELECT count(*) FROM ledger_holds)=? AND (SELECT count(*) FROM task_steps)=?
        AND (SELECT count(*) FROM invocation_attempts)=? AND (SELECT count(*) FROM logs)=?
        AND NOT EXISTS(SELECT 1 FROM invocation_attempts WHERE effect IS DISTINCT FROM 'accepted')`, want, want, want, want, want, want) {
		t.Fatal("G4_ERROR orphaned tasks, holds or attempts")
	}
	keys, err := cli.Keys(t.Context(), hotPrefix+"*").Result()
	hotRequire(t, err)
	var leases int64
	for _, key := range keys {
		n, err := cli.ZCard(t.Context(), key).Result()
		hotRequire(t, err)
		leases += n
	}
	vendorPending := g4One[int](t, db, "SELECT count(*) FROM task_vendor_events WHERE disposition IS NULL OR disposition NOT IN ('late','applied')")
	row["vendor_pending"] = vendorPending
	if backlog != 0 || leases != 0 || vendorPending != 0 {
		t.Fatal("G4_ERROR unexpected backlog or live leases")
	}
	row["leases"], row["backlog"] = leases, backlog
}
