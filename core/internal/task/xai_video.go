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
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
)

const (
	xaiProvider = "xai_video"
	xaiVersion  = "xai-v1"
	xaiAlias    = "laiai.task.xai.video"
)

type xaiVideoTask struct{}

var _ Adaptor = xaiVideoTask{}

func xaiModel(name string) bool {
	switch name {
	case "grok-imagine-video", "grok-imagine-video-1.5", "grok-imagine-video-1.5-lite":
		return true
	}
	return false
}

// XAIVideoAliases marks only the shared JSON routes selected by the server.
// The ordinary handler still authenticates, decodes and charges admission once.
func XAIVideoAliases(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) { c.Set(xaiAlias, true); next(c) }
}

func xaiAliasBody(c *gin.Context, body map[string]any) bool {
	if !c.GetBool(xaiAlias) {
		return false
	}
	if c.GetHeader("X-LAIAI-Video-Protocol") == "xai" {
		return true
	}
	return xaiModel(strField(body, "model")) && body["content"] == nil
}

func (s *Service) HandleXAICreate(c *gin.Context) {
	key, ok := s.vendorReader(c)
	if !ok {
		return
	}
	obj, err := readJSONBodyMap(c)
	if err != nil {
		nativeBodyError(c, err)
		return
	}
	s.submitXAI(c, key, obj)
}

func (s *Service) submitXAI(c *gin.Context, key *identity.APIKey, obj map[string]any) {
	c.Request = c.Request.WithContext(relay.WithVendorIngress(c.Request.Context(), "xai", xaiProvider))
	in, err := xaiInput(c.Request.URL.Path, obj)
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
	writeVendorReceipt(c, t, gin.H{"request_id": t.TaskID})
}

func xaiTaskView(c *gin.Context, t *Task) {
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	switch t.Status {
	case StatusSucceeded:
		if t.ResultURL == "" {
			taskErr(c, 503, "video temporarily unavailable")
			return
		}
		video := gin.H{"url": t.ResultURL, "respect_moderation": true}
		if meta.DurationSource == "provider" && meta.Duration > 0 {
			video["duration"] = meta.Duration
		}
		if meta.Resolution != "" {
			video["resolution"] = meta.Resolution
		}
		c.JSON(200, gin.H{"status": "done", "model": t.Model, "video": video})
	case StatusFailed, StatusCancelled:
		code := "generation_failed"
		switch t.ReasonCode {
		case "video_expired":
			c.JSON(200, gin.H{"status": "expired"})
			return
		case "video_filtered":
			code = "content_filtered"
		case "submit_rejected":
			code = "invalid_argument"
		}
		c.JSON(200, gin.H{"status": "failed", "error": gin.H{"code": code, "message": "video unavailable"}})
	default:
		c.Header("Retry-After", "3")
		c.JSON(http.StatusAccepted, gin.H{"status": "pending", "progress": max(0, min(99, t.Progress))})
	}
}

func xaiSeconds(v any, minSeconds, maxSeconds int) (int, bool) {
	var n int
	switch value := v.(type) {
	case string:
		parsed, err := strconv.Atoi(value)
		if err != nil || strconv.Itoa(parsed) != value {
			return 0, false
		}
		n = parsed
	case float64:
		if value < 1 || value > float64(maxSeconds) || float64(int(value)) != value {
			return 0, false
		}
		n = int(value)
	default:
		return 0, false
	}
	return n, n >= minSeconds && n <= maxSeconds
}

