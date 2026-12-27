package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const maxChoiceCount = 128
const maxToolArgumentBytes = 2 << 20
const chatChoiceCountKey = "laiai.chat.choices"

type chatWireFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
type chatWirePart struct {
	Role             string            `json:"role"`
	Content          json.RawMessage   `json:"content"`
	ReasoningContent string            `json:"reasoning_content"`
	Reasoning        string            `json:"reasoning"`
	Refusal          string            `json:"refusal"`
	Audio            json.RawMessage   `json:"audio"`
	FunctionCall     *chatWireFunction `json:"function_call"`
	Tools            []struct {
		Index    int              `json:"index"`
		ID       string           `json:"id"`
		Type     string           `json:"type"`
		Function chatWireFunction `json:"function"`
		Custom   json.RawMessage  `json:"custom"`
	} `json:"tool_calls"`
}
type chatWireChoice struct {
	Index        int           `json:"index"`
	Message      *chatWirePart `json:"message"`
	Delta        *chatWirePart `json:"delta"`
	Text         *string       `json:"text"`
	FinishReason string        `json:"finish_reason"`
}
type chatWireFrame struct {
	Object  string           `json:"object"`
	Choices []chatWireChoice `json:"choices"`
	Error   json.RawMessage  `json:"error"`
	Usage   json.RawMessage  `json:"usage"`
	Type    string           `json:"type"`
}

type toolProgress struct {
	id, name, kind string
	args           []byte
}
type choiceProgress struct {
	seenContent bool
	finished    bool
	tools       map[int]*toolProgress
	legacy      bool
}
type chatProgress struct {
	textOnly    bool
	textBytes   int64
	first       choiceProgress
	seenFirst   bool
	others      map[int]*choiceProgress
	expected    int
	argBytes    int
	u           usage
	pending     []byte
	output      bool
	modelOutput bool
	finishData  bool
	finished    bool
	count       int
}

func presentJSON(b []byte) bool { return len(b) > 0 && !bytes.Equal(b, []byte("null")) }
func (p *chatProgress) choice(idx int) *choiceProgress {
	if idx < 0 || idx >= maxChoiceCount {
		return nil
	}
	if idx == 0 {
		p.seenFirst = true
		return &p.first
	}
	if p.others == nil {
		p.others = make(map[int]*choiceProgress)
	}
	if p.others[idx] == nil {
		p.others[idx] = &choiceProgress{}
	}
	return p.others[idx]
}

// Metadata can arrive separately. Only new names and argument bytes
// represent actual tool progress. Repeated IDs and empty deltas must not
// renew the first-content or idle timer.
func (p *chatProgress) appendArgs(state *choiceProgress, idx int, kind, id string, fn chatWireFunction) (bool, error) {
	if idx < 0 || idx >= maxChoiceCount || len(fn.Arguments) > maxToolArgumentBytes-p.argBytes {
		return false, errInvalidOutput
	}
	if kind != "" && kind != "function" && kind != "custom" && kind != "function_call" {
		return false, errInvalidOutput
	}
	if state.tools == nil {
		state.tools = make(map[int]*toolProgress)
	}
	legacy := kind == "function_call"
	if len(state.tools) > 0 && state.legacy != legacy {
		return false, errInvalidOutput
	}
	state.legacy = legacy
	t := state.tools[idx]
	if t == nil {
		if fn.Name == "" && fn.Arguments == "" && id == "" {
			return false, nil
		}
		t = &toolProgress{}
		state.tools[idx] = t
	}
	if kind != "" {
		if t.kind != "" && t.kind != kind {
			return false, errInvalidOutput
		}
		t.kind = kind
	}
	if id != "" {
		if t.id != "" && t.id != id {
			return false, errInvalidOutput
		}
		t.id = id
	}
	progress := len(fn.Arguments) > 0
	if fn.Name != "" {
		if t.name != "" && t.name != fn.Name {
			return false, errInvalidOutput
		}
		progress = progress || t.name == ""
		t.name = fn.Name
	}
	p.argBytes += len(fn.Arguments)
	t.args = append(t.args, fn.Arguments...)
	return progress, nil
}

