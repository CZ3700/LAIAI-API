package relay

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

// Never evict completed IDs during a session. Eviction would let a replay be
// charged again. Bound the maps and end the session if a peer exhausts them.
const (
	rtMaxTurns = 4096
	rtMaxItems = 16384
	rtMaxID    = 256
)

type realtimeEvent struct {
	Delta      json.RawMessage `json:"delta"`
	Type       string          `json:"type"`
	Event      string          `json:"event_id"`
	ResponseID string          `json:"response_id"`
	ItemID     string          `json:"item_id"`
	Item       rtItemID        `json:"item"`
	Response   struct {
		ID      string     `json:"id"`
		Status  string     `json:"status"`
		Output  []rtItemID `json:"output"`
		Details struct {
			Error  *struct{} `json:"error"`
			Reason string    `json:"reason"`
		} `json:"status_details"`
		Error *struct{} `json:"error"`
	} `json:"response"`
	Error   json.RawMessage `json:"error"`
	Success *bool           `json:"success"`
}
type rtItemID struct {
	ID string `json:"id"`
}

// Observed incomplete or cancelled usage is never added to the session's capture total.
// Only a known reason and numeric measurements enter the invocation record.
type unsettledRealtimeTurn struct {
	Turn   int              `json:"turn"`
	Reason string           `json:"reason"`
	Usage  map[string]int64 `json:"usage,omitempty"`
}

func (t *realtimeTurn) observeUnsettled(reason string) unsettledRealtimeTurn {
	switch reason {
	case "max_output_tokens", "max_tokens", "content_filter", "turn_detected", "client_cancelled", "timeout":
	default:
		reason = "unknown"
	}
	row := unsettledRealtimeTurn{Turn: t.number, Reason: reason}
	if u := t.usage; u != nil {
		row.Usage = map[string]int64{
			"text_in": u.TextInput, "text_out": u.TextOutput, "audio_in": u.AudioInput,
			"audio_out": u.AudioOutput, "cached": u.CachedInput,
		}
	}
	return row
}

type realtimeTurn struct {
	ambiguous                                              bool
	usage                                                  *RealtimeUsage
	trace                                                  *attemptTrace
	terminal                                               string
	tokens                                                 *tokenWindow
	used                                                   int64
	output                                                 int64
	number, first, last                                    int
	id                                                     string
	release                                                func()
	items, audio, text, tools, cancels, interrupts, errors int
}

// The two read loops serialize metadata updates here. Frames are still written
// by exactly one data writer per socket. Only this session owns these IDs.
type realtimeTurns struct {
	// Only the upstream pump can set or drain this reference. It is
	// independent of the client pump, which can submit the next request.
	pending                          *realtimeTurn
	delivered                        int // completed frames written by the upstream pump
	stop                             func(string)
	mu                               sync.Mutex
	relay                            *Relay
	session                          *realtimeSession
	key                              *identity.APIKey
	channel                          *Channel
	active                           map[int]*realtimeTurn
	responses, items, requests       map[string]*realtimeTurn
	terminals                        map[string]bool
	next, event, duplicates, unknown int
	failed, cancelled, billingFailed bool
	incomplete, cancelledTurns       []unsettledRealtimeTurn
}

func newRealtimeTurns(r *Relay, s *realtimeSession, key *identity.APIKey, ch *Channel) *realtimeTurns {
	return &realtimeTurns{relay: r, session: s, key: key, channel: ch,
		active: make(map[int]*realtimeTurn), responses: make(map[string]*realtimeTurn),
		items: make(map[string]*realtimeTurn), requests: make(map[string]*realtimeTurn), terminals: make(map[string]bool)}
}

