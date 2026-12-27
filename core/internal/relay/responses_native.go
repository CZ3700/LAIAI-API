package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

type nativeResponsesAdapter struct {
	env     *protocolEnvelope
	profile ProtocolProfile
}

func (a *nativeResponsesAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	spec, err := modeUpstreamSpec(ch, a.env.operation, a.profile.Model)
	if err != nil {
		return nil, err
	}
	if a.env.operation != ModeResponsesCompact {
		req["store"] = a.env.store
	}
	if req["model"] != a.profile.Model || (req["background"] == true) != a.env.background || stringValue(req["previous_response_id"]) != a.env.previousID {
		return nil, ErrNoChannel
	}
	// The selected target has already been checked against the full feature
	// set. Only explicit, safe parameter overrides may reach this point.
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if err := a.env.checkEffective(req, data); err != nil {
		return nil, err
	}
	out, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.URL, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	spec.applyAuth(out, credential)
	out.Header.Set("Content-Type", "application/json")
	if stream {
		out.Header.Set("Accept", "text/event-stream")
	}
	return out, nil
}

type nativeResponse struct {
	Model   string            `json:"model"`
	Created int64             `json:"created_at"`
	ID      string            `json:"id"`
	Object  string            `json:"object"`
	Status  string            `json:"status"`
	Error   json.RawMessage   `json:"error"`
	Output  []json.RawMessage `json:"output"`
	Usage   *struct {
		Input        *int64 `json:"input_tokens"`
		Output       *int64 `json:"output_tokens"`
		Total        *int64 `json:"total_tokens"`
		InputDetails struct {
			Cached int64 `json:"cached_tokens"`
			Audio  int64 `json:"audio_tokens"`
		} `json:"input_tokens_details"`
		OutputDetails struct {
			Reasoning int64 `json:"reasoning_tokens"`
			Audio     int64 `json:"audio_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
	Incomplete *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`

	// Text and tool data verified in the snapshot, excluding metadata.
	outputSize int
}

func (res *nativeResponse) usage() (usage, error) {
	u := usage{FinishReason: res.Status}
	if res.Incomplete != nil && res.Status == "incomplete" {
		u.FinishReason = res.Incomplete.Reason
	}
	if res.Usage == nil {
		return u, nil
	}
	x := res.Usage
	if x.Input == nil || x.Output == nil || *x.Input < 0 || *x.Output < 0 || *x.Input > 1<<40 || *x.Output > 1<<40 || x.InputDetails.Cached < 0 || x.InputDetails.Cached > *x.Input || x.OutputDetails.Reasoning < 0 || x.OutputDetails.Reasoning > *x.Output || x.InputDetails.Audio < 0 || x.InputDetails.Audio > *x.Input || x.OutputDetails.Audio < 0 || x.OutputDetails.Audio > *x.Output {
		return usage{}, errStreamReadFail
	}
	if x.Total != nil && *x.Total != *x.Input+*x.Output {
		return usage{}, errStreamReadFail
	}
	u.Present = true
	u.PromptTokens, u.CompletionTokens = *x.Input, *x.Output
	u.PromptTokensDetails.CachedTokens = x.InputDetails.Cached
	u.PromptTokensDetails.AudioTokens = x.InputDetails.Audio
	u.CompletionTokensDetails.ReasoningTokens = x.OutputDetails.Reasoning
	u.CompletionTokensDetails.AudioTokens = x.OutputDetails.Audio
	return u, nil
}

type responseItem struct {
	Error     json.RawMessage `json:"error"`
	Role      string          `json:"role"`
	Kind      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	CallID    string          `json:"call_id"`
	Arguments string          `json:"arguments"`
	Input     json.RawMessage `json:"input"`
	Content   json.RawMessage `json:"content"`
	Status    string          `json:"status"`
}

func hasResponseError(v json.RawMessage) bool {
	return len(v) > 0 && !bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}

// A partial item is valid only inside an incomplete terminal. The item
// still has to match the ID, kind and payload of the streamed fragments.
func (res *nativeResponse) terminalItem(raw json.RawMessage) (responseItem, error) {
	var item responseItem
	if json.Unmarshal(raw, &item) != nil || item.Kind == "" {
		return item, errStreamReadFail
	}
	if hasResponseError(item.Error) || item.Kind == "error" || item.Kind == "response.failed" || item.Kind == "response.error" {
		return item, errUpstreamReported
	}
	if res.Status == "incomplete" && item.Status == "incomplete" {
		item.Status = ""
	}
	return item, nil
}

func (res *nativeResponse) validate(env *protocolEnvelope) error {
	if env.prewarm && res.Status != "completed" {
		return errStreamReadFail
	}
	if res.Incomplete != nil && res.Status != "incomplete" {
		return errStreamReadFail
	}
	if !validResponseID(res.ID) || hasResponseError(res.Error) {
		return errUpstreamReported
	}
	if env.operation == ModeResponsesCompact {
		if res.Object != "response.compaction" || res.Status != "" && res.Status != "completed" || res.Incomplete != nil || !validateCompactWindow(res.Output) {
			return errStreamReadFail
		}
		res.Status = "completed"
		return nil
	}
	if res.Object != "response" {
		return errStreamReadFail
	}
	switch res.Status {
	case "queued", "in_progress":
		if env.background {
			return nil
		}
		return errStreamReadFail
	case "cancelled":
		if env.background {
			return nil
		}
		return errUpstreamReported
	case "failed":
		return errUpstreamReported
	case "incomplete":
		if res.Incomplete == nil || res.Incomplete.Reason == "" {
			return errStreamReadFail
		}
	case "completed":
		if env.prewarm {
			u, err := res.usage()
			if err != nil || !u.Present || u.PromptTokens != 0 || u.CompletionTokens != 0 || res.Output == nil || len(res.Output) != 0 {
				return errStreamReadFail
			}
		} else if len(res.Output) == 0 {
			return errStreamReadFail
		}
	default:
		return errStreamReadFail
	}
	res.outputSize = 0
	seen := map[string]bool{}
	callIDs := map[string]bool{}
	recognized := false
	for _, raw := range res.Output {
		item, err := res.terminalItem(raw)
		if err != nil {
			return err
		}
		if item.ID != "" && seen[item.ID] {
			return errStreamReadFail
		}
		seen[item.ID] = true
		switch item.Status {
		case "failed", "error", "incomplete", "cancelled", "canceled", "in_progress", "queued", "searching", "interpreting", "generating":
			return errStreamReadFail
		}
		switch item.Kind {
		case "function_call", "custom_tool_call":
			payload, err := item.toolPayload()
			if err != nil || !item.validToolIdentity() || callIDs[item.CallID] || item.Kind == "function_call" && !validToolArguments(payload) || item.Status != "" && item.Status != "completed" {
				return errStreamReadFail
			}
			res.outputSize += len(payload) + 1 // include the call even with empty custom input
			callIDs[item.CallID] = true
			recognized = true
		case "reasoning", "compaction", "image_generation_call", "web_search_call", "file_search_call", "computer_call", "code_interpreter_call", "local_shell_call", "shell_call", "apply_patch_call", "mcp_call", "mcp_list_tools", "mcp_approval_request", "tool_search_call", "tool_search_output":
			// Preserve future extension items next to a recognized output, but
			// never let an opaque item alone authorize the next stored turn.
			if item.ID == "" {
				return errStreamReadFail
			}
			recognized = true
		case "message":
			recognized = true
			parts, err := item.messageParts()
			if err != nil {
				return err
			}
			for _, part := range parts {
				res.outputSize += len(*part.value())
			}
		}
	}
	if res.Status == "incomplete" {
		return errResponseIncomplete
	}
	if !env.prewarm && !recognized {
		return errStreamReadFail
	}
	return nil
}

func publicResponse(raw json.RawMessage, model string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, errStreamReadFail
	}
	if _, ok := fields["model"]; ok {
		fields["model"], _ = json.Marshal(model)
		return json.Marshal(fields)
	}
	return raw, nil
}

func (a *nativeResponsesAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, maxJSONResponseBytes)
	if err != nil || !utf8.Valid(raw) {
		return usage{}, 0, errStreamReadFail
	}
	var res nativeResponse
	if json.Unmarshal(raw, &res) != nil {
		return usage{}, 0, errStreamReadFail
	}
	outcome := res.validate(a.env)
	if outcome != nil && !errors.Is(outcome, errResponseIncomplete) {
		return usage{}, 0, outcome
	}
	u, err := res.usage()
	if err != nil {
		return usage{}, 0, err
	}
	data, err := publicResponse(raw, a.env.publicModel)
	if err != nil {
		return usage{}, 0, err
	}
	if err := a.recordBinding(c.Request.Context(), &res); err != nil {
		return usage{}, 0, err
	}
	c.Header("Content-Type", "application/json")
	u.completed = true
	n, err := c.Writer.Write(data)
	if err != nil {
		return u, n, errors.Join(errClientDelivery, err)
	}
	return u, n, outcome
}

