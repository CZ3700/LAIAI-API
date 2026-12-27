package task

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

func (t *Task) isMJUpload() bool {
	return t.WorkflowVersion == 2 && t.Provider == "midjourney" && t.Model == "mj_upload" && t.Action == "upload-discord-images"
}

// An upload returns one URL per input in the same POST. Do not invent an
// upstream ID, retry the upload or declare a partial result successful.
func parseMJUpload(resp *http.Response, count int) (QueryResult, error) {
	raw, err := readCreativeReceipt(resp, 64<<10)
	if err != nil || (resp.StatusCode != 200 && resp.StatusCode != 400 && resp.StatusCode != 422) {
		return QueryResult{}, errUnavailable
	}
	var ack mjSubmitResp
	if json.Unmarshal(raw, &ack) != nil || !ack.consistentStatus() {
		return QueryResult{}, errUnavailable
	}
	if id, alias, ok := ack.resolve(""); !ok || id != "" || alias != "" {
		return QueryResult{}, errRemoteConflict
	}
	if ack.Code == 4 || ack.Code == 24 {
		if id, ok := providerScalarID(ack.Result); ok && id == "" {
			return QueryResult{}, &UpstreamRejectedError{StatusCode: 400, Message: "invalid upload"}
		}
	}
	var refs []string
	if resp.StatusCode != 200 || ack.Code != 1 || json.Unmarshal(ack.Result, &refs) != nil || len(refs) != count {
		return QueryResult{}, errUnavailable
	}
	result := QueryResult{Status: StatusSucceeded}
	for _, ref := range refs {
		if result.addArtifact("image", ref, nil) == nil {
			return QueryResult{}, errUnavailable
		}
	}
	return result, nil
}

func (s *Service) finishMJUpload(slot *dispatchSlot, t *Task, resp *http.Response, count int, dispatchID string) (*Task, error) {
	result, err := parseMJUpload(resp, count)
	if !consistentCreateHeader(resp, err) {
		err = errReceiptConflict
	}
	t.run.observation.closeReceipt(resp)
	slot.outcome(resp, err)
	if rejected, ok := errors.AsType[*UpstreamRejectedError](err); ok {
		return nil, s.rejectSubmit(t, "", rejected)
	}
	// The caller may have disconnected after the provider answered. Finish
	// the fenced settlement independently, as for asynchronous receipts.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err == nil && t.isMJUpload() && s.prepareArtifacts(ctx, t, &result) {
		result.uploadDispatchID = dispatchID
		s.settleSuccess(t, result)
		if t.transitionErr == nil && t.Status == StatusSucceeded {
			return s.readSubmission(ctx, t.run)
		}
	}
	return s.unconfirmed(t, "acceptance_unknown", "")
}
