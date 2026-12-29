package relay

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

var _ gin.ResponseWriter = (*geminiInboundWriter)(nil)

// HandleGeminiNative 处理 Google Gemini 原生入站端点：
// POST /v1/models/*action、POST /v1beta/models/*action（:generateContent 与 :streamGenerateContent）
// 及 POST /v1/interactions、POST /v1beta/interactions。
// 认证支持 x-goog-api-key、?key=、x-api-key 或 Authorization: Bearer，均验证平台 API Key 后走统一 Relay 主链路。
func (r *Relay) HandleGeminiNative(c *gin.Context) {
	c.Set(ingressProtocolKey, "gemini")
	path := c.Request.URL.Path
	v := &vendorIngress{family: "gemini", version: googleVersion(path)}
	if path == "/"+v.version+"/interactions" {
		v.interactions = true
	} else {
		action, ok := strings.CutPrefix(path, "/"+v.version+"/models/")
		var op string
		v.model, op, _ = strings.Cut(action, ":")
		if !ok || !validGoogleModel(v.model) {
			geminiErr(c, 400, "INVALID_ARGUMENT", "invalid Gemini action or model")
			return
		}
		switch op {
		case "generateContent":
		case "streamGenerateContent":
			v.stream = true
		case "countTokens":
			r.handleNativeCount(c, ModeGeminiCount, v.model)
			return
		default:
			geminiErr(c, 400, "INVALID_ARGUMENT", "unsupported Gemini action")
			return
		}
	}
	r.handleProtocol(c, &protocolEnvelope{vendor: v, decode: v.prepare, sensitive: true})
}

func geminiErr(c *gin.Context, status int, grpcStatus, msg string) {
	c.AbortWithStatusJSON(status, gin.H{
		"error": gin.H{
			"code":    status,
			"message": msg,
			"status":  grpcStatus,
		},
	})
}

func geminiGRPCStatusFor(httpStatus int) string {
	switch httpStatus {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusPaymentRequired:
		return "FAILED_PRECONDITION"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		return "UNAVAILABLE"
	default:
		return "INTERNAL"
	}
}

func geminiToOpenAIRequest(model string, stream bool, raw []byte) ([]byte, error) {
	in, ok := strictObject(raw)
	if !ok {
		return nil, geminiBadArgErr("invalid Gemini request")
	}
	v := vendorIngress{family: "gemini", input: in, model: model, stream: stream}
	return v.projectGoogle()
}

func applyGeminiGenConfig(gen, out map[string]any) {
	if gen == nil {
		return
	}
	if v, exists := firstMapAny(gen, "maxOutputTokens", "max_output_tokens"); exists {
		out["max_tokens"] = v
	}
	if v, exists := gen["temperature"]; exists {
		out["temperature"] = v
	}
	if v, exists := firstMapAny(gen, "topP", "top_p"); exists {
		out["top_p"] = v
	}
	if tc, exists := firstMapAny(gen, "thinkingConfig", "thinking_config"); exists {
		out["thinkingConfig"] = tc
	}
	if mime, _ := firstMapAny(gen, "responseMimeType", "response_mime_type"); mime == "application/json" {
		if schema, hasSchema := firstMapAny(gen, "responseSchema", "response_schema"); hasSchema {
			out["response_format"] = map[string]any{
				"type":        "json_schema",
				"json_schema": map[string]any{"name": "response", "schema": schema},
			}
		} else {
			out["response_format"] = map[string]any{"type": "json_object"}
		}
	}
}

func firstMapAny(m map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v, true
		}
	}
	return nil, false
}

