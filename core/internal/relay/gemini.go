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

// geminiAdapter：Google Gemini 原生协议（generateContent）双向转换（知识库 §5.3）。
// 要点：messages→contents/parts（assistant→model 角色）、system→systemInstruction、
// usageMetadata→usage、finishReason 映射（SAFETY/RECITATION→content_filter）、
// 流式是 SSE 但 chunk 形态与 OpenAI 完全不同（candidates/parts），且无 [DONE]——由我们收尾合成。
type geminiAdapter struct{}

func mapGeminiFinishReason(r string, hasToolCall bool) string {
	if hasToolCall {
		return "tool_calls"
	}
	switch r {
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
		return "content_filter"
	default: // STOP / FINISH_REASON_UNSPECIFIED / OTHER
		return "stop"
	}
}

func (geminiAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	model, _ := req["model"].(string)
	out, err := geminiRequestBody(req)
	if err != nil {
		return nil, err
	}
	action := "generateContent"
	if stream {
		action = "streamGenerateContent?alt=sse"
	}
	body, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(ch.BaseURL, "/")+"/models/"+model+":"+action, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("x-goog-api-key", credential)
	return upReq, nil
}

// geminiRequestBody 把统一 OpenAI 格式请求转成 Gemini generateContent body（供原生 Gemini
// 后端与 Vertex Gemini 复用；action/端点与鉴权由调用方定）。
func geminiRequestBody(req map[string]any) (map[string]any, error) {
	out := map[string]any{}

	// generationConfig
	gen := map[string]any{}
	if mt := requestedMaxOutput(req); mt > 0 { // 同识别 max_tokens 与 max_completion_tokens（与 anthropic 口径一致）
		gen["maxOutputTokens"] = float64(mt)
	}
	if v, ok := req["temperature"]; ok {
		gen["temperature"] = v
	}
	if v, ok := req["top_p"]; ok {
		gen["topP"] = v
	}
	// 结构化输出（response_format → Gemini generationConfig，原 OpenAI 透传渠道才支持的能力补到原生 Gemini）：
	//   {type:"json_object"} → responseMimeType=application/json
	//   {type:"json_schema", json_schema:{schema}} → + responseSchema（OpenAPI 子集）
	if rf, ok := req["response_format"].(map[string]any); ok {
		switch rf["type"] {
		case "json_object":
			gen["responseMimeType"] = "application/json"
		case "json_schema":
			gen["responseMimeType"] = "application/json"
			if js, ok := rf["json_schema"].(map[string]any); ok {
				if schema, ok := js["schema"]; ok {
					// Gemini responseSchema 只收 OpenAPI 3.0 子集，带 JSON-Schema 专有关键字
					// （additionalProperties/title/$schema…）会 400；而 OpenAI strict 规范强制每个
					// object 带 additionalProperties:false——必须递归剥离（对标 NewAPI）。
					gen["responseSchema"] = sanitizeGeminiSchema(schema, 0)
				}
			}
		}
	}
	// 扩展思考：客户端显式提供 Gemini 原生 thinkingConfig 时透传（OpenAI reasoning_effort 不透传，
	// Gemini 不识别该顶层字段）。
	if tc, ok := req["thinkingConfig"].(map[string]any); ok {
		gen["thinkingConfig"] = tc
	}
	if len(gen) > 0 {
		out["generationConfig"] = gen
	}

	// messages → contents/parts；system 提升为 systemInstruction
	var systemParts []string
	var contents []map[string]any
	if rawMsgs, ok := req["messages"].([]any); ok {
		for _, rm := range rawMsgs {
			m, ok := rm.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			switch role {
			case "system":
				if s, ok := m["content"].(string); ok {
					systemParts = append(systemParts, s)
				}
			case "assistant":
				parts := geminiContentParts(m["content"]) // string 或多模态历史 → text/inlineData 部件
				if tcs, ok := m["tool_calls"].([]any); ok {
					for _, rtc := range tcs {
						tc, _ := rtc.(map[string]any)
						if tc == nil {
							continue
						}
						fn, _ := tc["function"].(map[string]any)
						if fn == nil {
							continue
						}
						var args any = map[string]any{}
						if s, ok := fn["arguments"].(string); ok && s != "" {
							_ = json.Unmarshal([]byte(s), &args)
						}
						parts = append(parts, map[string]any{
							"functionCall": map[string]any{"name": fn["name"], "args": args},
						})
					}
				}
				if len(parts) > 0 {
					contents = append(contents, map[string]any{"role": "model", "parts": parts})
				}
			case "tool":
				// functionResponse 需要函数名；OpenAI tool 消息可带 name，缺失时退化为文本部件
				name, _ := m["name"].(string)
				if name == "" {
					if s, ok := m["content"].(string); ok {
						contents = append(contents, map[string]any{"role": "user",
							"parts": []map[string]any{{"text": "[tool result] " + s}}})
					}
					continue
				}
				contents = append(contents, map[string]any{"role": "user",
					"parts": []map[string]any{{"functionResponse": map[string]any{
						"name": name, "response": map[string]any{"content": m["content"]},
					}}}})
			default: // user
				// string 或多模态数组（text/image_url 的 data:URI→inlineData；远程 http 图 Gemini 原生
				// 不收 → 跳过、走兼容渠道）。assistant 历史复用同一 geminiContentParts，转换对称。
				if parts := geminiContentParts(m["content"]); len(parts) > 0 {
					contents = append(contents, map[string]any{"role": "user", "parts": parts})
				}
			}
		}
	}
	if len(contents) == 0 {
		return nil, fmt.Errorf("gemini: no user/assistant messages")
	}
	out["contents"] = contents
	if len(systemParts) > 0 {
		out["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": strings.Join(systemParts, "\n\n")}},
		}
	}

	// tools / tool_choice → functionDeclarations / functionCallingConfig（知识库 §5.3）
	if tools, ok := req["tools"].([]any); ok && len(tools) > 0 {
		var decls []map[string]any
		for _, rt := range tools {
			t, _ := rt.(map[string]any)
			if t == nil {
				continue
			}
			fn, _ := t["function"].(map[string]any)
			if fn == nil {
				continue
			}
			decls = append(decls, map[string]any{
				"name": fn["name"], "description": fn["description"], "parameters": fn["parameters"],
			})
		}
		if len(decls) > 0 {
			out["tools"] = []map[string]any{{"functionDeclarations": decls}}
		}
	}
	switch tc := req["tool_choice"].(type) {
	case string:
		mode := map[string]string{"auto": "AUTO", "required": "ANY", "none": "NONE"}[tc]
		if mode != "" {
			out["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": mode}}
		}
	case map[string]any:
		if fn, ok := tc["function"].(map[string]any); ok {
			out["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{
				"mode": "ANY", "allowedFunctionNames": []any{fn["name"]},
			}}
		}
	}

	return out, nil
}

