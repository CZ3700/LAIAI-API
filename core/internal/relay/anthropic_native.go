package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

const anthropicModernVersion = "2026-10-21"

type claudeMessagesAdapter struct{ anthropicAdapter }

func userCitations(block map[string]any) bool {
	switch block["type"] {
	case "text":
		if raw, exists := block["citations"]; exists {
			a, ok := raw.([]any)
			return !ok || len(a) > 0
		}
	case "search_result", "tool_result":
		nested, _ := block["content"].([]any)
		for _, value := range nested {
			child, _ := value.(map[string]any)
			if userCitations(child) {
				return true
			}
		}
	}
	return false
}

// A Claude client can supply protocol options, never provider credentials,
// client telemetry, cookies or organization selection. Betas are individual
// capabilities. An arbitrary future beta is not a transparent header.
func messagesHeaders(h http.Header) (string, bool) {
	versions := h.Values("Anthropic-Version")
	if len(versions) > 1 || len(versions) == 1 && versions[0] != anthropicVersion && versions[0] != anthropicModernVersion {
		return "", false
	}
	var values []string
	seen := map[string]bool{}
	for _, line := range h.Values("Anthropic-Beta") {
		for part := range strings.SplitSeq(line, ",") {
			v := strings.TrimSpace(part)
			switch v {
			case "interleaved-thinking-2025-05-14", "prompt-caching-2024-07-31", "extended-cache-ttl-2025-04-11", "fine-grained-tool-streaming-2025-05-14", "context-1m-2025-08-07", "context-management-2025-06-27", "token-efficient-tools-2025-02-19", "output-128k-2025-02-19", "structured-outputs-2025-11-13", "advanced-tool-use-2025-11-20", "tool-search-tool-2025-10-19", "compact-2026-01-12", "claude-code-20250219":
			default:
				return "", false
			}
			if !seen[v] {
				values = append(values, v)
				seen[v] = true
			}
		}
	}
	return strings.Join(values, ","), true
}

// Use native routing for extensions the Chat encoder cannot represent.
// Only inspect protocol fields, never user-defined tool argument names.
func (v *vendorIngress) messagesFields(path string, obj map[string]any, allowed ...string) {
	for field := range obj {
		if !slices.Contains(allowed, field) {
			v.nativeOnly(path)
			return
		}
	}
}

func (v *vendorIngress) inspectMessagesTools() bool {
	if raw, present := v.input["tools"]; present {
		tools, ok := raw.([]any)
		if !ok {
			return false
		}
		for i, value := range tools {
			tool, ok := value.(map[string]any)
			if !ok || !nonblank(tool["name"]) {
				return false
			}
			path := fmt.Sprintf("tools[%d]", i)
			if tool["type"] != nil && tool["type"] != "custom" {
				v.nativeOnly(path + ".type")
				v.managed = true
				continue
			}
			if _, ok := tool["input_schema"].(map[string]any); !ok {
				return false
			}
			if strict, present := tool["strict"]; present {
				if _, ok := strict.(bool); !ok {
					return false
				}
			}
			v.messagesFields(path, tool, "type", "name", "description", "strict", "input_schema")
		}
	}
	if raw, present := v.input["tool_choice"]; present {
		choice, ok := raw.(map[string]any)
		if !ok {
			return false
		}
		v.messagesFields("tool_choice", choice, "type", "name", "disable_parallel_tool_use")
		switch choice["type"] {
		case "auto", "any", "none":
		case "tool":
			if !nonblank(choice["name"]) {
				return false
			}
		default:
			v.nativeOnly("tool_choice.type")
		}
		if value, exists := choice["disable_parallel_tool_use"]; exists {
			if _, valid := value.(bool); !valid {
				return false
			}
		}
	}
	return true
}