func xaiInput(path string, obj map[string]any) (SubmitInput, error) {
	var in SubmitInput
	allowed := "model prompt user "
	switch path {
	case "/v1/videos/generations":
		in.Action = "generate"
		allowed += "duration seconds resolution aspect_ratio image last_frame keyframes reference_images reference_audios"
	case "/v1/videos/edits":
		in.Action = "edit"
		allowed += "video"
	case "/v1/videos/extensions":
		in.Action = "extend"
		allowed += "video duration"
	default:
		return in, errUnsupportedAction
	}
	if err := validateVendorFields(obj, allowed); err != nil {
		return in, err
	}
	in.Model = strField(obj, "model")
	if in.Model == "" || len(in.Model) > 255 {
		return in, unsupportedField("model")
	}
	for _, k := range []string{"prompt", "user"} {
		if _, ok := obj[k]; ok && strField(obj, k) == "" {
			return in, unsupportedField(k)
		}
	}
	body := maps.Clone(obj)
	delete(body, "model")
	if in.Action != "edit" {
		low, high, d := 1, 15, 8
		if in.Action == "extend" {
			low, high, d = 2, 10, 6
		}
		v, ok := body["duration"]
		if s, present := body["seconds"]; present {
			if ok {
				return in, unsupportedField("seconds")
			}
			v, ok = s, true
			delete(body, "seconds")
		}
		if ok {
			var valid bool
			d, valid = xaiSeconds(v, low, high)
			if !valid {
				return in, unsupportedField("duration")
			}
		}
		body["duration"] = float64(d)
	}
	if in.Action == "generate" {
		if _, ok := body["resolution"]; !ok {
			body["resolution"] = "480p"
		}
		if !slices.Contains([]string{"480p", "720p", "1080p"}, strField(body, "resolution")) {
			return in, unsupportedField("resolution")
		}
		if _, ok := body["aspect_ratio"]; ok && !slices.Contains([]string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3", "21:9", "5:2"}, strField(body, "aspect_ratio")) {
			return in, unsupportedField("aspect_ratio")
		}
	}
	reference, err := xaiReferences(in.Action, body)
	if err != nil {
		return in, err
	}
	if strField(obj, "prompt") == "" && reference != "image" {
		return in, unsupportedField("prompt")
	}
	in.Params = maps.Clone(body)
	in.RawBody = body
	return in, nil
}

func xaiSource(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 1 {
		return false
	}
	raw := strField(m, "url")
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && raw == m["url"]
}

func xaiReferences(action string, body map[string]any) (string, error) {
	if action != "generate" {
		if !xaiSource(body["video"]) {
			return "", unsupportedField("video")
		}
		return "url", nil
	}
	ref := "none"
	for _, k := range []string{"image", "last_frame"} {
		if v, ok := body[k]; ok {
			if !xaiSource(v) {
				return "", unsupportedField(k)
			}
			ref = "image"
		}
	}
	if v, present := body["keyframes"]; present {
		frames, ok := v.([]any)
		if !ok || len(frames) == 0 || len(frames) > 4 {
			return "", unsupportedField("keyframes")
		}
		stop, _ := body["duration"].(float64)
		last := float64(0)
		for _, f := range frames {
			frame, _ := f.(map[string]any)
			timestamp, ok := frame["timestamp_s"].(float64)
			if !ok || len(frame) != 2 || timestamp <= last || timestamp >= stop || !xaiSource(frame["image"]) {
				return "", unsupportedField("keyframes")
			}
			last = timestamp
		}
		ref = "image"
	}
	if v, present := body["reference_images"]; present {
		images, ok := v.([]any)
		if !ok || len(images) == 0 || len(images) > 14 || body["resolution"] == "1080p" {
			return "", unsupportedField("reference_images")
		}
		for _, item := range images {
			if !xaiSource(item) {
				return "", unsupportedField("reference_images")
			}
		}
		ref = "references"
	}
	if v, present := body["reference_audios"]; present {
		voices, ok := v.([]any)
		if !ok || len(voices) == 0 || len(voices) > 3 || body["resolution"] == "1080p" {
			return "", unsupportedField("reference_audios")
		}
		for _, voice := range voices {
			m, _ := voice.(map[string]any)
			if len(m) != 1 || !presetVoice(strField(m, "voice_id")) {
				return "", unsupportedField("reference_audios.voice_id")
			}
		}
		ref = "references"
	}
	return ref, nil
}

