package task

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

var errUnsupportedAction = errors.New("video action or encoding is not enabled on this route")
var errBadUpload = errors.New("invalid or interrupted multipart video upload")

// Each new wire contract needs an exact match. Missing fields, wildcard
// channels and implicit conversions cannot silently enable an action.
type videoCapability struct {
	Provider        string  `json:"provider"`
	Model           string  `json:"model"`
	ChannelID       uint64  `json:"channel_id"`
	ChannelConfigID *uint64 `json:"channel_config_id"`
	Version         string  `json:"adapter_version"`
	Action          string  `json:"action"`
	Input           string  `json:"input"`
	Output          string  `json:"output"`
	Reference       string  `json:"reference"`
}

type videoPart struct {
	Name, Filename, ContentType string
	Data                        []byte
}

func uploadIdentity(parts []videoPart) [][4]string {
	if len(parts) == 0 {
		return nil
	}
	ids := make([][4]string, len(parts))
	for i, p := range parts {
		ids[i] = [4]string{p.Name, p.Filename, p.ContentType, digest(string(p.Data))}
	}
	return ids
}

// NextRawPart preserves bytes. No call to ParseMultipartForm or FormFile can
// spill a file to disk. The existing gateway reader bounds the entire body.
func readVideoUpload(req *http.Request) (*createReq, []videoPart, error) {
	reader, err := req.MultipartReader()
	if err != nil {
		return nil, nil, errBadUpload
	}
	fields := make(map[string]any)
	seen := make(map[string]bool)
	var parts []videoPart
	for {
		p, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		name := p.FormName()
		if seen[name] || len(parts) >= 64 || name == "" || len(name) > 128 || len(p.FileName()) > 255 || strings.ContainsAny(name+p.FileName(), "\r\n\x00") ||
			len(p.Header.Values("Content-Disposition")) != 1 || len(p.Header.Values("Content-Type")) > 1 || p.Header.Get("Content-Transfer-Encoding") != "" {
			return nil, nil, errBadUpload
		}
		seen[name] = true
		part := videoPart{Name: name, Filename: p.FileName(), ContentType: p.Header.Get("Content-Type")}
		if part.Filename != "" {
			switch name {
			case "input_reference", "video", "image", "input_video", "mask":
			default:
				return nil, nil, errBadUpload
			}
			part.Data, err = io.ReadAll(p)
			if err != nil {
				return nil, nil, err
			}
			if len(part.Data) == 0 {
				return nil, nil, errBadUpload
			}
		} else {
			if strings.EqualFold(name, "model") && name != "model" {
				return nil, nil, errBadUpload
			}
			if _, duplicate := fields[name]; duplicate {
				return nil, nil, errBadUpload
			}
			const fieldLimit = 256 << 10
			part.Data, err = io.ReadAll(io.LimitReader(p, fieldLimit+1))
			if err != nil {
				return nil, nil, err
			}
			if len(part.Data) > fieldLimit {
				return nil, nil, &http.MaxBytesError{Limit: fieldLimit}
			}
			if !utf8.Valid(part.Data) {
				return nil, nil, errBadUpload
			}
			fields[name] = string(part.Data)
		}
		if err := p.Close(); err != nil {
			return nil, nil, err
		}
		parts = append(parts, part)
	}
	if _, err := io.Copy(io.Discard, req.Body); err != nil {
		return nil, nil, err
	}
	model, _ := fields["model"].(string)
	prompt, _ := fields["prompt"].(string)
	delete(fields, "model")
	if strings.TrimSpace(model) == "" || len(parts) == 0 {
		return nil, nil, errBadUpload
	}
	return &createReq{Model: model, Content: []any{map[string]any{"type": "text", "text": prompt}}, Params: fields}, parts, nil
}

func bindVideoRequest(c *gin.Context, modelHint string, strictModel bool) (*createReq, []videoPart, error) {
	if c.Request.ContentLength > relay.MaxRequestBodySize {
		return nil, nil, &http.MaxBytesError{Limit: relay.MaxRequestBodySize}
	}
	switch strings.ToLower(c.ContentType()) {
	case "multipart/form-data":
		return readVideoUpload(c.Request)
	case "", "application/json":
		req, err := bindVideoJSON(c, modelHint, strictModel)
		return req, nil, err
	default:
		return nil, nil, errors.New("unsupported video encoding")
	}
}

func (s *Service) HandleRemix(c *gin.Context)  { s.handleVideo(c, "remix") }
func (s *Service) HandleEdit(c *gin.Context)   { s.handleVideo(c, "edit") }
func (s *Service) HandleExtend(c *gin.Context) { s.handleVideo(c, "extend") }

