package task

import (
	"github.com/laiai/laiai-next/core/internal/relay"
	"net/http/httptest"
	"testing"
)

func TestE05VideoFields(t *testing.T) {
	const h = "/v1/video_generation"
	const k = "/v1/videos/text2video"
	for _, tc := range []struct{ path, extra string }{
		{h, `"duration":"10"`}, {h, `"duration":10,"resolution":"1080P"`}, {h, `"last_frame_image":"l"`},
		{h, `"first_frame_image":7`}, {h, `"prompt_optimizer":"false"`}, {h, `"subject_reference":null`},
		{h, `"watermark_enable":5`}, {h, `"resolution":"4k"`}, {k, `"mode":"premium"`}, {k, `"image":"image"`},
		{k, `"duration":15`}, {k, `"external_task_id":"test"`}, {k, `"cfg_scale":-1`}, {k, `"model_name":"other"`},
		{k, `"multi_prompt":[]`}, {k, `"sound":"on"`}, {k, `"callback_url":null`}, {k, `"Model":"other"`},
	} {
		raw, err := decodeTaskObject([]byte(`{"model":"local","prompt":"go",` + tc.extra + `}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := vendorV1Input(tc.path, raw); err == nil {
			t.Errorf("accepted %s %s", tc.path, tc.extra)
		}
	}
	for _, tc := range []struct{ model, extra, want string }{
		{"MiniMax-Hailuo-2.3", "", "768P"}, {"MiniMax-Hailuo-2.3-Fast", "", ""}, {"MiniMax-Hailuo-02", `,"first_frame_image":"x","resolution":"512P"`, "512P"},
		{"MiniMax-Hailuo-02", `,"resolution":"512P"`, ""}, {"MiniMax-Hailuo-2.3", `,"first_frame_image":"x","resolution":"512P"`, ""},
		{"T2V-01", "", "720P"}, {"T2V-01", `,"duration":10`, ""},
	} {
		raw, err := decodeTaskObject([]byte(`{"model":"local","prompt":"go"` + tc.extra + "}"))
		if err != nil {
			t.Fatal(err)
		}
		in, err := vendorV1Input(h, raw)
		if err != nil {
			t.Fatal(err)
		}
		in.InboundPath = h
		err = planNativeProtocol(&in, hailuoTask{}, "hailuo", tc.model, mediaPolicy{})
		if tc.want == "" {
			if err == nil {
				t.Errorf("accepted %s %s", tc.model, tc.extra)
			}
			continue
		}
		if err != nil || in.Params["resolution"] != tc.want || in.protocol.Version != "hailuo-v1" {
			t.Fatalf("%s=%v %v", tc.model, in, err)
		}
	}
}

func TestE05VideoAck(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/video_generation", nil)
	req = req.WithContext(relay.WithVendorIngress(req.Context(), "hailuo", "hailuo"))
	resp := httptest.NewRecorder()
	resp.WriteHeader(400)
	r := resp.Result()
	r.Request = req
	for _, raw := range []string{
		`{"error":{"message":"invalid api key"}}`, `{"task_id":"id","code":3,"message":"invalid prompt"}`,
		`{"error":{"message":"invalid duration"},"error":{}}`, `{"code":0,"message":"invalid"}`,
		`{"data":{"task_id":"x"},"code":3,"message":"invalid prompt"}`,
	} {
		if videoV1ParameterError(r, []byte(raw)) != nil {
			t.Errorf("did not preserve ambiguity %s", raw)
		}
	}
	for _, raw := range []string{
		`{"error":{"message":"invalid duration"}}`, `{"base_resp":{"status_code":400,"status_msg":"invalid resolution"}}`,
		`{"code":101,"message":"invalid parameter"}`,
	} {
		if videoV1ParameterError(r, []byte(raw)) == nil {
			t.Errorf("not recognized %s", raw)
		}
	}
}
