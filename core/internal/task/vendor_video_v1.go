package task

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// Exclude callbacks, upstream identifiers and fields for different versions.
// Unknown generation controls are rejected before any reservation or upload.
func validateVendorFields(raw map[string]any, fields string) error {
	allowed := strings.Fields(fields)
	for _, k := range slices.Sorted(maps.Keys(raw)) {
		if !slices.Contains(allowed, k) {
			return unsupportedField(k)
		}
	}
	return nil
}

func vendorV1Input(path string, raw map[string]any) (SubmitInput, error) {
	var in SubmitInput
	fields := "model prompt duration "
	switch path {
	case "/v1/video_generation":
		fields += "resolution first_frame_image last_frame_image subject_reference prompt_optimizer fast_pretreatment watermark_enable aigc_watermark"
	case "/v1/videos/text2video", "/v1/videos/image2video":
		fields += "model_name negative_prompt cfg_scale mode aspect_ratio camera_control sound"
		if path == "/v1/videos/image2video" {
			fields += " image image_tail"
		}
	default:
		return in, errUnsupportedAction
	}
	if err := validateVendorFields(raw, fields); err != nil {
		return in, err
	}
	for _, field := range []string{"model", "model_name", "prompt", "image", "image_tail", "first_frame_image", "last_frame_image", "mode", "resolution", "negative_prompt", "aspect_ratio"} {
		if v, ok := raw[field]; ok {
			if text, ok := v.(string); !ok || strings.TrimSpace(text) == "" {
				return in, unsupportedField(field)
			}
		}
	}
	model := strField(raw, "model")
	if name := strField(raw, "model_name"); name != "" {
		if model != "" && model != name {
			return in, unsupportedField("model")
		}
		model = name
	}
	if model == "" {
		return in, unsupportedField("model")
	}
	if path == "/v1/video_generation" {
		for _, k := range []string{"prompt_optimizer", "fast_pretreatment", "watermark_enable", "aigc_watermark"} {
			if v, present := raw[k]; present {
				if _, ok := v.(bool); !ok {
					return in, unsupportedField(k)
				}
			}
		}
		if refs, present := raw["subject_reference"]; present {
			list, ok := refs.([]any)
			if !ok || len(list) != 1 || raw["first_frame_image"] != nil {
				return in, unsupportedField("subject_reference")
			}
			ref, ok := list[0].(map[string]any)
			if !ok || len(ref) != 2 || ref["type"] != "character" {
				return in, unsupportedField("subject_reference")
			}
			items, ok := ref["image"].([]any)
			if !ok || len(items) == 0 {
				return in, unsupportedField("subject_reference.image")
			}
			for _, u := range items {
				if s, ok := u.(string); !ok || strings.TrimSpace(s) == "" {
					return in, unsupportedField("subject_reference.image")
				}
			}
		}
		if raw["prompt"] == nil && raw["first_frame_image"] == nil && raw["subject_reference"] == nil {
			return in, unsupportedField("prompt")
		}
		if raw["last_frame_image"] != nil && raw["first_frame_image"] == nil {
			return in, unsupportedField("last_frame_image")
		}
		if d, ok := raw["duration"]; ok && d != float64(6) && d != float64(10) {
			return in, unsupportedField("duration")
		}
		if r := strField(raw, "resolution"); r != "" && !slices.Contains([]string{"512P", "720P", "768P", "1080P"}, r) {
			return in, unsupportedField("resolution")
		}
		if raw["duration"] == float64(10) && (raw["resolution"] == "1080P" || raw["resolution"] == "720P") {
			return in, unsupportedField("duration")
		}
	} else {
		if path == "/v1/videos/text2video" && raw["prompt"] == nil {
			return in, unsupportedField("prompt")
		}
		if path == "/v1/videos/image2video" && raw["image"] == nil {
			return in, unsupportedField("image")
		}
		if d, ok := raw["duration"]; ok && d != "5" && d != "10" && d != float64(5) && d != float64(10) {
			return in, unsupportedField("duration")
		}
		if mode := strField(raw, "mode"); mode != "" && mode != "std" && mode != "pro" {
			return in, unsupportedField("mode")
		}
		if x, ok := raw["cfg_scale"]; ok {
			if n, ok := x.(float64); !ok || n < 0 || n > 1 {
				return in, unsupportedField("cfg_scale")
			}
		}
		if x, ok := raw["camera_control"]; ok {
			if _, ok := x.(map[string]any); !ok {
				return in, unsupportedField("camera_control")
			}
		}
		if sound, ok := raw["sound"]; ok && sound != "off" {
			return in, unsupportedField("sound")
		}
	}
	params := maps.Clone(raw)
	delete(params, "model")
	delete(params, "model_name")
	return SubmitInput{Model: model, RawBody: raw, Params: params}, nil
}

