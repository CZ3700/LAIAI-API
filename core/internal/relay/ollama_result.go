package relay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
)

type ollamaReply struct {
	*ollamaAdapter
	id, alias string
	created   int64
	roleSent  bool
	calls     int
}

func (a *ollamaAdapter) reply(c *gin.Context) ollamaReply {
	return ollamaReply{ollamaAdapter: a, id: "chatcmpl-" + newRequestID(), alias: publicModel(c, c.GetString(respModelKey)), created: time.Now().Unix()}
}

// Each native call carries a complete object. Never interpret a repeated
// index as a second invocation or concatenate two argument objects.
func (s *ollamaReply) mapCalls(raw any, stream bool) ([]gin.H, error) {
	calls, ok := raw.([]any)
	if !ok || len(calls) == 0 || len(calls) > maxChoiceCount-s.calls {
		return nil, errInvalidOutput
	}
	mapped := make([]gin.H, 0, len(calls))
	for _, item := range calls {
		call, _ := item.(map[string]any)
		fn, _ := call["function"].(map[string]any)
		if !ollamaFields(call, "function") || !ollamaFields(fn, "index", "name", "arguments") {
			return nil, errInvalidOutput
		}
		idx := s.calls + len(mapped)
		if _, set := fn["index"]; set {
			if _, ok := vendorInteger(fn, "index", int64(idx), int64(idx)); !ok {
				return nil, errInvalidOutput
			}
		}
		name := stringValue(fn["name"])
		args, ok := fn["arguments"].(map[string]any)
		if !s.tools[name] || !ok {
			return nil, errInvalidOutput
		}
		encoded, err := json.Marshal(args)
		if err != nil {
			return nil, errInvalidOutput
		}
		out := gin.H{"type": "function", "id": "call_" + newRequestID(), "function": gin.H{"name": name, "arguments": string(encoded)}}
		if stream {
			out["index"] = idx
		}
		mapped = append(mapped, out)
	}
	return mapped, nil
}

func ollamaCounters(frame map[string]any, done bool) (gin.H, error) {
	var counts gin.H
	var total int64
	for _, pair := range [][2]string{{"prompt_eval_count", "prompt_tokens"}, {"eval_count", "completion_tokens"}} {
		if _, present := frame[pair[0]]; !present {
			continue
		}
		n, ok := vendorInteger(frame, pair[0], 0, math.MaxInt32)
		if !ok || !done {
			return nil, errInvalidOutput
		}
		if counts == nil {
			counts = gin.H{}
		}
		counts[pair[1]] = n
		total += n
	}
	if len(counts) == 2 {
		counts["total_tokens"] = total
	}
	return counts, nil
}

type ollamaChunk struct {
	done        bool
	textBytes   int
	data, usage []byte
}

func (s *ollamaReply) project(raw []byte, stream bool) (ollamaChunk, error) {
	var out ollamaChunk
	frame, ok := strictObject(raw)
	if !ok {
		return out, errInvalidOutput
	}
	if _, reported := frame["error"]; reported {
		return out, errUpstreamReported
	}
	if !ollamaFields(frame, "model", "created_at", "message", "done", "done_reason",
		"total_duration", "load_duration", "prompt_eval_count", "prompt_eval_duration", "eval_count", "eval_duration") {
		return out, errInvalidOutput
	}
	done, ok := frame["done"].(bool)
	if !ok || !stream && !done || s.model == "" || frame["model"] != s.model {
		return out, errInvalidOutput
	}
	// Top-level timing fields are vendor metadata. Only typed output fields
	// below are exposed, never the physical model or the raw vendor envelope.
	msg, _ := frame["message"].(map[string]any)
	text, ok := msg["content"].(string)
	if !ok || msg["role"] != "assistant" || !ollamaFields(msg, "role", "content", "thinking", "tool_calls") {
		return out, errInvalidOutput
	}
	part := gin.H{}
	if !s.roleSent {
		part["role"] = "assistant"
	}
	if text != "" || !stream {
		part["content"] = text
	}
	out.textBytes = len(text)
	if value, set := msg["thinking"]; set {
		thought, ok := value.(string)
		if !ok {
			return out, errInvalidOutput
		}
		if thought != "" {
			part["reasoning_content"] = thought
		}
		out.textBytes += len(thought)
	}
	nCalls := s.calls
	if rawCalls, present := msg["tool_calls"]; present {
		calls, err := s.mapCalls(rawCalls, stream)
		if err != nil {
			return out, err
		}
		nCalls += len(calls)
		part["tool_calls"] = calls
	}
	choice := gin.H{"index": 0, "finish_reason": nil}
	if done {
		switch frame["done_reason"] {
		case "stop":
			choice["finish_reason"] = "stop"
			if nCalls != 0 {
				choice["finish_reason"] = "tool_calls"
			}
		case "length":
			choice["finish_reason"] = "length"
		default:
			return out, errInvalidOutput
		}
	} else if reason, present := frame["done_reason"]; present && reason != "" {
		return out, errInvalidOutput
	}
	response := gin.H{"id": s.id, "created": s.created, "model": s.alias, "choices": []gin.H{choice}}
	if stream {
		response["object"] = "chat.completion.chunk"
		choice["delta"] = part
	} else {
		response["object"] = "chat.completion"
		choice["message"] = part
	}
	counters, err := ollamaCounters(frame, done)
	if err != nil {
		return out, err
	}
	if counters != nil {
		out.usage, err = json.Marshal(counters)
		if err != nil {
			return out, errInvalidOutput
		}
		if !stream || !s.suppressUsage {
			response["usage"] = json.RawMessage(out.usage)
		}
	}
	out.data, err = json.Marshal(response)
	if err != nil {
		return out, errInvalidOutput
	}
	out.done = done
	s.calls, s.roleSent = nCalls, true
	return out, nil
}

