package relay

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/laiai/laiai-next/core/internal/identity"
)

// Use an operation-specific reference, with an independent discriminator
// on the binding as well. The upstream sees its original opaque ID only.
func interactionReference(version, id string) string {
	return protocolDigest("interactions", version, id)
}

func validInteractionID(id string) bool {
	if id == "" || len(id) > 512 {
		return false
	}
	for _, b := range id {
		if b <= 32 || b >= 127 {
			return false
		}
	}
	return true
}

// Interactions accepts native snake case and the original compatibility
// spelling. The projection and the upstream must see one output ceiling.
// Do not normalize nested schemas or rewrite the native request to check it.
func interactionControls(in map[string]any) bool {
	if googleCollision(in, "generationConfig", "generation_config") || googleCollision(in, "systemInstruction", "system_instruction") {
		return false
	}
	var gen map[string]any
	if raw, exists := firstMapAny(in, "generationConfig", "generation_config"); exists {
		var ok bool
		gen, ok = raw.(map[string]any)
		if !ok {
			return false
		}
	}
	seen := false
	for _, scope := range []map[string]any{in, gen} {
		if googleCollision(scope, "topP", "top_p") || googleCollision(scope, "thinkingConfig", "thinking_config") {
			return false
		}
		for _, key := range []string{"maxOutputTokens", "max_output_tokens"} {
			if _, ok := scope[key]; !ok {
				continue
			}
			if _, valid := vendorInteger(scope, key, 1, maxOutputTokensCeiling); seen || !valid {
				return false
			}
			seen = true
		}
	}
	return true
}

func (v *vendorIngress) inspectInteraction() bool {
	in := v.input
	if !validGoogleModel(v.model) || !interactionControls(in) || in["background"] == true || in["agent"] != nil || in["contents"] != nil || in["steps"] != nil {
		return false
	}
	for _, name := range []string{"store", "stream", "background"} {
		if raw, exists := in[name]; exists {
			if _, ok := raw.(bool); !ok {
				return false
			}
		}
	}
	switch input := in["input"].(type) {
	case string:
		if strings.TrimSpace(input) == "" {
			return false
		}
	case []any:
		if len(input) == 0 {
			return false
		}
		for _, x := range input {
			step, ok := x.(map[string]any)
			if !ok {
				if !nonblank(x) {
					return false
				}
				continue
			}
			if step["thoughtSignature"] != nil || step["thought_signature"] != nil {
				return false
			}
			if step["type"] != nil {
				v.nativeOnly("input")
			}
			if step["type"] == "thought" && step["signature"] != nil && !nonblank(step["signature"]) {
				return false
			}
		}
	default:
		return false
	}
	if prev, exists := in["previous_interaction_id"]; exists {
		if !validInteractionID(stringValue(prev)) {
			return false
		}
		v.nativeOnly("previous_interaction_id")
	}
	for k := range in {
		switch k {
		case "input", "model", "stream", "system_instruction", "systemInstruction":
		case "tools":
			v.managed = true
			v.nativeOnly(k)
		default:
			v.nativeOnly(k)
		}
	}
	return true
}

// Text-only requests that predate native Interactions retain the documented
// stateless Chat alias. Native tools, state or typed steps never take it.
func (r *Relay) interactionDecision(ch *Channel, model string, key *identity.APIKey, e *protocolEnvelope) protocolDecision {
	v := e.vendor
	deny := protocolDecision{level: levelUnsupported, missing: "operation"}
	p, configured := lookupProfileVersion(ch, r.ResolveUpstreamModel(ch, model), ModeInteractions, v.version)
	if !configured || e.policy.DisableInteractions || e.policy.DisableNative {
		if v.requireNative != "" || usesExtension(ch) {
			return deny
		}
		return protocolDecision{level: levelConverted}
	}
	if p.Features["text"].Level != levelNative || !r.directProtocolTarget(ch, model, p, e.inboundPath) || ch.Converter != "" {
		return deny
	}
	if e.store || e.previousID != "" {
		if p.Features["store"].Level != levelNative || !slices.Contains(p.StoreOrgs, key.OrgID) || e.store && e.policy.StopNewBindings {
			return deny
		}
		if e.previousID != "" && p.Features["previous_interaction_id"].Level != levelNative {
			return deny
		}
	}
	if v.stream && p.Features["stream"].Level != levelNative || v.input["tools"] != nil && p.Features["tools"].Level != levelNative {
		return deny
	}
	if e.parent != nil && (!e.parent.Interaction || e.parent.Revision != p.Evidence.Fingerprint) {
		return deny
	}
	return protocolDecision{level: levelNative, profile: p}
}

