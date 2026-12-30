package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/pricing"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	logCaptureJSONLimitBytes = 64 << 10
	logCaptureSSELimitBytes  = 256 << 10
	logUpstreamReqReadLimit  = 128 << 10
)

// DiagnosticCaptureEnabled checks a current model grant on the primary.
// Detail reads and probe writes pass their transaction to hold the grant
// through the audit or insert. Missing/inactive bindings never authorize.
func DiagnosticCaptureEnabled(db *gorm.DB, model string) bool {
	if db == nil || strings.TrimSpace(model) == "" {
		return false
	}
	var binding pricing.ModelRuleBinding
	result := db.Clauses(clause.Locking{Strength: "SHARE"}).Select("enable_log_content").
		Where("model = ? AND is_active = 1", strings.TrimSpace(model)).Limit(1).Find(&binding)
	return result.Error == nil && result.RowsAffected == 1 && binding.EnableLogContent == 1
}

func (r *Relay) beginCapture(ctx context.Context, key *identity.APIKey, binding *pricing.ModelRuleBinding) bool {
	return binding != nil && binding.EnableLogContent == 1 && r.captureAuthorized(ctx, key, binding.Model)
}

// A cached grant is only a candidate. PostgreSQL ties changes in the model
// opt-in and key permissions to the pinned access revision. Rechecking that
// revision also catches a disable/re-enable while the upstream is in flight.
func (r *Relay) captureAuthorized(ctx context.Context, key *identity.APIKey, model string) bool {
	if r == nil || r.DB == nil || key == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 250*time.Millisecond)
	defer cancel()
	if !r.revisioned() {
		return DiagnosticCaptureEnabled(r.DB.WithContext(ctx), model)
	}
	view, _ := ctx.Value(routeContextKey{r}).(*routeSnapshot)
	if view == nil {
		return false
	}
	binding, _ := view.binding(model, 0)
	return binding != nil && binding.EnableLogContent == 1 && r.checkViewAccess(ctx, key, view) == nil
}

// The handoff to the asynchronous recorder closes this request. A later
// change must not retroactively change an already completed call. Never
// enqueue a retired grant or leave a copy of the body in PendingContent.
func (r *Relay) prepareInvocation(ctx context.Context, key *identity.APIKey, inv *invocation.Invocation) {
	projectLogMetadata(inv)
	if inv.PendingContent == nil {
		return
	}
	if !r.captureAuthorized(ctx, key, inv.Model) {
		inv.RequestContent, inv.UpstreamReqContent = "", ""
		inv.ResponseContent = inv.PendingContent.ResponseContent
	}
	inv.PendingContent = nil
}

// logCaptureWriter tees client-facing response bytes into a bounded buffer
// without ever blocking streaming writes or allocating past limit.
type logCaptureWriter struct {
	gin.ResponseWriter
	limit       int
	isStream    bool
	captureBody bool
	buf         bytes.Buffer
}

func newLogCaptureWriter(inner gin.ResponseWriter, limit int, isStream, captureBody bool) *logCaptureWriter {
	if limit <= 0 {
		limit = logCaptureJSONLimitBytes
	}
	return &logCaptureWriter{
		ResponseWriter: inner,
		limit:          limit,
		isStream:       isStream,
		captureBody:    captureBody,
	}
}

func (w *logCaptureWriter) capture(b []byte) {
	if w == nil || !w.captureBody || len(b) == 0 {
		return
	}
	if w.buf.Len() >= w.limit {
		return
	}
	remain := w.limit - w.buf.Len()
	if len(b) > remain {
		b = b[:remain]
	}
	_, _ = w.buf.Write(b)
}

func (w *logCaptureWriter) Write(b []byte) (int, error) {
	w.capture(b)
	return w.ResponseWriter.Write(b)
}

func (w *logCaptureWriter) WriteString(s string) (int, error) {
	w.capture([]byte(s))
	return w.ResponseWriter.WriteString(s)
}

func (w *logCaptureWriter) Flush() {
	w.ResponseWriter.Flush()
}

func (w *logCaptureWriter) String() string {
	if w == nil {
		return ""
	}
	return w.buf.String()
}

func snapshotUpstreamRequestBody(upReq *http.Request) string {
	if upReq == nil || upReq.GetBody == nil {
		return ""
	}
	rc, err := upReq.GetBody()
	if err != nil {
		return ""
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, logUpstreamReqReadLimit))
	if err != nil || len(b) == 0 {
		return ""
	}
	return invocation.SanitizeLogContent(string(b), invocation.DefaultMaxLogContentBytes)
}

