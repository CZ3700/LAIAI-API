package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func (op proofVideoOp) receipt(t *testing.T, raw []byte) string {
	t.Helper()
	v := creativeJSON(t, raw)
	id, _ := v["task_id"].(string)
	data, _ := v["data"].(map[string]any)
	var ok bool
	switch op.provider {
	case "volcengine":
		id, _ = v["id"].(string)
		ok = v["status"] == "queued" && v["model"] == op.model
	case "vidu":
		ok = v["type"] == op.action && v["state"] == "created" && v["model"] == op.model
	case "hailuo", "minimax_video":
		base, _ := v["base_resp"].(map[string]any)
		ok = base["status_code"] == float64(0)
	case "kling":
		id, _ = data["task_id"].(string)
		ok = v["request_id"] == id && v["code"] == float64(0) && data["task_status"] == "submitted"
	case "kling_video":
		ok = v["request_id"] == id && v["code"] == float64(0) && data["task_id"] == id && data["status"] == "submitted"
	case "jimeng_gateway":
		id, _ = data["task_id"].(string)
		ok = v["request_id"] == id && v["code"] == float64(10000)
	case "xai_video":
		id, _ = v["request_id"].(string)
		ok = true
	}
	if !ok || id == "" || nativePlatformID.FindString(id) != id {
		t.Fatalf("invalid acceptance on %s", op.create)
	}
	return id
}

func (m *proofVideoMatrix) submit(t *testing.T, op proofVideoOp, prefix, scenario string) string {
	t.Helper()
	before := m.effects(t)
	remote, idem := fmt.Sprintf("private-%d", before.Submits+1), fmt.Sprintf("proof-%d", before.Submits+1)
	path := prefix + op.create
	m.origin.expect(op.submit(remote))
	post := func(route string) string {
		return op.receipt(t, m.json(t, "POST", route, m.key, op.input, idem, 200))
	}
	id := post(path)
	alias := op.create
	if prefix == "" {
		alias = "/" + op.family + op.create
	}
	if post(path) != id || post(alias) != id {
		t.Fatalf("duplicate job on replay %s", path)
	}
	if changed := strings.Replace(op.input, "9007199254740993", "9007199254740992", 1); changed != op.input {
		conflict := m.json(t, "POST", path, m.key, changed, idem, 409)
		proofVideoError(t, conflict, "task", "idempotency key already used for a different request")
		if strings.Contains(string(conflict), id) {
			t.Fatalf("conflict returned original ID on %s", path)
		}
	}
	failed := scenario == "setup"
	m.origin.expect(op.poll(remote, m.cdn, failed)...)
	m.other.srv.taskService.PollOnce(t.Context())
	m.terminal(t, op, id, remote, failed)
	row := proofVideoRow{"POST", path, scenario, 200, "accepted", proofVideoEffects{Submits: 1, Polls: 1}}
	if failed {
		row.Released = 1
		row.Result = "poll_failed"
	} else {
		m.result(t, op, prefix+op.query, id, false)
		m.download(t, op, id, remote)
		row.Reads = len(op.kinds)
		if op.provider == "hailuo" {
			row.Reads++
		}
		row.Captured = 1
	}
	m.record(t, before, row)
	return id
}

