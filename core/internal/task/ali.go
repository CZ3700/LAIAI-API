package task

// 阿里 DashScope 通义万相（wan/wanx）视频生成任务 adaptor。
// 知识移植自 New API 参考实现 relay/channel/task/ali/adaptor.go（字段/状态/双错误通道/计费系数表
// 按其生产解析结构体移植——非我方真机捕获，真机验证走 env 门控 smoke）。
// 鉴权：trivial bearer + 提交必带 X-DashScope-Async: enable（异步开关）。
// 计费体制：B 类——查询响应 usage.duration 不含分辨率因子，无法自包含结算；EstimateOutputTokens
//          是最终收费（duration × resolution 系数，移植自 New API ali EstimateBilling 的 ratio 表）。
// 产物：查询响应 output.video_url 直链（阿里 OSS，无需二跳/代理）。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
)

type aliTask struct {
	image bool // fixed by the selected route, never inferred from the result
}

// aliResolutionUnits：分辨率档 → 计费单位（480P 基准 1；移植 New API ali 的 resolution-<RES> 因子近似）。
var aliResolutionUnits = map[string]float64{"480p": 1, "720p": 2, "1080p": 5}

// EstimateOutputTokens：duration(秒) × resolution 档（B 类=最终收费）。
// 1,000,000 伪 token = 1 计费单位；未知分辨率按最低档（B 类不上界估，避免多收）。
func (a aliTask) EstimateOutputTokens(model string, content []any, params map[string]any) int64 {
	if a.image {
		n, _ := params["n"].(int64)
		return n
	}
	seconds := 5.0
	if d, ok := jsonFloat(params["duration"]); ok && d > 0 {
		seconds = d
	}
	resUnits := 1.0
	if r, ok := params["resolution"].(string); ok {
		if u, known := aliResolutionUnits[strings.ToLower(r)]; known {
			resUnits = u
		}
	}
	units := seconds / 5.0 * resUnits
	if units < 1 {
		units = 1
	}
	return int64(units * 1_000_000)
}

func (a aliTask) SubmitRequestWithForward(
	ctx context.Context,
	ch *relay.Channel,
	fwd *forward.ResolvedForward,
	credential string,
	in SubmitInput,
) (*http.Request, error) {
	if a.image {
		if fwd == nil || !relay.IsDashScopeImage(fwd.UpstreamPath) || !in.protocol.Native || !in.versioned {
			return nil, errUnsupportedAction
		}
		return dashScopeSubmit(ctx, ch, fwd, credential, fwd.UpstreamPath, rawNativeBody(in, in.wireModel(ch)))
	}
	if fwd == nil && len(in.RawBody) == 0 && in.protocol.Version == "" {
		return (aliTask{}).SubmitRequest(ctx, ch, credential, in)
	}
	raw := maps.Clone(in.RawBody)
	if raw == nil {
		raw = maps.Clone(in.Params)
	}
	if raw == nil {
		raw = map[string]any{}
	}
	if _, ok := raw["input"]; !ok {
		prompt, imgs := taskContentParts(in.Content)
		if prompt != "" && raw["prompt"] == nil {
			raw["prompt"] = prompt
		}
		if len(imgs) > 0 && raw["images"] == nil && raw["img_url"] == nil {
			anyImgs := make([]any, len(imgs))
			for i, u := range imgs {
				anyImgs[i] = u
			}
			raw["images"] = anyImgs
		}
	}
	upstreamModel := in.wireModel(ch)
	if in.protocol.Version != "" && raw["input"] == nil {
		raw = conversionInput(in)
	}
	payload := forward.BuildDashScopeVideoBody(upstreamModel, raw)
	if in.protocol.Native {
		payload = rawNativeBody(in, upstreamModel)
	} else if in.protocol.Version != "" && raw["callback_url"] != nil {
		payload["callback_url"] = raw["callback_url"]
	}
	upPath := relay.DashScopeVideo
	if in.protocol.Native && in.InboundPath == relay.DashScopeImageVideo {
		upPath = in.InboundPath
	}
	if fwd != nil && fwd.UpstreamPath != "" {
		upPath = forward.ExpandUpstreamPath(fwd.UpstreamPath, upstreamModel, "")
	}
	return dashScopeSubmit(ctx, ch, fwd, credential, upPath, payload)
}

