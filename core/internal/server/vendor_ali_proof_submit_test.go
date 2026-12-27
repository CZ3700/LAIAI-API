package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
)

type aliProofOp struct {
	path, upstream, body  string
	kind, action, version string
	hold, cost            string
	artifacts             int
}

func aliProofOperations() []aliProofOp {
	video := func(path, action string) aliProofOp {
		return aliProofOp{path: path, upstream: path, body: aliVideoBody, kind: "video", action: action,
			version: "dashscope-v1", hold: "32", cost: "32.00000000", artifacts: 1}
	}
	ops := []aliProofOp{video(aliT2V, "synthesis"), video(aliI2V, "image2video")}
	for _, image := range aliImages() {
		body, _ := image.request()
		action, _, _ := strings.Cut(strings.TrimPrefix(image.path, aliBase), "/")
		ops = append(ops, aliProofOp{path: image.path, upstream: image.upstream, body: body, kind: "image", action: action,
			version: "dashscope-image-v1", hold: "0.14", cost: "0.07000000", artifacts: 2})
	}
	return ops
}

type aliJob struct {
	op                 aliProofOp
	id, remote, failed string
}

func (m *aliProof) create(t *testing.T, prefix string, op aliProofOp) aliJob {
	t.Helper()
	job := aliJob{op: op}
	path := prefix + op.path
	post := func(key string, status int) []byte {
		t.Helper()
		return m.request(t, path, key, op.body, "", status)
	}
	m.sample(t, aliSample{"POST", path, "unauthorized", 401, "missing_key", aliEffects{}}, func() {
		aliProofError(t, post("", 401), "missing api key")
		aliProofError(t, post(m.limited, 403), "this api key is not allowed to use model seedance-test")
	})
	m.sample(t, aliSample{"POST", path, "unsupported", 422, "adapter_disabled", aliEffects{}}, func() {
		m.policy["disabled_adapters"] = []string{"dashscope/" + op.action + "/" + op.version}
		m.configure(t)
		aliProofError(t, post(m.key, 422), "video action or encoding is not enabled on this route")
		delete(m.policy, "disabled_adapters")
		m.configure(t)
	})
	m.sample(t, aliSample{"POST", path, "success", 200, "PENDING_to_SUCCEEDED", aliEffects{Submits: 1, Polls: 1, Reads: op.artifacts, Captured: 1}}, func() {
		job.id, job.remote = m.accept(t, path, op, false)
		m.download(t, job)
	})
	m.sample(t, aliSample{"POST", path, "upstream_failure", 400, "submit_rejected", aliEffects{Submits: 1, Released: 1}}, func() {
		m.origin.next.Store(&aliExchange{target: op.upstream, body: op.body, status: 400,
			reply: `{"code":"InvalidParameter","message":"private-refusal?sig=private","request_id":"private-receipt"}`})
		aliProofError(t, post(m.key, 400), "upstream rejected task parameters: invalid_input")
		m.terminal(t, op, "", "", false)
	})
	// This extra task supplies a real persisted failed result for GET.
	// A 400 at submit time never yields an accepted remote task.
	m.sample(t, aliSample{"POST", path, "setup", 200, "poll_failed", aliEffects{Submits: 1, Polls: 1, Released: 1}}, func() {
		job.failed, _ = m.accept(t, path, op, true)
	})
	return job
}

func (m *aliProof) accept(t *testing.T, path string, op aliProofOp, failPoll bool) (string, string) {
	t.Helper()
	n := m.origin.submits.Load() + 1
	remote, idem := fmt.Sprintf("private-job-%d", n), fmt.Sprintf("ali-proof-%d", n)
	m.origin.next.Store(&aliExchange{target: op.upstream, body: op.body, status: 200,
		reply: fmt.Sprintf(`{"request_id":"private-req","output":{"task_id":%q,"task_status":"PENDING"}}`, remote)})
	id, _ := aliOutput(t, m.request(t, path, m.key, op.body, idem, 200), "PENDING")
	if nativePlatformID.FindString(id) != id {
		t.Fatal("expected platform task number")
	}
	var held bool
	if err := m.db.Raw(`SELECT h.status=0 AND h.amount=? AND a.held_amount=h.amount
        FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id WHERE t.task_id=?`,
		op.hold, id).Scan(&held).Error; err != nil || !held {
		t.Fatalf("%s incorrect reservation err=%v", path, err)
	}
	m.origin.next.Store(&aliExchange{target: aliQuery + remote, status: 200, reply: m.pollReply(op, remote, failPoll)})
	m.other.srv.taskService.PollOnce(t.Context())
	if m.origin.next.Load() != nil {
		t.Fatalf("%s worker skipped the expected poll", path)
	}
	m.terminal(t, op, id, remote, failPoll)
	// Reuse the same idempotency key through another alias after settlement.
	replay := "/alibaba" + op.path
	if path == replay {
		replay = "/ali" + op.path
	}
	checkAliProofResult(t, m.request(t, replay, m.key, op.body, idem, 200), op, id, failPoll)
	return id, remote
}

