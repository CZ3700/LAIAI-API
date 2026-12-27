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
	partial bool
	kind    string
	args    []byte
}
type messagesProgress struct {
	started, delta, stopped bool
	open                    map[int]*messageBlockState
	seen                    map[int]bool
	bytes                   int
}
type messagesEvent struct {
	Type    string          `json:"type"`
	Index   int             `json:"index"`
	Error   json.RawMessage `json:"error"`
	Message struct {
		ID    string         `json:"id"`
		Usage anthropicUsage `json:"usage"`
	} `json:"message"`
	ContentBlock struct {
		Type  string          `json:"type"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Data  string          `json:"data"`
		Input json.RawMessage `json:"input"`
		Text  string          `json:"text"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage anthropicUsage `json:"usage"`
}

func (p *messagesProgress) accept(e *protocolEvent, v *messagesEvent) error {
	if unmarshalJSON(e.data, v) != nil || v.Type == "" || (len(e.name) > 0 && string(e.name) != v.Type) {
		return errInvalidOutput
	}
	if v.Type == "error" || presentJSON(v.Error) {
		return errUpstreamReported
	}
	if p.stopped {
		return errInvalidOutput
	}
	if v.Type == "ping" {
		e.kind = eventKeepAlive
		return nil
	}
	if v.Type == "message_start" {
		if p.started {
			return errInvalidOutput
		}
		p.started = true
		p.open = make(map[int]*messageBlockState)
		p.seen = make(map[int]bool)
		return nil
	}
	if !p.started || v.Index < 0 || v.Index >= 1024 {
		return errInvalidOutput
	}
	switch v.Type {
	case "content_block_start":
		if p.delta || p.seen[v.Index] || v.ContentBlock.Type == "" {
			return errInvalidOutput
		}
		p.seen[v.Index] = true
		p.open[v.Index] = &messageBlockState{kind: v.ContentBlock.Type}
		switch v.ContentBlock.Type {
		case "tool_use", "server_tool_use":
			if v.ContentBlock.Name == "" || v.ContentBlock.ID == "" {
				return errInvalidOutput
			}
			e.kind = eventTool
		case "text":
			if v.ContentBlock.Text != "" {
				e.kind = eventDelta
			}
		}
	case "content_block_delta":
		block := p.open[v.Index]
		if block == nil || p.delta {
			return errInvalidOutput
		}
		switch v.Delta.Type {
		case "input_json_delta":
			if !strings.HasSuffix(block.kind, "tool_use") || len(v.Delta.PartialJSON) > maxToolArgumentBytes-p.bytes {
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
				e.kind = eventDelta
			}
		case "thinking_delta", "signature_delta":
			if block.kind != "thinking" {
				return errInvalidOutput
			}
			if v.Delta.Thinking != "" {
				e.kind = eventDelta
			}
		}
	case "content_block_stop":
		block := p.open[v.Index]
		if block == nil {
			return errInvalidOutput
		}
		if block.partial {
			// A stream of empty deltas, a scalar or duplicate argument names
			// cannot stand in for a completed tool input.
			if _, ok := strictObject(block.args); !ok {
				return errInvalidOutput
			}
		}
		delete(p.open, v.Index)
	case "message_delta":
		if len(p.open) > 0 || p.delta {
			return errInvalidOutput
		}
		p.delta = true
		e.kind = eventUsage
	case "message_stop":
		if !p.delta || len(p.open) != 0 {
			return errMissingTerminal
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
