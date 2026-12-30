package invocation

import (
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"strings"
)

// Usage is untrusted. A field named "usage" may include the entire request, a
// signed URL, or arbitrary nested vendor metadata. Only counts are diagnostic.
func countFields(src any, depth int) map[string]any {
	m, _ := src.(map[string]any)
	if depth > 2 || len(m) == 0 {
		return nil
	}
	dst := make(map[string]any)
	for k, v := range m {
		switch k {
		case "prompt_tokens_details", "completion_tokens_details", "input_tokens_details", "output_tokens_details", "cache_creation", "server_tool_use":
			if children := countFields(v, depth+1); len(children) > 0 {
				dst[k] = children
			}
		case "prompt_tokens", "completion_tokens", "total_tokens", "input_tokens", "output_tokens",
			"reasoning_tokens", "audio_tokens", "cached_tokens", "text_tokens", "image_tokens",
			"cache_read_input_tokens", "cache_creation_input_tokens", "ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens", "unknown_input_tokens",
			"accepted_prediction_tokens", "rejected_prediction_tokens", "cache_hit_tokens", "cache_miss_tokens",
			"prompt_cache_hit_tokens", "prompt_cache_miss_tokens", "web_search_requests", "web_fetch_requests",
			"promptTokenCount", "candidatesTokenCount", "totalTokenCount", "cachedContentTokenCount", "thoughtsTokenCount", "toolUsePromptTokenCount",
			"inputTokens", "outputTokens", "totalTokens", "cacheReadInputTokens", "cacheWriteInputTokens",
			"total_input_tokens", "total_output_tokens", "total_thought_tokens", "total_cached_tokens", "total_tool_use_tokens", "characters", "seconds", "images", "search_units":
			if n, ok := v.(float64); ok && n >= 0 && n <= 1<<53-1 && n == math.Trunc(n) {
				dst[k] = int64(n)
			}
		}
	}
	return dst
}

// UsageCounts projects a bare provider usage object onto the same numeric
// fields retained by JSON and streaming diagnostics. Empty means use the
// settled token counts instead.
func UsageCounts(raw json.RawMessage) map[string]any {
	var fields map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	return countFields(fields, 0)
}

func usageEnvelope(key string, value any) string {
	fields := countFields(value, 0)
	if len(fields) == 0 {
		return ""
	}
	b, _ := json.Marshal(map[string]any{key: fields})
	return string(b)
}

// DiagnosticURL strips credentials, query data (including signed download
// parameters), fragments and malformed escapes. It is never used for routing.
func DiagnosticURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	u.User = nil
	u.Fragment, u.RawFragment, u.RawQuery = "", "", ""
	u.ForceQuery = false
	return u.String()
}

var (
	debugURL    = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)
	debugBearer = regexp.MustCompile(`(?i)\b(?:bearer\s+[a-z0-9._~+/\-=]+|sk-[a-z0-9_\-]{8,})`)
)

func maskString(s string) string {
	s = debugURL.ReplaceAllStringFunc(s, DiagnosticURL)
	s = debugBearer.ReplaceAllString(s, "[redacted]")
	s = reDataURIBase64.ReplaceAllString(s, "base64数据")
	return s
}

func scrubDebugValue(value any, depth int) any {
	if depth > 40 {
		return "[depth limited]"
	}
	switch v := value.(type) {
	case []any:
		for i, child := range v {
			v[i] = scrubDebugValue(child, depth+1)
		}
	case map[string]any:
		kind, _ := v["type"].(string)
		role, _ := v["role"].(string)
		switch strings.ToLower(kind) {
		case "tool_use", "tool_result", "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output", "input_json_delta", "compaction", "redacted_thinking", "thinking", "input_file", "input_audio":
			return map[string]any{"type": kind, "redacted": true}
		}
		if role == "tool" || role == "function" {
			return map[string]any{"role": role, "redacted": true}
		}
		for k, child := range v {
			switch strings.ToLower(strings.ReplaceAll(k, "-", "_")) {
			case "cached_content", "api_key", "apikey", "x_api_key", "x_goog_api_key", "authorization", "proxy_authorization", "headers", "cookie", "set_cookie",
				"secret", "access_token", "refresh_token", "token", "password", "key", "credentials", "signature", "thoughtsignature", "thought_signature",
				"encrypted_content", "prompt_cache_key", "cachedcontent", "cache_key", "args", "arguments", "partial_json", "thinking", "functioncall", "functionresponse",
				"file_data", "file_uri", "inline_data", "inlinedata", "b64_json", "input_audio", "audio", "image_url", "video_url", "tool_calls", "tool_result", "tools", "metadata":
				v[k] = "[redacted]"
			case "usage", "usagemetadata", "tokenhub_usage":
				v[k] = countFields(child, 0)
			default:
				v[k] = scrubDebugValue(child, depth+1)
			}
		}
	case string:
		return maskString(v)
	}
	return value
}

// Fail closed on truncated JSON, SSE fragments and binary bodies. Free-form
// errors must not bypass structural redaction by smuggling invalid JSON.
func diagnosticText(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if len(trimmed) > 2<<20 {
			return "[oversize]"
		}
		var v any
		if json.Unmarshal([]byte(trimmed), &v) != nil {
			return "[invalid json]"
		}
		if m, ok := v.(map[string]any); ok && m["error"] != nil {
			return usageEnvelope("usage", m["usage"])
		}
		b, err := json.Marshal(scrubDebugValue(v, 0))
		if err != nil {
			return ""
		}
		return string(b)
	}
	if strings.Contains(trimmed, "data: ") || strings.HasPrefix(trimmed, "event:") || strings.HasPrefix(trimmed, "data:") || strings.ContainsAny(text, "\r\n\x00") {
		return "[omitted]"
	}
	return maskString(text)
}

// Bounded vendor request identifiers, including UUIDs, ULIDs, trace IDs,
// model response IDs and provider task references. Reject the entire field
// when the form is unknown. Truncating a URL would retain its sensitive prefix.
var requestIDForm = regexp.MustCompile(`(?i)^(?:` +
	`[0-9]{1,64}|[0-9a-f]{16,64}|[0-7][0-9a-hjkmnp-tv-z]{25}|` +
	`[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}|` +
	`(?:req|request|up-req|rid|chatcmpl|cmpl|msg|resp|task|aud-task|img-task|cg|cgt)[_-][a-z0-9]+(?:[_-][a-z0-9]+)*` +
	`)$`)

func DiagnosticRequestID(value string) string {
	if len(value) == 0 || len(value) > 255 || !requestIDForm.MatchString(value) {
		return ""
	}
	return value
}
