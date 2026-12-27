package task

// Midjourney-proxy operation names and field shapes follow the host routing
// contract at 0143253. A mode is both an outbound route and part of the
// parent's identity. It never comes from a request body, header or query.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

func mjMode(path string) string {
	for _, mode := range []string{"/fast", "/relax", "/turbo"} {
		if strings.HasPrefix(path, mode+"/mj/") {
			return mode
		}
	}
	return ""
}

func mjOperation(path string) string {
	suffix, ok := strings.CutPrefix(path, mjMode(path)+"/mj/")
	if !ok {
		return ""
	}
	if suffix == "insight-face/swap" {
		return "swap"
	}
	action, ok := strings.CutPrefix(suffix, "submit/")
	if !ok {
		return ""
	}
	if mjActions[action] {
		return action
	}
	switch action {
	case "action", "simple-change", "edits", "video", "upload-discord-images":
		return action
	}
	return ""
}

func validMJID(id string) bool {
	if !validRemoteID(id) || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.:-", r)) {
			return false
		}
	}
	return true
}

// Decode a bounded image field only for validation. Never accept a URL in
// place of uploaded bytes, or let an upstream fetch an arbitrary resource.
func mjBase64(value any) bool {
	raw, ok := value.(string)
	if !ok || raw == "" {
		return false
	}
	if typ, encoded, prefixed := strings.Cut(raw, ","); prefixed {
		switch typ {
		case "data:image/png;base64", "data:image/jpeg;base64", "data:image/webp;base64", "data:image/gif;base64":
		default:
			return false
		}
		raw = encoded
	}
	if len(raw) > base64.StdEncoding.EncodedLen(4<<20) || strings.ContainsAny(raw, "\r\n") {
		return false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(raw)
	return err == nil && len(data) > 0 && len(data) <= 4<<20
}

func mjImages(value any, minImages int) bool {
	items, ok := value.([]any)
	if !ok || len(items) < minImages || len(items) > 5 {
		return false
	}
	for _, v := range items {
		if !mjBase64(v) {
			return false
		}
	}
	return true
}

func mjSimpleCommand(content string) (id, model string) {
	fields := strings.Fields(content)
	if len(fields) != 2 || !validMJID(fields[0]) {
		return "", ""
	}
	op := strings.ToLower(fields[1])
	switch op {
	case "u1", "u2", "u3", "u4":
		return fields[0], "mj_upscale"
	case "v1", "v2", "v3", "v4":
		return fields[0], "mj_variation"
	case "r":
		return fields[0], "mj_reroll"
	}
	return "", ""
}

type mjButton struct {
	CustomID string `json:"customId"`
	Label    string `json:"label,omitempty"`
	Type     int    `json:"type,omitempty"`
	Style    int    `json:"style,omitempty"`
}

// Keep the provider's opaque button suffix inside the encrypted artifact.
// Clients receive the known verb/index and the owning platform task ID.
func mjButtonCommand(raw, local string) (model, public string) {
	fields := strings.Split(raw, "::")
	if len(fields) < 3 || fields[0] != "MJ" || len(raw) > 512 {
		return "", ""
	}
	action := fields[1]
	head := 2
	if action == "JOB" {
		action = fields[2]
		head = 3
	}
	switch action {
	case "upsample", "variation":
		if len(fields) <= head || len(fields[head]) != 1 || fields[head] < "1" || fields[head] > "4" {
			return "", ""
		}
		head++
		if action == "upsample" {
			model = "mj_upscale"
		} else {
			model = "mj_variation"
		}
	case "low_variation", "high_variation", "reroll":
		model = "mj_" + action
	case "pan_left", "pan_right", "pan_up", "pan_down":
		model = "mj_pan"
	case "Outpaint":
		model = "mj_zoom"
	case "CustomZoom":
		model = "mj_custom_zoom"
	case "Inpaint":
		model = "mj_inpaint"
	default:
		return "", ""
	}
	if len(fields) <= head || fields[len(fields)-1] == "" {
		return "", ""
	}
	return model, strings.Join(fields[:head], "::") + "::" + local
}

func mjPublicButtons(t *Task, a Artifact) []mjButton {
	// Different opaque suffixes can collapse onto the same public verb.
	// Never offer a button the client cannot address unambiguously.
	counts := make(map[string]int)
	buttons := make([]mjButton, 0, len(a.MJButtons))
	for _, btn := range a.MJButtons {
		_, public := mjButtonCommand(btn.CustomID, t.TaskID)
		if public != "" {
			counts[public]++
			btn.CustomID = public
			buttons = append(buttons, btn)
		}
	}
	out := buttons[:0]
	for _, btn := range buttons {
		if counts[btn.CustomID] == 1 {
			out = append(out, btn)
		}
	}
	return out
}

func (s *Service) resolveMJButton(ctx context.Context, t *Task, public string) (string, bool) {
	if t.WorkflowVersion != 2 || t.hideArtifacts {
		return "", false
	}
	_, a, err := s.loadArtifact(ctx, t, 1)
	if err != nil || a.Kind != "image" {
		return "", false
	}
	id := ""
	for _, btn := range a.MJButtons {
		_, candidate := mjButtonCommand(btn.CustomID, t.TaskID)
		if candidate == public {
			if id != "" {
				return "", false
			}
			id = btn.CustomID
		}
	}
	return id, id != ""
}

func mjNativeInput(action string, params map[string]any) (SubmitInput, bool) {
	in := SubmitInput{Action: action, Model: mjModelPrefix + action, Params: params, creativeVersion: "mjproxy-v1"}
	fields := "botType state "
	switch action {
	case "imagine", "shorten":
		fields += "prompt"
		if action == "imagine" {
			fields += " base64Array"
			if v, ok := params["base64Array"]; ok && !mjImages(v, 0) {
				return in, false
			}
		}
		if strField(params, "prompt") == "" {
			return in, false
		}
	case "describe":
		fields += "base64"
		if !mjBase64(params["base64"]) {
			return in, false
		}
	case "blend":
		fields += "base64Array dimensions"
		if !mjImages(params["base64Array"], 2) {
			return in, false
		}
		switch params["dimensions"] {
		case nil, "SQUARE", "PORTRAIT", "LANDSCAPE":
		default:
			return in, false
		}
	case "edits":
		fields += "prompt base64 maskBase64 taskId"
		if strField(params, "prompt") == "" {
			return in, false
		}
		if _, ok := params["taskId"]; ok {
			in.ParentID = strField(params, "taskId")
			if in.ParentID == "" || params["base64"] != nil {
				return in, false
			}
		} else if !mjBase64(params["base64"]) {
			return in, false
		}
	case "upload-discord-images":
		fields = "base64Array"
		in.Model = "mj_upload"
		if !mjImages(params["base64Array"], 1) {
			return in, false
		}
	case "swap":
		fields = "sourceBase64 targetBase64"
		in.Model = "swap_face"
		if !mjBase64(params["sourceBase64"]) || !mjBase64(params["targetBase64"]) {
			return in, false
		}
	case "simple-change":
		fields += "content"
		in.ParentID, in.Model = mjSimpleCommand(strField(params, "content"))
		if in.ParentID == "" {
			return in, false
		}
	case "action", "change", "modal", "video":
		in.ParentID = strField(params, "taskId")
		if in.ParentID == "" {
			return in, false
		}
		fields += "taskId "
		switch action {
		case "change":
			fields += "action index"
			switch params["action"] {
			case "UPSCALE", "VARIATION":
				if _, ok := params["index"]; !ok {
					return in, false
				}
			case "REROLL":
			default:
				return in, false
			}
		case "action":
			fields += "customId"
			id := strField(params, "customId")
			model, canonical := mjButtonCommand(id, in.ParentID)
			if model == "" || canonical != id {
				return in, false
			}
			in.Model = model
		case "modal":
			fields += "prompt maskBase64"
			if strField(params, "prompt") == "" && params["maskBase64"] == nil {
				return in, false
			}
		case "video":
			fields += "prompt motion index loop"
			switch params["motion"] {
			case nil, "low", "high":
			default:
				return in, false
			}
			if v, ok := params["loop"]; ok {
				if _, boolValue := v.(bool); !boolValue {
					return in, false
				}
			}
		}
	default:
		return in, false
	}
	if validateVendorFields(params, fields) != nil {
		return in, false
	}
	for _, field := range []string{"state", "botType", "prompt", "taskId", "customId", "content"} {
		if v, ok := params[field]; ok {
			if _, text := v.(string); !text {
				return in, false
			}
		}
	}
	if idx, ok := params["index"]; ok {
		switch idx {
		case float64(1), float64(2), float64(3), float64(4):
		default:
			return in, false
		}
	}
	if v, ok := params["maskBase64"]; ok && !mjBase64(v) {
		return in, false
	}
	return in, true
}

func (s *Service) HandleMJNativeSubmit(c *gin.Context) {
	key, ok := s.authKeyMJ(c)
	if !ok || !s.checkFeature(c, key, true) {
		return
	}
	params, err := readJSONBodyMap(c)
	if err != nil {
		nativeBodyError(c, err)
		return
	}
	in, ok := mjNativeInput(mjOperation(c.Request.URL.Path), params)
	if !ok || !mjPromptMatches(mjMode(c.Request.URL.Path), strField(params, "prompt")) {
		mjResp(c, 4, "invalid MJ action or fields", "")
		return
	}
	if in.Action == "video" && !s.checkFeature(c, key, false) {
		return
	}
	s.submitMJ(c, key, in)
}

func (s *Service) getMJForKey(c *gin.Context, key *identity.APIKey, id string, shared bool) (*Task, error) {
	if id == "" || len(id) > 128 {
		return nil, gorm.ErrRecordNotFound
	}
	t, err := s.getForKey(c.Request.Context(), key, id, shared)
	if err != nil {
		return nil, err
	}
	if t.Provider != "midjourney" || mjMode(parseTaskRequestMeta(t.RequestMetaJSON).InboundPath) != mjMode(c.Request.URL.Path) {
		return nil, gorm.ErrRecordNotFound
	}
	return t, nil
}

func mjCompletedImage(t *Task) bool {
	if t.Status != StatusSucceeded || expectedKind(t) != "image" || !validMJID(t.UpstreamTaskID) || t.hideArtifacts {
		return false
	}
	return t.WorkflowVersion != 2 || len(t.Artifacts) > 0 && t.Artifacts[0].Kind == "image"
}

// The parent and child must be authorized by the same routing revision.
// Changing model mapping in-place is a change of target even if the channel,
// configuration and credential IDs have all stayed the same.
func (s *Service) mjBoundTarget(c *gin.Context, key *identity.APIKey, t *Task) (*relay.Channel, error) {
	rl, ok := s.routeAuthority()
	if !ok {
		return nil, errUnavailable
	}
	ctx, err := rl.PinRoute(c.Request.Context())
	if err != nil || rl.CheckReader(ctx, key) != nil {
		return nil, errUnavailable
	}
	c.Request = c.Request.WithContext(ctx)
	if t.ChannelID == 0 || !s.acceptsNativeTask(ctx, t.OrgID, t.APIKeyID, t.TaskID) {
		return nil, gorm.ErrRecordNotFound
	}
	target, err := rl.PinnedTarget(ctx, key, t.Model, t.ChannelID, t.ChannelConfigID)
	if err != nil || !taskTargetMatches(t, target) {
		return nil, gorm.ErrRecordNotFound
	}
	binding, _ := s.resolveTaskBillingRuleForChannel(ctx, target, t.Model)
	if t.UpstreamModel != "" && resolveTaskUpstreamModel(target, binding, t.Model) != t.UpstreamModel {
		return nil, gorm.ErrRecordNotFound
	}
	return target, nil
}

func (s *Service) pinMJReference(c *gin.Context, key *identity.APIKey, in *SubmitInput) error {
	ref, err := s.getMJForKey(c, key, in.ParentID, false)
	if err != nil {
		return err
	}
	if !mjCompletedImage(ref) {
		return gorm.ErrRecordNotFound
	}
	if _, err := s.mjBoundTarget(c, key, ref); err != nil {
		return err
	}
	ctx := c.Request.Context()
	switch in.Action {
	case "action":
		custom, ok := s.resolveMJButton(ctx, ref, strField(in.Params, "customId"))
		if !ok {
			return gorm.ErrRecordNotFound
		}
		in.Params["customId"] = custom
		in.Params["taskId"] = ref.UpstreamTaskID
	case "simple-change":
		in.Params["content"] = ref.UpstreamTaskID + " " + strings.Fields(strField(in.Params, "content"))[1]
	default:
		in.Params["taskId"] = ref.UpstreamTaskID
	}
	in.parent, in.ParentID = ref, ref.TaskID
	in.PinChannelID, in.PinChannelConfigID, in.PinCredentialID = ref.ChannelID, ref.ChannelConfigID, ref.CredentialID
	return nil
}

func (s *Service) HandleMJSeed(c *gin.Context) {
	key, ok := s.authKeyMJ(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, 403, "this api key is not allowed from your ip address")
		return
	}
	t, err := s.getMJForKey(c, key, c.Param("id"), true)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	if !mjCompletedImage(t) {
		taskErr(c, 404, "image seed not available")
		return
	}
	ch, err := s.mjBoundTarget(c, key, t)
	if err != nil {
		taskLookupError(c, err)
		return
	}
	ctx := c.Request.Context()
	id, plain, enc, err := s.taskCredential(ctx, t, ch)
	if err != nil {
		denyUnavailable(c)
		return
	}
	req, err := mjReadRequest(ctx, ch, plain, mjMode(c.Request.URL.Path), t.UpstreamTaskID, "image-seed")
	if err != nil {
		taskErr(c, 502, "seed unavailable")
		return
	}
	slot, err := s.continuationSlot(ctx, t, ch, 0, id, t.Model, enc)
	if err != nil {
		if !downloadLimited(c, err) {
			denyUnavailable(c)
		}
		return
	}
	defer slot.Close()
	slot.sent = true
	resp, err := s.credentialClient(ch, t.OrgID, id, t.Model, enc).Do(req.WithContext(slot.Context))
	if err != nil {
		slot.outcome(resp, err)
		taskErr(c, 502, "seed unavailable")
		return
	}
	defer resp.Body.Close()
	seed, err := mjSeed(resp, t.UpstreamTaskID)
	slot.outcome(resp, err)
	if err != nil {
		taskErr(c, 502, "seed unavailable")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	mjResp(c, 1, "success", seed)
}

func mjSeed(resp *http.Response, remote string) (string, error) {
	raw, err := readCreativeReceipt(resp, 64<<10)
	if err != nil || resp.StatusCode != 200 {
		return "", errUnavailable
	}
	var out mjSubmitResp
	if json.Unmarshal(raw, &out) != nil || out.Code != 1 || !out.consistentStatus() {
		return "", errUnavailable
	}
	if _, _, ok := out.resolve(remote); !ok {
		return "", errRemoteConflict
	}
	seed, valid := providerScalarID(out.Result)
	if _, err := strconv.ParseUint(seed, 10, 64); !valid || err != nil {
		return "", errUnavailable
	}
	return seed, nil
}
