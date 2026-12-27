package task

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// authKeyFlexible 支持 Bearer/Token <key>、x-api-key、x-goog-api-key 及 ?key= 参数。
func (s *Service) authKeyFlexible(c *gin.Context) (*identity.APIKey, bool) {
	return s.authKey(c)
}

// AuthKeyFlexible 对外暴露多 header API Key 鉴权（Bearer / Token / x-api-key）。
func (s *Service) AuthKeyFlexible(c *gin.Context) (*identity.APIKey, bool) {
	return s.authKeyFlexible(c)
}

func (s *Service) writeSubmitError(c *gin.Context, err error) {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		taskErr(c, 413, "video input too large")
		return
	}
	if field, ok := errors.AsType[unsupportedField](err); ok {
		taskErr(c, 422, field.Error())
		return
	}
	if errors.Is(err, errUnsupportedAction) {
		taskErr(c, 422, errUnsupportedAction.Error())
		return
	}
	if assetErr, ok := errors.AsType[*AssetConvertError](err); ok {
		taskErr(c, http.StatusBadRequest, clipReason(assetErr.Message, 300))
		return
	}
	if rejected, ok := errors.AsType[*UpstreamRejectedError](err); ok {
		taskErr(c, http.StatusBadRequest, clipReason("upstream rejected task parameters: "+rejected.Message, 300))
		return
	}
	switch {
	case errors.Is(err, errPinnedCredential):
		c.Header("Retry-After", "5")
		taskErr(c, 503, errPinnedCredential.Error())
	case errors.Is(err, errParentPending):
		taskErr(c, 409, errParentPending.Error())
	case errors.Is(err, errUnavailable), errors.Is(err, errStaleRun):
		denyUnavailable(c)
	case errors.Is(err, errCreateWindow):
		c.Header("Retry-After", "60")
		taskErr(c, http.StatusTooManyRequests, errCreateWindow.Error())
	case errors.Is(err, errIdempotencyDisabled):
		taskErr(c, 422, errIdempotencyDisabled.Error())
	case errors.Is(err, errIdempotencyConflict), errors.Is(err, errRemoteConflict):
		taskErr(c, 409, err.Error())
	case errors.Is(err, gorm.ErrRecordNotFound):
		taskErr(c, 404, "task not found")
	case errors.Is(err, relay.ErrModelNotPriced) || errors.Is(err, relay.ErrNoChannel):
		taskErr(c, http.StatusBadRequest, "model not available")
	case errors.Is(err, ErrConcurrencyLimit):
		c.Header("Retry-After", "10")
		taskErr(c, http.StatusTooManyRequests, "concurrency limit reached, retry later")
	case errors.Is(err, ErrKeyQuotaExceeded):
		taskErr(c, http.StatusPaymentRequired, "this api key has reached its quota limit")
	case errors.Is(err, ledger.ErrInsufficientBalance):
		taskErr(c, http.StatusPaymentRequired, "insufficient balance")
	default:
		s.Log.Error("native task submit failed")
		taskErr(c, http.StatusBadGateway, "task submit failed")
	}
}

// Read the entire bounded body so trailing JSON, duplicate top-level keys
// and a valid prefix followed by an oversized tail cannot pass admission.
func readJSONBodyMap(c *gin.Context) (map[string]any, error) {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, relay.MaxRequestBodySize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > relay.MaxRequestBodySize {
		return nil, &http.MaxBytesError{Limit: relay.MaxRequestBodySize}
	}
	return decodeTaskObject(raw)
}

// Require a single complete object. A second copy of a top-level field
// must not silently override the value used for authorization or identity.
func decodeTaskObject(raw []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('{') {
		return nil, errMissingModelContent
	}
	fields := make(map[string]any)
	for decoder.More() {
		tok, err := decoder.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return nil, errMissingModelContent
		}
		if _, exists := fields[key]; exists {
			return nil, errMissingModelContent
		}
		var value any
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		fields[key] = value
	}
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('}') {
		return nil, errMissingModelContent
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errMissingModelContent
	}
	return fields, nil
}

func nativeBodyError(c *gin.Context, err error) {
	if _, large := errors.AsType[*http.MaxBytesError](err); large {
		taskErr(c, 413, "request body too large")
		return
	}
	taskErr(c, 400, "invalid JSON request body")
}