func (s *Service) handleVideo(c *gin.Context, action string) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	var remixParent *Task
	hint := ""
	if action == "remix" {
		if !key.AllowsIP(c.ClientIP()) {
			taskErr(c, 403, "this api key is not allowed from your ip address")
			return
		}
		var err error
		remixParent, err = s.getForKey(c.Request.Context(), key, c.Param("id"), false)
		if err != nil {
			taskLookupError(c, err)
			return
		}
		hint = remixParent.Model
	}
	req, parts, err := bindVideoRequest(c, hint, action != "generate")
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			taskErr(c, 413, "request body too large")
		} else if strings.EqualFold(c.ContentType(), "multipart/form-data") {
			taskErr(c, 400, errBadUpload.Error())
		} else {
			taskErr(c, 400, "model and content are required")
		}
		return
	}
	if req.xaiNative {
		s.submitXAI(c, key, req.RawBody)
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	if action == "generate" && c.Request.URL.Path == "/v1/videos" && relay.VendorFamily(c.Request.Context()) == "" {
		if vendor := s.MediaHosts.vendor(req.Model, "video"); vendor != "" {
			s.createHostedVideo(c, key, vendor, req, parts)
			return
		}
	}
	if !s.gateVideoCreate(c, key, req.Model) {
		return
	}
	in := SubmitInput{Model: req.Model, Content: req.Content, Params: req.Params, RawBody: req.RawBody, parts: parts, Action: action}
	if action != "generate" {
		var parent string
		for key, value := range req.Params {
			if !strings.EqualFold(key, "parent_id") {
				continue
			}
			id, _ := value.(string)
			if key != "parent_id" || id == "" || len(id) > 128 || url.PathEscape(id) != id {
				taskErr(c, 400, "invalid parent_id")
				return
			}
			parent = id
		}
		if action == "remix" {
			if parent != "" && parent != c.Param("id") {
				taskErr(c, 400, "conflicting parent_id")
				return
			}
			parent = c.Param("id")
		}
		if parent != "" {
			t := remixParent
			if t == nil {
				t, err = s.getForKey(c.Request.Context(), key, parent, false)
				if err != nil {
					taskLookupError(c, err)
					return
				}
			}
			if t.Status != StatusSucceeded {
				s.writeSubmitError(c, errParentPending)
				return
			}
			if t.UpstreamTaskID == "" || t.Modality == "image" || t.Modality == "audio" {
				taskErr(c, 404, "task not found")
				return
			}
			in.ParentID, in.parent = t.TaskID, t
			delete(req.Params, "parent_id")
			delete(req.RawBody, "parent_id")
			if action == "remix" {
				if t.Model != in.Model {
					s.writeSubmitError(c, errUnsupportedAction)
					return
				}
				in.PinChannelID, in.PinChannelConfigID, in.PinCredentialID = t.ChannelID, t.ChannelConfigID, t.CredentialID
			}
		}
	}
	t, err := s.submitHTTP(c, key, in)
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	writeOpenAITask(c, 202, t)
}

func needsVideoCapability(in SubmitInput) bool {
	return len(in.parts) > 0 || in.Action == "remix" || in.Action == "edit" || in.Action == "extend"
}

