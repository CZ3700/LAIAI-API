package relay

import (
	"encoding/json"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/idgen"
)

// Only the Claude adapter may introduce the private signed-block markers.
// A Chat provider's unsigned reasoning is never user-facing Messages text.
type messagesChatPart struct {
	chatWirePart
	ThinkingStart     bool            `json:"_thinking_start"`
	ThinkingSignature string          `json:"_thinking_signature"`
	RedactedThinking  json.RawMessage `json:"_redacted_thinking"`
}
type messagesChatFrame struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Index        int               `json:"index"`
		Message      *messagesChatPart `json:"message"`
		Delta        *messagesChatPart `json:"delta"`
		FinishReason string            `json:"finish_reason"`
	} `json:"choices"`
	Usage json.RawMessage `json:"usage"`
	Error json.RawMessage `json:"error"`
}
type messagesChatUsage struct {
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
	Details    struct {
		Cached int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	Written int64            `json:"cache_creation_input_tokens"`
	TTL     cacheObservation `json:"cache_creation"`
}

func (u messagesChatUsage) fields() gin.H {
	return gin.H{
		"input_tokens": max(0, u.Prompt-u.Details.Cached-u.Written), "output_tokens": u.Completion,
		"cache_read_input_tokens": u.Details.Cached, "cache_creation_input_tokens": u.Written,
		"cache_creation": u.TTL.reconcile(u.Written).fields(),
	}
}

type messagesTool struct {
	id, name string
	args     []byte
}

type messagesBridge struct {
	id, model, finish string
	external, failed  bool
	modelBytes        int
	report            messagesChatUsage
	calls             map[int]*messagesTool
	argBytes          int
	thinking          *strings.Builder
}

func (b *messagesBridge) addTool(i int, id, kind string, fn chatWireFunction) error {
	if i < 0 || i >= maxChoiceCount || kind != "" && kind != "function" || len(fn.Arguments) > maxToolArgumentBytes-b.argBytes {
		return errInvalidOutput
	}
	if b.calls == nil {
		b.calls = make(map[int]*messagesTool)
	}
	call := b.calls[i]
	if call == nil {
		call = &messagesTool{}
		b.calls[i] = call
	}
	if id != "" {
		if call.id != "" && id != call.id {
			return errInvalidOutput
		}
		call.id = id
	}
	if fn.Name != "" {
		if call.name != "" && fn.Name != call.name {
			return errInvalidOutput
		}
		call.name = fn.Name
	}
	b.argBytes += len(fn.Arguments)
	call.args = append(call.args, fn.Arguments...)
	return nil
}

// Do not expose a callable block until every interleaved call is complete.
// Indices are scoped to the single choice and message accepted by consume.
func (b *messagesBridge) complete() ([]gin.H, error) {
	if b.thinking != nil || (b.finish == "tool_calls") != (len(b.calls) > 0) {
		return nil, errInvalidOutput
	}
	if len(b.calls) == 0 && b.modelBytes == 0 && b.finish != "content_filter" && b.finish != "length" {
		return nil, errInvalidOutput
	}
	var blocks []gin.H
	seen := map[string]bool{}
	for i := range len(b.calls) {
		call := b.calls[i]
		if call == nil || !nonblank(call.id) || !nonblank(call.name) || seen[call.id] {
			return nil, errInvalidOutput
		}
		seen[call.id] = true
		obj, ok := strictObject(call.args)
		if !ok {
			return nil, errInvalidOutput
		}
		blocks = append(blocks, gin.H{"type": "tool_use", "id": call.id, "name": call.name, "input": obj})
	}
	return blocks, nil
}

func messagesTextParts(raw json.RawMessage) ([]gin.H, error) {
	if !presentJSON(raw) {
		return nil, nil
	}
	var out []gin.H
	if raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return nil, errInvalidOutput
		}
		if text != "" {
			out = append(out, gin.H{"type": "text", "text": text})
		}
		return out, nil
	}
	var parts []map[string]any
	if json.Unmarshal(raw, &parts) != nil {
		return nil, errInvalidOutput
	}
	for _, part := range parts {
		text, ok := part["text"].(string)
		if !ok || part["type"] != "text" || len(part) != 2 {
			return nil, errInvalidOutput
		}
		if text != "" {
			out = append(out, gin.H{"type": "text", "text": text})
		}
	}
	return out, nil
}