func buildUsageOnlyJSON(u usage) string {
	cached := u.Cached()
	reasoning := u.CompletionTokensDetails.ReasoningTokens
	observation := u.cacheObservation()
	if !u.Present && u.PromptTokens == 0 && u.CompletionTokens == 0 && cached == 0 && reasoning == 0 && observation.total() == 0 {
		return ""
	}
	payload := map[string]any{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"total_tokens":      u.PromptTokens + u.CompletionTokens,
	}
	if cached > 0 || u.PromptTokensDetails.AudioTokens > 0 {
		pd := map[string]any{}
		if cached > 0 {
			pd["cached_tokens"] = cached
		}
		if u.PromptTokensDetails.AudioTokens > 0 {
			pd["audio_tokens"] = u.PromptTokensDetails.AudioTokens
		}
		payload["prompt_tokens_details"] = pd
	}
	if reasoning > 0 || u.CompletionTokensDetails.AudioTokens > 0 {
		cd := map[string]any{}
		if reasoning > 0 {
			cd["reasoning_tokens"] = reasoning
		}
		if u.CompletionTokensDetails.AudioTokens > 0 {
			cd["audio_tokens"] = u.CompletionTokensDetails.AudioTokens
		}
		payload["completion_tokens_details"] = cd
	}
	if observation.total() > 0 {
		payload["cache_creation_input_tokens"] = observation.total()
		payload["cache_creation"] = observation.fields()
	}
	b, err := json.Marshal(map[string]any{"usage": payload})
	if err != nil {
		return ""
	}
	return string(b)
}

func buildCountUsageJSON(promptTokens, completionTokens int64) string {
	b, err := json.Marshal(map[string]any{
		"usage": map[string]any{
			"prompt_tokens":     promptTokens,
			"completion_tokens": completionTokens,
			"total_tokens":      promptTokens + completionTokens,
		},
	})
	if err != nil {
		return ""
	}
	return string(b)
}

func (r *Relay) attachInvocationContent(
	inv *invocation.Invocation,
	enabled bool,
	reqContent, upstreamReqContent, respContent string,
	isStream bool,
	billingDetail string,
	fallbackUsageJSON ...string,
) {
	if inv == nil {
		return
	}
	fallbackUsage := ""
	if len(fallbackUsageJSON) > 0 {
		fallbackUsage = invocation.ExtractUsageJSON(fallbackUsageJSON[0], false)
	}
	var reqOut, upReqOut, respOut string
	if enabled {
		reqOut = invocation.SanitizeLogContent(reqContent, invocation.DefaultMaxLogContentBytes)
		upReqOut = invocation.SanitizeLogContent(upstreamReqContent, invocation.DefaultMaxLogContentBytes)
	}
	// Explicit opt-in applies equally to requests, responses and error samples.
	if enabled && respContent != "" {
		if isStream {
			respOut = invocation.AggregateSSEResponse(respContent, invocation.DefaultMaxLogContentBytes)
			if respOut == "" {
				respOut = invocation.SanitizeLogContent(respContent, invocation.DefaultMaxLogContentBytes)
			}
		} else {
			respOut = invocation.SanitizeLogContent(respContent, invocation.DefaultMaxLogContentBytes)
		}
		respOut = invocation.EnsureUsageInJSON(respOut, fallbackUsage)
	}
	if respOut == "" {
		respOut = fallbackUsage
	}
	if reqOut == "" && upReqOut == "" && respOut == "" && billingDetail == "" {
		return
	}
	if enabled {
		now := r.Now()
		reqOut = invocation.SealDiagnostic(r.Keyring, inv.OrgID, inv.RequestID, "request", reqOut, now)
		upReqOut = invocation.SealDiagnostic(r.Keyring, inv.OrgID, inv.RequestID, "upstream", upReqOut, now)
		respOut = invocation.SealDiagnostic(r.Keyring, inv.OrgID, inv.RequestID, "response", respOut, now)
		if respOut == "" {
			respOut = fallbackUsage
		}
	}
	inv.RequestContent = reqOut
	inv.ResponseContent = respOut
	inv.UpstreamReqContent = upReqOut
	inv.BillingDetail = billingDetail
	// The only alternate payload is the strictly numeric usage fallback.
	// It stays local until the final authorization decision.
	inv.PendingContent = nil
	if enabled {
		inv.PendingContent = &invocation.InvocationContent{ResponseContent: fallbackUsage}
	}
}
