package task

// Suno 音乐/歌词生成任务 adaptor（经开源 Suno-API 网关方言，非 suno.com 官方）。
// 知识移植自 New API 参考实现 relay/channel/task/suno/adaptor.go（字段/状态双方言/批量查询
// 按其生产解析结构体移植——非我方真机捕获，真机验证走 env 门控 smoke）。
// 鉴权：trivial bearer。计费体制：B 类——纯按次固定价（模型名 suno_music/suno_lyrics 承载价）。
// v2 的音频、封面引用和文本结果均使用原有的加密产物存储。未启用 v2 的旧入口沿用主 URL。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/laiai/laiai-next/core/internal/relay"
)

type sunoTask struct {
	// Optional, request-local. Acknowledgement text is not a task payload.
	ack *string
}

// EstimateOutputTokens：按次固定价（B 类）。1,000,000 伪 token = 1 次调用；模型名承载价差。
func (sunoTask) EstimateOutputTokens(model string, content []any, params map[string]any) int64 {
	return 1_000_000
}

// sunoAction：从模型名 suno_music/suno_lyrics 推导上游 ACTION（大写 MUSIC/LYRICS 入 URL）。
func sunoAction(model string) string {
	a := strings.ToUpper(strings.TrimPrefix(strings.ToLower(model), "suno_"))
	if a != "LYRICS" {
		a = "MUSIC" // 默认音乐（含非法值兜底）
	}
	return a
}

func (s sunoTask) SubmitRequest(ctx context.Context, ch *relay.Channel, credential string, in SubmitInput) (*http.Request, error) {
	prompt, _ := taskContentParts(in.Content)
	action := sunoAction(in.Model)
	payload := map[string]any{}
	if prompt != "" {
		// MUSIC：content 文本作灵感描述；LYRICS：作自定义歌词。都落 prompt/gpt_description_prompt。
		if action == "LYRICS" {
			payload["prompt"] = prompt
		} else {
			payload["gpt_description_prompt"] = prompt
		}
	}
	for k, v := range in.Params { // Params 覆盖（title/tags/mv/make_instrumental/prompt 等）
		payload[k] = v
	}
	if action == "MUSIC" {
		if _, ok := payload["mv"]; !ok {
			payload["mv"] = "chirp-v3-0" // MUSIC mv 缺省
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(ch.BaseURL, "/") + "/suno/submit/" + action // ACTION 大写入 URL
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential)
	return req, nil
}

// sunoEnvelope：提交/查询共用外壳 {code:string, message, data:T}。成功码是小写 "success"。
func (a sunoTask) ParseSubmit(resp *http.Response) (string, error) {
	raw, _, err := readTaskReceipt(resp, 1<<20)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode != 400 && resp.StatusCode != 422 {
			return "", fmt.Errorf("suno: submit status %d", resp.StatusCode)
		}
		if _, err := decodeTaskObject(raw); err != nil {
			return "", ErrMissingUpstreamTaskID
		}
	}
	var parsed struct {
		ID      string `json:"id"`
		TaskID  string `json:"task_id"`
		Code    string `json:"code"`
		Message string `json:"message"`
		Data    string `json:"data"` // 提交 data = 裸 task id 字符串
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("suno: submit parse: %w", err)
	}
	// 仅参数/内容类判客户端短路 failover；聚合上游侧故障走换渠道（对抗 review 修）。
	if parsed.Code != "success" {
		if parsed.Data != "" || parsed.ID != "" || parsed.TaskID != "" {
			return "", ErrMissingUpstreamTaskID
		}
		if parsed.Code != "" && submitErrorIsClientFault(parsed.Code+" "+parsed.Message) {
			return "", &UpstreamRejectedError{StatusCode: http.StatusBadRequest, Message: "invalid Suno task parameters"}
		}
		return "", fmt.Errorf("suno: submit failed upstream (code=%s)", parsed.Code)
	}
	if resp.StatusCode >= 300 || !validRemoteID(parsed.Data) || !matchesQueryID(parsed.Data, parsed.TaskID, parsed.ID) {
		return "", ErrMissingUpstreamTaskID
	}
	if a.ack != nil && (parsed.Message == "ok" || parsed.Message == "success" || parsed.Message == "提交成功") {
		*a.ack = parsed.Message
	}
	return parsed.Data, nil
}

// QueryRequest：批量 fetch 退化为单元素 ids 数组（POST /suno/fetch {ids:[id]}）。
func (sunoTask) QueryRequest(ctx context.Context, ch *relay.Channel, credential, upstreamTaskID string) (*http.Request, error) {
	body, _ := json.Marshal(map[string]any{"ids": []string{upstreamTaskID}})
	url := strings.TrimRight(ch.BaseURL, "/") + "/suno/fetch"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential)
	return req, nil
}

// sunoNormalizeStatus：大小写不敏感 + 双方言归一（大写 MJ 风格 vs 小写 suno 原生）。
func sunoNormalizeStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "submitted", "queued", "queueing", "not_start":
		return StatusQueued
	case "in_progress", "processing", "streaming":
		return StatusRunning
	case "success", "complete":
		return StatusSucceeded
	case "failure", "failed", "error":
		return StatusFailed
	default:
		return StatusRunning // 未知/空态兜底，绝不误杀
	}
}

type sunoClip struct {
	Title    string          `json:"title"`
	Text     string          `json:"text"`
	ID       json.RawMessage `json:"id"`
	ImageURL string          `json:"image_url"`
	CoverURL string          `json:"cover_url"`
	AudioURL string          `json:"audio_url"`
}

type sunoClips []sunoClip