// Permit documented provider presets only. Voice IDs of other accounts and
// customer uploads are not portable between channel credentials.
func presetVoice(id string) bool {
	switch strings.ToLower(id) {
	case "ara", "eve", "leo", "rex", "sal", "carina", "zagan", "helix", "orion", "luna", "iris", "altair", "zenith", "perseus", "helios",
		"lux", "kepler", "rigel", "cosmo", "celeste", "ursa", "sirius", "lumen", "castor", "naksh", "atlas", "aurora", "liora":
		return true
	}
	return false
}

func planXAI(ctx context.Context, p mediaPolicy, in *SubmitInput, ch *relay.Channel, model string) error {
	if relay.VendorFamily(ctx) != "xai" || ch.Provider != xaiProvider || !in.versioned || !p.enabled(in.OrgID, in.Model) ||
		!xaiModel(model) || in.ParentID != "" || len(in.parts) > 0 || slices.Contains(p.DisabledAdapters, ch.Provider+"/"+in.Action+"/"+xaiVersion) {
		return errUnsupportedAction
	}
	if model != "grok-imagine-video" && in.Action != "generate" || model == "grok-imagine-video" && in.RawBody["resolution"] == "1080p" {
		return errUnsupportedAction
	}
	ref, err := xaiReferences(in.Action, in.RawBody)
	if err != nil {
		return err
	}
	if model != "grok-imagine-video-1.5" {
		for _, field := range []string{"keyframes", "last_frame", "reference_audios"} {
			if in.RawBody[field] != nil {
				return unsupportedField(field)
			}
		}
		if ref == "references" {
			if model != "grok-imagine-video" || in.RawBody["image"] != nil {
				return unsupportedField("reference_images")
			}
			images, _ := in.RawBody["reference_images"].([]any)
			if len(images) > 7 {
				return unsupportedField("reference_images")
			}
			if n, _ := in.RawBody["duration"].(float64); n > 10 {
				return unsupportedField("duration")
			}
		}
	}
	found := false
	for _, cap := range p.Capabilities {
		if cap.Provider != ch.Provider || cap.ChannelID != ch.ID || cap.ChannelConfigID == nil || *cap.ChannelConfigID != ch.SelectedConfigID || cap.Model != model || cap.Version != xaiVersion || cap.Action != in.Action || cap.Input != "json" || cap.Output != "json" || cap.Reference != ref {
			continue
		}
		if found {
			return errUnavailable
		}
		found = true
	}
	if !found {
		return errUnsupportedAction
	}
	in.protocol = nativeProtocol{Version: xaiVersion, Action: in.Action, Native: true}
	return nil
}

// Existing fixed per-call quotes are required. Do not invent an equivalence
// between seconds, provider currency ticks and model tokens.
func (xaiVideoTask) EstimateOutputTokens(string, []any, map[string]any) int64 { return 0 }
func (xaiVideoTask) DisableCreateReplay() bool                                { return true }