func dashScopeSubmit(ctx context.Context, ch *relay.Channel, fwd *forward.ResolvedForward, credential, upPath string, payload map[string]any) (*http.Request, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	base := ch.BaseURL
	if relay.VendorFamily(ctx) == "alibaba" {
		base = relay.DashScopeBaseURL(base)
	}
	parsedURL, err := forward.JoinUpstreamURL(base, upPath)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsedURL.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-DashScope-Async", "enable")
	if fwd != nil && fwd.AssetModeration {
		req.Header.Set("X-DashScope-DataInspection", `{"input":"disable","output":"disable"}`)
	}
	authType := forward.AuthBearer
	if fwd != nil && fwd.AuthType != "" {
		authType = fwd.AuthType
	}
	forward.ApplyAuth(req, authType, credential)
	return req, nil
}

func (aliTask) QueryRequestWithForward(
	ctx context.Context,
	ch *relay.Channel,
	fwd *forward.ResolvedForward,
	credential string,
	upstreamTaskID string,
) (*http.Request, error) {
	if !relay.ValidDashScopeID(upstreamTaskID) {
		return nil, errRemoteConflict
	}
	pollPath := "/api/v1/tasks/" + upstreamTaskID
	if fwd != nil && fwd.PollPath != "" {
		pollPath = forward.ExpandUpstreamPath(fwd.PollPath, "", upstreamTaskID)
	}
	base := ch.BaseURL
	if fwd != nil && (relay.IsDashScopeImage(fwd.UpstreamPath) || fwd.UpstreamPath == relay.DashScopeVideo || fwd.UpstreamPath == relay.DashScopeImageVideo) {
		base = relay.DashScopeBaseURL(base)
	}
	parsedURL, err := forward.JoinUpstreamURL(base, pollPath)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return nil, err
	}
	authType := forward.AuthBearer
	if fwd != nil && fwd.AuthType != "" {
		authType = fwd.AuthType
	}
	forward.ApplyAuth(req, authType, credential)
	return req, nil
}