// One admission per new response, whether explicitly requested by the client
// or created automatically by server-side voice activity detection.
func (a *realtimeTurns) beginRealtimeTurn(ctx context.Context, attempt int, tokens *tokenWindow) (func(), int) {
	r, key, ch, model, requestID := a.relay, a.key, a.channel, a.session.model, a.session.reqID
	entrance, ok := r.Entrance.Take(ctx, key.OrgID, "ws_response")
	if !ok {
		return nil, http.StatusTooManyRequests
	}
	admitted := false
	defer func() {
		if !admitted {
			entrance()
		}
	}()
	lease, code := r.AcquireDispatchLease(ctx, nil, key.OrgID, requestID, attempt, "ws_response")
	if code != 0 {
		return nil, code
	}
	defer func() {
		if !admitted {
			lease.Close()
		}
	}()
	ctx = lease.Context
	if err := r.CheckDispatch(ctx, key, ch); err != nil {
		return nil, http.StatusServiceUnavailable
	}
	// The upstream socket may outlive a credential lease, its model budget,
	// or its approval. Never switch accounts on an established session.
	if a.session.recheck != nil && a.session.recheck(ctx) != nil {
		return nil, http.StatusServiceUnavailable
	}
	if code := r.checkRealtimeRate(ctx, key, model); code != 0 {
		return nil, code
	}
	if code := r.prepareTokens(ctx, tokens, ch, &http.Request{}); code != 0 {
		return nil, code
	}
	if _, code := r.DispatchWindow(ctx, ch, requestID, attempt); code != 0 {
		r.settleTokens(ctx, tokens, 0, true)
		return nil, code
	}
	admitted = true
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(context.Cause(ctx), admission.ErrLeaseLost) && a.stop != nil {
			a.stop("turn_unavailable")
		}
	})
	return func() { stop(); lease.Close(); entrance() }, 0
}

func (a *realtimeTurns) begin(ctx context.Context) (*realtimeTurn, string) {
	if a.next >= rtMaxTurns {
		return nil, "session_limit"
	}
	tokens := &tokenWindow{key: a.key, model: a.session.model, estimate: 1}
	release, code := a.beginRealtimeTurn(ctx, a.next+1, tokens)
	if code != 0 {
		if code == http.StatusPaymentRequired {
			return nil, "quota_exhausted"
		}
		if code == http.StatusTooManyRequests {
			return nil, "turn_rate_limited"
		}
		return nil, "turn_unavailable"
	}
	a.next++
	t := &realtimeTurn{tokens: tokens, number: a.next, first: a.event, last: a.event, release: release}
	t.trace = a.relay.newAttemptTrace(ctx, a.key.OrgID, a.channel, attemptSpec{operation: "turn", protocol: "realtime", stream: true, model: a.session.model}, t.number, nil, a.session.reqID)
	a.active[t.number] = t
	return t, ""
}

// Return the only possible owner. With a new provider ID, consider only
// unbound client creates. Without an ID, every active response is a candidate.
func (a *realtimeTurns) unique(unbound bool) (*realtimeTurn, bool) {
	var owner *realtimeTurn
	for _, t := range a.active {
		if unbound && t.id != "" {
			continue
		}
		if owner != nil {
			return nil, false
		}
		owner = t
	}
	return owner, true
}

func (a *realtimeTurns) anomaly() {
	a.unknown++
	if a.unknown == 1 {
		a.relay.Log.Warn("realtime event could not be associated", "req", a.session.reqID, "event", a.event)
	}
}

func (a *realtimeTurns) finish(t *realtimeTurn, status string) {
	if t.tokens != nil && t.tokens.receipt != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		a.relay.settleTokens(ctx, t.tokens, t.used, t.usage != nil)
		cancel()
	}
	t.terminal = status
	delete(a.active, t.number)
	switch status {
	case "billing_error":
		a.billingFailed = true
	case "failed":
		a.failed = true
	case "cancelled":
		a.cancelled = true
	case "unknown":
		if t.usage != nil {
			a.unknown++
		} else {
			a.anomaly()
		}
	}
	a.relay.Log.Info("realtime turn", "req", a.session.reqID, "turn", t.number, "status", status,
		"first_event", t.first, "last_event", t.last, "items", t.items,
		"audio_events", t.audio, "text_events", t.text, "tool_events", t.tools,
		"cancel_events", t.cancels, "interrupts", t.interrupts, "errors", t.errors)
}

func (a *realtimeTurns) bindItem(t *realtimeTurn, id string) bool {
	if id == "" || a.items[id] == t {
		return true
	}
	if len(id) > rtMaxID || a.items[id] != nil || len(a.items) >= rtMaxItems {
		return false
	}
	a.items[id] = t
	t.items++
	return true
}