func geminiInteractionsToOpenAIRequest(raw []byte) (string, bool, []byte, error) {
	var in map[string]any
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", false, nil, geminiMissingModelErr
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", false, nil, err
	}
	model, _ := in["model"].(string)
	model = strings.TrimSpace(model)
	if model == "" {
		return "", false, nil, geminiMissingModelErr
	}
	stream, _ := in["stream"].(bool)

	msgs := []map[string]any{}
	if sysRaw, ok := firstMapAny(in, "systemInstruction", "system_instruction"); ok {
		switch sv := sysRaw.(type) {
		case string:
			if strings.TrimSpace(sv) != "" {
				msgs = append(msgs, map[string]any{"role": "system", "content": sv})
			}
		case map[string]any:
			if txt := joinGeminiPartsText(sv["parts"]); txt != "" {
				msgs = append(msgs, map[string]any{"role": "system", "content": txt})
			}
		}
	}

	switch inp := in["input"].(type) {
	case string:
		if strings.TrimSpace(inp) != "" {
			msgs = append(msgs, map[string]any{"role": "user", "content": inp})
		}
	case []any:
		for _, item := range inp {
			switch iv := item.(type) {
			case string:
				if strings.TrimSpace(iv) != "" {
					msgs = append(msgs, map[string]any{"role": "user", "content": iv})
				}
			case map[string]any:
				role, _ := iv["role"].(string)
				switch role {
				case "model":
					role = "assistant"
				case "":
					role = "user"
				}
				if parts, ok := iv["parts"].([]any); ok {
					if msg := convertGeminiPartsToOpenAIMessage(role, parts); msg != nil {
						msgs = append(msgs, msg)
					}
					continue
				}
				if content, exists := iv["content"]; exists {
					msgs = append(msgs, map[string]any{"role": role, "content": content})
					continue
				}
				if txt, ok := iv["text"].(string); ok && strings.TrimSpace(txt) != "" {
					msgs = append(msgs, map[string]any{"role": role, "content": txt})
				}
			}
		}
	default:
		if contents, ok := in["contents"].([]any); ok {
			for _, item := range contents {
				cm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				role, _ := cm["role"].(string)
				switch role {
				case "model":
					role = "assistant"
				case "":
					role = "user"
				}
				parts, _ := cm["parts"].([]any)
				if msg := convertGeminiPartsToOpenAIMessage(role, parts); msg != nil {
					msgs = append(msgs, msg)
				}
			}
		}
	}
	if len(msgs) == 0 {
		msgs = append(msgs, map[string]any{"role": "user", "content": ""})
	}

	out := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   stream,
	}
	if gen, ok := firstMapAny(in, "generationConfig", "generation_config"); ok {
		if genMap, ok := gen.(map[string]any); ok {
			applyGeminiGenConfig(genMap, out)
		}
	}
	applyGeminiGenConfig(in, out)

	b, err := json.Marshal(out)
	return model, stream, b, err
}

var geminiMissingModelErr = geminiBadArgErr("model is required")

type geminiBadArgErr string

func (e geminiBadArgErr) Error() string { return string(e) }

func joinGeminiPartsText(v any) string {
	arr, ok := v.([]any)
	if !ok {
		return ""
	}
	var sb strings.Builder
	for _, p := range arr {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := pm["text"].(string); t != "" {
			sb.WriteString(t)
		}
	}
	return sb.String()
}

func convertGeminiPartsToOpenAIMessage(role string, parts []any) map[string]any {
	textParts := []string{}
	contentBlocks := []map[string]any{}
	toolCalls := []map[string]any{}

	for idx, p := range parts {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := pm["text"].(string); t != "" {
			textParts = append(textParts, t)
			contentBlocks = append(contentBlocks, map[string]any{"type": "text", "text": t})
		}
		if ind, ok := pm["inlineData"].(map[string]any); ok {
			mime, _ := ind["mimeType"].(string)
			data, _ := ind["data"].(string)
			if mime != "" && data != "" {
				contentBlocks = append(contentBlocks, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": "data:" + mime + ";base64," + data},
				})
			}
		}
		if fc, ok := pm["functionCall"].(map[string]any); ok {
			name, _ := fc["name"].(string)
			argsBytes, err := json.Marshal(fc["args"])
			if err != nil || len(argsBytes) == 0 || string(argsBytes) == "null" {
				argsBytes = []byte("{}")
			}
			toolCalls = append(toolCalls, map[string]any{
				"id":       "call_gemini_in_" + strconv.Itoa(idx),
				"type":     "function",
				"function": map[string]any{"name": name, "arguments": string(argsBytes)},
			})
		}
	}

	msg := map[string]any{"role": role}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}
	if len(contentBlocks) > len(textParts) {
		msg["content"] = contentBlocks
	} else {
		msg["content"] = strings.Join(textParts, "\n")
	}
	return msg
}

