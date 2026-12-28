package relay

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// Both JSON and stream snapshots go through the same validation and mapping.
// Never substitute an item ID for a missing call ID or manufacture arguments.
type chatResponsePart struct {
	output, index      int
	field, value       string
	reasonKind, itemID string
	call               *responseItem
}

func chatResponseParts(res *nativeResponse) ([]chatResponsePart, usage, error) {
	outcome := res.validate(&protocolEnvelope{operation: ModeResponses})
	if outcome != nil && !errors.Is(outcome, errResponseIncomplete) {
		return nil, usage{}, outcome
	}
	u, err := res.usage()
	if err != nil {
		return nil, usage{}, err
	}
	u.FinishReason = "stop"
	var parts []chatResponsePart
	for out, raw := range res.Output {
		item, err := res.terminalItem(raw)
		if err != nil {
			return nil, usage{}, err
		}
		switch item.Kind {
		case "function_call":
			if !item.validToolIdentity() || !validToolArguments(item.Arguments) {
				return nil, usage{}, errStreamReadFail
			}
			parts = append(parts, chatResponsePart{output: out, field: "tool_calls", value: item.Arguments, call: &item})
			u.FinishReason = "tool_calls"
		case "message":
			content, err := item.messageParts()
			if err != nil {
				return nil, usage{}, err
			}
			for i, p := range content {
				field := "content"
				if p.Kind == "refusal" {
					field = "refusal"
				}
				if value := *p.value(); value != "" {
					parts = append(parts, chatResponsePart{output: out, index: i, field: field, value: value})
				}
			}
		case "reasoning":
			var reasoning struct {
				Summary []nativePart `json:"summary"`
				Content []nativePart `json:"content"`
			}
			if json.Unmarshal(raw, &reasoning) != nil {
				return nil, usage{}, errStreamReadFail
			}
			for _, group := range []struct {
				kind  string
				items []nativePart
			}{{"summary_text", reasoning.Summary}, {"reasoning_text", reasoning.Content}} {
				for i, p := range group.items {
					if p.Text == nil || p.Kind != group.kind {
						return nil, usage{}, errStreamReadFail
					}
					if *p.Text != "" {
						parts = append(parts, chatResponsePart{output: out, index: i, field: "reasoning_content", value: *p.Text, reasonKind: p.Kind, itemID: item.ID})
					}
				}
			}
		default:
			return nil, usage{}, errStreamReadFail
		}
	}
	if outcome != nil {
		u.FinishReason = "length"
		if res.Incomplete.Reason == "content_filter" {
			u.FinishReason = "content_filter"
		}
	} else if len(parts) == 0 {
		return nil, usage{}, errStreamReadFail
	}
	return parts, u, outcome
}

func responseChatUsage(u usage) gin.H {
	return gin.H{"prompt_tokens": u.PromptTokens, "completion_tokens": u.CompletionTokens, "total_tokens": u.PromptTokens + u.CompletionTokens,
		"prompt_tokens_details": u.PromptTokensDetails, "completion_tokens_details": u.CompletionTokensDetails}
}

func responseChatID(id string) string { return "chatcmpl-" + strings.TrimPrefix(id, "resp_") }

func chatFunction(call *responseItem, arguments string) gin.H {
	return gin.H{"id": call.CallID, "type": "function", "function": gin.H{"name": call.Name, "arguments": arguments}}
}

