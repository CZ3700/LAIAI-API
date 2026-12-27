package task

import (
	"maps"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
)

func (s *Service) createHostedVideo(c *gin.Context, key *identity.APIKey, vendor string, req *createReq, parts []videoPart) {
	prompt, ok := req.Params["prompt"].(string)
	if !ok || len(parts) == 0 && req.RawBody == nil || c.Request.URL.RawQuery != "" {
		taskErr(c, 400, "expected one video prompt")
		return
	}
	fields := maps.Clone(req.Params)
	delete(fields, "prompt")
	in, err := hostedInput(vendor, req.Model, prompt, fields)
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	// Text-only forms are equivalent to JSON. A file always takes the
	// original upload path with the exact grant and every byte intact.
	for _, p := range parts {
		if p.Filename != "" {
			if vendor != "sora" {
				s.writeSubmitError(c, errUnsupportedAction)
				return
			}
			in.parts = parts
			break
		}
	}
	t, err := s.submitHost(c, key, in, hostProjection{Vendor: vendor, Operation: "video"})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	if t != nil {
		writeHostedVideo(c, t)
	}
}

func isHostedVideo(t *Task) bool {
	if t.WorkflowVersion != 2 {
		return false
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	return meta.InboundPath == "/v1/videos" && meta.Host != nil && meta.Host.Operation == "video"
}

func writeHostedVideo(c *gin.Context, t *Task) {
	out := gin.H{"id": t.TaskID, "object": "video", "model": t.Model, "progress": min(99, max(0, t.Progress)), "created_at": t.SubmittedAt.Unix()}
	switch t.Status {
	case StatusQueued:
		out["status"] = "queued"
	case StatusRunning:
		out["status"] = "in_progress"
	case StatusCancelled:
		out["status"] = "cancelled"
	case StatusFailed:
		out["status"] = "failed"
		out["error"] = gin.H{"code": "generation_failed", "message": "video generation failed"}
	case StatusSucceeded:
		found := false
		for _, v := range t.Artifacts {
			if v.PrimaryOrdinal == 0 && v.Kind == "video" && v.Ordinal > 0 {
				found = true
				break
			}
		}
		if !found || t.FinishedAt == nil {
			denyUnavailable(c)
			return
		}
		out["status"], out["progress"], out["completed_at"] = "completed", 100, t.FinishedAt.Unix()
		out["result_url"] = "/v1/videos/" + t.TaskID + "/content"
	default:
		denyUnavailable(c)
		return
	}
	if t.pendingReceipt() {
		c.Header("Retry-After", "5")
		out["phase"] = t.Phase
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(200, out)
}

func hostedVideoLookup(c *gin.Context, t *Task) bool {
	return strings.TrimSuffix(c.Request.URL.Path, "/") == "/v1/videos/"+t.TaskID && isHostedVideo(t)
}
