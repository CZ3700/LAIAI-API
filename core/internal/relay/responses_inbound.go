package relay

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/idgen"
)

// MediaResponseHandler separates submission from the long delivery wait.
// A durable task owns the terminal log, including definitive rejections.
type MediaResponseHandler interface {
	HostsResponse(model string) bool
	CreateMediaResponse(*gin.Context, *identity.APIKey, string, []byte, MediaDeadlines) (deliver func(), recorded bool)
	LookupMediaResponse(*gin.Context, *identity.APIKey, string) bool
}

type MediaDeadlines struct {
	First, End time.Time
	Heartbeat  time.Duration
}

func (r *Relay) mediaDeadlines(start time.Time) MediaDeadlines {
	total := cmp.Or(r.streamMaxDuration, StreamMaxDuration)
	first := cmp.Or(r.upstreamFirstByteTimeout, UpstreamFirstByteTimeout)
	idle := cmp.Or(r.streamChunkIdleTimeout, StreamChunkTimeout)
	return MediaDeadlines{First: start.Add(min(first, total)), End: start.Add(total), Heartbeat: max(10*time.Millisecond, min(15*time.Second, idle/2))}
}

func MediaResponseError(c *gin.Context, status int, message string) {
	kind := responsesErrTypeFor(status)
	if status == http.StatusConflict || status == http.StatusUnprocessableEntity {
		kind = "invalid_request_error"
	}
	responsesErr(c, status, kind, message)
}

// Keep the write deadline through the actual HTTP flush, including small
// JSON bodies that would otherwise sit in net/http's buffer until return.
func WriteMediaJSON(c *gin.Context, out gin.H) {
	WriteMediaJSONStatus(c, http.StatusOK, out)
}

// WriteMediaJSONStatus also covers accepted submissions awaiting confirmation.
func WriteMediaJSONStatus(c *gin.Context, status int, out gin.H) {
	w := trackWire(c)
	defer w.idle()
	c.JSON(status, out)
	if w.writeErr == nil {
		w.Flush()
	}
}

// WriteHostedFrame uses the same downstream timeout and short-write check
// as ordinary streaming. Clear the deadline before the next worker wait.
func WriteHostedFrame(c *gin.Context, frame []byte) bool {
	if c.Request.Context().Err() != nil {
		return false
	}
	w := trackWire(c)
	defer w.idle()
	if _, err := w.Write(frame); err != nil {
		return false
	}
	w.Flush()
	return w.writeErr == nil
}

// Responses and Chat share one authentication, admission, attempt and settlement
// pipeline. Only the selected endpoint determines whether conversion is needed.
func (r *Relay) HandleResponses(c *gin.Context) {
	op := ModeResponses
	if c.Request.URL.Path == "/api/v3/responses" {
		op = ModeArkResponses
	}
	r.handleResponsesOperation(c, &protocolEnvelope{operation: op})
}
func (r *Relay) handleResponsesOperation(c *gin.Context, e *protocolEnvelope) {
	c.Set(ingressProtocolKey, "responses")
	r.handleProtocol(c, e)
}

// responsesErr 写 Responses 形态错误包络（{error:{type,message,code,param}}）。
func responsesErr(c *gin.Context, status int, errType, msg string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"type": errType, "message": msg, "code": nil, "param": nil}})
}

// responsesErrTypeFor 把 HTTP 状态映射到 Responses/OpenAI error.type。
func responsesErrTypeFor(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusPaymentRequired:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusRequestEntityTooLarge:
		return "invalid_request_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	default:
		return "api_error"
	}
}

// ════════════════════════ INGRESS：Responses 请求 → OpenAI canonical chat ════════════════════════