func (openaiResponsesAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, maxJSONResponseBytes)
	var res nativeResponse
	if err != nil || !utf8.Valid(raw) || json.Unmarshal(raw, &res) != nil {
		return usage{}, 0, errStreamReadFail
	}
	parts, u, outcome := chatResponseParts(&res)
	if outcome != nil && !errors.Is(outcome, errResponseIncomplete) {
		return usage{}, 0, outcome
	}
	message := gin.H{"role": "assistant", "content": nil}
	var calls []gin.H
	fields := map[string]*strings.Builder{}
	for _, part := range parts {
		if part.call != nil {
			calls = append(calls, chatFunction(part.call, part.value))
			continue
		}
		if fields[part.field] == nil {
			fields[part.field] = &strings.Builder{}
		}
		fields[part.field].WriteString(part.value)
	}
	for field, text := range fields {
		message[field] = text.String()
	}
	if len(calls) != 0 {
		message["tool_calls"] = calls
	}
	model := c.GetString(respModelKey)
	if model == "" {
		model = res.Model
	}
	result := gin.H{"id": responseChatID(res.ID), "object": "chat.completion", "created": res.Created, "model": model,
		"choices": []gin.H{{"index": 0, "message": message, "finish_reason": u.FinishReason}}}
	if u.Present {
		result["usage"] = responseChatUsage(u)
	}
	data, err := json.Marshal(result)
	if err != nil {
		return usage{}, 0, err
	}
	c.Header("Content-Type", "application/json")
	sink := newResponseSink(c)
	u.completed = true
	n, err := sink.Write(data)
	if err != nil {
		return u, n, errors.Join(errClientDelivery, err)
	}
	return u, n, outcome
}

func newResponseSink(c *gin.Context) responseBridgeSink {
	ctx := c.Request.Context()
	return responseBridgeSink{ctx: ctx, origCtx: streamRuntimeFrom(ctx).origClientCtx, client: c.Writer}
}

type reasoningKey struct {
	output, index int
	kind          string
}
type reasoningFragment struct {
	id   string
	text strings.Builder
}

type responseChatStream struct {
	nativeStream
	sink           responseBridgeSink
	model, chatID  string
	parts          []chatResponsePart
	role           bool
	sentText       map[[2]int]int
	tools          map[int]int
	sentArgs       map[int]int
	reasoning      map[reasoningKey]*reasoningFragment
	reasoningBytes int
}

func (s *responseChatStream) emit(result gin.H) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	wire := append([]byte("data: "), data...)
	n, err := s.sink.Write(append(wire, '\n', '\n'))
	s.sent += n
	if err == nil {
		s.sink.Flush()
	}
	return err
}

func (s *responseChatStream) chunk(delta gin.H, final bool) error {
	if s.chatID == "" {
		s.chatID = responseChatID(s.id)
		if s.id == "" {
			s.chatID = responseChatID(newRequestID())
		}
	}
	if !s.role {
		s.role = true
		if err := s.chunk(gin.H{"role": "assistant"}, false); err != nil {
			return err
		}
	}
	choice := gin.H{"index": 0, "delta": delta}
	result := gin.H{"id": s.chatID, "object": "chat.completion.chunk", "model": s.model, "choices": []gin.H{choice}}
	if final {
		choice["finish_reason"] = s.usage.FinishReason
		if s.usage.Present {
			result["usage"] = responseChatUsage(s.usage)
		}
	}
	err := s.emit(result)
	if err == nil && !final && delta["role"] == nil {
		s.emitted = true
	}
	return err
}

// Keep HTTP streaming incremental. On the terminal snapshot, emit only data
// that was not already delivered via a validated delta or item.
func (s *responseChatStream) part(p chatResponsePart) error {
	key := [2]int{p.output, p.index}
	if p.call != nil {
		index, seen := s.tools[p.output]
		offset := s.sentArgs[p.output]
		if offset > len(p.value) {
			return errStreamReadFail
		}
		if seen && offset == len(p.value) {
			return nil
		}
		var call gin.H
		if !seen {
			index = len(s.tools)
			s.tools[p.output] = index
			call = chatFunction(p.call, p.value)
		} else {
			call = gin.H{"function": gin.H{"arguments": p.value[offset:]}}
		}
		s.sentArgs[p.output] = len(p.value)
		call["index"] = index
		return s.chunk(gin.H{"tool_calls": []gin.H{call}}, false)
	}
	offset := s.sentText[key]
	if p.field == "reasoning_content" {
		if s.reasoning[reasoningKey{p.output, p.index, p.reasonKind}] != nil {
			return nil
		}
		return s.chunk(gin.H{p.field: p.value}, false)
	}
	if offset > len(p.value) {
		return errStreamReadFail
	}
	s.sentText[key] = len(p.value)
	if offset == len(p.value) {
		return nil
	}
	return s.chunk(gin.H{p.field: p.value[offset:]}, false)
}

