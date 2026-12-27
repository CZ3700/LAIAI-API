package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// openaiResponsesAdapter：上游只支持 OpenAI Responses API（/v1/responses）时的适配器
// （如 Codex 系模型、只暴露 Responses 的聚合网关）。对内仍是 OpenAI chat 契约：
//   - buildRequest：chat 请求 → Responses 请求，POST <base>/responses。
//   - pipeJSON/pipeSSE：Responses 响应/事件流 → chat 完成/chunk 流（+ [DONE]）。
//
// 运营侧把"只支持 Responses 的上游"渠道 provider 标为 openai-responses 家族即完成
// "平台自动选择转换链"（指令 §3.2 验收：只配 Responses 上游时 chat 客户端仍能用）。
// 与入站 /v1/responses 是精确镜像：入站是 Responses客户端→chat上游，出站是 chat客户端→Responses上游。
type openaiResponsesAdapter struct{}

func (openaiResponsesAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	body, err := json.Marshal(chatToResponsesRequest(req, stream))
	if err != nil {
		return nil, err
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(ch.BaseURL, "/")+"/responses", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("Authorization", "Bearer "+credential)
	return upReq, nil
}

// chatToResponsesRequest：OpenAI chat 请求 → Responses 请求。
func chatToResponsesRequest(req map[string]any, stream bool) map[string]any {
	out := map[string]any{"model": req["model"], "store": false}
	if stream {
		out["stream"] = true
	}
	// max_tokens / max_completion_tokens → max_output_tokens（取较大者）
	var maxOut float64
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		if v, ok := req[k].(float64); ok && v > maxOut {
			maxOut = v
		}
	}
	if maxOut > 0 {
		out["max_output_tokens"] = maxOut
	}
	for _, k := range []string{"temperature", "top_p"} {
		if v, ok := req[k]; ok {
			out[k] = v
		}
	}
	// reasoning_effort → reasoning:{effort, summary:"auto"}
	if eff, ok := req["reasoning_effort"].(string); ok && eff != "" {
		out["reasoning"] = map[string]any{"effort": eff, "summary": "auto"}
	}
	// response_format → text.format（json_schema 展平 name/schema/strict 进 format 顶层）
	if rf, ok := req["response_format"].(map[string]any); ok {
		if tf := chatResponseFormatToTextFormat(rf); tf != nil {
			out["text"] = map[string]any{"format": tf}
		}
	}

	// messages → instructions（system/developer）+ input 数组
	var instructions []string
	input := make([]any, 0, 4)
	msgs, _ := req["messages"].([]any)
	for _, rm := range msgs {
		m, ok := rm.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		switch role {
		case "system", "developer":
			if s := chatMessageText(m["content"]); s != "" {
				instructions = append(instructions, s)
			}
		case "tool", "function":
			callID, _ := m["tool_call_id"].(string)
			input = append(input, map[string]any{
				"type": "function_call_output", "call_id": callID,
				"output": chatMessageText(m["content"]),
			})
		case "assistant":
			if content := chatContentToResponsesParts(m["content"], "output_text"); content != nil {
				input = append(input, map[string]any{"role": "assistant", "content": content})
			}
			// tool_calls → function_call items（紧跟 assistant 消息，保序）
			if tcs, ok := m["tool_calls"].([]any); ok {
				for _, rtc := range tcs {
					tc, ok := rtc.(map[string]any)
					if !ok {
						continue
					}
					fn, _ := tc["function"].(map[string]any)
					if fn == nil {
						continue
					}
					args, _ := fn["arguments"].(string)
					if args == "" {
						args = "{}"
					}
					input = append(input, map[string]any{
						"type": "function_call", "call_id": tc["id"],
						"name": fn["name"], "arguments": args,
					})
				}
			}
		default: // user
			if content := chatContentToResponsesParts(m["content"], "input_text"); content != nil {
				input = append(input, map[string]any{"role": role, "content": content})
			}
		}
	}
	if len(instructions) > 0 {
		out["instructions"] = strings.Join(instructions, "\n\n")
	}
	out["input"] = input

	// tools：chat 嵌套 → Responses 扁平
	if tools, ok := req["tools"].([]any); ok && len(tools) > 0 {
		var rts []map[string]any
		for _, rt := range tools {
			t, ok := rt.(map[string]any)
			if !ok || t["type"] != "function" {
				continue
			}
			fn, _ := t["function"].(map[string]any)
			if fn == nil {
				continue
			}
			flat := map[string]any{"type": "function", "name": fn["name"]}
			if d, ok := fn["description"]; ok {
				flat["description"] = d
			}
			if p, ok := fn["parameters"]; ok {
				flat["parameters"] = p
			}
			rts = append(rts, flat)
		}
		if len(rts) > 0 {
			out["tools"] = rts
		}
	}
	// tool_choice：字符串直传；{type:function,function:{name}} → {type:function,name}
	switch tc := req["tool_choice"].(type) {
	case string:
		out["tool_choice"] = tc
	case map[string]any:
		if tc["type"] == "function" {
			if fn, ok := tc["function"].(map[string]any); ok {
				if name, ok := fn["name"].(string); ok && name != "" {
					out["tool_choice"] = map[string]any{"type": "function", "name": name}
				}
			}
		}
	}
	return out
}