// responsesToOpenAIRequest 把 Responses 请求转成 OpenAI chat 请求体。返回 (openaiBody, stream, err)。
func responsesToOpenAIRequest(raw []byte) ([]byte, bool, error) {
	var in map[string]any
	if err := parseProtocolRequest(raw, &in, &protocolEnvelope{operation: ModeResponses}); err != nil {
		return nil, false, fmt.Errorf("invalid json")
	}
	// 无状态边界：无法续接已存储会话/模板，诚实拒绝（不静默丢上下文）。
	if s, _ := in["previous_response_id"].(string); s != "" {
		return nil, false, fmt.Errorf("previous_response_id is not supported: this gateway is stateless, resend full input")
	}
	if in["conversation"] != nil {
		return nil, false, fmt.Errorf("conversation is not supported: this gateway is stateless")
	}
	// prompt 模板（服务端存储的 prompt.id）同样是服务端状态 → 拒绝（裸字符串 prompt 不带 id 不拦）。
	if p, ok := in["prompt"].(map[string]any); ok && p["id"] != nil {
		return nil, false, fmt.Errorf("prompt templates are not supported: this gateway is stateless")
	}

	out := map[string]any{}
	model, _ := in["model"].(string)
	if model == "" {
		return nil, false, fmt.Errorf("model is required")
	}
	out["model"] = model

	stream, _ := in["stream"].(bool)
	if stream {
		out["stream"] = true
	}
	// max_output_tokens → max_tokens
	if mt, ok := toInt(in["max_output_tokens"]); ok && mt > 0 {
		out["max_tokens"] = mt
	}
	for _, k := range []string{"temperature", "top_p", "parallel_tool_calls", "service_tier", "metadata", "user"} {
		if v, ok := in[k]; ok {
			out[k] = v
		}
	}
	// reasoning.effort → chat reasoning_effort（canonical OpenAI 字段；上游不识别则由 param_override 处理）
	if rz, ok := in["reasoning"].(map[string]any); ok {
		if eff, ok := rz["effort"].(string); ok && eff != "" {
			out["reasoning_effort"] = eff
		}
	}

	// input（string | 数组）+ instructions → messages
	messages := make([]map[string]any, 0, 4)
	if instr := flattenResponsesInstructions(in["instructions"]); instr != "" {
		messages = append(messages, map[string]any{"role": "system", "content": instr})
	}
	msgs, ierr := responsesInputToMessages(in["input"])
	if ierr != nil {
		return nil, false, ierr
	}
	messages = append(messages, msgs...)
	if len(messages) == 0 {
		return nil, false, fmt.Errorf("input is required")
	}
	out["messages"] = messages

	// tools：Responses 扁平 {type:function,name,description,parameters} → chat 嵌套 {type:function,function:{...}}。
	// Only the lossless function subset is expressible by Chat.
	if tools, ok := in["tools"].([]any); ok && len(tools) > 0 {
		var ots []map[string]any
		for i, rt := range tools {
			t, ok := rt.(map[string]any)
			if !ok || t["type"] != "function" || t["name"] == nil {
				return nil, false, fmt.Errorf("tools[%d].type is not supported by the chat bridge", i)
			}
			fn := map[string]any{"name": t["name"]}
			if v, ok := t["strict"]; ok {
				fn["strict"] = v
			}
			if p, ok := t["parameters"]; ok {
				fn["parameters"] = p
			}
			if d, ok := t["description"]; ok {
				fn["description"] = d
			}
			ots = append(ots, map[string]any{"type": "function", "function": fn})
		}
		if len(ots) > 0 {
			out["tools"] = ots
		}
	}
	// tool_choice：字符串（auto/none/required）直传；{type:function,name} → {type:function,function:{name}}。
	switch tc := in["tool_choice"].(type) {
	case string:
		out["tool_choice"] = tc
	case map[string]any:
		if tc["type"] == "function" {
			if name, ok := tc["name"].(string); ok && name != "" {
				out["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": name}}
			}
		}
	}
	// text.format → response_format（json_schema 需把 name/schema/strict 收进 json_schema 子对象）。
	if text, ok := in["text"].(map[string]any); ok {
		if rf := responsesTextFormatToResponseFormat(text["format"]); rf != nil {
			out["response_format"] = rf
		}
	}

	body, err := json.Marshal(out)
	return body, stream, err
}

