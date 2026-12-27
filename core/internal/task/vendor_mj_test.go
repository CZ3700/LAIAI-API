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
