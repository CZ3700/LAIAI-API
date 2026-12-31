package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

// HTTP 层：POST /v1/video/generations（提交）+ GET /v1/video/generations/:id（查询）。
// 与 relay 同款 API Key 认证；org 隔离在 Get 的查询谓词强制。

type createReq struct {
	xaiNative              bool
	nonstandardVideoFields bool
	Model                  string         `json:"model" binding:"required"`
	Content                []any          `json:"content" binding:"required"`
	RawBody                map[string]any `json:"-"`
	// Params：model/content 之外的全部顶层参数，原样透传上游（薄透传纪律——Seedance 2.0 的
	// generate_audio/ratio/duration/watermark/resolution 等任务参数不做二次发明，真机验证 2026-07-05）。
	// 计费安全：任务按上游 usage 结算且 hold 上界按 duration/resolution 感知估算（EstimateOutputTokens），
	// 参数抬高成本会同步抬高预冻结，不会绕过资金闸。
	Params map[string]any `json:"-"`
}

// bindCreateReq：绑定 model/content 必填 + 收集其余顶层参数。gin 的 struct 绑定吃不到未知字段，
// 手动二次解析（body 已被 MaxBytesReader 限制）。
// 大小写语义（对抗 review CONFIRMED）：旧结构体绑定走 encoding/json 大小写不敏感匹配
// （{"Model":...} 曾被受理）——这里保持兼容：精确键优先，变体键回退；且**所有**大小写变体
// 从 Params 剔除（否则 "Model" 变体键随透传进上游体，first-wins 解析器会用它顶掉平台权威值）。
func bindCreateReq(c *gin.Context) (*createReq, error) {
	return bindVideoJSON(c, "", false)
}

func bindVideoJSON(c *gin.Context, modelHint string, strictModel bool) (*createReq, error) {
	all, err := readJSONBodyMap(c)
	if err != nil {
		return nil, err
	}
	if xaiAliasBody(c, all) {
		return &createReq{xaiNative: true, RawBody: all}, nil
	}
	rawCopy := maps.Clone(all)
	seenModel := false
	req := &createReq{}
	req.Model, _ = all["model"].(string)
	req.Content, _ = all["content"].([]any)
	for k, v := range all {
		if strings.EqualFold(k, "model") {
			if k != "model" || seenModel {
				req.nonstandardVideoFields = true
			}
			model, _ := v.(string)
			// 新动作允许单个旧拼写，不能把重复键或错误类型当成继承父模型。
			if strictModel && (seenModel || strings.TrimSpace(model) == "") {
				return nil, errMissingModelContent
			}
			seenModel = true
			if req.Model == "" {
				req.Model = model
			}
			delete(all, k)
			delete(rawCopy, k)
		} else if strings.EqualFold(k, "content") {
			req.nonstandardVideoFields = true
			if req.Content == nil {
				req.Content, _ = v.([]any)
			}
			delete(all, k)
		}
	}
	// 兼容 OpenAI 扁平风格（prompt + images/videos/audios/first_frame_image/last_frame_image/draft_task_id/files/links）
	fromFlat := false
	if len(req.Content) == 0 {
		if built := forward.BuildVolcengineContentArray(all); len(built) > 0 {
			req.Content = built
			fromFlat = true
		} else if _, hasFiles := all["files"]; hasFiles {
			req.Content = []any{map[string]any{"type": "text", "text": ""}}
			fromFlat = true
		} else if _, hasLinks := all["links"]; hasLinks {
			req.Content = []any{map[string]any{"type": "text", "text": ""}}
			fromFlat = true
		}
	}
	if req.Model == "" {
		req.Model = modelHint
	}
	if req.Model == "" || len(req.Content) == 0 {
		return nil, errMissingModelContent
	}
	if fromFlat {
		req.RawBody = rawCopy
	}
	if len(all) > 0 {
		req.Params = all
	}
	return req, nil
}

var errMissingModelContent = errors.New("task: model and content are required")

func (s *Service) HandleCreate(c *gin.Context) { s.handleVideo(c, "generate") }