// flattenResponsesInstructions：instructions 为 string 直接返回，其余（null/对象）返回空。
func flattenResponsesInstructions(instr any) string {
	if s, ok := instr.(string); ok {
		return s
	}
	return ""
}

// responsesInputToMessages：Responses input（string | item 数组）→ OpenAI messages。
func responsesInputToMessages(input any) ([]map[string]any, error) {
	switch v := input.(type) {
	case nil:
		return nil, nil
	case string:
		if v == "" {
			return nil, nil
		}
		return []map[string]any{{"role": "user", "content": v}}, nil
	case []any:
		var out []map[string]any
		// 并行工具调用：Responses 把一个助手回合的多个 function_call 作为相邻 item 回传。
		// 必须合并进**同一条** assistant 消息的 tool_calls 数组——逐个拆成独立 assistant 消息
		// 会让紧随的 tool 结果消息找不到完整的 tool_calls 归属，上游 chat 400。
		var pendingTools []map[string]any
		flushTools := func() {
			if len(pendingTools) == 0 {
				return
			}
			// 若上一条已是无 tool_calls 的 assistant 消息（其文本回合），挂到它上（chat 允许 content+tool_calls）
			if n := len(out); n > 0 && out[n-1]["role"] == "assistant" {
				if _, has := out[n-1]["tool_calls"]; !has {
					out[n-1]["tool_calls"] = pendingTools
					pendingTools = nil
					return
				}
			}
			out = append(out, map[string]any{"role": "assistant", "content": nil, "tool_calls": pendingTools})
			pendingTools = nil
		}
		for _, raw := range v {
			item, ok := raw.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("invalid input item")
			}
			switch item["type"] {
			case "function_call": // 助手侧工具调用 → 累积进当前 assistant.tool_calls
				callID, _ := item["call_id"].(string)
				name, _ := item["name"].(string)
				args, _ := item["arguments"].(string)
				if name == "" || callID == "" || !validToolArguments(args) {
					return nil, fmt.Errorf("invalid function call")
				}
				pendingTools = append(pendingTools, map[string]any{
					"id": callID, "type": "function",
					"function": map[string]any{"name": name, "arguments": args},
				})
			case "function_call_output": // 工具结果 → role:tool（先刷出累积的工具调用）
				flushTools()
				callID, _ := item["call_id"].(string)
				out = append(out, map[string]any{
					"role": "tool", "tool_call_id": callID,
					"content": stringifyResponsesOutput(item["output"]),
				})
			case "item_reference": // 引用已存储的历史 item = 服务端状态 → 拒绝（无状态边界）
				return nil, fmt.Errorf("input item_reference is not supported: this gateway is stateless, resend full input")
			case nil, "", "message": // message（含无 type 但有 role 的项）
				flushTools()
				role, _ := item["role"].(string)
				if role == "" {
					role = "user"
				}
				content := responsesContentToOpenAI(item["content"])
				if content == nil {
					return nil, fmt.Errorf("unsupported message content")
				}
				out = append(out, map[string]any{"role": role, "content": content})
			default:
				return nil, fmt.Errorf("unsupported input item")
			}
		}
		flushTools()
		return out, nil
	default:
		return nil, fmt.Errorf("input must be a string or an array")
	}
}

// responsesContentToOpenAI：message.content（string | part 数组）→ OpenAI content（string 或 parts）。
// input_text→text、input_image→image_url、output_text（历史 assistant 回合）→text。
func responsesContentToOpenAI(content any) any {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []any
		var singleText string
		for _, raw := range c {
			p, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch p["type"] {
			case "input_text", "output_text", "text":
				if t, ok := p["text"].(string); ok {
					singleText = t
					parts = append(parts, map[string]any{"type": "text", "text": t})
				}
			case "input_image":
				if url := responsesImageURL(p["image_url"]); url != "" {
					ip := map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}}
					if d, ok := p["detail"].(string); ok && d != "" {
						ip["image_url"].(map[string]any)["detail"] = d
					}
					parts = append(parts, ip)
				}
			}
		}
		if len(parts) == 0 || len(parts) != len(c) {
			return nil
		}
		if len(parts) == 1 && parts[0].(map[string]any)["type"] == "text" {
			return singleText
		}
		return parts
	}
	return nil
}

