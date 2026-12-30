package relay

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// Native and translated replies share the same strict parser, usage
// reconciliation, candidate boundaries and decision to commit tool calls.
// Only the wire rendering differs.
type googleChat struct {
	*googleOutput
	sequence map[int]int
	role     map[int]bool
	pending  eventBuffer
}

func newGoogleChat(c *gin.Context) *googleChat {
	return &googleChat{googleOutput: newGoogleOutput(c), sequence: map[int]int{}, role: map[int]bool{}}
}

func (g *googleChat) project(e *protocolEvent, stream bool) (map[string]any, []gin.H, error) {
	obj, ok := strictObject(e.data)
	if !ok {
		return nil, nil, errInvalidOutput
	}
	if err := g.generate(obj, e); err != nil {
		return nil, nil, err
	}
	if g.blocked {
		return obj, []gin.H{{"index": 0, "message": gin.H{"role": "assistant", "content": ""}, "finish_reason": "content_filter"}}, nil
	}
	candidates, _ := obj["candidates"].([]any)
	choices := make([]gin.H, 0, len(candidates))
	for _, raw := range candidates {
		cand, _ := raw.(map[string]any)
		idx64, _ := optionalBound(cand, "index", 0, 0, maxChoiceCount-1)
		idx := int(idx64)
		content, _ := cand["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		var text, reason strings.Builder
		var calls []gin.H
		for _, raw := range parts {
			p, _ := raw.(map[string]any)
			if p == nil {
				continue
			} // incomplete tool part held by generate
			if fn, ok := p["functionCall"].(map[string]any); ok {
				seq := g.sequence[idx]
				id := stringValue(fn["id"])
				if id == "" {
					id = geminiToolID(idx, seq)
				}
				args := "{}"
				if a, ok := fn["args"]; ok {
					data, err := json.Marshal(a)
					if err != nil {
						return nil, nil, errInvalidOutput
					}
					args = string(data)
				}
				call := gin.H{"type": "function", "id": id, "function": gin.H{"name": fn["name"], "arguments": args}}
				// Keep the opaque signature on its original call only. A
				// parallel group can have just one signed call.
				sig := stringValue(p["thoughtSignature"])
				if sig == "" {
					sig = stringValue(p["thought_signature"])
				}
				if sig != "" {
					call["extra_content"] = gin.H{"google": gin.H{"thought_signature": sig}}
				}
				if stream {
					call["index"] = seq
				}
				calls = append(calls, call)
				g.sequence[idx]++
			} else if err := renderGeminiPart(p, &text, &reason); err != nil {
				return nil, nil, err
			}
		}
		msg := gin.H{}
		if stream && text.Len() == 0 && reason.Len() == 0 && len(calls) == 0 {
			continue
		}
		if !g.role[idx] {
			msg["role"] = "assistant"
			g.role[idx] = true
		}
		if text.Len() > 0 || !stream {
			msg["content"] = text.String()
		}
		if reason.Len() > 0 {
			msg["reasoning_content"] = reason.String()
		}
		if len(calls) > 0 {
			msg["tool_calls"] = calls
			if text.Len() == 0 && !stream {
				msg["content"] = nil
			}
		}
		if stream {
			choices = append(choices, gin.H{"index": idx, "delta": msg})
		} else {
			choices = append(choices, gin.H{"index": idx, "message": msg, "finish_reason": g.finished[idx]})
		}
	}
	return obj, choices, nil
}

func renderGeminiPart(p map[string]any, text, reasoning *strings.Builder) error {
	switch {
	case p["text"] != nil:
		if p["thought"] == true {
			reasoning.WriteString(stringValue(p["text"]))
		} else {
			text.WriteString(stringValue(p["text"]))
		}
	case p["inlineData"] != nil:
		inline, _ := p["inlineData"].(map[string]any)
		mime, data := stringValue(inline["mimeType"]), stringValue(inline["data"])
		if data == "" {
			return errInvalidOutput
		}
		if mime == "" {
			mime = "application/octet-stream"
		}
		fmt.Fprintf(text, "\n![](data:%s;base64,%s)\n", mime, data)
	case p["executableCode"] != nil:
		code, _ := p["executableCode"].(map[string]any)
		if !nonblank(code["code"]) {
			return errInvalidOutput
		}
		fmt.Fprintf(text, "\n```%s\n%s\n```\n", strings.ToLower(stringValue(code["language"])), code["code"])
	case p["codeExecutionResult"] != nil:
		result, _ := p["codeExecutionResult"].(map[string]any)
		out, ok := result["output"].(string)
		if !ok {
			return errInvalidOutput
		}
		fmt.Fprintf(text, "\n```\n%s\n```\n", out)
	case detachedGoogleSignature(p):
		// Signatures do not constitute visible output.
	default:
		return errInvalidOutput
	}
	return nil
}

func (geminiAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, maxJSONResponseBytes)
	if err != nil {
		return usage{}, 0, errStreamReadFail
	}
	g := newGoogleChat(c)
	obj, choices, err := g.project(&protocolEvent{data: raw}, false)
	if err != nil {
		return usage{}, 0, err
	}
	if !g.final {
		return usage{}, 0, errMissingTerminal
	}
	result := gin.H{"id": "chatcmpl-gemini", "object": "chat.completion", "model": publicModel(c, stringValue(obj["modelVersion"])), "choices": choices}
	if g.u.Present {
		result["usage"] = chatTokenReport(g.u)
	}
	if g.blocked {
		feedback, _ := obj["promptFeedback"].(map[string]any)
		result["promptFeedback"] = gin.H{"blockReason": feedback["blockReason"]}
	}
	c.JSON(http.StatusOK, result)
	g.u.completed = true
	return g.u, len(raw), nil
}

