package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// Native Messages preserve the ordered input. The legacy writer continues
// to handle pre-dispatch errors and compatible Chat-only destinations.
func (r *Relay) HandleAnthropicMessages(c *gin.Context) {
	c.Set(ingressProtocolKey, "anthropic")
	v := &vendorIngress{family: "anthropic"}
	r.handleProtocol(c, &protocolEnvelope{vendor: v, decode: v.prepare, sensitive: true})
}

func (v *vendorIngress) decodeMessages(c *gin.Context, _ []byte) ([]byte, func()) {
	if !v.inspectMessages(c, false) {
		protocolIngressError(c, 400, "invalid Messages body, version or beta")
		return nil, nil
	}
	var body []byte
	var err error
	if v.requireNative != "" {
		// Governance still needs model, limits, stream and input estimates.
		// Do not require a Chat representation for an exclusively native request.
		admission := map[string]any{}
		for _, k := range []string{"model", "max_tokens", "stream", "thinking", "messages", "system", "tools"} {
			if value, ok := v.input[k]; ok {
				admission[k] = value
			}
		}
		body, err = json.Marshal(admission)
	} else {
		body, _, err = projectMessagesRequest(v.input)
	}
	if err != nil {
		anthropicErr(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, nil
	}
	orig := c.Writer
	aw := &anthropicWriter{ResponseWriter: orig, stream: v.stream}
	c.Writer = aw
	return body, func() {
		c.Writer = orig
		if c.Request.Context().Err() == nil {
			aw.finalize()
		}
	}
}

// anthropicErr 写 Anthropic 形态错误包络（type/error.type/message）。
func anthropicErr(c *gin.Context, status int, errType, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"type": "error", "error": gin.H{"type": errType, "message": msg}})
}

// anthropicErrTypeFor 把 HTTP 状态映射到 Anthropic error.type。
func anthropicErrTypeFor(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusPaymentRequired: // 402 无 Anthropic 对应，归类 invalid_request
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusServiceUnavailable:
		return "overloaded_error"
	default:
		return "api_error"
	}
}

// ════════════════════════ INGRESS：Anthropic 请求 → OpenAI canonical ════════════════════════

// anthropicToOpenAIRequest 把 Anthropic Messages 请求转成 OpenAI chat 请求体。返回 (openaiBody, stream, err)。
// 精确逆向 anthropic.go buildRequest / anthropicContent / tool_choice 映射。
func anthropicToOpenAIRequest(raw []byte) ([]byte, bool, error) {
	in, ok := strictObject(raw)
	if !ok {
		return nil, false, fmt.Errorf("invalid json")
	}
	return projectMessagesRequest(in)
}

