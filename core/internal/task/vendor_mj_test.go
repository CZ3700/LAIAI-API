package task

import (
	"errors"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestE05MJReceiptBoundary(t *testing.T) {
	for _, id := range []string{"..", "a/b", "a?b", "a#b", "a%2fb", "a\\b"} {
		if _, err := (midjourneyTask{}).QueryRequest(t.Context(), &relay.Channel{BaseURL: "https://example.invalid"}, "test-marker", id); err == nil {
			t.Errorf("accepted non-scalar query path %q", id)
		}
	}
	for _, raw := range []string{
		`{"code":4,"result":"remote-1"}`,
		`{"code":24,"id":"remote-1"}`,
		`{"code":1,"result":"job","id":"another"}`,
		`{"code":1,"result":"../job"}`,
		`{"code":1,"result":"job","properties":{"status":"FAILURE"}}`,
		`{"code":1,"result":"job","status":"FAILURE"}`,
		`{"code":1,"result":"job","properties":{"status":"cancelled"}}`,
		`{"code":4,"properties":{"status":"SUCCESS"}}`,
	} {
		id, err := (midjourneyTask{}).ParseSubmit(fixtureResp(200, raw))
		if _, rejected := errors.AsType[*UpstreamRejectedError](err); rejected || id != "" || err == nil {
			t.Errorf("contradictory submit treated as definite %s", raw)
		}
	}
	for _, raw := range []string{`{"id":"job","taskId":"other","status":"SUCCESS"}`, `{"id":"job","status":"SUCCESS","failReason":"bad"}`} {
		if res, err := (midjourneyTask{}).ParseQueryFor(fixtureResp(200, raw), "job"); err == nil || res.Status != "" {
			t.Errorf("contradictory query trusted %s", raw)
		}
	}
}

func TestE05CreativeReceiptBoundary(t *testing.T) {
	for _, status := range []int{200, 400, 422} {
		for _, raw := range []string{`{"code":4,"description":"invalid"}`, `{"code":24}`} {
			_, err := (midjourneyTask{native: true}).ParseSubmit(fixtureResp(status, raw))
			if _, ok := errors.AsType[*UpstreamRejectedError](err); !ok {
				t.Errorf("missing MJ refusal status=%d %v", status, err)
			}
			_, err = parseMJUpload(fixtureResp(status, raw), 1)
			if _, ok := errors.AsType[*UpstreamRejectedError](err); !ok {
				t.Errorf("missing upload refusal status=%d %v", status, err)
			}
		}
	}
	for _, raw := range []string{
		`{"code":1,"id":"another","ID":"job","result":"job"}`,
		`{"code":4,"result":"job","RESULT":null}`,
		`{"code":1,"result":"job","properties":{"status":"FAILURE","Status":"SUCCESS"}}`,
	} {
		id, err := (midjourneyTask{native: true}).ParseSubmit(fixtureResp(200, raw))
		if _, rejected := errors.AsType[*UpstreamRejectedError](err); rejected || id != "" || err == nil {
			t.Errorf("ambiguous receipt accepted %s", raw)
		}
	}
	for _, raw := range []string{
		`{"code":"invalid_action","taskId":"job"}`,
		`{"code":"success","taskId":"another","data":"job"}`,
		`{"code":"success","id":"another","Id":"job","data":"job"}`,
	} {
		id, err := (sunoTask{}).ParseSubmit(fixtureResp(200, raw))
		if _, rejected := errors.AsType[*UpstreamRejectedError](err); rejected || id != "" || err == nil {
			t.Errorf("ambiguous receipt accepted %s", raw)
		}
	}
}

func TestE05MJButtons(t *testing.T) {
	task := &Task{TaskID: "public"}
	a := Artifact{MJButtons: []mjButton{
		{CustomID: "MJ::JOB::upsample::1::remote-1", Label: "U1"},
		{CustomID: "MJ::JOB::upsample::1::remote-2", Label: "U1"},
		{CustomID: "MJ::JOB::variation::3::remote-1", Label: "V3"},
		{CustomID: "MJ::JOB::upsample::5::remote-1"},
		{CustomID: "MJ::JOB::unknown::3::remote-1"},
	}}
	if buttons := mjPublicButtons(task, a); len(buttons) != 1 || buttons[0].CustomID != "MJ::JOB::variation::3::public" {
		t.Errorf("ambiguous offers %v", buttons)
	}
}
