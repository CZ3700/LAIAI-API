package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Synthetic probes exercise the same endpoint, authentication format, model
// mapping and safe request overrides as dispatch. A declaration with no
// semantic fixture is rejected before sending even its first network request.
type probeTarget struct {
	ch      *Channel
	profile ProtocolProfile
	spec    upstreamSpec
	client  *http.Client
	path    string
	chat    bool
}

func protocolIngressPath(op RelayMode, model, version string) string {
	switch op {
	case ModeChat:
		return "/v1/chat/completions"
	case ModeResponsesCompact:
		return "/v1/responses/compact"
	case ModeArkResponses:
		return "/api/v3/responses"
	case ModeGeminiGenerate:
		return "/" + version + "/models/" + model + ":generateContent"
	case ModeGeminiCount:
		return "/" + version + "/models/" + model + ":countTokens"
	case ModeInteractions:
		return "/" + version + "/interactions"
	case ModeMessagesCount:
		return "/v1/messages/count_tokens"
	default:
		return "/v1/responses"
	}
}

// Synthetic probes exercise direct destinations only. A rule can be
// attached at model scope after publication without touching the channel.
// Check the same immutable catalog used by dispatch at both the probed
// path and the inbound alias. Never project a proof onto a rewritten URL.
func (r *Relay) directProtocolTarget(ch *Channel, public string, p ProtocolProfile, path string) bool {
	if ch == nil || usesExtension(ch) || ch.ModelForwardRuleID(public) != 0 || ch.DefaultForwardRuleID != 0 {
		return false
	}
	if ch.routeView == nil {
		return r.Forward == nil
	}
	if r.ResolveUpstreamModel(ch, public) != p.Model {
		return false
	}
	canonical := protocolIngressPath(p.Operation, p.Model, p.Version)
	direct := func(path string) bool {
		fwd, err := r.resolveForwardRuleForChannel(context.Background(), ch, public, inferInboundCategory(path), path)
		return err == nil && fwd == nil
	}
	return direct(canonical) && (path == "" || path == canonical || direct(path))
}

func newProbeTarget(ch *Channel, p ProtocolProfile, mode string) (*probeTarget, error) {
	if ch.Converter == ConverterToOllama {
		return nil, ErrProbeTarget
	}
	op := p.Operation
	if op == ModeInteractions || op == ModeGeminiGenerate {
		return googleProbeTarget(ch, p, mode)
	}
	if isCounter(op) {
		return countProbeTarget(ch, p, mode)
	}
	level := p.Features["text"].Level
	wire := op
	if level == levelConverted {
		switch op {
		case ModeChat:
			wire = ModeResponses
		case ModeResponses:
			wire = ModeChat
		default:
			return nil, ErrProbeTarget
		}
	}
	if wire == ModeChat && channelAdapterFamily(ch) != "openai" || op == ModeChat && level == levelConverted && channelAdapterFamily(ch) != "openai-responses" {
		return nil, ErrProbeTarget
	}
	path := protocolIngressPath(op, p.Model, p.Version)
	spec, err := modeUpstreamSpec(ch, wire, p.Model)
	if err != nil {
		return nil, ErrProbeTarget
	}
	client, err := probeClient(mode, spec.URL)
	if err != nil {
		return nil, err
	}
	for name, feature := range p.Features {
		if feature.Level != level {
			continue
		}
		switch name {
		case "text", "tools":
		case "compaction":
			if op != ModeResponsesCompact && op != ModeResponses && op != ModeResponsesWS {
				return nil, ErrProbeTarget
			}
		case "image", "image_detail", "include", "tool_output_parts", "text.verbosity", "prompt_cache_key", "tools.namespace", "ext.client_metadata", "item.compaction_trigger", "context_management", "compact_threshold":
			if op != ModeResponses && op != ModeResponsesWS || level != levelNative {
				return nil, ErrProbeTarget
			}
		case "stream_options":
			if op != ModeResponses || level != levelNative {
				return nil, ErrProbeTarget
			}
		case "stream":
			if op == ModeResponsesWS || op == ModeResponsesCompact {
				return nil, ErrProbeTarget
			}
		case "multiplex", "prewarm":
			if op != ModeResponsesWS || p.MaxStreams > responseWSMaxStreams {
				return nil, ErrProbeTarget
			}
		case "store", "background":
			if op != ModeResponses {
				return nil, ErrProbeTarget
			}
		case "previous_response_id":
			if op != ModeResponsesWS && (op != ModeResponses || p.Features["store"].Level != levelNative) {
				return nil, ErrProbeTarget
			}
		case "json_schema", "parallel_tool_calls", "metadata", "service_tier", "reasoning", "reasoning_effort", "tools.web_search_preview", "tools.web_search", "tools.custom":
			if op == ModeResponsesCompact || wire == ModeChat && (strings.HasPrefix(name, "tools.") || name == "reasoning" || name == "reasoning_effort") {
				return nil, ErrProbeTarget
			}
			if name == "parallel_tool_calls" && p.Features["tools"].Level != level {
				return nil, ErrProbeTarget
			}
		default:
			return nil, ErrProbeTarget
		}
	}
	return &probeTarget{ch: ch, profile: p, spec: spec, client: client, path: path, chat: wire == ModeChat}, nil
}