func projectMessagesRequest(in map[string]any) ([]byte, bool, error) {
	out := map[string]any{}
	model, _ := in["model"].(string)
	if model == "" {
		return nil, false, fmt.Errorf("model is required")
	}
	out["model"] = model
	// max_tokens：Anthropic 必填 → OpenAI max_tokens。
	if mt, ok := toInt(in["max_tokens"]); ok && mt > 0 {
		out["max_tokens"] = mt
	} else {
		return nil, false, fmt.Errorf("max_tokens is required")
	}
	stream, _ := in["stream"].(bool)
	if stream {
		out["stream"] = true
	}
	for _, k := range []string{"temperature", "top_p"} {
		if v, ok := in[k]; ok {
			out[k] = v
		}
	}
	if ss, ok := in["stop_sequences"].([]any); ok && len(ss) > 0 {
		out["stop"] = ss
	}
	if th, ok := in["thinking"]; ok {
		out["thinking"] = th // 管道原生处理（hold 口径一致）
	}

	var messages []map[string]any
	// system：string 或 text-block 数组 → 顶层 system 消息。无 cache_control 时 join 成字符串
	// （逆 anthropic.go；零回归）；带 cache_control（Claude Code 的大 system 缓存断点）则保留
	// content-parts 形态，让 egress 重建 Anthropic system 块——否则每轮全价漏缓存（对抗审计 CONFIRMED）。
	if sysContent := anthropicSystemToOpenAI(in["system"]); sysContent != nil {
		messages = append(messages, map[string]any{"role": "system", "content": sysContent})
	}
	// messages：user/assistant，content 为 string 或块数组。
	rawMsgs, _ := in["messages"].([]any)
	for _, rm := range rawMsgs {
		m, ok := rm.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		content := m["content"]
		// string content：原样。
		if s, ok := content.(string); ok {
			messages = append(messages, map[string]any{"role": role, "content": s})
			continue
		}
		blocks, _ := content.([]any)
		if role == "assistant" {
			messages = append(messages, anthropicAssistantToOpenAI(blocks)...)
			continue
		}
		// user（及未知角色）：可能含 text/image/tool_result 块。tool_result 拆成独立 role:tool 消息
		// （逆 anthropic.go:51-63 的"tool 合并进 user"），其余 text/image 合成一条 user 消息。
		messages = append(messages, anthropicUserToOpenAI(role, blocks)...)
	}
	if len(messages) == 0 {
		return nil, false, fmt.Errorf("no messages")
	}
	out["messages"] = messages

	// tools：{name,description,input_schema} → {type:function,function:{name,description,parameters}}。
	if tools, ok := in["tools"].([]any); ok && len(tools) > 0 {
		var ots []map[string]any
		for _, rt := range tools {
			t, ok := rt.(map[string]any)
			if !ok || t["name"] == nil {
				continue
			}
			fn := map[string]any{"name": t["name"], "parameters": t["input_schema"]}
			for _, field := range []string{"description", "strict"} {
				if value, ok := t[field]; ok {
					fn[field] = value
				}
			}
			ots = append(ots, map[string]any{"type": "function", "function": fn})
		}
		if len(ots) > 0 {
			out["tools"] = ots
		}
	}
	// tool_choice：{type:auto|any|tool,name} → "auto"|"required"|{type:function,function:{name}}（逆 :131-145）。
	if tc, ok := in["tool_choice"].(map[string]any); ok {
		if disabled, ok := tc["disable_parallel_tool_use"].(bool); ok {
			out["parallel_tool_calls"] = !disabled
		}
		switch tc["type"] {
		case "auto":
			out["tool_choice"] = "auto"
		case "any":
			out["tool_choice"] = "required"
		case "none":
			out["tool_choice"] = "none"
		case "tool":
			if name, ok := tc["name"].(string); ok && name != "" {
				out["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": name}}
			}
		}
	}

	body, err := json.Marshal(out)
	return body, stream, err
}

// anthropicSystemToOpenAI：Anthropic system → OpenAI canonical system content。
//   - string → string（原样）
//   - text-block 数组无 cache_control → join \n\n 成 string（零回归，逆 flatten）
//   - text-block 数组带 cache_control → content-parts 数组，保留 cache_control（缓存断点必须活着往下传）
//
// 返回 nil = 无 system（跳过，不加空消息）。
func anthropicSystemToOpenAI(sys any) any {
	switch s := sys.(type) {
	case string:
		if s == "" {
			return nil
		}
		return s
	case []any:
		hasCache := false
		var parts []any
		var plain []string
		for _, raw := range s {
			b, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			t, _ := b["text"].(string)
			if t == "" {
				continue
			}
			plain = append(plain, t)
			tp := map[string]any{"type": "text", "text": t}
			if cc, ok := b["cache_control"]; ok {
				tp["cache_control"] = cc
				hasCache = true
			}
			parts = append(parts, tp)
		}
		if len(parts) == 0 {
			return nil
		}
		if hasCache {
			return parts
		}
		return strings.Join(plain, "\n\n")
	}
	return nil
}