func taskToOfficialView(t *Task) forward.OfficialTaskView {
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	var results []forward.OfficialVideoResult
	for _, a := range t.Artifacts {
		switch a.Kind {
		case "video":
			results = append(results, forward.OfficialVideoResult{URL: a.URL, DurationMS: a.DurationMS, DurationSource: a.DurationSource})
		case "cover", "last_frame":
			index := max(a.PrimaryOrdinal-1, 0)
			if index >= len(results) {
				continue
			}
			if a.Kind == "cover" {
				results[index].CoverURL = a.URL
			} else {
				results[index].LastFrameURL = a.URL
			}
		}
	}
	if t.hideArtifacts {
		meta.LastFrameURL = ""
		if len(results) > 0 {
			results = results[:1]
			results[0].URL = t.ResultURL
			results[0].CoverURL = ""
			results[0].LastFrameURL = ""
		}
	}
	return forward.OfficialTaskView{
		Phase: t.Phase, ReasonCode: t.ReasonCode, NextPollMS: t.NextPollMS,
		Versioned: t.WorkflowVersion == 2, DurationMS: durationMS(meta.Duration), DurationSource: meta.DurationSource, Results: results,
		TaskID:                t.TaskID,
		Model:                 t.Model,
		Status:                t.Status,
		Progress:              t.Progress,
		ResultURL:             t.ResultURL,
		LastFrameURL:          meta.LastFrameURL,
		CompletionTokens:      t.ActualTokens,
		CostUSD:               t.CostUSD,
		BillingDetail:         t.BillingDetail,
		ForwardRuleEID:        t.ForwardRuleEID,
		BillingRulePID:        t.BillingRulePID,
		FailReason:            t.FailReason,
		SubmittedAt:           t.SubmittedAt,
		StartedAt:             t.StartedAt,
		FinishedAt:            t.FinishedAt,
		Resolution:            meta.Resolution,
		Ratio:                 meta.Ratio,
		Duration:              int64(meta.Duration),
		Draft:                 meta.Draft,
		GenerateAudio:         meta.GenerateAudio,
		ServiceTier:           meta.ServiceTier,
		OutputFormat:          meta.OutputFormat,
		ExecutionExpiresAfter: meta.ExecutionExpiresAfter,
		SafetyIdentifier:      meta.SafetyIdentifier,
		FramesPerSecond:       meta.FPS,
		Seed:                  meta.Seed,
		OmniReferenceTaskType: meta.OmniReferenceTaskType,
		ViduType:              meta.ViduType,
	}
}