type probeVector struct {
	windowSource string
	obfuscate    bool
	challenge    string
	feature      string
	stream       string
	window       []json.RawMessage
}

func (v probeVector) request(p ProtocolProfile) map[string]any {
	m := map[string]any{"model": p.Model, "instructions": "Return the supplied synthetic challenge exactly, with no additional text.", "input": v.challenge}
	if p.Operation != ModeResponsesCompact {
		m["store"] = false
		m["max_output_tokens"] = 128
	}
	if p.Operation == ModeResponsesWS {
		m["type"] = "response.create"
	}
	if v.stream != "" {
		m["stream_id"] = v.stream
	}
	schema := map[string]any{
		"type": "object", "properties": map[string]any{"challenge": map[string]any{"type": "string", "enum": []string{v.challenge}}},
		"required": []string{"challenge"}, "additionalProperties": false,
	}
	switch v.feature {
	case "tools", "tools.namespace", "parallel_tool_calls":
		m["instructions"] = "Call protocol_check with the supplied synthetic challenge."
		m["tools"] = []any{map[string]any{"type": "function", "name": "protocol_check", "parameters": schema, "strict": true}}
		if p.Operation != ModeResponsesCompact {
			m["tool_choice"] = map[string]any{"type": "function", "name": "protocol_check"}
		}
		if v.feature == "tools.namespace" {
			m["tools"] = []any{map[string]any{"type": "namespace", "name": probeNamespace, "description": "Synthetic tool group", "tools": m["tools"]}}
			m["tool_choice"] = "required"
		}
		if v.feature == "parallel_tool_calls" {
			m["parallel_tool_calls"] = true
			m["instructions"] = "Call protocol_check twice in parallel with this challenge."
		}
	case "tools.web_search", "tools.web_search_preview":
		kind := strings.TrimPrefix(v.feature, "tools.")
		m["tools"] = []any{map[string]any{"type": kind}}
		m["tool_choice"] = map[string]any{"type": kind}
		m["instructions"] = "Use web search for example.com, then return only the supplied synthetic challenge."
	case "tools.custom":
		m["tools"] = []any{map[string]any{"type": "custom", "name": "protocol_check"}}
		m["tool_choice"] = map[string]any{"type": "custom", "name": "protocol_check"}
		m["instructions"] = "Call protocol_check with the supplied challenge as raw input."
	case "json_schema":
		m["text"] = map[string]any{"format": map[string]any{"type": "json_schema", "name": "proof", "schema": schema, "strict": true}}
	case "metadata":
		m["metadata"] = map[string]any{"challenge": v.challenge}
	case "service_tier":
		m["service_tier"] = "default"
	case "reasoning", "reasoning_effort":
		reasoning := map[string]any{"effort": "low"}
		if v.feature == "reasoning" {
			reasoning["summary"] = "auto"
		}
		m["reasoning"] = reasoning
	case "stream":
		m["stream"] = true
	case "store", "previous_response_id", "background":
		if p.Operation != ModeResponsesWS {
			m["store"] = true
		}
		if v.feature == "background" {
			m["background"] = true
		}
	case "prewarm":
		m["generate"] = false
		m["input"] = []any{}
	default:
		v.nativeFeatures(m)
	}
	return m
}

func (t *probeTarget) build(ctx context.Context, credential string, body map[string]any) (*http.Request, error) {
	env := protocolEnvelope{
		operation: t.profile.Operation,
		decisions: map[protocolEndpoint]protocolDecision{endpointOf(t.ch): {profile: t.profile}},
	}
	if t.chat || t.profile.Operation == ModeChat {
		raw, _ := json.Marshal(body)
		converted, stream, err := responsesToOpenAIRequest(raw)
		var chat map[string]any
		if err != nil || json.Unmarshal(converted, &chat) != nil {
			return nil, ErrProbeTarget
		}
		if stream {
			ensureIncludeUsage(chat)
		}
		body = chat
		if !t.chat {
			body, err = chatToResponsesRequest(body, stream)
			if err != nil {
				return nil, ErrProbeTarget
			}
		}
	}
	body, _ = env.prepareAttempt(body, t.ch, t.profile.Model, 0)
	wire, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.spec.URL, bytes.NewReader(wire))
	if err != nil {
		return nil, err
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	if body["stream"] == true {
		req.Header.Set("Accept", "text/event-stream")
	}
	t.spec.applyAuth(req, credential)
	applyHeaderOverrideChannel(req, t.ch, credential)
	return req, nil
}