// anthropicAssistantToOpenAI：assistant 块数组（text + tool_use）→ 一条 OpenAI assistant 消息。
func anthropicAssistantToOpenAI(blocks []any) []map[string]any {
	var textParts []string
	var thinkingBlocks []any
	var toolCalls []map[string]any
	var contentParts []any // 多模态/带 cache_control 时用
	hasImage := false
	forceParts := false // 任一块带 cache_control → 用 parts 形态保留缓存标记
	for _, raw := range blocks {
		b, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch b["type"] {
		case "thinking", "redacted_thinking":
			thinkingBlocks = append(thinkingBlocks, b)
		case "text":
			if t, ok := b["text"].(string); ok {
				textParts = append(textParts, t)
				tp := map[string]any{"type": "text", "text": t}
				if cc, ok := b["cache_control"]; ok {
					tp["cache_control"] = cc
					forceParts = true
				}
				contentParts = append(contentParts, tp)
			}
		case "image":
			if part := anthropicImageToOpenAI(b); part != nil {
				contentParts = append(contentParts, part)
				hasImage = true
			}
		case "tool_use":
			args, _ := json.Marshal(b["input"])
			toolCalls = append(toolCalls, map[string]any{
				"id": b["id"], "type": "function",
				"function": map[string]any{"name": b["name"], "arguments": string(args)},
			})
		}
	}
	msg := map[string]any{"role": "assistant"}
	switch {
	case hasImage || forceParts || len(textParts) > 1:
		msg["content"] = contentParts
	case len(textParts) > 0:
		msg["content"] = strings.Join(textParts, "")
	default:
		msg["content"] = nil // 纯工具调用：OpenAI 惯例 content=null
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}
	if len(thinkingBlocks) > 0 {
		msg["_thinking_blocks"] = thinkingBlocks
	}
	return []map[string]any{msg}
}

// anthropicUserToOpenAI：user 块数组 → tool_result 拆成 role:tool 消息 + 其余合成一条 user 消息（保序）。
func anthropicUserToOpenAI(role string, blocks []any) []map[string]any {
	var out []map[string]any
	var userParts []any
	flushUser := func() {
		if len(userParts) == 0 {
			return
		}
		if len(userParts) == 1 {
			// 单纯文本块塌缩为字符串；但带 cache_control 的不塌缩（否则丢缓存标记）。
			if tp, ok := userParts[0].(map[string]any); ok && tp["type"] == "text" && tp["cache_control"] == nil {
				out = append(out, map[string]any{"role": role, "content": tp["text"]})
				userParts = nil
				return
			}
		}
		out = append(out, map[string]any{"role": role, "content": userParts})
		userParts = nil
	}
	for _, raw := range blocks {
		b, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch b["type"] {
		case "text":
			tp := map[string]any{"type": "text", "text": b["text"]}
			if cc, ok := b["cache_control"]; ok {
				tp["cache_control"] = cc
			}
			userParts = append(userParts, tp)
		case "image":
			if part := anthropicImageToOpenAI(b); part != nil {
				userParts = append(userParts, part)
			}
		case "tool_result":
			flushUser() // 保序：先把已累积的 user 内容刷出
			out = append(out, map[string]any{
				"role": "tool", "tool_call_id": b["tool_use_id"],
				"content": flattenToolResultContent(b["content"]),
			})
		}
	}
	flushUser()
	return out
}

// anthropicImageToOpenAI：Anthropic image 块 → OpenAI image_url 部件（逆 anthropicContent:229-246）。
func anthropicImageToOpenAI(b map[string]any) map[string]any {
	src, ok := b["source"].(map[string]any)
	if !ok {
		return nil
	}
	var url string
	switch src["type"] {
	case "base64":
		mt, _ := src["media_type"].(string)
		data, _ := src["data"].(string)
		if mt == "" || data == "" {
			return nil
		}
		url = "data:" + mt + ";base64," + data
	case "url":
		url, _ = src["url"].(string)
	}
	if url == "" {
		return nil
	}
	part := map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}}
	if cc, ok := b["cache_control"]; ok { // 透传 prompt caching 标记（buildRequest 会重新挂到上游 Anthropic 块）
		part["cache_control"] = cc
	}
	return part
}