func (a *ollamaAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, forward.MaxAdapterMetadata)
	if err != nil {
		return usage{}, 0, errStreamReadFail
	}
	s := a.reply(c)
	result, err := s.project(raw, false)
	if err != nil {
		return usage{}, 0, err
	}
	u, _, err := (openaiAdapter{}).pipeJSON(c, bytes.NewReader(result.data))
	return u, result.textBytes, err
}

// The reader owns the backing buffer until the single downstream writer
// acknowledges this record. Even whitespace consumes the line budget.
type ollamaDecoder struct {
	br *bufio.Reader
	eventBuffer
}

func (d *ollamaDecoder) next() (protocolEvent, error) {
	d.release()
	d.raw = d.raw[:0]
	for {
		line, err := d.br.ReadSlice('\n')
		if len(d.raw)+len(line) > forward.MaxAdapterMetadata+2 {
			return protocolEvent{}, errEventTooLarge
		}
		if e := d.append(line); e != nil {
			return protocolEvent{}, e
		}
		switch err {
		case bufio.ErrBufferFull:
			continue
		case io.EOF:
			if len(d.raw) == 0 {
				return protocolEvent{}, io.EOF
			}
		case nil:
		default:
			return protocolEvent{}, errStreamReadFail
		}
		data := trimLineCRLF(d.raw)
		if len(data) > forward.MaxAdapterMetadata {
			return protocolEvent{}, errEventTooLarge
		}
		return protocolEvent{data: bytes.Trim(data, " \t\r"), kind: eventMetadata}, nil
	}
}

func ollamaEvent(data []byte) protocolEvent {
	ev := protocolEvent{data: data}
	ev.raw = append(ev.canonical(), '\n', '\n')
	return ev
}

func (a *ollamaAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	s := a.reply(c)
	p := chatProgress{expected: 1}
	d := ollamaDecoder{br: acquireSSEReader4K(body)}
	defer releaseSSEReader4K(d.br)
	defer d.release()
	ctx := c.Request.Context()
	cfg := streamRuntimeFrom(ctx)
	if cfg.grace > 0 {
		cfg.tailUsage = func(ev *protocolEvent) {
			if !p.modelOutput || p.finished || len(ev.data) == 0 || len(ev.data) > ordinaryEventBytes {
				return
			}
			tail := s
			item, err := tail.project(ev.data, true)
			if err == nil && item.done {
				_ = p.readUsage(item.usage)
			}
		}
		ctx = withStreamRuntime(ctx, cfg)
	}
	textBytes := 0
	err := pumpFrames(ctx, body, c.Writer, &d, func(ev *protocolEvent) error {
		if len(ev.data) == 0 {
			return nil
		}
		item, err := s.project(ev.data, true)
		if err != nil {
			return err
		}
		*ev = ollamaEvent(item.data)
		if err := p.consume(c, ev); err != nil {
			return err
		}
		textBytes += item.textBytes
		if !item.done {
			return nil
		}
		if s.suppressUsage {
			if err := p.readUsage(item.usage); err != nil {
				return err
			}
		}
		done := ollamaEvent(sseDoneMarkerBytes)
		err = p.consume(c, &done)
		if errors.Is(err, errTerminalRead) {
			ev.kind = eventCompleted
		}
		return err
	})
	if err == nil && !p.finished {
		err = errMissingTerminal
	}
	p.u.metadataOnly = !p.modelOutput && !p.u.completed
	return p.u, textBytes, endStream(c, err)
}
