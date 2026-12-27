package relay

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
)

type legacyTextReply struct {
	appChatReply
	id           string
	nextSentence int64
}

func legacyTextCounts(raw any) ([]byte, error) {
	counts, _ := raw.(map[string]any)
	input, inOK := intBound(counts, "prompt_tokens", 0, 1<<30)
	output, outOK := intBound(counts, "completion_tokens", 0, 1<<30)
	total, totalOK := intBound(counts, "total_tokens", 0, 1<<31)
	if !inOK || !outOK || !totalOK || total != input+output {
		return nil, errInvalidOutput
	}
	return json.Marshal(gin.H{"prompt_tokens": input, "completion_tokens": output, "total_tokens": total})
}

func (s *legacyTextReply) wenxin(raw []byte, stream bool) (projectedChatChunk, error) {
	frame, ok := strictObject(raw)
	_, hasError := frame["error_code"]
	text, textOK := frame["result"].(string)
	id, _ := frame["id"].(string)
	ended, terminalOK := frame["is_end"].(bool)
	if !ok || hasError || frame["error"] != nil || frame["error_msg"] != nil ||
		frame["function_call"] != nil || frame["tool_calls"] != nil || frame["need_clear_history"] == true ||
		frame["is_truncated"] == true || !textOK || !terminalOK || (!stream && !ended) || !nonblank(id) || s.id != "" && s.id != id {
		return projectedChatChunk{}, errInvalidOutput
	}
	if _, has := frame["sentence_id"]; stream || has {
		if _, valid := intBound(frame, "sentence_id", s.nextSentence, s.nextSentence); !valid {
			return projectedChatChunk{}, errInvalidOutput
		}
	}
	s.nextSentence++
	s.id = id
	var counts []byte
	if v, has := frame["usage"]; has || ended {
		var err error
		counts, err = legacyTextCounts(v)
		if err != nil {
			return projectedChatChunk{}, err
		}
	}
	if text == "" && !ended {
		return projectedChatChunk{}, nil
	}
	return s.render(text, stream, ended, counts)
}

func (s *legacyTextReply) zhipuTerminal(data map[string]any, stream bool) (projectedChatChunk, error) {
	if !nonblank(data["task_id"]) || data["task_status"] != "SUCCESS" || data["error"] != nil {
		return projectedChatChunk{}, errInvalidOutput
	}
	counts, err := legacyTextCounts(data["usage"])
	if err != nil {
		return projectedChatChunk{}, err
	}
	var text string
	if !stream {
		choices, _ := data["choices"].([]any)
		if len(choices) != 1 {
			return projectedChatChunk{}, errInvalidOutput
		}
		msg, _ := choices[0].(map[string]any)
		if msg["role"] != "assistant" || !chatHasOnlyFields(msg, "role", "content") {
			return projectedChatChunk{}, errInvalidOutput
		}
		text, _ = msg["content"].(string)
	}
	return s.render(text, stream, true, counts)
}

func (s *legacyTextReply) single(converter string, raw []byte, stream bool) (projectedChatChunk, error) {
	if converter == ConverterToWenxin {
		return s.wenxin(raw, stream)
	}
	root, ok := strictObject(raw)
	if !ok || root["error"] != nil {
		return projectedChatChunk{}, errInvalidOutput
	}
	switch converter {
	case ConverterToZhipuV3:
		if _, valid := intBound(root, "code", 200, 200); !valid || root["success"] != true {
			return projectedChatChunk{}, errInvalidOutput
		}
		data, _ := root["data"].(map[string]any)
		return s.zhipuTerminal(data, false)
	case ConverterToPalm:
		candidates, _ := root["candidates"].([]any)
		if len(candidates) != 1 || root["filters"] != nil {
			return projectedChatChunk{}, errInvalidOutput
		}
		candidate, _ := candidates[0].(map[string]any)
		if candidate["author"] != "1" || !chatHasOnlyFields(candidate, "author", "content", "citationMetadata") {
			return projectedChatChunk{}, errInvalidOutput
		}
		text, _ := candidate["content"].(string)
		return s.render(text, stream, true, nil)
	}
	return projectedChatChunk{}, errInvalidOutput
}