func (b *messagesBridge) signedBlocks(part *messagesChatPart, stream bool) ([]gin.H, error) {
	if b.external {
		return nil, nil
	}
	var result []gin.H
	if stream && part.ThinkingStart {
		if b.thinking != nil {
			return nil, errInvalidOutput
		}
		b.thinking = new(strings.Builder)
	}
	if !stream && part.ThinkingSignature != "" {
		b.thinking = new(strings.Builder)
	}
	if b.thinking != nil {
		if len(part.ReasoningContent) > maxToolArgumentBytes-b.thinking.Len() {
			return nil, errInvalidOutput
		}
		b.thinking.WriteString(part.ReasoningContent)
	}
	if part.ThinkingSignature != "" {
		if b.thinking == nil || !nonblank(part.ThinkingSignature) {
			return nil, errInvalidOutput
		}
		result = append(result, gin.H{"type": "thinking", "thinking": b.thinking.String(), "signature": part.ThinkingSignature})
		b.thinking = nil
	}
	if presentJSON(part.RedactedThinking) {
		var data []string
		if stream {
			var value string
			if json.Unmarshal(part.RedactedThinking, &value) != nil {
				return nil, errInvalidOutput
			}
			data = []string{value}
		} else if json.Unmarshal(part.RedactedThinking, &data) != nil {
			return nil, errInvalidOutput
		}
		for _, value := range data {
			if !nonblank(value) {
				return nil, errInvalidOutput
			}
			result = append(result, gin.H{"type": "redacted_thinking", "data": value})
		}
	}
	return result, nil
}

func (b *messagesBridge) consume(raw []byte, stream bool) ([]gin.H, error) {
	var f messagesChatFrame
	if _, ok := strictObject(raw); !ok || json.Unmarshal(raw, &f) != nil || presentJSON(f.Error) || len(f.Choices) > 1 {
		return nil, errInvalidOutput
	}
	if f.ID != "" {
		if b.id != "" && f.ID != b.id {
			return nil, errInvalidOutput
		}
		b.id = f.ID
	}
	if f.Model != "" {
		b.model = f.Model
	}
	if presentJSON(f.Usage) {
		if json.Unmarshal(f.Usage, &b.report) != nil || b.report.Prompt < 0 || b.report.Completion < 0 || b.report.Details.Cached < 0 || b.report.Written < 0 {
			return nil, errInvalidOutput
		}
	}
	if len(f.Choices) == 0 {
		if !stream {
			return nil, errInvalidOutput
		}
		return nil, nil
	}
	choice := f.Choices[0]
	if choice.Index != 0 {
		return nil, errInvalidOutput
	}
	switch choice.FinishReason {
	case "":
	case "content_filter", "refusal":
		b.finish = "content_filter"
	case "stop", "tool_calls", "length":
		if b.finish != "content_filter" {
			b.finish = choice.FinishReason
		}
	default:
		return nil, errInvalidOutput
	}
	part := choice.Message
	if stream {
		part = choice.Delta
	}
	if part == nil {
		return nil, nil
	}
	if part.FunctionCall != nil || presentJSON(part.Audio) {
		return nil, errInvalidOutput
	}
	if part.Refusal != "" {
		b.finish = "content_filter"
	}
	blocks, err := b.signedBlocks(part, stream)
	if err != nil {
		return nil, err
	}
	text, err := messagesTextParts(part.Content)
	if err != nil {
		return nil, err
	}
	if b.thinking != nil && (len(text) > 0 || len(part.Tools) > 0 || len(blocks) > 0) {
		return nil, errInvalidOutput
	}
	// Tools are kept private until the terminal. A later text block
	// cannot be published in front of them without changing the order.
	if len(b.calls) > 0 && (len(blocks) > 0 || len(text) > 0) {
		return nil, errInvalidOutput
	}
	for i, tc := range part.Tools {
		if stream {
			i = tc.Index
		}
		if err := b.addTool(i, tc.ID, tc.Type, tc.Function); err != nil {
			return nil, err
		}
	}
	return append(blocks, text...), nil
}

func (b *messagesBridge) identity() string {
	if b.id == "" {
		b.id = "msg_" + idgen.NewULID()
	}
	return b.id
}

func messageBlockBytes(block gin.H) int {
	switch block["type"] {
	case "text":
		return len(stringValue(block["text"]))
	case "thinking":
		return len(stringValue(block["thinking"]))
	case "redacted_thinking":
		return len(stringValue(block["data"]))
	}
	return 0
}

func (b *messagesBridge) projectJSON(raw []byte) ([]byte, bool) {
	content, err := b.consume(raw, false)
	if err != nil {
		return nil, false
	}
	for _, block := range content {
		b.modelBytes += messageBlockBytes(block)
	}
	tools, err := b.complete()
	if err != nil {
		return nil, false
	}
	content = append(content, tools...)
	if content == nil {
		content = []gin.H{}
	}
	out, err := json.Marshal(gin.H{
		"id": b.identity(), "type": "message", "role": "assistant", "model": b.model,
		"content": content, "stop_reason": invStopReason(b.finish), "stop_sequence": nil, "usage": b.report.fields(),
	})
	return out, err == nil
}

func openaiRespToAnthropic(raw []byte) ([]byte, bool) {
	return (&messagesBridge{}).projectJSON(raw)
}
