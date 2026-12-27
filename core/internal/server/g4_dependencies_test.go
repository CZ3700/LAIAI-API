//go:build unix && g4restart && g4deps

package server

import (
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
}

type depOrigin struct {
	active         atomic.Pointer[g4Fixture]
	first, release chan struct{}
	replied        chan bool
}

// The initial worker gets a late, contradictory failure only after another
// worker has committed progress. The third query returns the real artifact.
func (o *depOrigin) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	f := o.active.Load()
	if f == nil {
		w.WriteHeader(404)
		return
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
		if n <= 2 {
			f.polls++
		}
		f.mu.Unlock()
		switch n {
		case 1:
			close(o.first)
			select {
			case <-o.release:
				_, err := io.WriteString(w, f.result("failed", ""))
				o.replied <- err == nil && req.Context().Err() == nil
			case <-req.Context().Done():
				o.replied <- false
			}
			return
		case 2:
			io.WriteString(w, f.result("running", ""))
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

func depAccept(t *testing.T, c *g4Case, nodes depNodes) int {
	t.Helper()
	result := c.create(nodes[0])
	view := result.object(t, 202)
	c.id, _ = view["id"].(string)
	if c.id == "" || view["phase"] != "bound" || view["status"] == "succeeded" {
		t.Fatal("G4_ERROR false initial acceptance")
	}
	c.checkCrashPoint(t, view)
	depReplay(t, c, nodes[1])
	return result.status
}

func depReplay(t *testing.T, c *g4Case, node *g4Child) {
	t.Helper()
	before := readRun(t, c.db, c.id)
	replay := c.create(node).object(t, 202)
	if replay["id"] != c.id || replay["phase"] != before.Phase || readRun(t, c.db, c.id) != before {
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
	rig.configure(t)
	secret, err := testKeyring(t).Encrypt(g4HookSecret)
	hotRequire(t, err)
	db := rig.peer
	mediaSQL(t, db, "UPDATE organizations SET notify_webhook_secret_enc=? WHERE id IN ?", secret, []uint64{rig.org, uint64(org)})
	cfg := depConfig{Dir: dir, Schema: g4One[string](t, db, "SELECT current_schema()"), Parent: os.Getpid()}
	nodes := depNodes{depStart(t, cfg), depStart(t, cfg)}
	if nodes[0].Backend == nodes[1].Backend || nodes[0].cmd.Process.Pid == nodes[1].cmd.Process.Pid {
		t.Fatal("G4_ERROR expected independent gateway processes and database sessions")
	}
	makeCase := func(suffix string, owner g4Owner, foreign string) *g4Case {
		f := &g4Fixture{name: "deps-" + name + "-" + suffix, point: "bound", base: base, blocked: make(chan struct{}), drained: make(chan struct{})}
		c := &g4Case{g4Fixture: f, db: db, owner: owner, foreign: foreign}
		c.body = fmt.Sprintf(`{"model":"seedance-test","content":[{"type":"text","text":%q}],"callback_url":%q}`, c.name, base+"/hook/"+c.name)
		return c
	}
	a := makeCase("a", g4Owner{rig.key, rig.org}, other)
	b := makeCase("b", g4Owner{other, uint64(org)}, rig.key)
	return nodes, a, b
}

func depOutage(t *testing.T, name, pg string) {
	cli := testredis.Start(t)
	if cli.Options().Network != "unix" {
		t.Fatal("G4_ERROR require redis-server on a private socket")
	}
	dir := depTemp(t)
	database := depProxy(t, filepath.Join(dir, depPGSocket), pg)
	cache := depProxy(t, filepath.Join(dir, "redis.sock"), cli.Options().Addr)
	link, reason := cache, "coordinator"
	if name == "postgres" {
		link, reason = database, "database"
	}
	o := &depOrigin{first: make(chan struct{}), release: make(chan struct{}), replied: make(chan bool, 1)}
	up := httptest.NewServer(o)
	t.Cleanup(up.Close)
	nodes, a, b := depCases(t, dir, name, up.URL)
	db := a.db
	release := sync.OnceFunc(func() { close(o.release) })
	defer release()
	row := map[string]any{"name": name, "reason": reason}
	row["initial"] = nodes.probe(t, "/readyz", 200, "")
	o.active.Store(a.g4Fixture)
	first := depAccept(t, a, nodes)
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
	if !g4One[bool](t, db, `SELECT (SELECT count(*) FROM task_runs)=1 AND (SELECT count(*) FROM tasks)=1
        AND (SELECT count(*) FROM ledger_holds)=1 AND NOT EXISTS(SELECT 1 FROM task_events WHERE kind='terminal')`) ||
		readRun(t, db, a.id) != before {
		t.Fatal("G4_ERROR outage mutated durable state")
	}
	row["refused"] = link.restore()
	restored := time.Now()
	row["cut_ms"] = restored.Sub(cut).Milliseconds()
	row["recovered"] = nodes.probe(t, "/readyz", 200, "")
	depReplay(t, a, nodes[1])
	pgAfter, redisAfter := depUsage(t, db, cli, 1)

	a.changeClock(t, `UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second',next_due=clock_timestamp()
        WHERE task_id=? AND lease_owner<>'' AND lease_until>clock_timestamp()`)
	nodes[1].step(t, "poll")
	current := readRun(t, db, a.id)
	if current.Phase != "running" || current.LeaseOwner != "" || current.LeaseEpoch != before.LeaseEpoch+1 || current.PollCount != 1 {
		t.Fatalf("G4_ERROR stale takeover: phase=%s polls=%d", current.Phase, current.PollCount)
	}
	row["epoch_delta"] = current.LeaseEpoch - before.LeaseEpoch
	release()
	(<-pending).check(t, 204)
	if !<-o.replied || readRun(t, db, a.id) != current {
		t.Fatal("G4_ERROR missing stale reply or stale mutation")
	}
	stale := g4One[int](t, db, "SELECT count(*) FROM task_events WHERE task_id=? AND kind='terminal'", a.id)
	if stale != 0 {
		t.Fatal("G4_ERROR stale worker committed a terminal event")
	}
	row["stale_writes"] = stale
	a.changeClock(t, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=? AND phase='running'")
	resultA := depFinish(t, a, nodes)
	o.active.Store(b.g4Fixture)
	reversed := depNodes{nodes[1], nodes[0]}
	var second int
	var resultB map[string]any
	if name == "postgres" {
		second, resultB = depReceipt(t, b, reversed, database, row)
	} else {
		second = depAccept(t, b, reversed)
		resultB = depFinish(t, b, reversed)
	}
	row["accepted"] = []int{first, second}
	for _, key := range []string{"posts", "polls", "attempts", "downloads", "events", "hooks", "captures", "status", "artifact"} {
		row[key] = []any{resultA[key], resultB[key]}
	}
	row["event_hashes"] = []any{resultA["event_hash"], resultB["event_hash"]}
	pgFinal, redisFinal := depUsage(t, db, cli, 2)
	row["pg_usage"] = []int{pgBefore, pgAfter, pgFinal}
	row["redis_usage"] = []int{redisBefore, redisAfter, redisFinal}
	depDrained(t, db, cli, row)
	row["recovery_ms"] = time.Since(restored).Milliseconds()
	data, err := json.Marshal(row)
	hotRequire(t, err)
	t.Logf("G4_DEP %s", data)
}

func depDrained(t *testing.T, db *gorm.DB, cli *redis.Client, row map[string]any) {
	t.Helper()
	backlog := g4One[int](t, db, `SELECT
        (SELECT count(*) FROM task_runs WHERE phase<>'terminal' OR lease_until IS NOT NULL)
        +(SELECT count(*) FROM task_deliveries WHERE status NOT IN ('acknowledged','skipped') OR lease_until IS NOT NULL)
        +(SELECT count(*) FROM ledger_holds WHERE status=0)`)
	if !g4One[bool](t, db, `SELECT (SELECT count(*) FROM tasks)=2 AND (SELECT count(*) FROM task_runs)=2
        AND (SELECT count(*) FROM ledger_holds)=2 AND (SELECT count(*) FROM task_steps)=2
        AND (SELECT count(*) FROM invocation_attempts)=2 AND (SELECT count(*) FROM logs)=2`) {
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
	if backlog != 0 || leases != 0 {
		t.Fatal("G4_ERROR unexpected backlog or live leases")
	}
	row["leases"], row["backlog"] = leases, backlog
}