type nativeEvent struct {
	Error        json.RawMessage `json:"error"`
	ResponseID   string          `json:"response_id"`
	CallID       string          `json:"call_id"`
	SummaryIndex *int            `json:"summary_index"`
	ContentIndex *int            `json:"content_index"`
	Text         json.RawMessage `json:"text"`
	Refusal      json.RawMessage `json:"refusal"`
	Part         json.RawMessage `json:"part"`
	Type         string          `json:"type"`
	Response     json.RawMessage `json:"response"`
	Item         json.RawMessage `json:"item"`
	ItemID       string          `json:"item_id"`
	Index        *int            `json:"output_index"`
	Name         string          `json:"name"`
	Sequence     *int64          `json:"sequence_number"`
	Delta        json.RawMessage `json:"delta"`
	Arguments    string          `json:"arguments"`
	Input        json.RawMessage `json:"input"`
}

type nativeStream struct {
	progress  eventKind
	finalSize int
	nativeMessages
	nativeCalls
	id                string
	sequence          *int64
	usage             usage
	sent              int
	created, terminal bool
	emitted           bool
	outcome           error
	final             *nativeResponse
	frame             []byte
}

func (s *nativeStream) identify(id string) error {
	if !validResponseID(id) || s.id != "" && s.id != id {
		return errStreamReadFail
	}
	s.id = id
	return nil
}

