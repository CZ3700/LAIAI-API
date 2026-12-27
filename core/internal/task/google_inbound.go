package task

import (
	"encoding/base64"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/relay"
)

const (
	googleVideoVersion = "google-v1beta"
	vertexVideoVersion = "vertex-v1"
	predictVideo       = "predictLongRunning"
	fetchVideo         = "fetchPredictOperation"
)

var (
	googlePublicModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,254}$`)
	googleProject     = regexp.MustCompile(`^(-|[A-Za-z0-9][A-Za-z0-9-]{0,62})$`)
	googleLocation    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
)

// Resource names are local namespaces. They never provide an upstream URL,
// account or model. A Google GET and a Vertex POST both read the stored task.
type videoOperation struct {
	model, resource, version, method string
}

func videoRoute(c *gin.Context) (videoOperation, bool) {
	var op videoOperation
	segment := c.Param("model")
	switch relay.VendorFamily(c.Request.Context()) {
	case "google":
		op.version = googleVideoVersion
		if c.Request.Method == http.MethodGet {
			op.model, op.method = c.Param("id"), fetchVideo
		} else {
			if segment == "" {
				segment = strings.TrimPrefix(c.Param("action"), "/")
			}
			op.model, op.method, _ = strings.Cut(segment, ":")
			if op.method != predictVideo {
				return op, false
			}
		}
	case "vertex-ai":
		project, location := c.Param("project"), c.Param("location")
		if !googleProject.MatchString(project) || !googleLocation.MatchString(location) {
			return op, false
		}
		op.version = vertexVideoVersion
		op.resource = "projects/" + project + "/locations/" + location + "/publishers/google/"
		op.model, op.method, _ = strings.Cut(segment, ":")
		if op.method != predictVideo && op.method != fetchVideo {
			return op, false
		}
	default:
		return op, false
	}
	op.resource += "models/" + op.model
	return op, googlePublicModel.MatchString(op.model)
}

func (op videoOperation) owns(t *Task) bool {
	meta := parseTaskRequestMeta(t.RequestMetaJSON)
	if t.Model != op.model || meta.AdapterVersion != op.version || meta.ProtocolAction != predictVideo {
		return false
	}
	resource := op.resource + ":" + predictVideo
	if op.version == googleVideoVersion {
		return meta.InboundPath == "/v1beta/"+resource
	}
	return meta.InboundPath == "/v1/"+resource || meta.InboundPath == "/v1beta1/"+resource
}

func (op videoOperation) localTaskID(c *gin.Context, body map[string]any) (string, bool) {
	id := c.Param("task_id")
	if op.version == vertexVideoVersion {
		name, _ := body["operationName"].(string)
		if len(body) != 1 || name == "" {
			taskErr(c, 400, "operationName is required")
			return "", false
		}
		var ok bool
		id, ok = strings.CutPrefix(name, op.resource+"/operations/")
		if !ok {
			taskErr(c, 404, "task not found")
			return "", false
		}
	}
	if !strings.HasPrefix(id, "tsk_") || len(id) > 64 || !googlePublicModel.MatchString(id) {
		taskErr(c, 404, "task not found")
		return "", false
	}
	return id, true
}

func (s *Service) HandleGoogleVideo(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	key, ok := s.authKeyFlexible(c)
	if !ok {
		return
	}
	if !key.AllowsIP(c.ClientIP()) {
		taskErr(c, 403, "this api key is not allowed from your ip address")
		return
	}
	op, ok := videoRoute(c)
	if !ok {
		taskErr(c, 400, "invalid video operation")
		return
	}
	var body map[string]any
	if c.Request.Method == http.MethodPost {
		if raw := c.GetHeader("Content-Type"); raw != "" {
			kind, _, err := mime.ParseMediaType(raw)
			if err != nil || kind != "application/json" {
				taskErr(c, http.StatusUnsupportedMediaType, "expected application/json")
				return
			}
		}
		var err error
		body, err = readJSONBodyMap(c)
		if err != nil {
			nativeBodyError(c, err)
			return
		}
	}
	if op.method == fetchVideo {
		id, ok := op.localTaskID(c, body)
		if !ok {
			return
		}
		t, err := s.getForKey(c.Request.Context(), key, id, false)
		if err != nil {
			taskLookupError(c, err)
			return
		}
		if !op.owns(t) {
			taskErr(c, 404, "task not found")
			return
		}
		op.write(c, t)
		return
	}
	if !s.gateVideoCreate(c, key, op.model) {
		return
	}
	in, ok := op.input(body)
	if !ok {
		taskErr(c, 400, "invalid or unsupported video parameters")
		return
	}
	t, err := s.submitHTTP(c, key, in)
	if err != nil {
		if errors.Is(err, ErrNoTaskAdaptor) {
			err = relay.ErrNoChannel
		}
		s.writeSubmitError(c, err)
		return
	}
	if !op.owns(t) {
		taskErr(c, 409, "task identity conflict")
		return
	}
	op.write(c, t)
}

func (op videoOperation) write(c *gin.Context, t *Task) {
	out := gin.H{"name": op.resource + "/operations/" + t.TaskID}
	switch t.Status {
	case StatusSucceeded:
		out["done"] = true
		path := "/v1/video/generations/" + t.TaskID + "/content"
		if op.version == vertexVideoVersion {
			media := vertexVideoMediaType(t.UpstreamTaskID, t.ResultRef)
			if len(t.Artifacts) == 1 {
				media = t.Artifacts[0].MediaType
			}
			if !videoMediaType(media) {
				taskErr(c, 502, "video unavailable")
				return
			}
			out["response"] = gin.H{"videos": []gin.H{{"mimeType": media, "uri": path}}}
		} else {
			sample := gin.H{"video": gin.H{"uri": path}}
			out["response"] = gin.H{"generateVideoResponse": gin.H{"generatedSamples": []gin.H{sample}}}
		}
	case StatusFailed, StatusCancelled:
		out["done"] = true
		out["error"] = gin.H{"code": 13, "message": "video generation failed"}
		if t.Status == StatusCancelled {
			out["error"] = gin.H{"code": 1, "message": "video generation cancelled"}
		}
	}
	c.JSON(http.StatusOK, out)
}

// The two wire formats differ at the first frame. Keep a single unmodified
// instance, and project only trusted billing features into the common task.
func (op videoOperation) input(body map[string]any) (SubmitInput, bool) {
	in := SubmitInput{Model: op.model, RawBody: body}
	instances, _ := body["instances"].([]any)
	if len(instances) != 1 {
		return in, false
	}
	for field := range body {
		if field != "instances" && field != "parameters" {
			return in, false
		}
	}
	instance, _ := instances[0].(map[string]any)
	for field, value := range instance {
		switch field {
		case "prompt":
			prompt, ok := value.(string)
			if !ok || strings.TrimSpace(prompt) == "" {
				return in, false
			}
			in.Content = append(in.Content, map[string]any{"type": "text", "text": prompt})
		case "image":
			if !op.frame(value) {
				return in, false
			}
		default:
			return in, false
		}
	}
	if instance["image"] != nil {
		in.Content = append(in.Content, map[string]any{"type": "image"})
	}
	if len(in.Content) == 0 {
		return in, false
	}

	params, ok := googleVideoParameters(body)
	if !ok {
		return in, false
	}
	in.Params = map[string]any{
		"duration": params["durationSeconds"], "resolution": params["resolution"],
		"ratio": params["aspectRatio"], "generate_audio": params["generateAudio"],
	}
	return in, true
}

func googleVideoParameters(body map[string]any) (map[string]any, bool) {
	params, ok := body["parameters"].(map[string]any)
	if _, present := body["parameters"]; present && !ok {
		return nil, false
	}
	if params == nil {
		params = map[string]any{}
		body["parameters"] = params
	}
	for field, value := range params {
		switch field {
		case "durationSeconds":
			if !jsonNumberIn(value, 4, 6, 8) {
				return nil, false
			}
		case "sampleCount":
			if !jsonNumberIn(value, 1) {
				return nil, false
			}
		case "resolution":
			res, _ := value.(string)
			res = strings.ToLower(res)
			if !slices.Contains([]string{"720p", "1080p", "4k"}, res) {
				return nil, false
			}
			params[field] = res
		case "aspectRatio":
			if value != "16:9" && value != "9:16" {
				return nil, false
			}
		case "generateAudio", "enhancePrompt":
			if _, ok := value.(bool); !ok {
				return nil, false
			}
		case "negativePrompt", "personGeneration", "resizeMode":
			if _, ok := value.(string); !ok {
				return nil, false
			}
		case "seed":
			seed, ok := jsonFloat(value)
			if !ok || seed < 0 || seed > math.MaxUint32 || math.Trunc(seed) != seed {
				return nil, false
			}
		default:
			// Never let a customer choose a storage bucket or change the
			// sample count through an unpriced field alias.
			return nil, false
		}
	}
	// Pin the same duration and sample count on the wire and in the hold.
	params["sampleCount"] = float64(1)
	if _, present := params["durationSeconds"]; !present {
		params["durationSeconds"] = float64(8)
	}
	return params, true
}

func (op videoOperation) frame(value any) bool {
	image, _ := value.(map[string]any)
	field := "bytesBase64Encoded"
	if op.version == googleVideoVersion {
		if len(image) != 1 {
			return false
		}
		image, _ = image["inlineData"].(map[string]any)
		field = "data"
	}
	if len(image) != 2 || (image["mimeType"] != "image/png" && image["mimeType"] != "image/jpeg") {
		return false
	}
	encoded, _ := image[field].(string)
	return validMediaBase64(encoded)
}

func validMediaBase64(encoded string) bool {
	return decodeGoogleMedia(io.Discard, encoded)
}

func googleMediaEncoding(encoded string) bool {
	// A streaming decoder can accept a second padded value at a block
	// boundary. Padding may occur only in the final two characters.
	return len(encoded) >= 4 && len(encoded)%4 == 0 && !strings.ContainsAny(encoded, "\r\n") && !strings.Contains(encoded[:len(encoded)-2], "=")
}

func decodeGoogleMedia(dst io.Writer, encoded string) bool {
	if !googleMediaEncoding(encoded) {
		return false
	}
	n, err := io.Copy(dst, base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(encoded)))
	return n > 0 && err == nil
}