func (s *choiceProgress) valid(implicit bool) bool {
	if !s.seenContent || (!s.finished && !implicit) {
		return false
	}
	ids := map[string]struct{}{}
	for i := 0; i < len(s.tools); i++ {
		t := s.tools[i]
		if t == nil || !nonblank(t.name) || (!s.legacy && !nonblank(t.id)) {
			return false
		}
		if _, exists := ids[t.id]; exists {
			return false
		}
		ids[t.id] = struct{}{}
		if t.kind != "custom" && !validToolArguments(string(t.args)) {
			return false
		}
	}
	return true
}

// Keep text on the allocation-free path. Typed parts must themselves be
// meaningful. The array container, null members and empty strings are not.
func chatContent(raw json.RawMessage) (bool, error) {
	if !presentJSON(raw) {
		return false, nil
	}
	if raw[0] == '"' {
		return len(raw) > 2, nil
	}
	if raw[0] != '[' {
		return false, errInvalidOutput
	}
	var parts []struct {
		Type    string  `json:"type"`
		Text    *string `json:"text"`
		Refusal *string `json:"refusal"`
		Image   *struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return false, errInvalidOutput
	}
	has := false
	for _, v := range parts {
		switch v.Type {
		case "text", "output_text":
			if v.Text == nil {
				return false, errInvalidOutput
			}
			has = has || *v.Text != ""
		case "refusal":
			if v.Refusal == nil {
				return false, errInvalidOutput
			}
			has = has || *v.Refusal != ""
		case "image_url":
			if v.Image == nil || v.Image.URL == "" {
				return false, errInvalidOutput
			}
			has = true
		default:
			return false, errInvalidOutput
		}
	}
	return has, nil
}

func (p *chatProgress) complete() bool {
	if !p.seenFirst || len(p.others)+1 < max(1, p.expected) || !p.first.valid(len(p.others) == 0) {
		return false
	}
	for i := 1; i <= len(p.others); i++ {
		if p.others[i] == nil || !p.others[i].valid(false) {
			return false
		}
	}
	return true
}

func (p *chatProgress) readUsage(raw []byte) error {
	if !presentJSON(raw) {
		return nil
	}
	var report struct {
		Prompt     *int64 `json:"prompt_tokens"`
		Completion *int64 `json:"completion_tokens"`
	}
	var u usage
	if unmarshalJSON(raw, &report) != nil || unmarshalJSON(raw, &u) != nil || u.PromptTokens < 0 || u.CompletionTokens < 0 {
		return errInvalidOutput
	}
	if report.Prompt == nil && report.Completion == nil {
		return nil
	}
	u.Present = true
	u.missingInput = report.Prompt == nil
	u.missingOutput = report.Completion == nil
	u.FinishReason = p.u.FinishReason
	if u.missingInput && p.u.Present && !p.u.missingInput {
		u.PromptTokens = p.u.PromptTokens
		u.PromptTokensDetails = p.u.PromptTokensDetails
		u.missingInput = false
	}
	if u.missingOutput && p.u.Present && !p.u.missingOutput {
		u.CompletionTokens = p.u.CompletionTokens
		u.CompletionTokensDetails = p.u.CompletionTokensDetails
		u.missingOutput = false
	}
	p.u = u
	return nil
}