// responsesImageURL：input_image.image_url 为裸字符串或 {url:string}。
func responsesImageURL(v any) string {
	switch u := v.(type) {
	case string:
		return u
	case map[string]any:
		s, _ := u["url"].(string)
		return s
	}
	return ""
}

// stringifyResponsesOutput：function_call_output.output（string 或结构）→ tool 消息 content 字符串。
func stringifyResponsesOutput(v any) string {
	switch o := v.(type) {
	case string:
		return o
	case nil:
		return ""
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

// responsesTextFormatToResponseFormat：Responses text.format → OpenAI chat response_format。
func responsesTextFormatToResponseFormat(format any) map[string]any {
	f, ok := format.(map[string]any)
	if !ok {
		return nil
	}
	ftype, _ := f["type"].(string)
	switch ftype {
	case "json_schema":
		js := map[string]any{}
		for _, k := range []string{"name", "schema", "strict", "description"} {
			if v, ok := f[k]; ok {
				js[k] = v
			}
		}
		return map[string]any{"type": "json_schema", "json_schema": js}
	case "json_object", "text":
		return map[string]any{"type": ftype}
	}
	return nil
}

// ════════════════════════ EGRESS：同步转换 ResponseWriter ════════════════════════

// responsesWriter 包住真实 gin.ResponseWriter，把适配器写出的 OpenAI 响应实时转成 Responses 格式。
type responsesWriter struct {
	finalized bool
	gin.ResponseWriter
	stream     bool
	status     int
	body       bytes.Buffer // error / 非流模式累积 OpenAI body
	sseStarted bool
	pending    bytes.Buffer
	event      bytes.Buffer
	sawDone    bool
	sink       responseBridgeSink
	st         responsesSSE
}

func (w *responsesWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
func (w *responsesWriter) Written() bool                     { return w.sseStarted }
func (w *responsesWriter) Size() int                         { return w.body.Len() }
func (w *responsesWriter) WriteHeader(code int)              { w.status = code }
func (w *responsesWriter) WriteHeaderNow()                   {}
func (w *responsesWriter) Write(b []byte) (int, error)       { return w.ingest(b) }
func (w *responsesWriter) WriteString(s string) (int, error) { return w.ingest([]byte(s)) }

func (w *responsesWriter) Flush() {
	if w.sseStarted {
		w.sink.Flush()
	}
}

func (w *responsesWriter) ingest(b []byte) (int, error) {
	if err := w.sink.check(); err != nil {
		return 0, err
	}
	if !w.stream || w.Status() >= 400 {
		if len(b) > maxJSONResponseBytes-w.body.Len() {
			w.st.failed = true
			return 0, errStreamReadFail
		}
		return w.body.Write(b)
	}
	if w.st.failed {
		return 0, errStreamReadFail
	}
	if !w.sseStarted {
		w.sseStarted = true
		w.ResponseWriter.Header().Del("Content-Length")
		w.ResponseWriter.WriteHeader(http.StatusOK)
	}
	n := len(b)
	for len(b) > 0 {
		line, rest, complete := bytes.Cut(b, []byte{'\n'})
		if len(line) > maxRequestBodySize-w.pending.Len() {
			w.st.emitError(&w.sink, "upstream event too large")
			return 0, errStreamReadFail
		}
		w.pending.Write(line)
		if !complete {
			break
		}
		w.pumpLine(bytes.TrimSuffix(w.pending.Bytes(), []byte{'\r'}))
		w.pending.Reset()
		if err := w.sink.check(); err != nil {
			return 0, err
		}
		if w.st.failed {
			return 0, errStreamReadFail
		}
		b = rest
	}
	return n, nil
}

// A [DONE] marker is provisional until the upstream adapter exits normally.
// Delay only the terminal event. Deltas are delivered as they arrive.
func (w *responsesWriter) pumpLine(line []byte) {
	if len(line) != 0 {
		data, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			return
		}
		if w.sawDone || len(data) >= maxRequestBodySize-w.event.Len() {
			w.st.emitError(&w.sink, "invalid upstream event")
			return
		}
		w.event.Write(bytes.TrimPrefix(data, []byte(" ")))
		w.event.WriteByte('\n')
		return
	}
	if w.event.Len() == 0 {
		return
	}
	data := bytes.TrimSuffix(w.event.Bytes(), []byte{'\n'})
	if bytes.Equal(data, []byte("[DONE]")) {
		w.sawDone = true
	} else {
		w.st.handleChunk(&w.sink, data)
	}
	w.event.Reset()
}

func (w *responsesWriter) finalize(upstreamErr error) {
	if w.finalized {
		return
	}
	w.finalized = true
	switch {
	case w.Status() >= 400:
		w.st.failed = true
		w.writeErrorEnvelope()
	case w.st.failed:
	case !w.stream:
		w.writeNonStreamJSON()
	case upstreamErr != nil || !w.sawDone || w.pending.Len() != 0 || w.event.Len() != 0:
		w.st.emitError(&w.sink, "upstream stream ended abnormally")
	default:
		w.st.finishStream(&w.sink)
	}
}

func (w *responsesWriter) writeErrorEnvelope() {
	msg := "request failed"
	out, _ := json.Marshal(gin.H{"error": gin.H{
		"type": responsesErrTypeFor(w.Status()), "message": msg, "code": nil, "param": nil}})
	h := w.ResponseWriter.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(out))) // 适配器钉的旧 OpenAI 长度会截断转换后 body（CRITICAL）
	w.ResponseWriter.WriteHeader(w.Status())
	_, _ = w.sink.Write(out)
}

