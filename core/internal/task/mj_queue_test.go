package task

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestMJQueueReply(t *testing.T) {
	for _, native := range []bool{false, true} {
		ad := midjourneyTask{native: native}
		for _, item := range []struct {
			body     string
			accepted string
			definite bool
		}{
			{`{"code":23}`, "", true},
			{`{"code":23,"description":"private-marker","result":"","properties":{"discordInstanceId":"fixture"}}`, "false", true},
			{`{"code":23}`, "true", false},
			{`{"code":23}`, "unknown", false},
			{`{"code":23,"result":"11223344"}`, "", false},
			{`{"code":23,"taskId":"11223344"}`, "", false},
			{`{"code":23,"properties":{"id":"11223344"}}`, "", false},
			{`{"code":23,"status":"SUBMITTED"}`, "", false},
			{`{"code":23,"properties":{"status":"IN_PROGRESS"}}`, "", false},
			{`{"code":23,"data":{"task_id":"unseen"}}`, "", false},
			{`{"code":23,"accepted":true}`, "", false},
			{`{"code":23,"Accepted":true}`, "", false},
			{`{"code":23,"Code":23}`, "", false},
			{`{"code":23,"result":null,"result":"id"}`, "", false},
			{`{"code":23,"properties":{"discordInstanceId":{"taskId":"other"}}}`, "", false},
			{`{"code":23}{}`, "", false},
		} {
			resp := fixtureResp(200, item.body)
			resp.Header = make(http.Header)
			if item.accepted != "" {
				resp.Header.Set("X-Task-Accepted", item.accepted)
			}
			id, dup, err := parseCreateResponse(ad, resp)
			rejection, ok := errors.AsType[*UpstreamRejectedError](err)
			if err == nil || ok != item.definite || id != "" || dup || retryDeclined(resp, err) ||
				ok && (rejection.StatusCode != 429 || strings.Contains(rejection.Message, "private-marker")) {
				t.Errorf("native=%v %s accepted=%s rejected=%v err=%v", native, item.body, item.accepted, ok, err)
			}
		}
		for _, status := range []int{400, 422, 503} {
			resp := fixtureResp(status, `{"code":23}`)
			_, _, err := parseCreateResponse(ad, resp)
			if _, ok := errors.AsType[*UpstreamRejectedError](err); ok || err == nil || retryDeclined(resp, err) {
				t.Errorf("unexpected refusal HTTP %d", status)
			}
		}
	}
}
