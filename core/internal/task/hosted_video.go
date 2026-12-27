package task

import (
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func (s *Service) createHostedVideo(c *gin.Context, key *identity.APIKey, vendor string, req *createReq, parts []videoPart) {
	prompt, ok := req.Params["prompt"].(string)
	if !ok || req.nonstandardVideoFields || len(parts) == 0 && req.RawBody == nil || c.Request.URL.RawQuery != "" {
		taskErr(c, 400, "expected one video prompt")
		return
	}
	fields := maps.Clone(req.Params)
	delete(fields, "prompt")
	if len(parts) > 0 && !normalizeHostForm(fields) {
		taskErr(c, 400, "invalid video form field")
		return
	}
	in, err := hostedInput(vendor, req.Model, prompt, fields)
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	// Text-only forms are equivalent to JSON. A file always takes the
	// original upload path with the exact grant and every byte intact.
	file, seconds, size := false, false, false
	for i, p := range parts {
		if p.Filename != "" {
			if vendor != "sora" || p.Name != "input_reference" || file {
				s.writeSubmitError(c, errUnsupportedAction)
				return
			}
			file = true
		}
		switch p.Name {
		case "duration", "seconds":
			parts[i].Name = "seconds"
			seconds = true
		case "size":
			size = true
		}
	}
	if file {
		// Preserve uploaded bytes while forwarding the same effective
		// settings used by the hold, including explicit gateway defaults.
		if n, ok := hostedSeconds(in.Params["duration"]); !seconds && ok {
			parts = append(parts, videoPart{Name: "seconds", Data: []byte(strconv.Itoa(n))})
		}
		if v, ok := in.Params["size"].(string); !size && ok {
			parts = append(parts, videoPart{Name: "size", Data: []byte(v)})
		}
		in.parts = parts
	}
	t, err := s.submitHost(c, key, in, hostProjection{Vendor: vendor, Operation: "video"})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	if t != nil {
		s.writeHostedVideo(c, t)
	}
}

// Multipart has no scalar types. Only convert canonical wire spellings.
// The vendor input parser applies the same bounds as for a JSON request.
func normalizeHostForm(fields map[string]any) bool {
	for field, item := range fields {
		s, ok := item.(string)
		if !ok {
			return false
		}
		switch field {
		case "generate_audio", "watermark":
			if s != "true" && s != "false" {
				return false
			}
			fields[field] = s == "true"
		case "seed", "frames":
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil || strconv.FormatInt(n, 10) != s || n < -1 || n > 1<<32-1 {
				return false
			}
			fields[field] = float64(n)
		}
	}
	return true
}

func isHostedVideo(t *Task) bool {
	if t.WorkflowVersion != 2 {
		return false
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	return meta.InboundPath == "/v1/videos" && meta.Host != nil && meta.Host.Operation == "video"
}

func (s *Service) writeHostedVideo(c *gin.Context, t *Task) {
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
		if _, err := s.mediaResponseText(c.Request.Context(), t); err != nil {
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
	}
	status := http.StatusOK
	if t.WorkflowVersion == 2 && t.Phase == phaseConfirming {
		// Redact internal causes (including local rebinding) in this view.
		out["phase"], out["reason_code"] = phaseConfirming, "acceptance_unknown"
		// Omni has an existing HTTP 200 receipt contract even when a
		// contradictory create reply cannot establish the remote binding.
		if c.Request.Method == http.MethodPost && parseTaskRequestMeta(t.RequestMetaJSON).AdapterVersion != omniVideoVersion {
			status = http.StatusAccepted
		}
	}
	c.Header("Cache-Control", "private, no-store")
	relay.WriteMediaJSONStatus(c, status, out)
}

func hostedVideoLookup(c *gin.Context, t *Task) bool {
	return strings.TrimSuffix(c.Request.URL.Path, "/") == "/v1/videos/"+t.TaskID && isHostedVideo(t)
}
