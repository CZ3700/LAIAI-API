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
	for _, raw := range []string{
		`{"code":0,"data":{"task_id":"wrong","task_id":"real"}}`,
		`{"code":0,"data":{"task_id":"real","task_id":"real"}}`,
	} {
		if id, _, err := parseCreateResponse(klingTask{}, fixtureResp(200, raw)); err == nil || id != "" {
			t.Errorf("duplicate nested task identity accepted, id=%q err=%v", id, err)
		}
	}
}

func TestM04DuplicateReceipts(t *testing.T) {
	for _, tc := range []struct {
		name string
		ad   Adaptor
		raw  string
	}{
		{"nested", minimaxV2Task{}, `{"task":{"id":"wrong","id":"real","status":"failed"}}`},
		{"escaped", volcengineTask{}, `{"id":"wrong","\u0069d":"real","status":"failed"}`},
		{"status", viduTask{}, `{"task_id":"real","state":"processing","state":"failed"}`},
		{"alias", klingTask{}, `{"task_id":"wrong","data":{"task_id":"real","task_status":"failed"}}`},
		{"artifact", viduTask{}, `{"task_id":"real","state":"success","creations":[{"id":"a","id":"b","url":"https://cdn.invalid/video.mp4"}]}`},
		{"mj", midjourneyTask{}, `{"id":"wrong","id":"real","status":"FAILURE"}`},
		{"suno", sunoTask{}, `{"data":[{"task_id":"wrong","task_id":"real","status":"FAILURE"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if result, err := parseTaskQuery(tc.ad, fixtureResp(200, tc.raw), "real"); err == nil {
				t.Errorf("ambiguous receipt returned status %s", result.Status)
			}
		})
	}
	for _, tc := range []struct {
		ad  Adaptor
		raw string
	}{
		{midjourneyTask{}, `{"code":1,"result":"wrong","result":"real"}`},
		{veoTask{}, `{"name":"wrong","name":"real"}`},
		{sunoTask{}, `{"code":"success","data":"wrong","data":"real"}`},
	} {
		if id, _, err := parseCreateResponse(tc.ad, fixtureResp(200, tc.raw)); err == nil || id != "" {
			t.Errorf("duplicate custom receipt %T accepted", tc.ad)
		}
	}
}

func TestM04JimengReceiptIdentity(t *testing.T) {
	ad := jimengVideoTask{}
	raw := `{"code":10000,"task_id":"real","data":{"task_id":"wrong"}}`
	if id, _, err := parseCreateResponse(ad, fixtureResp(200, raw)); err == nil || id != "" {
		t.Fatal("accepted conflicting submit aliases")
	}
	id, _, err := parseCreateResponse(ad, fixtureResp(200, strings.Replace(raw, "wrong", "real", 1)))
	if err != nil || id != encodeJimengTaskID("dreamina_ic_generate_video_v2", "real") {
		t.Fatalf("bound id=%q err=%v", id, err)
	}
	for _, local := range []string{id, encodeJimengTaskID("custom_request_key", "real"), "real"} {
		raw := `{"code":10000,"data":{"task_id":"real","status":"running"}}`
		if result, err := parseTaskQuery(ad, fixtureResp(200, raw), local); err != nil || result.Status != StatusRunning {
			t.Errorf("valid provider ID rejected for %q: %v", local, err)
		}
		if _, err := parseTaskQuery(ad, fixtureResp(200, strings.Replace(raw, "real", "other", 1)), local); err == nil {
			t.Errorf("wrong provider ID accepted for %q", local)
		}
	}
}