// geminiContentParts 把 OpenAI 消息 content（string 或多模态数组）统一转成 Gemini parts，供
// user 与 assistant 分支复用（转换对称）：text → {text}；image_url 的 data:base64 URI → {inlineData}。
// 远程 http(s) 图 Gemini 原生不收任意 URL（仅 GCS/File API），跳过——这类图走 OpenAI 兼容渠道透传。
func geminiContentParts(content any) []map[string]any {
	switch c := content.(type) {
	case string:
		if c == "" {
			return nil
		}
		return []map[string]any{{"text": c}}
	case []any:
		var parts []map[string]any
		for _, rp := range c {
			p, ok := rp.(map[string]any)
			if !ok {
				continue
			}
			switch p["type"] {
			case "text":
				if s, ok := p["text"].(string); ok {
					parts = append(parts, map[string]any{"text": s})
				}
			case "image_url":
				iu, _ := p["image_url"].(map[string]any)
				url, _ := iu["url"].(string)
				if mime, data, ok := parseDataURI(url); ok {
					parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": data}})
				}
			}
		}
		return parts
	}
	return nil
}

// sanitizeGeminiSchema 深拷贝并递归剥离 Gemini responseSchema 不接受的 JSON-Schema 专有关键字。
// Gemini 只收 OpenAPI 3.0 Schema 子集；带 additionalProperties/title/$schema 等会 400 INVALID_ARGUMENT。
// 深拷贝（不原地改客户端传入的 map，透传场景下原 req 可能复用）；限深防递归炸栈。对标 NewAPI
// removeAdditionalPropertiesWithDepth。
func sanitizeGeminiSchema(v any, depth int) any {
	if depth > 64 {
		return v
	}
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			switch k {
			case "additionalProperties", "title", "$schema", "$id", "unevaluatedProperties", "patternProperties":
				continue // Gemini OpenAPI 子集不接受 → 剥离
			default:
				out[k] = sanitizeGeminiSchema(val, depth+1) // 递归处理 properties/items/anyOf/oneOf/allOf 等
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = sanitizeGeminiSchema(e, depth+1)
		}
		return out
	default:
		return v
	}
}

