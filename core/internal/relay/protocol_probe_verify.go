package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

type probeResult struct {
	messages           int
	encrypted, compact bool
	CacheKey           string            `json:"prompt_cache_key"`
	ClientMetadata     map[string]string `json:"client_metadata"`
	Text               struct {
		Verbosity string `json:"verbosity"`
	} `json:"text"`
	Context []struct {
		Kind      string `json:"type"`
		Threshold *int   `json:"compact_threshold"`
	} `json:"context_management"`
	Metadata    map[string]string `json:"metadata"`
	ServiceTier string            `json:"service_tier"`
	Reasoning   struct {
		Effort  string `json:"effort"`
		Summary string `json:"summary"`
	} `json:"reasoning"`
	Parallel bool `json:"parallel_tool_calls"`
}

func (v probeVector) matchesJSON(text string) bool {
	var reply map[string]string
	return json.Unmarshal([]byte(text), &reply) == nil && len(reply) == 1 && reply["challenge"] == v.challenge
}

func (v probeVector) verify(text string, calls, hosted int, proof *probeResult) error {
	passed := strings.TrimSpace(text) == v.challenge
	switch v.feature {
	case "tools", "tools.custom", "tools.namespace":
		passed = calls == 1
	case "parallel_tool_calls":
		passed = calls == 2 && proof.Parallel
	case "tools.web_search", "tools.web_search_preview":
		passed = passed && hosted > 0
	case "image", "image_detail":
		passed = strings.TrimSpace(text) == probeImageBits(v.challenge)
	case "include":
		passed = passed && proof.encrypted
	case "prompt_cache_key":
		passed = passed && proof.CacheKey == v.challenge
	case "ext.client_metadata":
		passed = passed && proof.ClientMetadata["challenge"] == v.challenge
	case "text.verbosity":
		passed = passed && proof.Text.Verbosity == "low"
	case "item.compaction_trigger":
		passed = proof.compact
	case "context_management", "compact_threshold":
		passed = len(proof.Context) == 1 && proof.Context[0].Kind == "compaction"
		if v.feature == "compact_threshold" {
			passed = passed && proof.Context[0].Threshold != nil && *proof.Context[0].Threshold == probeThreshold && proof.compact
		} else {
			passed = passed && strings.TrimSpace(text) == v.challenge
		}
	case "compaction":
		// Replay proves acceptance of the exact opaque window and a valid
		// assistant response. The independent text probe proves generation.
		passed = len(v.window) > 0 && proof.messages > 0 && (v.windowSource == "" || passed)
	case "metadata":
		passed = passed && proof.Metadata["challenge"] == v.challenge
	case "json_schema":
		passed = v.matchesJSON(text)
	case "service_tier":
		passed = passed && proof.ServiceTier == "default"
	case "reasoning_effort":
		passed = passed && proof.Reasoning.Effort == "low"
	case "reasoning":
		passed = passed && proof.Reasoning.Effort == "low" && proof.Reasoning.Summary == "auto"
	}
	if !passed || calls != 0 && v.feature != "tools" && v.feature != "tools.custom" && v.feature != "tools.namespace" && v.feature != "parallel_tool_calls" {
		return ErrProbeFailed
	}
	return nil
}

func (v probeVector) verifyResponse(raw []byte, op RelayMode) error {
	env := protocolEnvelope{operation: op, prewarm: v.feature == "prewarm"}
	var response nativeResponse
	var proof probeResult
	if !utf8.Valid(raw) || json.Unmarshal(raw, &response) != nil || json.Unmarshal(raw, &proof) != nil || response.validate(&env) != nil || response.Status != "completed" {
		return ErrProbeFailed
	}
	u, err := response.usage()
	if err != nil {
		return err
	}
	if env.prewarm {
		if len(response.Output) != 0 || u.PromptTokens != 0 || u.CompletionTokens != 0 {
			return ErrProbeFailed
		}
		return nil
	}
	if !u.Present {
		return ErrProbeFailed
	}
	if op == ModeResponsesCompact {
		// A compact result is an opaque window, not a generated answer.
		return nil
	}
	var text strings.Builder
	var calls, hosted int
	for _, rawItem := range response.Output {
		var item responseItem
		if json.Unmarshal(rawItem, &item) != nil {
			return ErrProbeFailed
		}
		switch item.Kind {
		case "message":
			proof.messages++
			parts, err := item.messageParts()
			if err != nil {
				return err
			}
			for _, part := range parts {
				if part.Kind != "output_text" {
					return ErrProbeFailed
				}
				text.WriteString(*part.Text)
			}
		case "function_call", "custom_tool_call":
			if err := v.verifyCall(rawItem, &item); err != nil {
				return err
			}
			calls++
		case "web_search_call":
			if v.feature != "tools.web_search" && v.feature != "tools.web_search_preview" || item.Status != "completed" || item.ID == "" {
				return ErrProbeFailed
			}
			hosted++
		case "reasoning", "compaction":
			var encrypted struct {
				Data string `json:"encrypted_content"`
			}
			if json.Unmarshal(rawItem, &encrypted) != nil {
				return ErrProbeFailed
			}
			present := strings.TrimSpace(encrypted.Data) != ""
			if item.Kind == "reasoning" {
				proof.encrypted = proof.encrypted || present
			} else {
				if !present || v.feature != "item.compaction_trigger" && v.feature != "context_management" && v.feature != "compact_threshold" {
					return ErrProbeFailed
				}
				proof.compact = true
			}
		default:
			return ErrProbeFailed
		}
	}
	return v.verify(text.String(), calls, hosted, &proof)
}

