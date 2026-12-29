package task

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"gorm.io/gorm"
)

// Only IDs from the host's two partition namespaces can be trace keys. Older
// workflows predate initial_request_id and retain the aggregate task key.
var traceIDPattern = regexp.MustCompile(`^(log|tsk)_[0-7][0-9a-hjkmnp-tv-z]{25}$`)

func (r *taskRun) traceID() string {
	if traceIDPattern.MatchString(r.InitialRequestID) {
		return r.InitialRequestID
	}
	return r.TaskID
}

// TraceOrigin resolves a tenant-scoped aggregate log key without fetching
// the task, encrypted route or vendor receipt. Works after log archival.
func TraceOrigin(ctx context.Context, db *gorm.DB, orgID uint64, taskID string) (string, error) {
	if orgID == 0 || taskID == "" {
		return "", gorm.ErrRecordNotFound
	}
	if !strings.HasPrefix(taskID, "tsk_") || db.Dialector.Name() != "postgres" {
		return taskID, nil
	}
	var r taskRun
	err := db.WithContext(ctx).Select("task_id,initial_request_id").Where("org_id=? AND task_id=?", orgID, taskID).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return taskID, nil
	}
	if err != nil {
		return "", err
	}
	return r.traceID(), nil
}

type traceStep struct {
	Stage, Attempt                                     int
	ChannelID, ChannelConfigID                         uint64
	Confirmation                                       string
	IntentAt                                           time.Time
	TraceRouteRevision                                 uint64
	TraceAdapterVersion                                string
	TraceDispatchUs, TraceFirstByteUs, TraceReleasedUs int64
	TraceStatusCode                                    int
}

// A generation has one row per durable dispatch intent. The second stage
// restarts its local attempt counter, so flatten the ordered steps and retain
// the distinction between a private draft and a final customer artifact.
func terminalAttempts(tx *gorm.DB, r *taskRun, final *Task, event taskEvent) ([]invocation.Attempt, error) {
	var steps []traceStep
	err := tx.Table("task_steps s").Joins("JOIN task_runs r ON r.task_id=s.task_id").
		Where("r.task_id=? AND r.org_id=? AND r.api_key_id=?", final.TaskID, final.OrgID, final.APIKeyID).
		Select(`s.stage,s.attempt,s.channel_id,s.channel_config_id,s.confirmation,s.intent_at,
			s.trace_route_revision,s.trace_adapter_version,s.trace_status_code,
			s.trace_dispatch_us,s.trace_first_byte_us,s.trace_released_us`).
		Order("s.stage,s.attempt").Find(&steps).Error
	if err != nil {
		return nil, err
	}

	origin := r.traceID()
	rows := make([]invocation.Attempt, len(steps))
	for i, step := range steps {
		a := invocation.Attempt{
			RequestID: origin, OrgID: final.OrgID, Attempt: i + 1, EventSeq: 1,
			ChannelID: step.ChannelID, ConfigID: step.ChannelConfigID, CreatedAt: step.IntentAt,
			Protocol: "media", Operation: "task_create", RouteRevision: step.TraceRouteRevision,
			StatusCode: step.TraceStatusCode, DispatchUs: step.TraceDispatchUs, FirstByteUs: step.TraceFirstByteUs, ReleasedUs: step.TraceReleasedUs,
			Terminal: "unknown", Delivery: "none", Effect: "unknown",
		}
		if nativeTraceVersion.MatchString(step.TraceAdapterVersion) || extensionTraceVersion.MatchString(step.TraceAdapterVersion) {
			a.AdapterVersion = step.TraceAdapterVersion
		}
		if step.Stage == 2 {
			a.Operation = "task_enhance"
		}
		switch step.Confirmation {
		case "rejected":
			a.Terminal, a.Effect, a.ErrorFamily = "failed", "rejected", "rejected"
			if i+1 < len(steps) && steps[i+1].Stage == step.Stage {
				a.RetryReason = "rejected"
			}
		case "accepted":
			a.Effect = "accepted"
			switch {
			case step.Stage < r.Stage:
				a.Terminal = "draft_ready"
			case step.Stage != r.Stage || step.Attempt != r.Attempt || event.ReasonCode == "remote_unknown":
				// A local timeout does not establish an upstream outcome.
			case final.Status == StatusSucceeded:
				a.Terminal, a.Delivery = "completed", "available"
				if event.UsageSource == invocation.UsageSourceUpstream && final.ActualTokens > 0 {
					a.OutputTokens, a.UsagePresent = final.ActualTokens, true
				}
			case final.Status == StatusCancelled:
				a.Terminal = "canceled"
			case final.Status == StatusFailed:
				a.Terminal, a.ErrorFamily = "failed", "upstream"
			}
		}
		rows[i] = a
	}
	return rows, nil
}