func (s *Service) prepareVideoAction(ctx context.Context, p mediaPolicy, in *SubmitInput, ch *relay.Channel, actualModel string, ad Adaptor) error {
	if _, ok := ad.(xaiVideoTask); ok {
		return planXAI(ctx, p, in, ch, actualModel)
	}
	if !needsVideoCapability(*in) {
		return nil
	}
	if !in.versioned || !p.enabled(in.OrgID, in.Model) {
		return errUnsupportedAction
	}
	if _, ok := ad.(soraTask); !ok {
		return errUnsupportedAction
	}
	input := "json"
	files := 0
	if len(in.parts) > 0 {
		input = "multipart"
		for _, part := range in.parts {
			if part.Filename != "" {
				files++
			}
		}
	}
	source := ""
	for _, key := range []string{"video_url", "input_reference", "video"} {
		if value, present := in.Params[key]; present {
			raw, ok := value.(string)
			if !ok || source != "" || relay.ValidateAdvancedUpstreamURL(raw, relay.AllowPrivateFromDB(s.DB.WithContext(ctx))) != nil {
				return &UpstreamRejectedError{400, "invalid " + key}
			}
			source = raw
		}
	}
	if in.parent != nil && (source != "" || files > 0) || files > 0 && source != "" {
		return &UpstreamRejectedError{400, "conflicting video sources"}
	}
	ref := "none"
	switch {
	case in.Action == "remix" && in.parent != nil:
		ref = "parent_id"
	case in.parent != nil:
		ref = "parent_file"
	case files > 0:
		ref = "file"
	case source != "":
		ref = "url"
	}
	var capability *videoCapability
	for i := range p.Capabilities {
		cap := &p.Capabilities[i]
		if cap.Provider != ch.Provider || cap.Model != actualModel || cap.ChannelID != ch.ID || cap.ChannelConfigID == nil || *cap.ChannelConfigID != ch.SelectedConfigID ||
			cap.Version != "sora-v1" || cap.Action != in.Action || cap.Input != input || cap.Reference != ref {
			continue
		}
		if capability != nil {
			return errUnavailable
		}
		capability = cap
	}
	if capability == nil {
		return errUnsupportedAction
	}
	in.protocol = nativeProtocol{Version: capability.Version, Action: in.Action}
	switch in.Action {
	case "edit":
		if err := (videoEditAdapter{}).validate(*in, ref); err != nil {
			return err
		}
	case "extend":
		if err := (videoExtendAdapter{}).validate(*in, ref); err != nil {
			return err
		}
	}
	switch ref {
	case "file":
		if capability.Output != "multipart" {
			return errUnsupportedAction
		}
	case "parent_file":
		if capability.Output != "multipart" {
			return errUnsupportedAction
		}
		if err := validateParentFields(in); err != nil {
			return err
		}
		data, mediaType, err := s.parentVideo(ctx, in.parent)
		if err != nil {
			return err
		}
		in.parts = []videoPart{{Name: "model", Data: []byte(actualModel)}}
		for _, name := range parentVideoFields {
			if v, ok := in.Params[name]; ok {
				in.parts = append(in.parts, videoPart{Name: name, Data: []byte(fmt.Sprint(v))})
			}
		}
		in.parts = append(in.parts, videoPart{Name: "input_reference", Filename: "source.mp4", ContentType: mediaType, Data: data})
	case "parent_id":
		if capability.Output != "json" || input != "json" || in.parent.Provider != ch.Provider || in.parent.ChannelID != ch.ID ||
			in.parent.ChannelConfigID != ch.SelectedConfigID || strings.ContainsAny(in.parent.UpstreamTaskID, "/\\?#%") || in.parent.UpstreamTaskID == "." || in.parent.UpstreamTaskID == ".." {
			return errUnsupportedAction
		}
		if in.parent.WorkflowVersion == 2 {
			if _, _, _, _, err := s.continuationChannel(ctx, in.parent); err != nil {
				return errPinnedCredential
			}
		}
	case "url", "none":
		if capability.Output != input || ref == "none" && in.Action != "generate" {
			return errUnsupportedAction
		}
	default:
		return errUnsupportedAction
	}
	in.videoWire = capability.Output
	return nil
}

// A file-only adapter never receives a platform task ID or a signed URL.
// Resolve the already-authorized primary artifact with the original account.
func (s *Service) parentVideo(ctx context.Context, t *Task) ([]byte, string, error) {
	if t == nil || t.WorkflowVersion != 2 || t.Status != StatusSucceeded {
		return nil, "", gorm.ErrRecordNotFound
	}
	row, a, err := s.loadArtifact(ctx, t, 1)
	if err != nil || a.Kind != "video" {
		return nil, "", gorm.ErrRecordNotFound
	}
	allowPrivate := relay.AllowPrivateFromDB(s.DB.WithContext(ctx))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return nil, "", errUnavailable
	}
	client := guardedDownload(allowPrivate, req.Header)
	defer client.CloseIdleConnections()
	resp, err := s.openArtifact(req, t, row.Ordinal, a, client, allowPrivate)
	if err == nil && (resp.StatusCode == 403 || resp.StatusCode == 404 || resp.StatusCode == 410) {
		resp.Body.Close()
		if a, err = s.refreshArtifact(ctx, t, row, a); err == nil {
			resp, err = s.openArtifact(req, t, row.Ordinal, a, client, allowPrivate)
		}
	}
	if err != nil {
		return nil, "", errUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, "", errUnavailable
	}
	ct, src, err := checkedArtifactStream(resp, "video", false)
	if err != nil {
		return nil, "", errUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(src, relay.MaxRequestBodySize+1))
	if err != nil || len(data) == 0 {
		return nil, "", errUnavailable
	}
	if len(data) > relay.MaxRequestBodySize {
		return nil, "", &http.MaxBytesError{Limit: relay.MaxRequestBodySize}
	}
	return data, ct, nil
}

