package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
)

type creativeJobs struct {
	primary, remote, text, failed string
}

type creativeSubmit struct {
	path, model, input, wire, provider, version string
}

func newCreativeSubmit(root string, op mjOperation, jobs creativeJobs) creativeSubmit {
	s := creativeSubmit{path: root + op.path, model: op.model, input: strings.ReplaceAll(op.payload, "PARENT", jobs.primary),
		wire: strings.ReplaceAll(op.payload, "PARENT", jobs.remote), provider: "midjourney", version: "mjproxy-v1"}
	if root == "/suno/" {
		s.provider, s.version = "suno", "sunoapi-v1"
		s.wire = `{"prompt":"test-marker","make_instrumental":false}`
		if op.model == "suno_music" {
			s.wire = `{"gpt_description_prompt":"test-marker","make_instrumental":false,"mv":"chirp-v3-0"}`
		}
	} else if root == "/mj/" {
		switch op.model {
		case "mj_imagine", "mj_describe", "mj_shorten", "mj_blend", "mj_change", "mj_modal":
			s.version = "media-v2"
		}
	}
	return s
}

// Compare the client interpretation with the peer pool's persisted identity,
// single terminal event, dispatch confirmation, and charged/released hold.
func (m *creativeMatrix) terminal(t *testing.T, s creativeSubmit, id, remote string, failedPoll bool) {
	t.Helper()
	rejected := id == "" // A definitive upstream refusal does not return a public task ID.
	var v struct {
		TaskID, Remote, Confirmation, Reason, Adapter string
		Artifacts, Charges                            int
	}
	res := m.peer.Raw(`SELECT t.task_id, t.upstream_task_id AS remote, s.confirmation, r.reason_code AS reason,
		s.trace_adapter_version AS adapter,
		(SELECT count(*) FROM task_artifacts a WHERE a.task_id=t.task_id AND a.org_id=t.org_id AND a.visibility='customer' AND a.reference_enc<>'') artifacts,
		(SELECT count(*) FROM ledger_journal j WHERE j.hold_id=t.hold_id AND j.kind='capture' AND j.delta=-t.cost_usd) charges
		FROM tasks t JOIN task_steps s USING(task_id) JOIN task_runs r USING(task_id) JOIN ledger_holds h ON h.id=t.hold_id
		JOIN api_keys k ON k.id=t.api_key_id
		WHERE t.id=(SELECT max(id) FROM tasks) AND t.org_id=? AND k.org_id=t.org_id AND k.key_hash=?
		AND r.api_key_id=k.id AND r.org_id=t.org_id AND r.origin_provider=t.provider
		AND t.provider=? AND t.model=? AND t.request_meta_json::jsonb->>'inbound_path'=?
		AND s.trace_status_code=200 AND h.amount=0.03123456
		AND ((h.status=2 AND coalesce(t.cost_usd,0)=0) OR (h.status=1 AND t.cost_usd=0.03123456))`,
		m.org, identity.KeyHash(m.key), s.provider, s.model, s.path).Scan(&v)
	if res.Error != nil || res.RowsAffected != 1 || v.Adapter != s.version || v.Remote != remote || id != "" && v.TaskID != id {
		t.Fatalf("%s identity/dispatch mismatch (rows=%d adapter=%q) err=%v", s.path, res.RowsAffected, v.Adapter, res.Error)
	}
	if rejected || failedPoll {
		assertTerminal(t, m.mediaRig, v.TaskID, "failed")
		if v.Artifacts != 0 || v.Charges != 0 || rejected && (v.Confirmation != "rejected" || v.Reason != "submit_rejected") ||
			failedPoll && v.Confirmation != "accepted" {
			t.Fatalf("%s incorrect failure receipts (%s, %s)", s.path, v.Confirmation, v.Reason)
		}
		return
	}
	creativeCharge(t, m.mediaRig, id, s.version)
	want := 1
	switch s.model {
	case "mj_video", "mj_upload":
		want = 2
	case "suno_music":
		want = 3
	}
	if v.Charges != 1 || v.Artifacts != want {
		t.Fatalf("%s got %d charges, %d artifacts", s.path, v.Charges, v.Artifacts)
	}
}