func (s *nativeStream) decodeEvent(name string, raw []byte) (*nativeEvent, error) {
	var ev nativeEvent
	if !utf8.Valid(raw) || json.Unmarshal(raw, &ev) != nil || ev.Type == "" || name != "" && name != ev.Type || len(ev.Type) > 160 || strings.ContainsAny(ev.Type, "\r\n\x00") {
		return nil, errStreamReadFail
	}
	if s.terminal {
		return nil, errStreamReadFail
	}
	if ev.Sequence != nil {
		if *ev.Sequence < 0 || s.sequence != nil && *ev.Sequence <= *s.sequence {
			return nil, errStreamReadFail
		}
		s.sequence = ev.Sequence
	}

	if ev.ResponseID != "" && s.identify(ev.ResponseID) != nil {
		return nil, errStreamReadFail
	}
	if ev.Type == "response.failed" || ev.Type == "response.cancelled" || ev.Type == "response.canceled" || ev.Type == "error" || hasResponseError(ev.Error) {
		return nil, errUpstreamReported
	}
	s.progress = eventMetadata
	switch ev.Type {
	case "response.completed":
		s.progress = eventCompleted
	case "response.incomplete":
		s.progress = eventIncomplete
	case "response.output_text.delta", "response.refusal.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.audio.delta":
		if len(ev.Delta) > 2 {
			s.progress = eventDelta
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		if len(ev.Delta) > 2 {
			s.progress = eventTool
		}
	}
	return &ev, nil
}

func (a *nativeResponsesAdapter) event(ctx context.Context, s *nativeStream, name string, raw []byte) (string, []byte, error) {
	ev, err := s.decodeEvent(name, raw)
	if err != nil {
		return "", nil, err
	}
	// A non-generating turn cannot emit any model content, even before
	// the terminal snapshot. Reject it before writing a downstream delta.
	if a.env.prewarm {
		switch ev.Type {
		case "response.created", "response.in_progress", "response.queued", "response.completed":
		default:
			return "", nil, errStreamReadFail
		}
	}
	if err := s.validateMessage(ev); err != nil {
		return "", nil, err
	}
	if err := s.validateTool(ev); err != nil {
		return "", nil, err
	}
	if len(ev.Response) > 0 {
		var response nativeResponse
		if json.Unmarshal(ev.Response, &response) != nil || s.identify(response.ID) != nil {
			return "", nil, errStreamReadFail
		}
		if a.env.prewarm && ev.Type != "response.completed" {
			u, err := response.usage()
			if err != nil || u.PromptTokens != 0 || u.CompletionTokens != 0 || len(response.Output) > 0 {
				return "", nil, errStreamReadFail
			}
		}
		if ev.Type == "response.completed" || ev.Type == "response.incomplete" {
			if response.Status != strings.TrimPrefix(ev.Type, "response.") {
				return "", nil, errStreamReadFail
			}
			outcome := response.validate(a.env)
			if outcome != nil && !errors.Is(outcome, errResponseIncomplete) {
				return "", nil, outcome
			}
			if err := s.validateMessages(&response); err != nil {
				return "", nil, err
			}
			if err := s.validateOutput(response.Output); err != nil {
				return "", nil, err
			}
			u, err := response.usage()
			if err != nil {
				return "", nil, err
			}
			s.usage = u
			s.terminal, s.finalSize = true, response.outputSize
			s.outcome = outcome
			s.final = &nativeResponse{ID: response.ID, Status: response.Status}
		} else {
			if response.Status != "in_progress" && response.Status != "queued" || hasResponseError(response.Error) || response.Incomplete != nil {
				return "", nil, errStreamReadFail
			}
			if ev.Type == "response.created" {
				if s.created {
					return "", nil, errStreamReadFail
				}
				s.created = true
				if err := a.recordBinding(ctx, &response); err != nil {
					return "", nil, err
				}
			}
		}
		projected, err := publicResponse(ev.Response, a.env.publicModel)
		if err != nil {
			return "", nil, err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return "", nil, errStreamReadFail
		}
		fields["response"] = projected
		raw, _ = json.Marshal(fields)
	} else if ev.Type == "response.completed" || ev.Type == "response.incomplete" || ev.Type == "response.created" {
		return "", nil, errStreamReadFail
	}
	// Multi-line SSE input is one JSON event. Escape embedded newlines on
	// re-framing so an extension cannot create an additional SSE field.
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return "", nil, errStreamReadFail
	}
	return ev.Type, compact.Bytes(), nil
}

