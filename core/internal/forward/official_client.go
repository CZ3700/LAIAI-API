package forward

import (
	"cmp"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// OfficialTaskView 描述平台异步任务在构造厂商原生响应时的归一化视图（已剥离内部渠道/密钥敏感信息）。
type OfficialTaskView struct {
	Versioned             bool
	Phase, ReasonCode     string
	NextPollMS            int64
	DurationMS            int64
	DurationSource        string
	Results               []OfficialVideoResult
	TaskID                string
	Model                 string
	Status                string // queued | running | succeeded | failed | cancelled
	Progress              int
	ResultURL             string
	LastFrameURL          string
	CompletionTokens      int64
	CostUSD               decimal.Decimal
	BillingDetail         string
	ForwardRuleEID        string
	BillingRulePID        string
	FailReason            string
	SubmittedAt           time.Time
	StartedAt             *time.Time
	FinishedAt            *time.Time
	Resolution            string
	Ratio                 string
	Duration              int64
	Draft                 bool
	GenerateAudio         bool
	ServiceTier           string
	OutputFormat          string
	ExecutionExpiresAfter int64
	SafetyIdentifier      string
	FramesPerSecond       float64
	Seed                  *int64
	OmniReferenceTaskType string
	ViduType              string
}

// WithState leaves native status enums intact while exposing pending receipt
// confirmation on create, replay, poll and customer callbacks.
func (v OfficialTaskView) WithState(out map[string]any) map[string]any {
	if v.Phase != "" {
		out["phase"] = v.Phase
	}
	if v.ReasonCode != "" {
		out["reason_code"] = v.ReasonCode
	}
	if v.NextPollMS > 0 {
		out["next_poll_ms"] = v.NextPollMS
	}
	return out
}

// Native create routes also return an existing task on idempotent replay.
func (v OfficialTaskView) terminalReplay() bool {
	return v.Versioned && v.Phase == "terminal"
}

// OfficialVideoResult contains platform paths only. The ordinal association is
// resolved in the task layer before constructing a provider's result list.
type OfficialVideoResult struct {
	URL, CoverURL, LastFrameURL string
	DurationMS                  int64
	DurationSource              string
}

func setDuration(out map[string]any, ms int64, source string) {
	out["duration_source"] = cmp.Or(source, "unknown")
	if ms <= 0 {
		return
	}
	out["duration"] = float64(ms) / 1000
	out["duration_ms"] = ms
	if source == "provider" || source == "probe" {
		out["actual_duration_ms"] = ms
	}
}
func (v OfficialTaskView) WriteDuration(out map[string]any) {
	if v.Versioned {
		setDuration(out, v.DurationMS, v.DurationSource)
	} else if v.Duration > 0 {
		out["duration"] = v.Duration
	}
}
func (v OfficialTaskView) videoResults(kling bool) []map[string]any {
	rows := make([]map[string]any, 0, len(v.Results))
	for i, result := range v.Results {
		row := map[string]any{"id": v.TaskID + "_" + strconv.Itoa(i), "url": result.URL}
		if result.CoverURL != "" {
			row["cover_url"] = result.CoverURL
		}
		if result.LastFrameURL != "" {
			row["last_frame_url"] = result.LastFrameURL
		}
		setDuration(row, result.DurationMS, result.DurationSource)
		if kling {
			row["type"] = "video"
			if result.DurationMS > 0 {
				row["duration"] = strconv.FormatFloat(float64(result.DurationMS)/1000, 'f', -1, 64)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// InferViduType 从请求路径推断 Vidu 官方任务类型。
func InferViduType(path string) string {
	clean := strings.ToLower(strings.TrimSpace(path))
	switch {
	case strings.Contains(clean, "text2video"):
		return "text2video"
	case strings.Contains(clean, "start-end2video"):
		return "start-end2video"
	case strings.Contains(clean, "reference2video"):
		return "reference2video"
	default:
		return "img2video"
	}
}

// WrapVolcengineCreate 构造火山方舟 / Seedance 创建任务响应（兼容已有 cost_usd / forward_rule_eid 断言）。
func WrapVolcengineCreate(v OfficialTaskView) map[string]any {
	if v.terminalReplay() {
		return WrapVolcengineQuery(v)
	}
	created := v.SubmittedAt.Unix()
	if created <= 0 {
		created = time.Now().Unix()
	}
	out := map[string]any{
		"id":               v.TaskID,
		"model":            v.Model,
		"status":           cmp.Or(v.Status, "queued"),
		"created_at":       created,
		"forward_rule_eid": v.ForwardRuleEID,
		"billing_rule_pid": v.BillingRulePID,
	}
	if v.SafetyIdentifier != "" {
		out["safety_identifier"] = v.SafetyIdentifier
	}
	return v.WithState(out)
}

// WrapVolcengineQuery 构造火山方舟 / Seedance 查询任务响应。
func WrapVolcengineQuery(v OfficialTaskView) map[string]any {
	created := v.SubmittedAt.Unix()
	if created <= 0 {
		created = time.Now().Unix()
	}
	updated := created
	if v.FinishedAt != nil {
		updated = v.FinishedAt.Unix()
	} else if v.StartedAt != nil {
		updated = v.StartedAt.Unix()
	}
	out := map[string]any{
		"id":                      v.TaskID,
		"model":                   v.Model,
		"status":                  cmp.Or(v.Status, "running"),
		"created_at":              created,
		"updated_at":              updated,
		"service_tier":            cmp.Or(v.ServiceTier, "default"),
		"execution_expires_after": cmp.Or(v.ExecutionExpiresAfter, int64(3600)),
		"generate_audio":          v.GenerateAudio,
		"draft":                   v.Draft,
		"output_format":           cmp.Or(v.OutputFormat, "mp4"),
		"cost_usd":                v.CostUSD,
		"billing_detail":          v.BillingDetail,
		"forward_rule_eid":        v.ForwardRuleEID,
		"billing_rule_pid":        v.BillingRulePID,
	}
	if v.SafetyIdentifier != "" {
		out["safety_identifier"] = v.SafetyIdentifier
	}
	if v.FramesPerSecond > 0 {
		if v.FramesPerSecond == float64(int64(v.FramesPerSecond)) {
			out["framespersecond"] = int64(v.FramesPerSecond)
		} else {
			out["framespersecond"] = v.FramesPerSecond
		}
	}
	if v.Seed != nil {
		out["seed"] = *v.Seed
	}
	if v.OmniReferenceTaskType != "" {
		out["omni_reference_task_type"] = v.OmniReferenceTaskType
	}
	if v.Resolution != "" {
		out["resolution"] = v.Resolution
	}
	if v.Ratio != "" {
		out["ratio"] = v.Ratio
	}
	v.WriteDuration(out)
	if v.Status == "succeeded" && v.ResultURL != "" {
		content := map[string]any{"video_url": v.ResultURL}
		if v.LastFrameURL != "" {
			content["last_frame_url"] = v.LastFrameURL
		}
		out["content"] = content
	}
	if v.CompletionTokens > 0 {
		out["usage"] = map[string]any{
			"completion_tokens": v.CompletionTokens,
			"total_tokens":      v.CompletionTokens,
		}
	}
	if v.FailReason != "" {
		out["error"] = map[string]any{
			"code":    "TaskFailed",
			"message": v.FailReason,
		}
	}
	return v.WithState(out)
}

// WrapViduCreate 构造 Vidu 官方 /ent/v2/* 创建任务响应。
func WrapViduCreate(v OfficialTaskView, reqBody map[string]any) map[string]any {
	createdAt := v.SubmittedAt.UTC().Format(time.RFC3339Nano)
	if v.SubmittedAt.IsZero() {
		createdAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	out := map[string]any{
		"task_id":    v.TaskID,
		"type":       cmp.Or(v.ViduType, "img2video"),
		"state":      "created",
		"created_at": createdAt,
	}
	if v.Model != "" {
		out["model"] = v.Model
	}
	for _, key := range []string{"style", "prompt", "images", "duration", "seed", "aspect_ratio", "resolution", "movement_amplitude"} {
		if val, ok := reqBody[key]; ok {
			out[key] = val
		}
	}
	if v.terminalReplay() {
		maps.Copy(out, WrapViduQuery(v))
	}
	return v.WithState(out)
}

// WrapViduQuery 构造 Vidu 官方 GET /ent/v2/tasks/:id/creations 查询响应。
func WrapViduQuery(v OfficialTaskView) map[string]any {
	vType := cmp.Or(v.ViduType, "img2video")
	switch v.Status {
	case "succeeded":
		creations := v.videoResults(false)
		if len(creations) == 0 && v.ResultURL != "" {
			item := map[string]any{
				"id":  v.TaskID + "_0",
				"url": v.ResultURL,
			}
			if v.LastFrameURL != "" {
				item["cover_url"] = v.LastFrameURL
			}
			creations = append(creations, item)
		}
		out := map[string]any{
			"id":        v.TaskID,
			"type":      vType,
			"state":     "success",
			"err_code":  "",
			"err_msg":   "",
			"creations": creations,
		}
		if v.Model != "" {
			out["model"] = v.Model
		}
		if v.CompletionTokens > 0 {
			out["credits"] = max(int64(1), v.CompletionTokens/1_000_000)
		}
		return v.WithState(out)
	case "failed", "cancelled":
		out := map[string]any{
			"id":        v.TaskID,
			"type":      vType,
			"state":     "failed",
			"err_code":  "1000",
			"err_msg":   cmp.Or(v.FailReason, "generation failed"),
			"creations": []any{},
		}
		if v.Model != "" {
			out["model"] = v.Model
		}
		return v.WithState(out)
	default:
		state := "processing"
		if v.Status == "queued" {
			state = "queueing"
		}
		out := map[string]any{
			"id":        v.TaskID,
			"type":      vType,
			"state":     state,
			"err_code":  "",
			"err_msg":   "",
			"creations": []any{},
		}
		if v.Model != "" {
			out["model"] = v.Model
		}
		return v.WithState(out)
	}
}

// WrapMiniMaxV2Create 构造 MiniMax V2 POST /v2/video_generation 创建响应。
func WrapMiniMaxV2Create(v OfficialTaskView) map[string]any {
	if v.terminalReplay() {
		out := WrapMiniMaxV2Query(v)
		out["task_id"] = v.TaskID
		return out
	}
	return v.WithState(map[string]any{
		"task_id": v.TaskID,
		"base_resp": map[string]any{
			"status_code": 0,
			"status_msg":  "success",
		},
	})
}

// WrapMiniMaxV2Query 构造 MiniMax V2 GET /v2/query/video_generation/:id 查询响应。
func WrapMiniMaxV2Query(v OfficialTaskView) map[string]any {
	status := "running"
	switch v.Status {
	case "queued":
		status = "queued"
	case "succeeded":
		status = "succeeded"
	case "failed":
		status = "failed"
	case "cancelled":
		status = "cancelled"
	}
	taskObj := map[string]any{
		"id":        v.TaskID,
		"model":     v.Model,
		"status":    status,
		"task_type": "generation",
		"modality":  "video",
	}
	if v.Resolution != "" {
		taskObj["resolution"] = v.Resolution
	}
	v.WriteDuration(taskObj)
	if v.Ratio != "" {
		taskObj["ratio"] = v.Ratio
	}
	switch status {
	case "succeeded":
		if v.ResultURL != "" {
			c := map[string]any{"url": v.ResultURL}
			if v.LastFrameURL != "" {
				c["last_frame_url"] = v.LastFrameURL
			}
			taskObj["content"] = c
		}
		usage := map[string]any{
			"prompt_tokens":     int64(0),
			"completion_tokens": v.CompletionTokens,
			"total_tokens":      v.CompletionTokens,
			"input_seconds":     int64(0),
		}
		if !v.Versioned {
			usage["output_seconds"], usage["total_seconds"] = v.Duration, v.Duration
		} else if v.DurationMS > 0 && (v.DurationSource == "provider" || v.DurationSource == "probe") {
			secs := float64(v.DurationMS) / 1000
			usage["output_seconds"], usage["total_seconds"] = secs, secs
		}
		taskObj["usage"] = usage
	case "failed", "cancelled":
		taskObj["error"] = map[string]any{
			"code":    "1026",
			"message": cmp.Or(v.FailReason, "generation failed"),
		}
		taskObj["usage"] = map[string]any{}
	}
	return v.WithState(map[string]any{
		"task": taskObj,
		"base_resp": map[string]any{
			"status_code": 0,
			"status_msg":  "success",
		},
	})
}

// WrapKlingV3Create 构造可灵 3.0 / Omni 原生创建响应。
func WrapKlingV3Create(v OfficialTaskView) map[string]any {
	if !v.terminalReplay() {
		v.Status = "queued"
	}
	data := klingTaskItem(v)
	if !v.terminalReplay() {
		delete(data, "message")
	}
	return v.WithState(map[string]any{
		"code":       0,
		"message":    "SUCCEED",
		"request_id": v.TaskID,
		"task_id":    v.TaskID,
		"data":       data,
	})
}

func klingTaskItem(v OfficialTaskView) map[string]any {
	status := "processing"
	switch v.Status {
	case "queued":
		status = "submitted"
	case "succeeded":
		status = "succeeded"
	case "failed", "cancelled":
		status = "failed"
	}
	createMS := v.SubmittedAt.UnixMilli()
	if createMS <= 0 {
		createMS = time.Now().UnixMilli()
	}
	updateMS := createMS
	if v.FinishedAt != nil {
		updateMS = v.FinishedAt.UnixMilli()
	}
	durStr := "5"
	if v.Duration > 0 {
		durStr = strconvI64(v.Duration)
	}
	item := map[string]any{
		"id":          v.TaskID,
		"task_id":     v.TaskID,
		"status":      status,
		"message":     v.FailReason,
		"create_time": createMS,
		"update_time": updateMS,
	}
	if status == "succeeded" && v.Versioned {
		item["outputs"] = v.videoResults(true)
	} else if status == "succeeded" && v.ResultURL != "" {
		item["outputs"] = []map[string]any{
			{
				"type":     "video",
				"id":       v.TaskID + "_0",
				"url":      v.ResultURL,
				"duration": durStr,
			},
		}
	}
	return v.WithState(item)
}

// WrapKlingV3Query 构造可灵 3.0 GET /tasks?task_ids=... 查询响应。
func WrapKlingV3Query(views []OfficialTaskView) map[string]any {
	items := make([]map[string]any, 0, len(views))
	reqID := ""
	for _, v := range views {
		if reqID == "" {
			reqID = v.TaskID
		}
		items = append(items, klingTaskItem(v))
	}
	out := map[string]any{
		"code":       0,
		"message":    "SUCCEED",
		"request_id": reqID,
		"data":       items,
		"tasks":      items,
	}
	if len(views) == 1 {
		return views[0].WithState(out)
	}
	return out
}

// WrapDashScopeCreate 构造阿里百炼原生视频提交响应。
func WrapDashScopeCreate(v OfficialTaskView) map[string]any {
	if v.terminalReplay() {
		return WrapDashScopeQuery(v)
	}
	return v.WithState(map[string]any{
		"request_id": v.TaskID,
		"output": map[string]any{
			"task_id":     v.TaskID,
			"task_status": "PENDING",
		},
	})
}

// WrapDashScopeQuery 构造阿里百炼原生 GET /api/v1/tasks/:id 查询响应。
func WrapDashScopeQuery(v OfficialTaskView) map[string]any {
	taskStatus := "RUNNING"
	switch v.Status {
	case "queued":
		taskStatus = "PENDING"
	case "succeeded":
		taskStatus = "SUCCEEDED"
	case "failed":
		taskStatus = "FAILED"
	case "cancelled":
		taskStatus = "CANCELED"
	}
	output := map[string]any{
		"task_id":     v.TaskID,
		"task_status": taskStatus,
	}
	if taskStatus == "SUCCEEDED" && v.ResultURL != "" {
		output["video_url"] = v.ResultURL
	}
	if (taskStatus == "FAILED" || taskStatus == "CANCELED") && v.FailReason != "" {
		output["code"] = "TaskFailed"
		output["message"] = v.FailReason
	}
	resp := map[string]any{
		"request_id": v.TaskID,
		"output":     output,
	}
	if taskStatus == "SUCCEEDED" && v.Versioned {
		v.WriteDuration(output)
		usage := map[string]any{}
		if v.CompletionTokens > 0 {
			usage["completion_tokens"] = v.CompletionTokens
		}
		if v.DurationMS > 0 && (v.DurationSource == "provider" || v.DurationSource == "probe") {
			usage["video_duration"] = float64(v.DurationMS) / 1000
		}
		if len(usage) > 0 {
			resp["usage"] = usage
		}
	} else if taskStatus == "SUCCEEDED" && (v.Duration > 0 || v.CompletionTokens > 0) {
		resp["usage"] = map[string]any{
			"video_duration":    max(int64(5), v.Duration),
			"completion_tokens": v.CompletionTokens,
		}
	}
	return v.WithState(resp)
}

func strconvI64(n int64) string {
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = digits[n%10]
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