// parseDataURI 解析 `data:<mime>;base64,<data>`，用于把 OpenAI image_url 内联图转成 Gemini inlineData。
// 仅接受 base64 形态（视觉图的常态）；非 data: 或非 base64 返回 ok=false。
func parseDataURI(s string) (mime, data string, ok bool) {
	if !strings.HasPrefix(s, "data:") {
		return "", "", false
	}
	rest := s[len("data:"):]
	const marker = ";base64,"
	i := strings.Index(rest, marker)
	if i < 0 {
		return "", "", false
	}
	mime, data = rest[:i], rest[i+len(marker):]
	if mime == "" || data == "" {
		return "", "", false
	}
	return mime, data, true
}

type geminiUsage struct {
	PromptTokenCount        int64 `json:"promptTokenCount"` // 含缓存部分（Gemini 口径，总输入）
	CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
	CachedContentTokenCount int64 `json:"cachedContentTokenCount"` // promptTokenCount 的缓存子集（折扣价）
	ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`      // 思考 token：Google 按 output 计费且**不含**在 candidates 内
}

// completionTotal：计费口径的输出 token = candidates + thoughts。
// Gemini 思考模型（thinkingConfig）的思考 token 由 Google 按 output 价实扣但与
// candidatesTokenCount 分列——只取 candidates 会系统性少收（思考密集时漏 ~95% 输出成本）。
// 负值各自钳 0（对抗 review：异常上游不得拉低计费或把 actual 算成负）。
func (g geminiUsage) completionTotal() int64 {
	c, t := g.CandidatesTokenCount, g.ThoughtsTokenCount
	if c < 0 {
		c = 0
	}
	if t < 0 {
		t = 0
	}
	return c + t
}

type geminiCandidate struct {
	Index   int `json:"index"`
	Content struct {
		Parts []geminiPart `json:"parts"`
	} `json:"content"`
	FinishReason string `json:"finishReason"`
}

// geminiPart：一个响应部件。除 text/functionCall 外，还转换保真处理（丝滑度批 A）：
//   - thought=true 的 text → reasoning_content（A-4：思考摘要不混入正文）
//   - inlineData（图像等二进制输出）→ markdown data URI 拼进 content（A-3：图像模型产物不丢）
//   - executableCode / codeExecutionResult（代码执行工具）→ markdown 代码块/结果拼进 content（A-3）
type geminiPart struct {
	Text         string `json:"text"`
	Thought      bool   `json:"thought"`
	FunctionCall *struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"functionCall"`
	InlineData *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData"`
	ExecutableCode *struct {
		Language string `json:"language"`
		Code     string `json:"code"`
	} `json:"executableCode"`
	CodeExecutionResult *struct {
		Outcome string `json:"outcome"`
		Output  string `json:"output"`
	} `json:"codeExecutionResult"`
}