// Resolve pricing-sensitive defaults only after the physical model is known.
// Keep the raw body intact for idempotency and any subsequent candidate.
func planHailuoV1(in *SubmitInput, model string) error {
	p := maps.Clone(in.Params)
	if p == nil {
		p = map[string]any{}
	}
	if p["duration"] == nil {
		p["duration"] = float64(6)
	}
	if p["resolution"] == nil {
		p["resolution"] = "768P"
	}
	switch strings.ToLower(model) {
	case "minimax-hailuo-2.3", "minimax-hailuo-2.3-fast", "minimax-hailuo-02":
		if strings.HasSuffix(strings.ToLower(model), "-fast") && p["first_frame_image"] == nil {
			return unsupportedField("first_frame_image")
		}
		if p["last_frame_image"] != nil && !strings.EqualFold(model, "minimax-hailuo-02") {
			return unsupportedField("last_frame_image")
		}
		if r := p["resolution"]; r != "768P" && r != "1080P" && !(r == "512P" && strings.EqualFold(model, "minimax-hailuo-02") && p["first_frame_image"] != nil && p["last_frame_image"] == nil) {
			return unsupportedField("resolution")
		}
	case "t2v-01", "t2v-01-director", "i2v-01", "i2v-01-director", "s2v-01":
		if in.RawBody["resolution"] != nil && p["resolution"] != "720P" {
			return unsupportedField("resolution")
		}
		if p["duration"] != float64(6) {
			return unsupportedField("duration")
		}
		p["resolution"] = "720P"
	}
	in.Params = p
	return nil
}

func (s *Service) HandleVideoV1Create(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	raw, err := readJSONBodyMap(c)
	if err != nil {
		nativeBodyError(c, err)
		return
	}
	in, err := vendorV1Input(c.Request.URL.Path, raw)
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	if !s.gateVideoCreate(c, key, in.Model) {
		return
	}
	t, err := s.submitHTTP(c, key, in)
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	var body gin.H
	if relay.VendorFamily(c.Request.Context()) == "hailuo" {
		body = gin.H{"task_id": t.TaskID, "base_resp": hailuoOK()}
	} else {
		body = klingV1View(t)
	}
	writeVendorReceipt(c, t, body)
}

func hailuoOK() gin.H { return gin.H{"status_code": 0, "status_msg": "success"} }

func (s *Service) vendorReader(c *gin.Context) (*identity.APIKey, bool) {
	key, ok := s.authKey(c)
	if !ok {
		return nil, false
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, 403, "this api key is not allowed from your ip address")
		return nil, false
	}
	return key, true
}

func (s *Service) HandleVideoV1Get(c *gin.Context) {
	key, ok := s.vendorReader(c)
	if !ok {
		return
	}
	file := c.Request.URL.Path == "/v1/files/retrieve"
	param := "task_id"
	if file {
		param = "file_id"
	}
	id := c.Param("id")
	if values, present := c.GetQueryArray(param); present {
		if len(values) != 1 || id != "" && id != values[0] {
			taskErr(c, 400, "ambiguous identifier")
			return
		}
		id = values[0]
	}
	if id == "" {
		taskErr(c, 400, "missing identifier")
		return
	}
	t, err := s.getForKey(c.Request.Context(), key, id, true)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	if relay.VendorFamily(c.Request.Context()) == "kling" {
		action := parseTaskRequestMeta(t.RequestMetaJSON).ProtocolAction
		if action == "" {
			action, _ = klingDecodeTaskID(t.UpstreamTaskID)
		}
		if !strings.HasPrefix(c.Request.URL.Path, "/v1/videos/"+action+"/") {
			taskErr(c, 404, "task not found")
			return
		}
		c.JSON(200, klingV1View(t))
		return
	}
	if file {
		if t.Status != StatusSucceeded || t.ResultURL == "" {
			taskErr(c, 404, "file not found")
			return
		}
		f := gin.H{"file_id": t.TaskID, "filename": t.TaskID + ".mp4", "purpose": "video_generation", "download_url": t.ResultURL}
		if t.FinishedAt != nil {
			f["created_at"] = t.FinishedAt.Unix()
		}
		c.JSON(200, gin.H{"file": f, "base_resp": hailuoOK()})
		return
	}
	out := gin.H{"task_id": t.TaskID, "base_resp": hailuoOK(), "status": "Queueing"}
	switch t.Status {
	case StatusSucceeded:
		out["status"] = "Success"
		if t.ResultURL != "" {
			out["file_id"] = t.TaskID
		}
	case StatusRunning:
		out["status"] = "Processing"
	case StatusFailed, StatusCancelled:
		out["status"] = "Fail"
	}
	c.JSON(200, out)
}

