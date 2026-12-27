package task

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/relay"
)

// Normalize only the derived pricing inputs, never the native request.
func dashScopeVideoParams(raw map[string]any) (map[string]any, bool) {
	src, _ := raw["parameters"].(map[string]any)
	params := maps.Clone(src)
	if d, present := src["duration"]; present {
		n, ok := d.(json.Number)
		seconds, err := n.Int64()
		if !ok || err != nil || seconds < 1 || seconds > 3600 {
			return nil, false
		}
		params["duration"] = float64(seconds)
	}
	if v, present := src["resolution"]; present {
		res, ok := v.(string)
		if _, known := aliResolutionUnits[strings.ToLower(res)]; !ok || !known {
			return nil, false
		}
	}
	if v, present := src["audio"]; present {
		audio, ok := v.(bool)
		if !ok {
			return nil, false
		}
		params["generate_audio"] = audio
	}
	if v, present := src["n"]; present && v != json.Number("1") {
		return nil, false
	}
	return params, true
}

func (s *Service) HandleAlibabaCreate(c *gin.Context) {
	key, ok := s.authKey(c)
	if !ok {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, relay.MaxRequestBodySize+1))
	if err != nil || len(raw) > relay.MaxRequestBodySize {
		if err == nil {
			err = &http.MaxBytesError{Limit: relay.MaxRequestBodySize}
		}
		nativeBodyError(c, err)
		return
	}
	obj, ok := relay.DecodeDashScope(raw)
	if !ok {
		taskErr(c, 400, "invalid DashScope request")
		return
	}
	model := strings.TrimSpace(obj["model"].(string))
	image := relay.IsDashScopeImage(c.Request.URL.Path)
	var params map[string]any
	if image {
		count, valid := relay.DashScopeImageCount(obj, false)
		if !valid || c.GetHeader("X-DashScope-Sse") != "" {
			taskErr(c, 400, "invalid asynchronous image parameters")
			return
		}
		params = map[string]any{"n": int64(count)}
	} else if params, ok = dashScopeVideoParams(obj); !ok {
		taskErr(c, 400, "invalid DashScope parameters")
		return
	}
	if !s.checkFeature(c, key, image) || !s.gateTaskKey(c, key, model) {
		return
	}
	t, err := s.submitHTTP(c, key, SubmitInput{
		Model: model, RawBody: obj, Params: params, Content: contentFromAnyMap(obj),
		requireWorkflow: c.FullPath() != relay.DashScopeVideo,
	})
	if err != nil {
		s.writeSubmitError(c, err)
		return
	}
	if t.dashScopeImage() && t.Phase == phaseTerminal {
		c.JSON(http.StatusOK, dashScopeImageQuery(t))
		return
	}
	status := http.StatusOK
	if t.Phase == phaseConfirming {
		status = http.StatusAccepted
	}
	c.JSON(status, forward.WrapDashScopeCreate(taskToOfficialView(t)))
}