func (p *chatProgress) parse(raw []byte, stream bool) (eventKind, error) {
	var f chatWireFrame
	if !utf8.Valid(raw) || unmarshalJSON(raw, &f) != nil {
		return eventFailed, errInvalidOutput
	}
	if presentJSON(f.Error) || f.Type == "error" {
		return eventFailed, errUpstreamReported
	}
	p.finishData = false
	kind := eventMetadata
	if presentJSON(f.Usage) {
		kind = eventUsage
	}
	if !p.textOnly && (f.Object == "text_completion" || f.Object == "response") {
		return eventFailed, errInvalidOutput
	}
	if p.textOnly && len(f.Choices) == 0 && !presentJSON(f.Usage) {
		return eventFailed, errInvalidOutput
	}
	if len(f.Choices) > maxChoiceCount {
		return eventFailed, errInvalidOutput
	}
	for _, ch := range f.Choices {
		if p.textOnly {
			if ch.Message != nil || ch.Delta != nil || ch.Text == nil || ch.Index >= p.expected {
				return eventFailed, errInvalidOutput
			}
			p.textBytes += int64(len(*ch.Text))
		}
		if !p.textOnly && (ch.Text != nil || stream && ch.Message != nil || !stream && ch.Delta != nil) {
			return eventFailed, errInvalidOutput
		}
		state := p.choice(ch.Index)
		if state == nil || state.finished {
			return eventFailed, errInvalidOutput
		}
		part := ch.Message
		if stream {
			part = ch.Delta
		}
		if part == nil && ch.Text == nil && ch.FinishReason == "" {
			return eventFailed, errInvalidOutput
		}
		if part != nil {
			if part.Role != "" && part.Role != "assistant" {
				return eventFailed, errInvalidOutput
			}
			text, err := chatContent(part.Content)
			if err != nil {
				return eventFailed, err
			}
			if text || part.ReasoningContent != "" || part.Reasoning != "" || part.Refusal != "" || presentJSON(part.Audio) {
				state.seenContent = true
				kind = eventDelta
			}
			if part.FunctionCall != nil {
				progress, err := p.appendArgs(state, 0, "function_call", "", *part.FunctionCall)
				if err != nil {
					return eventFailed, err
				}
				if progress {
					state.seenContent = true
					kind = eventTool
				}
			}
			for i, tc := range part.Tools {
				idx := tc.Index
				if !stream {
					idx = i
				}
				if presentJSON(tc.Custom) {
					if tc.Type != "" && tc.Type != "custom" || tc.Function.Name != "" || tc.Function.Arguments != "" {
						return eventFailed, errInvalidOutput
					}
					var item struct {
						Name  string `json:"name"`
						Input string `json:"input"`
					}
					if tc.Custom[0] != '{' || json.Unmarshal(tc.Custom, &item) != nil {
						return eventFailed, errInvalidOutput
					}
					tc.Type = "custom"
					tc.Function = chatWireFunction{Name: item.Name, Arguments: item.Input}
				} else if tc.Type == "custom" && (tc.Function.Name != "" || tc.Function.Arguments != "") {
					return eventFailed, errInvalidOutput
				}
				progress, err := p.appendArgs(state, idx, tc.Type, tc.ID, tc.Function)
				if err != nil {
					return eventFailed, err
				}
				if progress {
					state.seenContent = true
					kind = eventTool
				}
			}
		}
		if ch.Text != nil && *ch.Text != "" {
			state.seenContent = true
			kind = eventDelta
		}
		if ch.FinishReason != "" {
			if ch.FinishReason == "error" || ch.FinishReason == "failed" {
				return eventFailed, errUpstreamReported
			}
			if ch.FinishReason == "content_filter" || ch.FinishReason == "length" || ch.FinishReason == "refusal" {
				state.seenContent = true
				if kind.hasContent() {
					p.finishData = true
				}
				kind = eventIncomplete
			}
			if !finishMatchesTools(ch.FinishReason, len(state.tools)) || ch.FinishReason == "tool_calls" && state.legacy || ch.FinishReason == "function_call" && (!state.legacy || len(state.tools) == 0) {
				return eventFailed, errInvalidOutput
			}
			p.u.FinishReason = sanitizeErrCode(ch.FinishReason)
			state.finished = true
		}
		if !stream {
			state.finished = true
			if !state.valid(false) {
				return eventFailed, errInvalidOutput
			}
		}
	}
	// Apply counters only after validating the entire frame. In particular a
	// corrupt later choice must not overwrite previously confirmed usage.
	if presentJSON(f.Usage) {
		if err := p.readUsage(f.Usage); err != nil {
			return eventFailed, err
		}
	}
	return kind, nil
}

func (openaiAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, maxJSONResponseBytes)
	if err != nil {
		return usage{}, 0, errStreamReadFail
	}
	p := chatProgress{expected: c.GetInt(chatChoiceCountKey)}
	if _, err = p.parse(raw, false); err != nil {
		return usage{}, 0, err
	}
	if !p.complete() {
		return usage{}, 0, errInvalidOutput
	}
	p.u.completed = true
	c.Header("Content-Type", "application/json")
	c.Status(http.StatusOK)
	raw, _ = rewriteResponseModel(c, raw)
	n, err := c.Writer.Write(raw)
	if err != nil {
		return p.u, n, errors.Join(errClientDelivery, err)
	}
	return p.u, n, nil
}

func frameOutput(c *gin.Context, ev *protocolEvent) []byte {
	switch c.Writer.(type) {
	case *anthropicWriter, *geminiInboundWriter, *responsesWriter, *thinkingToContentWriter:
		b := ev.canonical()
		return append(b[:len(b):len(b)], '\n', '\n')
	case *logCaptureWriter:
		// An opted-in writer may itself wrap an ingress translator.
		if ev.multiline || !bytes.HasPrefix(ev.raw, sseDataPrefixBytes) {
			b := ev.canonical()
			return append(b[:len(b):len(b)], '\n', '\n')
		}
	}
	return ev.raw
}