func encodeUpload(parts []videoPart, model string, params map[string]any) (*bytes.Buffer, string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for _, p := range parts {
		if p.Name == "parent_id" {
			continue
		}
		disposition := map[string]string{"name": p.Name}
		if p.Filename != "" {
			disposition["filename"] = p.Filename
		}
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", mime.FormatMediaType("form-data", disposition))
		if p.ContentType != "" {
			h.Set("Content-Type", p.ContentType)
		}
		data := p.Data
		switch p.Name {
		case "model":
			data = []byte(model)
		case "callback_url":
			value, _ := params[p.Name].(string)
			if value == "" {
				continue
			}
			data = []byte(value)
		}
		w, err := writer.CreatePart(h)
		if err != nil {
			return nil, "", err
		}
		if _, err := w.Write(data); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return &buf, writer.FormDataContentType(), nil
}

var parentVideoFields = []string{"prompt", "seconds", "duration", "size", "seed", "fps", "callback_url"}

func validateParentFields(in *SubmitInput) error {
	for _, part := range in.Content {
		obj, _ := part.(map[string]any)
		if obj["type"] != "text" {
			return unsupportedField("content")
		}
	}
	for name, value := range in.Params {
		if !slices.Contains(parentVideoFields, name) {
			return unsupportedField(name)
		}
		switch value.(type) {
		case string, bool, float64, int, int64:
		default:
			return unsupportedField(name)
		}
	}
	if prompt, _ := taskContentParts(in.Content); prompt != "" {
		if in.Params == nil {
			in.Params = map[string]any{}
		}
		in.Params["prompt"] = prompt
	}
	return nil
}

// The extension and edit contracts deliberately have independent entry points.
// No action can accidentally fall through to the default creation endpoint.
type videoEditAdapter struct{}
type videoExtendAdapter struct{}

func (videoEditAdapter) validate(in SubmitInput, ref string) error {
	if ref == "file" {
		primary := 0
		for _, part := range in.parts {
			if part.Filename != "" && part.Name != "mask" {
				primary++
			}
		}
		if primary != 1 {
			return unsupportedField("input_reference")
		}
	}
	return nil
}

func (videoExtendAdapter) validate(in SubmitInput, ref string) error {
	if ref == "file" {
		files := 0
		for _, part := range in.parts {
			if part.Filename == "" {
				continue
			}
			switch part.Name {
			case "input_reference", "video", "input_video":
				files++
			default:
				return unsupportedField(part.Name)
			}
		}
		if files != 1 {
			return unsupportedField("video")
		}
	}
	if in.Params["mask"] != nil {
		return unsupportedField("mask")
	}
	return nil
}

func (videoEditAdapter) request(ctx context.Context, ch *relay.Channel, key string, in SubmitInput) (*http.Request, error) {
	return encodeActionWire(ctx, ch, key, in, strings.TrimRight(ch.BaseURL, "/")+"/videos/edits")
}
func (videoExtendAdapter) request(ctx context.Context, ch *relay.Channel, key string, in SubmitInput) (*http.Request, error) {
	return encodeActionWire(ctx, ch, key, in, strings.TrimRight(ch.BaseURL, "/")+"/videos/extensions")
}

func videoActionRequest(ctx context.Context, ch *relay.Channel, key string, in SubmitInput) (*http.Request, error) {
	base := strings.TrimRight(ch.BaseURL, "/")
	var endpoint string
	switch in.Action {
	case "generate":
		endpoint = base + "/videos"
	case "edit":
		return (videoEditAdapter{}).request(ctx, ch, key, in)
	case "extend":
		return (videoExtendAdapter{}).request(ctx, ch, key, in)
	case "remix":
		if in.parent == nil {
			return nil, errUnsupportedAction
		}
		endpoint = base + "/videos/" + url.PathEscape(in.parent.UpstreamTaskID) + "/remix"
	default:
		return nil, errUnsupportedAction
	}
	return encodeActionWire(ctx, ch, key, in, endpoint)
}

func encodeActionWire(ctx context.Context, ch *relay.Channel, key string, in SubmitInput, endpoint string) (*http.Request, error) {
	model := in.wireModel(ch)
	var body io.Reader
	ct := "application/json"
	switch in.videoWire {
	case "multipart":
		buf, contentType, err := encodeUpload(in.parts, model, in.Params)
		if err != nil {
			return nil, err
		}
		body, ct = buf, contentType
	case "json":
		payload := map[string]any{"model": model}
		for k, v := range in.Params {
			if k != "parent_id" {
				payload[k] = v
			}
		}
		if prompt, _ := taskContentParts(in.Content); prompt != "" {
			payload["prompt"] = prompt
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	default:
		return nil, errUnsupportedAction
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Authorization", "Bearer "+key)
	return req, nil
}