type geminiInboundWriter struct {
	bridge googleBridge
	gin.ResponseWriter
	stream     bool
	model      string
	status     int
	sseStarted bool
	buf        bytes.Buffer
	sseBuf     bytes.Buffer
	finalized  bool
}

func (w *geminiInboundWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
func (w *geminiInboundWriter) Written() bool { return w.sseStarted }
func (w *geminiInboundWriter) Size() int     { return w.buf.Len() }
func (w *geminiInboundWriter) WriteHeaderNow() {
	if w.stream && w.Status() == http.StatusOK && !w.sseStarted {
		w.sseStarted = true
		w.ResponseWriter.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.ResponseWriter.WriteHeader(http.StatusOK)
	}
}

func (w *geminiInboundWriter) WriteHeader(code int) {
	if !w.ResponseWriter.Written() {
		w.status = code
	}
	if w.stream && code == http.StatusOK && !w.sseStarted {
		w.sseStarted = true
		w.ResponseWriter.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.ResponseWriter.WriteHeader(code)
	}
}

func (w *geminiInboundWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status >= 400 || !w.stream {
		return w.buf.Write(p)
	}
	w.sseBuf.Write(p)
	w.drainSSE()
	return len(p), nil
}

func (w *geminiInboundWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *geminiInboundWriter) Flush() {
	if w.stream {
		w.drainSSE()
	}
	w.ResponseWriter.Flush()
}

func (w *geminiInboundWriter) finalize() {
	if w.finalized {
		return
	}
	w.finalized = true
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status >= 400 {
		msg := strings.TrimSpace(w.buf.String())
		var parsed struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(w.buf.Bytes(), &parsed) == nil && parsed.Error.Message != "" {
			msg = parsed.Error.Message
		}
		w.ResponseWriter.Header().Set("Content-Type", "application/json")
		w.ResponseWriter.WriteHeader(w.status)
		b, _ := json.Marshal(gin.H{
			"error": gin.H{
				"code":    w.status,
				"message": msg,
				"status":  geminiGRPCStatusFor(w.status),
			},
		})
		_, _ = w.ResponseWriter.Write(b)
		return
	}
	if w.stream {
		w.drainSSE()
		if !w.bridge.failed {
			calls, err := w.bridge.complete()
			if err != nil {
				w.googleError()
			} else {
				if w.bridge.finish == "" {
					w.bridge.finish = "STOP"
				}
				if w.sendGoogle(calls, w.bridge.finish, nil) != nil {
					w.bridge.failed = true
				}
			}
		}
		w.ResponseWriter.Flush()
		return
	}
	if !w.consumeGoogle(w.buf.Bytes(), false) {
		w.googleError()
	}
}

func mapOpenAIFinishToGemini(reason string) string {
	switch reason {
	case "length":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	default:
		return "STOP"
	}
}

func buildGeminiUsageMetadata(u usage) gin.H {
	return gin.H{
		"promptTokenCount":        u.PromptTokens,
		"candidatesTokenCount":    max(0, u.CompletionTokens-u.CompletionTokensDetails.ReasoningTokens),
		"totalTokenCount":         u.PromptTokens + u.CompletionTokens,
		"cachedContentTokenCount": u.PromptTokensDetails.CachedTokens,
		"thoughtsTokenCount":      u.CompletionTokensDetails.ReasoningTokens,
	}
}
