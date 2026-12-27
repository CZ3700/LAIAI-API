package task

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func (t *Task) isMJUpload() bool {
	return t.WorkflowVersion == 2 && t.Provider == "midjourney" && t.Model == "mj_upload" && t.Action == "upload-discord-images"
}

// An upload returns one URL per input in the same POST. Do not invent an
// upstream ID, retry the upload or declare a partial result successful.
func parseMJUpload(resp *http.Response, count int) (QueryResult, error) {
	raw, _, err := readTaskReceipt(resp, 64<<10)
	if err != nil || resp.StatusCode != 200 {
		return QueryResult{}, errUnavailable
	}
	var ack mjSubmitResp
	if json.Unmarshal(raw, &ack) != nil {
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
	if ack.Code != 1 || ack.Properties.Status == "FAILURE" || ack.Properties.Status == "CANCEL" || json.Unmarshal(ack.Result, &refs) != nil || len(refs) != count {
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

func (s *Service) finishMJUpload(slot *dispatchSlot, t *Task, resp *http.Response, count int) (*Task, error) {
	result, err := parseMJUpload(resp, count)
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
		s.settleSuccess(t, result)
		if t.transitionErr == nil && t.Status == StatusSucceeded {
			return s.readSubmission(ctx, t.run)
		}
	}
	return s.unconfirmed(t, "acceptance_unknown", "")
}

// Check the response before writing a successful status or any bytes. The
// same ceiling applies to the original image URL and the artifact endpoint.
func boundedMJImage(c *gin.Context, resp *http.Response) bool {
	if resp.StatusCode != 200 && resp.StatusCode != 206 {
		return true
	}
	const limit int64 = 16 << 20
	if resp.ContentLength > limit {
		taskErr(c, 502, "image too large")
		return false
	}
	if resp.StatusCode == 206 {
		_, full, ok := strings.Cut(resp.Header.Get("Content-Range"), "/")
		n, err := strconv.ParseInt(full, 10, 64)
		if !ok || err != nil || n < 1 || n > limit {
			taskErr(c, 502, "invalid image size")
			return false
		}
	}
	if c.Request.Method == http.MethodHead || resp.ContentLength >= 0 {
		return true
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		taskErr(c, 502, "invalid image size")
		return false
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return true
}