// flattenToolResultContent：tool_result.content（string 或块数组）→ OpenAI tool 消息 content。
func flattenToolResultContent(content any) any {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []any
		var text []string
		hasImage := false
		for _, raw := range c {
			b, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch b["type"] {
			case "text":
				if t, ok := b["text"].(string); ok {
					text = append(text, t)
					parts = append(parts, map[string]any{"type": "text", "text": t})
				}
			case "image":
				if part := anthropicImageToOpenAI(b); part != nil {
					parts = append(parts, part)
					hasImage = true
				}
			}
		}
		if hasImage || len(parts) > 1 {
			return parts
		}
		return strings.Join(text, "")
	case nil:
		return ""
	default: // number/bool/object 等：序列化为字符串，不丢内容（对抗评审 MEDIUM-1）
		b, _ := json.Marshal(content)
		return string(b)
	}
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

// ════════════════════════ EGRESS：同步转换 ResponseWriter ════════════════════════

// anthropicWriter 包住真实 gin.ResponseWriter，把适配器写出的 OpenAI 响应实时转成 Anthropic 格式。
// 嵌入原 writer：Header/Hijack/CloseNotify/Pusher 等直接透传；只覆写 body 写入与状态相关方法。
type anthropicWriter struct {
	finalized          bool
	gin.ResponseWriter // orig
	stream             bool
	status             int
	body               bytes.Buffer // error / 非流模式累积 OpenAI body
	// SSE 模式：
	done    bool         // 上游 Chat 结束标志，真正的消息终态在 finalize 时发送
	pending bytes.Buffer // 未处理完的 OpenAI SSE 字节
	st      anthropicSSE // SSE 状态机
}

func (w *anthropicWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
func (w *anthropicWriter) Written() bool                     { return w.ResponseWriter.Written() }
func (w *anthropicWriter) Size() int                         { return w.body.Len() }
func (w *anthropicWriter) WriteHeader(code int)              { w.status = code }
func (w *anthropicWriter) WriteHeaderNow()                   {}
func (w *anthropicWriter) Write(b []byte) (int, error)       { return w.ingest(b) }
func (w *anthropicWriter) WriteString(s string) (int, error) { return w.ingest([]byte(s)) }

func (w *anthropicWriter) Flush() {
	if w.isStreamSuccess() {
		w.pumpSSE()
		if w.st.started {
			w.ResponseWriter.Flush()
		}
	}
}

func (w *anthropicWriter) isStreamSuccess() bool {
	return w.stream && w.Status() < 400
}

// ingest：所有 body 写入入口。错误模式/非流模式累积到 body（finalize 转换）；流式成功模式喂 SSE 解析。
func (w *anthropicWriter) ingest(b []byte) (int, error) {
	if w.Status() >= 400 {
		return w.body.Write(b) // 错误：缓冲，finalize 转 Anthropic error 包络
	}
	if w.isStreamSuccess() {
		if w.st.failed {
			return len(b), nil
		}
		n, _ := w.pending.Write(b)
		w.pumpSSE()
		return n, nil
	}
	return w.body.Write(b) // 非流成功：缓冲，finalize 转 Anthropic Messages JSON
}

// The Chat adapter emits canonical data lines. Keep the terminal private
// until the adapter itself has finished without a projection error.
func (w *anthropicWriter) pumpSSE() {
	for !w.st.failed {
		line, err := w.pending.ReadString('\n')
		if err != nil {
			if len(line) > sseMaxEventBytes {
				w.st.failed = true
				return
			}
			w.pending.WriteString(line)
			return
		}
		data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		data = strings.TrimSpace(data)
		if !ok || data == "" {
			continue
		}
		if w.done {
			w.st.failed = true
			return
		}
		if data == "[DONE]" {
			w.done = true
			continue
		}
		if msg, ok := openaiErrorFrame(data); ok {
			w.st.failed = true
			if w.ResponseWriter.Written() {
				w.st.emitError(w.ResponseWriter, msg)
			}
			return
		}
		w.st.handleChunk(w.ResponseWriter, data)
	}
}

// openaiErrorFrame 识别 emitStreamError 注入的 OpenAI 形态 error 帧（顶层 error 对象）。
func openaiErrorFrame(data string) (string, bool) {
	var e struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(data), &e) != nil || e.Error == nil {
		return "", false
	}
	if e.Error.Message == "" {
		return "upstream error", true
	}
	return e.Error.Message, true
}