func buildOpenAITaskMap(t *Task) map[string]any {
	if t == nil {
		return map[string]any{}
	}
	b, err := json.Marshal(t)
	if err != nil {
		return map[string]any{"id": t.TaskID, "status": t.Status}
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil || out == nil {
		return map[string]any{"id": t.TaskID, "status": t.Status}
	}
	if _, exists := out["task_id"]; !exists && t.TaskID != "" {
		out["task_id"] = t.TaskID
	}
	if _, exists := out["object"]; !exists {
		out["object"] = "video.generation"
	}
	if _, exists := out["created"]; !exists && !t.SubmittedAt.IsZero() {
		out["created"] = t.SubmittedAt.Unix()
	}
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	if meta.SafetyIdentifier != "" {
		out["safety_identifier"] = meta.SafetyIdentifier
	}
	if t.WorkflowVersion == 2 {
		if t.hideArtifacts {
			delete(out, "artifacts")
		}
		view := taskToOfficialView(t)
		view.WriteDuration(out)
		if len(view.Results) > 0 {
			list := make([]map[string]any, 0, len(view.Results))
			for _, a := range view.Results {
				list = append(list, map[string]any{"url": a.URL})
			}
			out["data"] = list
		}
	}
	if url := t.publicResultURL(meta); url != "" {
		out["result_url"] = url
		if _, exists := out["data"]; !exists {
			out["data"] = []map[string]any{{"url": url}}
		}
	}
	if t.ActualTokens > 0 {
		if _, exists := out["usage"]; !exists {
			out["usage"] = map[string]any{
				"prompt_tokens":     int64(0),
				"completion_tokens": t.ActualTokens,
				"total_tokens":      t.ActualTokens,
			}
		}
	}
	return out
}

func writeOpenAITask(c *gin.Context, statusCode int, t *Task) {
	if t == nil {
		c.JSON(statusCode, gin.H{})
		return
	}
	c.JSON(statusCode, buildOpenAITaskMap(t))
}

func (s *Service) HandleGet(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	// IP 白名单对读取同样生效（对抗 review）：响应含 result_url/费用等租户数据，
	// 受 allow_ips 限制的 Key 泄露后不得从白名单外读取。模型白名单/quota 与读取无关，不检。
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getForKey(c.Request.Context(), key, c.Param("id"), true)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	if hostedVideoLookup(c, t) {
		s.writeHostedVideo(c, t)
		return
	}
	if relay.VendorFamily(c.Request.Context()) == "xai" || c.GetBool(xaiAlias) && t.Provider == xaiProvider {
		xaiTaskView(c, t)
		return
	}
	writeOpenAITask(c, http.StatusOK, t)
}

// HandleCancel handles DELETE /v1/video/generations/:id to cancel queued or running tasks.
func (s *Service) HandleCancel(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getForKey(c.Request.Context(), key, c.Param("id"), false)
	if err == nil {
		t, err = s.CancelTask(c.Request.Context(), key.OrgID, t.TaskID, false)
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			taskErr(c, http.StatusNotFound, "task not found")
			return
		}
		if errors.Is(err, ErrTaskNotCancellable) {
			taskErr(c, http.StatusConflict, "task cannot be cancelled in current state")
			return
		}
		denyUnavailable(c)
		return
	}
	if hostedVideoLookup(c, t) {
		s.writeHostedVideo(c, t)
		return
	}
	writeOpenAITask(c, http.StatusOK, t)
}