func (t *probeTarget) fetch(req *http.Request, stream bool) ([]byte, error) {
	res, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	expected := "application/json"
	if stream {
		expected = "text/event-stream"
	}
	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	if res.StatusCode < 200 || res.StatusCode >= 300 || !strings.EqualFold(strings.TrimSpace(media), expected) {
		return nil, ErrProbeFailed
	}
	return readResponseBody(res.Body, 2<<20)
}

func (t *probeTarget) check(ctx context.Context, credential, feature string) error {
	if t.profile.Operation == ModeGeminiGenerate {
		return t.checkGenerate(ctx, credential, feature)
	}
	if t.profile.Operation == ModeInteractions {
		return t.checkInteraction(ctx, credential, feature)
	}
	if isCounter(t.profile.Operation) {
		return t.checkCount(ctx, credential)
	}
	v := probeVector{feature: feature, challenge: "probe_" + newRequestID()}
	if feature == "compaction" && t.profile.Operation != ModeResponsesCompact {
		switch {
		case t.profile.Features["item.compaction_trigger"].Level == levelNative:
			v.windowSource = "item.compaction_trigger"
		case t.profile.Features["context_management"].Level == levelNative && t.profile.Features["compact_threshold"].Level == levelNative:
			v.windowSource = "compact_threshold"
		}
		if t.profile.Operation == ModeResponsesWS && v.windowSource != "" {
			return t.checkSocket(ctx, credential, v)
		}
		window, err := t.compactWindow(ctx, credential, v)
		if err != nil {
			return err
		}
		v.window = window
	}
	if t.profile.Operation == ModeResponsesWS {
		return t.checkSocket(ctx, credential, v)
	}
	req, err := t.build(ctx, credential, v.request(t.profile))
	if err != nil {
		return err
	}
	stream := feature == "stream" || feature == "stream_options"
	raw, err := t.fetch(req, stream)
	if err != nil {
		return err
	}
	if t.chat {
		return v.verifyChat(raw)
	}
	if stream {
		if err := t.verifyStream(ctx, v, raw); err != nil {
			return err
		}
		if feature != "stream_options" {
			return nil
		}
		v.obfuscate = true
		v.challenge = "probe_" + newRequestID()
		next, err := t.build(ctx, credential, v.request(t.profile))
		if err != nil {
			return err
		}
		raw, err = t.fetch(next, true)
		if err != nil {
			return err
		}
		return t.verifyStream(ctx, v, raw)
	}
	if feature == "store" || feature == "background" || feature == "previous_response_id" {
		return t.checkStored(ctx, credential, v, raw)
	}
	return v.verifyResponse(raw, t.profile.Operation)
}

// A successful create alone does not demonstrate retrieval, cancellation or
// history. Never resubmit a POST to recover from an uncertain result.
func (t *probeTarget) checkStored(ctx context.Context, credential string, v probeVector, raw []byte) error {
	var initial nativeResponse
	if json.Unmarshal(raw, &initial) != nil || !validResponseID(initial.ID) || initial.Object != "response" || hasResponseError(initial.Error) {
		return ErrProbeFailed
	}
	if v.feature == "background" {
		if initial.Status != "queued" && initial.Status != "in_progress" {
			return ErrProbeFailed
		}
	} else if v.verifyResponse(raw, ModeResponses) != nil {
		return ErrProbeFailed
	}
	if v.feature == "previous_response_id" {
		body := v.request(t.profile)
		body["store"] = false
		body["input"] = "Repeat the challenge from the previous user message."
		body["previous_response_id"] = initial.ID
		req, err := t.build(ctx, credential, body)
		if err != nil {
			return err
		}
		next, err := t.fetch(req, false)
		if err != nil {
			return err
		}
		var response nativeResponse
		if json.Unmarshal(next, &response) != nil || response.ID == initial.ID {
			return ErrProbeFailed
		}
		return v.verifyResponse(next, ModeResponses)
	}
	for attempt := 0; attempt < 4; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.spec.URL+"/"+initial.ID, nil)
		if err != nil {
			return err
		}
		t.spec.applyAuth(req, credential)
		applyHeaderOverrideChannel(req, t.ch, credential)
		next, err := t.fetch(req, false)
		if err != nil {
			return err
		}
		var response nativeResponse
		if json.Unmarshal(next, &response) != nil || response.ID != initial.ID {
			return ErrProbeFailed
		}
		if response.Status == "completed" {
			return v.verifyResponse(next, ModeResponses)
		}
		if response.Status != "in_progress" && response.Status != "queued" {
			return ErrProbeFailed
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(350 * time.Millisecond):
		}
	}
	return fmt.Errorf("probe observation incomplete")
}