// finalize：HandleChatCompletions 返回后收尾。
func (w *anthropicWriter) finalize() {
	if w.finalized {
		return
	}
	w.finalized = true
	switch {
	case w.Status() >= 400:
		w.writeErrorEnvelope()
	case w.stream:
		w.pumpSSE()
		if !w.done || w.pending.Len() != 0 {
			w.st.failed = true
		}
		if !w.st.failed {
			w.st.finishStream(w.ResponseWriter)
		}
		if w.st.failed && !w.st.stopped {
			if w.ResponseWriter.Written() {
				w.st.emitError(w.ResponseWriter, "upstream stream ended abnormally")
			} else {
				w.status = http.StatusBadGateway
				w.writeErrorEnvelope()
			}
		}
	default:
		w.writeNonStreamJSON()
	}
}

// writeErrorEnvelope：把缓冲的 OpenAI/laiai 错误 JSON 转成 Anthropic error 包络写给 orig。
func (w *anthropicWriter) writeErrorEnvelope() {
	msg := "request failed"
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(w.body.Bytes(), &parsed) == nil && parsed.Error.Message != "" {
		msg = parsed.Error.Message
	}
	out, _ := json.Marshal(gin.H{"type": "error",
		"error": gin.H{"type": anthropicErrTypeFor(w.Status()), "message": msg}})
	h := w.ResponseWriter.Header()
	h.Set("Content-Type", "application/json")
	// 适配器经 c.Data 写 OpenAI body 时已在真实 header 上钉了旧 Content-Length；转换后长度不同，
	// 不改正会让 net/http 按旧长度截断 Anthropic body（对抗评审 CRITICAL）。重设为转换后长度。
	h.Set("Content-Length", strconv.Itoa(len(out)))
	w.ResponseWriter.WriteHeader(w.Status())
	_, _ = w.ResponseWriter.Write(out)
}

// writeNonStreamJSON：把缓冲的 OpenAI chat-completion JSON 转成 Anthropic Messages JSON 写给 orig。
func (w *anthropicWriter) writeNonStreamJSON() {
	out, ok := w.st.projectJSON(w.body.Bytes())
	h := w.ResponseWriter.Header()
	h.Set("Content-Type", "application/json")
	if !ok { // 解析失败：不向 Anthropic 客户端泄露 OpenAI JSON，回 Anthropic api_error
		w.st.failed = true
		w.st.modelBytes = 0
		w.status = http.StatusBadGateway
		errBody, _ := json.Marshal(gin.H{"type": "error",
			"error": gin.H{"type": "api_error", "message": "upstream returned an unparseable response"}})
		h.Set("Content-Length", strconv.Itoa(len(errBody)))
		w.ResponseWriter.WriteHeader(http.StatusBadGateway)
		_, _ = w.ResponseWriter.Write(errBody)
		return
	}
	// 重设 Content-Length 为转换后 Anthropic body 长度（适配器 c.Data 钉的旧 OpenAI 长度会截断，CRITICAL）。
	h.Set("Content-Length", strconv.Itoa(len(out)))
	w.ResponseWriter.WriteHeader(http.StatusOK)
	_, _ = w.ResponseWriter.Write(out)
}

// invStopReason：OpenAI finish_reason → Anthropic stop_reason（逆 anthropic.go mapStopReason）。
func invStopReason(r string) string {
	switch r {
	case "length":
		return "max_tokens"
	case "tool_calls", "function_call":
		return "tool_use"
	case "content_filter":
		return "refusal"
	default: // stop / 空 → end_turn
		return "end_turn"
	}
}

