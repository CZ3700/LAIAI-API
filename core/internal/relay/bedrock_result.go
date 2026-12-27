package relay

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func bedrockReport(u *usage, raw any) error {
	obj, ok := raw.(map[string]any)
	if !ok {
		return errInvalidOutput
	}
	input, okIn := vendorInteger(obj, "inputTokens", 0, 1<<42)
	output, okOut := vendorInteger(obj, "outputTokens", 0, 1<<42)
	read, okRead := optionalBound(obj, "cacheReadInputTokens", 0, 0, 1<<42)
	write, okWrite := optionalBound(obj, "cacheWriteInputTokens", 0, 0, 1<<42)
	total, okTotal := optionalBound(obj, "totalTokens", input+output+read+write, 0, 1<<44)
	if !okIn || !okOut || !okRead || !okWrite || !okTotal {
		return errInvalidOutput
	}
	// Older gateways may already include cache reads and writes in input.
	// A reported total must agree with one of the two accounting layouts.
	switch total {
	case input + output + read + write:
		input += read + write
	case input + output:
		if read+write > input {
			return errInvalidOutput
		}
	default:
		return errInvalidOutput
	}
	var observed cacheObservation
	if raw, exists := obj["cacheDetails"]; exists {
		items, ok := raw.([]any)
		if !ok || len(items) > 32 {
			return errInvalidOutput
		}
		for _, value := range items {
			detail, _ := value.(map[string]any)
			n, ok := vendorInteger(detail, "inputTokens", 0, 1<<42)
			if !ok {
				return errInvalidOutput
			}
			switch detail["ttl"] {
			case "5m":
				observed.Short += n
			case "1h":
				observed.Long += n
			}
		}
	}
	u.PromptTokens = input
	u.PromptTokensDetails.CachedTokens = read
	u.cacheObserved = observed.reconcile(write)
	u.CompletionTokens = output
	u.Present = true
	u.missingInput, u.missingOutput = false, false
	return nil
}

func bedrockFinish(reason string, hasText, hasTools bool) (string, error) {
	finish := mapBedrockStopReason(reason)
	if finish == "" || hasTools != (finish == "tool_calls") || finish == "stop" && !hasText {
		return "", errInvalidOutput
	}
	return finish, nil
}

func bedrockToolCall(id, name, args string) gin.H {
	return gin.H{"id": id, "type": "function", "function": gin.H{"name": name, "arguments": args}}
}

func (bedrockAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, maxJSONResponseBytes)
	if err != nil {
		return usage{}, 0, fmt.Errorf("%w: %v", errStreamReadFail, err)
	}
	response, valid := strictObject(raw)
	if !valid || response["error"] != nil {
		return usage{}, 0, errInvalidOutput
	}
	output, _ := response["output"].(map[string]any)
	message, _ := output["message"].(map[string]any)
	parts, ok := message["content"].([]any)
	if !ok || message["role"] != "assistant" {
		return usage{}, 0, errInvalidOutput
	}
	var text strings.Builder
	var calls []gin.H
	ids := map[string]bool{}
	for _, rawPart := range parts {
		part, _ := rawPart.(map[string]any)
		if len(part) != 1 {
			return usage{}, 0, errInvalidOutput
		}
		if s, ok := part["text"].(string); ok {
			text.WriteString(s)
			continue
		}
		tool, _ := part["toolUse"].(map[string]any)
		name, id := stringValue(tool["name"]), stringValue(tool["toolUseId"])
		input, ok := tool["input"].(map[string]any)
		if !ok || !converseToolName.MatchString(name) || !converseCallID.MatchString(id) || ids[id] {
			return usage{}, 0, errInvalidOutput
		}
		ids[id] = true
		b, err := json.Marshal(input)
		if err != nil {
			return usage{}, 0, errInvalidOutput
		}
		calls = append(calls, bedrockToolCall(id, name, string(b)))
	}
	finish, err := bedrockFinish(stringValue(response["stopReason"]), text.Len() > 0, len(calls) > 0)
	if err != nil {
		return usage{}, 0, err
	}
	msg := gin.H{"role": "assistant", "content": text.String()}
	if len(calls) > 0 {
		msg["tool_calls"] = calls
	}
	result := gin.H{"id": "chatcmpl-" + newRequestID(), "object": "chat.completion", "model": c.GetString(respModelKey), "choices": []gin.H{{"index": 0, "message": msg, "finish_reason": finish}}}
	u := usage{FinishReason: finish, completed: true}
	if rawUsage, present := response["usage"]; present {
		if err := bedrockReport(&u, rawUsage); err != nil {
			return usage{}, 0, err
		}
		result["usage"] = chatTokenReport(u)
	}
	c.JSON(http.StatusOK, result)
	return u, len(raw), nil
}

type converseBlock struct {
	id, name         string
	fragments        strings.Builder
	closed, implicit bool
}

type converseStream struct {
	id, model                           string
	started, stopped, metadata, hasText bool
	blocks                              map[int]*converseBlock
	ids                                 map[string]bool
	activeBytes                         int
	calls                               []gin.H
	sink                                chunkSink
	u                                   usage
}

func (s *converseStream) emit(delta gin.H, finish string) {
	choice := gin.H{"index": 0, "delta": delta}
	chunk := gin.H{"id": s.id, "model": s.model, "object": "chat.completion.chunk", "choices": []gin.H{choice}}
	if finish != "" {
		choice["finish_reason"] = finish
		if s.u.Present {
			chunk["usage"] = chatTokenReport(s.u)
		}
	}
	s.sink.emit(chunk)
}