// Older Responses endpoints omitted the output array on event-only
// completions. Reconstruct it strictly from bound, contiguous fragments.
// A supplied array (even empty) is always authoritative.
func (s *responseChatStream) legacyOutput() ([]json.RawMessage, error) {
	output := make([]json.RawMessage, len(s.messages)+len(s.byIndex))
	for i, msg := range s.messages {
		if i >= len(output) {
			return nil, errStreamReadFail
		}
		content := make([]gin.H, len(msg.parts))
		for j, p := range msg.parts {
			if j >= len(content) {
				return nil, errStreamReadFail
			}
			field := "text"
			if p.kind == "refusal" {
				field = "refusal"
			}
			content[j] = gin.H{"type": p.kind, field: p.text.String()}
		}
		output[i], _ = json.Marshal(gin.H{"type": "message", "id": msg.id, "role": "assistant", "content": content})
	}
	for i, call := range s.byIndex {
		if i >= len(output) || output[i] != nil || call.kind != "function_call" {
			return nil, errStreamReadFail
		}
		output[i], _ = json.Marshal(gin.H{"type": call.kind, "name": call.name, "call_id": call.callID, "id": call.id, "arguments": call.args.String()})
	}
	return output, nil
}

func (s *responseChatStream) snapshot(ev *nativeEvent) error {
	var res nativeResponse
	if json.Unmarshal(ev.Response, &res) != nil || s.identify(res.ID) != nil || hasResponseError(res.Error) {
		return errStreamReadFail
	}
	if s.model == "" {
		s.model = res.Model
	}
	switch ev.Type {
	case "response.completed", "response.incomplete":
		status := strings.TrimPrefix(ev.Type, "response.")
		if res.Status != "" && res.Status != status {
			return errStreamReadFail
		}
		if res.Object == "" {
			if res.Output == nil {
				var fields map[string]json.RawMessage
				if json.Unmarshal(ev.Response, &fields) != nil || fields["output"] != nil {
					return errStreamReadFail
				}
				var err error
				if res.Output, err = s.legacyOutput(); err != nil {
					return err
				}
			}
			res.Object = "response"
		}
		res.Status = status
		parts, u, outcome := chatResponseParts(&res)
		if outcome != nil && !errors.Is(outcome, errResponseIncomplete) {
			return outcome
		}
		if err := s.validateMessages(&res); err != nil {
			return err
		}
		if err := s.validateOutput(res.Output); err != nil {
			return err
		}
		matched := 0
		for _, p := range parts {
			if p.field != "reasoning_content" {
				continue
			}
			fragment := s.reasoning[reasoningKey{p.output, p.index, p.reasonKind}]
			if fragment == nil {
				continue
			}
			if fragment.id != p.itemID || fragment.text.String() != p.value {
				return errStreamReadFail
			}
			matched++
		}
		if matched != len(s.reasoning) {
			return errStreamReadFail
		}
		s.terminal, s.parts, s.usage, s.outcome = true, parts, u, outcome
		s.finalSize = res.outputSize
	default:
		if res.Status != "" && res.Status != "in_progress" && res.Status != "queued" || res.Incomplete != nil || res.Object != "" && res.Object != "response" {
			return errStreamReadFail
		}
		if ev.Type == "response.created" {
			if s.created {
				return errStreamReadFail
			}
			s.created = true
		}
	}
	return nil
}

