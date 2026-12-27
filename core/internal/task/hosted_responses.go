package task

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

const mediaResponsePrefix = "resp_media_"

var mediaResponsePattern = regexp.MustCompile(`^resp_media_[0-7][0-9a-hjkmnp-tv-z]{25}$`)

func mediaResponseID(t *Task) string {
	return mediaResponsePrefix + strings.TrimPrefix(t.TaskID, "tsk_")
}

func mediaResponseInput(raw []byte, model, vendor string) (SubmitInput, hostProjection, error) {
	var empty SubmitInput
	h := hostProjection{Vendor: vendor, Operation: "responses"}
	body, err := decodeTaskMap(raw, true)
	if err != nil || body["model"] != model {
		return empty, h, errUnsupportedAction
	}
	for _, field := range []string{"stream", "background", "store"} {
		if v, ok := body[field]; ok {
			flag, valid := v.(bool)
			if !valid || field == "store" && !flag {
				return empty, h, unsupportedField(field)
			}
			switch field {
			case "stream":
				h.Stream = flag
			case "background":
				h.Background = flag
			}
			delete(body, field)
		}
	}
	// A detached background job cannot promise a live push channel.
	if h.Stream && h.Background {
		return empty, h, unsupportedField("background")
	}
	prompt, ok := mediaPrompt(body["input"])
	if !ok {
		return empty, h, unsupportedField("input")
	}
	delete(body, "model")
	delete(body, "input")
	in, err := hostedInput(vendor, model, prompt, body)
	return in, h, err
}

func (s *Service) CreateMediaResponse(c *gin.Context, key *identity.APIKey, model string, raw []byte, budget relay.MediaDeadlines) (func(), bool) {
	in, host, err := mediaResponseInput(raw, model, s.MediaHosts.vendor(model, "responses"))
	if err != nil {
		taskErr(c, 400, "unsupported media response input")
		return nil, false
	}
	// Only the initial POST waits on this receipt deadline. The worker
	// owns any durable intent and has independent polling deadlines.
	if host.Stream {
		original := c.Request
		ctx, cancel := context.WithDeadline(original.Context(), budget.First)
		defer cancel()
		c.Request = original.WithContext(ctx)
		defer func() { c.Request = original }()
	}
	t, err := s.submitHost(c, key, in, host)
	if err != nil {
		if errors.Is(c.Request.Context().Err(), context.DeadlineExceeded) && !errors.Is(err, errHostRejected) {
			taskErr(c, 504, "media submission timed out")
		} else {
			s.writeSubmitError(c, err)
		}
		return nil, errors.Is(err, errHostRejected)
	}
	if t == nil {
		return nil, false // gate already wrote the exact rejection
	}
	c.Header("X-LAIAI-Response-Id", mediaResponseID(t))
	if t.pendingReceipt() {
		c.Header("Retry-After", "5")
	}
	if host.Stream && !time.Now().Before(budget.First) {
		taskErr(c, 504, "media receipt timed out")
		return nil, true
	}
	return func() { s.deliverMediaResponse(c, key, t, host, budget) }, true
}