func (geminiAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	sink := chunkSink{w: c.Writer}
	stamp := chatChunkIdentity(c)
	g := newGoogleChat(c)
	g.fragments.stream, g.fragments.project = true, true
	defer g.fragments.release()
	defer g.pending.release()
	err := pumpProtocol(c.Request.Context(), body, c.Writer, func(e *protocolEvent) error {
		if len(e.data) == 0 {
			return nil
		}
		_, choices, err := g.project(e, true)
		// Legacy Chat gateways can end a fully delimited text terminal
		// with LF. This does not complete missing candidates or tool calls.
		if e.implicitEnd && (!g.final || len(g.calls) > 0) {
			return errMissingTerminal
		}
		if err != nil {
			return err
		}
		if g.blocked || len(choices) == 0 {
			return nil
		}
		chunk := stamp(gin.H{"object": "chat.completion.chunk", "choices": choices})
		if len(g.calls) > 0 || len(g.fragments.active) > 0 {
			data, err := marshalJSON(chunk)
			if err != nil {
				return errInvalidOutput
			}
			e.held = true
			for _, p := range [][]byte{sseDataPrefixBytes, data, []byte("\n\n")} {
				if err := g.pending.append(p); err != nil {
					return err
				}
			}
			return nil
		}
		sink.emit(chunk)
		if sink.err == nil {
			g.delivered = true
		}
		return sink.err
	})
	if err == nil && !g.final {
		err = errMissingTerminal
	}
	if err != nil {
		g.failedStream()
		return g.u, sink.n, endStream(c, err)
	}
	if len(g.pending.raw) > 0 {
		sink.write(g.pending.raw)
		publishHeldFrames(c.Request.Context(), sink.err == nil)
	}
	final := make([]gin.H, 0, g.expected)
	if g.blocked {
		g.expected = 1
		g.finished[0] = "content_filter"
	}
	for i := range g.expected {
		final = append(final, gin.H{"index": i, "delta": gin.H{}, "finish_reason": g.finished[i]})
	}
	g.u.completed = true
	last := stamp(gin.H{"object": "chat.completion.chunk", "choices": final})
	if g.u.Present {
		last["usage"] = chatTokenReport(g.u)
	}
	sink.emit(last)
	sink.done()
	return g.u, sink.n, sink.err
}
