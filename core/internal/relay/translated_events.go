package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// One output path for wire conversions. Once the client has failed, subsequent
// fragments are suppressed and the failure reaches the attempt result.
type chunkSink struct {
	w   gin.ResponseWriter
	n   int
	err error
}

func (s *chunkSink) write(b []byte) {
	if s.err != nil {
		return
	}
	n, err := s.w.Write(b)
	s.n += n
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	if err != nil {
		s.err = errors.Join(errClientDelivery, err)
		return
	}
	s.w.Flush()
}
func (s *chunkSink) emit(payload any) {
	if s.err != nil {
		return
	}
	b, err := marshalJSON(payload)
	if err != nil {
		s.err = errInvalidOutput
		return
	}
	line := make([]byte, 0, len(b)+8)
	line = append(line, sseDataPrefixBytes...)
	line = append(line, b...)
	s.write(append(line, '\n', '\n'))
}
func (s *chunkSink) done() { s.write([]byte("data: [DONE]\n\n")) }

type messageBlockState struct {
	kind                           string
	partial, nonemptyInput, signed bool
	args                           []byte
	input                          json.RawMessage
	nameBytes                      int
}

func (b *messageBlockState) isTool() bool {
	return b.kind == "tool_use" || b.kind == "server_tool_use"
}