func (m *aliProof) pollReply(op aliProofOp, remote string, failed bool) string {
	if failed {
		return fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"FAILED","code":"Blocked","message":"private-block?sig=private"}}`, remote)
	}
	delivery := m.upstream + "/file/" + remote
	items := `"results":{"video_url":"$cdn/1?sig=private-download"}`
	usage := `{"duration":8,"SR":720}`
	if op.kind == "image" {
		usage = `{"image_count":2}`
		items = `"results":[{"url":"$cdn/1?sig=private-download"},{"code":"DataInspectionFailed","message":"private-filter"},{"url":"$cdn/2?sig=private-download"}]`
		if op.upstream == aliImage {
			items = `"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":[{"text":"Step 1"},{"image":"$cdn/1?sig=private-download"},{"text":"Step 2"},{"image":"$cdn/2?sig=private-download"}]}}]`
		}
	}
	return fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"SUCCEEDED",%s},"usage":%s}`, remote, strings.ReplaceAll(items, "$cdn", delivery), usage)
}

// The schema is private and requests are serial. The latest task lets us
// check the private terminal record even when the POST returns only an error.
func (m *aliProof) terminal(t *testing.T, op aliProofOp, id, remote string, failedPoll bool) {
	t.Helper()
	var v struct {
		TaskID, Remote, Confirmation, Reason, Version, Trace string
		Code, Products, Encrypted, Charges, HoldState        int
	}
	res := m.peer.Raw(`SELECT t.task_id,t.upstream_task_id AS remote,s.confirmation,r.reason_code AS reason,
        t.request_meta_json::jsonb->>'adapter_version' AS version, s.trace_adapter_version AS trace, s.trace_status_code AS code,
        h.status AS hold_state,
        (SELECT count(*) FROM task_artifacts a WHERE a.task_id=t.task_id) products,
        (SELECT count(*) FROM task_artifacts a WHERE a.task_id=t.task_id AND a.org_id=t.org_id AND a.visibility='customer'
            AND a.reference_enc<>'' AND a.kind=t.modality) encrypted,
        (SELECT count(*) FROM ledger_journal j WHERE j.hold_id=t.hold_id AND j.kind='capture' AND j.delta=-t.cost_usd) charges
        FROM tasks t JOIN task_runs r USING(task_id) JOIN task_steps s USING(task_id)
        JOIN ledger_holds h ON h.id=t.hold_id JOIN api_keys k ON k.id=t.api_key_id
        WHERE t.id=(SELECT max(id) FROM tasks) AND t.workflow_version=2 AND t.org_id=? AND k.key_hash=?
        AND k.org_id=t.org_id AND r.api_key_id=k.id AND r.org_id=t.org_id AND r.origin_provider=t.provider
        AND t.provider='dashscope' AND t.model='seedance-test' AND t.modality=?
        AND (t.status<>'failed' OR t.fail_reason='DashScope task failed')
        AND t.request_meta_json::jsonb->>'inbound_path'=? AND t.request_meta_json::jsonb->>'protocol_action'=?
        AND h.amount=? AND t.hold_amount_usd=h.amount AND coalesce(t.cost_usd,0)=coalesce(h.captured_amount,0)`,
		m.org, identity.KeyHash(m.key), op.kind, op.path, op.action, op.hold).Scan(&v)
	if res.Error != nil || res.RowsAffected != 1 || v.Version != op.version || v.Trace != v.Version || v.Remote != remote || id != "" && id != v.TaskID {
		t.Fatalf("%s task identity or trace mismatch rows=%d protocol=%q trace=%q err=%v", op.path, res.RowsAffected, v.Version, v.Trace, res.Error)
	}
	rejected := id == ""
	if rejected && (v.Confirmation != "rejected" || v.Reason != "submit_rejected" || v.Code != 400) ||
		!rejected && (v.Confirmation != "accepted" || v.Reason == "submit_rejected" || v.Code != 200) {
		t.Fatalf("%s unexpected receipt %q reason=%q code=%d", op.path, v.Confirmation, v.Reason, v.Code)
	}
	if rejected || failedPoll {
		assertTerminal(t, m.mediaRig, v.TaskID, "failed")
		if v.Products != 0 || v.Charges != 0 || v.HoldState != 2 {
			t.Fatalf("%s failed task delivered or charged", op.path)
		}
		assertAliCost(t, m.mediaRig, v.TaskID, op.kind, op.hold, "0", 0)
		return
	}
	if v.Products != op.artifacts || v.Encrypted != v.Products || v.Charges != 1 || v.HoldState != 1 {
		t.Fatalf("%s products=%d encrypted=%d charges=%d hold=%d", op.path, v.Products, v.Encrypted, v.Charges, v.HoldState)
	}
	outputs := 0
	if op.kind == "image" {
		outputs = op.artifacts
	}
	assertAliCost(t, m.mediaRig, id, op.kind, op.hold, op.cost, outputs)
	assertMediaCharge(t, m.mediaRig, id, op.cost, 2)
}
