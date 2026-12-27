package task

// /mj/* 方言 HTTP 层（丝滑度批 C-4）。MJ 客户端生态说 midjourney-proxy 协议：
//   POST /mj/submit/:action        → {code:1, description, result:"<平台 task id>"}
//   GET  /mj/task/:id/fetch        → mjproxy 任务对象（上游透传 + id 改写为平台 id）
//   POST /mj/task/list-by-condition → {ids:[...]} 批量状态（DB 合成，不放大上游）
//   GET  /mj/image/:id             → 产物图代理（Discord CDN 区域不可达时同源下发）
//
// 鉴权：mj-api-secret 头（方言标准）或 Authorization Bearer（平台通用），同一把平台 API Key。
// 错误面：鉴权失败走 HTTP 401；业务失败回 HTTP 200 + code≠1 + description（MJ 客户端
// 生态判 code===1，非 200 处理不一）。资金语义与任务骨架一致：提交失败无任务不收费。

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// mjResp：mjproxy 提交类响应形态。
func mjResp(c *gin.Context, code int, description, result string) {
	c.JSON(http.StatusOK, gin.H{"code": code, "description": description, "result": result})
}

// authKeyMJ：mj-api-secret 头优先（方言标准），回退 Bearer。
func (s *Service) authKeyMJ(c *gin.Context) (*identity.APIKey, bool) {
	if relay.VendorFamily(c.Request.Context()) == "" {
		c.Request = c.Request.WithContext(relay.WithVendorIngress(c.Request.Context(), "midjourney", "midjourney"))
	}
	if secret := c.GetHeader("mj-api-secret"); secret != "" {
		return s.authRawKey(c, secret)
	}
	return s.authKey(c)
}

// HandleMJSubmit：POST /mj/submit/:action。
func (s *Service) HandleMJSubmit(c *gin.Context) {
	action := c.Param("action")
	if !mjActions[action] {
		mjResp(c, 4, "unknown action: "+action, "")
		return
	}
	key, ok := s.authKeyMJ(c)
	if !ok {
		return
	}
	// MJ 是图像生成：与 images 同一功能门。
	if !s.checkFeature(c, key, true) {
		return
	}
	params, err := readJSONBodyMap(c)
	if err != nil {
		if _, large := errors.AsType[*http.MaxBytesError](err); large {
			nativeBodyError(c, err)
			return
		}
		mjResp(c, 4, "request body must be a json object", "")
		return
	}
	parentID := strField(params, "taskId")
	for field := range params {
		if field != "taskId" && strings.EqualFold(strings.ReplaceAll(field, "_", ""), "taskid") {
			mjResp(c, 4, "invalid taskId", "")
			return
		}
	}
	if _, specified := params["taskId"]; specified && parentID == "" || parentID == "" && (action == "change" || action == "modal") {
		mjResp(c, 4, "invalid taskId", "")
		return
	}
	s.submitMJ(c, key, SubmitInput{Action: action, Model: mjModelPrefix + action, Params: params, ParentID: parentID})
}