func (w *responsesWriter) writeNonStreamJSON() {
	out, ok := w.st.convertJSON(w.body.Bytes())
	if ok && w.st.model != "" {
		out, _ = publicResponse(out, w.st.model)
	}
	h := w.ResponseWriter.Header()
	h.Set("Content-Type", "application/json")
	if !ok {
		w.st.failed = true
		errBody, _ := json.Marshal(gin.H{"error": gin.H{
			"type": "api_error", "message": "upstream returned an unparseable response", "code": nil, "param": nil}})
		h.Set("Content-Length", strconv.Itoa(len(errBody)))
		w.ResponseWriter.WriteHeader(http.StatusBadGateway)
		_, _ = w.sink.Write(errBody)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(out)))
	w.ResponseWriter.WriteHeader(http.StatusOK)
	_, _ = w.sink.Write(out)
}

// openaiRespToResponses：OpenAI chat-completion → Responses 响应 JSON。
func openaiRespToResponses(raw []byte) ([]byte, bool) {
	return new(responsesSSE).convertJSON(raw)
}

func (s *responsesSSE) convertJSON(raw []byte) ([]byte, bool) {
	var resp bridgeChat
	u, valid := resp.decode(raw, false)
	if !valid {
		return nil, false
	}
	ch := resp.Choices[0]
	if !finishMatchesTools(ch.FinishReason, len(ch.Message.ToolCalls)) {
		return nil, false
	}
	s.finish, s.tokens = ch.FinishReason, u
	respID := "resp_" + strings.TrimPrefix(resp.ID, "chatcmpl-")
	output := make([]any, 0, 2)
	// 思考内容还原（批 A 保真闭环）：Responses 原生 reasoning 输出项（summary_text），Codex 等预期它，
	// 无 signature 往返问题。放在 message 前（reasoning 先于答案，符合 Responses 语义）。
	if ch.Message.ReasoningContent != "" {
		output = append(output, map[string]any{
			"type": "reasoning", "id": "rs_" + idgen.NewULID(),
			"summary": []any{map[string]any{"type": "summary_text", "text": ch.Message.ReasoningContent}},
		})
	}
	if ch.Message.Content != "" {
		output = append(output, map[string]any{
			"type": "message", "id": "msg_" + idgen.NewULID(), "status": "completed", "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": ch.Message.Content, "annotations": []any{}}},
		})
	}
	if ch.Message.Refusal != "" {
		output = append(output, gin.H{"type": "message", "id": "msg_" + idgen.NewULID(), "status": "completed", "role": "assistant", "content": []any{gin.H{"type": "refusal", "refusal": ch.Message.Refusal}}})
	}
	seen := make(map[string]bool)
	for idx, tc := range ch.Message.ToolCalls {
		args := tc.Function.Arguments
		if tc.Index != nil && *tc.Index != idx || tc.Type != "" && tc.Type != "function" || tc.ID == "" || seen[tc.ID] || tc.Function.Name == "" || !validToolArguments(args) {
			return nil, false
		}
		seen[tc.ID] = true
		output = append(output, map[string]any{
			"type": "function_call", "id": "fc_" + idgen.NewULID(), "status": "completed",
			"call_id": tc.ID, "name": tc.Function.Name, "arguments": args,
		})
	}
	status, incompleteDetails := responsesStatusFor(ch.FinishReason)
	if status == "completed" && len(output) == 0 {
		return nil, false
	}
	out := map[string]any{
		"id": respID, "object": "response", "created_at": resp.Created,
		"status": status, "model": resp.Model,
		"output": output, "usage": bridgeUsage(s.tokens),
		"error": nil, "incomplete_details": incompleteDetails,
	}
	b, err := json.Marshal(s.controls.apply(out))
	return b, err == nil
}

