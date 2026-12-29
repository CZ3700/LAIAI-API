package task

import (
	"context"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

var nativeTraceVersion = regexp.MustCompile(`^(?:ark-v3|vidu-v2|minimax-v2|xai-v1|jimeng-v3|hailuo-v1|kling-v1|kling-v3|dashscope-v1|dashscope-image-v1|mediakit-v1|sora-v1|sunoapi-v1|mjproxy-v1|google-v1beta|vertex-v1|vertex-omni-v1beta1|media-v2)$`)
var extensionTraceVersion = regexp.MustCompile(`^(?:plugin|mapping)-[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$`)

// A submission owns this sample only until its receipt is saved. Never store a
// request, an upstream ID, untrusted strings or wall-clock differences here.
type dispatchObservation struct {
	start               time.Time
	revision            uint64
	adapter, dispatchID string
	sent, released      int64
	firstByte           atomic.Int64
	status              int
	unavailable         bool
}

func (s *Service) observeDispatch(t *Task, ch *relay.Channel, ad Adaptor, dispatchID string) *dispatchObservation {
	if !s.Rec.AttemptsEnabled() {
		return nil
	}
	o := &dispatchObservation{start: time.Now(), revision: ch.RouteRevision(), dispatchID: dispatchID}
	switch adapter := ad.(type) {
	case *extensionTask:
		o.adapter = adapter.call.TraceAdapterVersion()
	case volcMediaEnhanceTask:
		o.adapter = "mediakit-v1"
	default:
		if version := parseTaskRequestMeta(t.RequestMetaJSON).AdapterVersion; nativeTraceVersion.MatchString(version) {
			o.adapter = version
		} else {
			// Built-ins without a protocol-specific version pin use the
			// host's fixed workflow adapter contract.
			o.adapter = "media-v2"
		}
	}
	return o
}

func (o *dispatchObservation) elapsed() int64 {
	return max(1, time.Since(o.start).Microseconds())
}

func (o *dispatchObservation) dispatch(ctx context.Context) context.Context {
	if o == nil {
		return ctx
	}
	o.sent = o.elapsed()
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: func() {
		o.firstByte.CompareAndSwap(0, o.elapsed())
	}})
}

// Closing the consumed POST response releases only its body. The normal slot
// and lease ownership continue through the original receipt transition.
func (o *dispatchObservation) readReceipt(ad Adaptor, resp *http.Response) (string, bool, error) {
	defer o.closeReceipt(resp)
	return parseCreateResponse(ad, resp)
}

func (o *dispatchObservation) closeReceipt(resp *http.Response) {
	_ = resp.Body.Close()
	if o != nil {
		o.status = resp.StatusCode
		o.released = o.elapsed()
	}
}

// Both the intent and receipt transactions already own this exact step.
// Use an isolated savepoint for optional metadata, including during upgrades.
func (s *Service) saveDispatchTrace(tx *gorm.DB, r *taskRun, attempt int, o *dispatchObservation) {
	if o == nil || o.unavailable || !s.Rec.AttemptsEnabled() {
		return
	}
	fields := map[string]any{}
	if o.revision != 0 {
		fields["trace_route_revision"] = o.revision
	}
	if o.adapter != "" {
		fields["trace_adapter_version"] = o.adapter
	}
	if o.sent > 0 {
		fields["trace_dispatch_us"] = o.sent
	}
	if first := o.firstByte.Load(); first > 0 {
		fields["trace_first_byte_us"] = first
	}
	if o.released > 0 {
		fields["trace_released_us"] = o.released
	}
	if o.status > 0 {
		fields["trace_status_code"] = o.status
	}
	err := tx.Transaction(func(sp *gorm.DB) error {
		return requireChange(sp.Table("task_steps").Where("task_id=? AND stage=? AND attempt=? AND dispatch_id=?", r.TaskID, r.Stage, attempt, o.dispatchID).
			Where("EXISTS(SELECT 1 FROM task_runs r WHERE r.task_id=task_steps.task_id AND r.org_id=? AND r.api_key_id=?)", r.OrgID, r.APIKeyID).
			Updates(fields))
	})
	if err != nil {
		o.unavailable = true
		if s.Log != nil {
			s.Log.Warn("task dispatch trace unavailable")
		}
	}
}