func (m *creativeMatrix) creates(t *testing.T, root string, ops []mjOperation) creativeJobs {
	t.Helper()
	var jobs creativeJobs
	for _, op := range ops {
		s := newCreativeSubmit(root, op, jobs)
		before := m.effects(t)
		local, remote := m.accept(t, root, s, false)
		polls, code := 1, "code_1"
		if s.model == "mj_upload" {
			polls = 0
		}
		if s.provider == "suno" {
			code = "success"
		}
		m.record(t, before, creativeObservation{"POST", s.path, "success", 200, code, creativeEffects{Submits: 1, Polls: polls, Captured: 1}})
		if s.model == "mj_imagine" || s.model == "suno_music" {
			jobs.primary, jobs.remote = local, remote
			// Seed the read-only failure cases through a real accepted POST
			// and worker poll. These are setup calls, never attributed to a GET.
			before = m.effects(t)
			jobs.failed, _ = m.accept(t, root, s, true)
			m.record(t, before, creativeObservation{"POST", s.path, "setup", 200, "poll_failed", creativeEffects{Submits: 1, Polls: 1, Released: 1}})
		}
		if s.model == "mj_describe" || s.model == "suno_lyrics" {
			jobs.text = local
		}
		m.rejects(t, s, strings.Contains(op.payload, "PARENT"))
	}
	return jobs
}

func (m *creativeMatrix) acceptsID(t *testing.T, s creativeSubmit, idem string) string {
	t.Helper()
	out := creativeJSON(t, m.request(t, "POST", s.path, s.input, m.key, idem, 200))
	id, _ := out["result"].(string)
	switch {
	case s.provider == "suno":
		id, _ = out["data"].(string)
		if out["code"] != "success" {
			t.Fatalf("%s did not return success", s.path)
		}
	case out["code"] != float64(1):
		t.Fatalf("%s missing acknowledgement", s.path)
	case s.model == "mj_upload":
		id, _ = out["taskId"].(string)
		items, _ := out["result"].([]any)
		if len(items) != 2 || items[0] != "/v1/tasks/"+id+"/artifacts/1/content" || items[1] != "/v1/tasks/"+id+"/artifacts/2/content" {
			t.Fatalf("%s malformed upload", s.path)
		}
	}
	if !strings.HasPrefix(id, "tsk_") {
		t.Fatalf("%s expected platform task id", s.path)
	}
	return id
}

func (m *creativeMatrix) accept(t *testing.T, root string, s creativeSubmit, failPoll bool) (string, string) {
	t.Helper()
	n := m.origin.submits.Load() + 1
	remote, idem := fmt.Sprintf("private-%d", n), fmt.Sprintf("matrix-%d", n)
	reply := fmt.Sprintf(`{"code":1,"result":%q}`, remote)
	switch {
	case s.provider == "suno":
		reply = fmt.Sprintf(`{"code":"success","data":%q,"message":"ok"}`, remote)
	case s.model == "mj_upload":
		remote = ""
		reply = `{"code":1,"result":["https://example.invalid/private-one","https://example.invalid/private-two"]}`
	}
	m.origin.next.Store(&creativeExchange{"submit", "POST", s.path, s.wire, reply, 200})
	id := m.acceptsID(t, s, idem)
	if m.acceptsID(t, s, idem) != id {
		t.Fatalf("%s idempotency lost", s.path)
	}
	if remote != "" {
		x := m.poll(root, s.model, remote, failPoll)
		m.origin.next.Store(&x)
		m.other.srv.taskService.PollOnce(t.Context())
		if m.origin.next.Load() != nil {
			t.Fatalf("%s missing worker poll", s.path)
		}
	}
	m.terminal(t, s, id, remote, failPoll)
	if !failPoll {
		m.checkDelivery(t, root, s.model, id)
	}
	return id, remote
}