func contentFromAnyMap(all map[string]any) []any {
	if c, ok := all["content"].([]any); ok && len(c) > 0 {
		return c
	}
	if contents, ok := all["contents"].([]any); ok && len(contents) > 0 {
		out := make([]any, 0, len(contents))
		for _, raw := range contents {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			ty, _ := m["type"].(string)
			u, _ := m["url"].(string)
			switch ty {
			case "prompt", "text":
				if txt, ok := m["text"].(string); ok {
					out = append(out, map[string]any{"type": "text", "text": txt})
				}
			case "first_frame", "last_frame", "middle_frame", "refer_image", "image_url":
				if u != "" {
					out = append(out, map[string]any{"type": "image_url", "image_url": map[string]any{"url": u}, "role": ty})
				}
			case "base_video", "feature_video", "video_url":
				if u != "" {
					out = append(out, map[string]any{"type": "video_url", "video_url": map[string]any{"url": u}, "role": ty})
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	var out []any
	if p, ok := all["prompt"].(string); ok && strings.TrimSpace(p) != "" {
		out = append(out, map[string]any{"type": "text", "text": strings.TrimSpace(p)})
	}
	if inp, ok := all["input"].(map[string]any); ok {
		if p, ok := inp["prompt"].(string); ok && strings.TrimSpace(p) != "" {
			out = append(out, map[string]any{"type": "text", "text": strings.TrimSpace(p)})
		}
		if img, ok := inp["img_url"].(string); ok && strings.TrimSpace(img) != "" {
			out = append(out, map[string]any{"type": "image_url", "image_url": map[string]any{"url": strings.TrimSpace(img)}})
		}
	}
	for _, u := range forward.CollectURLs(all, []string{"images", "image_urls", "image_url", "image"}) {
		out = append(out, map[string]any{"type": "image_url", "image_url": map[string]any{"url": u}})
	}
	for _, u := range forward.CollectURLs(all, []string{"videos", "video_urls", "video_url"}) {
		out = append(out, map[string]any{"type": "video_url", "video_url": map[string]any{"url": u}})
	}
	if len(out) == 0 {
		out = []any{map[string]any{"type": "text", "text": ""}}
	}
	return out
}

// ── 火山方舟 /api/v3/contents/generations/tasks 列表查询 ──────────────────

// HandleArkNativeList 处理 GET /api/v3/contents/generations/tasks（租户隔离分页列表）。
func (s *Service) HandleArkNativeList(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	pageNum, _ := strconv.Atoi(cmp.Or(c.Query("page_num"), "1"))
	pageSize, _ := strconv.Atoi(cmp.Or(c.Query("page_size"), "20"))
	pageNum = max(1, pageNum)
	pageSize = min(100, max(1, pageSize))

	q, ok := s.listForKey(c, key, []string{"volcengine", "ark", "modelark", "atp_video"})
	if !ok {
		return
	}
	if c.Query("cursor") != "" {
		pageNum = 1
	}
	if status := strings.TrimSpace(c.Query("filter.status")); status != "" {
		q = q.Where("status = ?", status)
	}
	if model := strings.TrimSpace(c.Query("filter.model")); model != "" {
		q = q.Where("model = ?", model)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		denyUnavailable(c)
		return
	}
	rows := []Task{}
	if err := q.Order("id DESC").Offset((pageNum - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		denyUnavailable(c)
		return
	}
	if err := s.loadListArtifacts(c.Request.Context(), key.OrgID, rows); err != nil {
		denyUnavailable(c)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for i := range rows {
		items = append(items, forward.WrapVolcengineQuery(taskToOfficialView(&rows[i])))
	}
	resp := gin.H{"items": items, "total": total}
	if len(rows) == pageSize {
		resp["next_cursor"] = strconv.FormatUint(rows[len(rows)-1].ID, 10)
	}
	c.JSON(http.StatusOK, resp)
}

// ── Vidu 官方 /ent/v2/* ──────────────────

// HandleViduNativeCreate 处理 POST /ent/v2/{text2video,img2video,start-end2video,reference2video}。
func (s *Service) HandleViduNativeCreate(c *gin.Context) {
	key, ok := s.authKeyFlexible(c)
	if !ok {
		return
	}
	all, err := readJSONBodyMap(c)
	if err != nil {
		nativeBodyError(c, err)
		return
	}
	model, _ := all["model"].(string)
	model = strings.TrimSpace(model)
	if model == "" {
		taskErr(c, http.StatusBadRequest, "model is required")
		return
	}
	if !s.gateVideoCreate(c, key, model) {
		return
	}
	rawCopy := maps.Clone(all)
	delete(all, "model")
	t, err := s.submitHTTP(c, key, SubmitInput{
		Model:   model,
		Content: contentFromAnyMap(all),
		Params:  all,
		RawBody: rawCopy,
	})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	view := taskToOfficialView(t)
	view.ViduType = forward.InferViduType(c.Request.URL.Path)
	c.JSON(http.StatusOK, forward.WrapViduCreate(view, rawCopy))
}

// HandleViduNativeGet 处理 GET /ent/v2/tasks/:id/creations。
func (s *Service) HandleViduNativeGet(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getForKey(c.Request.Context(), key, c.Param("id"), true)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	c.JSON(http.StatusOK, forward.WrapViduQuery(taskToOfficialView(t)))
}

// ── MiniMax V2 原生 /v2/video_generation & /v2/query/video_generation/:id ──────────────────

// HandleMiniMaxV2NativeCreate 处理 POST /v2/video_generation。
func (s *Service) HandleMiniMaxV2NativeCreate(c *gin.Context) {
	key, ok := s.authKeyFlexible(c)
	if !ok {
		return
	}
	all, err := readJSONBodyMap(c)
	if err != nil {
		nativeBodyError(c, err)
		return
	}
	model, _ := all["model"].(string)
	model = strings.TrimSpace(model)
	if model == "" {
		taskErr(c, http.StatusBadRequest, "model is required")
		return
	}
	if !s.gateVideoCreate(c, key, model) {
		return
	}
	rawCopy := maps.Clone(all)
	delete(all, "model")
	t, err := s.submitHTTP(c, key, SubmitInput{
		Model:   model,
		Content: contentFromAnyMap(all),
		Params:  all,
		RawBody: rawCopy,
	})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	c.JSON(http.StatusOK, forward.WrapMiniMaxV2Create(taskToOfficialView(t)))
}

// HandleMiniMaxV2NativeGet 处理 GET /v2/query/video_generation/:id 与 ?task_id=...。
func (s *Service) HandleMiniMaxV2NativeGet(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	id := cmp.Or(strings.TrimSpace(c.Param("id")), strings.TrimSpace(c.Query("task_id")))
	t, err := s.getForKey(c.Request.Context(), key, id, true)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	c.JSON(http.StatusOK, forward.WrapMiniMaxV2Query(taskToOfficialView(t)))
}

// ── 可灵 3.0 / Omni 原生 /{text-to-video,image-to-video,omni-video}/:model_id & /tasks ──────────────────

// HandleKlingV3NativeCreate 处理 POST /text-to-video/:model_id 等可灵 3.0 原生入口。
func (s *Service) HandleKlingV3NativeCreate(c *gin.Context) {
	key, ok := s.authKeyFlexible(c)
	if !ok {
		return
	}
	all, err := readJSONBodyMap(c)
	if err != nil {
		nativeBodyError(c, err)
		return
	}
	model := cmp.Or(strings.TrimSpace(c.Param("model_id")), firstStrFromMap(all, "model"))
	if model == "" {
		taskErr(c, http.StatusBadRequest, "model is required")
		return
	}
	if !s.gateVideoCreate(c, key, model) {
		return
	}
	rawCopy := maps.Clone(all)
	delete(all, "model")
	t, err := s.submitHTTP(c, key, SubmitInput{
		Model:   model,
		Content: contentFromAnyMap(all),
		Params:  all,
		RawBody: rawCopy,
	})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	c.JSON(http.StatusOK, forward.WrapKlingV3Create(taskToOfficialView(t)))
}

// HandleKlingV3NativeList 处理 GET /tasks?task_ids=id1,id2。
func (s *Service) HandleKlingV3NativeList(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	rawIDs := cmp.Or(strings.TrimSpace(c.Query("task_ids")), strings.TrimSpace(c.Query("id")))
	if rawIDs == "" {
		taskErr(c, http.StatusBadRequest, "task_ids query parameter is required")
		return
	}
	ids := make([]string, 0, 4)
	for seg := range strings.SplitSeq(rawIDs, ",") {
		if trimmed := strings.TrimSpace(seg); trimmed != "" {
			ids = append(ids, trimmed)
		}
	}
	if len(ids) == 0 {
		taskErr(c, http.StatusBadRequest, "task_ids query parameter is required")
		return
	}
	rows := []Task{}
	q, ok := s.listForKey(c, key, []string{"kling", "kling_video"})
	if !ok {
		return
	}
	if len(ids) > 100 {
		taskErr(c, 400, "at most 100 task ids are allowed")
		return
	}
	if err := q.Where("task_id IN ?", ids).Order("id DESC").
		Find(&rows).Error; err != nil {
		denyUnavailable(c)
		return
	}
	if len(rows) == 0 {
		taskErr(c, http.StatusNotFound, "task not found")
		return
	}
	if err := s.loadListArtifacts(c.Request.Context(), key.OrgID, rows); err != nil {
		denyUnavailable(c)
		return
	}
	views := make([]forward.OfficialTaskView, 0, len(rows))
	for i := range rows {
		views = append(views, taskToOfficialView(&rows[i]))
	}
	c.JSON(http.StatusOK, forward.WrapKlingV3Query(views))
}

// ── 阿里百炼 DashScope 原生 /api/v1/services/aigc/video-generation/video-synthesis & /api/v1/tasks/:id ──────────

// HandleDashScopeNativeCreate 处理 POST /api/v1/services/aigc/video-generation/video-synthesis。
func (s *Service) HandleDashScopeNativeCreate(c *gin.Context) {
	key, ok := s.authKeyFlexible(c)
	if !ok {
		return
	}
	all, err := readJSONBodyMap(c)
	if err != nil {
		nativeBodyError(c, err)
		return
	}
	model := firstStrFromMap(all, "model")
	if model == "" {
		taskErr(c, http.StatusBadRequest, "model is required")
		return
	}
	if !s.gateVideoCreate(c, key, model) {
		return
	}
	rawCopy := maps.Clone(all)
	params := maps.Clone(all)
	if dsParams, ok := all["parameters"].(map[string]any); ok {
		for k, v := range dsParams {
			params[k] = v
		}
	}
	delete(params, "model")
	t, err := s.submitHTTP(c, key, SubmitInput{
		Model:   model,
		Content: contentFromAnyMap(all),
		Params:  params,
		RawBody: rawCopy,
	})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	c.JSON(http.StatusOK, forward.WrapDashScopeCreate(taskToOfficialView(t)))
}

// HandleDashScopeNativeGet 处理 GET /api/v1/tasks/:id（按任务所属原始入站路径自动回包 DashScope / OpenAI）。
func (s *Service) HandleDashScopeNativeGet(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getForKey(c.Request.Context(), key, c.Param("id"), true)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	if t.Provider == "volcengine_media_enhance" || strings.HasPrefix(meta.InboundPath, "/api/v1/tools/") ||
		strings.HasPrefix(strings.ToLower(t.Model), "vve-") ||
		strings.HasPrefix(strings.ToLower(t.Model), "vvs-") {
		c.JSON(http.StatusOK, mediaKitResponse(t, meta))
		return
	}
	c.JSON(http.StatusOK, forward.WrapDashScopeQuery(taskToOfficialView(t)))
}

func mediaKitResponse(t *Task, meta *taskRequestMeta) map[string]any {
	view := taskToOfficialView(t)
	mkStatus := "running"
	switch t.Status {
	case StatusQueued:
		mkStatus = "pending"
	case StatusSucceeded:
		mkStatus = "success"
	case StatusFailed:
		mkStatus = "failed"
	case StatusCancelled:
		mkStatus = "cancelled"
	}
	resp := gin.H{
		"task_id": t.TaskID,
		"status":  mkStatus,
	}
	if mkStatus == "success" && t.ResultURL != "" {
		resultObj := gin.H{"video_url": t.ResultURL}
		if t.WorkflowVersion == 2 {
			view.WriteDuration(resultObj)
		} else if meta.Duration > 0 {
			resultObj["duration"] = meta.Duration
		}
		if meta.Resolution != "" {
			resultObj["resolution"] = meta.Resolution
		}
		if meta.FPS > 0 {
			resultObj["fps"] = meta.FPS
		}
		resp["result"] = resultObj
	}
	if (mkStatus == "failed" || mkStatus == "cancelled") && t.FailReason != "" {
		resp["error"] = t.FailReason
	}
	return view.WithState(resp)
}

// HandleMediaKitNativeCreate 处理 POST /api/v1/tools/enhance-video*（火山 MediaKit 画质增强）。
func (s *Service) HandleMediaKitNativeCreate(c *gin.Context) {
	key, ok := s.authKeyFlexible(c)
	if !ok {
		return
	}
	all, err := readJSONBodyMap(c)
	if err != nil {
		nativeBodyError(c, err)
		return
	}
	model := cmp.Or(firstStrFromMap(all, "model"), "vve-sd")
	if !s.gateVideoCreate(c, key, model) {
		return
	}
	rawCopy := maps.Clone(all)
	delete(all, "model")
	t, err := s.submitHTTP(c, key, SubmitInput{
		Model:   model,
		Content: contentFromAnyMap(all),
		Params:  all,
		RawBody: rawCopy,
	})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	c.JSON(http.StatusOK, mediaKitResponse(t, parseTaskRequestMeta(t.RequestMetaJSON)))
}

func firstStrFromMap(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// HandleVideosWildcardGet 分发 GET /v1/videos/*rest（兼容 /v1/videos/:id、/v1/videos/:id/content、/v1/videos/generations/:id），
// 避免 Gin 静态子路径 /generations 与通配参数 /:id 在同一前缀冲突。
func (s *Service) HandleVideosWildcardGet(c *gin.Context) {
	rest := strings.Trim(c.Param("rest"), "/")
	if rest == "" {
		taskErr(c, http.StatusNotFound, "task not found")
		return
	}
	rest = strings.TrimPrefix(rest, "generations/")
	if id, ok := strings.CutSuffix(rest, "/content"); ok && id != "" {
		c.Params = append(c.Params, gin.Param{Key: "id", Value: id})
		s.HandleContent(c)
		return
	}
	c.Params = append(c.Params, gin.Param{Key: "id", Value: rest})
	s.HandleGet(c)
}

// HandleVideosWildcardDelete 分发 DELETE /v1/videos/*rest（兼容 /v1/videos/:id 与 /v1/videos/generations/:id）。
func (s *Service) HandleVideosWildcardDelete(c *gin.Context) {
	rest := strings.Trim(c.Param("rest"), "/")
	rest = strings.TrimPrefix(rest, "generations/")
	if rest == "" {
		taskErr(c, http.StatusNotFound, "task not found")
		return
	}
	c.Params = append(c.Params, gin.Param{Key: "id", Value: rest})
	s.HandleCancel(c)
}