// HandleContent：GET /v1/video/generations/:id/content —— 产物代理下发（§3.8 批次 4）。
// sora 的产物是上游二进制流、veo 的产物 URI 带渠道 key（直接吐给用户=泄露凭证），
// 平台用任务钉住的渠道凭证实时取流转发。鉴权/org 隔离与 HandleGet 同款；产物下发不额外计费。
func (s *Service) HandleContent(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, http.StatusForbidden, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getForKey(c.Request.Context(), key, c.Param("id"), true) // org 隔离谓词（红线 6）
	if err != nil {
		taskLookupError(c, err)
		return
	}
	if t.Status != StatusSucceeded {
		taskErr(c, http.StatusNotFound, "no content for this task")
		return
	}
	if t.WorkflowVersion == 2 {
		s.serveArtifact(c, t, 1)
		return
	}
	// SSRF 守卫（对抗 review CONFIRMED HIGH）：产物 URI 可能是上游返回的不可信绝对 URL——
	// 媒体客户端跨 origin 后每跳重建空头；绝不用 API s.Client。metadata 恒拦。
	private := relay.AllowPrivateFromDB(s.DB)

	// 直链产物（seedance/hailuo/wan 等：ResultRef 空、ResultURL 是上游签名直链）——
	// 服务端代理取流 + 修正 Content-Type。修复 Playground 黑屏：TOS/对象存储签名 URL 常返
	// application/octet-stream，浏览器 <video> 认不出拒播；跨域直链前端又 fetch 不到（CORS）。
	// 同源代理统一绕开混合内容/CORS/Content-Type 三坑。
	if t.ResultRef == "" {
		if !strings.HasPrefix(t.ResultURL, "http://") && !strings.HasPrefix(t.ResultURL, "https://") {
			taskErr(c, http.StatusNotFound, "no content for this task")
			return
		}
		if !s.acceptsNativeTask(c.Request.Context(), t.OrgID, t.APIKeyID, t.TaskID) {
			taskErr(c, http.StatusNotFound, "no content for this task")
			return
		}
		if expectedKind(t) == "video" && conditionalDownload(c.Request) {
			client := legacyDownloadClient(c, private)
			if client == nil {
				return
			}
			defer client.CloseIdleConnections()
			guarded, err := s.downloadClient(c.Request.Context(), t, client)
			if downloadLimited(c, err) {
				return
			}
			req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, t.ResultURL, nil)
			if err != nil {
				taskErr(c, 502, "content fetch failed")
				return
			}
			s.legacyVideoResponse(c, t, guarded, private, req)
			return
		}
		s.proxyDirectContent(c, t, relay.NewGuardedMediaClient(2*time.Minute, private))
		return
	}

	ch := &relay.Channel{}
	if err := s.DB.First(ch, t.ChannelID).Error; err != nil {
		taskErr(c, http.StatusBadGateway, "channel unavailable")
		return
	}
	if t.ChannelConfigID != 0 {
		relay.HydrateChannelConfig(s.DB, ch, t.ChannelConfigID)
	}
	if !taskTargetMatches(t, ch) {
		taskErr(c, http.StatusBadGateway, "task target unavailable")
		return
	}
	ch = ch.ForTaskContinuation(t.Model, t.UpstreamModel)
	ad, err := s.taskAdaptor(c.Request.Context(), ch, nil, t.OrgID, t.APIKeyID, t.Model, t.TaskID, t)
	if err != nil {
		taskErr(c, http.StatusBadGateway, "provider unavailable")
		return
	}
	streamer, ok := ad.(ContentStreamer)
	if !ok {
		taskErr(c, http.StatusNotFound, "no proxied content for this task")
		return
	}
	ctx := c.Request.Context()
	id, credential, enc, err := s.taskCredential(ctx, t, ch)
	if err == nil {
		ctx, err = s.authorizeVeo(ctx, ad, id, credential)
	}
	if err != nil || s.validateDispatchCredential(ctx, ch, t.OrgID, id, t.Model, enc) != nil {
		taskErr(c, 502, "channel credential unavailable")
		return
	}
	requester, ok := ad.(ContentRequester)
	conditional := ok && expectedKind(t) == "video" && conditionalDownload(c.Request)
	var client *http.Client
	if conditional {
		client = legacyDownloadClient(c, private)
		if client == nil {
			return
		}
	} else {
		client = relay.NewGuardedMediaClient(2*time.Minute, private)
	}
	defer client.CloseIdleConnections()
	guarded, err := s.resultClient(ctx, t, ad, client, ch, id, t.Model, enc)
	if downloadLimited(c, err) {
		return
	}
	if conditional {
		req, err := requester.ContentRequest(ctx, ch, credential, t.ResultRef)
		if err != nil {
			taskErr(c, 502, "content fetch failed")
			return
		}
		s.legacyVideoResponse(c, t, guarded, private, req)
		return
	}
	rc, contentType, err := streamer.StreamResult(ctx, guarded, ch, credential, t.ResultRef)
	if err != nil {
		if downloadLimited(c, err) {
			return
		}
		// err 不进日志（veo URI 带渠道 key，*url.Error 会回显完整 URL——红线 7，对抗 review CONFIRMED）
		s.Log.Warn("task content stream failed", "task", t.TaskID)
		taskErr(c, http.StatusBadGateway, "content fetch failed, retry later")
		return
	}
	defer rc.Close()
	upstream := &http.Response{StatusCode: 200, Body: rc, ContentLength: -1, Header: http.Header{"Content-Type": {contentType}}}
	ct, src, err := checkedArtifactStream(upstream, expectedKind(t), c.Request.Method == http.MethodHead)
	if err != nil {
		taskErr(c, 502, "invalid artifact response")
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Type", ct)
	c.Header("Cache-Control", "private, max-age=3600") // 产物含租户数据：private（对标 New API 的 public 有意收紧）
	c.Status(http.StatusOK)
	if _, err := io.Copy(c.Writer, src); err != nil {
		c.Abort()
		s.Log.Warn("task content stream interrupted", "task", t.TaskID)
	}
}

