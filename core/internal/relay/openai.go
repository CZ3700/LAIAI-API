package relay

import (
	"bytes"
	"context"
	"io"
	"net/http"
)

var (
	sseDataPrefixBytes = []byte("data: ")
	sseDoneMarkerBytes = []byte("[DONE]")
)

// openaiAdapter：OpenAI 兼容上游（含 OpenAI 本尊与众多兼容协议厂商）。
// 请求/响应均为透传；流式注入 stream_options.include_usage（usage 三档抽取第一档）。
type openaiAdapter struct{}

var sseIncludeUsageSuffix = []byte(`,"stream_options":{"include_usage":true}}`)

func hasIncludeUsageTrue(req map[string]any) bool {
	if req == nil {
		return false
	}
	so, ok := req["stream_options"].(map[string]any)
	if !ok {
		return false
	}
	v, ok := so["include_usage"].(bool)
	return ok && v
}

// buildRequestRaw avoids JSON re-marshaling on the same-protocol OpenAI hot path when the
// inbound rawBody has not been mutated by model mapping, overrides, or safety clamps.
func (a openaiAdapter) buildRequestRaw(ctx context.Context, ch *Channel, credential string, rawBody []byte, req map[string]any, stream bool) (*http.Request, error) {
	if len(rawBody) == 0 {
		return a.buildRequest(ctx, ch, credential, req, stream)
	}
	head := rawBody
	var tail []byte
	if stream && !hasIncludeUsageTrue(req) {
		if req != nil && req["stream_options"] != nil {
			return a.buildRequest(ctx, ch, credential, req, stream)
		}
		trimmed := bytes.TrimSpace(rawBody)
		if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
			return a.buildRequest(ctx, ch, credential, req, stream)
		}
		inner := bytes.TrimSpace(trimmed[1 : len(trimmed)-1])
		if len(inner) == 0 {
			return a.buildRequest(ctx, ch, credential, req, stream)
		}
		head, tail = trimmed[:len(trimmed)-1], sseIncludeUsageSuffix
	}
	spec, err := formatModeSpec("openai", ch, ModeChat, "")
	if err != nil {
		return nil, err
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.URL, nil)
	if err != nil {
		return nil, err
	}
	upReq.ContentLength = int64(len(head) + len(tail))
	upReq.Body = &rawUpload{head: head, tail: tail}
	upReq.GetBody = func() (io.ReadCloser, error) { return &rawUpload{head: head, tail: tail}, nil }
	upReq.Header.Set("Content-Type", "application/json")
	spec.applyAuth(upReq, credential)
	return upReq, nil
}

func (openaiAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	if stream {
		ensureIncludeUsage(req) // 保留 override/客户端兄弟字段，强制 include_usage（对抗 review）
	}
	body, err := marshalJSON(req)
	if err != nil {
		return nil, err
	}
	// 端点/鉴权查 (format×mode) 矩阵（contract v2）。openai 家族 chat 走 ch.upstreamURL——
	// 自定义端点路径（0036 advanced_custom）：upstream_path 非空则覆盖默认 /chat/completions。
	spec, err := formatModeSpec("openai", ch, ModeChat, "")
	if err != nil {
		return nil, err
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	upReq.Header.Set("Content-Type", "application/json")
	spec.applyAuth(upReq, credential)
	return upReq, nil
}