func (s *nativeStream) outputSize() int {
	return s.nativeMessages.bytes + s.nativeCalls.bytes + len(s.byIndex)
}

// A frame can contain multiple data lines. Reject unterminated input,
// including trailing bytes after an otherwise valid terminal event.
func pumpResponsesFrames(c *gin.Context, body io.Reader, s *nativeStream, consume func(name string, data []byte) error) error {
	return pumpProtocol(c.Request.Context(), body, c.Writer, func(e *protocolEvent) error {
		// Unlike legacy Chat completions, a Responses frame requires a blank
		// delimiter. Do not publish a terminal from a truncated HTTP stream.
		if e.implicitEnd || e.data == nil && len(e.name) > 0 {
			return errMissingTerminal
		}
		if e.data == nil {
			return nil
		}
		before, sent := s.outputSize(), s.sent
		if err := consume(string(e.name), e.data); err != nil {
			return err
		}
		e.kind = s.progress
		// Repeated snapshots must not duplicate the deltas they confirm.
		// Count output supplied for the first time in a done event or final.
		e.content = s.outputSize() > before || s.finalSize > before
		e.held = s.sent == sent
		return nil
	})
}

func (a *nativeResponsesAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	var s nativeStream
	parseErr := pumpResponsesFrames(c, body, &s, func(name string, data []byte) error {
		kind, payload, err := a.event(c.Request.Context(), &s, name, data)
		if err != nil {
			return err
		}
		var frame bytes.Buffer
		frame.WriteString("event: ")
		frame.WriteString(kind)
		frame.WriteString("\ndata: ")
		frame.Write(payload)
		frame.WriteString("\n\n")
		// A complete-looking frame is tentative until the upstream stream
		// terminates cleanly. Keep at most this one bounded frame.
		if s.terminal {
			s.frame = frame.Bytes()
			return nil
		}
		n, err := c.Writer.Write(frame.Bytes())
		s.sent += n
		if n > 0 && (s.progress == eventDelta || s.progress == eventTool || kind == "response.output_item.done" || kind == "response.content_part.done" || kind == "response.output_text.done" || kind == "response.refusal.done") {
			s.emitted = true
		}
		if err != nil {
			return errors.Join(errClientDelivery, err)
		}
		c.Writer.Flush()
		return nil
	})
	if parseErr == nil && !s.terminal {
		parseErr = errStreamReadFail
	}
	return a.finishStream(c, &s, parseErr)
}