// Only a local row with the original Responses projection may be read. A
// guessed video task ID, even an owned one, is not a response binding.
func (s *Service) LookupMediaResponse(c *gin.Context, key *identity.APIKey, id string) bool {
	if !mediaResponsePattern.MatchString(id) {
		return false
	}
	t, err := s.getForKey(c.Request.Context(), key, "tsk_"+strings.TrimPrefix(id, mediaResponsePrefix), false)
	if err != nil {
		taskLookupError(c, err)
		return true
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	if t.WorkflowVersion != 2 || meta.Host == nil || meta.Host.Operation != "responses" || meta.InboundPath != "/v1/responses" {
		taskLookupError(c, gorm.ErrRecordNotFound)
		return true
	}
	if c.Request.Method != http.MethodGet {
		taskErr(c, 422, "media cancellation requires a supported task operation")
		return true
	}
	if t.pendingReceipt() {
		c.Header("Retry-After", "5")
	}
	view, err := s.mediaResponseView(c.Request.Context(), t, *meta.Host)
	if err != nil {
		denyUnavailable(c)
		return true
	}
	relay.WriteMediaJSON(c, view)
	return true
}

// Return only same-gateway paths or an explicitly authorized text artifact.
// A stale result URL in the legacy task row can never satisfy this check.
func (s *Service) mediaResponseText(ctx context.Context, t *Task) (string, error) {
	if t.WorkflowVersion != 2 || t.hideArtifacts || len(t.Artifacts) == 0 {
		return "", errUnavailable
	}
	var results []string
	for _, v := range t.Artifacts {
		if v.PrimaryOrdinal != 0 {
			continue
		}
		if v.Ordinal < 1 || v.ExpiresAt != nil && !v.ExpiresAt.After(s.Now()) {
			return "", errUnavailable
		}
		_, a, err := s.loadArtifact(ctx, t, v.Ordinal)
		if err != nil || a.Kind != v.Kind || a.PrimaryOrdinal != 0 {
			return "", errUnavailable
		}
		switch a.Kind {
		case "text":
			if strings.TrimSpace(a.Text) == "" {
				return "", errUnavailable
			}
			results = append(results, a.Text)
		case "video", "audio", "image":
			if a.URL == "" && a.Ref == "" {
				return "", errUnavailable
			}
			results = append(results, artifactPath(t.TaskID, v.Ordinal))
		default:
			return "", errUnavailable
		}
	}
	if len(results) == 0 {
		return "", errUnavailable
	}
	return strings.Join(results, "\n"), nil
}

func baseMediaResponse(t *Task, h hostProjection) gin.H {
	metadata := gin.H{"vendor": h.Vendor}
	switch h.Vendor {
	case "alibaba":
		metadata["vendor"] = "ali"
	case "google":
		metadata["vendor"] = "gemini"
	case "vertex-ai":
		metadata["vendor"] = "vertex"
		metadata["artifact_mode"] = "native_videos"
	}
	return gin.H{
		"id": mediaResponseID(t), "object": "response", "created_at": t.SubmittedAt.Unix(),
		"status": "in_progress", "model": t.Model, "background": h.Background,
		"metadata": metadata, "output": []gin.H{}, "error": nil, "incomplete_details": nil, "usage": nil,
	}
}

func (s *Service) mediaResponseView(ctx context.Context, t *Task, h hostProjection) (gin.H, error) {
	out := baseMediaResponse(t, h)
	switch t.Status {
	case StatusQueued:
		if !t.pendingReceipt() {
			out["status"] = "queued"
		}
	case StatusRunning:
	case StatusFailed:
		out["status"] = "failed"
		out["error"] = gin.H{"code": "media_generation_failed", "message": "media generation failed"}
	case StatusCancelled:
		out["status"] = "cancelled"
	case StatusSucceeded:
		text, err := s.mediaResponseText(ctx, t)
		if err != nil {
			return nil, err
		}
		out["status"] = "completed"
		out["output"] = []gin.H{mediaMessage(t, "completed", []gin.H{mediaText(text)})}
		if t.FinishedAt != nil {
			out["completed_at"] = t.FinishedAt.Unix()
		}
	default:
		return nil, errUnavailable
	}
	return out, nil
}

func mediaMessage(t *Task, status string, content []gin.H) gin.H {
	return gin.H{"type": "message", "id": "msg_" + mediaResponseID(t), "role": "assistant", "status": status, "content": content}
}

func mediaText(text string) gin.H {
	return gin.H{"type": "output_text", "text": text, "annotations": []any{}, "logprobs": []any{}}
}

func (s *Service) deliverMediaResponse(c *gin.Context, key *identity.APIKey, t *Task, h hostProjection, budget relay.MediaDeadlines) {
	end := time.Now().Add(10 * time.Minute)
	beat := 15 * time.Second
	if h.Stream {
		end, beat = budget.End, budget.Heartbeat
	}
	ctx, cancel := context.WithDeadline(c.Request.Context(), end)
	defer cancel()
	events := hostStream{c: c}
	if h.Stream && !events.start(t, h) {
		return
	}
	if !h.Background && (t.Status == StatusQueued || t.Status == StatusRunning) {
		waited, err := s.awaitMedia(ctx, c, key, t, h, beat)
		if err != nil {
			if c.Request.Context().Err() != nil {
				return
			}
			code, reason := 503, "media result unavailable"
			if errors.Is(err, context.DeadlineExceeded) {
				code, reason = 504, "media generation still pending"
			}
			if errors.Is(err, gorm.ErrRecordNotFound) {
				code, reason = 404, "response not found"
			}
			if h.Stream {
				events.stop(t, h, reason)
			} else {
				taskErr(c, code, reason)
			}
			return
		}
		t = waited
	}
	view, err := s.mediaResponseView(ctx, t, h)
	if err != nil {
		if h.Stream {
			events.stop(t, h, "media result unavailable")
		} else {
			denyUnavailable(c)
		}
		return
	}
	if h.Stream {
		events.finish(t, view)
		return
	}
	relay.WriteMediaJSON(c, view)
}

// The worker remains the sole poll owner. This waiter never contacts a
// vendor, runs a worker, changes a lease or initiates a second submission.
func (s *Service) awaitMedia(ctx context.Context, c *gin.Context, original *identity.APIKey, t *Task, h hostProjection, beat time.Duration) (*Task, error) {
	tick := time.NewTimer(min(200*time.Millisecond, beat))
	defer tick.Stop()
	nextBeat := time.Now().Add(beat)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
		// A pending wait needs only the indexed task status. Before sending
		// a heartbeat or an output, verify the current identity and grants.
		var state struct{ Status string }
		err := s.DB.WithContext(ctx).Model(&Task{}).Select("status").
			Where("task_id=? AND org_id=? AND api_key_id=? AND model=? AND workflow_version=2", t.TaskID, original.OrgID, original.ID, t.Model).
			Take(&state).Error
		if err != nil {
			return nil, err
		}
		terminal := state.Status != StatusQueued && state.Status != StatusRunning
		if terminal || time.Now().After(nextBeat) {
			key, err := identity.VerifyKey(s.DB.WithContext(ctx), relay.ExtractAPIKey(c), s.Now())
			if err != nil && !errors.Is(err, identity.ErrKeyInvalid) && !errors.Is(err, identity.ErrKeyExpired) && !errors.Is(err, identity.ErrKeyRevoked) && !errors.Is(err, identity.ErrNotActiveMember) {
				return nil, err
			}
			if err != nil || key.ID != original.ID || key.OrgID != original.OrgID || !key.AllowsIP(c.ClientIP()) || !key.AllowsModel(t.Model) {
				return nil, gorm.ErrRecordNotFound
			}
			if terminal {
				return s.getForKey(ctx, key, t.TaskID, false)
			}
			if h.Stream && !relay.WriteHostedFrame(c, []byte(": pending\n\n")) {
				return nil, context.Canceled
			}
			nextBeat = time.Now().Add(beat)
		}
		tick.Reset(min(time.Second, time.Until(nextBeat)))
	}
}
