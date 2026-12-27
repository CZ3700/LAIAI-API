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

var errResponseIncomplete = errors.New("relay: response incomplete")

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
	ID     string            `json:"id"`
	Object string            `json:"object"`
	Status string            `json:"status"`
	Error  json.RawMessage   `json:"error"`
	Output []json.RawMessage `json:"output"`
	Usage  *struct {
		Input        *int64 `json:"input_tokens"`
		Output       *int64 `json:"output_tokens"`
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
	u.Present = true
	u.PromptTokens, u.CompletionTokens = *x.Input, *x.Output
	u.PromptTokensDetails.CachedTokens = x.InputDetails.Cached
	u.PromptTokensDetails.AudioTokens = x.InputDetails.Audio
	u.CompletionTokensDetails.ReasoningTokens = x.OutputDetails.Reasoning
	u.CompletionTokensDetails.AudioTokens = x.OutputDetails.Audio
	return u, nil
}

type responseItem struct {
	Kind      string            `json:"type"`
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	CallID    string            `json:"call_id"`
	Arguments string            `json:"arguments"`
	Content   []json.RawMessage `json:"content"`
}

func hasResponseError(v json.RawMessage) bool {
	return len(v) > 0 && !bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}

func (res *nativeResponse) validate(env *protocolEnvelope) error {
	if !validResponseID(res.ID) || hasResponseError(res.Error) {
		return errUpstreamReported
	}
	if env.operation == ModeResponsesCompact {
		if res.Object != "response.compaction" || !validateCompactWindow(res.Output) {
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
		return errResponseIncomplete
	case "completed":
		if len(res.Output) == 0 && !env.prewarm {
			return errStreamReadFail
		}
	default:
		return errStreamReadFail
	}
	seen := map[string]bool{}
	for _, raw := range res.Output {
		var item responseItem
		if json.Unmarshal(raw, &item) != nil || item.Kind == "" {
			return errStreamReadFail
		}
		if item.ID != "" && seen[item.ID] {
			return errStreamReadFail
		}
		seen[item.ID] = true
		switch item.Kind {
		case "function_call":
			if item.CallID == "" || item.Name == "" || !validToolArguments(item.Arguments) {
				return errStreamReadFail
			}
		case "message":
			if len(item.Content) == 0 {
				return errStreamReadFail
			}
		}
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
	n, err := c.Writer.Write(data)
	if err != nil {
		return u, n, err
	}
	return u, n, outcome
}

type nativeEvent struct {
	Type      string          `json:"type"`
	Response  json.RawMessage `json:"response"`
	Item      json.RawMessage `json:"item"`
	ItemID    string          `json:"item_id"`
	Index     int             `json:"output_index"`
	Delta     json.RawMessage `json:"delta"`
	Arguments string          `json:"arguments"`
}

type nativeStream struct {
	id        string
	usage     usage
	sent      int
	terminal  bool
	outcome   error
	tools     map[string]*strings.Builder
	toolBytes int
}

func (s *nativeStream) validateTool(ev *nativeEvent) error {
	switch ev.Type {
	case "response.function_call_arguments.delta":
		var delta string
		if ev.ItemID == "" || json.Unmarshal(ev.Delta, &delta) != nil {
			return errStreamReadFail
		}
		if s.tools == nil {
			s.tools = map[string]*strings.Builder{}
		}
		if s.tools[ev.ItemID] == nil {
			if len(s.tools) >= 1024 {
				return errStreamReadFail
			}
			s.tools[ev.ItemID] = new(strings.Builder)
		}
		s.toolBytes += len(delta)
		if s.toolBytes > maxRequestBodySize {
			return errStreamReadFail
		}
		s.tools[ev.ItemID].WriteString(delta)
	case "response.function_call_arguments.done":
		if ev.ItemID == "" || !validToolArguments(ev.Arguments) {
			return errStreamReadFail
		}
		if parts := s.tools[ev.ItemID]; parts != nil && parts.String() != ev.Arguments {
			return errStreamReadFail
		}
		delete(s.tools, ev.ItemID)
	case "response.output_item.done":
		var item responseItem
		if json.Unmarshal(ev.Item, &item) != nil || item.Kind == "" {
			return errStreamReadFail
		}
		if item.Kind == "function_call" && (item.CallID == "" || item.Name == "" || !validToolArguments(item.Arguments)) {
			return errStreamReadFail
		}
	}
	return nil
}

func (a *nativeResponsesAdapter) event(ctx context.Context, s *nativeStream, name string, raw []byte) (string, []byte, error) {
	var ev nativeEvent
	if !utf8.Valid(raw) || json.Unmarshal(raw, &ev) != nil || ev.Type == "" || name != "" && name != ev.Type || len(ev.Type) > 160 || strings.ContainsAny(ev.Type, "\r\n\x00") {
		return "", nil, errStreamReadFail
	}
	if s.terminal {
		return "", nil, errStreamReadFail
	}
	if err := s.validateTool(&ev); err != nil {
		return "", nil, err
	}
	if ev.Type == "response.failed" || ev.Type == "error" {
		return "", nil, errUpstreamReported
	}
	if len(ev.Response) > 0 {
		var response nativeResponse
		if json.Unmarshal(ev.Response, &response) != nil || !validResponseID(response.ID) || s.id != "" && s.id != response.ID {
			return "", nil, errStreamReadFail
		}
		s.id = response.ID
		if ev.Type == "response.completed" || ev.Type == "response.incomplete" {
			if response.Status != strings.TrimPrefix(ev.Type, "response.") {
				return "", nil, errStreamReadFail
			}
			outcome := response.validate(a.env)
			if outcome != nil && !errors.Is(outcome, errResponseIncomplete) {
				return "", nil, outcome
			}
			if response.Status == "completed" {
				for _, tool := range s.tools {
					if !validToolArguments(tool.String()) {
						return "", nil, errStreamReadFail
					}
				}
			}
			u, err := response.usage()
			if err != nil {
				return "", nil, err
			}
			s.usage = u
			s.terminal = true
			s.outcome = outcome
		}
		if ev.Type == "response.created" || s.terminal {
			if err := a.recordBinding(ctx, &response); err != nil {
				return "", nil, err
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

func (a *nativeResponsesAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	var s nativeStream
	var data bytes.Buffer
	var name string
	var parseErr error
	pumpErr := pumpLineBytes(c.Request.Context(), body, c.Writer, func(line []byte) error {
		if len(line) > 0 {
			if len(line) >= sseMaxLineBytes {
				parseErr = errStreamReadFail
				return parseErr
			}
			field, value, _ := bytes.Cut(line, []byte(":"))
			value = bytes.TrimPrefix(value, []byte(" "))
			switch string(field) {
			case "event":
				name = string(value)
			case "data":
				if data.Len()+len(value) > 2<<20 {
					parseErr = errStreamReadFail
					return parseErr
				}
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.Write(value)
			}
			return nil
		}
		if data.Len() == 0 {
			name = ""
			return nil
		}
		kind, payload, err := a.event(c.Request.Context(), &s, name, data.Bytes())
		data.Reset()
		name = ""
		if err != nil {
			parseErr = err
			return err
		}
		var frame bytes.Buffer
		frame.WriteString("event: ")
		frame.WriteString(kind)
		frame.WriteString("\ndata: ")
		frame.Write(payload)
		frame.WriteString("\n\n")
		n, err := c.Writer.Write(frame.Bytes())
		s.sent += n
		if err != nil {
			parseErr = err
			return err
		}
		c.Writer.Flush()
		return nil
	})
	if parseErr == nil {
		parseErr = pumpErr
	}
	if parseErr == nil && (!s.terminal || data.Len() != 0) {
		parseErr = errStreamReadFail
	}
	if parseErr != nil {
		if !s.terminal && c.Writer.Written() {
			writeResponsesEvent(c.Writer, "response.failed", gin.H{"type": "response.failed", "response": gin.H{"id": s.id, "object": "response", "status": "failed", "error": gin.H{"code": "upstream_error", "message": "upstream stream ended abnormally"}}})
			c.Writer.Flush()
		}
		return s.usage, s.sent, parseErr
	}
	return s.usage, s.sent, s.outcome
}

// Conversion lives entirely inside an attempt. It must finish *before* the
// shared relay decides whether this attempt completed and records its usage.
type responsesBridge struct {
	adapter
	model string
}

func (b responsesBridge) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	return b.pipe(c, body, false)
}
func (b responsesBridge) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	return b.pipe(c, body, true)
}
func (b responsesBridge) pipe(c *gin.Context, body io.Reader, stream bool) (usage, int, error) {
	orig := c.Writer
	bridge := &responsesWriter{ResponseWriter: orig, stream: stream}
	bridge.st.model = b.model
	c.Writer = bridge
	defer func() { c.Writer = orig }()
	pipe := b.adapter.pipeJSON
	if stream {
		pipe = b.adapter.pipeSSE
	}
	u, n, err := pipe(c, body)
	if err != nil && !bridge.sseStarted {
		return u, n, err
	}
	bridge.finalize()
	if err == nil && bridge.st.failed {
		err = errStreamReadFail
	}
	return u, n, err
}