// Cross-check every known key before adding any links. A conflicting item
// must never reassign a completed turn to a different response.
func (a *realtimeTurns) lookup(ev *realtimeEvent, id, item string) (*realtimeTurn, bool) {
	if ev.ResponseID != "" && id != ev.ResponseID || ev.ItemID != "" && ev.Item.ID != "" && ev.Item.ID != ev.ItemID {
		return nil, false
	}
	owner := a.responses[id]
	match := func(candidate *realtimeTurn) bool {
		if candidate == nil {
			return true
		}
		if owner != nil && owner != candidate || id != "" && candidate.id != "" && candidate.id != id {
			return false
		}
		owner = candidate
		return true
	}
	if !match(a.items[item]) {
		return nil, false
	}
	if presentJSON(ev.Error) {
		var ref struct {
			Event string `json:"event_id"`
		}
		_ = json.Unmarshal(ev.Error, &ref)
		// An explicit error reference can belong to session.update or
		// another client action. Never fall back to an unrelated turn.
		if ref.Event != "" {
			t := a.requests[ref.Event]
			if t == nil || !match(t) {
				return nil, false
			}
		}
	}
	for _, out := range ev.Response.Output {
		if !match(a.items[out.ID]) {
			return nil, false
		}
	}
	if owner != nil {
		return owner, true
	}
	return a.unique(id != "")
}

func (a *realtimeTurns) accept(ctx context.Context, b []byte, upstream bool) string {
	var ev realtimeEvent
	if json.Unmarshal(b, &ev) != nil {
		// Preserve unrelated wire extensions. Invalid upstream JSON cannot
		// establish a successful turn or clear a prior provider failure.
		if upstream {
			a.mu.Lock()
			a.anomaly()
			a.mu.Unlock()
		}
		return ""
	}
	if !upstream && ev.Type != "response.create" && ev.Type != "response.cancel" && ev.Type != "conversation.item.truncate" {
		return ""
	}
	if upstream && !strings.HasPrefix(ev.Type, "response.") && ev.Type != "input_audio_buffer.speech_started" && ev.Type != "error" {
		return ""
	}

	a.mu.Lock()
	cause := a.applyEvent(ctx, ev, b, upstream)
	a.mu.Unlock()
	if !upstream || cause != "" || a.pending == nil || a.pending.terminal != "settling" {
		return cause
	}
	// Only the upstream reader can schedule or settle a completed turn.
	// Its IDs are already marked terminal. A database wait must not block
	// the other reader from processing a close or cancel.
	t := a.pending
	err := a.relay.chargeRealtimeTurn(ctx, a.session, t.number, *t.usage)
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case err == nil:
		a.finish(t, "completed")
		return ""
	case a.session.pending != nil:
		a.finish(t, "unknown")
		return "billing_unknown"
	default:
		a.finish(t, "billing_error")
		return "billing_insufficient"
	}
}

// applyEvent runs with the association lock held. It never waits on a
// financial transaction or writes to either socket.
func (a *realtimeTurns) applyEvent(ctx context.Context, ev realtimeEvent, b []byte, upstream bool) string {
	a.event++
	if len(ev.Event) > rtMaxID || len(ev.Response.ID) > rtMaxID || len(ev.ResponseID) > rtMaxID || len(ev.ItemID) > rtMaxID || len(ev.Item.ID) > rtMaxID || len(ev.Response.Output) > rtMaxItems {
		return "session_limit"
	}
	if !upstream && ev.Type == "response.create" {
		t, cause := a.begin(ctx)
		if t != nil && ev.Event != "" {
			if _, reused := a.requests[ev.Event]; reused {
				// A reused event ID can no longer establish a unique owner.
				a.requests[ev.Event] = nil
			} else {
				a.requests[ev.Event] = t
			}
		}
		return cause
	}
	terminal := upstream && (ev.Type == "response.done" || ev.Type == "error" || ev.Type == "response.failed" || ev.Type == "response.cancelled")
	if terminal && ev.Event != "" {
		if a.terminals[ev.Event] {
			a.duplicates++
			return ""
		}
		if len(a.terminals) >= rtMaxItems {
			return "session_limit"
		}
		a.terminals[ev.Event] = true
	}
	id := cmp.Or(ev.Response.ID, ev.ResponseID)
	item := cmp.Or(ev.Item.ID, ev.ItemID)
	// speech_started identifies the new input, not the interrupted output.
	if ev.Type == "input_audio_buffer.speech_started" {
		item = ""
	}
	t, unique := a.lookup(&ev, id, item)
	if !unique {
		if terminal && ev.Type != "error" {
			// A later disconnect is not evidence of cancellation if a
			// terminal was observed but its owner could not be proven.
			for _, active := range a.active {
				if id == "" || active.id == "" || active.id == id {
					active.ambiguous = true
				}
			}
		}
		a.anomaly()
		return ""
	}
	if t != nil && t.terminal != "" {
		if terminal {
			a.duplicates++
		}
		return ""
	}
	if t == nil && upstream && (ev.Type == "response.created" || id != "" && ev.Type != "error") {
		var cause string
		t, cause = a.begin(ctx)
		if cause != "" {
			return cause
		}
	}
	if t == nil {
		if ev.Type == "error" {
			a.failed = true
		}
		if terminal {
			a.anomaly()
		}
		return ""
	}
	if id != "" && upstream {
		t.id = id
		a.responses[id] = t
	}
	t.last = a.event
	if upstream {
		a.pending = t
		if t.trace.firstByte == 0 {
			t.trace.firstByte = t.trace.elapsed()
		}
		if strings.HasSuffix(ev.Type, ".delta") && len(ev.Delta) > 0 && string(ev.Delta) != `""` && string(ev.Delta) != "null" {
			t.trace.frame(eventDelta, t.trace.elapsed(), false)
		}
		if !a.bindItem(t, item) {
			a.anomaly()
			return ""
		}
		for _, out := range ev.Response.Output {
			if !a.bindItem(t, out.ID) {
				a.anomaly()
				return ""
			}
		}
	}
	switch ev.Type {
	case "response.cancel":
		t.cancels++
	case "conversation.item.truncate", "input_audio_buffer.speech_started":
		t.interrupts++
	case "response.done", "response.failed", "response.cancelled", "error":
		return a.complete(t, ev, b)
	default:
		switch {
		case strings.Contains(ev.Type, "transcript"), strings.Contains(ev.Type, "text"):
			t.text++
		case strings.Contains(ev.Type, "audio"):
			t.audio++
		case strings.Contains(ev.Type, "function_call"), strings.Contains(ev.Type, "tool"):
			t.tools++
		}
	}
	return ""
}

