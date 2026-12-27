//go:build unix && g4restart

package server

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

type g4Evidence struct {
	EventID, Status, Reason, Origin                     string
	Captures, Events, Steps, Artifacts, Hooks, Receipts int
	Balanced, Delivered, Bound                          bool
}

// Read the original gateway intent, terminal transaction and capture from
// an independent connection. No balance or event row is repaired by the test.
func (c *g4Case) evidence(t *testing.T) g4Evidence {
	row := g4One[g4Evidence](t, c.db, `SELECT t.status,e.event_id,e.reason_code reason,r.initial_request_id origin,
		(SELECT count(*) FROM ledger_journal j WHERE j.hold_id=h.id AND j.kind='capture') captures,
		(SELECT count(*) FROM task_events WHERE task_id=t.task_id AND kind='terminal') events,
		(SELECT count(*) FROM task_steps WHERE task_id=t.task_id) steps,
		(SELECT count(*) FROM task_artifacts WHERE task_id=t.task_id) artifacts,
		(SELECT count(*) FROM task_vendor_events WHERE task_id=t.task_id AND disposition IN ('late','applied')) receipts,
		d.attempt hooks,
		(h.ref_id=t.task_id AND h.ref_type='task' AND h.captured_amount=t.cost_usd AND h.amount=t.hold_amount_usd
		 AND a.held_amount=0 AND a.org_id=t.org_id AND k.org_id=t.org_id AND a.posted_balance=5000-k.used_amount
		 AND k.used_amount=(SELECT sum(cost_usd) FROM tasks WHERE api_key_id=k.id)
		 AND CASE WHEN t.status='succeeded' THEN h.status=1 AND t.cost_usd=0.01000000 AND EXISTS(
		   SELECT 1 FROM ledger_journal j WHERE j.hold_id=h.id AND j.ref_id=t.task_id AND j.kind='capture'
		     AND j.account_id=a.id AND j.delta=-t.cost_usd)
		 ELSE h.status=2 AND t.cost_usd=0 END) balanced,
		(e.revision=r.revision AND e.status=t.status AND e.reason_code=r.reason_code AND r.phase='terminal'
		 AND r.lease_until IS NULL AND d.status='acknowledged' AND d.lease_until IS NULL
		 AND l.cost_usd=t.cost_usd AND l.attempts=r.attempt AND l.org_id=t.org_id AND r.api_key_id=t.api_key_id
		 AND i.org_id=t.org_id AND r.idempotency_key IS NOT NULL) delivered,
		CASE WHEN t.status='succeeded' THEN t.upstream_task_id=? AND EXISTS(
		  SELECT 1 FROM task_steps s JOIN task_remote_owners o USING(task_id,stage,attempt,upstream_id)
		  WHERE s.task_id=t.task_id AND s.confirmation='accepted' AND s.attempt=1 AND s.stage=1
		    AND s.dispatch_id<>'' AND s.upstream_id=t.upstream_task_id AND s.channel_id=t.channel_id)
		ELSE t.upstream_task_id='' AND NOT EXISTS(SELECT 1 FROM task_remote_owners o WHERE o.task_id=t.task_id)
		END AS bound
		FROM tasks t JOIN task_runs r USING(task_id) JOIN ledger_holds h ON h.id=t.hold_id
		JOIN ledger_accounts a ON a.id=h.account_id JOIN api_keys k ON k.id=t.api_key_id
		JOIN task_events e ON e.task_id=t.task_id AND e.kind='terminal'
		JOIN task_deliveries d ON d.event_id=e.event_id AND d.task_id=t.task_id AND d.target_type='customer'
		JOIN task_invocation_receipts i ON i.event_id=e.event_id AND i.task_id=t.task_id
		JOIN logs l ON l.request_id=t.task_id
		WHERE t.task_id=? AND t.org_id=? AND r.org_id=t.org_id AND t.workflow_version=2`, "remote-"+c.name, c.id, c.owner.org)
	if !row.Balanced || !row.Delivered || !row.Bound || row.Events != 1 || row.EventID == "" || row.Origin == "" {
		t.Fatalf("G4_ERROR balanced=%t delivered=%t bound=%t events=%d", row.Balanced, row.Delivered, row.Bound, row.Events)
	}
	return row
}

