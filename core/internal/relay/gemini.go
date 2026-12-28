package relay

import (
	"bytes"
	"context"
	"encoding/json"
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
	if hasToolCall && r != "STOP" {
		return ""
	}
	switch r {
	case "STOP":
		if hasToolCall {
			return "tool_calls"
		}
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
		return "content_filter"
	}
	return ""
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
	if n, ok := toInt(req["n"]); ok && n > 1 {
		gen["candidateCount"] = n
	}
	if stops := bedrockStopSequences(req["stop"]); len(stops) > 0 {
		gen["stopSequences"] = stops
	}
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

	contents, system, err := googleHistory(req)
	if err != nil {
		return nil, err
	}
	out["contents"] = contents
	if len(system) > 0 {
		out["systemInstruction"] = map[string]any{"parts": system}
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
	CandidatesTokenCount, ThoughtsTokenCount int64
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

func chatTokenReport(u usage) gin.H {
	return gin.H{
		"prompt_tokens": u.PromptTokens, "completion_tokens": u.CompletionTokens, "total_tokens": u.PromptTokens + u.CompletionTokens,
		"prompt_tokens_details":     gin.H{"cached_tokens": u.Cached()},
		"completion_tokens_details": gin.H{"reasoning_tokens": u.CompletionTokensDetails.ReasoningTokens},
	}
}
