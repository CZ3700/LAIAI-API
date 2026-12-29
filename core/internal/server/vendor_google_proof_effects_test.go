package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
)

type googleProofEffects struct {
	Submits  int `json:"submits"`
	Polls    int `json:"polls"`
	Reads    int `json:"reads"`
	Captured int `json:"captured"`
	Released int `json:"released"`
}

type googleProofRow struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Case   string `json:"case"`
	HTTP   int    `json:"http"`
	Result string `json:"result"`
	googleProofEffects
}

// Observe each sample from a separate PG pool at a settlement boundary.
// Tasks, holds, journal entries, media and key usage must agree, including
// after a request that should not have created any of them.
func (m *googleProof) effects(t *testing.T) googleProofEffects {
	t.Helper()
	var v struct {
		Tasks, Holds, Captured, Released, Charges, Artifacts int
		Balanced                                             bool
	}
	q := m.peer.Raw(`WITH totals AS (
		SELECT count(*) holds,
			count(*) FILTER (WHERE status=1 AND captured_amount=60) captured,
			count(*) FILTER (WHERE status=2 AND coalesce(captured_amount,0)=0) released
		FROM ledger_holds WHERE ref_type='task')
		SELECT totals.*, (SELECT count(*) FROM tasks) tasks,
			(SELECT count(*) FROM ledger_journal WHERE kind='capture') charges,
			(SELECT count(*) FROM task_artifacts) artifacts,
			a.held_amount=0 AND a.posted_balance=5000-totals.captured*60 AND k.used_amount=totals.captured*60 balanced
		FROM ledger_accounts a JOIN api_keys k USING(org_id) CROSS JOIN totals
		WHERE a.org_id=? AND a.type='user_credit' AND k.key_hash=?`, m.org, identity.KeyHash(m.key)).Scan(&v)
	if q.Error != nil || q.RowsAffected != 1 || !v.Balanced || v.Tasks != v.Holds || v.Holds != v.Captured+v.Released ||
		v.Charges != v.Captured || v.Artifacts != v.Captured || m.redirects.Load() != 0 {
		t.Fatalf("inconsistent task effects %+v rows=%d err=%v", v, q.RowsAffected, q.Error)
	}
	return googleProofEffects{int(m.submits.Load()), int(m.polls.Load()), int(m.downloads.Load()), v.Captured, v.Released}
}

func (m *googleProof) record(t *testing.T, before googleProofEffects, row googleProofRow) {
	t.Helper()
	after := m.effects(t)
	delta := googleProofEffects{
		Submits:  after.Submits - before.Submits,
		Polls:    after.Polls - before.Polls,
		Reads:    after.Reads - before.Reads,
		Captured: after.Captured - before.Captured,
		Released: after.Released - before.Released,
	}
	var exchanges int32
	if m.family == "vertex-ai" && after.Submits > 0 {
		exchanges = 1
	}
	if delta != row.googleProofEffects || m.issuer.Load() != exchanges {
		t.Fatalf("%s %s effects %+v want %+v, issuer %d want %d", row.Path, row.Case, delta, row.googleProofEffects, m.issuer.Load(), exchanges)
	}
	row.googleProofEffects = delta
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("GOOGLE_MATRIX %s", raw)
}

func (m *googleProof) held(t *testing.T, id string) {
	t.Helper()
	var ok bool
	err := m.peer.Raw(`SELECT t.est_tokens=6000000 AND t.hold_amount_usd=60 AND h.status=0 AND h.amount=60
		AND a.held_amount=60 AND k.used_amount=5000-a.posted_balance+60 AND t.status='queued'
		FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id
		JOIN api_keys k ON k.id=t.api_key_id WHERE t.task_id=? AND t.org_id=?`, id, m.org).Scan(&ok).Error
	if err != nil || !ok {
		t.Fatalf("missing exact task/key reservation: %v", err)
	}
}

func (m *googleProof) terminal(t *testing.T, rt googleRoute, id, state string) {
	t.Helper()
	provider, version, resource := "veo", "google-v1beta", googleWireResource
	if rt.family == "vertex-ai" {
		provider, version, resource = "vertex", "vertex-v1", vertexWireResource
	}
	remote := fmt.Sprintf("%s/operations/private-operation-%d", resource, m.submits.Load())
	confirmation, code := "accepted", 200
	if state == "rejected" {
		remote, confirmation, code = "", "rejected", 400
	}
	// A synchronous rejection has no public task ID. Select the last
	// dispatch only in this isolated fixture and verify its exact identity.
	var v struct {
		TaskID, Reason     string
		Artifacts, Charges int
	}
	q := m.peer.Raw(`SELECT t.task_id,r.reason_code reason,
		(SELECT count(*) FROM task_artifacts a WHERE a.task_id=t.task_id AND a.org_id=t.org_id
			AND a.visibility='customer' AND a.kind='video' AND a.ordinal=1 AND a.reference_enc<>'') artifacts,
		(SELECT count(*) FROM ledger_journal j WHERE j.hold_id=h.id AND j.ref_id=t.task_id
			AND j.kind='capture' AND j.delta=-t.cost_usd) charges
		FROM tasks t JOIN task_runs r USING(task_id) JOIN task_steps s USING(task_id)
		JOIN api_keys k ON k.id=t.api_key_id JOIN ledger_holds h ON h.id=t.hold_id
		WHERE t.id=(SELECT max(id) FROM tasks) AND t.workflow_version=2 AND t.org_id=?
		AND k.key_hash=? AND k.org_id=t.org_id AND r.api_key_id=k.id AND r.org_id=t.org_id
		AND r.origin_provider=t.provider AND t.provider=? AND t.model=? AND t.upstream_model=?
		AND t.request_meta_json::jsonb->>'inbound_path'=? AND t.request_meta_json::jsonb->>'protocol_action'='predictLongRunning'
		AND t.request_meta_json::jsonb->>'adapter_version'=? AND s.trace_adapter_version=?
		AND s.trace_status_code=? AND s.confirmation=? AND s.dispatch_id<>''
		AND s.upstream_id=t.upstream_task_id AND t.upstream_task_id=?
		AND h.ref_id=t.task_id AND h.amount=60 AND h.ref_type='task'
		AND ((t.status='succeeded' AND h.status=1 AND t.cost_usd=60) OR (t.status='failed' AND h.status=2 AND t.cost_usd=0))
		AND t.fail_reason NOT LIKE '%private-operation%' AND t.fail_reason NOT LIKE '%sk-upstream-secret%'`,
		m.org, identity.KeyHash(m.key), provider, rt.model, googleWireModel, strings.TrimPrefix(rt.submit(), rt.prefix),
		version, version, code, confirmation, remote).Scan(&v)
	if q.Error != nil || q.RowsAffected != 1 || v.TaskID == "" || id != "" && v.TaskID != id {
		t.Fatalf("%s %s persisted dispatch mismatch rows=%d err=%v", rt.submit(), state, q.RowsAffected, q.Error)
	}
	if state == "success" {
		assertMediaCharge(t, m.mediaRig, id, "60.00000000", 2)
		if v.Artifacts != 1 || v.Charges != 1 {
			t.Fatalf("expected one video and one charge: %d/%d", v.Artifacts, v.Charges)
		}
		return
	}
	assertTerminal(t, m.mediaRig, v.TaskID, "failed")
	if v.Artifacts != 0 || v.Charges != 0 || (v.Reason == "submit_rejected") != (state == "rejected") {
		t.Fatalf("%s failure classification or settlement mismatch", state)
	}
}