// Zhipu v3 puts the terminal JSON in a nonstandard meta field. Reject
// ambiguous events and retain newlines between multiple data lines.
type zhipuV3Reader struct{ *eventDecoder }

func (d zhipuV3Reader) next() (protocolEvent, error) {
	ev, err := d.eventDecoder.next()
	if err != nil {
		return ev, err
	}
	names := 0
	var meta []byte
	for line := range bytes.SplitSeq(ev.raw, []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		key, value, _ := bytes.Cut(line, []byte{':'})
		switch string(key) {
		case "event":
			names++
		case "meta":
			if meta != nil {
				return ev, errInvalidOutput
			}
			meta = bytes.TrimSpace(value)
			if len(meta) == 0 {
				return ev, errInvalidOutput
			}
		}
	}
	if names > 1 || (meta != nil) != (string(ev.name) == "finish") {
		return ev, errInvalidOutput
	}
	if meta != nil {
		if len(ev.data) > 0 && !bytes.Equal(ev.data, sseDoneMarkerBytes) {
			return ev, errInvalidOutput
		}
		ev.data = meta
	}
	return ev, nil
}

func (s *legacyTextReply) stream(converter string, ev *protocolEvent) (projectedChatChunk, error) {
	switch converter {
	case ConverterToWenxin:
		if len(ev.name) != 0 && string(ev.name) != "message" {
			return projectedChatChunk{}, errInvalidOutput
		}
		return s.wenxin(ev.data, true)
	case ConverterToZhipuV3:
		switch string(ev.name) {
		case "add":
			if len(ev.data) == 0 {
				return projectedChatChunk{}, nil
			}
			return s.render(string(ev.data), true, false, nil)
		case "finish":
			data, ok := strictObject(ev.data)
			if !ok {
				return projectedChatChunk{}, errInvalidOutput
			}
			return s.zhipuTerminal(data, true)
		}
	case ConverterToPalm:
		return s.single(converter, ev.data, true)
	}
	return projectedChatChunk{}, errInvalidOutput
}

func (a *legacyTextAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, forward.MaxAdapterMetadata)
	if err != nil {
		return usage{}, 0, errStreamReadFail
	}
	state := legacyTextReply{appChatReply: newAppChatReply(c, false)}
	item, err := state.single(a.converter, raw, false)
	if err != nil {
		return usage{}, 0, err
	}
	u, _, err := (openaiAdapter{}).pipeJSON(c, bytes.NewReader(item.data))
	return u, item.textBytes, err
}

// A compatible generateMessage server returns exactly one complete JSON
// response. Do not expose any bytes before its shape and EOF are known.
type palmMessageReader struct{ body io.Reader }

func (d *palmMessageReader) next() (protocolEvent, error) {
	if d.body == nil {
		return protocolEvent{}, io.EOF
	}
	raw, err := readResponseBody(d.body, forward.MaxAdapterMetadata)
	d.body = nil
	if err != nil {
		return protocolEvent{}, errStreamReadFail
	}
	return protocolEvent{data: raw, kind: eventMetadata}, nil
}

func (a *legacyTextAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	state := legacyTextReply{appChatReply: newAppChatReply(c, a.suppress)}
	var reader protocolFrameReader
	if a.converter == ConverterToPalm {
		reader = &palmMessageReader{body: body}
	} else {
		d := &eventDecoder{br: acquireSSEReader4K(body)}
		defer releaseSSEReader4K(d.br)
		defer d.release()
		reader = d
		if a.converter == ConverterToZhipuV3 {
			reader = zhipuV3Reader{d}
		}
	}
	return pipeProjectedChat(c, body, reader, a.suppress, func(ev *protocolEvent, tail bool) (projectedChatChunk, error) {
		if tail {
			snapshot := state
			return snapshot.stream(a.converter, ev)
		}
		return state.stream(a.converter, ev)
	})
}
