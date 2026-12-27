package task

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestM02ContradictoryReceipts(t *testing.T) {
	const taskID = `{"id":"job"}`
	const invalid = `{"error":{"code":"InvalidParameter","message":"bad"}}`
	for _, tc := range []struct {
		name         string
		ad           Adaptor
		code         int
		header, body string
	}{
		{"ark_accepted", volcengineTask{}, 400, "true", invalid},
		{"ark_id", volcengineTask{}, 400, "", taskID},
		{"ark_conflict", volcengineTask{}, 400, "false,true", invalid},
		{"ark_duplicate", volcengineTask{}, 400, "false,false", invalid},
		{"ark_bad_header", volcengineTask{}, 400, "unknown", invalid},
		{"ark_unexpected_id", volcengineTask{}, 200, "false", taskID},
		{"ark_multiple_accepts", volcengineTask{}, 200, "true,true", taskID},
		{"ark_error_with_approval", volcengineTask{}, 503, "false", `{"accepted":true}`},
		{"ark_partial_error", volcengineTask{}, 200, "", `{"id":"job","error":{"code":"InvalidParameter"}}`},
		{"ali_error", aliTask{}, 400, "true", invalid},
		{"ali_envelope", aliTask{}, 200, "", `{"code":"InvalidParameter","output":{"task_id":"job","task_status":"PENDING"}}`},
		{"ali_output", aliTask{}, 400, "", `{"output":{"task_id":"job"}}`},
		{"suno_failure", sunoTask{}, 200, "", `{"code":"success","data":"job","status":"FAILURE"}`},
		{"suno_reason", sunoTask{}, 200, "", `{"code":"success","data":"job","fail_reason":"timeout"}`},
		{"suno_submitted", sunoTask{}, 200, "", `{"code":"invalid_action","status":"SUBMITTED"}`},
		{"mj_reason", midjourneyTask{}, 200, "", `{"code":1,"result":"job","failReason":"timeout"}`},
		{"mj_status", midjourneyTask{}, 200, "", `{"code":1,"result":"job","status":"SUBMITTED","properties":{"status":"FAILURE"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := fixtureResp(tc.code, tc.body)
			resp.Header = http.Header{}
			if tc.header != "" {
				resp.Header["X-Task-Accepted"] = strings.Split(tc.header, ",")
			}
			id, duplicate, err := parseCreateResponse(tc.ad, resp)
			if _, rejected := errors.AsType[*UpstreamRejectedError](err); err == nil || id != "" || rejected || duplicate || retryDeclined(resp, err) {
				t.Fatalf("expected unresolved receipt, id=%q err=%v", id, err)
			}
		})
	}
}
func TestM10CreativeQueryEvidence(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ad      Adaptor
		raw     string
		unknown bool
	}{
		{"mj_nested", midjourneyTask{}, `{"id":"job","status":"SUCCESS","properties":{"status":"FAILURE"},"imageUrl":"https://fixture.invalid/img"}`, false},
		{"mj_unknown", midjourneyTask{}, `{"id":"job","status":"OTHER"}`, true},
		{"suno_nested", sunoTask{}, `{"status":"SUCCESS","data":[{"status":"FAILURE","audio_url":"https://fixture.invalid/a"}]}`, false},
		{"suno_reason", sunoTask{}, `{"status":"SUCCESS","data":[{"fail_reason":"timeout","audio_url":"https://fixture.invalid/a"}]}`, false},
		{"suno_pending", sunoTask{}, `{"status":"SUCCESS","data":[{"status":"processing","audio_url":"https://fixture.invalid/a"}]}`, false},
		{"suno_unknown", sunoTask{}, `{"status":"OTHER","task_id":"job"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseTaskQuery(tc.ad, fixtureResp(200, tc.raw), "job")
			if tc.unknown {
				if err != nil || r.UnknownStatusHash == "" || r.Status != StatusRunning {
					t.Errorf("unbounded status: %+v %v", r, err)
				}
			} else if err == nil || r.Status != "" || len(r.Artifacts) > 0 {
				t.Errorf("trusted conflicting status: %+v %v", r, err)
			}
		})
	}
}

func TestM02DefinitiveReceiptControls(t *testing.T) {
	for _, tc := range []struct {
		status                    int
		signal, raw               string
		accepted, rejected, retry bool
	}{
		{200, "true", `{"id":"job"}`, true, false, false},
		{400, "false", `{"error":{"code":"InvalidParameter"}}`, false, true, false},
		{503, "false", `{"error":"not available"}`, false, false, true},
		{503, "false", `{"id":"job"}`, false, false, false},
		{503, "", `{"error":"unavailable"}`, false, false, false},
		{200, "false", `{}`, false, false, false},
	} {
		resp := fixtureResp(tc.status, tc.raw)
		if tc.signal != "" {
			resp.Header = http.Header{"X-Task-Accepted": {tc.signal}}
		}
		id, _, err := parseCreateResponse(volcengineTask{}, resp)
		_, rejected := errors.AsType[*UpstreamRejectedError](err)
		if (err == nil && id == "job") != tc.accepted || rejected != tc.rejected || retryDeclined(resp, err) != tc.retry {
			t.Errorf("HTTP=%d header=%s id=%q err=%v", tc.status, tc.signal, id, err)
		}
	}
}

func TestM02ViduRefusalEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, header, extra string
		rejected            bool
	}{
		{"failed with id", "", "", true},
		{"confirmed refusal", "false", "", true},
		{"opposite header", "true", "", false},
		{"opposite status", "", `,"status":"processing"`, false},
		{"opposite task status", "", `,"task_status":"processing"`, false},
		{"accepted", "", `,"accepted":true`, false},
		{"two ids", "", `,"id":"other"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := fixtureResp(200, `{"task_id":"job","state":"failed","err_code":"invalid_input"`+tc.extra+`}`)
			if tc.header != "" {
				resp.Header = http.Header{"X-Task-Accepted": []string{tc.header}}
			}
			id, duplicate, err := parseCreateResponse(viduTask{}, resp)
			_, rejected := errors.AsType[*UpstreamRejectedError](err)
			if err == nil || duplicate || rejected != tc.rejected || tc.rejected && id != "job" || !tc.rejected && id != "" || retryDeclined(resp, err) {
				t.Fatalf("id=%q rejection=%t err=%v", id, rejected, err)
			}
		})
	}
}