// ════════════════════════ EGRESS SSE 状态机：OpenAI chunk 流 → Anthropic 事件流 ════════════════════════

type anthropicSSE struct {
	messagesBridge
	started, stopped, textOpen bool
	nextIndex                  int
}

type sseFlusher interface {
	io.Writer
	Flush()
}

func (s *anthropicSSE) handleChunk(w sseFlusher, data string) {
	if s.failed || s.stopped {
		return
	}
	blocks, err := s.consume([]byte(data), true)
	if err != nil {
		s.failed = true
		return
	}
	for _, block := range blocks {
		s.start(w)
		s.modelBytes += messageBlockBytes(block)
		switch block["type"] {
		case "text":
			if !s.textOpen {
				s.openBlock(w, gin.H{"type": "text", "text": ""})
				s.textOpen = true
			}
			s.delta(w, gin.H{"type": "text_delta", "text": block["text"]})
		case "thinking":
			s.closeText(w)
			s.openBlock(w, gin.H{"type": "thinking", "thinking": ""})
			s.delta(w, gin.H{"type": "thinking_delta", "thinking": block["thinking"]})
			s.delta(w, gin.H{"type": "signature_delta", "signature": block["signature"]})
			s.closeBlock(w)
		case "redacted_thinking":
			s.closeText(w)
			s.openBlock(w, block)
			s.closeBlock(w)
		}
	}
	if len(blocks) > 0 {
		w.Flush()
	}
}

func (s *anthropicSSE) start(w sseFlusher) {
	if s.started {
		return
	}
	s.started = true
	writeSSE(w, "message_start", gin.H{
		"type": "message_start",
		"message": gin.H{
			"id": s.identity(), "type": "message", "role": "assistant", "model": s.model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": s.report.fields(),
		},
	})
}

func (s *anthropicSSE) openBlock(w sseFlusher, block gin.H) {
	writeSSE(w, "content_block_start", gin.H{"type": "content_block_start", "index": s.nextIndex, "content_block": block})
}

func (s *anthropicSSE) delta(w sseFlusher, delta gin.H) {
	writeSSE(w, "content_block_delta", gin.H{"type": "content_block_delta", "index": s.nextIndex, "delta": delta})
}

func (s *anthropicSSE) closeBlock(w sseFlusher) {
	writeSSE(w, "content_block_stop", gin.H{"type": "content_block_stop", "index": s.nextIndex})
	s.nextIndex++
}
func (s *anthropicSSE) closeText(w sseFlusher) {
	if s.textOpen {
		s.closeBlock(w)
		s.textOpen = false
	}
}

func (s *anthropicSSE) finishStream(w sseFlusher) {
	if s.stopped || s.failed {
		return
	}
	tools, err := s.complete()
	if err != nil {
		s.failed = true
		return
	}
	s.start(w)
	s.closeText(w)
	for i, tool := range tools {
		tool["input"] = gin.H{}
		s.openBlock(w, tool)
		call := s.calls[i]
		s.delta(w, gin.H{"type": "input_json_delta", "partial_json": string(call.args)})
		s.modelBytes += len(call.args) + len(call.name)
		s.closeBlock(w)
	}
	writeSSE(w, "message_delta", gin.H{
		"type": "message_delta", "delta": gin.H{"stop_reason": invStopReason(s.finish), "stop_sequence": nil},
		"usage": s.report.fields(),
	})
	writeSSE(w, "message_stop", gin.H{"type": "message_stop"})
	w.Flush()
	s.stopped = true
}

func (s *anthropicSSE) emitError(w sseFlusher, msg string) {
	if s.stopped {
		return
	}
	writeSSE(w, "error", gin.H{"type": "error", "error": gin.H{"type": "api_error", "message": msg}})
	w.Flush()
	s.stopped = true
	s.failed = true
}

// writeSSE：写一条 Anthropic SSE 事件（event: 行 + data: 行）。
func writeSSE(w io.Writer, event string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = io.WriteString(w, "event: "+event+"\ndata: "+string(raw)+"\n\n")
}