func (v probeVector) verifyCall(raw json.RawMessage, item *responseItem) error {
	if item.ID == "" || item.Name != "protocol_check" || !item.validToolIdentity() {
		return ErrProbeFailed
	}
	var meta struct {
		Namespace string `json:"namespace"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return ErrProbeFailed
	}
	if v.feature == "tools.custom" {
		input, err := customToolInput(item.Input)
		if err != nil || item.Kind != "custom_tool_call" || meta.Namespace != "" || input != v.challenge {
			return ErrProbeFailed
		}
		return nil
	}
	namespace := ""
	switch v.feature {
	case "tools.namespace":
		namespace = probeNamespace
	case "tools", "parallel_tool_calls":
	default:
		return ErrProbeFailed
	}
	if item.Kind != "function_call" || meta.Namespace != namespace || !v.matchesJSON(item.Arguments) {
		return ErrProbeFailed
	}
	return nil
}

// The probe is bounded in bytes and time. Reject unterminated frames, trailing
// data and duplicate terminal events instead of accepting a partial sample.
func probeSSE(raw []byte, consume func(string, []byte) error) error {
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	if !utf8.Valid(raw) || !bytes.HasSuffix(raw, []byte("\n\n")) {
		return ErrProbeFailed
	}
	for frame := range bytes.SplitSeq(raw, []byte("\n\n")) {
		var name string
		var data [][]byte
		for line := range bytes.SplitSeq(frame, []byte("\n")) {
			field, payload, _ := bytes.Cut(line, []byte(":"))
			payload = bytes.TrimPrefix(payload, []byte(" "))
			switch string(field) {
			case "event":
				name = string(payload)
			case "data":
				data = append(data, payload)
			}
		}
		if len(data) > 0 {
			if err := consume(name, bytes.Join(data, []byte("\n"))); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *probeTarget) verifyStream(ctx context.Context, v probeVector, raw []byte) error {
	var stream nativeStream
	ad := nativeResponsesAdapter{env: &protocolEnvelope{operation: t.profile.Operation, publicModel: t.profile.Model}, profile: t.profile}
	delta := false
	err := probeSSE(raw, func(name string, payload []byte) error {
		event, _, err := ad.event(ctx, &stream, name, payload)
		if err != nil {
			return err
		}
		if event == "response.output_text.delta" {
			delta = true
			if v.feature == "stream_options" {
				var frame struct {
					Obfuscation string `json:"obfuscation"`
				}
				if json.Unmarshal(payload, &frame) != nil || (frame.Obfuscation != "") != v.obfuscate {
					return ErrProbeFailed
				}
			}
		}
		if stream.terminal {
			var ev nativeEvent
			if event != "response.completed" || json.Unmarshal(payload, &ev) != nil {
				return ErrProbeFailed
			}
			return v.verifyResponse(ev.Response, t.profile.Operation)
		}
		return nil
	})
	if err != nil || !stream.terminal || !delta {
		return ErrProbeFailed
	}
	return nil
}

type probeChatReply struct {
	probeResult
	ID      string `json:"id"`
	Choices []struct {
		Index   int    `json:"index"`
		Finish  string `json:"finish_reason"`
		Message struct {
			Content string `json:"content"`
			Calls   []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *struct {
		Prompt     *int64 `json:"prompt_tokens"`
		Completion *int64 `json:"completion_tokens"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

func (reply *probeChatReply) hasUsage() bool {
	u := reply.Usage
	return u != nil && u.Prompt != nil && *u.Prompt >= 0 && u.Completion != nil && *u.Completion >= 0
}

func (v probeVector) verifyChat(raw []byte) error {
	if v.feature == "stream" {
		var text strings.Builder
		var finished, done, usage bool
		id := ""
		err := probeSSE(raw, func(_ string, frame []byte) error {
			if done {
				return ErrProbeFailed
			}
			if bytes.Equal(frame, []byte("[DONE]")) {
				done = true
				return nil
			}
			var chunk probeChatReply
			if json.Unmarshal(frame, &chunk) != nil || hasResponseError(chunk.Error) || chunk.ID == "" || id != "" && chunk.ID != id || len(chunk.Choices) > 1 {
				return ErrProbeFailed
			}
			id = chunk.ID
			usage = usage || chunk.hasUsage()
			for _, choice := range chunk.Choices {
				if finished || choice.Index != 0 || choice.Finish != "" && choice.Finish != "stop" {
					return ErrProbeFailed
				}
				text.WriteString(choice.Delta.Content)
				finished = choice.Finish == "stop"
			}
			return nil
		})
		if err != nil || !done || !finished || !usage || text.String() != v.challenge {
			return ErrProbeFailed
		}
		return nil
	}
	var reply probeChatReply
	if json.Unmarshal(raw, &reply) != nil || reply.ID == "" || hasResponseError(reply.Error) || len(reply.Choices) != 1 || !reply.hasUsage() {
		return ErrProbeFailed
	}
	c := reply.Choices[0]
	if c.Index != 0 || len(c.Message.Calls) > 0 && c.Finish != "tool_calls" || len(c.Message.Calls) == 0 && c.Finish != "stop" {
		return ErrProbeFailed
	}
	ids := map[string]bool{}
	for _, call := range c.Message.Calls {
		if call.ID == "" || ids[call.ID] || call.Type != "function" || call.Function.Name != "protocol_check" || !v.matchesJSON(call.Function.Arguments) {
			return ErrProbeFailed
		}
		ids[call.ID] = true
	}
	return v.verify(c.Message.Content, len(ids), 0, &reply.probeResult)
}
