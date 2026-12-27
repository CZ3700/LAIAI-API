package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"math"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
)

type difyReply struct {
	appChatReply
	task, conversation, message string
}

func (a *difyChatAdapter) reply(c *gin.Context) difyReply {
	return difyReply{appChatReply: newAppChatReply(c, a.suppressUsage)}
}

// Do not forward prices, retrieval context or workflow outputs.
func difyCounts(frame map[string]any) ([]byte, error) {
	raw, exists := frame["metadata"]
	if !exists || raw == nil {
		return nil, nil
	}
	metadata, ok := raw.(map[string]any)
	if !ok {
		return nil, errInvalidOutput
	}
	raw, exists = metadata["usage"]
	if !exists || raw == nil {
		return nil, nil
	}
	counts, ok := raw.(map[string]any)
	if !ok {
		return nil, errInvalidOutput
	}
	if len(counts) == 0 {
		return nil, nil
	}
	in, inputOK := vendorInteger(counts, "prompt_tokens", 0, math.MaxInt32)
	out, outputOK := vendorInteger(counts, "completion_tokens", 0, math.MaxInt32)
	if !inputOK || !outputOK {
		return nil, errInvalidOutput
	}
	if _, ok := counts["total_tokens"]; ok {
		if total, valid := vendorInteger(counts, "total_tokens", 0, math.MaxInt64); !valid || total != in+out {
			return nil, errInvalidOutput
		}
	}
	return json.Marshal(gin.H{"prompt_tokens": in, "completion_tokens": out, "total_tokens": in + out})
}

func (s *difyReply) bindTask(frame map[string]any) bool {
	task, _ := frame["task_id"].(string)
	if !nonblank(task) || len(task) > 256 {
		return false
	}
	if s.task == "" {
		s.task = task
	}
	return task == s.task
}

func (s *difyReply) bind(frame map[string]any) bool {
	msg, _ := frame["message_id"].(string)
	conv, _ := frame["conversation_id"].(string)
	if !nonblank(msg) || !nonblank(conv) || len(msg) > 256 || len(conv) > 256 || !s.bindTask(frame) {
		return false
	}
	if s.message == "" {
		s.message, s.conversation = msg, conv
	}
	return msg == s.message && conv == s.conversation
}

func difyTextOnly(obj map[string]any) bool {
	for _, name := range []string{"files", "message_files"} {
		if raw := obj[name]; raw != nil {
			if files, ok := raw.([]any); !ok || len(files) != 0 {
				return false
			}
		}
	}
	return true
}

func (s *difyReply) project(ev *protocolEvent, stream bool) (projectedChatChunk, error) {
	var out projectedChatChunk
	if stream && len(ev.data) == 0 && string(ev.name) == "ping" {
		return out, nil
	}
	if string(ev.name) == "error" {
		return out, errUpstreamReported
	}
	f, ok := strictObject(ev.data)
	if !ok {
		return out, errInvalidOutput
	}
	kind, _ := f["event"].(string)
	if len(ev.name) != 0 && string(ev.name) != kind {
		return out, errInvalidOutput
	}
	if f["error"] != nil || kind == "error" || kind == "workflow_paused" {
		return out, errUpstreamReported
	}
	if !stream && kind != "message" {
		return out, errInvalidOutput
	}
	metadata, _ := f["metadata"].(map[string]any)
	if !difyTextOnly(f) || !difyTextOnly(metadata) {
		return out, errInvalidOutput
	}
	switch kind {
	case "ping":
		return out, nil
	case "workflow_started", "workflow_finished", "node_started", "node_finished", "iteration_started", "iteration_next", "iteration_completed", "loop_started", "loop_next", "loop_completed":
		status, _ := f["data"].(map[string]any)
		if kind == "workflow_finished" && status["status"] != "succeeded" {
			return out, errUpstreamReported
		}
		if fields := f["answer"]; fields != nil && fields != "" {
			return out, errInvalidOutput
		}
		if !s.bindTask(f) {
			return out, errInvalidOutput
		}
		return out, nil
	case "message", "message_end":
		for _, source := range []map[string]any{f, metadata} {
			status, present := source["status"]
			if source["error"] != nil || present && status != "succeeded" && status != "completed" {
				return out, errUpstreamReported
			}
		}
		if !s.bind(f) {
			return out, errInvalidOutput
		}
	default:
		return out, errInvalidOutput
	}
	if mode, exists := f["mode"]; exists && mode != "chat" && mode != "advanced-chat" {
		return out, errInvalidOutput
	}
	text, typed := f["answer"].(string)
	if kind == "message" {
		if !typed {
			return out, errInvalidOutput
		}
		if stream && text == "" {
			return out, nil
		}
	} else if f["answer"] != nil && (!typed || text != "") {
		return out, errInvalidOutput
	}
	done := !stream || kind == "message_end"
	var counts []byte
	if done {
		var err error
		counts, err = difyCounts(f)
		if err != nil {
			return out, err
		}
	}
	return s.render(text, stream, done, counts)
}

func (a *difyChatAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, forward.MaxAdapterMetadata)
	if err != nil {
		return usage{}, 0, errStreamReadFail
	}
	s := a.reply(c)
	result, err := s.project(&protocolEvent{data: raw}, false)
	if err != nil {
		return usage{}, 0, err
	}
	u, _, err := (openaiAdapter{}).pipeJSON(c, bytes.NewReader(result.data))
	return u, result.textBytes, err
}
func (a *difyChatAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	s := a.reply(c)
	d := eventDecoder{br: acquireSSEReader4K(body)}
	defer releaseSSEReader4K(d.br)
	defer d.release()
	return pipeProjectedChat(c, body, &d, s.suppress, func(ev *protocolEvent, tail bool) (projectedChatChunk, error) {
		if ev.implicitEnd || ev.legacy {
			return projectedChatChunk{}, errInvalidOutput
		}
		if tail {
			snapshot := s
			return snapshot.project(ev, true)
		}
		return s.project(ev, true)
	})
}