func (s *Service) submitMJ(c *gin.Context, key *identity.APIKey, in SubmitInput) {
	model := in.Model
	if s.Gate == nil {
		s.Log.Error("task admission gate not wired — refusing request")
		mjResp(c, 4, "server misconfigured", "")
		return
	}
	if _, msg, allowed := s.Gate.GateKey(key, c.ClientIP(), model); !allowed {
		mjResp(c, 4, msg, "")
		return
	}
	if in.ParentID != "" {
		if err := s.pinMJReference(c, key, &in); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				mjResp(c, 4, "referenced task not found", "")
			} else {
				denyUnavailable(c)
			}
			return
		}
	}
	t, err := s.submitHTTP(c, key, in)
	var rejected *UpstreamRejectedError
	switch {
	case errors.Is(err, errIdempotencyDisabled), errors.Is(err, errIdempotencyConflict), errors.Is(err, errRemoteConflict), errors.Is(err, errUnavailable):
		s.writeSubmitError(c, err)
	case errors.As(err, &rejected):
		if rejected.isMJQueueFull() {
			mjResp(c, 23, "queue full, retry later", "")
		} else {
			mjResp(c, 4, clipReason("upstream rejected: "+rejected.Message, 300), "")
		}
	case errors.Is(err, errUnsupportedAction), errors.Is(err, ErrNoTaskAdaptor):
		mjResp(c, 4, "action not supported on this route", "")
	case errors.Is(err, errPinnedCredential):
		mjResp(c, 4, "referenced task not available", "")
	case errors.Is(err, relay.ErrModelNotPriced), errors.Is(err, relay.ErrNoChannel):
		mjResp(c, 4, "action not available (model "+model+" not priced or no channel)", "")
	case errors.Is(err, errCreateWindow), errors.Is(err, ErrConcurrencyLimit):
		mjResp(c, 23, "concurrency limit reached, retry later", "")
	case errors.Is(err, ErrKeyQuotaExceeded):
		mjResp(c, 4, "this api key has reached its quota limit", "")
	case errors.Is(err, ledger.ErrInsufficientBalance):
		mjResp(c, 4, "insufficient balance", "")
	case err != nil:
		s.Log.Error("mj submit failed", "err", summarizeSubmitErr(err))
		mjResp(c, 4, "submit failed", "")
	default:
		if t.isMJUpload() && t.Status == StatusSucceeded {
			items := make([]string, 0, len(t.Artifacts))
			for _, a := range t.Artifacts {
				items = append(items, a.URL)
			}
			if t.hideArtifacts || len(items) == 0 {
				denyUnavailable(c)
				return
			}
			c.JSON(200, gin.H{"code": 1, "description": "上传成功", "taskId": t.TaskID, "result": items})
			return
		}
		// code=1 acknowledges the local task ID clients need to poll. It
		// cannot also claim provider acceptance when the POST outcome is unknown.
		description := "提交成功"
		switch t.Phase {
		case phaseConfirming, phaseDispatching, phaseReserved:
			description = "提交确认中"
		case phaseCancelPending:
			description = "取消确认中"
		case phaseTerminal:
			switch t.Status {
			case StatusFailed:
				description = "任务已失败"
			case StatusCancelled:
				description = "任务已取消"
			case StatusSucceeded:
				description = "任务已完成"
			}
		}
		if in.creativeVersion != "" && t.pendingReceipt() {
			c.Header("Retry-After", "5")
			c.JSON(202, taskToOfficialView(t).WithState(gin.H{"code": 22, "description": description, "result": t.TaskID}))
			return
		}
		c.JSON(http.StatusOK, taskToOfficialView(t).WithState(gin.H{"code": 1, "description": description, "result": t.TaskID}))
	}
}

