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
	fragments                 googleFragments
	id                        string
	expected                  int
	content                   map[int]bool
	finished                  map[int]string
	calls                     map[int]map[string]bool
	meter                     googleMeter
	blocked, final, delivered bool
	trailingUsage             bool
	steps                     map[int]string
	seenSteps                 map[int]bool
	stepOutput, doneMarker    bool
	toolCalls                 map[string]string
	activeCalls               map[int]*interactionCall
	u                         usage
}

func newGoogleOutput(c *gin.Context) *googleOutput {
	return googleOutputForChoices(c.GetInt(chatChoiceCountKey))
}

func googleOutputForChoices(expected int) *googleOutput {
	return &googleOutput{
		expected:  max(1, expected),
		content:   map[int]bool{},
		calls:     map[int]map[string]bool{},
		finished:  map[int]string{},
		u:         usage{missingInput: true, missingOutput: true},
		steps:     map[int]string{},
		seenSteps: map[int]bool{},
	}
}

func (s *googleOutput) identify(id string) bool {
	if id == "" || len(id) > 512 || s.id != "" && s.id != id {
		return false
	}
	s.id = id
	return true
}

type googleMeter struct {
	values           [6]int64
	present          [6]bool
	thoughtsIncluded bool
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
	// Cumulative snapshots can omit any unchanged field. Do not add
	// repeated counts or drop cached/thinking tokens at a partial trailer.
	n, given := s.meter.values, s.meter.present
	given[4] = false // only the current snapshot's total constrains its counts
	for i, name := range fields {
		if _, present := obj[name]; !present {
			continue
		}
		if n[i], ok = vendorInteger(obj, name, 0, 1<<42); !ok {
			return errInvalidOutput
		}
		if interaction && s.meter.present[i] && n[i] < s.meter.values[i] {
			return errInvalidOutput
		}
		given[i] = true
	}
	if given[2] && given[0] && n[2] > n[0] {
		return errInvalidOutput
	}
	counts := geminiUsage{CandidatesTokenCount: n[1], ThoughtsTokenCount: n[3]}
	input, output := n[0]+n[5], counts.completionTotal()
	included := s.meter.thoughtsIncluded
	if given[4] && given[0] && given[1] {
		switch n[4] {
		case input + output:
			if n[3] > 0 {
				included = false
			}
		case input + n[1]:
			included = true
		default:
			return errInvalidOutput
		}
	}
	if included {
		if n[3] > n[1] {
			return errInvalidOutput
		}
		output = n[1]
	}
	s.meter = googleMeter{values: n, present: given, thoughtsIncluded: included}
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
	if sig, ok := p["thought_signature"]; ok && (!nonblank(sig) || p["thoughtSignature"] != nil) {
		return false, false, errInvalidOutput
	}
	if thought, ok := p["thought"]; ok {
		if _, valid := thought.(bool); !valid {
			return false, false, errInvalidOutput
		}
	}
	fields := googlePartFields(p)
	if fields == 0 && detachedGoogleSignature(p) {
		return false, false, nil
	}
	if fields != 1 {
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
		if !ok || !validGoogleCall(f) {
			return false, false, errInvalidOutput
		}
		if args, exists := f["args"]; exists {
			if _, ok := args.(map[string]any); !ok {
				return false, false, errInvalidOutput
			}
		}
		for _, k := range []string{"partialArgs", "partial_args", "will_continue"} {
			if _, present := f[k]; present {
				return false, false, errInvalidOutput
			}
		}
		if more, present := f["willContinue"]; present && more != false {
			return false, false, errInvalidOutput
		}
		return true, true, nil
	}
	for _, key := range []string{"inlineData", "fileData", "executableCode", "codeExecutionResult", "functionResponse"} {
		if obj, ok := p[key].(map[string]any); ok && len(obj) > 0 {
			return true, false, nil
		}
	}
	return false, false, errInvalidOutput
}