// Registration and the client's terminal event are both gated by a single
// validated outcome. Bytes or a second terminal after completion invalidate
// the stream and leave any response.created registration pending.
func (a *nativeResponsesAdapter) finishStream(c *gin.Context, s *nativeStream, parseErr error) (usage, int, error) {
	ctx := c.Request.Context()
	// Important for billing on failed SSE: IDs, queue notices and the
	// generated error frame do not constitute model output.
	s.usage.metadataOnly = !s.emitted
	if err := ctx.Err(); err != nil {
		return s.usage, s.sent, err
	}
	if client := streamRuntimeFrom(ctx).origClientCtx; client != nil && client.Err() != nil {
		return s.usage, s.sent, client.Err()
	}
	if parseErr == nil {
		parseErr = a.recordBinding(ctx, s.final)
	}
	if parseErr != nil {
		if c.Writer.Written() && !errors.Is(parseErr, errClientDelivery) {
			writeResponsesEvent(c.Writer, "response.failed", gin.H{"type": "response.failed", "response": gin.H{"id": s.id, "object": "response", "status": "failed", "error": gin.H{"code": "upstream_error", "message": "upstream stream ended abnormally"}}})
			c.Writer.Flush()
		}
		return s.usage, s.sent, parseErr
	}
	s.usage.metadataOnly = false
	s.usage.completed = true
	n, err := c.Writer.Write(s.frame)
	s.sent += n
	if err != nil {
		publishHeldFrames(ctx, false)
		return s.usage, s.sent, errors.Join(errClientDelivery, err)
	}
	c.Writer.Flush()
	publishHeldFrames(ctx, n > 0)
	return s.usage, s.sent, s.outcome
}

// Conversion lives entirely inside an attempt. It must finish *before* the
// shared relay decides whether this attempt completed and records its usage.
type responsesBridge struct {
	adapter
	model    string
	controls responseControls
}

func (b responsesBridge) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	return b.pipe(c, body, false)
}
func (b responsesBridge) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	return b.pipe(c, body, true)
}
func (b responsesBridge) pipe(c *gin.Context, body io.Reader, stream bool) (usage, int, error) {
	orig := c.Writer
	ctx := c.Request.Context()
	bridge := &responsesWriter{
		ResponseWriter: orig, stream: stream,
		sink: responseBridgeSink{ctx: ctx, origCtx: streamRuntimeFrom(ctx).origClientCtx, client: orig},
	}
	if err := bridge.sink.check(); err != nil {
		return usage{}, 0, err
	}
	bridge.st.controls = b.controls
	bridge.st.model = b.model
	c.Writer = bridge
	defer func() { c.Writer = orig }()
	pipe := b.adapter.pipeJSON
	if stream {
		pipe = b.adapter.pipeSSE
	}
	u, n, err := pipe(c, body)
	if bridge.sink.check() == nil && (err == nil || bridge.sseStarted) {
		bridge.finalize(err)
	}
	// The bridge validates entire events, including multi-line usage fields
	// not visible to a line-oriented adapter. Never settle an invalid frame.
	if got := bridge.st.tokens; got.Present {
		got.CacheWrite5m, got.CacheWrite1h = u.CacheWrite5m, u.CacheWrite1h
		got.cacheObserved = u.cacheObserved
		got.FinishReason = bridge.st.finish
		got.completed = u.completed && !bridge.st.failed
		u = got
	} else if bridge.st.failed || err != nil {
		// A generated error envelope or heartbeat contains no model output.
		// Keep the source adapter's partial indication when the bridge already
		// delivered a text or tool item.
		u = usage{metadataOnly: !stream || bridge.st.nextIndex == 0 || u.metadataOnly}
	}
	switch {
	case bridge.sink.err != nil:
		err = errors.Join(errClientDelivery, bridge.sink.err)
	case err != nil: // Preserve the transport error.
	case bridge.st.failed:
		err = errStreamReadFail
	case bridge.st.finish == "length" || bridge.st.finish == "content_filter":
		err = errResponseIncomplete
	}
	return u, n, err
}