func (s *converseStream) finishBlock(b *converseBlock) error {
	if b == nil || b.closed {
		return errInvalidOutput
	}
	b.closed = true
	if b.id != "" {
		args := b.fragments.String()
		if _, ok := strictObject([]byte(args)); !ok {
			return errInvalidOutput
		}
	}
	return nil
}

func (s *converseStream) block(name string, obj map[string]any, event *protocolEvent) error {
	// Some older text-only backends omit the zero index and block stop.
	// This exception is never extended to tool use or explicit indices.
	_, explicit := obj["contentBlockIndex"]
	idx, ok := optionalBound(obj, "contentBlockIndex", 0, 0, 4095)
	if !ok {
		return errInvalidOutput
	}
	b := s.blocks[int(idx)]
	if b != nil && (b.closed || b.implicit == explicit) {
		return errInvalidOutput
	}
	switch name {
	case "contentBlockStart":
		start, _ := obj["start"].(map[string]any)
		tool, _ := start["toolUse"].(map[string]any)
		id, fn := stringValue(tool["toolUseId"]), stringValue(tool["name"])
		if !explicit || b != nil || len(start) != 1 || !converseToolName.MatchString(fn) || !converseCallID.MatchString(id) || s.ids[id] {
			return errInvalidOutput
		}
		s.ids[id] = true
		s.blocks[int(idx)] = &converseBlock{id: id, name: fn}
		event.kind, event.held = eventTool, true
	case "contentBlockDelta":
		delta, _ := obj["delta"].(map[string]any)
		if len(delta) != 1 {
			return errInvalidOutput
		}
		if text, ok := delta["text"].(string); ok {
			if b == nil {
				b = &converseBlock{implicit: !explicit}
				s.blocks[int(idx)] = b
			}
			if b.id != "" || text == "" {
				return errInvalidOutput
			}
			s.hasText = true
			s.u.metadataOnly = false
			event.kind = eventDelta
			s.emit(gin.H{"content": text}, "")
			return s.sink.err
		}
		tool, _ := delta["toolUse"].(map[string]any)
		value, ok := tool["input"].(string)
		if !ok || b == nil || b.id == "" {
			return errInvalidOutput
		}
		s.activeBytes += len(value)
		if s.activeBytes > sseMaxEventBytes {
			return errEventTooLarge
		}
		b.fragments.WriteString(value)
		if value != "" {
			event.kind, event.held = eventTool, true
		}
	case "contentBlockStop":
		return s.finishBlock(b)
	}
	return nil
}

func (s *converseStream) consume(event *protocolEvent) error {
	obj, ok := strictObject(event.data)
	if !ok || obj["error"] != nil {
		return errInvalidOutput
	}
	name := string(event.name)
	if !s.started && name != "messageStart" || s.stopped && name != "metadata" {
		return errInvalidOutput
	}
	switch name {
	case "messageStart":
		if s.started || obj["role"] != "assistant" {
			return errInvalidOutput
		}
		s.started = true
		s.emit(gin.H{"role": "assistant"}, "")
	case "contentBlockStart", "contentBlockDelta", "contentBlockStop":
		return s.block(name, obj, event)
	case "messageStop":
		for i := 0; i < len(s.blocks); i++ {
			b := s.blocks[i]
			if b == nil || !b.closed && !b.implicit {
				return errInvalidOutput
			}
			// Blocks may start and finish out of order. Project the dense
			// tool index from the final block order, skipping text.
			if b.id != "" {
				call := bedrockToolCall(b.id, b.name, b.fragments.String())
				call["index"] = len(s.calls)
				s.calls = append(s.calls, call)
			}
		}
		finish, err := bedrockFinish(stringValue(obj["stopReason"]), s.hasText, len(s.calls) > 0)
		if err != nil {
			return err
		}
		event.kind = eventCompleted
		s.stopped = true
		s.u.FinishReason = finish
	case "metadata":
		if !s.stopped || s.metadata {
			return errInvalidOutput
		}
		s.metadata = true
		event.kind = eventUsage
		if raw, ok := obj["usage"]; ok {
			return bedrockReport(&s.u, raw)
		}
	default:
		return errInvalidOutput
	}
	return s.sink.err
}

func (bedrockAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	s := converseStream{id: "chatcmpl-" + newRequestID(), model: c.GetString(respModelKey), blocks: map[int]*converseBlock{}, ids: map[string]bool{}, u: usage{metadataOnly: true}, sink: chunkSink{w: c.Writer}}
	frames := awsFrameReader{src: body}
	defer frames.release()
	err := pumpFrames(c.Request.Context(), body, c.Writer, &frames, s.consume)
	if err == nil && !s.stopped {
		err = errMissingTerminal
	}
	if err != nil {
		return s.u, s.sink.n, nativeStreamFailure(c, err, "data: {\"error\":{\"type\":\"upstream_error\",\"message\":\"upstream stream ended abnormally\"}}\n\n")
	}
	// Tool inputs may have side effects. Publish them only after all blocks,
	// optional usage and the complete event-stream envelope have validated.
	s.u.completed = true
	s.u.metadataOnly = false
	for _, call := range s.calls {
		s.emit(gin.H{"tool_calls": []gin.H{call}}, "")
	}
	publishHeldFrames(c.Request.Context(), s.sink.err == nil)
	s.emit(gin.H{}, s.u.FinishReason)
	s.sink.done()
	return s.u, s.sink.n, s.sink.err
}
