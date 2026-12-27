package task

// Midjourney（mjproxy 网关方言）task adaptor（丝滑度批 C-4）。
//
// MJ 无官方 API——生态标准是 midjourney-proxy 网关方言，客户端（chatgpt-web-midjourney-proxy/
// lobe-chat 等）与聚合平台（NewAPI）都说这套协议：
//   提交: POST {base}/mj/submit/{action}   action ∈ imagine|change|blend|describe|shorten|modal
//         鉴权 mj-api-secret 头；响应 {"code":1|21|22,"description":...,"result":"<mj task id>"}
//         （1=成功 21=已存在 22=排队中 都携带 result；23=队列满 24=敏感词 4=参数错。错误若附任务编号则须核对）
//   查询: GET {base}/mj/task/{id}/fetch → {"id","status":"SUBMITTED|IN_PROGRESS|SUCCESS|FAILURE",
//         "progress":"100%","imageUrl","failReason","buttons":[...]}
//
// 平台侧建模：每个 action 是一个 catalog "模型"（mj_imagine/mj_change/...），PerCallUSD 按次
// 定价（0048 快照）；任务骨架（hold→poll→settle/release）全复用。对外方言路由见 mj_handlers.go。
//
// ⚠️ fixture 纪律：形态按 midjourney-proxy 文档 + NewAPI 生产解析移植；真机验证待 mjproxy 上游。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// mjActions：受理的 action 白名单（路由 :action 校验 + 模型名派生）。
var mjActions = map[string]bool{
	"imagine": true, "change": true, "blend": true,
	"describe": true, "shorten": true, "modal": true,
}

// mjModelPrefix：action → catalog 模型名（mj_imagine 等，admin 按 PerCallUSD 定价）。
const mjModelPrefix = "mj_"

type midjourneyTask struct {
	mode    string
	native  bool
	uploads int
}

// EstimateOutputTokens：MJ 按次计价（PerCallUSD），token 恒 0——hold 金额由价格快照直接承载。
func (midjourneyTask) EstimateOutputTokens(string, []any, map[string]any) int64 { return 0 }