// proxyDirectContent：直链产物（ResultRef 空、ResultURL 是上游签名直链）的同源代理下发。
// 服务端 GET 直链（守卫客户端，SSRF-safe）→ 转发字节，Content-Type 修正为 video/mp4（对象存储
// 常返 octet-stream，浏览器 <video> 拒播的根因）。err 不回显（直链带签名，红线 7）。
func (s *Service) proxyDirectContent(c *gin.Context, t *Task, guarded *http.Client) {
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, t.ResultURL, nil)
	if err != nil {
		taskErr(c, http.StatusBadGateway, "content fetch failed")
		return
	}
	guarded, err = s.downloadClient(c.Request.Context(), t, guarded)
	if downloadLimited(c, err) {
		return
	}
	resp, err := guarded.Do(req)
	if err != nil {
		if downloadLimited(c, err) {
			return
		}
		// 错误分类进日志（红线 7：绝不记 err 本身/URL——直链含签名；只记语义类别）。
		// 常见根因：海外部署拉国内对象存储超时（timeout）、拨号守卫拒绝或 DNS 失败（unreachable）。
		reason := "unreachable"
		if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
			reason = "timeout"
		}
		s.Log.Warn("task direct content fetch failed", "task", t.TaskID, "reason", reason)
		taskErr(c, http.StatusBadGateway, "content fetch failed, retry later")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 上游状态码进日志 + 提示（纯数字，红线 7 安全）：403/404 多为签名 URL 过期，5xx 为上游抖动。
		s.Log.Warn("task direct content upstream non-2xx", "task", t.TaskID, "status", resp.StatusCode)
		taskErr(c, http.StatusBadGateway, fmt.Sprintf("content unavailable (upstream returned %d; signed URL may have expired)", resp.StatusCode))
		return
	}
	kind := expectedKind(t)
	if !boundedCreativeContent(c, t, kind, resp) {
		return
	}
	ct, src, err := checkedArtifactStream(resp, kind, c.Request.Method == http.MethodHead)
	if err != nil {
		taskErr(c, 502, "invalid artifact response")
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Type", ct)
	c.Header("Cache-Control", "private, max-age=3600")
	c.Status(http.StatusOK)
	if _, err := io.Copy(c.Writer, src); err != nil {
		c.Abort()
		s.Log.Warn("task direct content stream interrupted", "task", t.TaskID)
	}
}

func (s *Service) authRawKey(c *gin.Context, raw string) (*identity.APIKey, bool) {
	if c != nil && c.Request != nil {
		if k, ok := identity.PreVerifiedAPIKeyFromContext(c.Request.Context()); ok && k != nil {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), readerKey{}, k))
			return k, true
		}
	}
	if raw == "" {
		taskErr(c, http.StatusUnauthorized, "missing api key")
		return nil, false
	}
	key, err := identity.VerifyKey(s.DB.WithContext(c.Request.Context()), raw, s.Now())
	if err != nil {
		if errors.Is(err, identity.ErrKeyInvalid) || errors.Is(err, identity.ErrKeyRevoked) || errors.Is(err, identity.ErrKeyExpired) || errors.Is(err, identity.ErrNotActiveMember) {
			taskErr(c, 401, "invalid api key")
		} else {
			denyUnavailable(c)
		}
		return nil, false
	}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), readerKey{}, key))
	return key, true
}

func (s *Service) authKey(c *gin.Context) (*identity.APIKey, bool) {
	return s.authRawKey(c, relay.ExtractAPIKey(c))
}

func taskErr(c *gin.Context, code int, msg string) {
	if c.Request.URL.Path == "/v1/responses" || strings.HasPrefix(c.Request.URL.Path, "/v1/responses/"+mediaResponsePrefix) {
		relay.MediaResponseError(c, code, msg)
		return
	}
	switch relay.VendorFamily(c.Request.Context()) {
	case "google", "vertex-ai":
		relay.GoogleVideoError(c, code, msg)
		return
	}
	c.AbortWithStatusJSON(code, gin.H{"error": gin.H{"message": msg, "type": "laiai_task_error"}})
}