func (m *proofVideoMatrix) terminal(t *testing.T, op proofVideoOp, id, remote string, failed bool) {
	t.Helper()
	rejected := id == ""
	if !rejected {
		switch op.provider {
		case "kling":
			remote = op.action + ":" + remote
		case "jimeng_gateway":
			remote = op.model + ":" + remote
		}
	}
	price := "0.03123456"
	if op.provider == "xai_video" {
		price = "0.75"
	}
	var v struct {
		TaskID, Remote, Reason, Confirmation, Version, Action, Path, Cost string
		Code, Artifacts, Encrypted, Captures                              int
	}
	res := m.peer.Raw(`SELECT t.task_id, t.upstream_task_id AS remote,r.reason_code AS reason,s.confirmation,
        s.trace_adapter_version AS version, s.trace_status_code AS code, t.request_meta_json::jsonb->>'protocol_action' AS action,
        t.request_meta_json::jsonb->>'inbound_path' AS path,t.request_meta_json::jsonb->>'vendor_cost_ticks' AS cost,
        (SELECT count(*) FROM task_artifacts WHERE task_id=t.task_id) AS artifacts,
        (SELECT count(*) FROM task_artifacts a WHERE a.task_id=t.task_id AND a.org_id=t.org_id AND a.visibility='customer' AND a.reference_enc<>'') AS encrypted,
        (SELECT count(*) FROM ledger_journal j WHERE j.hold_id=h.id AND j.kind='capture' AND j.delta=-t.cost_usd) AS captures
        FROM tasks t JOIN task_runs r USING(task_id) JOIN task_steps s USING(task_id)
        JOIN ledger_holds h ON h.id=t.hold_id JOIN api_keys k ON k.id=t.api_key_id
        WHERE t.id=(SELECT max(id) FROM tasks) AND t.org_id=? AND k.org_id=t.org_id AND k.key_hash=?
          AND r.org_id=t.org_id AND r.api_key_id=k.id AND r.origin_provider=t.provider
          AND t.provider=? AND t.model=? AND t.workflow_version=2 AND t.fail_reason NOT LIKE '%private-%'
          AND h.amount=? AND ((h.status=2 AND coalesce(t.cost_usd,0)=0) OR (h.status=1 AND t.cost_usd=h.captured_amount))`,
		m.org, identity.KeyHash(m.key), op.provider, op.model, price).Scan(&v)
	if res.Error != nil || res.RowsAffected != 1 || v.Version != op.version || v.Path != op.create || v.Action != op.action || v.Remote != remote || !rejected && v.TaskID != id {
		t.Fatalf("invalid binding for %s, rows=%d version=%q path=%q action=%q remote_match=%v err=%v", op.create, res.RowsAffected, v.Version, v.Path, v.Action, v.Remote == remote, res.Error)
	}
	if rejected {
		if v.Code != 400 || v.Confirmation != "rejected" || v.Reason != "submit_rejected" {
			t.Fatalf("incorrect rejection metadata for %s", op.create)
		}
	} else if v.Code != 200 || v.Confirmation != "accepted" || v.Reason == "submit_rejected" {
		t.Fatalf("invalid acceptance metadata for %s", op.create)
	}
	if rejected || failed {
		assertTerminal(t, m.mediaRig, v.TaskID, "failed")
		if v.Captures != 0 || v.Artifacts != 0 {
			t.Fatalf("failed task had artifacts or charges on %s", op.create)
		}
		return
	}
	assertTerminal(t, m.mediaRig, id, "succeeded")
	if v.Captures != 1 || v.Artifacts != len(op.kinds) || v.Encrypted != v.Artifacts || op.provider == "xai_video" && v.Cost != "9007199254740993" {
		t.Fatalf("wrong charge, evidence or artifact count for %s, captures=%d artifacts=%d encrypted=%d", op.create, v.Captures, v.Artifacts, v.Encrypted)
	}
}

func (m *proofVideoMatrix) rejects(t *testing.T, op proofVideoOp, prefix string) {
	t.Helper()
	path := prefix + op.create
	post := func(key string, status int) []byte {
		return m.json(t, "POST", path, key, op.input, "", status)
	}
	before := m.effects(t)
	proofVideoError(t, post("", 401), "task", "missing api key")
	proofVideoError(t, post(m.limited, 403), "task", "this api key is not allowed to use model ")
	m.record(t, before, proofVideoRow{"POST", path, "unauthorized", 401, "missing_key", proofVideoEffects{}})

	before = m.effects(t)
	m.policy["disabled_adapters"] = []string{op.provider + "/" + op.action + "/" + op.version}
	m.configure(t)
	proofVideoError(t, post(m.key, 422), "task", "video action or encoding is not enabled")
	delete(m.policy, "disabled_adapters")
	m.configure(t)
	m.record(t, before, proofVideoRow{"POST", path, "unsupported", 422, "adapter_disabled", proofVideoEffects{}})

	before = m.effects(t)
	m.origin.expect(op.submit(""))
	proofVideoError(t, post(m.key, 400), "task", "upstream rejected task parameters:")
	m.terminal(t, op, "", "", false)
	m.record(t, before, proofVideoRow{"POST", path, "upstream_failure", 400, "submit_rejected", proofVideoEffects{Submits: 1, Released: 1}})
}

