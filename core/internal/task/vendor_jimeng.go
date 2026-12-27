package task

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
)

const (
	jimengNativeCreate = "/api/common/v3/submit_task_v2"
	jimengNativeGet    = "/api/common/v3/get_result_v2"
)

// The original req_key belongs to the exact signed payload. Keep only this
// routing value alongside the transport body, even after Do closes it.
// Replaying a POST or reading an exhausted body would be unsafe.
type jimengSubmission struct {
	io.ReadCloser
	key string
}

func jimengHTTP(ctx context.Context, ch *relay.Channel, fwd *forward.ResolvedForward, credential string, body []byte, create bool) (*http.Request, error) {
	path, action := jimengNativeGet, "CVSync2AsyncGetResult"
	if create {
		path, action = jimengNativeCreate, "CVSync2AsyncSubmitTask"
	}
	gateway := ch.Provider == "jimeng_gateway"
	if gateway {
		path = "/jimeng" + path
	} else {
		path = "/"
		if fwd != nil && fwd.UpstreamPath != "" {
			path = fwd.UpstreamPath
		}
		path += "?Action=" + action + "&Version=2022-08-31"
	}
	u, err := forward.JoinUpstreamURL(ch.BaseURL, path)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if gateway {
		if strings.TrimSpace(credential) == "" || strings.ContainsAny(credential, " \r\n\t:") {
			return nil, fmt.Errorf("jimeng_gateway: missing or invalid bearer credential")
		}
		req.Header.Set("Authorization", "Bearer "+credential)
		req.Header.Set("Content-Type", "application/json")
	} else {
		ak, sk, _, ok := forward.SplitAKSK(credential)
		if !ok {
			return nil, fmt.Errorf("jimeng_video: credential must be access_key:secret_key")
		}
		if err := forward.SignVolcengineV4(req, ak, sk, "cv", "cn-north-1", body, time.Now()); err != nil {
			return nil, err
		}
	}
	return req, nil
}

var jimengProduct = regexp.MustCompile(`^jimeng_(?:(?:t2v|i2v_first|i2v_first_tail)_v30(?:_(?:720|1080)p?)?|ti2v_v30_pro|vgfm_(?:t2v|i2v)_l20)$`)

func jimengInput(raw map[string]any) (SubmitInput, error) {
	var in SubmitInput
	if err := validateVendorFields(raw, "req_key prompt seed frames aspect_ratio binary_data_base64 image_urls image images"); err != nil {
		return in, err
	}
	model := strField(raw, "req_key")
	if model == "" || len(model) > 255 {
		return in, unsupportedField("req_key")
	}
	if _, ok := raw["prompt"]; ok && strField(raw, "prompt") == "" {
		return in, unsupportedField("prompt")
	}
	if seed, present := raw["seed"]; present {
		if v, ok := seed.(float64); !ok || v < -1 || v > 2147483647 || float64(int64(v)) != v {
			return in, unsupportedField("seed")
		}
	}
	if _, present := raw["aspect_ratio"]; present && !slices.Contains([]string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}, strField(raw, "aspect_ratio")) {
		return in, unsupportedField("aspect_ratio")
	}
	count := 0
	for _, k := range []string{"image_urls", "image", "images", "binary_data_base64"} {
		if v, ok := raw[k]; ok {
			if k == "image" {
				v = []any{v}
			}
			items, ok := v.([]any)
			if !ok || len(items) == 0 || len(items)+count > 2 || k == "binary_data_base64" && count != 0 {
				return in, unsupportedField(k)
			}
			for _, item := range items {
				text, ok := item.(string)
				if !ok || strings.TrimSpace(text) == "" {
					return in, unsupportedField(k)
				}
				if k != "binary_data_base64" {
					u, err := url.Parse(text)
					if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
						return in, unsupportedField(k)
					}
				} else {
					n, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(text)))
					if err != nil || n == 0 {
						return in, unsupportedField(k)
					}
				}
			}
			count += len(items)
		}
	}
	if strField(raw, "prompt") == "" && count == 0 {
		return in, unsupportedField("prompt")
	}
	if f, ok := raw["frames"]; ok && f != float64(121) && f != float64(241) {
		return in, unsupportedField("frames")
	}
	params := maps.Clone(raw)
	delete(params, "req_key")
	return SubmitInput{Model: model, RawBody: raw, Params: params}, nil
}

func planJimeng(in *SubmitInput, model string) error {
	if !jimengProduct.MatchString(model) {
		return unsupportedField("req_key")
	}
	count := 0
	if in.RawBody["image"] != nil {
		count++
	}
	for _, k := range []string{"image_urls", "images", "binary_data_base64"} {
		if items, ok := in.RawBody[k].([]any); ok {
			count += len(items)
		}
	}
	// A native t2v body may contain references. Never change its product
	// from a client-supplied image count. Explicit frame products still
	// require the number of frames they name.
	if strings.Contains(model, "i2v_first_tail") && count != 2 ||
		strings.Contains(model, "_i2v_") && !strings.Contains(model, "first_tail") && count != 1 {
		return unsupportedField("image_urls")
	}
	in.Params = maps.Clone(in.Params)
	if in.Params == nil {
		in.Params = map[string]any{}
	}
	in.Params["duration"] = float64(5)
	if in.RawBody["frames"] == float64(241) {
		if strings.HasSuffix(model, "_l20") {
			return unsupportedField("frames")
		}
		in.Params["duration"] = float64(10)
	}
	in.Params["resolution"] = "720p"
	if strings.Contains(model, "1080") {
		in.Params["resolution"] = "1080p"
	}
	in.protocol = nativeProtocol{Version: "jimeng-v3", Action: "generation", Native: true}
	return nil
}

func (s *Service) HandleJimengNative(c *gin.Context) {
	key, ok := s.vendorReader(c)
	if !ok {
		return
	}
	raw, err := readJSONBodyMap(c)
	if err != nil {
		nativeBodyError(c, err)
		return
	}
	if c.Request.URL.Path == jimengNativeGet {
		if err := validateVendorFields(raw, "req_key task_id"); err != nil {
			s.writeSubmitError(c, err)
			return
		}
		model, id := strField(raw, "req_key"), strField(raw, "task_id")
		if model == "" || id == "" {
			taskErr(c, 400, "req_key and task_id required")
			return
		}
		t, err := s.getForKey(c.Request.Context(), key, id, true)
		if err != nil {
			taskLookupError(c, err)
			return
		}
		if t.Model != model {
			taskErr(c, 404, "task not found")
			return
		}
		data := gin.H{"task_id": t.TaskID, "status": "in_queue"}
		code, message := 10000, "Success"
		switch t.Status {
		case StatusRunning:
			data["status"] = "generating"
		case StatusSucceeded:
			data["status"] = "done"
			data["video_url"] = t.ResultURL
		case StatusFailed, StatusCancelled:
			data["status"] = "failed"
			code, message = 50500, "task failed"
		}
		c.JSON(200, gin.H{"data": data, "code": code, "message": message, "request_id": t.TaskID})
		return
	}
	in, err := jimengInput(raw)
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
	writeVendorReceipt(c, t, gin.H{"code": 10000, "message": "Success", "data": gin.H{"task_id": t.TaskID}, "request_id": t.TaskID})
}

func jimengQueryBody(gateway bool, composite string) ([]byte, error) {
	key, id := decodeJimengTaskID(composite)
	query := map[string]any{"req_key": key, "task_id": id}
	if !gateway {
		query["req_json"] = `{"return_url":true}`
	}
	return json.Marshal(query)
}