// responsesStatusFor：chat finish_reason → Responses (status, incomplete_details)。
// length/content_filter 是"未跑完"终态 → status=incomplete + 具体 reason；其余 → completed。
func responsesStatusFor(finishReason string) (string, any) {
	switch finishReason {
	case "length":
		return "incomplete", map[string]any{"reason": "max_output_tokens"}
	case "content_filter":
		return "incomplete", map[string]any{"reason": "content_filter"}
	default:
		return "completed", nil
	}
}

// responsesUsage：内部 usage → Responses usage（input_tokens/output_tokens/details）。
// reasoning：思考 token 子集（Gemini thoughts / OpenAI o 系），对抗 review——此前恒 0 与 chat 面回显不一致。
func responsesUsage(prompt, completion, cached, reasoning int64) map[string]any {
	return map[string]any{
		"input_tokens": prompt, "output_tokens": completion, "total_tokens": prompt + completion,
		"input_tokens_details":  map[string]any{"cached_tokens": cached},
		"output_tokens_details": map[string]any{"reasoning_tokens": reasoning},
	}
}

// ════════════════════════ EGRESS SSE 状态机：OpenAI chunk 流 → Responses 事件流 ════════════════════════

type responsesSSE struct {
	seq         int
	created     bool
	id          string
	model       string
	created0    int64
	wireID      string
	controls    responseControls
	tokens      usage
	outputBytes int

	parts     map[string]*responseBridgePart
	partOrder []*responseBridgePart
	failed    bool

	// 工具调用：OpenAI tool index → 状态
	toolItems map[int]*respToolItem
	toolOrder []int

	nextIndex int
	finish    string
	stopped   bool
}

type respToolItem struct {
	itemIndex int
	id        string // Responses item id（fc_...）
	callID    string // OpenAI tool call id → Responses call_id
	name      string
	args      strings.Builder
}

func (s *responsesSSE) nextSeq() int {
	n := s.seq
	s.seq++
	return n
}

func (s *responsesSSE) respID() string {
	if s.id == "" {
		s.id = "resp_" + idgen.NewULID()
	}
	return s.id
}

