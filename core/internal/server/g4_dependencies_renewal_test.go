//go:build unix && g4restart && g4deps

package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// A normal fixture request has an 8 second timeout. A worker tick must
// outlive both renewal timers or a client timeout could masquerade as a
// lease loss. Only the private worker tick gets this extended deadline.
func depLongPoll(t *testing.T, node *g4Child) <-chan int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", node.URL+"/_g4/poll", nil)
	hotRequire(t, err)
	req.Header.Set("X-G4-Session", node.Session)
	done := make(chan int, 1)
	go func() {
		defer close(done)
		client := &http.Client{Timeout: 22 * time.Second, Transport: g4Client.Transport, CheckRedirect: g4Client.CheckRedirect}
		res, err := client.Do(req)
		if err == nil {
			res.Body.Close()
			done <- res.StatusCode
		}
	}()
	return done
}

type depLease struct {
	Owner    string
	Deadline *time.Time
	Live     bool
	Epoch    uint64
}

func depReadLease(t *testing.T, c *g4Case) depLease {
	t.Helper()
	return g4One[depLease](t, c.db, `SELECT lease_owner AS owner, lease_until AS deadline,
        coalesce(lease_until>clock_timestamp(),false) AS live,lease_epoch AS epoch
        FROM task_runs WHERE task_id=? AND org_id=?`, c.id, c.owner.org)
}

func depReadSlot(t *testing.T, cli *redis.Client) redis.Z {
	t.Helper()
	slots, err := cli.ZRangeWithScores(t.Context(), hotPrefix+"total", 0, -1).Result()
	hotRequire(t, err)
	switch len(slots) {
	case 0:
		return redis.Z{}
	case 1:
		return slots[0]
	default:
		t.Fatalf("G4_ERROR concurrent poll slots=%d", len(slots))
		return redis.Z{}
	}
}

type depObservation struct {
	At    int64  `json:"ms"`
	Redis string `json:"redis"`
	PG    string `json:"pg"`
}

func depObserve(t *testing.T, at time.Time, cli *redis.Client, slot redis.Z, c *g4Case, lease depLease) depObservation {
	t.Helper()
	now := depObservation{At: time.Since(at).Milliseconds()}
	z := depReadSlot(t, cli)
	switch {
	case z.Member == nil:
		now.Redis = "gone"
	case z.Member != slot.Member:
		t.Fatal("G4_ERROR changed Redis owner")
	case z.Score == slot.Score:
		now.Redis = "original"
	case z.Score >= slot.Score+4000:
		now.Redis = "renewed"
	default:
		t.Fatal("G4_ERROR unexpected Redis lease timestamp")
	}
	current := depReadLease(t, c)
	if current.Epoch != lease.Epoch {
		t.Fatal("G4_ERROR unexpected lease takeover")
	}
	switch {
	case current.Deadline == nil && current.Owner == "":
		now.PG = "released"
	case current.Owner != lease.Owner || current.Deadline == nil || !current.Deadline.Equal(*lease.Deadline):
		t.Fatal("G4_ERROR unexpected PG ownership change")
	case current.Live:
		now.PG = "held"
	default:
		now.PG = "expired"
	}
	return now
}