func (p *chatProgress) consume(c *gin.Context, e *protocolEvent) error {
	if bytes.Equal(e.name, []byte("error")) {
		return errUpstreamReported
	}
	if len(e.data) == 0 {
		return nil
	}
	if p.finished {
		// The bridge keeps the final response private until a clean end.
		p.u.completed = false
		return errInvalidOutput
	}
	done := bytes.Equal(bytes.TrimSpace(e.data), sseDoneMarkerBytes)
	if done {
		if !p.complete() {
			return errMissingTerminal
		}
		e.kind, p.finished, p.u.completed = eventCompleted, true, true
	} else {
		kind, err := p.parse(e.data, true)
		if err != nil {
			return err
		}
		e.kind, e.content = kind, p.finishData
		rewriteEventModel(c, e)
	}
	raw := frameOutput(c, e)
	if !p.output && !e.kind.progresses() {
		if len(p.pending)+len(raw) > ordinaryEventBytes {
			return errEventTooLarge
		}
		p.pending = append(p.pending, raw...)
		return nil
	}
	p.output = true
	if e.kind == eventDelta || e.kind == eventTool {
		p.modelOutput = true
	}
	if len(p.pending) > 0 {
		n, err := c.Writer.Write(p.pending)
		p.pending = nil
		p.count += n
		if err != nil {
			return errors.Join(errClientDelivery, err)
		}
	}
	n, err := c.Writer.Write(raw)
	p.count += n
	if err != nil {
		return errors.Join(errClientDelivery, err)
	}
	c.Writer.Flush()
	if done {
		// Raw Chat consumers finish on their first sentinel. Responses requires
		// one unambiguous terminal before it can expose a stored response.
		if _, bridged := c.Writer.(*responsesWriter); bridged {
			return nil
		}
		return errTerminalRead
	}
	return nil
}

func endStream(c *gin.Context, err error) error {
	if err == nil {
		return nil
	}
	cfg := streamRuntimeFrom(c.Request.Context())
	if errors.Is(err, context.Canceled) || (cfg.origClientCtx != nil && cfg.origClientCtx.Err() != nil) {
		// Client cancellation is not an upstream fault. The request-level
		// result still records a canceled delivery.
		return nil
	}
	committed := c.Writer.Written()
	if cfg.wire != nil {
		committed = cfg.wire.committed
	}
	if committed && !errors.Is(err, errClientDelivery) {
		msg := "upstream stream ended abnormally"
		if errors.Is(err, errStreamMaxDuration) {
			msg = "stream exceeded max duration"
		}
		emitStreamError(c.Writer, msg)
	}
	return err
}

// readTail validates only a record the reader already obtained on disconnect.
// Never parse error notices or vendor control events as billable reports.
func (p *chatProgress) readTail(e *protocolEvent) {
	if !p.modelOutput || p.finished || len(e.data) > ordinaryEventBytes || len(e.data) == 0 {
		return
	}
	switch string(bytes.TrimSpace(e.name)) {
	case "", "message", "chunk", "delta", "usage", "chat.completion.chunk":
	default:
		return
	}
	obj, ok := strictObject(e.data)
	if !ok || obj["usage"] == nil {
		return
	}
	if kind, _ := obj["type"].(string); kind != "" && kind != "usage" && kind != "chat.completion.chunk" {
		return
	}
	if choices, included := obj["choices"]; included {
		if _, ok := choices.([]any); !ok {
			return
		}
	}
	prior := p.u
	if _, err := p.parse(e.data, true); err != nil {
		p.u = prior
	}
}

func (openaiAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	p := chatProgress{expected: c.GetInt(chatChoiceCountKey)}
	ctx := c.Request.Context()
	cfg := streamRuntimeFrom(ctx)
	if cfg.grace > 0 {
		cfg.tailUsage = p.readTail
		ctx = withStreamRuntime(ctx, cfg)
	}
	err := pumpProtocol(ctx, body, c.Writer, func(e *protocolEvent) error { return p.consume(c, e) })
	if err == nil && !p.finished {
		err = errMissingTerminal
	}
	p.u.metadataOnly = !p.modelOutput && !p.u.completed
	return p.u, p.count, endStream(c, err)
}
