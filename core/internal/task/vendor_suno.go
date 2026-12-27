package task

// Native task envelopes follow the SunoAPI plugin contract at 0143253.
// The provider secret, clip IDs and signed URLs never enter these views.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

func sunoError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"code": code, "message": message, "data": nil})
}

func sunoSubmitError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, relay.ErrModelNotPriced), errors.Is(err, relay.ErrNoChannel), errors.Is(err, ErrNoTaskAdaptor), errors.Is(err, errUnsupportedAction):
		sunoError(c, 400, "model_unavailable", "model not available")
	case errors.Is(err, errIdempotencyConflict), errors.Is(err, errRemoteConflict):
		sunoError(c, 409, "conflict", "task identity conflict")
	case errors.Is(err, errIdempotencyDisabled):
		sunoError(c, 422, "idempotency_disabled", errIdempotencyDisabled.Error())
	case errors.Is(err, errCreateWindow), errors.Is(err, ErrConcurrencyLimit):
		c.Header("Retry-After", "10")
		sunoError(c, 429, "busy", "retry later")
	case errors.Is(err, ErrKeyQuotaExceeded), errors.Is(err, ledger.ErrInsufficientBalance):
		sunoError(c, 402, "quota_exceeded", "insufficient quota or balance")
	case errors.Is(err, errUnavailable), errors.Is(err, errStaleRun):
		sunoError(c, 503, "unavailable", "retry later")
	default:
		if _, ok := errors.AsType[*UpstreamRejectedError](err); ok {
			sunoError(c, 400, "invalid_request", "task parameters rejected")
			return
		}
		sunoError(c, 502, "upstream_error", "task submit failed")
	}
}

func decodeSuno(action string, params map[string]any) (SubmitInput, bool) {
	action = strings.ToUpper(action)
	fields := "prompt make_instrumental"
	switch action {
	case "MUSIC":
		fields += " gpt_description_prompt tags negative_tags title mv"
		if strField(params, "prompt") == "" && strField(params, "gpt_description_prompt") == "" {
			return SubmitInput{}, false
		}
		if params["mv"] == "" {
			delete(params, "mv")
		}
	case "LYRICS":
		if strField(params, "prompt") == "" {
			return SubmitInput{}, false
		}
	default:
		return SubmitInput{}, false
	}
	if validateVendorFields(params, fields) != nil {
		return SubmitInput{}, false
	}
	for name, v := range params {
		if name == "make_instrumental" {
			if _, ok := v.(bool); !ok {
				return SubmitInput{}, false
			}
		} else if _, ok := v.(string); !ok {
			return SubmitInput{}, false
		}
	}
	if params["make_instrumental"] == nil {
		params["make_instrumental"] = false
	}
	return SubmitInput{Action: action, Model: "suno_" + strings.ToLower(action), Params: params, creativeVersion: "sunoapi-v1"}, true
}

func sunoBody(c *gin.Context) map[string]any {
	raw, err := readJSONBodyMap(c)
	if err != nil {
		if _, large := errors.AsType[*http.MaxBytesError](err); large {
			sunoError(c, 413, "too_large", "request body too large")
			return nil
		}
		sunoError(c, 400, "invalid_request", "invalid JSON request")
		return nil
	}
	return raw
}

func (s *Service) HandleSunoSubmit(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	raw := sunoBody(c)
	if raw == nil {
		return
	}
	in, valid := decodeSuno(c.Param("action"), raw)
	if !valid {
		sunoError(c, 400, "invalid_request", "invalid action or fields")
		return
	}
	// Use the same organization feature and key limits as the original task API.
	if !s.gateVideoCreate(c, key, in.Model) {
		return
	}
	t, err := s.submitHTTP(c, key, in)
	if err != nil {
		sunoSubmitError(c, err)
		return
	}
	if t.Phase == phaseConfirming || t.Phase == phaseDispatching || t.Phase == phaseReserved {
		c.Header("Retry-After", "5")
		c.JSON(202, gin.H{"code": "pending", "message": "awaiting confirmation", "data": t.TaskID, "phase": t.Phase})
		return
	}
	c.JSON(200, gin.H{"code": "success", "message": t.nativeAck, "data": t.TaskID})
}