func klingV1View(t *Task) gin.H {
	data := gin.H{"task_id": t.TaskID, "task_status": "submitted", "task_status_msg": ""}
	switch t.Status {
	case StatusRunning:
		data["task_status"] = "processing"
	case StatusFailed, StatusCancelled:
		data["task_status"] = "failed"
	case StatusSucceeded:
		data["task_status"] = "succeed"
		view := taskToOfficialView(t)
		videos := []gin.H{}
		for i, r := range view.Results {
			item := gin.H{"id": fmt.Sprintf("%s-%d", t.TaskID, i+1), "url": r.URL}
			if r.DurationMS > 0 {
				item["duration"] = fmt.Sprintf("%g", float64(r.DurationMS)/1000)
			}
			videos = append(videos, item)
		}
		if len(videos) == 0 && t.ResultURL != "" {
			videos = append(videos, gin.H{"id": t.TaskID, "url": t.ResultURL})
		}
		data["task_result"] = gin.H{"videos": videos}
	}
	if !t.SubmittedAt.IsZero() {
		data["created_at"] = t.SubmittedAt.UnixMilli()
	}
	if t.FinishedAt != nil {
		data["updated_at"] = t.FinishedAt.UnixMilli()
	}
	return gin.H{"code": 0, "message": "success", "request_id": t.TaskID, "data": data}
}

// HTTP status alone is not an acknowledgement. A structured, unambiguous
// input rejection is terminal. Otherwise retain the existing confirmation
// workflow and do not make a second POST.
func videoV1ParameterError(resp *http.Response, raw []byte) error {
	if resp.Request == nil || relay.VendorFamily(resp.Request.Context()) == "" ||
		(resp.StatusCode != 400 && resp.StatusCode != 422) {
		return nil
	}
	obj, err := decodeTaskObject(raw)
	if err != nil {
		return nil
	}
	if id, ok := receiptTaskID(obj, ""); !ok || id != "" {
		return nil
	}
	var message string
	switch {
	case len(obj) == 1 && obj["error"] != nil:
		e, _ := obj["error"].(map[string]any)
		if e["task_id"] != nil || e["id"] != nil {
			return nil
		}
		message = strField(e, "message")
	case obj["base_resp"] != nil:
		e, _ := obj["base_resp"].(map[string]any)
		if code, ok := e["status_code"].(float64); ok && code != 0 {
			message = strField(e, "status_msg")
		}
	default:
		if code, ok := obj["code"].(float64); ok && code != 0 {
			message = strField(obj, "message")
		}
	}
	if !submitErrorIsClientFault(message) {
		return nil
	}
	return &UpstreamRejectedError{StatusCode: resp.StatusCode, Message: "invalid video parameters"}
}

func (t *Task) pendingReceipt() bool {
	switch t.Phase {
	case phaseConfirming, phaseReserved, phaseDispatching, phaseCancelPending:
		return true
	default:
		return false
	}
}

func writeVendorReceipt(c *gin.Context, t *Task, body gin.H) {
	if t.pendingReceipt() && relay.VendorFamily(c.Request.Context()) != "" {
		body["phase"], body["reason_code"] = t.Phase, t.ReasonCode
		c.Header("Retry-After", "5")
		c.JSON(http.StatusAccepted, body)
		return
	}
	c.JSON(http.StatusOK, body)
}