// chatResponseFormatToTextFormat：chat response_format → Responses text.format。
func chatResponseFormatToTextFormat(rf map[string]any) map[string]any {
	rtype, _ := rf["type"].(string)
	switch rtype {
	case "json_schema":
		out := map[string]any{"type": "json_schema"}
		if js, ok := rf["json_schema"].(map[string]any); ok {
			for _, k := range []string{"name", "schema", "strict", "description"} {
				if v, ok := js[k]; ok {
					out[k] = v
				}
			}
		}
		return out
	case "json_object", "text":
		return map[string]any{"type": rtype}
	}
	return nil
}

// chatMessageText：chat message.content（string | parts）→ 纯文本（拼接 text parts）。
func chatMessageText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, raw := range c {
			if p, ok := raw.(map[string]any); ok {
				if t, ok := p["text"].(string); ok {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "")
	}
	return ""
}

// chatContentToResponsesParts：chat message.content → Responses content parts（textType=input_text|output_text）。
// 纯文本返回 [{type:textType,text}]；含图像返回混合 parts；nil content 返回 nil（跳过该消息）。
func chatContentToResponsesParts(content any, textType string) []any {
	switch c := content.(type) {
	case string:
		if c == "" {
			return nil
		}
		return []any{map[string]any{"type": textType, "text": c}}
	case []any:
		var parts []any
		for _, raw := range c {
			p, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch p["type"] {
			case "text":
				parts = append(parts, map[string]any{"type": textType, "text": p["text"]})
			case "image_url":
				if iu, ok := p["image_url"].(map[string]any); ok {
					img := map[string]any{"type": "input_image", "image_url": iu["url"]}
					if d, ok := iu["detail"].(string); ok && d != "" {
						img["detail"] = d
					}
					parts = append(parts, img)
				}
			}
		}
		if len(parts) == 0 {
			return nil
		}
		return parts
	}
	return nil
}

// ════════════════════════ 非流式：Responses 响应 → chat 完成 ════════════════════════

func (openaiResponsesAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, maxJSONResponseBytes)
	if err != nil {
		return usage{}, 0, fmt.Errorf("%w: %v", errStreamReadFail, err)
	}
	var resp outboundResponseBody
	if json.Unmarshal(raw, &resp) != nil || presentJSON(resp.Error) || len(resp.Output) == 0 || resp.Status != "" && resp.Status != "completed" && resp.Status != "incomplete" {
		return usage{}, 0, errInvalidOutput
	}
	var refusal string
	var text strings.Builder
	var toolCalls []gin.H
	for _, item := range resp.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				if part.Type == "output_text" {
					text.WriteString(part.Text)
				}
				if part.Type == "refusal" {
					refusal = part.Refusal
				}
			}
		case "function_call":
			callID := item.CallID
			if callID == "" {
				callID = item.ID
			}
			if item.Name == "" || callID == "" || !json.Valid([]byte(item.Arguments)) {
				return usage{}, 0, errInvalidOutput
			}
			args := item.Arguments
			toolCalls = append(toolCalls, gin.H{
				"id": callID, "type": "function",
				"function": gin.H{"name": item.Name, "arguments": args},
			})
		}
	}
	if text.Len() == 0 && len(toolCalls) == 0 && refusal == "" && resp.Status != "incomplete" {
		return usage{}, 0, errInvalidOutput
	}
	message := gin.H{"role": "assistant", "content": text.String()}
	if refusal != "" {
		message["refusal"] = refusal
	}
	if len(toolCalls) > 0 {
		message["tool_calls"] = toolCalls
		if text.Len() == 0 {
			message["content"] = nil
		}
	}
	u := resp.Usage.counts()
	u.FinishReason = resp.finishReason(len(toolCalls) > 0)
	u.completed = true
	result := gin.H{"id": "chatcmpl-" + strings.TrimPrefix(resp.ID, "resp_"), "model": publicModel(c, resp.Model), "object": "chat.completion", "created": resp.Created, "choices": []gin.H{{"index": 0, "message": message, "finish_reason": u.FinishReason}}}
	if u.Present {
		result["usage"] = chatTokenReport(u)
	}
	c.JSON(http.StatusOK, result)
	if resp.Status == "incomplete" || resp.IncompleteDetails != nil {
		return u, len(raw), errResponseIncomplete
	}
	return u, len(raw), nil
}

type responsesItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	} `json:"content"`
}

// ════════════════════════ 流式：Responses 事件流 → chat chunk 流 ════════════════════════

type outboundResponseUsage struct {
	Input        *int64 `json:"input_tokens"`
	Output       *int64 `json:"output_tokens"`
	InputDetails struct {
		Cached int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputDetails struct {
		Reasoning int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (r *outboundResponseUsage) counts() usage {
	if r == nil || r.Input == nil && r.Output == nil {
		return usage{}
	}
	u := usage{Present: true, missingInput: r.Input == nil, missingOutput: r.Output == nil}
	if r.Input != nil {
		u.PromptTokens = max(0, *r.Input)
	}
	if r.Output != nil {
		u.CompletionTokens = max(0, *r.Output)
	}
	u.PromptTokensDetails.CachedTokens = max(0, r.InputDetails.Cached)
	u.CompletionTokensDetails.ReasoningTokens = max(0, r.OutputDetails.Reasoning)
	return u
}

type outboundResponseBody struct {
	ID                string                 `json:"id"`
	Status            string                 `json:"status"`
	Model             string                 `json:"model"`
	Created           int64                  `json:"created_at"`
	Output            []responsesItem        `json:"output"`
	Usage             *outboundResponseUsage `json:"usage"`
	Error             json.RawMessage        `json:"error"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}

type outboundResponseEvent struct {
	Type         string                `json:"type"`
	ItemID       string                `json:"item_id"`
	Delta        string                `json:"delta"`
	Arguments    string                `json:"arguments"`
	OutputIndex  int                   `json:"output_index"`
	ContentIndex int                   `json:"content_index"`
	Item         *responsesItem        `json:"item"`
	Response     *outboundResponseBody `json:"response"`
	Error        json.RawMessage       `json:"error"`
}

func (r *outboundResponseBody) finishReason(tools bool) string {
	if r.IncompleteDetails != nil {
		switch r.IncompleteDetails.Reason {
		case "max_output_tokens":
			return "length"
		case "content_filter":
			return "content_filter"
		}
	}
	if tools {
		return "tool_calls"
	}
	return "stop"
}

func (openaiResponsesAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	sink := chunkSink{w: c.Writer}
	var u usage
	var streamModel, streamID string
	type toolState struct {
		index    int
		args     []byte
		complete bool
	}
	tools := make(map[string]*toolState)
	sentText := map[[2]int]bool{}
	sentRole, ended, incomplete := false, false, false
	var argBytes int
	emit := func(delta gin.H) {
		if !sentRole {
			sentRole = true
			sink.emit(gin.H{"id": streamID, "model": streamModel, "object": "chat.completion.chunk", "choices": []gin.H{{"index": 0, "delta": gin.H{"role": "assistant"}}}})
		}
		sink.emit(gin.H{"id": streamID, "model": streamModel, "object": "chat.completion.chunk", "choices": []gin.H{{"index": 0, "delta": delta}}})
	}
	argsDelta := func(t *toolState, delta string) error {
		if t == nil || t.complete || len(delta) > maxToolArgumentBytes-argBytes {
			return errInvalidOutput
		}
		if delta != "" {
			t.args = append(t.args, delta...)
			argBytes += len(delta)
			emit(gin.H{"tool_calls": []gin.H{{"index": t.index, "function": gin.H{"arguments": delta}}}})
		}
		return sink.err
	}
	closeTool := func(t *toolState, full string) error {
		if t == nil {
			return errInvalidOutput
		}
		if full != "" {
			if !strings.HasPrefix(full, string(t.args)) {
				return errInvalidOutput
			}
			if len(full) > len(t.args) {
				if err := argsDelta(t, full[len(t.args):]); err != nil {
					return err
				}
			}
		}
		if len(t.args) == 0 || !json.Valid(t.args) {
			return errInvalidOutput
		}
		t.complete = true
		return nil
	}
	handleItem := func(item responsesItem, index int, final bool) error {
		switch item.Type {
		case "function_call":
			if item.ID == "" || item.Name == "" {
				return errInvalidOutput
			}
			t := tools[item.ID]
			if t == nil {
				if len(tools) >= maxChoiceCount {
					return errInvalidOutput
				}
				t = &toolState{index: len(tools)}
				tools[item.ID] = t
				callID := item.CallID
				if callID == "" {
					callID = item.ID
				}
				emit(gin.H{"tool_calls": []gin.H{{"index": t.index, "id": callID, "type": "function", "function": gin.H{"name": item.Name, "arguments": ""}}}})
			} else if !final {
				return errInvalidOutput
			}
			if final {
				return closeTool(t, item.Arguments)
			}
			if item.Arguments != "" {
				return argsDelta(t, item.Arguments)
			}
		case "message":
			for ci, part := range item.Content {
				ref := [2]int{index, ci}
				if sentText[ref] {
					continue
				}
				if part.Type == "output_text" && part.Text != "" {
					emit(gin.H{"content": part.Text})
					sentText[ref] = true
				} else if part.Type == "refusal" && part.Refusal != "" {
					emit(gin.H{"refusal": part.Refusal})
					sentText[ref] = true
				}
			}
		}
		return sink.err
	}
	err := pumpProtocol(c.Request.Context(), body, c.Writer, func(e *protocolEvent) error {
		if len(e.data) == 0 {
			return nil
		}
		var v outboundResponseEvent
		if unmarshalJSON(e.data, &v) != nil || v.Type == "" || (len(e.name) > 0 && v.Type != string(e.name)) {
			return errInvalidOutput
		}
		if v.Type == "response.failed" || v.Type == "error" || presentJSON(v.Error) || v.Response != nil && presentJSON(v.Response.Error) {
			return errUpstreamReported
		}
		if v.OutputIndex < 0 || v.OutputIndex >= 4096 || v.ContentIndex < 0 || v.ContentIndex >= 4096 || len(sentText) > 4096 {
			return errInvalidOutput
		}
		if v.Response != nil {
			if v.Response.ID != "" {
				id := "chatcmpl-" + strings.TrimPrefix(v.Response.ID, "resp_")
				if streamID != "" && id != streamID {
					return errInvalidOutput
				}
				streamID = id
			}
			if v.Response.Model != "" {
				streamModel = publicModel(c, v.Response.Model)
			}
		}
		switch v.Type {
		case "response.output_text.delta", "response.refusal.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if v.Delta == "" {
				return nil
			}
			key := "reasoning_content"
			if v.Type == "response.output_text.delta" || v.Type == "response.refusal.delta" {
				key = "content"
				if v.Type == "response.refusal.delta" {
					key = "refusal"
				}
				sentText[[2]int{v.OutputIndex, v.ContentIndex}] = true
			}
			emit(gin.H{key: v.Delta})
			e.kind = eventDelta
		case "response.output_item.added", "response.output_item.done":
			if v.Item == nil {
				return errInvalidOutput
			}
			if v.Item.Type == "function_call" {
				e.kind = eventTool
			}
			return handleItem(*v.Item, v.OutputIndex, v.Type == "response.output_item.done")
		case "response.function_call_arguments.delta":
			e.kind = eventTool
			return argsDelta(tools[v.ItemID], v.Delta)
		case "response.function_call_arguments.done":
			return closeTool(tools[v.ItemID], v.Arguments)
		case "response.completed", "response.incomplete":
			if v.Response == nil || v.Response.Status != "" && v.Response.Status != strings.TrimPrefix(v.Type, "response.") {
				return errInvalidOutput
			}
			incomplete = v.Type == "response.incomplete"
			u = v.Response.Usage.counts()
			for i, item := range v.Response.Output {
				if err := handleItem(item, i, true); err != nil {
					return err
				}
			}
			if !incomplete {
				if !sentRole {
					return errInvalidOutput
				}
				for _, tool := range tools {
					if err := closeTool(tool, ""); err != nil {
						return err
					}
				}
			}
			ended = true
			u.completed = true
			u.FinishReason = v.Response.finishReason(len(tools) > 0)
			e.kind = eventCompleted
			return errTerminalRead
		}
		return sink.err
	})
	if err == nil && !ended {
		err = errMissingTerminal
	}
	if err != nil {
		return u, sink.n, endStream(c, err)
	}
	final := gin.H{"id": streamID, "model": streamModel, "object": "chat.completion.chunk", "choices": []gin.H{{"index": 0, "delta": gin.H{}, "finish_reason": u.FinishReason}}}
	if u.Present {
		final["usage"] = chatTokenReport(u)
	}
	sink.emit(final)
	sink.done()
	if sink.err != nil {
		return u, sink.n, sink.err
	}
	if incomplete {
		return u, sink.n, errResponseIncomplete
	}
	return u, sink.n, nil
}
