package server

import (
	"fmt"
	"strings"
	"testing"
)

// Use a native operation per declaration, including path-selected models.
// Different spellings of the same operation do not add to the denominator.
type modelCase struct {
	proofVideoOp
	product, selector string
	google            googleRoute
}

func (c modelCase) omni() bool {
	return c.family == "vertex-ai" && strings.HasPrefix(c.model, "gemini-omni-")
}

func (c modelCase) publicPath() string {
	if c.family == "sora" || c.family == "sunoapi" || c.omni() {
		return c.create
	}
	return "/" + c.family + c.create
}

func exampleModel(t *testing.T, family, model string) modelCase {
	t.Helper()
	c := modelCase{proofVideoOp: proofVideoOp{family: family, model: model}, product: "video", selector: "model"}
	// Reuse the production-shaped acceptance, polling and read assertions
	// from the six-family video suite. Never substitute its sample model.
	useVideo := func(path string) {
		for _, op := range proofVideoOps() {
			if op.family == family && op.create == path {
				c.proofVideoOp = op
				c.model = model
				c.input, c.wire = "", ""
				return
			}
		}
		t.Fatalf("missing operation %s %s", family, path)
	}
	switch family {
	case "alibaba":
		c.alibaba()
	case "doubao":
		if strings.HasPrefix(model, "doubao-seedream-") {
			c.provider, c.product, c.create = "volcengine", "image", "/api/v3/images/generations"
			c.input = fmt.Sprintf(`{"model":%q,"prompt":"island","size":"2048x2048","n":1}`, model)
			break
		}
		useVideo(mediaArkPath)
		c.action, c.endpoint = "generate", mediaArkPath
		content := `{"type":"text","text":"wind"}`
		if strings.HasSuffix(model, "-i2v") {
			content += `,{"type":"image_url","image_url":{"url":"https://cdn.invalid/frame.png"},"role":"first_frame"}`
		}
		c.input = fmt.Sprintf(`{"model":%q,"content":[%s],"duration":5,"resolution":"720p","return_last_frame":true,"execution_expires_after":3600,"safety_identifier":"synthetic-test"}`, model, content)
	case "google", "vertex-ai":
		if c.omni() {
			c.provider, c.create, c.endpoint = "vertex", mediaPath, "/v1beta1/projects/lab-vertex/locations/global/interactions"
			c.input = fmt.Sprintf(`{"model":%q,"prompt":"blue sky","seconds":"8","size":"1280x720"}`, model)
			c.wire = fmt.Sprintf(`{"model":%q,"store":true,"background":true,"input":[{"type":"text","text":"blue sky"}],"generation_config":{"video_config":{"task":"text_to_video"}},"response_format":[{"type":"video","duration":"8s","resolution":"720p","aspect_ratio":"16:9","delivery":"inline"}]}`, model)
			break
		}
		c.selector = "path"
		c.google = googleRoutes(family)[0]
		c.google.model = model
		c.create, c.provider = c.google.submit(), "veo"
		c.input = `{"instances":[{"prompt":"blue sky"}],"parameters":{"durationSeconds":8,"resolution":"720p","aspectRatio":"16:9","sampleCount":1}}`
		if family == "vertex-ai" {
			c.provider = "vertex"
			physical := c.google
			physical.project, physical.location = "lab-vertex", "us-east5"
			c.endpoint = physical.submit()
		}
	case "hailuo":
		if strings.HasPrefix(model, "MiniMax-H3") {
			useVideo("/v2/video_generation")
			c.input = fmt.Sprintf(`{"model":%q,"content":[{"type":"text","text":"wind"}],"duration":8,"ratio":"16:9","resolution":"768P"}`, model)
			break
		}
		useVideo("/v1/video_generation")
		extra := ""
		switch {
		case strings.HasPrefix(model, "I2V-01") || model == "MiniMax-Hailuo-2.3-Fast":
			extra = `,"first_frame_image":"https://cdn.invalid/frame.png"`
		case model == "S2V-01":
			extra = `,"subject_reference":[{"type":"character","image":["https://cdn.invalid/subject.png"]}]`
		}
		res := "720P"
		if strings.HasPrefix(model, "MiniMax-") {
			res = "768P"
		}
		c.input = fmt.Sprintf(`{"model":%q,"prompt":"wind","duration":6,"resolution":%q%s}`, model, res, extra)
	case "jimeng":
		useVideo(jimengSubmit)
		c.selector = "req_key"
		c.input = fmt.Sprintf(`{"req_key":%q,"prompt":"wind","aspect_ratio":"16:9","frames":121}`, model)
	case "kling":
		if model == "kling-4.0" {
			useVideo("/text-to-video/kling-4.0")
			c.selector = "path"
			c.input = `{"prompt":"wind","settings":{"resolution":"720p","duration":8,"aspect_ratio":"16:9"}}`
		} else {
			useVideo("/v1/videos/text2video")
			c.selector = "model_name"
			c.input = fmt.Sprintf(`{"model_name":%q,"prompt":"wind","duration":"5","mode":"pro"}`, model)
		}
	case "sora":
		c.provider, c.create = "sora", mediaPath
		c.input = fmt.Sprintf(`{"model":%q,"prompt":"wind","seconds":"4","size":"720x1280"}`, model)
	case "sunoapi":
		action := strings.ToUpper(strings.TrimPrefix(model, "suno_"))
		op := mjOperation{path: "submit/" + action, model: model, payload: `{"prompt":"test-marker"}`}
		c.selector, c.product = "action", "text"
		if action == "MUSIC" {
			op.payload, c.product = `{"gpt_description_prompt":"test-marker"}`, "audio"
		}
		s := newCreativeSubmit("/suno/", op, creativeJobs{})
		c.provider, c.create, c.input, c.wire = s.provider, s.path, s.input, s.wire
	case "vidu":
		action, images, duration := "img2video", `,"images":["https://cdn.invalid/first.png"]`, 5
		switch model {
		case "viduq3", "viduq3-ad", "viduq3-drama", "viduq3-mix":
			action = "reference2video"
		case "viduq2-pro-fast":
			action, images = "start-end2video", `,"images":["https://cdn.invalid/first.png","https://cdn.invalid/last.png"]`
		case "viduq1", "viduq2", "viduq3-pro", "viduq3-turbo", "vidu1.5":
			action, images = "text2video", ""
		}
		if model == "vidu1.5" || model == "vidu2.0" {
			duration = 4
		}
		useVideo("/ent/v2/" + action)
		c.input = fmt.Sprintf(`{"model":%q,"prompt":"wind","duration":%d%s}`, model, duration, images)
	case "xai":
		useVideo("/v1/videos/generations")
		c.input = fmt.Sprintf(`{"model":%q,"prompt":"wind","duration":5,"resolution":"720p"}`, model)
	default:
		t.Fatalf("unrecognized plugin %q", family)
	}
	if c.endpoint == "" {
		c.endpoint = c.create
	}
	if c.wire == "" {
		c.wire = c.input
	}
	return c
}

