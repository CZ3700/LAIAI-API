package task

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestVertexOmniParameters(t *testing.T) {
	for _, model := range []string{"gemini-omni-1.2-flash", "gemini-omni-1.1-flash-preview", "gemini-omni-flash-preview"} {
		full := model == "gemini-omni-1.2-flash"
		for _, tc := range []struct {
			params string
			ok     bool
		}{
			{"", true}, {`"duration":3`, true}, {`"seconds":"10"`, true}, {`"duration":11`, full},
			{`"duration":15`, full}, {`"seconds":"2"`, false}, {`"duration":16`, false},
			{`"seed":4294967295`, full}, {`"seed":4294967296`, false}, {`"seed":3.1`, false},
			{`"aspect_ratio":"1:1"`, false}, {`"size":"720x1280","ratio":"16:9"`, false},
			{`"size":"360x640"`, model != "gemini-omni-flash-preview"},
			{`"resolution":"4K"`, model != "gemini-omni-flash-preview"}, {`"resolution":"2160p"`, false},
			{`"delivery":"uri"`, false}, {`"gcs_uri":"gs://other"`, false},
			{`"store":false`, false}, {`"seconds":"10","duration":10`, false},
			{`"negative_prompt":"x"`, false}, {`"model2":"veo"`, false},
		} {
			extra := tc.params
			if extra != "" {
				extra = "," + extra
			}
			raw := fmt.Sprintf(`{"model":%q,"input":"sun"%s}`, model, extra)
			in, _, err := mediaResponseInput([]byte(raw), model, "vertex-ai")
			if (err == nil) != tc.ok {
				t.Errorf("%s %s err=%v", model, tc.params, err)
			}
			if err == nil && (in.RawBody["store"] != true || in.RawBody["background"] != true || in.RawBody["model"] != model) {
				t.Fatal("missing binding")
			}
		}
	}
}

func TestVertexOmniReceipt(t *testing.T) {
	const name = "projects/p/locations/global/interactions"
	ad := nativeVeoTask{channel: &relay.Channel{Provider: "vertex"}, model: "gemini-omni-1.2-flash", target: relay.VeoTarget{Resource: name}, operation: name + "/int_7", omni: true}
	response := func(s string) *http.Response {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(s))}
	}
	good := `{"type":"video","mime_type":"video/mp4","data":"YQ=="}`
	output := `{"type":"model_output","content":[` + good + `]}`
	for _, raw := range []string{`{"id":"../other"}`, `{"id":"int_7","error":{}}`, `{"id":"int_7","object":"model"}`, `{"id":"int_7","model":"other"}`, `{"id":"int_7","id":"other"}`} {
		if _, err := ad.ParseSubmit(response(raw)); err == nil {
			t.Errorf("unexpected receipt %s", raw)
		}
	}
	for _, tc := range []struct{ status, more, want string }{
		{"in_progress", "", StatusRunning}, {"failed", `,"errors":[{"message":"private"}]`, StatusFailed},
		{"cancelled", "", StatusCancelled}, {"other", "", ""}, {"completed", "", ""},
		{"completed", `,"steps":[` + output + `]`, StatusSucceeded},
		{"completed", `,"steps":[` + output + "," + output + `]`, ""},
		{"completed", `,"steps":[` + strings.Replace(output, "model_output", "user_input", 1) + `]`, ""},
		{"completed", `,"steps":[` + strings.Replace(output, "YQ==", "*===", 1) + `]`, ""},
		{"completed", `,"steps":[` + strings.Replace(output, `"type":"video"`, `"type":"video","uri":"gs://x"`, 1) + `]`, ""},
		{"completed", `,"errors":[{}],"steps":[` + output + `]`, ""},
		{"failed", `,"steps":[` + output + `]`, ""},
		{"in_progress", `,"steps":[` + output + `]`, ""},
		{"failed", `,"model":"wrong"`, ""}, {"failed", `,"id":"another"`, ""},
	} {
		raw := fmt.Sprintf(`{"id":"int_7","status":%q%s}`, tc.status, tc.more)
		res, err := ad.ParseQuery(response(raw))
		if tc.want == "" && !errors.Is(err, errRemoteConflict) || tc.want != "" && (err != nil || res.Status != tc.want || strings.Contains(res.FailReason, "private")) {
			t.Errorf("raw %s status=%s err=%v", raw, res.Status, err)
		}
	}
}