func (s *googleOutput) rememberCall(idx int, p map[string]any) error {
	f, _ := p["functionCall"].(map[string]any)
	id := stringValue(f["id"])
	ids := s.calls[idx]
	if ids == nil {
		ids = map[string]bool{}
		s.calls[idx] = ids
	}
	if id == "" {
		id = geminiToolID(idx, len(ids))
	}
	if ids[id] || len(ids) >= 4096 {
		return errInvalidOutput
	}
	ids[id] = true
	return nil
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
		if len(candidates) > 0 || len(s.content) > 0 || len(s.finished) > 0 || len(s.fragments.active) > 0 {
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
	charged := false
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
		if seen[idx] || s.finished[idx] != "" {
			return errInvalidOutput
		}
		seen[idx] = true
		if raw, exists := cand["content"]; exists {
			content, ok := raw.(map[string]any)
			if !ok {
				return errInvalidOutput
			}
			if role := stringValue(content["role"]); role != "" && role != "model" {
				return errInvalidOutput
			}
			parts, ok := content["parts"].([]any)
			if !ok && content["parts"] != nil {
				return errInvalidOutput
			}
			for i, raw := range parts {
				p, _ := raw.(map[string]any)
				fn, _ := p["functionCall"].(map[string]any)
				_, partial := fn["partialArgs"]
				if partial || fn["willContinue"] == true || s.fragments.active[idx] != nil {
					if !charged {
						if err := s.fragments.charge(len(e.data)); err != nil {
							return err
						}
						charged = true
					}
					completed, err := s.fragments.fold(idx, p, fn)
					if err != nil {
						return err
					}
					if s.fragments.project {
						parts[i] = completed
					}
					if completed == nil {
						e.kind, e.held = eventTool, true
						continue
					}
					p = completed
				}
				visible, tool, err := googleOutputPart(p)
				if err != nil {
					return err
				}
				if visible {
					s.content[idx] = true
					e.kind = eventDelta
				}
				if tool {
					if err := s.rememberCall(idx, p); err != nil {
						return err
					}
					e.kind = eventTool
				}
			}
		}
		rawReason, present := cand["finishReason"]
		if !present {
			continue
		}
		if s.fragments.active[idx] != nil {
			return errInvalidOutput
		}
		reason := stringValue(rawReason)
		finish := mapGeminiFinishReason(reason, len(s.calls[idx]) > 0)
		if finish == "" || reason == "STOP" && !s.content[idx] {
			return errInvalidOutput
		}
		if idx == 0 {
			s.u.FinishReason = finish
		}
		s.finished[idx] = finish
	}
	s.final = s.blocked || len(s.finished) == s.expected
	if s.final {
		e.content = e.kind.hasContent()
		e.kind = eventCompleted
	}
	return nil
}

func (a *googleNativeAdapter) accept(c *gin.Context, s *googleOutput, e *protocolEvent, stream bool) ([]byte, error) {
	if a.env.vendor.interactions && stream && string(e.data) == "[DONE]" {
		if !s.acceptDone(string(e.name)) {
			return nil, errInvalidOutput
		}
		return e.data, nil
	}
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
	s.fragments.stream = true
	defer s.fragments.release()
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
	// Withhold an executable call and all subsequent frames until we
	// have validated every candidate, any usage trailer and the stream EOF.
	var pending eventBuffer
	defer pending.release()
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
		if s.final || len(s.calls) > 0 || len(s.fragments.active) > 0 || len(pending.raw) > 0 || len(s.toolCalls) > 0 {
			e.held = true
			return pending.append(frame)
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
		s.failedStream()
		failure := "data: {\"error\":{\"code\":502,\"status\":\"UNAVAILABLE\",\"message\":\"upstream stream ended abnormally\"}}\n\n"
		if a.env.vendor.interactions {
			failure = "event: error\ndata: {\"event_type\":\"error\",\"error\":{\"code\":\"upstream_error\",\"message\":\"upstream stream ended abnormally\"}}\n\n"
		}
		return s.u, count, nativeStreamFailure(c, err, failure)
	}
	if len(pending.raw) > 0 {
		err := write(pending.raw)
		publishHeldFrames(c.Request.Context(), err == nil)
		if err != nil {
			return s.u, count, err
		}
	}
	return s.u, count, nil
}

func (s *googleOutput) failedStream() {
	if !s.delivered {
		// A usage trailer by itself is not delivery. A rejected call must
		// release its funding even when the supplier included token counts.
		s.u = usage{metadataOnly: true}
	}
}