func (c *g4Case) verify(t *testing.T, child *g4Child) map[string]any {
	row := c.evidence(t)
	attempts, err := invocation.LoadAttempts(t.Context(), c.db, c.owner.org, row.Origin)
	if err != nil || len(attempts) != row.Steps || row.Steps > 1 {
		t.Fatal("G4_ERROR gateway attempts disagree with intents")
	}
	effect := "none"
	if len(attempts) == 1 {
		a := attempts[0]
		effect = a.Effect
		if a.Operation != "task_create" || a.Attempt != 1 ||
			row.Status == "succeeded" && (a.Terminal != "completed" || a.Delivery != "available") ||
			row.Status == "failed" && (a.Terminal != "unknown" || a.Delivery != "none") {
			t.Fatal("G4_ERROR incorrect attempt outcome")
		}
	}
	wantReceipts := 2
	switch c.point {
	case "reserved":
		wantReceipts = 0
	case "dispatching", "running":
		wantReceipts = 3
	}
	if row.Receipts != wantReceipts {
		t.Fatalf("G4_ERROR unique vendor receipts=%d", row.Receipts)
	}
	view := child.request("GET", mediaPath+"/"+c.id, c.owner.key, "", "").object(t, 200)
	if view["id"] != c.id || view["phase"] != "terminal" || view["status"] != row.Status ||
		row.Reason != "" && view["reason_code"] != row.Reason {
		t.Fatal("G4_ERROR client terminal state mismatch")
	}
	list := "/v1/tasks/" + c.id + "/artifacts"
	path := list + "/1/content"
	child.request("GET", path, c.foreign, "", "").check(t, 404)
	artifact, result := "", ""
	if row.Status == "succeeded" {
		manifest := child.request("GET", list, c.owner.key, "", "").object(t, 200)
		items, _ := manifest["artifacts"].([]any)
		if len(items) != 1 || row.Artifacts != 1 || view["result_url"] != path {
			t.Fatal("G4_ERROR delivered artifact count or route")
		}
		item, _ := items[0].(map[string]any)
		if item["kind"] != "video" || item["ordinal"] != float64(1) || item["url"] != path {
			t.Fatal("G4_ERROR artifact identity")
		}
		raw := child.request("GET", path, c.owner.key, "", "").check(t, 200)
		if !bytes.Equal(raw, c.media()) {
			t.Fatal("G4_ERROR wrong task bytes")
		}
		artifact = fmt.Sprintf("%x", sha256.Sum256(raw))
		result = path
	} else {
		child.request("GET", path, c.owner.key, "", "").check(t, 404)
		if row.Artifacts != 0 || view["result_url"] != nil {
			t.Fatal("G4_ERROR false delivery")
		}
	}
	c.checkDelivery(t, c.id, row.EventID, row.Status, result)
	c.mu.Lock()
	defer c.mu.Unlock()
	if row.Hooks != len(c.hooks) || c.posts != row.Steps {
		t.Fatal("G4_ERROR external actions disagree with database")
	}
	return map[string]any{
		"case": c.name, "point": c.point, "phase": c.before.Phase, "kill": "SIGKILL",
		"posts": c.posts, "polls": c.polls, "hooks": len(c.hooks), "events": row.Events,
		"captures": row.Captures, "attempts": len(attempts), "effect": effect,
		"downloads": c.downloads, "artifact": artifact, "status": row.Status, "reason": row.Reason,
		"event_hash": fmt.Sprintf("%x", sha256.Sum256([]byte(row.EventID))),
	}
}
