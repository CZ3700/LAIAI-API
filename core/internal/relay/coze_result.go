package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
)

type cozeReply struct {
	appChatReply
	bot, conversation, chat, message             string
	text, usage                                  []byte
	progress, answered, verbose, completed, done bool
	bytes, events                                int
}

func (a *cozeChatAdapter) reply(c *gin.Context) cozeReply {
	return cozeReply{appChatReply: newAppChatReply(c, a.suppressUsage), bot: a.bot}
}

func cozeCounters(data any) ([]byte, error) {
	if data == nil {
		return nil, nil
	}
	counts, ok := data.(map[string]any)
	if !ok {
		return nil, errInvalidOutput
	}
	in, a := vendorInteger(counts, "input_count", 0, math.MaxInt32)
	out, b := vendorInteger(counts, "output_count", 0, math.MaxInt32)
	total, c := vendorInteger(counts, "token_count", 0, math.MaxInt64)
	if !a || !b || !c || in+out != total {
		return nil, errInvalidOutput
	}
	return json.Marshal(gin.H{"prompt_tokens": in, "completion_tokens": out, "total_tokens": total})
}

func (s *cozeReply) chatEvent(name string, f map[string]any) error {
	id, _ := f["id"].(string)
	conversation, _ := f["conversation_id"].(string)
	if !cozeID(id) || !cozeID(conversation) || f["bot_id"] != s.bot {
		return errInvalidOutput
	}
	if name == "conversation.chat.created" {
		if s.chat != "" || f["status"] != "created" {
			return errInvalidOutput
		}
		s.conversation, s.chat = conversation, id
		return nil
	}
	if s.chat != id || s.conversation != conversation {
		return errInvalidOutput
	}
	if name == "conversation.chat.in_progress" {
		if s.progress || s.message != "" || f["status"] != "in_progress" {
			return errInvalidOutput
		}
		s.progress = true
		return nil
	}
	if !s.answered || f["status"] != "completed" {
		return errInvalidOutput
	}
	counts, err := cozeCounters(f["usage"])
	if err != nil {
		return err
	}
	s.usage, s.completed = counts, true
	return nil
}

// The terminal message repeats the whole answer. Verify it against the
// deltas, never append the full snapshot to the delivered stream.
func (s *cozeReply) messageEvent(name string, f map[string]any) (string, error) {
	id, _ := f["id"].(string)
	text, ok := f["content"].(string)
	if s.chat == "" || !cozeID(id) || !ok || f["conversation_id"] != s.conversation || f["chat_id"] != s.chat || f["bot_id"] != s.bot ||
		f["role"] != "assistant" || f["content_type"] != "text" || f["reasoning_content"] != nil && f["reasoning_content"] != "" {
		return "", errInvalidOutput
	}
	finished := name == "conversation.message.completed"
	if f["type"] == "verbose" {
		notice, valid := strictObject([]byte(text))
		if !s.answered || !finished || id == s.message || s.verbose || !valid || notice["msg_type"] != "generate_answer_finish" || notice["data"] != "" {
			return "", errInvalidOutput
		}
		s.verbose = true
		return "", nil
	}
	if s.answered || f["type"] != "answer" || s.message != "" && id != s.message {
		return "", errInvalidOutput
	}
	s.message = id
	if finished {
		if strings.TrimSpace(text) == "" || len(text) > forward.MaxAdapterMetadata {
			return "", errInvalidOutput
		}
		s.answered = true
		if len(s.text) != 0 {
			if string(s.text) != text {
				return "", errInvalidOutput
			}
			return "", nil
		}
	}
	if len(text) > forward.MaxAdapterMetadata-len(s.text) {
		return "", errEventTooLarge
	}
	s.text = append(s.text, text...)
	return text, nil
}

func (s *cozeReply) project(ev *protocolEvent, stream bool) (projectedChatChunk, error) {
	var out projectedChatChunk
	s.bytes += len(ev.raw)
	s.events++
	if s.events > 8192 || s.bytes > 8*forward.MaxAdapterMetadata {
		return out, errEventTooLarge
	}
	if ev.implicitEnd || ev.legacy || s.done {
		return out, errInvalidOutput
	}
	name := string(ev.name)
	if name == "" && len(ev.data) == 0 {
		return out, nil
	}
	if name == "done" {
		if !s.completed || !bytes.Equal(bytes.TrimSpace(ev.data), []byte(`"[DONE]"`)) {
			return out, errMissingTerminal
		}
		s.done = true
		text := ""
		if !stream {
			text = string(s.text)
		}
		return s.render(text, stream, true, s.usage)
	}
	if s.completed {
		return out, errInvalidOutput
	}
	switch name {
	case "error", "conversation.chat.failed", "conversation.chat.requires_action", "conversation.chat.canceled":
		return out, errUpstreamReported
	}
	body, ok := strictObject(ev.data)
	if !ok || body["error"] != nil || body["required_action"] != nil {
		return out, errInvalidOutput
	}
	if raw := body["last_error"]; raw != nil {
		failure, _ := raw.(map[string]any)
		if _, ok := vendorInteger(failure, "code", 0, 0); !ok {
			return out, errUpstreamReported
		}
	}
	switch name {
	case "conversation.chat.created", "conversation.chat.in_progress", "conversation.chat.completed":
		return out, s.chatEvent(name, body)
	case "conversation.message.delta", "conversation.message.completed":
		text, err := s.messageEvent(name, body)
		if err != nil || !stream || text == "" {
			return out, err
		}
		return s.render(text, true, false, nil)
	default:
		return out, errInvalidOutput
	}
}

func (a *cozeChatAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	state := a.reply(c)
	reader := acquireSSEReader4K(io.LimitReader(body, 8*forward.MaxAdapterMetadata+1))
	defer releaseSSEReader4K(reader)
	d := eventDecoder{br: reader}
	defer d.release()
	for {
		ev, err := d.next()
		if errors.Is(err, io.EOF) {
			return usage{}, 0, errMissingTerminal
		}
		if err != nil {
			return usage{}, 0, err
		}
		chunk, err := state.project(&ev, false)
		if err != nil {
			return usage{}, 0, err
		}
		if chunk.done {
			u, _, err := (openaiAdapter{}).pipeJSON(c, bytes.NewReader(chunk.data))
			return u, chunk.textBytes, err
		}
	}
}

func (a *cozeChatAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	state := a.reply(c)
	d := eventDecoder{br: acquireSSEReader4K(body)}
	defer releaseSSEReader4K(d.br)
	defer d.release()
	return pipeProjectedChat(c, body, &d, a.suppressUsage, func(ev *protocolEvent, tail bool) (projectedChatChunk, error) {
		if tail {
			// Only validated chat completion supplies usage. Never continue a reply
			// or grow an incomplete answer while draining after a disconnect.
			if string(ev.name) != "conversation.chat.completed" || !state.answered {
				return projectedChatChunk{}, nil
			}
			snapshot := state
			_, err := snapshot.project(ev, true)
			return projectedChatChunk{done: snapshot.completed, usage: snapshot.usage}, err
		}
		return state.project(ev, true)
	})
}