type messagesProgress struct {
	started, delta, stopped, native bool
	id                              string
	open                            map[int]*messageBlockState
	seen                            map[int]bool
	toolIDs                         map[string]bool
	bytes, modelBytes               int
	snapshot                        map[string]any
	u                               usage
}
type messagesEvent struct {
	raw          map[string]any
	Type         string          `json:"type"`
	Index        int             `json:"index"`
	Error        json.RawMessage `json:"error"`
	ContentBlock struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Data      string          `json:"data"`
		Input     json.RawMessage `json:"input"`
		Text      string          `json:"text"`
		Thinking  string          `json:"thinking"`
		Signature string          `json:"signature"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	// A block with an explicit input and no deltas still has real arguments.
	inlineInput json.RawMessage
}

func (p *messagesProgress) startMessage(obj map[string]any) error {
	msg, ok := obj["message"].(map[string]any)
	if p.started || !ok || p.native && !nonblank(msg["id"]) || msg["error"] != nil || msg["stop_reason"] != nil {
		return errInvalidOutput
	}
	if msg["role"] != nil && msg["role"] != "assistant" || msg["type"] != nil && msg["type"] != "message" {
		return errInvalidOutput
	}
	if raw, exists := msg["content"]; exists {
		if parts, ok := raw.([]any); !ok || len(parts) > 0 {
			return errInvalidOutput
		}
	}
	p.id = stringValue(msg["id"])
	p.started = true
	p.open = make(map[int]*messageBlockState)
	p.seen = make(map[int]bool)
	p.toolIDs = make(map[string]bool)
	p.u = usage{missingInput: true, missingOutput: true}
	return p.readMessagesUsage(msg["usage"], true)
}

func (p *messagesProgress) startBlock(e *protocolEvent, v *messagesEvent) error {
	b := v.ContentBlock
	if p.delta || p.seen[v.Index] || !nonblank(b.Type) {
		return errInvalidOutput
	}
	p.seen[v.Index] = true
	block := &messageBlockState{kind: b.Type}
	p.open[v.Index] = block
	switch b.Type {
	case "tool_use", "server_tool_use":
		if !nonblank(b.Name) || !nonblank(b.ID) || p.toolIDs[b.ID] {
			return errInvalidOutput
		}
		p.toolIDs[b.ID] = true
		block.nameBytes = len(b.Name)
		if len(b.Input) > 0 {
			// strictObject on the whole event already rejected duplicate keys.
			raw, _ := v.raw["content_block"].(map[string]any)
			input, ok := raw["input"].(map[string]any)
			if !ok || len(b.Input) > maxToolArgumentBytes-p.bytes {
				return errInvalidOutput
			}
			block.nonemptyInput = len(input) > 0
			block.input = b.Input
			if block.nonemptyInput {
				p.bytes += len(block.input)
			} else {
				block.input = json.RawMessage("{}")
			}
		}
		e.kind = eventTool
	case "text":
		if b.Text != "" {
			p.modelBytes += len(b.Text)
			e.kind = eventDelta
		}
	case "thinking":
		block.signed = nonblank(b.Signature)
		if b.Thinking != "" {
			p.modelBytes += len(b.Thinking)
			e.kind = eventDelta
		}
	case "redacted_thinking":
		if !nonblank(b.Data) {
			return errInvalidOutput
		}
		p.modelBytes += len(b.Data)
		e.kind = eventDelta
	case "error":
		return errInvalidOutput
	default:
		if !p.native {
			return errInvalidOutput
		}
	}
	return nil
}

func (p *messagesProgress) blockDelta(e *protocolEvent, v *messagesEvent) error {
	block := p.open[v.Index]
	if block == nil || p.delta || block.signed || !nonblank(v.Delta.Type) {
		return errInvalidOutput
	}
	switch v.Delta.Type {
	case "input_json_delta":
		if !block.isTool() || block.nonemptyInput || len(v.Delta.PartialJSON) > maxToolArgumentBytes-p.bytes {
			return errInvalidOutput
		}
		block.partial = true
		p.bytes += len(v.Delta.PartialJSON)
		block.args = append(block.args, v.Delta.PartialJSON...)
		if v.Delta.PartialJSON != "" {
			e.kind = eventTool
		}
	case "text_delta":
		if block.kind != "text" {
			return errInvalidOutput
		}
		if v.Delta.Text != "" {
			p.modelBytes += len(v.Delta.Text)
			e.kind = eventDelta
		}
	case "thinking_delta":
		if block.kind != "thinking" {
			return errInvalidOutput
		}
		if v.Delta.Thinking != "" {
			p.modelBytes += len(v.Delta.Thinking)
			e.kind = eventDelta
		}
	case "signature_delta":
		if block.kind != "thinking" || !nonblank(v.Delta.Signature) {
			return errInvalidOutput
		}
		block.signed = true
	default:
		if !p.native || block.isTool() || block.kind == "thinking" {
			return errInvalidOutput
		}
	}
	return nil
}

func (p *messagesProgress) stopBlock(v *messagesEvent) error {
	block := p.open[v.Index]
	if block == nil || p.native && block.kind == "thinking" && !block.signed {
		return errInvalidOutput
	}
	if block.isTool() {
		if block.partial {
			if _, ok := strictObject(block.args); !ok {
				return errInvalidOutput
			}
			p.modelBytes += block.nameBytes + len(block.args)
		} else {
			if len(block.input) == 0 {
				return errInvalidOutput
			}
			p.modelBytes += block.nameBytes + len(block.input)
			v.inlineInput = block.input
		}
	}
	delete(p.open, v.Index)
	return nil
}

func (p *messagesProgress) accept(e *protocolEvent, v *messagesEvent) error {
	obj, ok := strictObject(e.data)
	if !ok || unmarshalJSON(e.data, v) != nil || obj["type"] != v.Type || !nonblank(v.Type) || strings.ContainsAny(v.Type, "\r\n\x00") {
		return errInvalidOutput
	}
	if p.stopped || len(e.name) > 0 && string(e.name) != v.Type {
		return errInvalidOutput
	}
	v.raw = obj
	if v.Type == "error" || presentJSON(v.Error) {
		return errUpstreamReported
	}
	e.kind = eventMetadata
	if v.Type == "ping" {
		e.kind = eventKeepAlive
		return nil
	}
	if v.Type == "message_start" {
		if err := p.startMessage(obj); err != nil {
			return err
		}
	}
	if !p.started || obj["message_id"] != nil && obj["message_id"] != p.id {
		return errInvalidOutput
	}
	switch v.Type {
	case "content_block_start", "content_block_delta", "content_block_stop":
		if n, ok := vendorInteger(obj, "index", 0, 1023); !ok || int(n) != v.Index {
			return errInvalidOutput
		}
	}
	switch v.Type {
	case "content_block_start":
		return p.startBlock(e, v)
	case "content_block_delta":
		return p.blockDelta(e, v)
	case "content_block_stop":
		return p.stopBlock(v)
	case "message_delta":
		if len(p.open) > 0 || p.delta || !validMessageStop(v.Delta.StopReason) || v.Delta.StopReason == "tool_use" && len(p.toolIDs) == 0 {
			return errInvalidOutput
		}
		if err := p.readMessagesUsage(obj["usage"], false); err != nil {
			return err
		}
		p.u.FinishReason = mapStopReason(v.Delta.StopReason)
		p.delta = true
		e.kind = eventUsage
	case "message_stop":
		if !p.delta || len(p.open) != 0 {
			return errMissingTerminal
		}
		// Only a refusal or a length limit can be a valid empty native
		// response. Legacy Chat endpoints may supply just final usage.
		emptyTerminal := p.u.FinishReason == "length" || p.u.FinishReason == "content_filter"
		legacyUsage := !p.native && len(p.seen) == 0 && p.u.CompletionTokens > 0
		if p.modelBytes == 0 && !emptyTerminal && !legacyUsage {
			return errInvalidOutput
		}
		p.stopped = true
		e.kind = eventCompleted
	}
	return nil
}

type geminiResult struct {
	Candidates     []geminiCandidate `json:"candidates"`
	UsageMetadata  *geminiUsage      `json:"usageMetadata"`
	ModelVersion   string            `json:"modelVersion"`
	Error          json.RawMessage   `json:"error"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
}
type geminiProgress struct {
	finished map[int]bool
	expected int
	blocked  bool
}

