package task

import (
	"errors"
	"strings"
	"testing"
)

func TestMediaQueryIdentity(t *testing.T) {
	for _, tc := range []struct {
		name        string
		adapter     Adaptor
		raw, remote string
	}{
		{"ark", volcengineTask{}, `{"id":"wrong","status":"succeeded","content":{"video_url":"https://cdn.invalid/other"}}`, "expected"},
		{"ark_alias", volcengineTask{}, `{"task_id":"wrong","status":"failed"}`, "expected"},
		{"mj", midjourneyTask{}, `{"id":"wrong","status":"SUCCESS","imageUrl":"https://cdn.invalid/other"}`, "expected"},
		{"ali", aliTask{}, `{"request_id":"different-trace","output":{"task_id":"wrong","task_status":"RUNNING"}}`, "expected"},
		{"kling", klingTask{}, `{"data":{"task_id":"wrong","task_status":"processing"}}`, "text2video:expected"},
		{"vidu", viduTask{}, `{"task_id":"wrong","state":"success","creations":[{"id":"media","url":"https://cdn.invalid/other"}]}`, "expected"},
		{"sora", soraTask{}, `{"id":"wrong","status":"processing"}`, "expected"},
		{"sora_alias", soraTask{}, `{"task_id":"wrong","status":"processing"}`, "expected"},
		{"veo", veoTask{}, `{"name":"wrong","done":false}`, "expected"},
		{"hailuo", hailuoTask{}, `{"task_id":"wrong","status":"Processing","file_id":"file"}`, "expected"},
		{"minimax", minimaxV2Task{}, `{"task":{"id":"wrong","status":"running"}}`, "expected"},
		{"jimeng", jimengVideoTask{}, `{"code":10000,"data":{"task_id":"wrong","status":"running"}}`, "expected"},
		{"tencent", tencentVodVideoTask{}, `{"Response":{"TaskId":"wrong","Status":"PROCESSING"}}`, "expected"},
		{"enhancer", volcMediaEnhanceTask{}, `{"task_id":"wrong","status":"running"}`, "expected"},
		{"openai", openaiVideoTask{}, `{"id":"wrong","status":"running"}`, "expected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := parseTaskQuery(tc.adapter, fixtureResp(200, tc.raw), tc.remote)
			if !errors.Is(err, errRemoteConflict) || result.Status != "" || len(result.Artifacts) > 0 || result.ResultURL != "" {
				t.Fatalf("another task parsed: status=%q artifacts=%d err=%v", result.Status, len(result.Artifacts), err)
			}
			for _, value := range []string{"expected", ""} {
				raw := strings.Replace(tc.raw, "wrong", value, 1)
				result, err := parseTaskQuery(tc.adapter, fixtureResp(200, raw), tc.remote)
				if err != nil || result.Status == "" {
					t.Fatalf("valid or omitted identity rejected, id=%q: status=%q err=%v", value, result.Status, err)
				}
			}
		})
	}
}
