package task

import (
	"errors"
	"testing"
)

// Synthetic records only. Addresses in these envelopes are never fetched.
func TestE05SunoReceiptIdentity(t *testing.T) {
	for _, raw := range []string{
		`{"code":"success","data":[{"task_id":"job","status":"SUCCESS","data":[{"id":"duplicate","text":"test-marker"},{"id":"duplicate","text":"test-marker"}]}]}`,
		`{"code":"failure","data":[{"task_id":"job","status":"SUCCESS"}]}`,
		`{"code":"success","task_id":"another","data":[{"task_id":"job","status":"SUCCESS"}]}`,
		`{"code":"success","data":[{"parent_id":"job","task_id":"another","status":"SUCCESS"}]}`,
		`{"code":"success","data":[{"task_id":"job","id":"another","status":"SUCCESS"}]}`,
		`{"code":"success","data":[{"task_id":"job","parentId":"another","status":"SUCCESS"}]}`,
		`{"code":"success","data":[{"task_id":"job","status":"SUCCESS","fail_reason":"not ready"}]}`,
		`{"code":"success","status":"FAILURE","data":{"task_id":"job","status":"SUCCESS"}}`,
		`{"code":"success","status":"SUCCESS","data":[{"task_id":"another","audio_url":"https://example.invalid/a"}]}`,
		`{"code":"success","data":[{"task_id":"job","status":"SUCCESS"},{"task_id":"job","status":"FAILURE"}]}`,
		`{"code":"success","data":[{"task_id":"job","status":"SUCCESS","data":[{"id":"one","audio_url":"https://example.invalid/a"},{"id":"one","audio_url":"https://example.invalid/b"}]}]}`,
	} {
		if result, err := parseTaskQuery(sunoTask{}, fixtureResp(200, raw), "job"); err == nil || result.Status != "" {
			t.Errorf("ambiguous item trusted %s", raw)
		}
	}
	for _, raw := range []string{
		`{"code":"invalid_action","message":"invalid","data":"job"}`,
		`{"code":"invalid_action","message":"invalid","task_id":"job"}`,
		`{"code":"invalid_action","message":"invalid","parent_id":"job"}`,
	} {
		id, err := (sunoTask{}).ParseSubmit(fixtureResp(200, raw))
		if _, rejected := errors.AsType[*UpstreamRejectedError](err); rejected || id != "" || err == nil {
			t.Errorf("conflicting acknowledgement treated as definite: %s", raw)
		}
	}
}

func TestM04SunoConfirmedCancellation(t *testing.T) {
	for _, state := range []string{"cancel", "CANCELED", "CANCELLED"} {
		raw := `{"data":[{"task_id":"job","status":"` + state + `","fail_reason":"cancel requested"}]}`
		result, err := parseTaskQuery(sunoTask{}, fixtureResp(200, raw), "job")
		if err != nil || result.Status != StatusFailed || result.normalized().Status != StatusCancelled {
			t.Fatalf("%s: %+v %v", state, result, err)
		}
	}
}