// handleChunk：处理一个 OpenAI chunk。
func (s *responsesSSE) handleChunk(w sseFlusher, data []byte) {
	if s.stopped {
		return
	}
	var ck bridgeChat
	u, valid := ck.decode(data, true)
	if !valid || ck.ID != "" && s.wireID != "" && ck.ID != s.wireID || len(ck.Choices) > 0 && s.finish != "" {
		s.emitError(w, "invalid upstream stream")
		return
	}
	if ck.ID != "" && s.wireID == "" {
		s.wireID = ck.ID
		if s.id == "" {
			s.id = "resp_" + strings.TrimPrefix(ck.ID, "chatcmpl-")
		}
	}
	if ck.Model != "" && s.model == "" {
		s.model = ck.Model
	}
	if ck.Created > 0 && s.created0 == 0 {
		s.created0 = ck.Created
	}
	if !s.created {
		s.emitCreated(w)
	}
	if u.Present {
		s.tokens = u
	}
	for _, choice := range ck.Choices {
		s.finish = choice.FinishReason
		d := choice.Delta
		if d == nil {
			continue
		}
		s.outputBytes += len(d.Content) + len(d.ReasoningContent) + len(d.Refusal)
		if s.outputBytes > maxRequestBodySize {
			s.emitError(w, "upstream output too large")
			return
		}
		s.appendPart(w, "summary_text", d.ReasoningContent)
		s.appendPart(w, "output_text", d.Content)
		s.appendPart(w, "refusal", d.Refusal)
		for _, tc := range d.ToolCalls {
			s.outputBytes += len(tc.ID) + len(tc.Function.Name) + len(tc.Function.Arguments)
			if tc.Index == nil || *tc.Index < 0 || *tc.Index >= 1024 || tc.Type != "" && tc.Type != "function" || s.outputBytes > maxRequestBodySize {
				s.emitError(w, "invalid upstream tool call")
				return
			}
			s.appendToolCall(w, *tc.Index, tc.ID, tc.Function.Name, tc.Function.Arguments)
			if s.failed {
				return
			}
		}
	}
	w.Flush()
}

func (s *responsesSSE) emitCreated(w sseFlusher) {
	s.created = true
	s.toolItems = map[int]*respToolItem{}
	writeResponsesEvent(w, "response.created", map[string]any{
		"type": "response.created", "sequence_number": s.nextSeq(),
		"response": s.controls.apply(map[string]any{
			"id": s.respID(), "object": "response", "created_at": s.created0,
			"status": "in_progress", "model": s.model, "output": []any{}, "usage": nil,
			"error": nil, "incomplete_details": nil,
		}),
	})
	writeResponsesEvent(w, "response.in_progress", map[string]any{
		"type": "response.in_progress", "sequence_number": s.nextSeq(),
		"response": s.controls.apply(map[string]any{"id": s.respID(), "object": "response", "status": "in_progress", "model": s.model}),
	})
}

// appendToolCall：工具调用增量。首见此 index → 开 function_call item；args 增量 → function_call_arguments.delta。
func (s *responsesSSE) appendToolCall(w sseFlusher, idx int, id, name, args string) {
	it, exists := s.toolItems[idx]
	if !exists {
		if id == "" || name == "" {
			s.emitError(w, "missing tool identity")
			return
		}
		for _, prior := range s.toolItems {
			if prior.callID == id {
				s.emitError(w, "duplicate call id")
				return
			}
		}
		it = &respToolItem{itemIndex: s.nextIndex, id: "fc_" + idgen.NewULID(), callID: id, name: name}
		s.nextIndex++
		s.toolItems[idx] = it
		s.toolOrder = append(s.toolOrder, idx)
		writeResponsesEvent(w, "response.output_item.added", map[string]any{
			"type": "response.output_item.added", "sequence_number": s.nextSeq(), "output_index": it.itemIndex,
			"item": map[string]any{"type": "function_call", "id": it.id, "status": "in_progress",
				"call_id": it.callID, "name": it.name, "arguments": ""},
		})
	} else if id != "" && id != it.callID || name != "" && name != it.name {
		s.emitError(w, "inconsistent tool identity")
		return
	}
	if args != "" {
		it.args.WriteString(args)
		writeResponsesEvent(w, "response.function_call_arguments.delta", map[string]any{
			"type": "response.function_call_arguments.delta", "sequence_number": s.nextSeq(),
			"item_id": it.id, "output_index": it.itemIndex, "delta": args,
		})
	}
}