func (v *vendorIngress) inspectMessages(c *gin.Context, count bool) bool {
	var ok bool
	v.version = anthropicVersion
	if c.GetHeader("Anthropic-Version") == anthropicModernVersion {
		v.version = anthropicModernVersion
		v.nativeOnly("anthropic-version")
		for _, k := range []string{"temperature", "top_k", "top_p"} {
			if _, has := v.input[k]; has {
				return false
			}
		}
	}
	v.beta, ok = messagesHeaders(c.Request.Header)
	if !ok || !nonblank(v.input["model"]) {
		return false
	}
	if v.beta != "" {
		v.nativeOnly("anthropic-beta")
	}
	if !count {
		if _, ok := vendorInteger(v.input, "max_tokens", 1, maxOutputTokensCeiling); !ok {
			return false
		}
		if raw, exists := v.input["stream"]; exists {
			v.stream, ok = raw.(bool)
			if !ok {
				return false
			}
		}
	} else if v.input["stream"] != nil || v.input["max_tokens"] != nil {
		return false
	}
	if !v.inspectMessagesTools() {
		return false
	}
	if raw, has := v.input["system"]; has {
		switch sys := raw.(type) {
		case string:
		case []any:
			if len(sys) != 1 {
				v.nativeOnly("system")
			}
			for _, value := range sys {
				b, _ := value.(map[string]any)
				if b["type"] != "text" || !nonblank(b["text"]) {
					v.nativeOnly("system")
				}
				v.messagesFields("system", b, "type", "text")
			}
		default:
			return false
		}
	}
	for field := range v.input {
		if strings.HasPrefix(field, "_") {
			return false
		}
		switch field {
		case "model", "max_tokens", "messages", "system", "tools", "tool_choice", "temperature", "top_p", "stream", "stop_sequences":
		case "api_key", "authorization", "credentials", "provider", "models", "base_url":
			return false
		default:
			v.nativeOnly(field)
		}
	}
	messages, ok := v.input["messages"].([]any)
	if !ok || len(messages) == 0 {
		return false
	}
	for i, entry := range messages {
		msg, valid := entry.(map[string]any)
		if !valid || msg["role"] != "assistant" && msg["role"] != "user" {
			return false
		}
		v.messagesFields(fmt.Sprintf("messages[%d]", i), msg, "role", "content")
		switch body := msg["content"].(type) {
		case string:
		case []any:
			if !v.inspectMessageBlocks(i, stringValue(msg["role"]), body) {
				return false
			}
		default:
			return false
		}
	}
	v.scanControls(v.input)
	return true
}

func (v *vendorIngress) inspectMessageBlocks(i int, role string, body []any) bool {
	if len(body) == 0 {
		return false
	}
	callIDs := map[string]bool{}
	for j, block := range body {
		path := fmt.Sprintf("messages[%d].content[%d]", i, j)
		b, valid := block.(map[string]any)
		if !valid || !nonblank(b["type"]) {
			return false
		}
		if v.version == anthropicModernVersion && (role == "assistant" && b["type"] == "document" || role == "user" && userCitations(b)) {
			return false
		}
		switch b["type"] {
		case "thinking":
			if !nonblank(b["signature"]) {
				return false
			}
			v.nativeOnly(path)
		case "text":
			if _, ok := b["text"].(string); !ok {
				return false
			}
			if len(callIDs) > 0 {
				v.nativeOnly(path)
			}
			v.messagesFields(path, b, "type", "text")
		case "image":
			src, _ := b["source"].(map[string]any)
			inline := src["type"] == "base64" && nonblank(src["media_type"]) && nonblank(src["data"])
			remote := src["type"] == "url" && nonblank(src["url"])
			if len(callIDs) > 0 || !inline && !remote {
				v.nativeOnly(path)
			}
			v.messagesFields(path, b, "type", "source")
			v.messagesFields(path+".source", src, "type", "data", "url", "media_type")
		case "tool_use":
			if _, ok := b["input"].(map[string]any); !ok || role != "assistant" || !nonblank(b["id"]) || !nonblank(b["name"]) {
				return false
			}
			id := stringValue(b["id"])
			if callIDs[id] {
				return false
			}
			callIDs[id] = true
			v.messagesFields(path, b, "type", "name", "id", "input")
		case "tool_result":
			if role != "user" || !nonblank(b["tool_use_id"]) {
				return false
			}
			v.messagesFields(path, b, "type", "tool_use_id", "content")
			switch content := b["content"].(type) {
			case string:
			case []any:
				for k, value := range content {
					part, _ := value.(map[string]any)
					loc := fmt.Sprintf("%s.content[%d]", path, k)
					if part["type"] != "text" || !nonblank(part["text"]) {
						v.nativeOnly(loc)
					}
					v.messagesFields(loc, part, "type", "text")
				}
			default:
				v.nativeOnly(path + ".content")
			}
		default:
			v.nativeOnly(path)
		}
	}
	return true
}

