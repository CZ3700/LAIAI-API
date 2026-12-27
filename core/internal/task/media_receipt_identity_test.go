package task

import (
	"strings"
	"testing"
)

func TestM02AmbiguousCreateIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		ad   Adaptor
		raw  string
	}{
		{"ark", volcengineTask{}, `{"id":"real","task_id":"wrong"}`},
		{"openai", openaiVideoTask{}, `{"id":"real","task_id":"wrong"}`},
		{"sora", soraTask{}, `{"id":"real","task_id":"wrong"}`},
		{"vidu", viduTask{}, `{"id":"wrong","task_id":"real","state":"created"}`},
		{"hailuo", hailuoTask{}, `{"id":"wrong","task_id":"real"}`},
		{"minimax", minimaxV2Task{}, `{"task_id":"real","task":{"id":"wrong"}}`},
		{"kling", klingTask{}, `{"code":0,"data":{"task_id":"real","id":"wrong"}}`},
		{"kling-v3", klingV3Task{}, `{"task_id":"real","data":{"id":"wrong"}}`},
		{"dashscope", aliTask{}, `{"task_id":"real","output":{"task_id":"wrong"}}`},
		{"enhance", volcMediaEnhanceTask{}, `{"id":"real","task_id":"wrong"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if id, _, err := parseCreateResponse(tc.ad, fixtureResp(200, tc.raw)); err == nil || id != "" {
				t.Errorf("conflicting create identities accepted, id=%q err=%v", id, err)
			}
			valid := strings.Replace(tc.raw, "wrong", "real", 1)
			if id, _, err := parseCreateResponse(tc.ad, fixtureResp(200, valid)); err != nil || !upstreamTaskIDMatches(id, "real") {
				t.Errorf("matching create identities rejected, id=%q err=%v", id, err)
			}
		})
	}
}