// renderGeminiPart：把非 functionCall 部件渲染到 text/reasoning 两个 builder（流/非流共用，
// 保证口径一致）。functionCall 由调用方单独处理（tool_calls 语义）。
func renderGeminiPart(p geminiPart, text, reasoning *strings.Builder) {
	switch {
	case p.Thought && p.Text != "":
		reasoning.WriteString(p.Text) // 思考摘要 → reasoning_content（A-4）
	case p.Text != "":
		text.WriteString(p.Text)
	case p.InlineData != nil && p.InlineData.Data != "":
		mime := p.InlineData.MimeType
		if mime == "" {
			mime = "application/octet-stream"
		}
		fmt.Fprintf(text, "\n![](data:%s;base64,%s)\n", mime, p.InlineData.Data) // 图像输出（A-3）
	case p.ExecutableCode != nil && p.ExecutableCode.Code != "":
		fmt.Fprintf(text, "\n```%s\n%s\n```\n", strings.ToLower(p.ExecutableCode.Language), p.ExecutableCode.Code)
	case p.CodeExecutionResult != nil && p.CodeExecutionResult.Output != "":
		fmt.Fprintf(text, "\n```\n%s\n```\n", p.CodeExecutionResult.Output)
	}
}

func (geminiAdapter) pipeJSON(c *gin.Context, body io.Reader) (usage, int, error) {
	raw, err := readResponseBody(body, maxJSONResponseBytes)
	if err != nil {
		return usage{}, 0, errStreamReadFail
	}
	var resp geminiResult
	if unmarshalJSON(raw, &resp) != nil || presentJSON(resp.Error) {
		return usage{}, 0, errInvalidOutput
	}
	u := geminiReport(resp.UsageMetadata)
	blocked := resp.PromptFeedback != nil && resp.PromptFeedback.BlockReason != ""
	if blocked {
		resp.Candidates = []geminiCandidate{{FinishReason: "SAFETY"}}
	}
	if len(resp.Candidates) == 0 || len(resp.Candidates) > maxChoiceCount || (!blocked && len(resp.Candidates) < c.GetInt(chatChoiceCountKey)) {
		return usage{}, 0, errInvalidOutput
	}
	seen := make(map[int]bool)
	choices := make([]gin.H, 0, len(resp.Candidates))
	for _, cand := range resp.Candidates {
		if cand.Index < 0 || cand.Index >= len(resp.Candidates) || seen[cand.Index] {
			return usage{}, 0, errInvalidOutput
		}
		seen[cand.Index] = true
		var text, reasoning strings.Builder
		var tools []gin.H
		for _, part := range cand.Content.Parts {
			renderGeminiPart(part, &text, &reasoning)
			if part.FunctionCall != nil {
				if part.FunctionCall.Name == "" || len(part.FunctionCall.Args) > 0 && !validJSONObject(part.FunctionCall.Args) {
					return usage{}, 0, errInvalidOutput
				}
				tools = append(tools, mapGeminiPart(part, cand.Index, len(tools), false))
			}
		}
		finish := mapGeminiFinishReason(cand.FinishReason, len(tools) > 0)
		if text.Len() == 0 && reasoning.Len() == 0 && len(tools) == 0 && finish == "stop" {
			return usage{}, 0, errInvalidOutput
		}
		msg := gin.H{"role": "assistant", "content": text.String()}
		if reasoning.Len() > 0 {
			msg["reasoning_content"] = reasoning.String()
		}
		if len(tools) > 0 {
			msg["tool_calls"] = tools
			if text.Len() == 0 {
				msg["content"] = nil
			}
		}
		if cand.Index == 0 {
			u.FinishReason = finish
		}
		choices = append(choices, gin.H{"index": cand.Index, "message": msg, "finish_reason": finish})
	}
	result := gin.H{"id": "chatcmpl-gemini", "object": "chat.completion", "model": publicModel(c, resp.ModelVersion), "choices": choices}
	if u.Present {
		result["usage"] = chatTokenReport(u)
	}
	if blocked {
		result["promptFeedback"] = resp.PromptFeedback
	}
	c.JSON(http.StatusOK, result)
	u.completed = true
	return u, len(raw), nil
}