func (v *vendorIngress) messagesRequest(ctx context.Context, ch *Channel, credential, model string, count bool) (*http.Request, error) {
	payload := maps.Clone(v.input)
	payload["model"] = model
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	path := strings.TrimRight(ch.BaseURL, "/") + "/messages"
	if count {
		path += "/count_tokens"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", credential)
	req.Header.Set("Anthropic-Version", v.version)
	if v.beta != "" {
		req.Header.Set("Anthropic-Beta", v.beta)
	}
	if v.stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	return req, nil
}

// message_start and message_delta contain cumulative, sometimes sparse
// snapshots. Keep the raw counters until the TTL breakdown and legacy total
// can be reconciled together. Only an explicitly reported zero resets a field.
func (p *messagesProgress) readMessagesUsage(raw any, start bool) error {
	if raw == nil {
		return nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return errInvalidOutput
	}
	if p.snapshot == nil {
		p.snapshot = make(map[string]any)
	}
	for _, k := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		if value, has := obj[k]; has {
			// A zero at start is a placeholder, not final output usage.
			if start && k == "output_tokens" && value == json.Number("0") {
				continue
			}
			p.snapshot[k] = value
		}
	}
	if raw := obj["cache_creation"]; raw != nil {
		details, ok := raw.(map[string]any)
		if !ok {
			return errInvalidOutput
		}
		ttl, _ := p.snapshot["cache_creation"].(map[string]any)
		if ttl == nil {
			ttl = make(map[string]any)
			p.snapshot["cache_creation"] = ttl
		}
		for _, k := range []string{"ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens"} {
			if value, has := details[k]; has {
				if _, ok := vendorInteger(details, k, 0, 1<<42); !ok {
					return errInvalidOutput
				}
				ttl[k] = value
			}
		}
	}
	return mergeMessagesUsage(&p.u, p.snapshot)
}

func mergeMessagesUsage(u *usage, obj map[string]any) error {
	if obj == nil {
		return nil
	}
	for _, k := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		if _, has := obj[k]; has {
			if _, ok := vendorInteger(obj, k, 0, 1<<42); !ok {
				return errInvalidOutput
			}
		}
	}
	_, hasInput := obj["input_tokens"]
	if hasInput || obj["cache_read_input_tokens"] != nil || obj["cache_creation_input_tokens"] != nil || obj["cache_creation"] != nil {
		raw, err := json.Marshal(obj)
		var report anthropicUsage
		if err != nil || json.Unmarshal(raw, &report) != nil {
			return errInvalidOutput
		}
		report.setPrompt(u)
		u.missingInput = !hasInput
		u.Present = u.Present || hasInput || u.PromptTokens > 0
	}
	if n, ok := vendorInteger(obj, "output_tokens", 0, 1<<42); ok {
		u.CompletionTokens = n
		u.missingOutput = false
		u.Present = true
	}
	return nil
}

func validMessageStop(reason string) bool {
	switch reason {
	case "end_turn", "tool_use", "stop_sequence", "max_tokens", "pause_turn", "refusal", "model_context_window_exceeded":
		return true
	}
	return false
}

func validNativeMessage(obj map[string]any) bool {
	reason := stringValue(obj["stop_reason"])
	if obj["type"] != "message" || obj["role"] != "assistant" || !nonblank(obj["id"]) || obj["error"] != nil || !validMessageStop(reason) {
		return false
	}
	parts, ok := obj["content"].([]any)
	if !ok {
		return false
	}
	semantic := reason == "refusal" || mapStopReason(reason) == "length"
	ids := map[string]bool{}
	for _, raw := range parts {
		block, ok := raw.(map[string]any)
		if !ok || !nonblank(block["type"]) {
			return false
		}
		switch block["type"] {
		case "thinking":
			semantic = true
			if !nonblank(block["signature"]) {
				return false
			}
		case "text":
			text, ok := block["text"].(string)
			if !ok {
				return false
			}
			semantic = semantic || text != ""
		case "redacted_thinking":
			semantic = true
			if !nonblank(block["data"]) {
				return false
			}
		case "tool_use", "server_tool_use":
			id := stringValue(block["id"])
			if _, ok := block["input"].(map[string]any); !ok || !nonblank(id) || ids[id] || !nonblank(block["name"]) {
				return false
			}
			ids[id] = true
		case "error":
			return false
		}
	}
	return len(ids) > 0 || semantic && reason != "tool_use"
}