func (s *responseChatStream) event(name string, data []byte) error {
	ev, err := s.decodeEvent(name, data)
	if err != nil {
		return err
	}
	switch ev.Type {
	case "response.created", "response.completed", "response.incomplete", "response.queued", "response.in_progress":
		return s.snapshot(ev)
	}
	if ev.Response != nil {
		return errStreamReadFail
	}
	// A legacy text-only delta can omit the index and ID. Tool arguments
	// must always resolve uniquely against a preceding tool item.
	if ev.Index == nil {
		idx := 0
		if i, ok := s.byItem[ev.ItemID]; ok {
			idx = i
		} else if i, ok := s.identities[ev.ItemID]; ok {
			idx = i
		}
		ev.Index = &idx
	}
	if *ev.Index < 0 || *ev.Index > 65535 {
		return errStreamReadFail
	}
	i := *ev.Index
	if ev.ItemID == "" && (ev.Type == "response.output_text.delta" || ev.Type == "response.refusal.delta") {
		ev.ItemID = "implicit_message"
		if msg := s.messages[i]; msg != nil {
			ev.ItemID = msg.id
		}
	}
	if strings.HasPrefix(ev.Type, "response.function_call_arguments.") && s.byIndex[i] == nil {
		return errStreamReadFail
	}
	if err := s.validateMessage(ev); err != nil {
		return err
	}
	if err := s.validateTool(ev); err != nil {
		return err
	}
	if s.byIndex[i] != nil && s.messages[i] != nil {
		return errStreamReadFail
	}
	j := 0
	if ev.ContentIndex != nil {
		j = *ev.ContentIndex
	}
	switch ev.Type {
	case "response.output_text.delta", "response.refusal.delta":
		p := s.messages[i].parts[j]
		field := "content"
		if p.kind == "refusal" {
			field = "refusal"
		}
		return s.part(chatResponsePart{output: i, index: j, field: field, value: p.text.String()})
	case "response.output_item.added", "response.function_call_arguments.delta":
		if call := s.byIndex[i]; call != nil {
			if call.kind != "function_call" || call.callID == "" {
				return errStreamReadFail
			}
			return s.part(chatResponsePart{output: i, field: "tool_calls", call: &responseItem{Name: call.name, CallID: call.callID}, value: call.args.String()})
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if ev.SummaryIndex != nil {
			j = *ev.SummaryIndex
		}
		var value *string
		if j < 0 || j > 65535 || json.Unmarshal(ev.Delta, &value) != nil || value == nil || len(*value) > maxRequestBodySize-s.reasoningBytes {
			return errStreamReadFail
		}
		if *value == "" {
			return nil
		}
		kind := "reasoning_text"
		if ev.Type == "response.reasoning_summary_text.delta" {
			kind = "summary_text"
		}
		key := reasoningKey{i, j, kind}
		if s.reasoning[key] == nil {
			if len(s.reasoning) >= 4096 {
				return errStreamReadFail
			}
			s.reasoning[key] = &reasoningFragment{id: ev.ItemID}
		}
		if s.reasoning[key].id != ev.ItemID {
			return errStreamReadFail
		}
		s.reasoningBytes += len(*value)
		s.reasoning[key].text.WriteString(*value)
		return s.chunk(gin.H{"reasoning_content": *value}, false)
	}
	return nil
}

func (openaiResponsesAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	s := responseChatStream{sink: newResponseSink(c), model: c.GetString(respModelKey), sentText: map[[2]int]int{}, tools: map[int]int{}, sentArgs: map[int]int{}, reasoning: map[reasoningKey]*reasoningFragment{}}
	err := pumpResponsesFrames(c, body, &s.nativeStream, s.event)
	if err == nil && !s.terminal {
		err = errStreamReadFail
	}
	if err == nil {
		s.usage.completed = true
		before := s.sent
		for _, part := range s.parts {
			if err = s.part(part); err != nil {
				break
			}
		}
		publishHeldFrames(c.Request.Context(), err == nil && s.sent > before)
	}
	if err != nil {
		s.usage.metadataOnly = !s.emitted
		if e := s.sink.check(); e != nil {
			return s.usage, s.sent, errors.Join(errClientDelivery, e)
		}
		return s.usage, s.sent, endStream(c, err)
	}
	if err = s.chunk(gin.H{}, true); err != nil {
		return s.usage, s.sent, errors.Join(errClientDelivery, err)
	}
	n, err := s.sink.Write([]byte("data: [DONE]\n\n"))
	s.sent += n
	if err != nil {
		return s.usage, s.sent, errors.Join(errClientDelivery, err)
	}
	s.sink.Flush()
	return s.usage, s.sent, s.outcome
}
