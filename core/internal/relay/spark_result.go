package relay

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"github.com/gin-gonic/gin"
)

type sparkState struct {
	sid       string
	seq       int64
	wireBytes int
	done      bool
}

// Only validated text and counters cross the transport boundary. Provider
// session identifiers, errors and intermediate metadata are never forwarded.
type sparkPart struct {
	Text  string          `json:"t"`
	Usage json.RawMessage `json:"u,omitempty"`
}

func sparkCounts(payload map[string]any) (json.RawMessage, error) {
	usage, _ := payload["usage"].(map[string]any)
	detail, _ := usage["text"].(map[string]any)
	input, validIn := intBound(detail, "prompt_tokens", 0, 1<<30)
	output, validOut := intBound(detail, "completion_tokens", 0, 1<<30)
	total, validTotal := intBound(detail, "total_tokens", 0, 1<<31)
	if !validIn || !validOut || !validTotal || total != input+output {
		return nil, errInvalidOutput
	}
	if _, has := detail["question_tokens"]; has {
		if _, ok := intBound(detail, "question_tokens", 0, input); !ok {
			return nil, errInvalidOutput
		}
	}
	return json.Marshal(gin.H{"prompt_tokens": input, "completion_tokens": output, "total_tokens": total})
}

func (s *sparkState) accept(raw []byte) (sparkPart, error) {
	var part sparkPart
	if s.done {
		return part, errInvalidOutput
	}
	if s.wireBytes+len(raw) > 32<<20 || s.seq >= 65536 || len(raw) > 1<<20 {
		return part, errEventTooLarge
	}
	frame, ok := strictObject(raw)
	if !ok {
		return part, errInvalidOutput
	}
	header, _ := frame["header"].(map[string]any)
	code, valid := intBound(header, "code", 0, 1<<31)
	if !valid {
		return part, errInvalidOutput
	}
	if code != 0 {
		return part, errUpstreamReported
	}
	sid, _ := header["sid"].(string)
	status, valid := intBound(header, "status", 0, 2)
	if !valid || strings.TrimSpace(sid) == "" || len(sid) > 256 || s.seq > 0 && s.sid != sid || s.seq == 0 && status == 1 || s.seq != 0 && status == 0 {
		return part, errInvalidOutput
	}
	payload, _ := frame["payload"].(map[string]any)
	choices, _ := payload["choices"].(map[string]any)
	if _, ok := intBound(choices, "status", status, status); !ok {
		return part, errInvalidOutput
	}
	if _, ok := intBound(choices, "seq", s.seq, s.seq); !ok {
		return part, errInvalidOutput
	}
	texts, _ := choices["text"].([]any)
	if len(texts) != 1 || !chatHasOnlyFields(payload, "choices", "usage") || !chatHasOnlyFields(choices, "status", "seq", "text") {
		return part, errInvalidOutput
	}
	msg, _ := texts[0].(map[string]any)
	content, ok := msg["content"].(string)
	if !ok || msg["role"] != "assistant" || !chatHasOnlyFields(msg, "role", "content", "index") {
		return part, errInvalidOutput
	}
	if _, ok := intBound(msg, "index", 0, 0); !ok {
		return part, errInvalidOutput
	}
	if status == 2 {
		usage, err := sparkCounts(payload)
		if err != nil {
			return part, err
		}
		part.Usage = usage
	} else if _, has := payload["usage"]; has {
		return part, errInvalidOutput
	}
	part.Text = content
	s.sid = sid
	s.seq++
	s.wireBytes += len(raw)
	s.done = status == 2
	return part, nil
}

func (a *sparkAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	d := json.NewDecoder(body)
	var content strings.Builder
	for {
		var part sparkPart
		if err := d.Decode(&part); err != nil {
			return usage{}, 0, err
		}
		if content.Len()+len(part.Text) > 8<<20 {
			return usage{}, 0, errEventTooLarge
		}
		content.WriteString(part.Text)
		if part.Usage == nil {
			continue
		}
		s := newAppChatReply(c, false)
		out, err := s.render(content.String(), false, true, part.Usage)
		if err != nil {
			return usage{}, 0, err
		}
		u, _, err := (openaiAdapter{}).pipeJSON(c, bytes.NewReader(out.data))
		return u, out.textBytes, err
	}
}

func (a *sparkAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	d := chatLineDecoder{br: acquireSSEReader4K(body)}
	defer releaseSSEReader4K(d.br)
	defer d.release()
	s := newAppChatReply(c, a.suppress)
	return pipeProjectedChat(c, body, &d, a.suppress, func(ev *protocolEvent, tail bool) (projectedChatChunk, error) {
		var part sparkPart
		if err := json.Unmarshal(ev.data, &part); err != nil {
			return projectedChatChunk{}, errInvalidOutput
		}
		if part.Text == "" && part.Usage == nil {
			return projectedChatChunk{}, nil
		}
		active := &s
		if tail {
			copy := s
			active = &copy
		}
		return active.render(part.Text, true, part.Usage != nil, part.Usage)
	})
}