// Wan's image-conditioned models generally use video-generation. Only
// keyframe and speech animation here use the image2video service.
func (c *modelCase) alibaba() {
	model := c.model
	c.provider, c.create = "dashscope", aliT2V
	input, params := `{"prompt":"wind"}`, `{"duration":5}`
	switch {
	case strings.HasPrefix(model, "qwen-") || model == "z-image-turbo" ||
		model == "wan2.7-image" || model == "wan2.7-image-pro" || model == "wan2.6-image" || model == "wan2.6-t2i":
		c.create = aliMulti
		input = `{"messages":[{"role":"user","content":[{"text":"wind"}]}]}`
		if strings.Contains(model, "-edit") || model == "wan2.6-image" {
			input = aliMessages
		}
	case model == "wanx2.1-imageedit":
		c.create = aliEditImage
		input = `{"function":"description_edit","prompt":"wind","base_image_url":"https://cdn.invalid/first.png"}`
	case model == "wan2.5-i2i-preview":
		c.create = aliEditImage
		input = `{"prompt":"wind","images":["https://cdn.invalid/first.png"]}`
	case strings.Contains(model, "-t2i-"):
		c.create = aliTextImage
	case model == "wan2.2-kf2v-flash":
		c.create = aliI2V
		input = `{"first_frame_url":"https://cdn.invalid/first.png","last_frame_url":"https://cdn.invalid/last.png"}`
	case model == "wan2.2-s2v":
		c.create = aliI2V
		input, params = `{"image_url":"https://cdn.invalid/first.png","audio_url":"https://cdn.invalid/voice.mp3"}`, `{"resolution":"480P"}`
	case strings.HasPrefix(model, "wan2.7-i2v"):
		input = `{"media":[{"type":"first_frame","url":"https://cdn.invalid/first.png"}]}`
	case strings.Contains(model, "-i2v"):
		input = `{"img_url":"https://cdn.invalid/first.png"}`
	}
	if c.create != aliT2V && c.create != aliI2V {
		c.product, params = "image", `{"n":1}`
	}
	c.input = fmt.Sprintf(`{"model":%q,"input":%s,"parameters":%s}`, model, input, params)
}