func (s *Service) sunoData(ctx context.Context, t *Task) (any, error) {
	if t.Status != StatusSucceeded {
		return nil, nil
	}
	if t.hideArtifacts {
		return nil, errUnavailable
	}
	var data []gin.H
	for _, a := range t.Artifacts {
		switch a.Kind {
		case "text":
			_, item, err := s.loadArtifact(ctx, t, a.Ordinal)
			if err != nil || item.Kind != "text" {
				return nil, errUnavailable
			}
			data = append(data, gin.H{"text": item.Text, "title": item.Title})
		case "audio":
			data = append(data, gin.H{"id": fmt.Sprintf("%s-%d", t.TaskID, a.Ordinal), "audio_url": a.URL})
		case "cover":
			if a.PrimaryOrdinal > 0 && a.PrimaryOrdinal <= len(data) {
				data[a.PrimaryOrdinal-1]["image_url"] = a.URL
			}
		}
	}
	if len(data) == 0 {
		return nil, errUnavailable
	}
	return data, nil
}

func (s *Service) sunoView(ctx context.Context, key *identity.APIKey, id string) (gin.H, error) {
	if id == "" || len(id) > 128 {
		return nil, gorm.ErrRecordNotFound
	}
	t, err := s.getForKey(ctx, key, id, true)
	if err != nil {
		return nil, err
	}
	if t.Provider != "suno" || t.WorkflowVersion != 2 || (t.Model != "suno_music" && t.Model != "suno_lyrics") {
		return nil, gorm.ErrRecordNotFound
	}
	data, err := s.sunoData(ctx, t)
	if err != nil {
		return nil, err
	}
	status, progress := "SUBMITTED", "0%"
	var reason string
	switch t.Status {
	case StatusRunning:
		status = "IN_PROGRESS"
		progress = fmt.Sprintf("%d%%", t.Progress)
	case StatusFailed, StatusCancelled:
		status = "FAILURE"
		reason = "task failed"
	case StatusSucceeded:
		status, progress = "SUCCESS", "100%"
	}
	var finished int64
	if t.FinishedAt != nil {
		finished = t.FinishedAt.Unix()
	}
	return gin.H{
		"created_at": t.SubmittedAt.Unix(), "updated_at": t.UpdatedAt.Unix(), "task_id": t.TaskID, "platform": "sunoapi",
		"status": status, "fail_reason": reason, "submit_time": t.SubmittedAt.Unix(), "finish_time": finished, "progress": progress, "data": data,
	}, nil
}

func (s *Service) HandleSunoFetch(c *gin.Context) {
	key, ok := s.vendorReader(c)
	if !ok {
		return
	}
	out, err := s.sunoView(c.Request.Context(), key, c.Param("task_id"))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		sunoError(c, 404, "not_found", "task not found")
		return
	}
	if err != nil {
		sunoError(c, 503, "unavailable", "retry later")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(200, gin.H{"code": "success", "message": "", "data": out})
}

func (s *Service) HandleSunoBatch(c *gin.Context) {
	key, ok := s.vendorReader(c)
	if !ok {
		return
	}
	raw := sunoBody(c)
	if raw == nil {
		return
	}
	ids, valid := raw["ids"].([]any)
	if !valid || len(raw) != 1 || len(ids) > 30 {
		sunoError(c, 400, "invalid_request", "expected at most 30 task IDs")
		return
	}
	rows := make([]gin.H, 0, len(ids))
	for _, v := range ids {
		id, ok := v.(string)
		if !ok || len(id) > 128 || id == "" {
			sunoError(c, 400, "invalid_request", "invalid task ID")
			return
		}
		item, err := s.sunoView(c.Request.Context(), key, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			sunoError(c, 503, "unavailable", "retry later")
			return
		}
		rows = append(rows, item)
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(200, gin.H{"code": "success", "message": "", "data": rows})
}
