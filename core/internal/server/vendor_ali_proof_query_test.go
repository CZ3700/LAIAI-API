package server

import (
	"encoding/json"
	"fmt"
	"testing"
)

func checkAliProofResult(t *testing.T, raw []byte, op aliProofOp, id string, failed bool) {
	t.Helper()
	var receipt struct {
		Phase  string
		Output json.RawMessage
		Usage  struct {
			Images  int `json:"image_count"`
			Seconds int `json:"video_duration"`
		}
	}
	if json.Unmarshal(raw, &receipt) != nil || receipt.Phase != "terminal" {
		t.Fatalf("%s missing terminal phase", op.path)
	}
	if failed {
		got, out := aliOutput(t, raw, "FAILED")
		if got != id || out["code"] != "TaskFailed" || out["message"] != "DashScope task failed" ||
			out["results"] != nil || out["choices"] != nil || out["video_url"] != nil {
			t.Fatalf("%s invalid public error or stale delivery", op.path)
		}
		return
	}
	got, out := aliOutput(t, raw, "SUCCEEDED")
	base := "/v1/tasks/" + id + "/artifacts/"
	first, second := base+"1/content", base+"2/content"
	if op.kind == "image" {
		// Verify the filtered slot and the exact order of the returned links.
		// Seeing both artifact numbers in a response does not prove the order.
		items := fmt.Sprintf(`"results":[{"url":%q},{"code":"ImageFailed"},{"url":%q}]`, first, second)
		if op.upstream == aliImage {
			items = fmt.Sprintf(`"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":[{"text":"Step 1"},{"image":%q},{"text":"Step 2"},{"image":%q}]}}]`, first, second)
		}
		expected := fmt.Sprintf(`{"task_id":%q,"task_status":"SUCCEEDED",%s}`, id, items)
		if got != id || receipt.Usage.Images != 2 || !aliWireMatch(string(receipt.Output), expected) {
			t.Fatalf("%s wrong image count, order or filtered slot", op.path)
		}
		return
	}
	if got != id || out["video_url"] != first || out["actual_duration_ms"] != float64(8000) || receipt.Usage.Seconds != 8 {
		t.Fatalf("%s incorrect video receipt", op.path)
	}
}

func (m *aliProof) download(t *testing.T, job aliJob) {
	t.Helper()
	typ := "image/png"
	if job.op.kind == "video" {
		typ = "video/mp4"
	}
	for n := 1; n <= job.op.artifacts; n++ {
		path := fmt.Sprintf("/v1/tasks/%s/artifacts/%d/content", job.id, n)
		aliProofError(t, m.request(t, path, m.alternate, "", "", 404), "task not found")
		marker := fmt.Sprintf("fixture-%d", n)
		m.origin.next.Store(&aliExchange{target: fmt.Sprintf("/file/%s/%d?sig=private-download", job.remote, n),
			status: 200, mediaType: typ, reply: marker})
		if string(m.request(t, path, m.key, "", "", 200)) != marker {
			t.Fatalf("%s incorrect artifact %d", job.op.path, n)
		}
	}
}

// Each GET sample checks all six POST dialects. No public task query may
// contact the provider, including a request using a real upstream task ID.
func (m *aliProof) queries(t *testing.T, prefix string, jobs []aliJob) {
	t.Helper()
	path := prefix + aliQuery
	read := func(id, key string, code int) []byte {
		t.Helper()
		return m.request(t, path+id, key, "", "", code)
	}
	query := func(outcome string, code int, result string, check func(aliJob)) {
		t.Helper()
		m.sample(t, aliSample{"GET", path + ":task_id", outcome, code, result, aliEffects{}}, func() {
			for _, job := range jobs {
				check(job)
			}
		})
	}
	query("success", 200, "stored_SUCCEEDED", func(job aliJob) {
		checkAliProofResult(t, read(job.id, m.key, 200), job.op, job.id, false)
	})
	query("unauthorized", 401, "missing_key", func(job aliJob) {
		aliProofError(t, read(job.id, "", 401), "missing api key")
		for _, key := range []string{m.alternate, m.foreign} {
			for _, id := range []string{job.id, job.failed} {
				aliProofError(t, read(id, key, 404), "task not found")
			}
		}
	})
	query("unsupported", 404, "remote_id_hidden", func(job aliJob) {
		aliProofError(t, read(job.remote, m.key, 404), "task not found")
	})
	query("upstream_failure", 200, "stored_FAILED", func(job aliJob) {
		checkAliProofResult(t, read(job.failed, m.key, 200), job.op, job.failed, true)
	})
}