func (m *creativeMatrix) poll(root, model, remote string, failed bool) creativeExchange {
	if root == "/suno/" {
		result := `"status":"SUCCESS","data":[{"id":"private-clip-1","audio_url":"https://example.invalid/private-a","image_url":"https://example.invalid/private-cover"},{"id":"private-clip-2","audio_url":"https://example.invalid/private-b"}]`
		if model == "suno_lyrics" {
			result = `"status":"SUCCESS","data":{"text":"test-marker","title":"marker-title"}`
		}
		if failed {
			result = `"status":"FAILURE","fail_reason":"private-diagnostic"`
		}
		return creativeExchange{"poll", "POST", root + "fetch", fmt.Sprintf(`{"ids":[%q]}`, remote),
			fmt.Sprintf(`{"code":"success","data":[{"task_id":"private-unrelated","status":"FAILURE"},{"task_id":%q,%s}]}`, remote, result), 200}
	}
	result := fmt.Sprintf(`"status":"SUCCESS","imageUrl":"%s/fixture/%s","buttons":[{"customId":"MJ::JOB::upsample::2::%s","label":"U2"}]`, m.upstream, remote, remote)
	switch model {
	case "mj_describe", "mj_shorten":
		result = `"status":"SUCCESS","properties":{"finalPrompt":"test-marker"}`
	case "mj_video":
		result = `"status":"SUCCESS","videoUrls":[{"url":"https://example.invalid/private-a"},{"url":"https://example.invalid/private-b"}]`
	}
	if failed {
		result = `"status":"FAILURE","failReason":"private-diagnostic"`
	}
	return creativeExchange{"poll", "GET", root + "task/" + remote + "/fetch", "", fmt.Sprintf(`{"id":%q,%s}`, remote, result), 200}
}

func (m *creativeMatrix) rejects(t *testing.T, s creativeSubmit, derived bool) {
	t.Helper()
	before := m.effects(t)
	post := func(key string, status int) []byte { return m.request(t, "POST", s.path, s.input, key, "", status) }
	checkCreativeError(t, post("", 401), "missing api key")
	mjError := func(key, reason string) {
		t.Helper()
		out := creativeJSON(t, post(key, 200))
		desc, _ := out["description"].(string)
		if out["code"] != float64(4) || out["result"] != "" || !strings.Contains(desc, reason) {
			t.Fatalf("%s did not reject with %q (code=%v)", s.path, reason, out["code"])
		}
	}
	if s.provider == "suno" {
		checkCreativeError(t, post(m.limited, 403), "this api key is not allowed to use model "+s.model)
	} else {
		mjError(m.limited, "not allowed to use model")
		if derived {
			for _, key := range []string{m.otherKey, m.foreign} {
				mjError(key, "referenced task not found")
			}
		}
	}
	m.record(t, before, creativeObservation{"POST", s.path, "unauthorized", 401, "missing_key", creativeEffects{}})
	before = m.effects(t)
	status, reason := 200, "code_4"
	if s.version == "media-v2" {
		// The six original MJ actions predate disabled_adapters. Remove
		// only this model, leaving the parent's routing identity unchanged.
		restore := strings.Join(mjModels(), ",")
		mediaSQL(t, m.db, `UPDATE channels SET models=array_to_string(array_remove(string_to_array(models,','),?),',') WHERE provider='midjourney'`, s.model)
		m.gateway.srv.relay.InvalidateCache(relay.KindChannel, "")
		mjError(m.key, "not available")
		mediaSQL(t, m.db, `UPDATE channels SET models=? WHERE provider='midjourney'`, restore)
		m.gateway.srv.relay.InvalidateCache(relay.KindChannel, "")
	} else {
		parts := strings.Split(s.path, "/")
		m.policy["disabled_adapters"] = []string{s.provider + "/" + parts[len(parts)-1] + "/" + s.version}
		m.configure(t)
		if s.provider == "suno" {
			status, reason = 400, "model_unavailable"
			checkSunoRefusal(t, post(m.key, status), reason)
		} else {
			mjError(m.key, "not supported")
		}
		delete(m.policy, "disabled_adapters")
		m.configure(t)
	}
	m.record(t, before, creativeObservation{"POST", s.path, "unsupported", status, reason, creativeEffects{}})
	before = m.effects(t)
	reject := `{"code":4,"description":"private-diagnostic"}`
	if s.provider == "suno" {
		reject = `{"code":"invalid_action","message":"private-diagnostic"}`
		reason = "invalid_request"
	}
	m.origin.next.Store(&creativeExchange{"submit", "POST", s.path, s.wire, reject, 200})
	if s.provider == "suno" {
		checkSunoRefusal(t, post(m.key, status), reason)
	} else {
		mjError(m.key, "upstream rejected")
	}
	m.terminal(t, s, "", "", false)
	m.record(t, before, creativeObservation{"POST", s.path, "upstream_failure", status, reason, creativeEffects{Submits: 1, Released: 1}})
}

func checkSunoRefusal(t *testing.T, raw []byte, code string) {
	t.Helper()
	out := creativeJSON(t, raw)
	msg, _ := out["message"].(string)
	if data, ok := out["data"]; !ok || data != nil || msg == "" || out["code"] != code {
		t.Fatalf("expected Suno error %q", code)
	}
}
