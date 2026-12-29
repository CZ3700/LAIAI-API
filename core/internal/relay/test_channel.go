package relay

import (
	"context"
	"io"
	"time"
)

// ChannelTestResult：渠道连通性测试结果（admin 一键测试）。
type ChannelTestResult struct {
	OK        bool   `json:"ok"`
	Status    int    `json:"status"`     // 上游 HTTP 状态（0=不可达）
	LatencyMs int64  `json:"latency_ms"` // 发起 → 读完响应
	Model     string `json:"model"`      // 实测对外模型名
	Message   string `json:"message"`    // 固定失败分类，避免泄露上游响应里的密钥或业务数据
}

const channelTestTimeout = 30 * time.Second

// TestChannel 用最小真实请求测试渠道连通性：1 条 user 消息 + max_tokens=16。
// 不计费、不写调用记录、不触发自动禁用——纯诊断。禁用中的非托管平台渠道也可测。
func (r *Relay) TestChannel(ctx context.Context, ch *Channel, model string) *ChannelTestResult {
	res := &ChannelTestResult{Model: model}
	if LegacyTextConverter(ch.Converter) {
		res.Message = "legacy text channels require a complete Chat request"
		return res
	}
	id, credEnc, credential, credOK := r.dispatchCredential(ctx, ch, ch.OwnerOrgID, 0, model)
	if !credOK {
		res.Message = "channel has no usable credential"
		return res
	}
	req := map[string]any{
		"model":      ch.UpstreamModel(model),
		"messages":   []map[string]any{{"role": "user", "content": "ping"}},
		"max_tokens": float64(16),
	}
	ctx = r.credentialContext(ctx, ch, id)
	ctx, cancel := context.WithTimeout(ctx, channelTestTimeout)
	defer cancel()
	// override 与生产路径同款应用（对抗 review）：依赖自定义认证头/方言字段的渠道，
	// 探针必须走同一改写，否则测试恒假阴性（生产通、探针 401）。
	upReq, err := adapterForChannel(ch).buildRequest(ctx, ch, credential, // converter 感知（对抗 review）
		applyParamOverride(req, ch.ParamOverride), false)
	if err != nil {
		res.Message = "request build failed"
		return res
	}
	applyHeaderOverride(upReq, ch.HeaderOverride, credential)
	var dispatch CredentialDispatch
	if NewCredentialManager(r.DB, nil).validateSource(ctx, ch, ch.OwnerOrgID, id, model, credEnc, true, &dispatch) != nil {
		res.Message = "channel has no usable credential"
		return res
	}
	t0 := time.Now()
	resp, err := r.clientFor(ch).Do(upReq)
	dispatch.Record(ctx, r.DB, ch, id, model, credEnc, resp)
	if err != nil {
		res.LatencyMs = time.Since(t0).Milliseconds()
		res.Message = "upstream unreachable"
		return res
	}
	errReader := wrapCompressedBody(resp)
	defer errReader.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(errReader, maxErrorBodyBytes))
	res.LatencyMs = time.Since(t0).Milliseconds()
	res.Status = resp.StatusCode

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Message = "upstream rejected the test request"
		return res
	}
	if !IsLLMContentType(resp.Header.Get("Content-Type")) {
		res.Message = "upstream returned non-LLM response — check base_url (missing /v1?)"
		return res
	}
	res.OK = true
	return res
}