func (items *sunoClips) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '{' {
		var one sunoClip
		if err := json.Unmarshal(raw, &one); err != nil {
			return err
		}
		*items = sunoClips{one}
		return nil
	}
	return json.Unmarshal(raw, (*[]sunoClip)(items))
}

func (a sunoTask) ParseQuery(resp *http.Response) (QueryResult, error) {
	return a.ParseQueryFor(resp, "")
}
func (sunoTask) ParseQueryFor(resp *http.Response, remote string) (QueryResult, error) {
	raw, _, err := readTaskReceipt(resp, 1<<20)
	if err != nil {
		return QueryResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return QueryResult{}, fmt.Errorf("suno: query status %d", resp.StatusCode)
	}
	// 兼容批量 fetch ({code, data:[{status, fail_reason, data:[clips]}]})、
	// 单对象 callback ({code, data:{status, ...}}) 与平铺顶层对象 ({status, data:[clips]/audio_url})。
	type sunoItem struct {
		TaskID     string    `json:"task_id"`
		ParentID   string    `json:"parent_id"`
		ID         string    `json:"id"`
		Status     string    `json:"status"`
		FailReason string    `json:"fail_reason"`
		AudioURL   string    `json:"audio_url"`
		Data       sunoClips `json:"data"`
	}
	var root struct {
		Code       string          `json:"code"`
		ID         string          `json:"id"`
		TaskID     string          `json:"task_id"`
		ParentID   string          `json:"parent_id"`
		Status     string          `json:"status"`
		FailReason string          `json:"fail_reason"`
		AudioURL   string          `json:"audio_url"`
		Data       json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		return QueryResult{}, fmt.Errorf("suno: query parse: %w", err)
	}
	if root.Code != "" && root.Code != "success" {
		return QueryResult{}, errUnavailable
	}
	var item sunoItem
	trimmedData := bytes.TrimSpace(root.Data)
	switch {
	case len(trimmedData) > 0 && trimmedData[0] == '{':
		if err := json.Unmarshal(trimmedData, &item); err != nil {
			return QueryResult{}, fmt.Errorf("suno: query parse: %w", err)
		}
		if item.Status == "" {
			item.Status = root.Status
		}
		if item.FailReason == "" {
			item.FailReason = root.FailReason
		}
		if item.AudioURL == "" {
			item.AudioURL = root.AudioURL
		}
	case len(trimmedData) > 0 && trimmedData[0] == '[':
		if root.Status != "" || root.FailReason != "" {
			var clips []sunoClip
			if err := json.Unmarshal(trimmedData, &clips); err != nil {
				return QueryResult{}, fmt.Errorf("suno: query parse: %w", err)
			}
			item = sunoItem{
				Status:     root.Status,
				FailReason: root.FailReason,
				AudioURL:   root.AudioURL,
				Data:       clips,
			}
		} else {
			var items []sunoItem
			if err := json.Unmarshal(trimmedData, &items); err != nil {
				return QueryResult{}, fmt.Errorf("suno: query parse: %w", err)
			}
			if len(items) == 0 {
				return QueryResult{Status: StatusRunning}, nil // 本轮无回执，下轮重试
			}
			found := false
			for _, candidate := range items {
				id := firstNonEmptyStr(candidate.ParentID, candidate.TaskID, candidate.ID)
				if (remote != "" && remote == id) || (len(items) == 1 && (id == "" || remote == "")) {
					if found {
						return QueryResult{}, errRemoteConflict
					}
					found = true
					item = candidate
				}
			}
			if !found {
				return QueryResult{}, errRemoteConflict
			}
		}
	case root.Status != "" || root.FailReason != "" || root.AudioURL != "":
		item = sunoItem{
			Status:     root.Status,
			FailReason: root.FailReason,
			AudioURL:   root.AudioURL,
		}
	default:
		return QueryResult{Status: StatusRunning}, nil // 本轮无回执，下轮重试
	}
	id := firstNonEmptyStr(remote, item.ParentID, item.TaskID, item.ID, root.ParentID, root.TaskID, root.ID)
	if !matchesQueryID(id, item.ParentID, item.TaskID, item.ID, root.ParentID, root.TaskID, root.ID) {
		return QueryResult{}, errRemoteConflict
	}
	out := QueryResult{FailReason: item.FailReason}
	// 失败判定是 OR：fail_reason 非空即失败（即使 status 未到失败态）。
	if item.FailReason != "" {
		out.Status = StatusFailed
		return out, nil
	}
	out.Status = sunoNormalizeStatus(item.Status)
	if out.Status == StatusSucceeded {
		seen := make(itemIDs, len(item.Data))
		primary := make([]int, len(item.Data))
		for i, clip := range item.Data {
			a := out.addArtifact("audio", clip.AudioURL, nil)
			if a == nil {
				continue
			}
			id, err := seen.parse(clip.ID)
			if err != nil {
				return QueryResult{}, err
			}
			a.ItemID = id
			primary[i] = len(out.Artifacts)
		}
		if out.ResultURL == "" {
			out.addArtifact("audio", item.AudioURL, nil)
		}
		if out.ResultURL == "" {
			for _, clip := range item.Data {
				if strings.TrimSpace(clip.Text) != "" {
					id, err := seen.parse(clip.ID)
					if err != nil {
						return QueryResult{}, err
					}
					out.Artifacts = append(out.Artifacts, Artifact{Kind: "text", ItemID: id, Text: clip.Text, Title: clip.Title})
				}
			}
			return out, nil
		}
		for i, clip := range item.Data {
			out.addSecondary("cover", firstNonEmptyStr(clip.ImageURL, clip.CoverURL), primary[i])
		}
	}
	return out, nil
}