func (a *realtimeTurns) complete(t *realtimeTurn, ev realtimeEvent, b []byte) string {
	status := ev.Response.Status
	switch ev.Type {
	case "response.failed", "error":
		status = "failed"
	case "response.cancelled":
		status = "cancelled"
	}
	if presentJSON(ev.Error) || ev.Success != nil && !*ev.Success || ev.Response.Details.Error != nil || ev.Response.Error != nil {
		status = "failed"
	}
	switch status {
	case "", "completed", "incomplete", "cancelled", "canceled":
		if u, ok := parseRealtimeDone(b); ok {
			t.output = u.TextOutput + u.AudioOutput
			t.used = u.TextInput + u.AudioInput + t.output
			t.usage = &u
		}
		if status == "cancelled" || status == "canceled" {
			// A confirmed cancellation may carry final measured usage. Record
			// it for capacity and tracing, never enter the settlement path.
			status = "cancelled"
			a.cancelledTurns = append(a.cancelledTurns, t.observeUnsettled(ev.Response.Details.Reason))
			break
		}
		if status == "incomplete" {
			a.incomplete = append(a.incomplete, t.observeUnsettled(ev.Response.Details.Reason))
			break
		}
		if t.usage == nil {
			status = "unknown"
			break
		}
		t.terminal = "settling"
		delete(a.active, t.number)
		return ""
	case "failed":
		t.errors++
	default:
		status = "unknown"
	}
	a.finish(t, status)
	return ""
}

// Keep session termination separate from per-turn state. A late provider drop
// must not turn into a success merely because the HTTP upgrade succeeded.
func (a *realtimeTurns) close(cause string) (result, status string, code int) {
	a.written(false)
	for _, t := range a.active {
		if !t.ambiguous && (t.cancels > 0 || strings.HasPrefix(cause, "client_")) {
			a.finish(t, "cancelled")
		} else {
			a.finish(t, "unknown")
		}
		t.finalize("canceled")
	}
	// Both pumps have stopped. A client that closes TCP immediately after
	// the last done frame must not race the provider's normal close.
	closedAfterDelivery := cause == "client_eof" && a.next > 0 && a.next == a.delivered && a.delivered == a.session.seq
	switch {
	case a.session.pending != nil:
		return "unknown", invocation.StatusUpstreamError, http.StatusServiceUnavailable
	case a.billingFailed, cause == "billing_insufficient", cause == "quota_exhausted":
		return "billing_error", invocation.StatusInsufficientBalance, http.StatusPaymentRequired
	case cause == "turn_rate_limited", cause == "session_limit":
		return "limited", invocation.StatusUpstreamError, http.StatusTooManyRequests
	case cause == "turn_unavailable":
		return "unavailable", invocation.StatusUpstreamError, http.StatusServiceUnavailable
	case a.failed || strings.HasPrefix(cause, "upstream_") && cause != "upstream_closed":
		return "failed", invocation.StatusUpstreamError, http.StatusBadGateway
	case a.unknown > 0:
		return "unknown", invocation.StatusUpstreamError, http.StatusBadGateway
	case len(a.incomplete) > 0:
		return "incomplete", invocation.StatusUpstreamError, http.StatusBadGateway
	case a.cancelled || (cause != "client_closed" && cause != "upstream_closed" && !closedAfterDelivery):
		return "cancelled", invocation.StatusUpstreamError, 499
	case a.session.seq > 0:
		return "completed", invocation.StatusSuccess, http.StatusOK
	default:
		return "closed", invocation.StatusSuccess, http.StatusSwitchingProtocols
	}
}

