package task

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// Adaptor：任务型厂商适配器（对应知识库 §6.2 的 TaskAdaptor 契约精简版）。
// 与 chat adapter 分离：任务是"提交/查询"双请求模式，无流式。
type Adaptor interface {
	// EstimateOutputTokens 给 hold 预冻结的输出 token 上界估算（计费快照配套）。
	// params 是 model/content 之外的顶层任务参数——估算必须按 duration/resolution 感知
	// （§3.8：参数抬高产出必须同步抬高预冻结，否则 capture>hold 负余额）。
	EstimateOutputTokens(model string, content []any, params map[string]any) int64
	SubmitRequest(ctx context.Context, ch *relay.Channel, credential string, in SubmitInput) (*http.Request, error)
	ParseSubmit(resp *http.Response) (upstreamTaskID string, err error)
	QueryRequest(ctx context.Context, ch *relay.Channel, credential string, upstreamTaskID string) (*http.Request, error)
	ParseQuery(resp *http.Response) (QueryResult, error)
}

type QueryResult struct {
	uploadDispatchID string // internal proof from a synchronous POST, never decoded from vendor data
	// A description may arrive alongside a preview. Select only the
	// product matching the original action before persisting artifacts.
	textProduct       *Artifact
	VendorProgress    int
	VendorCostTicks   int64 // Optional provider evidence. Never converted to tenant credit.
	UnknownStatusHash string
	ProviderCancelled bool
	Artifacts         []Artifact
	DurationSource    string
	Status            string // 归一化到本包 Status* 常量
	ResultURL         string
	LastFrameURL      string
	CompletionTokens  int64
	RawUsage          json.RawMessage
	FailReason        string
	// ResultRef：产物二跳取件的中间引用（如 hailuo 的 file_id）——succeeded 时若 ResultURL 为空
	// 而 ResultRef 非空且 adaptor 实现 ResultFetcher，pollOne 会二跳换取真实 ResultURL（接口缺口②）。
	ResultRef        string
	Resolution       string
	Ratio            string
	Duration         float64
	FramesPerSecond  float64
	Seed             *int64
	OutputFormat     string
	ServiceTier      string
	SafetyIdentifier string
}

// ResultFetcher：可选扩展——产物 URL 需二跳取回的厂商（hailuo file_id→download_url 等）实现它。
// ParseQuery 返回 succeeded + ResultRef 后，pollOne 用同一 key + 框架配置的 client（带超时）发第二
// 请求换真实产物 URL。二跳失败视为"本轮未就绪"（下轮重试，绝不据此判任务失败——视频已生成，只是取件抖动）。
type ResultFetcher interface {
	FetchResultURL(ctx context.Context, client *http.Client, ch *relay.Channel, credential, resultRef string) (string, error)
}

// ContentStreamer：可选扩展——产物是二进制流或带渠道凭证的过期 URI 的厂商（sora content 端点、
// veo files URI）实现它。这类产物**不能给用户直链**（veo URI 带渠道 key=泄露凭证；sora 根本无 URL），
// 框架把对外 result_url 写成平台代理路径（/v1/video/generations/{id}/content），ResultRef 落库；
// 用户请求代理端点时 HandleContent 用渠道凭证经 StreamResult 实时取流下发。
type ContentStreamer interface {
	// StreamResult 返回产物流 + Content-Type。调用方负责 Close。
	StreamResult(ctx context.Context, client *http.Client, ch *relay.Channel, credential, resultRef string) (io.ReadCloser, string, error)
}

