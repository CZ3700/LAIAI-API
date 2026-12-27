package relay

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/gin-gonic/gin"
)

// GenerateContent and Interactions share transport and metering but have
// different wire grammars, terminal conditions and state scopes.
type googleNativeAdapter struct {
	geminiAdapter
	env *protocolEnvelope
}

type googleOutput struct {
	id                        string
	expected                  int
	content, tools, finished  map[int]bool
	blocked, final, delivered bool
	trailingUsage             bool
	steps                     map[int]string
	seenSteps                 map[int]bool
	stepOutput                bool
	u                         usage
}

func newGoogleOutput(c *gin.Context) *googleOutput {
	return &googleOutput{
		expected: max(1, c.GetInt(chatChoiceCountKey)), content: map[int]bool{}, tools: map[int]bool{}, finished: map[int]bool{},
		u: usage{missingInput: true, missingOutput: true}, steps: map[int]string{}, seenSteps: map[int]bool{},
	}
}

func (s *googleOutput) identify(id string) bool {
	if id == "" || len(id) > 512 || s.id != "" && s.id != id {
		return false
	}
	s.id = id
	return true
}

// Both Google protocols expose thought tokens separately from visible
// candidates. Some compatible endpoints report them inside the output
// count. Use the independently supplied total to disambiguate that case.
func (s *googleOutput) report(raw any, interaction bool) error {
	if raw == nil {
		return nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return errInvalidOutput
	}
	fields := []string{"promptTokenCount", "candidatesTokenCount", "cachedContentTokenCount", "thoughtsTokenCount", "totalTokenCount", "toolUsePromptTokenCount"}
	if interaction {
		fields = []string{"total_input_tokens", "total_output_tokens", "total_cached_tokens", "total_thought_tokens", "total_tokens", "total_tool_use_tokens"}
	}
	var n [6]int64
	var given [6]bool
	for i, name := range fields {
		if _, present := obj[name]; !present {
			continue
		}
		if n[i], ok = vendorInteger(obj, name, 0, 1<<42); !ok {
			return errInvalidOutput
		}
		given[i] = true
	}
	if given[2] && given[0] && n[2] > n[0] {
		return errInvalidOutput
	}
	input, output := n[0]+n[5], n[1]+n[3]
	if given[4] && given[0] && given[1] && n[4] != input+output {
		if n[4] == input+n[1] && n[3] <= n[1] {
			output = n[1]
		} else {
			return errInvalidOutput
		}
	}
	if given[0] {
		s.u.PromptTokens = input
		s.u.missingInput = false
	}
	if given[1] || given[3] {
		s.u.CompletionTokens = output
		s.u.missingOutput = false
	}
	if given[2] {
		s.u.PromptTokensDetails.CachedTokens = n[2]
	}
	if given[3] {
		s.u.CompletionTokensDetails.ReasoningTokens = n[3]
	}
	s.u.Present = !s.u.missingInput || !s.u.missingOutput
	return nil
}

func googleOutputPart(p map[string]any) (bool, bool, error) {
	if p == nil || p["error"] != nil {
		return false, false, errInvalidOutput
	}
	if sig, ok := p["thoughtSignature"]; ok && !nonblank(sig) {
		return false, false, errInvalidOutput
	}
	if t, ok := p["text"]; ok {
		text, ok := t.(string)
		if !ok {
			return false, false, errInvalidOutput
		}
		return text != "", false, nil
	}
	if val, ok := p["functionCall"]; ok {
		f, ok := val.(map[string]any)
		if !ok || !nonblank(f["name"]) {
			return false, false, errInvalidOutput
		}
		if _, ok := f["args"].(map[string]any); !ok && f["args"] != nil {
			return false, false, errInvalidOutput
		}
		return true, true, nil
	}
	for _, key := range []string{"inlineData", "fileData", "executableCode", "codeExecutionResult", "functionResponse"} {
		if obj, ok := p[key].(map[string]any); ok && len(obj) > 0 {
			return true, false, nil
		}
	}
	// A detached signature can accompany an already delivered part but
	// cannot establish that a candidate has content.
	return false, false, nil
}

