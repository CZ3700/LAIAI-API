package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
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
	converted, err := chatToResponsesRequest(req, stream)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(converted)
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
func chatToResponsesRequest(req map[string]any, stream bool) (map[string]any, error) {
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
	for _, k := range []string{"temperature", "top_p", "parallel_tool_calls", "service_tier", "metadata", "user"} {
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
		} else {
			return nil, unavailableFeature("response_format.type")
		}
	}

	// Only a leading plain system instruction can be lifted without
	// changing role or order. Keep later instructions in the input sequence.
	input := make([]any, 0, 4)
	msgs, _ := req["messages"].([]any)
	if len(msgs) == 0 {
		return nil, invalidField("messages")
	}
	for i, rm := range msgs {
		m, _ := rm.(map[string]any)
		role := stringValue(m["role"])
		path := fmt.Sprintf("messages[%d]", i)
		if i == 0 && role == "system" && stringValue(m["content"]) != "" {
			out["instructions"] = m["content"]
			continue
		}
		switch role {
		case "tool", "function":
			callID := stringValue(m["tool_call_id"])
			if callID == "" {
				return nil, invalidField(path + ".tool_call_id")
			}
			var result any = m["content"]
			if _, ok := result.(string); !ok {
				parts := chatContentToResponsesParts(result, "input_text")
				if len(parts) == 0 {
					return nil, unavailableFeature(path + ".content")
				}
				result = parts
			}
			input = append(input, map[string]any{"type": "function_call_output", "call_id": callID, "output": result})
		case "assistant", "system", "developer", "user":
			textType := "input_text"
			if role == "assistant" {
				textType = "output_text"
			}
			if m["content"] != nil {
				content := chatContentToResponsesParts(m["content"], textType)
				if len(content) == 0 {
					return nil, unavailableFeature(path + ".content")
				}
				input = append(input, map[string]any{"role": role, "content": content})
			}
			calls, _ := m["tool_calls"].([]any)
			if m["content"] == nil && len(calls) == 0 {
				return nil, invalidField(path + ".content")
			}
			for j, v := range calls {
				tc, _ := v.(map[string]any)
				fn, _ := tc["function"].(map[string]any)
				if role != "assistant" || tc["type"] != "function" || stringValue(tc["id"]) == "" || stringValue(fn["name"]) == "" || !validToolArguments(stringValue(fn["arguments"])) {
					return nil, unavailableFeature(fmt.Sprintf("%s.tool_calls[%d]", path, j))
				}
				input = append(input, map[string]any{
					"type": "function_call", "call_id": tc["id"],
					"name": fn["name"], "arguments": fn["arguments"],
				})
			}
		default:
			return nil, unavailableFeature(path + ".role")
		}
	}
	out["input"] = input

	// tools：chat 嵌套 → Responses 扁平
	if tools, ok := req["tools"].([]any); ok && len(tools) > 0 {
		var rts []map[string]any
		for i, rt := range tools {
			t, _ := rt.(map[string]any)
			fn, _ := t["function"].(map[string]any)
			if t["type"] != "function" || stringValue(fn["name"]) == "" {
				return nil, unavailableFeature(fmt.Sprintf("tools[%d].type", i))
			}
			flat := map[string]any{"type": "function", "name": fn["name"]}
			if v, ok := fn["strict"]; ok {
				flat["strict"] = v
			}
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
		fn, _ := tc["function"].(map[string]any)
		if tc["type"] != "function" || stringValue(fn["name"]) == "" {
			return nil, unavailableFeature("tool_choice")
		}
		out["tool_choice"] = map[string]any{"type": "function", "name": fn["name"]}
	case nil:
	default:
		return nil, invalidField("tool_choice")
	}
	return out, nil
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

// chatContentToResponsesParts：chat message.content → Responses content parts（textType=input_text|output_text）。
// 纯文本返回 [{type:textType,text}]；含图像返回混合 parts；nil content 返回 nil（跳过该消息）。
func chatContentToResponsesParts(content any, textType string) []any {
	switch c := content.(type) {
	case string:
		return []any{map[string]any{"type": textType, "text": c}}
	case []any:
		var parts []any
		for _, raw := range c {
			p, ok := raw.(map[string]any)
			if !ok {
				return nil
			}
			switch p["type"] {
			case "text":
				if _, ok := p["text"].(string); !ok {
					return nil
				}
				parts = append(parts, map[string]any{"type": textType, "text": p["text"]})
			case "image_url":
				if iu, ok := p["image_url"].(map[string]any); ok && stringValue(iu["url"]) != "" {
					img := map[string]any{"type": "input_image", "image_url": iu["url"]}
					if d, ok := iu["detail"].(string); ok && d != "" {
						img["detail"] = d
					}
					parts = append(parts, img)
				} else {
					return nil
				}
			default:
				return nil
			}
		}
		if len(parts) == 0 {
			return nil
		}
		return parts
	}
	return nil
}