// taskAdaptors：任务型（异步：提交→轮询→取产物）厂商注册表。
//
// 新增一个视频/任务厂商 = 三步（与 chat 适配器同纪律）：
//  1. 新文件 internal/task/<vendor>.go 定义 `type <vendor>Task struct{}` 并实现 Adaptor 的 5 个方法
//     （EstimateOutputTokens / SubmitRequest / ParseSubmit / QueryRequest / ParseQuery），把厂商
//     的提交/查询请求与响应**双向归一**到本包的 SubmitInput 与 QueryResult（Status* 常量）。
//  2. 在下面注册表登记 "<provider-code>": <vendor>Task{}（或在 providers.go 给该 provider 档案
//     设 Adapter 家族名，走下面的家族回退）。
//  3. 🚨 红线：用**真实上游 raw response** 写 fixture 测试一次再上线——绝不凭文档臆造字段
//     （否则重蹈 epay 方言事故）。提交/查询响应的 task id、status 枚举、产物 URL、usage 字段
//     都必须对真实 API 校验。
//
// 计费：任务按 usage（如视频 token / 时长）结算，复用 model_prices 定价 + hold→capture→overage。
var taskAdaptors = map[string]Adaptor{
	xaiProvider:  xaiVideoTask{},
	"volcengine": volcengineTask{},
	"modelark":   volcengineTask{},
	"atp_video":  volcengineTask{},
	// §3.8 批次 2（2026-07-05，知识移植自 New API 参考库）：字段/协议按其生产解析结构体移植，
	// 真机验证走各自 env 门控 smoke。kling=JWT-HS256/A 类；vidu=Token 头/A 类。
	"kling":       klingTask{},
	"kling_video": klingV3Task{},
	"vidu":        viduTask{},
	// §3.8 批次 3（2026-07-05，同移植纪律）：三家 trivial 鉴权、B 类计费。用专属 TaskOnly provider code
	// （不复用 minimax/qwen 等 chat provider 名，避免 chat/task 分发歧义）。
	// hailuo=bearer + file_id 二跳（ResultFetcher）；wan/ali=bearer+async 头/直链；suno=bearer/音乐/批量查询退化单元。
	"hailuo":        hailuoTask{},
	"minimax_video": minimaxV2Task{},
	"wan":           aliTask{}, // 通义万相视频
	"ali":           aliTask{}, // 别名（ali 非 chat provider 名，无冲突）
	"dashscope":     aliTask{},
	"suno":          sunoTask{},
	// §3.8 批次 4（2026-07-05，同移植纪律）：产物经平台代理下发（ContentStreamer + 0038 result_ref）。
	// sora=bearer/A 类 seconds×size 回显结算/content 二进制；veo=x-goog-api-key/LRO 推导/B 类/带 key URI。
	"sora": soraTask{},
	"veo":  veoTask{},
	// 丝滑度批 C-4（2026-07-11，知识移植自 midjourney-proxy 方言 + NewAPI 生产解析）：
	// MJ 按 action 建模（mj_imagine 等）PerCallUSD 按次计价（0048 快照）；对外 /mj/* 方言路由。
	"midjourney": midjourneyTask{},
	// 国内生态拓展：即梦 CV V4、腾讯云点播 VOD AIGC TC3、火山 MediaKit 画质增强与标准 OpenAI 视频兼容。
	"jimeng_video":             jimengVideoTask{},
	"tencent_vod_video":        tencentVodVideoTask{},
	"volcengine_media_enhance": volcMediaEnhanceTask{},
}