func (u RealtimeUsage) valid() bool {
	// Bound individual counts so even the sum across the maximum number of
	// responses and all four token dimensions is safe in int64.
	for _, n := range []int64{u.TextInput, u.TextOutput, u.AudioInput, u.AudioOutput, u.CachedInput} {
		if n < 0 || n > math.MaxInt64/(rtMaxTurns*4) {
			return false
		}
	}
	return u.CachedInput <= u.TextInput+u.AudioInput
}

func (r *Relay) checkRealtimePolicy(key *identity.APIKey) int {
	enabled, _, limit := r.modelRatePolicy()
	if limit < 0 {
		return http.StatusServiceUnavailable
	}
	// Audio generation and automatic VAD turns do not expose a provable
	// maximum. A strict TPM contract must fail before the socket upgrade.
	if r.windows.Policy.StrictTPM && (key.TPMLimit > 0 || enabled && limit > 0) {
		return http.StatusBadRequest
	}
	return 0
}

func (r *Relay) checkRealtimeRate(ctx context.Context, key *identity.APIKey, model string) int {
	if code := r.checkRealtimePolicy(key); code != 0 {
		return code
	}
	if key.HasAnyQuotaLimit() {
		// The handshake snapshot may predate a prior turn or period reset.
		// The settlement UPDATE rechecks the limits atomically for races.
		readCtx, cancel := context.WithTimeout(ctx, realtimeSettlementTimeout)
		defer cancel()
		var current identity.APIKey
		if err := r.DB.WithContext(readCtx).
			Select("quota_limit", "used_amount", "daily_quota_limit", "daily_quota_used", "weekly_quota_limit", "weekly_quota_used", "monthly_quota_limit", "monthly_quota_used", "last_reset_day", "last_reset_week", "last_reset_month").
			Where("id = ? AND org_id = ?", key.ID, key.OrgID).Take(&current).Error; err != nil {
			return http.StatusServiceUnavailable
		}
		if current.QuotaExhaustedAt(r.Now(), nil) {
			return http.StatusPaymentRequired
		}
	}
	if code, _, ok := r.keyWindow(ctx, key); !ok {
		return code
	}
	code, _ := r.ModelWindow(ctx, key.OrgID, model)
	return code
}

// Separate the provider terminal from delivery. Only the single upstream
// reader writes to the client. A terminal holds its slot through that write.
func (a *realtimeTurns) written(ok bool) {
	t := a.pending
	a.pending = nil
	if t == nil {
		return
	}
	delivery := "failed"
	if ok {
		delivery = "delivered"
		if t.terminal == "completed" {
			a.delivered++
		}
		row := &t.trace.row
		row.Committed = true
		row.LastWriteUs = t.trace.elapsed()
		if row.FirstContentUs > 0 && row.FirstWriteUs == 0 {
			row.FirstWriteUs = row.LastWriteUs
		}
	}
	if t.terminal != "" {
		t.finalize(delivery)
	}
}

func (t *realtimeTurn) finalize(delivery string) {
	code := http.StatusOK
	switch t.terminal {
	case "failed", "unknown":
		code = http.StatusBadGateway
	case "cancelled":
		code = 499
	case "billing_error":
		code = http.StatusPaymentRequired
	}
	billingUnknown := t.terminal == "unknown" && t.usage != nil
	if billingUnknown {
		code = http.StatusServiceUnavailable
	}
	if billingUnknown || t.terminal == "billing_error" {
		delivery = "none"
		if t.trace.row.FirstWriteUs > 0 {
			delivery = "partial"
		}
	}
	t.trace.complete(attemptResult{terminal: t.terminal, delivery: delivery, committed: t.trace.row.Committed}, code, t.output, t.usage != nil)
	if billingUnknown || t.terminal == "billing_error" {
		t.trace.row.ErrorFamily = "billing"
	}
	t.release()
	t.release = nil
	t.trace.release()
	t.trace = nil
}