// SubmitRequest：POST {base}/mj/submit/{action}，body = 客户端参数原样透传（taskId 已由
// handler 换成上游 id）。鉴权 mj-api-secret（mjproxy 方言，非 Bearer）。
func (midjourneyTask) SubmitRequest(ctx context.Context, ch *relay.Channel, credential string, in SubmitInput) (*http.Request, error) {
	action := strings.TrimPrefix(in.Model, mjModelPrefix)
	path := "/mj/submit/" + action
	if in.creativeVersion == "mjproxy-v1" {
		action = mjOperation(in.InboundPath)
		if action == "" || action != in.Action {
			return nil, errUnsupportedAction
		}
		path = mjMode(in.InboundPath) + "/mj/submit/" + action
		if action == "swap" {
			path = mjMode(in.InboundPath) + "/mj/insight-face/swap"
		}
	} else if !mjActions[action] {
		return nil, fmt.Errorf("midjourney: unknown action model %q", in.Model)
	}
	body, err := json.Marshal(in.Params)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(ch.BaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("mj-api-secret", credential)
	return req, nil
}

const (
	mjBadInput       = "code=4: invalid MJ task parameters"
	mjSensitiveWords = "code=24: May contain sensitive words"
	mjQueueFull      = "code=23: MJ queue full"
)

func (e *UpstreamRejectedError) isMJQueueFull() bool {
	return e.StatusCode == http.StatusTooManyRequests && e.Message == mjQueueFull
}

// Some mj-proxy variants also put an identifier in a code 23 reply. Do
// not release a reservation if the reply might reference an accepted job.
// Keep the refusal grammar small, including inside the properties object.
func mjQueueRefusal(obj map[string]any) bool {
	for key, value := range obj {
		switch key {
		case "code", "description": // Type checked by mjSubmitResp.
		case "result":
			if value != nil && value != "" {
				return false
			}
		case "properties":
			props, ok := value.(map[string]any)
			if !ok {
				return false
			}
			for field, v := range props {
				if _, ok := v.(string); field != "discordInstanceId" || !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return obj["code"] == float64(23)
}

// mjSubmitResp：mjproxy 提交响应。
type mjSubmitResp struct {
	mjQueryIdentity
	FailReason string `json:"failReason"`
	Failure    string `json:"fail_reason"`
	Status     string `json:"status"`
	Properties struct {
		Status     string `json:"status"`
		FailReason string `json:"failReason"`
	} `json:"properties"`
	Code        int             `json:"code"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"` // 通常 string 的 MJ 任务 id；describe/shorten 也同形
}

func (r *mjSubmitResp) consistentStatus() bool {
	if (r.Code == 1 || r.Code == 21 || r.Code == 22) && (r.FailReason != "" || r.Failure != "" || r.Properties.FailReason != "") {
		return false
	}
	for _, status := range []string{r.Status, r.Properties.Status} {
		switch strings.ToUpper(strings.TrimSpace(status)) {
		case "":
		case "FAILURE", "FAILED", "ERROR", "CANCEL", "CANCELLED", "CANCELED":
			if r.Code == 1 || r.Code == 21 || r.Code == 22 {
				return false
			}
		default:
			if r.Code == 4 || r.Code == 24 {
				return false
			}
		}
	}
	return true
}

func (a midjourneyTask) ParseSubmit(resp *http.Response) (string, error) {
	body, fields, err := readCreativeObject(resp, 1<<20)
	if err != nil {
		return "", fmt.Errorf("midjourney: read submit response: %w", err)
	}
	if resp.StatusCode != http.StatusOK && !(a.native && (resp.StatusCode == 400 || resp.StatusCode == 422)) {
		return "", fmt.Errorf("midjourney: submit HTTP %d", resp.StatusCode)
	}
	var r mjSubmitResp
	if err := json.Unmarshal(body, &r); err != nil {
		return "", fmt.Errorf("midjourney: submit response not json")
	}
	id, ok := providerScalarID(r.Result)
	if !r.consistentStatus() || !ok || id != "" && !validMJID(id) {
		return "", ErrMissingUpstreamTaskID
	}
	first, second, ok := r.resolve(id)
	if !ok || (id == "" && (first != "" || second != "")) {
		return "", ErrMissingUpstreamTaskID
	}
	switch r.Code {
	case 1, 21, 22: // 成功/已存在/排队中——都有任务在跑
		if resp.StatusCode != 200 || id == "" {
			return "", fmt.Errorf("midjourney: submit ok but empty result id")
		}
		if r.Code == 21 {
			if resp.Header == nil {
				resp.Header = make(http.Header)
			}
			resp.Header.Set("X-Internal-MJ-Duplicate", "1")
		}
		return id, nil
	case 23:
		if resp.StatusCode != http.StatusOK || id != "" || !mjQueueRefusal(fields) {
			return "", ErrMissingUpstreamTaskID
		}
		return "", &UpstreamRejectedError{StatusCode: http.StatusTooManyRequests, Message: mjQueueFull}
	case 4, 24:
		if id != "" {
			return "", ErrMissingUpstreamTaskID
		}
		if a.native {
			return "", &UpstreamRejectedError{StatusCode: 400, Message: "invalid MJ task parameters"}
		}
		// Only return a fixed local category. The remote description can
		// include the user's input or other upstream-only information.
		message := mjBadInput
		if r.Code == 24 {
			message = mjSensitiveWords
		}
		return "", &UpstreamRejectedError{StatusCode: http.StatusBadRequest, Message: message}
	default:
		// An unknown business code cannot prove non-acceptance.
		return "", fmt.Errorf("midjourney: submit rejected code=%d: %s", r.Code, clipReason(r.Description, 200))
	}
}

// QueryRequest：GET {base}/mj/task/{id}/fetch。
func (a midjourneyTask) QueryRequest(ctx context.Context, ch *relay.Channel, credential string, upstreamTaskID string) (*http.Request, error) {
	return mjReadRequest(ctx, ch, credential, a.mode, upstreamTaskID, "fetch")
}

func mjReadRequest(ctx context.Context, ch *relay.Channel, credential, mode, id, operation string) (*http.Request, error) {
	if !validMJID(id) || mode != mjMode(mode+"/mj/") || (operation != "fetch" && operation != "image-seed") {
		return nil, errRemoteConflict
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(ch.BaseURL, "/")+mode+"/mj/task/"+id+"/"+operation, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("mj-api-secret", credential)
	return req, nil
}

type mjQueryIdentity struct {
	ID      json.RawMessage `json:"id"`
	TaskID  json.RawMessage `json:"task_id"`
	CamelID json.RawMessage `json:"taskId"`
}

func (q mjQueryIdentity) resolve(remote string) (string, string, bool) {
	id, validID := providerScalarID(q.ID)
	taskID, validTaskID := providerScalarID(q.TaskID)
	camel, validCamel := providerScalarID(q.CamelID)
	owner := firstNonEmptyStr(remote, id, taskID, camel)
	return id, firstNonEmptyStr(taskID, camel), validID && validTaskID && validCamel && matchesQueryID(owner, id, taskID, camel)
}

// 签名回调及旧版 fetch 的通用 JSON 对象不能用于大整数身份比对，重新从原文提取。
func normalizeMJIdentity(raw []byte, obj map[string]any, remote string) bool {
	var q mjQueryIdentity
	if obj == nil || json.Unmarshal(raw, &q) != nil {
		return false
	}
	id, taskID, ok := q.resolve(remote)
	if !ok {
		return false
	}
	if len(q.ID) > 0 {
		obj["id"] = id
	}
	if len(q.TaskID) > 0 || len(q.CamelID) > 0 {
		obj["task_id"] = taskID
		delete(obj, "taskId")
	}
	return true
}

// mjFetchResp：mjproxy 任务对象子集（轮询判终态用；对外 fetch 透传完整体，见 mj_handlers）。
type mjFetchResp struct {
	mjQueryIdentity
	Status     string        `json:"status"` // NOT_START|SUBMITTED|MODAL|IN_PROGRESS|FAILURE|SUCCESS|CANCEL
	ImageURL   string        `json:"imageUrl"`
	VideoURL   string        `json:"videoUrl"`
	VideoURLs  []videoOutput `json:"videoUrls"`
	Buttons    []mjButton    `json:"buttons"`
	FailReason string        `json:"failReason"`
	Properties struct {
		Status      string `json:"status"`
		FailReason  string `json:"failReason"`
		FinalPrompt string `json:"finalPrompt"`
	} `json:"properties"`
}

func (a midjourneyTask) ParseQuery(resp *http.Response) (QueryResult, error) {
	return a.ParseQueryFor(resp, "")
}

func (midjourneyTask) ParseQueryFor(resp *http.Response, remote string) (QueryResult, error) {
	body, err := readCreativeReceipt(resp, 4<<20)
	if err != nil {
		return QueryResult{}, fmt.Errorf("midjourney: read fetch response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return QueryResult{}, fmt.Errorf("midjourney: fetch HTTP %d", resp.StatusCode)
	}
	var r mjFetchResp
	if err := json.Unmarshal(body, &r); err != nil {
		return QueryResult{}, fmt.Errorf("midjourney: fetch response not json")
	}
	if _, _, ok := r.resolve(remote); !ok {
		return QueryResult{}, errRemoteConflict
	}
	if nested := strings.TrimSpace(r.Properties.Status); nested != "" && !strings.EqualFold(nested, r.Status) {
		return QueryResult{}, errRemoteConflict
	}
	switch r.Status {
	case "SUCCESS":
		if r.FailReason != "" || r.Properties.FailReason != "" {
			return QueryResult{}, errRemoteConflict
		}
		if len(r.VideoURLs) > 0 || r.VideoURL != "" {
			videos := r.VideoURLs
			if len(videos) == 0 {
				videos = []videoOutput{{URL: r.VideoURL}}
			}
			if r.VideoURL != "" && videos[0].URL != r.VideoURL {
				return QueryResult{}, errRemoteConflict
			}
			result := QueryResult{Status: StatusSucceeded}
			if err := result.addVideoOutputs(videos); err != nil {
				return QueryResult{}, err
			}
			return result, nil
		}
		// describe/shorten 无图（产出在 properties/prompt 文本）：ResultURL 允许为空，
		// 客户端从 /mj/task/:id/fetch 的透传体拿全量字段。
		result := QueryResult{Status: StatusSucceeded, ResultURL: r.ImageURL}
		if strings.TrimSpace(r.Properties.FinalPrompt) != "" {
			result.textProduct = &Artifact{Kind: "text", Text: r.Properties.FinalPrompt}
		}
		if r.ImageURL != "" {
			result.Artifacts = []Artifact{{Kind: "image", URL: r.ImageURL, MJButtons: r.Buttons}}
		} else if result.textProduct != nil {
			result.Artifacts = []Artifact{*result.textProduct}
		}
		return result, nil
	case "FAILURE", "CANCEL":
		return QueryResult{Status: StatusFailed, ProviderCancelled: r.Status == "CANCEL", FailReason: clipReason(r.FailReason, 300)}, nil
	case "NOT_START", "SUBMITTED", "MODAL", "IN_PROGRESS", "":
		return QueryResult{Status: StatusRunning}, nil
	default:
		var out QueryResult
		out.unknown(r.Status)
		return out, nil
	}
}