// Observe the actual production TTLs. Never edit a task row, fast-forward a
// clock, disconnect the client or release the hanging upstream request.
func depRenewal(t *testing.T, name, pg string) {
	o := &depOrigin{first: make(chan struct{}), canceled: make(chan time.Time, 1)}
	cli, link, reason, nodes, a, b := depSetup(t, name, pg, o)
	row := map[string]any{"name": name, "reason": reason}
	row["initial"] = nodes.probe(t, "/readyz", 200, "")
	o.active.Store(a.g4Fixture)
	row["accepted"] = []int{depAccept(t, a, nodes)}
	pgBefore, redisBefore := depUsage(t, a.db, cli, 1)
	pending := depLongPoll(t, nodes[0])
	g4Wait(t, o.first)
	lease := depReadLease(t, a)
	slot := depReadSlot(t, cli)
	if !lease.Live || lease.Owner == "" || lease.Deadline == nil || slot.Member == nil {
		t.Fatal("G4_ERROR no active poll ownership")
	}
	cut := time.Now()
	initialPG := lease.Deadline.Sub(cut).Milliseconds()
	initialRedis := int64(slot.Score) - cut.UnixMilli()
	if initialPG < 28000 || initialPG > 30000 || initialRedis < 13000 || initialRedis > 15000 {
		t.Fatalf("G4_ERROR unexpected initial TTL PG=%d Redis=%d", initialPG, initialRedis)
	}
	row["pg_ttl_ms"], row["redis_ttl_ms"] = initialPG, initialRedis
	row["sockets"] = link.cut()
	row["ready"] = nodes.probe(t, "/readyz", 503, reason)
	early := nodes.rejectNew(t, b)
	detached := depReservation(t, b, row, "", 2)
	// Bracket the Redis renewal at t=5s and the PG renewal at t=10s.
	// The original Redis key has a 1s cleanup grace after its slot expires.
	var observations []depObservation
	observeAt := func(ms int) {
		t.Helper()
		deadline := cut.Add(time.Duration(ms) * time.Millisecond)
		select {
		case <-time.After(time.Until(deadline)):
		case <-t.Context().Done():
			t.Fatal("G4_ERROR interrupted observation")
		}
		observations = append(observations, depObserve(t, cut, cli, slot, a, lease))
	}
	for _, ms := range []int{4000, 6500, 9000, 11500, 16500} {
		observeAt(ms)
	}
	var canceled int64
	select {
	case when := <-o.canceled:
		canceled = when.Sub(cut).Milliseconds()
	default:
		t.Fatal("G4_ERROR worker failed to cancel after lost renewal")
	}
	if code := <-pending; code != 204 {
		t.Fatalf("G4_ERROR worker tick HTTP %d", code)
	}
	lower, upper := int64(4000), int64(6500)
	if reason == "database" {
		lower, upper = 9000, 11500
	}
	if canceled < lower || canceled > upper {
		t.Fatalf("G4_ERROR cancellation outside renewal window: %d ms", canceled)
	}
	row["cancel_ms"] = canceled
	row["live"] = nodes.probe(t, "/healthz", 200, "")
	row["late_ready"] = nodes.probe(t, "/readyz", 503, reason)
	late := nodes.rejectNew(t, b)
	depReservation(t, b, row, detached, 4)
	row["blocked"] = append(early[:], late[:]...)
	depPending(t, a)
	row["refused"] = link.restore()
	recovered := time.Now()
	row["cut_ms"] = recovered.Sub(cut).Milliseconds()
	row["recovered"] = nodes.probe(t, "/readyz", 200, "")
	nodes.checkDetached(t, b, detached, row)
	depReplay(t, a, nodes[1])
	pgAfter, redisAfter := depUsage(t, a.db, cli, 1)
	if reason == "database" {
		before := readRun(t, a.db, a.id)
		nodes[1].step(t, "poll")
		if readRun(t, a.db, a.id) != before || !depReadLease(t, a).Live {
			t.Fatal("G4_ERROR replacement worker acquired a live PG lease")
		}
		observeAt(30300)
		if observations[len(observations)-1].PG != "expired" {
			t.Fatal("G4_ERROR PG lease did not expire naturally")
		}
	}
	row["observations"] = observations
	result := depFinish(t, a, nodes)
	if result["polls"] != 2 {
		t.Fatal("G4_ERROR wrong query count")
	}
	if detached != "" {
		// No resubmission. Observe the real cleanup path on either side
		// of the bind deadline without editing the reservation or clock.
		left := g4One[int64](t, a.db, `SELECT ceil(extract(epoch FROM (bind_deadline-clock_timestamp()))*1000)::bigint
			FROM task_runs WHERE task_id=? AND phase='reserved' AND NOT admitted`, detached)
		if left <= 0 || left > 22000 {
			t.Fatal("G4_ERROR lost pending claim before its binding deadline")
		}
		select {
		case <-time.After(time.Duration(left+100) * time.Millisecond):
		case <-t.Context().Done():
			t.Fatal("G4_ERROR interrupted cleanup")
		}
		nodes[1].step(t, "poll")
		if g4One[int](t, a.db, "SELECT count(*) FROM task_runs WHERE task_id=?", detached) != 0 {
			t.Fatal("G4_ERROR expired reservation not collected")
		}
		row["reservation_resolution"] = "expired"
	}
	pgFinal, redisFinal := depUsage(t, a.db, cli, 1)
	row["pg_usage"] = []int{pgBefore, pgAfter, pgFinal}
	row["redis_usage"] = []int{redisBefore, redisAfter, redisFinal}
	row["epoch_delta"] = readRun(t, a.db, a.id).LeaseEpoch - lease.Epoch
	depReport(t, a, cli, o, row, recovered, result)
}
