package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func addVendorTarget(t *testing.T, r *mediaRig, name, provider, base, model string, priority int) uint64 {
	t.Helper()
	w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": name, "provider": provider, "base_url": base, "api_key": "fake-" + name, "models": []string{model}})
	if w.Code != 201 {
		t.Fatalf("channel %s registration %d", name, w.Code)
	}
	var id uint64
	if err := r.db.Raw("SELECT id FROM channels WHERE name=?", name).Scan(&id).Error; err != nil || id == 0 {
		t.Fatalf("channel %s id %d err=%v", name, id, err)
	}
	mediaSQL(t, r.db, "UPDATE channels SET priority=? WHERE id=?", priority, id)
	return id
}

// Serve an authorized lower tier when a higher priority target lacks the
// required protocol version, price unit, or compatible native forward rule.
func TestE05VendorEligibilityBeforePriority(t *testing.T) {
	for _, tc := range []struct{ family, low, high, model, path, body, receipt string }{
		{"doubao", "volcengine", "modelark", "seedance-test", "/doubao" + mediaArkPath, mediaBody, `{"id":"job-ark"}`},
		{"alibaba", "ali", "dashscope", "seedance-test", "/ali" + aliI2V, aliVideoBody, `{"output":{"task_id":"job-ali","task_status":"PENDING"}}`},
		{"xai", "xai_video", "xai_video", xaModel, "/xai/v1/videos/generations", `{"model":"grok-imagine-video","prompt":"a storm"}`, `{"request_id":"job-xai"}`},
		{"google", "veo", "veo", "seedance-test", googleRoutes("google")[1].submit(), googleText, `{"name":"models/veo-3.1-generate-001/operations/job-google"}`},
		{"vertex-ai", "vertex", "vertex", "seedance-test", googleRoutes("vertex-ai")[3].submit(), googleText, `{"name":"projects/lab-vertex/locations/us-east5/publishers/google/models/veo-3.1-generate-001/operations/job-vertex"}`},
	} {
		t.Run(tc.family, func(t *testing.T) {
			var low, high atomic.Int32
			good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if q.URL.Path == "/token" {
					fmt.Fprint(w, `{"access_token":"synthetic-channel-token","expires_in":3600}`)
					return
				}
				low.Add(1)
				fmt.Fprint(w, tc.receipt)
			}))
			t.Cleanup(good.Close)
			bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { high.Add(1); w.WriteHeader(500) }))
			t.Cleanup(bad.Close)
			r := newMediaRig(t, good.URL, 100)
			if tc.family == "xai" {
				addXAIVideo(t, r, good.URL)
				allowXAIVideo(t, r)
			} else {
				setupMediaProvider(t, r, tc.low)
			}
			alt := addVendorTarget(t, r, "incompatible", tc.high, bad.URL, tc.model, 10000)
			switch tc.family {
			case "doubao":
				r.policy["disabled_adapters"] = []string{"modelark/generate/ark-v3"}
			case "alibaba":
				r.policy["disabled_adapters"] = []string{"dashscope/image2video/dashscope-v1"}
			case "google", "vertex-ai":
				mediaSQL(t, r.db, `UPDATE channels SET model_mapping='{"seedance-test":"veo-3.1-generate-001"}'`)
				if tc.family == "vertex-ai" {
					for _, name := range []string{"ark", "incompatible"} {
						replaceMediaAccount(t, r, name, cloudServiceAccount(t, good.URL+"/token"))
					}
				}
				rule, _ := createTestForwardRule(t, r.app, "non-native override", "volcengine", "视频", map[string]any{"target_type": "volcengine", "path_rewrite": map[string]any{"old": strings.TrimPrefix(tc.path, "/"+tc.family), "new": mediaArkPath}})
				mediaSQL(t, r.db, "UPDATE channels SET default_forward_rule_id=? WHERE id=?", rule, alt)
			case "xai":
				grants := r.policy["capabilities"].([]map[string]any)
				r.policy["capabilities"] = append(grants, map[string]any{"provider": "xai_video", "channel_id": alt, "channel_config_id": 0, "model": tc.model, "action": "generate", "reference": "none", "adapter_version": "xai-v1", "input": "json", "output": "json"})
				incompatible := createTestBillingRule(t, r.app, "incompatible price", 2, 6)
				mediaSQL(t, r.db, `INSERT INTO channel_models(channel_id,model,billing_rule_id) VALUES(?,?,?) ON CONFLICT(channel_id,model) DO UPDATE SET billing_rule_id=excluded.billing_rule_id`, alt, tc.model, incompatible)
			}
			r.configure(t)
			app := vendorServer(t, r.peer, "gateway", VendorIngress{tc.family: true})
			for i := 0; i < 2; i++ {
				w, _ := mediaReq(app, "POST", tc.path, r.key, tc.body, map[string]string{"Idempotency-Key": "same"})
				if w.Code != 200 || !nativePlatformID.MatchString(w.Body.String()) || low.Load() != 1 || high.Load() != 0 {
					t.Fatalf("replay=%t HTTP=%d eligible/ineligible submissions=%d/%d", i == 1, w.Code, low.Load(), high.Load())
				}
			}
			var count int
			if err := r.db.Raw(`SELECT count(*) FROM tasks t JOIN task_steps st USING(task_id)
			JOIN ledger_holds h ON h.id=t.hold_id WHERE t.org_id=? AND t.provider=? AND h.status=0 AND st.confirmation='accepted'`, r.org, tc.low).Scan(&count).Error; err != nil || count != 1 {
				t.Fatalf("bound tasks=%d err=%v", count, err)
			}
		})
	}
}