func (claudeMessagesAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	data, err := readResponseBody(body, maxJSONResponseBytes)
	if err != nil {
		return usage{}, 0, errStreamReadFail
	}
	obj, ok := strictObject(data)
	// Older Messages-compatible endpoints omit the two fixed envelope
	// fields. Require independent message identity and a valid terminal,
	// and never repair a conflicting value or an error envelope.
	if ok && obj["type"] == nil && obj["role"] == nil && strings.HasPrefix(stringValue(obj["id"]), "msg_") && obj["error"] == nil && nonblank(obj["model"]) {
		if _, present := obj["usage"].(map[string]any); present {
			obj["type"], obj["role"] = "message", "assistant"
			data, err = json.Marshal(obj)
			if err != nil {
				return usage{}, 0, errInvalidOutput
			}
		}
	}
	if !ok || !validNativeMessage(obj) {
		return usage{}, 0, errInvalidOutput
	}
	u := usage{missingInput: true, missingOutput: true, FinishReason: mapStopReason(stringValue(obj["stop_reason"]))}
	report, ok := obj["usage"].(map[string]any)
	if !ok && obj["usage"] != nil {
		return usage{}, 0, errInvalidOutput
	}
	if err := mergeMessagesUsage(&u, report); err != nil {
		return usage{}, 0, err
	}
	u.completed = true
	data, _ = rewriteResponseModel(c, data)
	c.Header("Content-Type", "application/json")
	n, err := c.Writer.Write(data)
	if err != nil {
		err = errors.Join(errClientDelivery, err)
	}
	return u, n, err
}

// This stream exposes the original event structure; the shared validator
// used for the converted Chat route owns framing and interleaved tool state.
func (p *messagesProgress) nativeEvent(c *gin.Context, e *protocolEvent) ([]byte, error) {
	var ev messagesEvent
	if err := p.accept(e, &ev); err != nil {
		return nil, err
	}
	if ev.Type == "message_start" {
		if alias := publicModel(c, ""); alias != "" {
			msg := ev.raw["message"].(map[string]any)
			msg["model"] = alias
		}
	}
	// Forward unknown metadata as a single safe event. The validator
	// never lets it stand in for a content block or a terminal.
	payload, err := json.Marshal(ev.raw)
	if err != nil {
		return nil, errInvalidOutput
	}
	return append(append([]byte("event: "+ev.Type+"\ndata: "), payload...), '\n', '\n'), nil
}

func (p *messagesProgress) streamUsage() usage {
	u := p.u
	u.metadataOnly = p.modelBytes == 0
	if u.metadataOnly && u.Present {
		// An input-only report is no reason to estimate output from framing.
		u.missingOutput = false
	}
	return u
}

func nativeStreamFailure(c *gin.Context, err error, data string) error {
	cfg := streamRuntimeFrom(c.Request.Context())
	if err == nil || errors.Is(err, errClientDelivery) || errors.Is(err, context.Canceled) || cfg.origClientCtx != nil && cfg.origClientCtx.Err() != nil {
		return err
	}
	if c.Writer.Written() {
		_, _ = c.Writer.WriteString(data)
		c.Writer.Flush()
	}
	return err
}

func (claudeMessagesAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	s := messagesProgress{native: true}
	var terminal []byte
	var delivered int
	write := func(data []byte) error {
		n, err := c.Writer.Write(data)
		if err == nil && n != len(data) {
			err = io.ErrShortWrite
		}
		if err != nil {
			return errors.Join(errClientDelivery, err)
		}
		c.Writer.Flush()
		delivered = s.modelBytes
		return nil
	}
	err := pumpProtocol(c.Request.Context(), body, c.Writer, func(e *protocolEvent) error {
		if len(e.data) == 0 {
			return nil
		}
		data, err := s.nativeEvent(c, e)
		if err != nil {
			return err
		}
		if s.stopped {
			terminal = data
			return nil
		}
		return write(data)
	})
	if err == nil && terminal == nil {
		err = errMissingTerminal
	}
	if err != nil {
		// The parsed event might have failed its first actual write.
		s.modelBytes = delivered
		return s.streamUsage(), delivered, nativeStreamFailure(c, err, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"upstream stream ended abnormally\"}}\n\n")
	}
	s.u.completed = true
	err = write(terminal)
	return s.streamUsage(), s.modelBytes, err
}