// HandleMJFetch：GET /mj/task/:id/fetch。上游实时透传（保 buttons/progress 等全量字段，
// MJ 客户端交互依赖），id 字段改写为平台 id；上游不可达/未提交时按任务行合成兜底。
func (s *Service) HandleMJFetch(c *gin.Context) {
	key, ok := s.authKeyMJ(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getMJForKey(c, key, c.Param("id"), true) // org 隔离谓词（红线 6）
	if err != nil {
		taskLookupError(c, err)
		return
	}
	if t.WorkflowVersion == 2 {
		shape := mjTaskShape(t)
		if t.Status == StatusSucceeded && (t.Action == "describe" || t.Action == "shorten") {
			delete(shape, "imageUrl")
			if _, a, err := s.loadArtifact(c.Request.Context(), t, 1); err == nil && a.Kind == "text" {
				shape["properties"] = gin.H{"finalPrompt": a.Text}
			} else {
				denyUnavailable(c)
				return
			}
		}
		if t.Status == StatusSucceeded && expectedKind(t) == "image" && !t.hideArtifacts {
			_, a, err := s.loadArtifact(c.Request.Context(), t, 1)
			if err != nil {
				denyUnavailable(c)
				return
			}
			if buttons := mjPublicButtons(t, a); len(buttons) > 0 {
				shape["buttons"] = buttons
			}
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(200, shape)
		return
	}
	if body, ok := s.mjProxyFetch(c, t); ok {
		c.Data(http.StatusOK, "application/json", body)
		return
	}
	c.JSON(http.StatusOK, mjTaskShape(t))
}

// mjProxyFetch：用任务钉住的渠道凭证实时拉上游 fetch，id 改写为平台 id。失败 (nil,false)。
func (s *Service) mjProxyFetch(c *gin.Context, t *Task) ([]byte, bool) {
	if t.UpstreamTaskID == "" {
		return nil, false
	}
	var ch *relay.Channel
	if _, configured := s.routeAuthority(); configured {
		reader, ok := c.Request.Context().Value(readerKey{}).(*identity.APIKey)
		if !ok {
			return nil, false
		}
		var err error
		ch, err = s.mjBoundTarget(c, reader, t)
		if err != nil {
			return nil, false
		}
	} else {
		// Preserve continuation on legacy internal services without an HTTP
		// route authority. Public gateways always have one.
		ctx := c.Request.Context()
		ch = &relay.Channel{}
		if err := s.DB.WithContext(ctx).First(ch, t.ChannelID).Error; err != nil {
			return nil, false
		}
		if t.ChannelConfigID != 0 {
			relay.HydrateChannelConfig(s.DB.WithContext(ctx), ch, t.ChannelConfigID)
		}
		if !taskTargetMatches(t, ch) || !s.acceptsNativeTask(ctx, t.OrgID, t.APIKeyID, t.TaskID) {
			return nil, false
		}
	}
	ctx := c.Request.Context()
	id, credential, enc, err := s.taskCredential(ctx, t, ch)
	if err != nil || s.validateDispatchCredential(ctx, ch, t.OrgID, id, t.Model, enc) != nil {
		return nil, false
	}
	req, err := midjourneyTask{}.QueryRequest(c.Request.Context(), ch, credential, t.UpstreamTaskID)
	if err != nil {
		return nil, false
	}
	slot, err := s.continuationSlot(ctx, t, ch, 0, id, t.Model, enc)
	if err != nil {
		return nil, false
	}
	defer slot.Close()
	slot.sent = true
	resp, err := s.Client.Do(req.WithContext(slot.Context))
	slot.outcome(resp, err)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	slot.credential.Record(ctx, s.DB, ch, id, t.Model, enc, resp)
	raw, err := readCreativeReceipt(resp, 4<<20)
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var obj map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&obj) != nil || !normalizeMJIdentity(raw, obj, t.UpstreamTaskID) {
		return nil, false
	}
	obj["id"] = t.TaskID // 对外恒平台 id（客户端拿它继续 change/modal，绝不泄上游 id 命名域）
	for field := range obj {
		if strings.EqualFold(field, "id") || strings.EqualFold(field, "task_id") || strings.EqualFold(field, "taskId") {
			obj[field] = t.TaskID
		}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, false
	}
	return out, true
}

// mjTaskShape：任务行 → mjproxy 任务对象（上游不可达时的兜底合成；字段够客户端轮询判终态）。
func mjTaskShape(t *Task) map[string]any {
	status := map[string]string{
		StatusQueued: "SUBMITTED", StatusRunning: "IN_PROGRESS",
		StatusSucceeded: "SUCCESS", StatusFailed: "FAILURE", StatusCancelled: "CANCEL",
	}[t.Status]
	progress := ""
	if t.Status == StatusSucceeded {
		progress = "100%"
	}
	shape := map[string]any{
		"id": t.TaskID, "status": status, "progress": progress,
		"imageUrl": t.ResultURL, "failReason": t.FailReason,
		"submitTime": t.SubmittedAt.UnixMilli(),
	}
	if t.WorkflowVersion == 2 && t.FailReason != "" {
		shape["failReason"] = "task failed"
	}
	if t.Action == "video" {
		delete(shape, "imageUrl")
		var videos []gin.H
		for _, v := range taskToOfficialView(t).Results {
			videos = append(videos, gin.H{"url": v.URL})
		}
		shape["videoUrl"] = t.ResultURL
		shape["videoUrls"] = videos
	}
	if t.FinishedAt != nil {
		shape["finishTime"] = t.FinishedAt.UnixMilli()
	}
	return taskToOfficialView(t).WithState(shape)
}

// HandleMJList：POST /mj/task/list-by-condition {ids:[...]}。DB 合成（不放大上游），上限 30。
func (s *Service) HandleMJList(c *gin.Context) {
	key, ok := s.authKeyMJ(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	body, err := readJSONBodyMap(c)
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		nativeBodyError(c, err)
		return
	}
	var ids []any
	for name, value := range body {
		if strings.EqualFold(name, "ids") {
			items, valid := value.([]any)
			if !valid || ids != nil {
				c.JSON(http.StatusOK, []any{})
				return
			}
			ids = items
		}
	}
	ids = ids[:min(len(ids), 30)]
	out := make([]map[string]any, 0, len(ids))
	for _, item := range ids {
		id, ok := item.(string)
		if !ok {
			c.JSON(http.StatusOK, []any{})
			return
		}
		t, err := s.getMJForKey(c, key, id, true)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			denyUnavailable(c)
			return
		}
		out = append(out, mjTaskShape(t))
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, out)
}

// HandleMJImage：GET /mj/image/:id——产物图同源代理（Discord CDN 部分区域不可达/防混合内容，
// 与视频 content 代理同款 SSRF 守卫）。仅 succeeded 且有直链的任务。
func (s *Service) HandleMJImage(c *gin.Context) {
	key, ok := s.authKeyMJ(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getMJForKey(c, key, c.Param("id"), true)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	if t.WorkflowVersion == 2 {
		if len(t.Artifacts) == 0 || t.Artifacts[0].Kind != "image" {
			taskErr(c, 404, "no image for this task")
			return
		}
		s.serveArtifact(c, t, 1)
		return
	}
	if t.Status != StatusSucceeded || (!strings.HasPrefix(t.ResultURL, "http://") && !strings.HasPrefix(t.ResultURL, "https://")) {
		taskErr(c, http.StatusNotFound, "no image for this task")
		return
	}
	guarded := relay.NewGuardedMediaClient(2*time.Minute, relay.AllowPrivateFromDB(s.DB))
	s.proxyDirectContent(c, t, guarded)
}