func (p *geminiProgress) accept(e *protocolEvent, v *geminiResult) error {
	if unmarshalJSON(e.data, v) != nil {
		return errInvalidOutput
	}
	if presentJSON(v.Error) {
		return errUpstreamReported
	}
	if v.PromptFeedback != nil && v.PromptFeedback.BlockReason != "" {
		p.blocked = true
		e.kind = eventIncomplete
		return nil
	}
	if v.UsageMetadata != nil {
		e.kind = eventUsage
	}
	if p.finished == nil {
		p.finished = make(map[int]bool)
	}
	for _, cand := range v.Candidates {
		if cand.Index < 0 || cand.Index >= maxChoiceCount || p.finished[cand.Index] || p.blocked {
			return errInvalidOutput
		}
		if len(cand.Content.Parts) > 0 {
			e.kind = eventDelta
		}
		p.finished[cand.Index] = cand.FinishReason != ""
		if p.finished[cand.Index] {
			e.kind = eventCompleted
		}
	}
	return nil
}

func (p *geminiProgress) complete() bool {
	if p.blocked {
		return true
	}
	if len(p.finished) < max(1, p.expected) {
		return false
	}
	for idx := range len(p.finished) {
		if !p.finished[idx] {
			return false
		}
	}
	return true
}

func geminiReport(um *geminiUsage) usage {
	if um == nil {
		return usage{}
	}
	u := usage{Present: true, PromptTokens: max(um.PromptTokenCount, 0), CompletionTokens: um.completionTotal()}
	u.PromptTokensDetails.CachedTokens = max(0, um.CachedContentTokenCount)
	u.CompletionTokensDetails.ReasoningTokens = max(0, um.ThoughtsTokenCount)
	return u
}

func geminiToolID(index, seq int) string {
	if index == 0 {
		return "call_gemini_" + strconv.Itoa(seq)
	}
	return "call_gemini_" + strconv.Itoa(index) + "_" + strconv.Itoa(seq)
}

func mapGeminiPart(p geminiPart, index, seq int, stream bool) gin.H {
	args := string(p.FunctionCall.Args)
	if args == "" {
		args = "{}"
	}
	id := p.FunctionCall.ID
	if id == "" {
		id = geminiToolID(index, seq)
	}
	tc := gin.H{"id": id, "type": "function", "function": gin.H{"name": p.FunctionCall.Name, "arguments": args}}
	if stream {
		tc["index"] = seq
	}
	return tc
}

func validJSONObject(v []byte) bool {
	v = bytes.TrimSpace(v)
	return len(v) > 1 && v[0] == '{' && json.Valid(v)
}
