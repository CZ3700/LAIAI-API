package relay

// Converse 和 ConverseStream 复用既有 SigV4。凭据为 ak|sk|region[|session_token]。
// 模型已经由当前路由版本映射。所有外部响应只回显调用方的公开模型名。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// respModelKey：relay 在 c.Set 里存对外 model 名，供不含 model 的上游响应（bedrock Converse）回显用。
const respModelKey = "laiai_resp_model"

type bedrockAdapter struct{}

// parseBedrockCred：ak|sk|region[|session_token]。
func parseBedrockCred(credential string) (ak, sk, region, token string, err error) {
	parts := strings.Split(credential, "|")
	if len(parts) < 3 || len(parts) > 4 {
		return "", "", "", "", fmt.Errorf("bedrock credential must be ak|sk|region[|token]")
	}
	ak, sk, region = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2])
	if len(parts) >= 4 {
		token = strings.TrimSpace(parts[3])
	}
	if ak == "" || sk == "" || region == "" {
		return "", "", "", "", fmt.Errorf("bedrock credential fields must be non-empty")
	}
	return ak, sk, region, token, nil
}

func (bedrockAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	// req["model"] 已由 relay 经 ch.UpstreamModel 映射成上游名（relay.go），直接用——
	// 不再二次 UpstreamModel（对抗 review：与其它 adapter 对齐，避免链式映射跳变）。
	modelID := reqModel(req)
	var ak, sk, region, token string
	bearer := ch.Provider == ProviderBedrockBearer
	if bearer {
		if !ch.admitsFixedChat(modelID) || !ValidCloudAPIKey(credential) {
			return nil, unavailableFeature("deployment")
		}
		location := bedrockBearerRoot.FindStringSubmatch(strings.TrimSuffix(ch.BaseURL, "/"))
		if len(location) != 2 {
			return nil, unavailableFeature("deployment")
		}
		region = location[1]
	} else {
		var err error
		ak, sk, region, token, err = parseBedrockCred(credential)
		if err != nil {
			return nil, err
		}
	}

	// OpenAI messages → Converse messages（content 数组 {text}）+ system 提顶层。
	if !bedrockModelName.MatchString(modelID) || !cloudLocation.MatchString(region) {
		return nil, unavailableFeature("deployment")
	}
	if field := bedrockControlMissing(req); field != "" {
		return nil, unavailableFeature(field)
	}
	body, err := bedrockMessages(req)
	if err != nil {
		return nil, err
	}
	inf := map[string]any{}
	if v := requestedMaxOutput(req); v > 0 {
		inf["maxTokens"] = v
	} else {
		inf["maxTokens"] = defaultMaxTokens // Bedrock 必须给 maxTokens
	}
	if v, ok := req["temperature"].(float64); ok {
		inf["temperature"] = v
	}
	if v, ok := req["top_p"].(float64); ok {
		inf["topP"] = v
	}
	if stop := bedrockStopSequences(req["stop"]); len(stop) > 0 {
		inf["stopSequences"] = stop
	}
	body["inferenceConfig"] = inf

	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	op := "converse"
	if stream {
		op = "converse-stream"
	}
	u := &url.URL{
		Scheme: "https",
		Host:   "bedrock-runtime." + region + ".amazonaws.com",
		Path:   "/model/" + modelID + "/" + op,
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(string(raw)))
	if err != nil {
		return nil, err
	}
	upReq.Header.Set("Content-Type", "application/json")
	if stream {
		upReq.Header.Set("Accept", "application/vnd.amazon.eventstream")
	}
	if bearer {
		upReq.Header.Set("Authorization", "Bearer "+credential)
	} else {
		sigV4Sign(upReq, "bedrock", region, ak, sk, token, raw, time.Now())
	}
	return upReq, nil
}

func bedrockStopSequences(stop any) []string {
	switch s := stop.(type) {
	case string:
		if s != "" {
			return []string{s}
		}
	case []any:
		var out []string
		for _, v := range s {
			if str, ok := v.(string); ok && str != "" {
				out = append(out, str)
			}
		}
		return out
	}
	return nil
}

// reqModel：取请求 model 字段（buildRequest 前已由 relay 覆盖成上游名前的对外名，这里再经 UpstreamModel）。
func reqModel(req map[string]any) string {
	m, _ := req["model"].(string)
	return m
}

// mapBedrockStopReason：Converse stopReason → OpenAI finish_reason。
func mapBedrockStopReason(r string) string {
	switch r {
	case "max_tokens":
		return "length"
	case "tool_use":
		return "tool_calls"
	case "content_filtered", "guardrail_intervened":
		return "content_filter"
	case "end_turn", "stop_sequence":
		return "stop"
	default:
		return ""
	}
}