// An Interactions function_call starts with an ID and name. Google may
// include a placeholder {} before emitting arguments_delta fragments.
// Older providers send a complete object instead. Never combine both forms.
type interactionCall struct {
	id, name  string
	arguments map[string]any
	fragments strings.Builder
	whole     bool
}

func (s *googleOutput) acceptDone(event string) bool {
	if !s.final || s.doneMarker || event != "" && event != "done" {
		return false
	}
	s.doneMarker = true
	return true
}

func (s *googleOutput) startCall(idx int, step map[string]any) error {
	id := stringValue(step["id"])
	if !validGoogleCall(step) || !validInteractionID(id) {
		return errInvalidOutput
	}
	if s.toolCalls == nil {
		s.toolCalls = map[string]string{}
		s.activeCalls = map[int]*interactionCall{}
	}
	if _, exists := s.toolCalls[id]; exists {
		return errInvalidOutput
	}
	call := &interactionCall{id: id, name: stringValue(step["name"])}
	if args, exists := step["arguments"]; exists {
		var ok bool
		call.arguments, ok = args.(map[string]any)
		if !ok {
			return errInvalidOutput
		}
		call.whole = len(call.arguments) > 0
	}
	s.toolCalls[id] = ""
	s.activeCalls[idx] = call
	return nil
}

func (call *interactionCall) update(delta map[string]any) error {
	if call == nil || call.whole {
		return errInvalidOutput
	}
	if id, exists := delta["id"]; exists && id != call.id {
		return errInvalidOutput
	}
	if name, exists := delta["name"]; exists && name != call.name {
		return errInvalidOutput
	}
	switch delta["type"] {
	case "arguments_delta":
		fragment, ok := delta["arguments"].(string)
		if !ok || fragment == "" || len(fragment) > sseMaxEventBytes-call.fragments.Len() {
			return errInvalidOutput
		}
		call.fragments.WriteString(fragment)
	case "function_call":
		args, ok := delta["arguments"].(map[string]any)
		if !ok || call.fragments.Len() > 0 {
			return errInvalidOutput
		}
		call.arguments, call.whole = args, true
	default:
		return errInvalidOutput
	}
	return nil
}

func (s *googleOutput) stopCall(idx int) error {
	call := s.activeCalls[idx]
	if call == nil {
		return errInvalidOutput
	}
	args := call.arguments
	if call.fragments.Len() > 0 {
		var ok bool
		args, ok = strictObject([]byte(call.fragments.String()))
		if !ok {
			return errInvalidOutput
		}
	}
	if args == nil {
		return errInvalidOutput
	}
	s.toolCalls[call.id] = protocolDigest(call.name, args)
	delete(s.activeCalls, idx)
	s.stepOutput = true
	return nil
}

// A malformed sibling cannot be hidden by a usable text part. Text
// annotations and generated metadata can accompany content but never
// constitute the first billable model output by themselves.
func interactionModelPart(p map[string]any, delta bool) (generated, valid bool) {
	if p == nil || p["error"] != nil || p["thoughtSignature"] != nil || p["thought_signature"] != nil {
		return false, false
	}
	switch p["type"] {
	case "text":
		value, ok := p["text"].(string)
		return value != "", ok
	case "image", "audio", "video", "document":
		for _, key := range []string{"data", "uri"} {
			if v, ok := p[key]; ok {
				if !nonblank(v) {
					return false, false
				}
				generated = true
			}
		}
		return generated, generated
	case "text_annotation_delta":
		return false, delta
	case "image_metadata", "speech_metadata":
		return false, true
	default:
		return false, false
	}
}

func interactionModelContent(raw any) (generated, valid bool) {
	parts, ok := raw.([]any)
	if !ok {
		return false, false
	}
	for _, part := range parts {
		p, _ := part.(map[string]any)
		output, ok := interactionModelPart(p, false)
		if !ok {
			return false, false
		}
		generated = generated || output
	}
	return generated, true
}

func invalidInteractionStep(step map[string]any) bool {
	if step == nil || !nonblank(step["type"]) || step["type"] == "error" || step["error"] != nil || step["thoughtSignature"] != nil || step["thought_signature"] != nil {
		return true
	}
	switch step["status"] {
	case "failed", "cancelled", "incomplete":
		return true
	}
	if signature, exists := step["signature"]; exists && !nonblank(signature) {
		return true
	}
	return false
}

