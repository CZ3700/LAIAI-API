package relay

import (
	"encoding/json"
	"strings"

	"github.com/gin-gonic/gin"
)

type googleFunction struct {
	id, name string
	args     []byte
}
type googleBridge struct {
	delivered bool
	calls     map[int]*googleFunction
	bytes     int
	finish    string
	failed    bool
}

func (g *googleBridge) addTool(i int, id string, f chatWireFunction) error {
	if i < 0 || i >= maxChoiceCount || len(f.Arguments) > maxToolArgumentBytes-g.bytes {
		return errInvalidOutput
	}
	if g.calls == nil {
		g.calls = map[int]*googleFunction{}
	}
	current := g.calls[i]
	if current == nil {
		current = &googleFunction{}
		g.calls[i] = current
	}
	if id != "" {
		if current.id != "" && current.id != id {
			return errInvalidOutput
		}
		current.id = id
	}
	if f.Name != "" {
		if current.name != "" && current.name != f.Name {
			return errInvalidOutput
		}
		current.name = f.Name
	}
	g.bytes += len(f.Arguments)
	current.args = append(current.args, f.Arguments...)
	return nil
}

func (g *googleBridge) parts(part *chatWirePart, stream bool) ([]gin.H, error) {
	result := []gin.H{}
	if part == nil {
		return result, nil
	}
	reason := part.ReasoningContent
	if reason == "" {
		reason = part.Reasoning
	}
	if reason != "" {
		result = append(result, gin.H{"text": reason, "thought": true})
	}
	if presentJSON(part.Content) {
		var text string
		if json.Unmarshal(part.Content, &text) != nil {
			return nil, errInvalidOutput
		}
		if text != "" {
			result = append(result, gin.H{"text": text})
		}
	}
	if part.Refusal != "" {
		result = append(result, gin.H{"text": part.Refusal})
		g.finish = "SAFETY"
	}
	if part.FunctionCall != nil {
		if err := g.addTool(0, "", *part.FunctionCall); err != nil {
			return nil, err
		}
	}
	for i, tool := range part.Tools {
		if stream {
			i = tool.Index
		}
		if tool.Type != "" && tool.Type != "function" {
			return nil, errInvalidOutput
		}
		if err := g.addTool(i, tool.ID, tool.Function); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// A tool is one complete Part. Assemble separate indices, then emit in
// index order. Decode with UseNumber to preserve large integer arguments.
func (g *googleBridge) complete() ([]gin.H, error) {
	result := []gin.H{}
	ids := map[string]bool{}
	for i := range len(g.calls) {
		f := g.calls[i]
		if f == nil || f.name == "" || f.id != "" && ids[f.id] {
			return nil, errInvalidOutput
		}
		args, ok := strictObject(f.args)
		if !ok {
			return nil, errInvalidOutput
		}
		fn := gin.H{"name": f.name, "args": args}
		if f.id != "" {
			ids[f.id] = true
			fn["id"] = f.id
		}
		result = append(result, gin.H{"functionCall": fn})
	}
	return result, nil
}

func (w *geminiInboundWriter) sendGoogle(parts []gin.H, finish string, report *usage) error {
	out := gin.H{"modelVersion": w.model}
	if len(parts) > 0 || finish != "" {
		candidate := gin.H{"index": 0, "content": gin.H{"role": "model", "parts": parts}}
		if finish != "" {
			candidate["finishReason"] = finish
		}
		out["candidates"] = []gin.H{candidate}
	}
	if report != nil {
		out["usageMetadata"] = buildGeminiUsageMetadata(*report)
	}
	data, err := json.Marshal(out)
	if err != nil {
		return err
	}
	if w.stream {
		data = append(append([]byte("data: "), data...), '\n', '\n')
	} else {
		w.ResponseWriter.Header().Set("Content-Type", "application/json")
	}
	_, err = w.ResponseWriter.Write(data)
	if err == nil && len(parts) > 0 {
		w.bridge.delivered = true
	}
	return err
}

func (w *geminiInboundWriter) googleError() {
	if w.bridge.failed {
		return
	}
	w.bridge.failed = true
	if w.stream && w.ResponseWriter.Written() {
		_, _ = w.ResponseWriter.WriteString("data: {\"error\":{\"code\":502,\"status\":\"UNAVAILABLE\",\"message\":\"upstream stream ended abnormally\"}}\n\n")
		return
	}
	w.ResponseWriter.Header().Set("Content-Type", "application/json")
	w.ResponseWriter.WriteHeader(502)
	_, _ = w.ResponseWriter.WriteString(`{"error":{"code":502,"status":"UNAVAILABLE","message":"invalid upstream response"}}`)
}

// The Chat adapter canonicalizes SSE lines before the protocol writer.
// Never publish a tool or STOP from incomplete argument fragments.
func (w *geminiInboundWriter) drainSSE() {
	for !w.bridge.failed {
		line, err := w.sseBuf.ReadString('\n')
		if err != nil {
			if line != "" {
				w.sseBuf.WriteString(line)
			}
			return
		}
		s, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		data := strings.TrimSpace(s)
		if data == "" || data == "[DONE]" {
			continue
		}
		if !w.consumeGoogle([]byte(data), true) {
			w.googleError()
			return
		}
	}
}

func (w *geminiInboundWriter) consumeGoogle(data []byte, stream bool) bool {
	var f chatWireFrame
	if json.Unmarshal(data, &f) != nil || presentJSON(f.Error) || f.Type == "error" || len(f.Choices) > 1 {
		return false
	}
	var report *usage
	if presentJSON(f.Usage) {
		report = new(usage)
		if json.Unmarshal(f.Usage, report) != nil {
			return false
		}
	}
	var part *chatWirePart
	if len(f.Choices) > 0 {
		ch := f.Choices[0]
		if ch.Index != 0 {
			return false
		}
		part = ch.Message
		if stream {
			part = ch.Delta
		}
		if ch.FinishReason != "" {
			w.bridge.finish = mapOpenAIFinishToGemini(ch.FinishReason)
		}
	} else if !stream {
		return false
	}
	parts, err := w.bridge.parts(part, stream)
	if err != nil {
		return false
	}
	if stream {
		if len(parts) > 0 || report != nil {
			return w.sendGoogle(parts, "", report) == nil
		}
		return true
	}
	tools, err := w.bridge.complete()
	if err != nil {
		return false
	}
	if w.bridge.finish == "" {
		w.bridge.finish = "STOP"
	}
	return w.sendGoogle(append(parts, tools...), w.bridge.finish, report) == nil
}