func (m *proofVideoMatrix) images(t *testing.T) {
	t.Helper()
	const body = `{"model":"img-test","prompt":"island","size":"1024x1024","n":1}`
	const endpoint = "/api/v3/images/generations"
	for _, path := range []string{endpoint, "/doubao" + endpoint} {
		post := func(key string, status int) []byte { return m.json(t, "POST", path, key, body, "", status) }
		before := m.effects(t)
		proofVideoError(t, post("", 401), "relay", "missing api key")
		proofVideoError(t, post(m.limited, 403), "relay", "this api key is not allowed to use model ")
		m.record(t, before, proofVideoRow{"POST", path, "unauthorized", 401, "missing_key", proofVideoEffects{}})

		before = m.effects(t)
		setProvider := func(name string) {
			mediaSQL(t, m.db, `UPDATE channels SET provider=? WHERE name='img-mock'`, name)
			m.gateway.srv.relay.InvalidateCache(relay.KindChannel, "")
		}
		setProvider("anthropic")
		proofVideoError(t, post(m.key, 400), "relay", "provider does not support ")
		setProvider("volcengine")
		m.record(t, before, proofVideoRow{"POST", path, "unsupported", 400, "image_unsupported", proofVideoEffects{}})

		x := proofVideoExchange{"submit", "POST", endpoint, "Bearer sk-upstream-secret", body, 200, `{"created":1700000000,"data":[{"url":"https://cdn.invalid/picture.jpg"}]}`, "application/json"}
		before = m.effects(t)
		m.origin.expect(x)
		var img struct {
			Created int
			Data    []struct{ URL string }
		}
		if json.Unmarshal(post(m.key, 200), &img) != nil || img.Created != 1700000000 || len(img.Data) != 1 || img.Data[0].URL != "https://cdn.invalid/picture.jpg" {
			t.Fatalf("bad image delivery %s", path)
		}
		m.record(t, before, proofVideoRow{"POST", path, "success", 200, "image_url", proofVideoEffects{Submits: 1, Captured: 1}})
		before = m.effects(t)
		x.reply = `{"data":[]}`
		m.origin.expect(x)
		var invalid struct {
			Error struct{ Code, Type, Message string }
		}
		if json.Unmarshal(post(m.key, 502), &invalid) != nil || invalid.Error.Code != "image_invalid" || invalid.Error.Type != "image_error" || invalid.Error.Message != "upstream did not return a valid image" {
			t.Fatalf("empty image response incorrectly classified on %s, code=%s", path, invalid.Error.Code)
		}
		m.record(t, before, proofVideoRow{"POST", path, "upstream_failure", 502, "empty_delivery", proofVideoEffects{Submits: 1, Released: 1}})
	}
}

func (m *proofVideoMatrix) download(t *testing.T, op proofVideoOp, id, remote string) {
	t.Helper()
	for i, p := range mediaArtifacts(t, m.mediaRig, id, op.kinds...) {
		ct := "video/mp4"
		if op.kinds[i] != "video" {
			ct = "image/png"
		}
		marker := fmt.Sprintf("marker-%s-%d", remote, i+1)
		m.origin.expect(proofVideoExchange{"read", "GET", fmt.Sprintf("/%s/%d", remote, i+1), "", "", 200, marker, ct})
		if got := m.request(t, "GET", p, m.key, "", "", 200, ct); string(got) != marker {
			t.Fatalf("wrong product %s %d", op.create, i+1)
		}
	}
	var n int
	if err := m.peer.Raw(`SELECT count(*) FROM task_artifacts WHERE task_id=? AND state='downloaded' AND byte_size>0`, id).Scan(&n).Error; err != nil || n != len(op.kinds) {
		t.Fatalf("download receipts=%d want=%d err=%v", n, len(op.kinds), err)
	}
}