func validInteractionSteps(raw any, calls map[string]string) bool {
	steps, ok := raw.([]any)
	if !ok || len(steps) == 0 || len(steps) > 4096 {
		return false
	}
	generated := false
	for _, x := range steps {
		step, _ := x.(map[string]any)
		if invalidInteractionStep(step) {
			return false
		}
		switch step["type"] {
		case "model_output":
			output, ok := interactionModelContent(step["content"])
			if !ok || !output {
				return false
			}
			generated = true
		case "function_call":
			id := stringValue(step["id"])
			args, ok := step["arguments"].(map[string]any)
			if !validGoogleCall(step) || !validInteractionID(id) || calls == nil || calls[id] != "" || !ok {
				return false
			}
			calls[id] = protocolDigest(step["name"], args)
			generated = true
		}
	}
	return generated
}

func (s *googleOutput) interaction(obj map[string]any, e *protocolEvent, public string, stream bool) error {
	if s.final || obj["error"] != nil {
		return errUpstreamReported
	}
	body := obj
	if stream {
		typ := stringValue(obj["event_type"])
		if typ == "" || len(e.name) > 0 && string(e.name) != typ {
			return errInvalidOutput
		}
		if id, present := obj["interaction_id"]; present && id != s.id {
			return errInvalidOutput
		}
		if typ != "interaction.created" && s.id == "" {
			return errInvalidOutput
		}
		switch typ {
		case "interaction.created":
			it, _ := obj["interaction"].(map[string]any)
			id := stringValue(it["id"])
			if s.id != "" || !validInteractionID(id) || !s.identify(id) || it["status"] != "in_progress" && it["status"] != "queued" || it["error"] != nil {
				return errInvalidOutput
			}
			if public != "" && it["model"] != nil {
				it["model"] = public
			}
			return nil
		case "interaction.status_update":
			if obj["status"] != "in_progress" && obj["status"] != "queued" {
				return errUpstreamReported
			}
			return nil
		case "step.start", "step.delta", "step.stop":
			num, ok := vendorInteger(obj, "index", 0, 4095)
			if !ok {
				return errInvalidOutput
			}
			if obj["status"] == "failed" || obj["status"] == "cancelled" || obj["status"] == "incomplete" {
				return errUpstreamReported
			}
			idx := int(num)
			switch typ {
			case "step.start":
				step, _ := obj["step"].(map[string]any)
				if s.seenSteps[idx] || invalidInteractionStep(step) {
					return errInvalidOutput
				}
				s.steps[idx] = stringValue(step["type"])
				s.seenSteps[idx] = true
				if step["type"] == "function_call" {
					if err := s.startCall(idx, step); err != nil {
						return err
					}
					e.kind = eventTool
				} else if step["type"] == "model_output" && step["content"] != nil {
					output, valid := interactionModelContent(step["content"])
					if !valid {
						return errInvalidOutput
					}
					if output {
						s.stepOutput = true
						e.kind = eventDelta
					}
				}
			case "step.delta":
				delta, _ := obj["delta"].(map[string]any)
				if s.steps[idx] == "" || invalidInteractionStep(delta) {
					return errInvalidOutput
				}
				if err := s.report(obj["total_usage"], true); err != nil {
					return err
				}
				if s.steps[idx] == "model_output" {
					output, valid := interactionModelPart(delta, true)
					if !valid {
						return errInvalidOutput
					}
					if output {
						s.stepOutput = true
						e.kind = eventDelta
					}
				}
				if s.steps[idx] == "function_call" {
					if err := s.activeCalls[idx].update(delta); err != nil {
						return err
					}
					e.kind = eventTool
				}
			case "step.stop":
				if s.steps[idx] == "" {
					return errInvalidOutput
				}
				if s.steps[idx] == "function_call" {
					if err := s.stopCall(idx); err != nil {
						return err
					}
				}
				if err := s.report(obj["usage"], true); err != nil {
					return err
				}
				delete(s.steps, idx)
			}
			return nil
		case "interaction.completed":
			if len(s.steps) > 0 {
				return errMissingTerminal
			}
			body, _ = obj["interaction"].(map[string]any)
		case "error", "interaction.failed", "interaction.cancelled":
			return errUpstreamReported
		default:
			return errInvalidOutput
		}
	}
	id := stringValue(body["id"])
	if !validInteractionID(id) || !s.identify(id) || body["status"] != "completed" && body["status"] != "requires_action" || body["error"] != nil || body["candidates"] != nil {
		return errInvalidOutput
	}
	if steps, ok := body["steps"]; ok {
		calls := map[string]string{}
		if !validInteractionSteps(steps, calls) || stream && len(s.seenSteps) > 0 && !maps.Equal(calls, s.toolCalls) {
			return errInvalidOutput
		}
		e.content = stream && !s.stepOutput
		s.toolCalls = calls
	} else if !stream || !s.stepOutput {
		return errInvalidOutput
	}
	if public != "" && body["model"] != nil {
		body["model"] = public
	}
	if err := s.report(body["usage"], true); err != nil {
		return err
	}
	s.u.FinishReason = "stop"
	if len(s.toolCalls) > 0 {
		s.u.FinishReason = "tool_calls"
	} else if body["status"] == "requires_action" {
		return errInvalidOutput
	}
	e.kind = eventCompleted
	s.final = true
	return nil
}

