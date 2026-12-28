package server

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

type proofVideoJobs struct {
	op              proofVideoOp
	success, failed string
}

func (op proofVideoOp) lookup(path, id string) (string, string, string) {
	switch {
	case strings.HasSuffix(path, "/tasks"):
		return "GET", path + "?task_ids=" + id, ""
	case strings.HasSuffix(path, "/files/retrieve"):
		return "GET", path + "?file_id=" + id, ""
	case strings.HasSuffix(path, "/v1/query/video_generation"):
		return "GET", path + "?task_id=" + id, ""
	case strings.HasSuffix(path, jimengQuery):
		return "POST", path, fmt.Sprintf(`{"req_key":%q,"task_id":%q}`, op.model, id)
	default:
		return "GET", strings.NewReplacer(":task_id", id, ":request_id", id).Replace(path), ""
	}
}

func (m *proofVideoMatrix) queries(t *testing.T, pair proofVideoJobs, path, other string) {
	t.Helper()
	op := pair.op
	method, _, _ := op.lookup(path, pair.success)
	check := func(key, id string, status int, reason string) {
		t.Helper()
		_, target, input := op.lookup(path, id)
		proofVideoError(t, m.json(t, method, target, key, input, "", status), "task", reason)
	}
	before := m.effects(t)
	check("", pair.success, 401, "missing api key")
	check(m.otherKey, pair.success, 404, "task not found")
	check(m.foreign, pair.success, 404, "task not found")
	m.record(t, before, proofVideoRow{method, path, "unauthorized", 401, "missing_key", proofVideoEffects{}})

	before = m.effects(t)
	reason := "wrong_provider"
	// Original generic views can render a different provider's task. Their
	// negative contract is that a real upstream ID cannot replace the platform ID.
	if path == op.query && (op.provider == "volcengine" || op.provider == "minimax_video" || op.provider == "vidu" || op.provider == "xai_video") {
		if err := m.peer.Raw("SELECT upstream_task_id FROM tasks WHERE task_id=? AND org_id=?", pair.success, m.org).Scan(&other).Error; err != nil || !strings.HasPrefix(other, "private-") {
			t.Fatalf("missing original upstream binding for %s: %v", path, err)
		}
		reason = "remote_id_unsupported"
	}
	check(m.key, other, 404, "task not found")
	m.record(t, before, proofVideoRow{method, path, "unsupported", 404, reason, proofVideoEffects{}})

	file := strings.HasSuffix(path, "/files/retrieve")
	before = m.effects(t)
	result := "stored_success"
	if file {
		result = "stored_file"
	}
	m.result(t, op, path, pair.success, false)
	m.record(t, before, proofVideoRow{method, path, "success", 200, result, proofVideoEffects{}})

	before = m.effects(t)
	status, result := 200, "stored_failure"
	if file {
		status, result = 404, "stored_failure_no_file"
		check(m.key, pair.failed, status, "file not found")
	} else {
		m.result(t, op, path, pair.failed, true)
	}
	m.record(t, before, proofVideoRow{method, path, "upstream_failure", status, result, proofVideoEffects{}})
}

func (m *proofVideoMatrix) result(t *testing.T, op proofVideoOp, path, id string, failed bool) {
	t.Helper()
	method, target, input := op.lookup(path, id)
	raw := m.json(t, method, target, m.key, input, "", 200)
	out := creativeJSON(t, raw)
	if failed && strings.Contains(string(raw), "/artifacts/") {
		t.Fatalf("failed %s returned an artifact", path)
	}
	url := func(n int) string { return fmt.Sprintf("/v1/tasks/%s/artifacts/%d/content", id, n) }
	field := func(v any, k string) any { obj, _ := v.(map[string]any); return obj[k] }
	item := func(v any, n int) any {
		rows, _ := v.([]any)
		if len(rows) > n {
			return rows[n]
		}
		return nil
	}
	count := func(v any, n int) bool { rows, ok := v.([]any); return ok && len(rows) == n }
	state := func(success, failure string) string {
		if failed {
			return failure
		}
		return success
	}
	data, content := out["data"], out["content"]
	var ok bool
	switch op.provider {
	case "volcengine":
		ok = out["id"] == id && out["model"] == op.model && out["status"] == state("succeeded", "failed") &&
			(failed && content == nil && field(out["error"], "code") == "TaskFailed" ||
				!failed && field(content, "video_url") == url(1) && field(content, "last_frame_url") == url(2))
	case "hailuo":
		ok = field(out["base_resp"], "status_code") == float64(0)
		if strings.HasSuffix(path, "/files/retrieve") {
			ok = ok && field(out["file"], "file_id") == id && field(out["file"], "download_url") == url(1)
		} else {
			ok = ok && out["task_id"] == id && out["status"] == state("Success", "Fail") &&
				(failed && out["file_id"] == nil || !failed && out["file_id"] == id)
		}
	case "minimax_video":
		job := out["task"]
		ok = field(out["base_resp"], "status_code") == float64(0) && field(job, "id") == id && field(job, "status") == state("succeeded", "failed") &&
			(failed && field(job, "content") == nil && field(field(job, "error"), "code") == "1026" ||
				!failed && field(field(job, "content"), "url") == url(1))
	case "jimeng_gateway":
		ok = out["request_id"] == id && field(data, "task_id") == id && field(data, "status") == state("done", "failed") &&
			(failed && out["code"] == float64(50500) && field(data, "video_url") == nil || !failed && out["code"] == float64(10000) && field(data, "video_url") == url(1))
	case "kling":
		videos := field(field(data, "task_result"), "videos")
		ok = out["code"] == float64(0) && out["request_id"] == id && field(data, "task_id") == id && field(data, "task_status") == state("succeed", "failed") &&
			(failed && videos == nil || !failed && count(videos, 1) && field(item(videos, 0), "url") == url(1))
	case "kling_video":
		task := item(data, 0)
		outputs := field(task, "outputs")
		ok = out["code"] == float64(0) && out["request_id"] == id && count(data, 1) && reflect.DeepEqual(data, out["tasks"]) &&
			field(task, "task_id") == id && field(task, "status") == state("succeeded", "failed") &&
			(failed && outputs == nil || !failed && count(outputs, 2) && field(item(outputs, 0), "url") == url(1) && field(item(outputs, 1), "url") == url(2))
	case "vidu":
		results := out["creations"]
		ok = out["id"] == id && out["type"] == op.action && out["state"] == state("success", "failed") &&
			(failed && count(results, 0) && out["err_code"] == "1000" ||
				!failed && count(results, 2) && field(item(results, 0), "url") == url(1) && field(item(results, 1), "url") == url(2) &&
					field(item(results, 0), "cover_url") == url(3) && field(item(results, 1), "last_frame_url") == url(4))
	case "xai_video":
		video := out["video"]
		ok = out["status"] == state("done", "failed") && (failed && video == nil && field(out["error"], "code") == "generation_failed" ||
			!failed && out["model"] == op.model && field(video, "url") == url(1) && field(video, "duration") == 5.5 && field(video, "respect_moderation") == true)
	}
	if !ok {
		t.Fatalf("incorrect client-visible result for %s via %s failed=%t", op.create, path, failed)
	}
}