// finishStream：收到 [DONE] → 闭合所有开块 + response.completed（携带完整 output + usage）。
func (s *responsesSSE) finishStream(w sseFlusher) {
	if s.stopped {
		return
	}
	if !s.created || s.finish == "" || s.nextIndex == 0 && s.finish != "length" && s.finish != "content_filter" || !finishMatchesTools(s.finish, len(s.toolItems)) {
		s.emitError(w, "upstream response missing terminal data")
		return
	}
	for idx, it := range s.toolItems {
		if idx >= len(s.toolItems) || it.callID == "" || it.name == "" || !validToolArguments(it.args.String()) {
			s.emitError(w, "incomplete tool arguments")
			return
		}
	}
	output := make([]any, s.nextIndex)
	for _, p := range s.partOrder {
		output[p.index] = s.finishPart(w, p)
	}
	// 闭合各 function_call 块（按首见顺序）
	for _, idx := range s.toolOrder {
		it := s.toolItems[idx]
		args := it.args.String()

		writeResponsesEvent(w, "response.function_call_arguments.done", map[string]any{
			"type": "response.function_call_arguments.done", "sequence_number": s.nextSeq(),
			"item_id": it.id, "output_index": it.itemIndex, "arguments": args,
		})
		fcItem := map[string]any{"type": "function_call", "id": it.id, "status": "completed",
			"call_id": it.callID, "name": it.name, "arguments": args}
		writeResponsesEvent(w, "response.output_item.done", map[string]any{
			"type": "response.output_item.done", "sequence_number": s.nextSeq(),
			"output_index": it.itemIndex, "item": fcItem,
		})
		output[it.itemIndex] = fcItem
	}

	// length/content_filter 终态 → 发 response.incomplete（而非 completed）+ incomplete_details（协议正确性）。
	status, incompleteDetails := responsesStatusFor(s.finish)
	eventType := "response.completed"
	if status == "incomplete" {
		eventType = "response.incomplete"
	}
	writeResponsesEvent(w, eventType, map[string]any{
		"type": eventType, "sequence_number": s.nextSeq(),
		"response": s.controls.apply(map[string]any{
			"id": s.respID(), "object": "response", "created_at": s.created0,
			"status": status, "model": s.model, "output": output,
			"usage": bridgeUsage(s.tokens),
			"error": nil, "incomplete_details": incompleteDetails,
		}),
	})
	s.stopped = true
	w.Flush()
}

// emitError：流中途上游错误 → response.failed（或流未开始时的 error 事件），标记 stopped。
func (s *responsesSSE) emitError(w sseFlusher, msg string) {
	s.failed = true
	if s.stopped {
		return
	}
	if !s.created {
		s.emitCreated(w)
	}
	writeResponsesEvent(w, "response.failed", map[string]any{
		"type": "response.failed", "sequence_number": s.nextSeq(),
		"response": map[string]any{
			"id": s.respID(), "object": "response", "status": "failed",
			"error": map[string]any{"type": "api_error", "code": "upstream_error", "message": msg},
		},
	})
	s.stopped = true
	w.Flush()
}

// writeResponsesEvent：写一条 Responses SSE 事件（event: 行 + data: 行；无 [DONE]，靠 EOF 结束）。
func writeResponsesEvent(w io.Writer, event string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = io.WriteString(w, "event: "+event+"\ndata: "+string(raw)+"\n\n")
}