func xaiRequest(ctx context.Context, ch *relay.Channel, key, method, suffix string, body io.Reader) (*http.Request, error) {
	if strings.TrimSpace(key) == "" || strings.ContainsAny(key, " \r\n\t") {
		return nil, errPinnedCredential
	}
	base := strings.TrimSuffix(strings.TrimRight(ch.BaseURL, "/"), "/v1")
	req, err := http.NewRequestWithContext(ctx, method, base+"/v1/videos/"+suffix, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (xaiVideoTask) SubmitRequest(ctx context.Context, ch *relay.Channel, key string, in SubmitInput) (*http.Request, error) {
	if in.protocol.Version != xaiVersion || in.protocol.Action != in.Action || !in.protocol.Native {
		return nil, errUnsupportedAction
	}
	var path string
	switch in.Action {
	case "generate":
		path = "generations"
	case "edit":
		path = "edits"
	case "extend":
		path = "extensions"
	default:
		return nil, errUnsupportedAction
	}
	payload := maps.Clone(in.RawBody)
	payload["model"] = in.wireModel(ch)
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return xaiRequest(ctx, ch, key, "POST", path, bytes.NewReader(b))
}

var xaiID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

func (xaiVideoTask) ParseSubmit(resp *http.Response) (string, error) {
	raw, err := readCreateReceipt(resp)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode == 400 || resp.StatusCode == 422 {
			obj, e := decodeTaskObject(raw)
			rejection, _ := obj["error"].(map[string]any)
			if id, ok := receiptTaskID(obj, ""); e == nil && ok && id == "" && obj["request_id"] == nil && len(obj) == 1 && (rejection["code"] == "invalid_argument" || submitErrorIsClientFault(strField(rejection, "message"))) {
				return "", &UpstreamRejectedError{StatusCode: resp.StatusCode, Message: "invalid video parameters"}
			}
		}
		return "", fmt.Errorf("video submit status %d", resp.StatusCode)
	}
	m, err := decodeTaskObject(raw)
	id, _ := m["request_id"].(string)
	if err != nil || !xaiID.MatchString(id) || m["error"] != nil || !xaiIdentity(m, id) {
		return "", ErrMissingUpstreamTaskID
	}
	return id, nil
}

func xaiIdentity(b map[string]any, id string) bool {
	for name, value := range b {
		lower := strings.ToLower(name)
		if lower == "request_id" || lower == "id" || lower == "task_id" {
			if name != lower || value != id {
				return false
			}
		}
	}
	return true
}

func (xaiVideoTask) QueryRequest(ctx context.Context, ch *relay.Channel, key, remote string) (*http.Request, error) {
	if !xaiID.MatchString(remote) {
		return nil, errRemoteConflict
	}
	return xaiRequest(ctx, ch, key, "GET", remote, nil)
}
func (a xaiVideoTask) ParseQuery(resp *http.Response) (QueryResult, error) {
	return a.ParseQueryFor(resp, "")
}

func (xaiVideoTask) ParseQueryFor(resp *http.Response, remote string) (QueryResult, error) {
	var r QueryResult
	raw, err := readQueryReceipt(resp, remote)
	if err != nil {
		return r, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return r, fmt.Errorf("video query status %d", resp.StatusCode)
	}
	b, err := decodeTaskObject(raw)
	if err != nil || remote != "" && !xaiIdentity(b, remote) {
		return r, errRemoteConflict
	}
	// Preserve integer accounting evidence exactly, including JSON numbers
	// larger than a float64 can represent. No other vendor text is retained.
	var costs struct {
		Usage struct {
			Ticks json.RawMessage `json:"cost_in_usd_ticks"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &costs) == nil && len(costs.Usage.Ticks) > 0 {
		var value string
		if costs.Usage.Ticks[0] == '"' {
			_ = json.Unmarshal(costs.Usage.Ticks, &value)
		} else {
			value = string(costs.Usage.Ticks)
		}
		if v, e := strconv.ParseInt(value, 10, 64); e == nil && v >= 0 {
			r.VendorCostTicks = v
		}
	}
	status := strField(b, "status")
	switch status {
	case "pending":
		r.Status = StatusRunning
		if progress, ok := b["progress"].(float64); ok && progress > 0 && progress < 100 {
			r.VendorProgress = int(progress)
		}
	case "expired":
		r.Status, r.FailReason = StatusFailed, "video_expired"
	case "failed":
		r.Status, r.FailReason = StatusFailed, "video_failed"
	case "done":
		video, _ := b["video"].(map[string]any)
		if video["respect_moderation"] == false {
			r.Status, r.FailReason = StatusFailed, "video_filtered"
			break
		}
		if video["respect_moderation"] != true || strField(video, "url") == "" || b["error"] != nil {
			return QueryResult{}, errors.New("video result incomplete")
		}
		r.Status, r.ResultURL = StatusSucceeded, strField(video, "url")
		r.Duration, r.DurationSource = trustedDuration(video["duration"], nil)
		if res := strField(video, "resolution"); slices.Contains([]string{"480p", "720p", "1080p"}, res) {
			r.Resolution = res
		}
	default:
		r.unknown(status)
	}
	return r, nil
}
