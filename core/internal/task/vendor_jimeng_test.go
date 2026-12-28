package task

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestE05JimengProducts(t *testing.T) {
	const input = `{"req_key":"gateway-alias","prompt":"sea"`
	for _, tc := range []struct {
		key, fields string
		duration    int
		resolution  string
	}{
		{"jimeng_t2v_v30", `,"image":"https://cdn.invalid/a","images":["https://cdn.invalid/b"]`, 5, "720p"},
		{"jimeng_vgfm_t2v_l20", `,"image_urls":["https://cdn.invalid/a"]`, 5, "720p"},
		{"jimeng_vgfm_i2v_l20", `,"binary_data_base64":["eA=="]`, 5, "720p"},
		{"jimeng_i2v_first_tail_v30_1080", `,"frames":241,"image_urls":["https://cdn.invalid/a","https://cdn.invalid/b"]`, 10, "1080p"},
		{"jimeng_ti2v_v30_pro", `,"frames":121,"seed":17`, 5, "720p"},
		{"jimeng_unknown", `,"frames":121`, 0, ""},
		{"jimeng_vgfm_i2v_l20", `,"frames":241,"image_urls":["https://cdn.invalid/a"]`, 0, ""},
		{"jimeng_t2v_v30", `,"binary_data_base64":["bad*"]`, 0, ""},
		{"jimeng_t2v_v30", `,"callback_url":"https://cdn.invalid/a"`, 0, ""},
		{"jimeng_t2v_v30", `,"image_urls":["https://cdn.invalid/a"],"binary_data_base64":["eA=="]`, 0, ""},
		{"jimeng_t2v_v30", `,"image":"x","images":["x","y"]`, 0, ""},
	} {
		raw, err := decodeTaskObject([]byte(input + tc.fields + "}"))
		if err != nil {
			t.Fatal(err)
		}
		in, err := jimengInput(raw)
		if err == nil {
			in.InboundPath = jimengNativeCreate
			err = planNativeProtocol(&in, jimengVideoTask{}, "jimeng_gateway", tc.key, mediaPolicy{})
		}
		if tc.duration == 0 {
			if err == nil {
				t.Errorf("invalid input %s %s", tc.key, tc.fields)
			}
			continue
		}
		if err != nil || in.Params["duration"] != float64(tc.duration) || in.Params["resolution"] != tc.resolution {
			t.Errorf("bad product %s err=%v", tc.key, err)
			continue
		}
		in.resolvedModel = tc.key
		req, err := (jimengVideoTask{}).SubmitRequest(t.Context(), &relay.Channel{Provider: "jimeng_gateway", BaseURL: "https://vendor.invalid"}, "synthetic", in)
		if err != nil {
			t.Fatal(err)
		}
		req.GetBody = nil
		body, _ := io.ReadAll(req.Body)
		req.Body.Close()
		if raw["req_key"] != "gateway-alias" {
			t.Fatal("changed caller object")
		}
		raw["req_key"] = tc.key
		want, _ := json.Marshal(raw)
		if !bytes.Equal(want, body) {
			t.Errorf("sent %.300s want %.300s", body, want)
		}
		id, err := (jimengVideoTask{}).ParseSubmit(&http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":10000,"data":{"task_id":"mock"}}`))})
		if err != nil || id != tc.key+":mock" {
			t.Errorf("bound request key %q err=%v", id, err)
		}
	}
}