func (s *googleOutput) generate(obj map[string]any, e *protocolEvent) error {
	if obj["error"] != nil {
		return errUpstreamReported
	}
	if obj["responseId"] != nil && !s.identify(stringValue(obj["responseId"])) {
		return errInvalidOutput
	}
	candidates, ok := obj["candidates"].([]any)
	if !ok && obj["candidates"] != nil {
		return errInvalidOutput
	}
	if s.final {
		if s.trailingUsage || obj["usageMetadata"] == nil || len(candidates) > 0 || obj["promptFeedback"] != nil {
			return errInvalidOutput
		}
		s.trailingUsage = true
	}
	if err := s.report(obj["usageMetadata"], false); err != nil {
		return err
	}
	if feedback, _ := obj["promptFeedback"].(map[string]any); feedback != nil && nonblank(feedback["blockReason"]) {
		if len(candidates) > 0 || len(s.content) > 0 || len(s.finished) > 0 {
			return errInvalidOutput
		}
		s.blocked, s.final = true, true
		s.u.FinishReason = "content_filter"
		e.kind = eventIncomplete
		return nil
	}
	if len(candidates) == 0 && obj["usageMetadata"] == nil && obj["promptFeedback"] == nil {
		return errInvalidOutput
	}
	seen := map[int]bool{}
	for _, raw := range candidates {
		cand, ok := raw.(map[string]any)
		if !ok || cand["error"] != nil {
			return errInvalidOutput
		}
		idx := 0
		if _, present := cand["index"]; present {
			n, ok := vendorInteger(cand, "index", 0, int64(s.expected-1))
			if !ok {
				return errInvalidOutput
			}
			idx = int(n)
		} else if s.expected > 1 {
			return errInvalidOutput
		}
		if seen[idx] || s.finished[idx] {
			return errInvalidOutput
		}
		seen[idx] = true
		if content, ok := cand["content"].(map[string]any); ok {
			if role := stringValue(content["role"]); role != "" && role != "model" {
				return errInvalidOutput
			}
			parts, _ := content["parts"].([]any)
			for _, raw := range parts {
				p, _ := raw.(map[string]any)
				visible, tool, err := googleOutputPart(p)
				if err != nil {
					return err
				}
				if visible {
					s.content[idx] = true
					e.kind = eventDelta
				}
				if tool {
					s.tools[idx] = true
					e.kind = eventTool
				}
			}
		}
		rawReason, present := cand["finishReason"]
		if !present {
			continue
		}
		reason := stringValue(rawReason)
		var finish string
		switch reason {
		case "STOP":
			if !s.content[idx] {
				return errInvalidOutput
			}
			finish = mapGeminiFinishReason(reason, s.tools[idx])
		case "MAX_TOKENS":
			finish = "length"
		case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
			finish = "content_filter"
		default:
			return errInvalidOutput
		}
		if idx == 0 {
			s.u.FinishReason = finish
		}
		s.finished[idx] = true
	}
	s.final = s.blocked || len(s.finished) == s.expected
	if s.final {
		e.kind = eventCompleted
	}
	return nil
}

func (a *googleNativeAdapter) accept(c *gin.Context, s *googleOutput, e *protocolEvent, stream bool) ([]byte, error) {
	obj, ok := strictObject(e.data)
	if !ok {
		return nil, errInvalidOutput
	}
	public := publicModel(c, "")
	if a.env.vendor.interactions {
		if err := s.interaction(obj, e, public, stream); err != nil {
			return nil, err
		}
	} else {
		if err := s.generate(obj, e); err != nil {
			return nil, err
		}
		if public != "" && obj["modelVersion"] != nil {
			obj["modelVersion"] = public
		}
	}
	return json.Marshal(obj)
}
func (a *googleNativeAdapter) complete(c *gin.Context, s *googleOutput) error {
	if !s.final {
		return errMissingTerminal
	}
	if a.env.vendor.interactions && a.env.store {
		id := interactionReference(a.env.vendor.version, s.id)
		if err := a.env.relay.putResponseBinding(c.Request.Context(), a.env, id, true); err != nil {
			return errInvalidOutput
		}
	}
	s.u.completed = true
	return nil
}
func (a *googleNativeAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, maxJSONResponseBytes)
	if err != nil {
		return usage{}, 0, errStreamReadFail
	}
	s := newGoogleOutput(c)
	data, err := a.accept(c, s, &protocolEvent{data: raw}, false)
	if err == nil {
		err = a.complete(c, s)
	}
	if err != nil {
		return usage{}, 0, err
	}
	c.Header("Content-Type", "application/json")
	n, err := c.Writer.Write(data)
	if err != nil {
		err = errors.Join(errClientDelivery, err)
	}
	return s.u, n, err
}

func (a *googleNativeAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	s := newGoogleOutput(c)
	count := 0
	write := func(frame []byte) error {
		n, err := c.Writer.Write(frame)
		count += n
		if err != nil {
			return errors.Join(errClientDelivery, err)
		}
		c.Writer.Flush()
		return nil
	}
	// At most the final candidate and a single usage-only trailer can be
	// pending. Do not publish them before a clean ending.
	var pending [][]byte
	err := pumpProtocol(c.Request.Context(), body, c.Writer, func(e *protocolEvent) error {
		if len(e.data) == 0 {
			return nil
		}
		if e.implicitEnd {
			return errMissingTerminal
		}
		data, err := a.accept(c, s, e, true)
		if err != nil {
			return err
		}
		var frame []byte
		if a.env.vendor.interactions && len(e.name) > 0 {
			frame = append(frame, "event: "...)
			frame = append(frame, e.name...)
			frame = append(frame, '\n')
		}
		frame = append(frame, "data: "...)
		frame = append(frame, data...)
		frame = append(frame, '\n', '\n')
		if s.final {
			if len(pending) >= 2 {
				return errInvalidOutput
			}
			pending = append(pending, frame)
			return nil
		}
		if err := write(frame); err != nil {
			return err
		}
		if e.kind.progresses() {
			s.delivered = true
		}
		return nil
	})
	if err == nil {
		err = a.complete(c, s)
	}
	if err != nil {
		s.u.metadataOnly = !s.delivered
		failure := "data: {\"error\":{\"code\":502,\"status\":\"UNAVAILABLE\",\"message\":\"upstream stream ended abnormally\"}}\n\n"
		if a.env.vendor.interactions {
			failure = "event: error\ndata: {\"event_type\":\"error\",\"error\":{\"code\":\"upstream_error\",\"message\":\"upstream stream ended abnormally\"}}\n\n"
		}
		return s.u, count, nativeStreamFailure(c, err, failure)
	}
	for _, frame := range pending {
		if err := write(frame); err != nil {
			return s.u, count, err
		}
	}
	return s.u, count, nil
}