func chatTokenReport(u usage) gin.H {
	return gin.H{
		"prompt_tokens": u.PromptTokens, "completion_tokens": u.CompletionTokens, "total_tokens": u.PromptTokens + u.CompletionTokens,
		"prompt_tokens_details":     gin.H{"cached_tokens": u.Cached()},
		"completion_tokens_details": gin.H{"reasoning_tokens": u.CompletionTokensDetails.ReasoningTokens},
	}
}

func (geminiAdapter) pipeSSE(c *gin.Context, body io.Reader) (usage, int, error) {
	sseHeaders(c)
	sink := chunkSink{w: c.Writer}
	var u usage
	progress := geminiProgress{expected: c.GetInt(chatChoiceCountKey)}
	type output struct {
		tools     int
		finish    string
		delivered bool
	}
	choices := map[int]*output{}
	emit := func(i int, delta gin.H) {
		sink.emit(gin.H{"object": "chat.completion.chunk", "choices": []gin.H{{"index": i, "delta": delta}}})
	}
	err := pumpProtocol(c.Request.Context(), body, c.Writer, func(e *protocolEvent) error {
		if len(e.data) == 0 {
			return nil
		}
		var chunk geminiResult
		if err := progress.accept(e, &chunk); err != nil {
			return err
		}
		if chunk.UsageMetadata != nil {
			u = geminiReport(chunk.UsageMetadata)
		}
		if progress.blocked {
			choices[0] = &output{finish: "content_filter"}
			return nil
		}
		for _, cand := range chunk.Candidates {
			state := choices[cand.Index]
			if state == nil {
				state = &output{}
				choices[cand.Index] = state
			}
			for _, part := range cand.Content.Parts {
				var text, reason strings.Builder
				renderGeminiPart(part, &text, &reason)
				if text.Len() == 0 && reason.Len() == 0 && part.FunctionCall == nil {
					continue
				}
				if !state.delivered {
					emit(cand.Index, gin.H{"role": "assistant"})
					state.delivered = true
				}
				if reason.Len() > 0 {
					emit(cand.Index, gin.H{"reasoning_content": reason.String()})
				}
				if text.Len() > 0 {
					emit(cand.Index, gin.H{"content": text.String()})
				}
				if part.FunctionCall != nil {
					if part.FunctionCall.Name == "" || len(part.FunctionCall.Args) > 0 && !validJSONObject(part.FunctionCall.Args) {
						return errInvalidOutput
					}
					emit(cand.Index, gin.H{"tool_calls": []gin.H{mapGeminiPart(part, cand.Index, state.tools, true)}})
					state.tools++
					e.kind = eventTool
				}
			}
			if cand.FinishReason != "" {
				state.finish = mapGeminiFinishReason(cand.FinishReason, state.tools > 0)
				if !state.delivered && state.finish == "stop" {
					return errInvalidOutput
				}
			}
		}
		return sink.err
	})
	if err == nil && !progress.complete() {
		err = errMissingTerminal
	}
	if err != nil {
		return u, sink.n, endStream(c, err)
	}
	final := make([]gin.H, 0, len(choices))
	for i := range len(choices) {
		if choices[i] == nil || choices[i].finish == "" {
			return u, sink.n, endStream(c, errMissingTerminal)
		}
		final = append(final, gin.H{"index": i, "delta": gin.H{}, "finish_reason": choices[i].finish})
	}
	u.completed = true
	u.FinishReason = choices[0].finish
	last := gin.H{"object": "chat.completion.chunk", "choices": final}
	if u.Present {
		last["usage"] = chatTokenReport(u)
	}
	sink.emit(last)
	sink.done()
	return u, sink.n, sink.err
}