// adaptorFor：先按 provider code 精确查注册表；未命中再按 provider 档案的 Adapter 家族回退一次
// （如自定义渠道 code 映射到某视频家族）。都查不到返回 ErrNoTaskAdaptor。
func adaptorFor(provider string) (Adaptor, error) {
	if ad, ok := taskAdaptors[provider]; ok {
		return ad, nil
	}
	if p, ok := relay.ProfileFor(provider); ok {
		if ad, ok := taskAdaptors[p.Adapter]; ok {
			return ad, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrNoTaskAdaptor, provider)
}

// volcengineTask：BytePlus ModelArk 内容生成任务 API（Seedance 视频生成走此协议）。
//
//	提交: POST {base}/contents/generations/tasks  {"model":..., "content":[...]}
//	查询: GET  {base}/contents/generations/tasks/{id}
//	响应: {"id":..., "status":"queued|running|succeeded|failed|cancelled",
//	       "content":{"video_url":...}, "usage":{"completion_tokens":N}, "error":{...}}
//
// ⚠️ 形态依据 ModelArk contents-generations API 文档与 NewAPI volcengine 实现；
// M2 服务器部署时必须用真实 API 抽样验证一次（fixture 纪律的"真实 raw response"环节）。
// Seedance 按 video token 计费（usage.completion_tokens），与文本同口径，
// 故复用 model_prices 的 output_usd_per_1m 定价。
type volcengineTask struct{}

// contentHasDirectiveHint：prompt 内嵌参数指令探测（验修 INCOMPLETE 封堵，覆盖三类绕过）：
// 扫描每个 content 项的**全部顶层字符串值**（含 "Text" 等大小写变体键、纯字符串项），
// 匹配半角 "--" 与全角 "－－"；未知项形态保守按含指令处理（识别失败绝不低估）。
// 不深入嵌套对象——image_url.url 等 URL 位于嵌套 map，含 "--" 的无害 URL 不误伤 i2v。
func contentHasDirectiveHint(content []any) bool {
	for _, item := range content {
		switch it := item.(type) {
		case string:
			if hasDirectiveMarker(it) {
				return true
			}
		case map[string]any:
			for _, v := range it {
				if s, ok := v.(string); ok && hasDirectiveMarker(s) {
					return true
				}
			}
		default:
			return true // 未知形态：保守按含指令（上游多半会拒绝，误伤只是多冻结）
		}
	}
	return false
}

func hasDirectiveMarker(s string) bool {
	return strings.Contains(s, "--") || strings.Contains(s, "－－")
}

// seedanceResolutionPixels：分辨率档位 → 像素数（ModelArk 视频 token 公式的宽×高因子）。
var seedanceResolutionPixels = map[string]int64{
	"480p":  864 * 480,
	"720p":  1280 * 720,
	"1080p": 1920 * 1080,
	"2k":    2560 * 1440,
	"4k":    3840 * 2160,
}

// EstimateOutputTokens：duration/resolution/fps 感知的 hold 上界（§3.8 "按 duration、resolution 预扣"）。
// ModelArk 视频 token 口径：tokens ≈ 宽×高×fps×时长/1024。真机标定（2026-07-05，doubao-seedance-2-0
// 真实任务）：4s/16:9/默认档实测 completion_tokens=87300，回显 resolution=720p、framespersecond=24
// ——公式值 86400 偏差 ~1%。上浮 30% 边际（公式舍入 + generate_audio 音轨附加项）；真实成本由
// 上游 usage 结算校正，差额自动解冻。
//
// 保守纪律（对抗 review 两条 CONFIRMED 资金洞的封堵，绝不低估）：
//   - prompt 文本可内嵌参数指令（Seedance 方言 --resolution/--rs、--duration/--dur 等），能绕过
//     顶层参数抬高真实产出 → 文本含 "--" 一律按 estCap 估（误伤只是多冻结，结算即解冻）。
//   - 无显式 resolution 时基准取 1080p 而非真机默认 720p：家族内其他模型（seedance-1-0-pro 等）
//     默认 1080p，720p 基准会被击穿；1080p 基准统一覆盖（对 2.0 裸请求约 2.9× 过冻结，可接受）。
//   - 畸形类型（字符串 duration/非字符串 resolution/非数值 fps）与未知 resolution 档位 → 上界估。
func (volcengineTask) EstimateOutputTokens(model string, content []any, params map[string]any) int64 {
	const estCap = 4_000_000 // 上限防御：超大参数不至于瞬时冻结天量资金（4K 15s ≈2.9M×1.3 留满）
	// prompt 内嵌指令探测：含指令标记 → 指令可把 res/duration 抬到模型上限，按 estCap。
	if contentHasDirectiveHint(content) {
		return estCap
	}
	duration := 5.0 // 上游默认 5s（家族一致文档口径）
	if v, exists := params["duration"]; exists {
		f, ok := jsonFloat(v)
		if ok && f == -1 {
			// Seedance 支持 duration=-1 智能时长：保守按 10s 预估并冻结。
			duration = 10.0
		} else if !ok || f <= 0 || f > 3600 {
			return estCap
		} else {
			duration = f
		}
	}
	fps := 24.0 // 真机回显 framespersecond=24
	if v, exists := params["fps"]; exists {
		f, ok := jsonFloat(v)
		if !ok || f <= 0 || f > 240 {
			return estCap
		}
		fps = f
	}
	if v, exists := params["framespersecond"]; exists {
		f, ok := jsonFloat(v)
		if !ok || f <= 0 || f > 240 {
			return estCap
		}
		fps = f
	}
	pixels := seedanceResolutionPixels["1080p"] // 无显式参数的保守基准（见上）
	if v, exists := params["resolution"]; exists {
		r, ok := v.(string)
		if !ok {
			return estCap
		}
		px, known := seedanceResolutionPixels[strings.ToLower(r)]
		if !known {
			px = seedanceResolutionPixels["4k"]
		}
		pixels = px
	}
	est := float64(pixels) * fps * duration / 1024 * 1.3
	if est < 100_000 { // 下限兜底：超小任务不至于 hold 过小
		est = 100_000
	}
	if est > estCap {
		est = estCap
	}
	return int64(est)
}

func (volcengineTask) SubmitRequest(ctx context.Context, ch *relay.Channel, credential string, in SubmitInput) (*http.Request, error) {
	return (volcengineTask{}).SubmitRequestWithForward(ctx, ch, nil, credential, in)
}

func hasFlatMediaKeys(body map[string]any) bool {
	for _, key := range []string{
		"images", "image_urls", "image_url", "image",
		"first_frame_image", "last_frame_image",
		"videos", "video_urls", "video_url",
		"audios", "audio_urls", "audio_url",
		"draft_task_id",
	} {
		if v, exists := body[key]; exists && v != nil {
			return true
		}
	}
	return false
}

func (volcengineTask) SubmitRequestWithForward(
	ctx context.Context,
	ch *relay.Channel,
	fwd *forward.ResolvedForward,
	credential string,
	in SubmitInput,
) (*http.Request, error) {
	upstreamModel := in.wireModel(ch)
	raw := make(map[string]any, len(in.RawBody)+len(in.Params)+2)
	maps.Copy(raw, in.RawBody)
	for k, v := range in.Params {
		if _, exists := raw[k]; !exists {
			raw[k] = v
		}
	}
	// Authority overrides from in.Params (cascade base resolution, rewritten callback_url, derived safety_identifier).
	for _, authKey := range []string{"resolution", "callback_url", "safety_identifier", "options"} {
		if v, exists := in.Params[authKey]; exists {
			raw[authKey] = v
		}
	}
	if _, hasContent := raw["content"]; !hasContent && len(in.Content) > 0 && !hasFlatMediaKeys(raw) {
		raw["content"] = in.Content
	}
	payload := forward.BuildVolcengineVideoBody(upstreamModel, raw)
	if in.protocol.Native && in.ParentID == "" && in.RawBody["content"] != nil {
		native := rawNativeBody(in, upstreamModel)
		maps.Copy(native, payload)
		payload = native
	}
	if in.protocol.Version != "" {
		if fps, ok := anyFloat64(firstAnyNonNil(raw["framespersecond"], raw["fps"])); ok && fps > 0 {
			payload["framespersecond"] = fps
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	upPath := "/contents/generations/tasks"
	if fwd != nil && fwd.UpstreamPath != "" {
		upPath = forward.ExpandUpstreamPath(fwd.UpstreamPath, upstreamModel, "")
	}
	parsedURL, err := forward.JoinUpstreamURL(ch.BaseURL, upPath)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsedURL.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	authType := forward.AuthBearer
	if fwd != nil && fwd.AuthType != "" {
		authType = fwd.AuthType
	}
	forward.ApplyAuth(req, authType, credential)
	return req, nil
}

func (volcengineTask) QueryRequestWithForward(
	ctx context.Context,
	ch *relay.Channel,
	fwd *forward.ResolvedForward,
	credential string,
	upstreamTaskID string,
) (*http.Request, error) {
	upPath := "/contents/generations/tasks/" + upstreamTaskID
	if fwd != nil && fwd.PollPath != "" {
		upPath = forward.ExpandUpstreamPath(fwd.PollPath, ch.UpstreamModel(""), upstreamTaskID)
	}
	parsedURL, err := forward.JoinUpstreamURL(ch.BaseURL, upPath)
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

// ErrMissingUpstreamTaskID indicates an HTTP 2xx submit response lacked a non-empty task id.
var ErrMissingUpstreamTaskID = errors.New("task: upstream submit response missing task id")

// UpstreamStatusError reports a non-2xx (and non-400) HTTP status returned during task submission.
type UpstreamStatusError struct {
	StatusCode int
}

func (e *UpstreamStatusError) Error() string {
	return fmt.Sprintf("task: upstream submit status %d", e.StatusCode)
}

func (volcengineTask) ParseSubmit(resp *http.Response) (string, error) {
	raw, err := readCreateReceipt(resp)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 上游 400 = 客户端自己的任务参数问题（参数透传后的常态错误面，对抗 review CONFIRMED）：
		// 带上游解释返回类型化错误 → handler 转 400 给客户端（与 chat 透传上游错误同性质）。
		// 401/403/404 等是渠道配置/key 问题，仍走通用 502（真机 fixture：400=InvalidParameter）。
		if resp.StatusCode == http.StatusBadRequest {
			return "", &UpstreamRejectedError{StatusCode: resp.StatusCode, Message: arkErrMsg(raw)}
		}
		return "", &UpstreamStatusError{StatusCode: resp.StatusCode}
	}
	var parsed struct {
		ID     string `json:"id"`
		Error  any    `json:"error"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || strings.TrimSpace(parsed.ID) == "" {
		return "", ErrMissingUpstreamTaskID
	}
	if parsed.Error != nil || strings.EqualFold(parsed.Status, "failed") || strings.EqualFold(parsed.Status, "cancelled") {
		return "", errReceiptConflict
	}
	return strings.TrimSpace(parsed.ID), nil
}

// arkErrMsg：提取上游错误解释，兼容两种信封（真实案例：MaaS 类 ark 兼容网关）——
//
//	ark 官方对象形:  {"error":{"code":"InvalidParameter","message":"..."}}
//	MaaS 网关平铺形: {"error":"ValidationError","errorCode":10001,"message":"...","requestId":"..."}
//
// 平铺形的 error 是**字符串**（错误类名），按 ark 对象形解析会静默得空串——客户端只看到
// "上游拒绝了参数:" 后面没内容。两形都试，取到什么给什么；都取不到返回空（handler 有兜底文案）。
func arkErrMsg(raw []byte) string {
	var obj struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Error.Message != "" {
		return obj.Error.Message
	}
	var flat struct {
		Error   string `json:"error"` // 错误类名（如 ValidationError）
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &flat) == nil && flat.Message != "" {
		if flat.Error != "" {
			return flat.Error + ": " + flat.Message
		}
		return flat.Message
	}
	return ""
}

func (volcengineTask) QueryRequest(ctx context.Context, ch *relay.Channel, credential, upstreamTaskID string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(ch.BaseURL, "/")+"/contents/generations/tasks/"+upstreamTaskID, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	return req, nil
}

func cloneNonEmptyJSONObject(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return nil
	}
	var obj map[string]any
	if json.Unmarshal(trimmed, &obj) != nil || len(obj) == 0 {
		return nil
	}
	return append(json.RawMessage(nil), trimmed...)
}

func parseTaskUsageCounts(raw json.RawMessage) (completionTokens, totalTokens int64) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return 0, 0
	}
	var u struct {
		CompletionTokens int64 `json:"completion_tokens"`
		TotalTokens      int64 `json:"total_tokens"`
	}
	if json.Unmarshal(raw, &u) != nil {
		return 0, 0
	}
	return u.CompletionTokens, u.TotalTokens
}

func (a volcengineTask) ParseQuery(resp *http.Response) (QueryResult, error) {
	return a.ParseQueryFor(resp, "")
}

func (volcengineTask) ParseQueryFor(resp *http.Response, remote string) (QueryResult, error) {
	raw, err := readQueryReceipt(resp, remote)
	if err != nil {
		return QueryResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QueryResult{}, fmt.Errorf("task: upstream query status %d", resp.StatusCode)
	}
	var parsed struct {
		queryIdentity
		Status  string `json:"status"`
		Content struct {
			VideoURL     string `json:"video_url"`
			LastFrameURL string `json:"last_frame_url"`
		} `json:"content"`
		Usage json.RawMessage `json:"usage"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Resolution       string  `json:"resolution"`
		Ratio            string  `json:"ratio"`
		Duration         float64 `json:"duration"`
		FramesPerSecond  float64 `json:"framespersecond"`
		Seed             *int64  `json:"seed"`
		OutputFormat     string  `json:"output_format"`
		ServiceTier      string  `json:"service_tier"`
		SafetyIdentifier string  `json:"safety_identifier"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return QueryResult{}, fmt.Errorf("task: upstream query parse: %w", err)
	}
	if !parsed.matches(remote) {
		return QueryResult{}, errRemoteConflict
	}
	completionTokens, totalTokens := parseTaskUsageCounts(parsed.Usage)
	if completionTokens <= 0 && totalTokens > 0 {
		completionTokens = totalTokens
	}
	out := QueryResult{
		ResultURL:        parsed.Content.VideoURL,
		LastFrameURL:     parsed.Content.LastFrameURL,
		CompletionTokens: completionTokens,
		RawUsage:         cloneNonEmptyJSONObject(parsed.Usage),
		FailReason:       parsed.Error.Message,
		Resolution:       strings.TrimSpace(parsed.Resolution),
		Ratio:            strings.TrimSpace(parsed.Ratio),
		Duration:         parsed.Duration,
		FramesPerSecond:  parsed.FramesPerSecond,
		Seed:             parsed.Seed,
		OutputFormat:     strings.TrimSpace(parsed.OutputFormat),
		ServiceTier:      strings.TrimSpace(parsed.ServiceTier),
		SafetyIdentifier: strings.TrimSpace(parsed.SafetyIdentifier),
	}
	out.Duration, out.DurationSource = trustedDuration(parsed.Duration, nil)
	switch parsed.Status {
	case "queued":
		out.Status = StatusQueued
	case "running":
		out.Status = StatusRunning
	case "succeeded":
		out.Status = StatusSucceeded
	case "cancelled", "canceled":
		out.Status = StatusCancelled
	case "failed":
		out.Status = StatusFailed
	default:
		out.unknown(parsed.Status)
	}
	return out, nil
}