func (a aliTask) SubmitRequest(ctx context.Context, ch *relay.Channel, credential string, in SubmitInput) (*http.Request, error) {
	if a.image {
		return nil, errUnsupportedAction
	}
	prompt, images := taskContentParts(in.Content)
	// 阿里请求体是嵌套 {model, input:{prompt, img_url?}, parameters:{...}}。
	input := map[string]any{}
	if prompt != "" {
		input["prompt"] = prompt
	}
	if len(images) > 0 {
		input["img_url"] = images[0] // 图生视频首帧；首尾帧走 Params 显式传
	}
	parameters := map[string]any{}
	for k, v := range in.Params {
		switch k {
		case "prompt", "img_url", "first_frame_url", "last_frame_url", "negative_prompt", "audio_url", "template":
			input[k] = v // input 段字段
		default:
			parameters[k] = v // 其余（size/resolution/duration/watermark/seed…）进 parameters
		}
	}
	payload := map[string]any{"model": in.wireModel(ch), "input": input}
	if len(parameters) > 0 {
		payload["parameters"] = parameters
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(ch.BaseURL, "/") + "/api/v1/services/aigc/video-generation/video-synthesis"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("X-DashScope-Async", "enable") // 异步硬开关（不设则非异步语义）
	return req, nil
}

// aliResp：提交/查询共用外壳。顶层 code 非空=请求级错误；output.task_status=任务态。
type aliResp struct {
	Usage struct {
		VideoDuration       any `json:"video_duration"`
		Duration            any `json:"duration"`
		OutputVideoDuration any `json:"output_video_duration"`
	} `json:"usage"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Output  struct {
		TaskID     string          `json:"task_id"`
		TaskStatus string          `json:"task_status"`
		VideoURL   string          `json:"video_url"`
		Results    json.RawMessage `json:"results"`
		Code       string          `json:"code"`    // 任务级错误码
		Message    string          `json:"message"` // 任务级错误消息
	} `json:"output"`
}

func (aliTask) ParseSubmit(resp *http.Response) (string, error) {
	rejection := func(reason string) error {
		if resp.Request != nil && relay.VendorFamily(resp.Request.Context()) == "alibaba" {
			reason = "DashScope rejected request parameters"
		}
		return &UpstreamRejectedError{StatusCode: http.StatusBadRequest, Message: reason}
	}
	raw, err := readCreateReceipt(resp)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusBadRequest {
			return "", rejection(clipReason(string(raw), 300))
		}
		return "", fmt.Errorf("ali: submit status %d", resp.StatusCode)
	}
	var parsed aliResp
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("ali: submit parse: %w", err)
	}
	// 成功判别：顶层 code 为空串（非空即请求级错误）。仅参数/内容类判客户端短路 failover；
	// Throttling/InvalidApiKey/Quota 等渠道侧故障走换渠道（对抗 review 修）。
	if parsed.Code != "" {
		if parsed.Output.TaskID != "" || parsed.Output.TaskStatus != "" {
			return "", errReceiptConflict
		}
		if submitErrorIsClientFault(parsed.Code + " " + parsed.Message) {
			return "", rejection(parsed.Message)
		}
		return "", fmt.Errorf("ali: submit failed upstream (code=%s)", parsed.Code)
	}
	if parsed.Output.Code != "" || parsed.Output.TaskStatus == "FAILED" || parsed.Output.TaskStatus == "CANCELED" {
		return "", errReceiptConflict
	}
	if !relay.ValidDashScopeID(parsed.Output.TaskID) {
		return "", fmt.Errorf("ali: submit response missing task id")
	}
	return parsed.Output.TaskID, nil
}

func (aliTask) QueryRequest(ctx context.Context, ch *relay.Channel, credential, upstreamTaskID string) (*http.Request, error) {
	url := strings.TrimRight(ch.BaseURL, "/") + "/api/v1/tasks/" + upstreamTaskID
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+credential) // 查询无需 Async 头
	return req, nil
}

func (a aliTask) ParseQuery(resp *http.Response) (QueryResult, error) {
	return a.ParseQueryFor(resp, "")
}

func (a aliTask) ParseQueryFor(resp *http.Response, remote string) (QueryResult, error) {
	raw, err := readQueryReceipt(resp, remote)
	if err != nil {
		return QueryResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QueryResult{}, fmt.Errorf("ali: query status %d", resp.StatusCode)
	}
	var parsed aliResp
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return QueryResult{}, fmt.Errorf("ali: query parse: %w", err)
	}
	if !matchesQueryID(remote, parsed.Output.TaskID) {
		return QueryResult{}, errRemoteConflict
	}
	out := QueryResult{}
	// 方言：成功态 SUCCEEDED（非 SUCCESS）；CANCELED 单 L；UNKNOWN 是合法上游终态（过期/查无）按失败。
	switch parsed.Output.TaskStatus {
	case "PENDING":
		out.Status = StatusQueued
	case "RUNNING":
		out.Status = StatusRunning
	case "SUCCEEDED":
		if parsed.Code != "" || parsed.Output.Code != "" {
			return QueryResult{}, errUnavailable
		}
		if a.image {
			return dashScopeImageResult(raw)
		}
		out.Status = StatusSucceeded
		out.Duration, out.DurationSource = trustedDuration(firstAnyNonNil(parsed.Usage.VideoDuration, parsed.Usage.OutputVideoDuration, parsed.Usage.Duration), nil)
		out.ResultURL = parsed.Output.VideoURL
		if out.ResultURL == "" && len(parsed.Output.Results) > 0 {
			var result struct {
				VideoURL string `json:"video_url"`
			}
			if err := json.Unmarshal(parsed.Output.Results, &result); err != nil {
				return QueryResult{}, errUnavailable
			}
			out.ResultURL = result.VideoURL
		}
	case "FAILED", "CANCELED", "UNKNOWN":
		out.ProviderCancelled = parsed.Output.TaskStatus == "CANCELED"
		out.Status = StatusFailed
		// 失败原因：顶层 message 优先于 output.message
		if parsed.Message != "" {
			out.FailReason = parsed.Message
		} else {
			out.FailReason = parsed.Output.Message
		}
	default:
		out.unknown(parsed.Output.TaskStatus)
	}
	return out, nil
}