func googleProbeTarget(ch *Channel, p ProtocolProfile, mode string) (*probeTarget, error) {
	for k, f := range p.Features {
		if f.Level != levelNative {
			continue
		}
		switch k {
		case "text", "store", "previous_interaction_id", "stream", "tools":
		default:
			return nil, ErrProbeTarget
		}
	}
	v := vendorIngress{family: "gemini", interactions: p.Operation == ModeInteractions, version: p.Version, input: map[string]any{}}
	req, err := v.googleRequest(context.Background(), ch, "", p.Model, false)
	if err != nil {
		return nil, err
	}
	defer req.Body.Close()
	cli, err := probeClient(mode, req.URL.String())
	if err != nil {
		return nil, err
	}
	return &probeTarget{ch: ch, profile: p, path: protocolIngressPath(p.Operation, p.Model, p.Version), client: cli}, nil
}

// For a stored capability, require an actual continuation with the
// fresh ID. The second turn does not repeat the first turn's challenge.
func (t *probeTarget) checkInteraction(ctx context.Context, credential, feature string) error {
	challenge := "probe_" + newRequestID()
	stored := feature == "store" || feature == "previous_interaction_id"
	stream := feature == "stream"
	in := map[string]any{"input": "Reply with exactly " + challenge, "stream": stream, "store": stored}
	if feature == "tools" {
		in["input"] = "Call " + challenge + " with no arguments"
		in["tools"] = []any{map[string]any{"type": "function", "name": challenge, "parameters": map[string]any{"type": "object", "properties": map[string]any{}}}}
	}
	v := vendorIngress{family: "gemini", interactions: true, version: t.profile.Version, input: in, stream: stream}
	prior := ""
	turns := 1
	if stored {
		turns = 2
	}
	for turn := range turns {
		if turn == 1 {
			v.input["previous_interaction_id"] = prior
			v.input["input"] = "Repeat only the exact previous answer."
		}
		req, err := v.googleRequest(ctx, t.ch, credential, t.profile.Model, false)
		if err != nil {
			return err
		}
		raw, err := t.fetch(req, stream)
		if err != nil {
			return err
		}
		s := googleOutputForChoices(1)
		found := false
		var streamed strings.Builder
		consume := func(name string, data []byte) error {
			if stream && string(data) == "[DONE]" {
				if !s.acceptDone(name) {
					return ErrProbeFailed
				}
				return nil
			}
			obj, ok := strictObject(data)
			if !ok || s.interaction(obj, &protocolEvent{name: []byte(name)}, "", stream) != nil {
				return ErrProbeFailed
			}
			if stream {
				if obj["event_type"] == "step.delta" {
					d, _ := obj["delta"].(map[string]any)
					index, ok := vendorInteger(obj, "index", 0, 4095)
					if ok && s.steps[int(index)] == "model_output" && d["type"] == "text" {
						streamed.WriteString(stringValue(d["text"]))
						if streamed.Len() > len(challenge)+32 {
							return ErrProbeFailed
						}
					}
				}
			} else {
				steps, _ := obj["steps"].([]any)
				for _, x := range steps {
					step, _ := x.(map[string]any)
					if feature == "tools" {
						if step["type"] == "function_call" && step["name"] == challenge {
							found = true
						}
						continue
					}
					if step["type"] != "model_output" {
						continue
					}
					parts, _ := step["content"].([]any)
					for _, r := range parts {
						part, _ := r.(map[string]any)
						if part["type"] == "text" && part["text"] == challenge {
							found = true
						}
					}
				}
			}
			return nil
		}
		if stream {
			err = probeSSE(raw, consume)
			found = strings.TrimSpace(streamed.String()) == challenge
		} else {
			err = consume("", raw)
		}
		if err != nil || !s.final || !found || s.id == prior {
			return ErrProbeFailed
		}
		prior = s.id
	}
	return nil
}
