package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

func TestSpecMixedRemoteIdentity(t *testing.T) {
	var lookups atomic.Int32
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "POST" {
			io.WriteString(w, `{"id":"remote-mixed"}`)
			return
		}
		lookups.Add(1)
		io.WriteString(w, `{"id":"remote-mixed","status":"succeeded","content":{"video_url":"https://cdn.example.invalid/original.mp4"}}`)
	})
	legacyKey, _ := seedUserWithCredit(t, r.app, "legacy@example.com", "500")
	w1, _ := mediaReq(r.app, "POST", mediaPath, legacyKey, mediaBody, nil)
	if w1.Code != 202 {
		t.Fatalf("legacy=%d", w1.Code)
	}
	w2, obj2 := createMedia(r, "new-owner", strings.Replace(mediaBody, "sunset", "another org", 1))
	if w2.Code == 409 {
		return
	}
	if w2.Code != 202 {
		t.Fatalf("unexpected code=%d", w2.Code)
	}
	r.other.srv.taskService.PollOnce(t.Context())
	var orgs int
	if err := r.db.Raw("SELECT count(distinct org_id) FROM tasks WHERE upstream_task_id='remote-mixed' AND status='succeeded'").Scan(&orgs).Error; err != nil {
		t.Fatal(err)
	}
	a, obj := mediaReq(r.other, "GET", "/v1/tasks/"+fmt.Sprint(obj2["id"])+"/artifacts", r.key, "", nil)
	t.Errorf("expected 409, got %d. succeeded orgs=%d queries=%d second artifact status=%d body_has_results=%v", w2.Code, orgs, lookups.Load(), a.Code, len(obj["artifacts"].([]any)) > 0)
}

func TestSpecPollMismatchedRemoteID(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 10)
	id := submitVideoTask(t, r.app, r.key)
	ark.queryState.Store(`{"id":"different-job","status":"succeeded","content":{"video_url":"https://cdn.example.invalid/unrelated.mp4"}}`)
	r.other.srv.taskService.PollOnce(t.Context())
	got := readRun(t, r.db, id)
	var artifacts int
	if err := r.db.Raw("SELECT count(*) FROM task_artifacts WHERE task_id=?", id).Scan(&artifacts).Error; err != nil {
		t.Fatal(err)
	}
	if got.Phase == "terminal" || artifacts != 0 {
		t.Fatalf("mismatched remote ID accepted: phase=%s artifacts=%d", got.Phase, artifacts)
	}
}

func TestSpecDisabledWorkflow(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 10)
	delete(r.policy, "org_ids")
	r.configure(t)
	w, _ := createMedia(r, "brand-new-with-v2-disabled", mediaBody)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "Idempotency-Key") || ark.submits.Load() != 0 {
		t.Errorf("fresh legacy submission with Idempotency-Key status=%d upstream creates=%d", w.Code, ark.submits.Load())
	}
}

func TestSpecBindPendingThenCancel(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 10)
	mediaSQL(t, r.db, "ALTER TABLE tasks ADD CONSTRAINT reject_binding CHECK (upstream_task_id <> 'cgt-1')")
	id := submitVideoTask(t, r.app, r.key)
	before := readRun(t, r.db, id)
	if before.ReasonCode != "bind_pending" {
		t.Fatalf("bind pending fixture setup failure %s", before.ReasonCode)
	}
	w, _ := mediaReq(r.other, "DELETE", mediaPath+"/"+id, r.key, "", nil)
	if w.Code != 200 {
		t.Fatalf("cancel request failed %d", w.Code)
	}
	mediaSQL(t, r.db, "ALTER TABLE tasks DROP CONSTRAINT reject_binding")
	ark.queryState.Store(`{"id":"cgt-1","status":"cancelled"}`)
	for range 3 {
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
		r.other.srv.taskService.PollOnce(t.Context())
	}
	var got struct{ UpstreamTaskID, ObservedID, Status string }
	if err := r.db.Raw("SELECT t.upstream_task_id,s.observed_id,t.status FROM tasks t JOIN task_steps s USING(task_id) WHERE t.task_id=?", id).Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	after := readRun(t, r.db, id)
	if got.UpstreamTaskID != "cgt-1" || got.Status != "cancelled" {
		t.Fatalf("receipt stranded. observed=%q bound=%q status=%s reason=%s phase=%s polls=%d", got.ObservedID, got.UpstreamTaskID, got.Status, after.ReasonCode, after.Phase, after.PollCount)
	}
}

func TestSpecReverseMixedRemoteIdentity(t *testing.T) {
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) { io.WriteString(w, `{"id":"same-id"}`) })
	legacyKey, _ := seedUserWithCredit(t, r.app, "legacy@example.com", "500")
	w1, obj1 := createMedia(r, "first-v2", mediaBody)
	if w1.Code != 202 {
		t.Fatalf("v2=%d", w1.Code)
	}
	w2, _ := mediaReq(r.app, "POST", mediaPath, legacyKey, strings.Replace(mediaBody, "sunset", "another org", 1), nil)
	if w2.Code != 409 || strings.Contains(w2.Body.String(), fmt.Sprint(obj1["id"])) {
		t.Fatalf("v2->v1 expected 409, got %d", w2.Code)
	}
}

func TestSpecMultiDeliver(t *testing.T) {
	var callback atomic.Value
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		callback.Store(string(b))
		w.WriteHeader(204)
	}))
	t.Cleanup(hook.Close)
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "POST" {
			io.WriteString(w, `{"task_id":"vidu-job"}`)
			return
		}
		io.WriteString(w, `{"task_id":"vidu-job","state":"success","creations":[{"url":"https://cdn.example.invalid/1","cover_url":"https://cdn.example.invalid/3","duration":8},{"url":"https://cdn.example.invalid/2","last_frame_url":"https://cdn.example.invalid/4","duration":8.5}]}`)
	})
	setupMediaProvider(t, r, "vidu")
	body := fmt.Sprintf(`{"model":"seedance-test","prompt":"blank","n":2,"callback_url":%q}`, hook.URL)
	w, out := createMedia(r, "multi", body)
	if w.Code != 202 {
		t.Fatalf("create=%d", w.Code)
	}
	id := out["id"].(string)
	r.other.srv.taskService.PollOnce(t.Context())
	paths := mediaArtifacts(t, r, id, "video", "video", "cover", "last_frame")
	w, _ = mediaReq(r.app, "GET", mediaPath+"/"+id, r.key, "", nil)
	if !strings.Contains(w.Body.String(), paths[1]) {
		t.Fatalf("get missing second video")
	}
	mediaDeliveryStep(t, r.other.srv.taskService)
	cb, _ := callback.Load().(string)
	if !strings.Contains(cb, paths[1]) {
		t.Errorf("GET has both videos, customer callback includes first=%v second=%v", strings.Contains(cb, paths[0]), strings.Contains(cb, paths[1]))
	}
	replay, _ := createMedia(r, "multi", body)
	if !strings.Contains(replay.Body.String(), paths[1]) {
		t.Errorf("replay %d includes first=%v second=%v", replay.Code, strings.Contains(replay.Body.String(), paths[0]), strings.Contains(replay.Body.String(), paths[1]))
	}
	r.policy["disable_artifact_api"] = true
	r.configure(t)
	replay, _ = createMedia(r, "multi", body)
	if strings.Contains(replay.Body.String(), paths[0]) {
		t.Errorf("rollback replay returned disabled URL instead of legacy first content")
	}
}

func TestSpecCascadeCancelPending(t *testing.T) {
	r := setupMediaCascade(t, 2)
	id := r.create(t)
	w, _ := mediaReq(r.other, "DELETE", mediaPath+"/"+id, r.key, "", nil)
	if w.Code != 200 || readRun(t, r.db, id).Phase != "cancel_pending" {
		t.Fatalf("setup cancellation=%d", w.Code)
	}
	postMediaEvent(t, r.mediaRig, id, "draft-1", "succeeded")
	for range 2 {
		r.other.srv.taskService.PollOnce(t.Context())
	}
	if r.stage2.Load() != 0 {
		t.Fatalf("despite cancellation pending, launched %d enhancement POST(s), final phase=%s", r.stage2.Load(), readRun(t, r.db, id).Phase)
	}
}

func TestSpecStarvedReadyQueue(t *testing.T) {
	var attempts, queries atomic.Int32
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "POST" {
			if attempts.Add(1) <= 4 {
				w.WriteHeader(503)
				return
			}
			io.WriteString(w, `{"id":"ready"}`)
			return
		}
		queries.Add(1)
		io.WriteString(w, `{"id":"ready","status":"running"}`)
	})
	for range 4 {
		id := submitVideoTask(t, r.app, r.key)
		w, _ := mediaReq(r.app, "DELETE", mediaPath+"/"+id, r.key, "", nil)
		if w.Code != 200 || readRun(t, r.db, id).Phase != "cancel_pending" {
			t.Fatal("setup cancellation failed")
		}
	}
	id := submitVideoTask(t, r.app, r.key)
	r.other.srv.taskService.PollConcurrency = 1
	for range 3 {
		r.other.srv.taskService.PollOnce(t.Context())
	}
	if got := readRun(t, r.db, id); got.PollCount == 0 {
		t.Fatalf("bound task behind four unbound cancel_pending tasks starved through 3 scans. reads=%d phase=%s", queries.Load(), got.Phase)
	}
}

func TestSpecR09SharedCapacity(t *testing.T) {
	var requests atomic.Int32
	sent, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
		n := requests.Add(1)
		if n == 1 {
			close(sent)
			<-release
		}
		fmt.Fprintf(w, `{"id":"remote-%d"}`, n)
	})
	defer unblock()
	red := testredis.Start(t)
	for _, app := range []*gin999{r.app, r.other} {
		app.srv.relay.ConfigureCapacity(admission.Policy{Media: 1, Shared: true}, red)
	}
	done := make(chan int, 1)
	go func() { w, _ := createMedia(r, "first", mediaBody); done <- w.Code }()
	select {
	case <-sent:
	case code := <-done:
		t.Fatalf("first=%d", code)
	case <-time.After(5 * time.Second):
		t.Fatal("no execution")
	}
	w, _ := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "second"})
	if w.Code != 429 || requests.Load() != 1 {
		t.Errorf("second=%d upstream=%d", w.Code, requests.Load())
	}
	unblock()
	if code := <-done; code != 202 {
		t.Fatalf("first=%d", code)
	}
	w, _ = mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "third"})
	if w.Code != 202 || requests.Load() != 2 {
		t.Fatalf("third=%d upstream=%d", w.Code, requests.Load())
	}
	w, o := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "second"})
	if w.Code != 202 || o["status"] == "failed" || requests.Load() != 3 {
		t.Errorf("same key retry after 429 once capacity freed status=%d task=%v upstream=%d", w.Code, o["status"], requests.Load())
	}
}

func TestSpecR10SharedRates(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 50)
	red := testredis.Start(t)
	for _, app := range []*gin999{r.app, r.other} {
		app.srv.relay.ConfigureRates(admission.RatePolicy{ProviderRPM: map[string]int{"volcengine": 2}}, red)
	}
	beginRateMinute(t)
	w1, _ := createMedia(r, "rate1", mediaBody)
	w2, _ := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "rate2"})
	w3, _ := createMedia(r, "rate3", mediaBody)
	before := ark.submits.Load()
	if w1.Code != 202 || w2.Code != 202 || w3.Code != 429 || before != 2 {
		t.Errorf("first=%d second=%d third=%d upstream=%d", w1.Code, w2.Code, w3.Code, before)
	}
	// The private fixture may also contain model counters and operation
	// receipts. Count only this provider, including any adjacent minutes.
	scope := sha256.Sum256([]byte("provider:volcengine"))
	keys, err := red.Keys(t.Context(), fmt.Sprintf("laiai:{rate}:v2:%x:*", scope[:16])).Result()
	if err != nil {
		t.Fatal(err)
	}
	var used int
	for _, key := range keys {
		n, err := red.Get(t.Context(), key).Int()
		if err != nil {
			t.Fatal(err)
		}
		used += n
	}
	if len(keys) != 1 || used != 2 {
		t.Errorf("provider minutes=%d used=%d", len(keys), used)
	}
	if err := red.Close(); err != nil {
		t.Fatal(err)
	}
	w4, _ := createMedia(r, "rate4", mediaBody)
	after := ark.submits.Load()
	if w4.Code != 503 || after != 2 || after != before {
		t.Errorf("strict Redis offline got %d, before=%d after=%d", w4.Code, before, after)
	}
	t.Logf("PROVIDER_SAMPLE statuses=%d,%d,%d,%d minutes=%d used=%d before=%d after=%d", w1.Code, w2.Code, w3.Code, w4.Code, len(keys), used, before, after)
}

func TestSpecNativeAmbiguousSubmission(t *testing.T) {
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(503) })
	setupMediaProvider(t, r, "vidu")
	w, o := mediaReq(r.app, "POST", "/ent/v2/text2video", r.key, `{"model":"seedance-test","prompt":"blank"}`, nil)
	if w.Code != 200 {
		t.Fatalf("native status=%d", w.Code)
	}
	id := o["task_id"].(string)
	current := readRun(t, r.db, id)
	_, g := mediaReq(r.app, "GET", "/ent/v2/tasks/"+id+"/creations", r.key, "", nil)
	if current.Phase != "confirming" || o["phase"] != "confirming" || g["phase"] != "confirming" {
		t.Errorf("internal confirming but native POST state=%v GET state=%v, no phase or confirmation cue", o["state"], g["state"])
	}
}

func TestSpecAssetRollbackUnknown(t *testing.T) {
	for _, mode := range []string{"enabled", "paused", "toggle-after-loss"} {
		t.Run(mode, func(t *testing.T) {
			r := setupAssetRig(t)
			r.policy["disable_asset_reuse"] = mode == "paused"
			r.configure(t)
			r.dropResponse.Store(true)
			submit := func(app *gin999) int {
				w, _ := mediaReq(app, "POST", "/v1/video/generations", r.key, r.assetBody("lost"), map[string]string{"Idempotency-Key": "same-unknown"})
				return w.Code
			}
			first := submit(r.app)
			if first < 400 || r.assets.Load() != 1 {
				t.Fatalf("setup first=%d assets=%d", first, r.assets.Load())
			}
			if mode == "toggle-after-loss" {
				r.policy["disable_asset_reuse"] = true
				r.configure(t)
			}
			second := submit(r.other)
			if r.assets.Load() != 1 || r.creates.Load() != 0 {
				t.Errorf("same key and body after unknown asset receipt dispatched again first=%d second=%d assets=%d creates=%d", first, second, r.assets.Load(), r.creates.Load())
			}
		})
	}
}

func TestSpecR01RevokedDuringDispatch(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 10)
	var blocked atomic.Int32
	r.app.srv.taskService.Dispatch = dispatchProbe(func(id string) {
		blocked.Add(1)
		mediaSQL(t, r.peer, "UPDATE api_keys SET status=0 WHERE org_id=?", r.org)
	})
	w, _ := createMedia(r, "revoked-before-network", mediaBody)
	if w.Code != 503 || blocked.Load() != 1 || ark.submits.Load() != 0 {
		t.Fatalf("revocation status=%d calls=%d checks=%d", w.Code, ark.submits.Load(), blocked.Load())
	}
}

func TestSpecMixedCreationWindow(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 1)
	legacy, _ := seedUserWithCredit(t, r.app, "legacy@example.com", "500")
	w1, _ := mediaReq(r.app, "POST", mediaPath, legacy, mediaBody, nil)
	w2, _ := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, nil)
	if w1.Code != 202 || w2.Code != 429 || ark.submits.Load() != 1 {
		t.Fatalf("two processes on one model limit=1 legacy=%d v2=%d calls=%d", w1.Code, w2.Code, ark.submits.Load())
	}
}

func TestSpecNativeListRollback(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 10)
	id := submitVideoTask(t, r.app, r.key)
	postMediaEvent(t, r, id, "cgt-1", "succeeded")
	r.policy["disable_artifact_api"] = true
	r.configure(t)
	w, _ := mediaReq(r.app, "GET", mediaArkPath, r.key, "", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "/artifacts/") || !strings.Contains(w.Body.String(), "/v1/videos/"+id+"/content") {
		t.Errorf("Ark list after rollback code=%d includes disabled URL=%v", w.Code, strings.Contains(w.Body.String(), "/artifacts/"))
	}
}

func TestSpecReplayAfterRollback(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 10)
	first, one := createMedia(r, "retained-rollback", mediaBody)
	delete(r.policy, "org_ids")
	r.configure(t)
	second, two := createMedia(r, "retained-rollback", mediaBody)
	changed, _ := createMedia(r, "retained-rollback", strings.Replace(mediaBody, "sunset", "night", 1))
	legacy, _ := createMedia(r, "", mediaBody)
	if first.Code != 202 || second.Code != 202 || one["id"] != two["id"] || changed.Code != 409 || legacy.Code != 202 || ark.submits.Load() != 2 {
		t.Fatalf("rollback first=%d replay=%d collision=%d new unkeyed=%d upstream=%d", first.Code, second.Code, changed.Code, legacy.Code, ark.submits.Load())
	}
}

func TestSpecRefreshRevalidatesCascade(t *testing.T) {
	r := setupMediaCascade(t, 2)
	expired := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(403) }))
	t.Cleanup(expired.Close)
	id := r.create(t)
	for range 2 {
		r.other.srv.taskService.PollOnce(t.Context())
	}
	if readRun(t, r.db, id).Phase != "bound" || r.stage2.Load() != 1 {
		t.Fatal("stage2 fixture not ready")
	}
	path, sid := signedMediaEvent(t, r.mediaRig, id)
	cb := fmt.Sprintf(`{"task_id":"enhance-1","safety_identifier":%q,"status":"success","result":{"video_url":%q,"resolution":"1080x1080","fps":24}}`, sid, expired.URL)
	w, _ := mediaReq(r.other, "POST", path, "", cb, nil)
	if w.Code != 200 {
		t.Fatalf("stage2 callback %d", w.Code)
	}
	assertTerminal(t, r.mediaRig, id, "succeeded")
	dl := mediaArtifacts(t, r.mediaRig, id, "video")[0]
	r.wrongPixels.Store(true)
	w, _ = mediaReq(r.app, "GET", dl, r.key, "", nil)
	if w.Code == 200 {
		t.Errorf("refresh after 403 accepted a 720x720 replacement for a delivered 1080x1080 artifact, bytes=%d", w.Body.Len())
	}
}

func TestSpecR02ExplicitIdentity(t *testing.T) {
	var model, createPath, queryPath atomic.Value
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "POST" {
			var raw struct{ Model string }
			_ = json.NewDecoder(req.Body).Decode(&raw)
			model.Store(raw.Model)
			createPath.Store(req.URL.Path)
			io.WriteString(w, `{"id":"mapped-job"}`)
			return
		}
		queryPath.Store(req.URL.Path)
		io.WriteString(w, `{"id":"mapped-job","status":"running"}`)
	})
	cfg := map[string]any{"target_type": "volcengine", "auth_type": "bearer", "path_rewrite": map[string]any{"old": "/v1/video/generations", "new": "/create/{model}"}, "poll_path": "/poll/{model}/{task_id}"}
	rule, _ := createTestForwardRule(t, r.app, "pinned alias", "volcengine", "视频", cfg)
	bill := createTestBillingRule(t, r.app, "task-test", 2, 6)
	mediaSQL(t, r.db, `INSERT INTO model_rule_bindings(model,model_alias,billing_rule_id) VALUES ('seedance-test','aliased',?) ON CONFLICT(model) DO UPDATE SET model_alias=excluded.model_alias,billing_rule_id=excluded.billing_rule_id`, bill)
	mediaSQL(t, r.db, `UPDATE channels SET default_forward_rule_id=?,model_mapping='{"seedance-test":"seedance-test"}' WHERE name='ark'`, rule)
	mediaSQL(t, r.db, `UPDATE channel_models SET forward_rule_id=? WHERE model='seedance-test'`, rule)
	r.app = mediaServer(t, r.db, "all")
	w, out := mediaReq(r.app, "POST", "/v1/video/generations", r.key, mediaBody, nil)
	if w.Code != 202 {
		t.Fatalf("submit=%d", w.Code)
	}
	var actual string
	if err := r.db.Raw("SELECT upstream_model FROM tasks WHERE task_id=?", out["id"]).Scan(&actual).Error; err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, r.db, `UPDATE channels SET model_mapping='{"seedance-test":"changed"}' WHERE name='ark'`)
	r.other.srv.taskService.PollOnce(t.Context())
	if model.Load() != "seedance-test" || createPath.Load() != "/create/seedance-test" || actual != "seedance-test" || queryPath.Load() != "/poll/seedance-test/mapped-job" {
		t.Errorf("explicit identity lost: create=%v, body=%v persisted=%s poll=%v", createPath.Load(), model.Load(), actual, queryPath.Load())
	}
}

func TestSpecR10SubTarget(t *testing.T) {
	var sends atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { fmt.Fprintf(w, `{"id":"remote-%d"}`, sends.Add(1)) }))
	t.Cleanup(up.Close)
	r := newMediaRig(t, up.URL, 0)
	allowPrivateForE2ETest(t, r.app)
	w := adminDo(t, r.app, "POST", "/api/v1/channel-configs", map[string]any{"name": "synthetic quota", "provider_type": "volcengine", "base_url": up.URL, "api_key": "synthetic", "rate": 1, "weight": 2}, true)
	var cfg struct{ Data struct{ ID uint64 } }
	if json.Unmarshal(w.Body.Bytes(), &cfg) != nil || cfg.Data.ID == 0 {
		t.Fatalf("config %d", w.Code)
	}
	id := createTestV1Channel(t, r.app, map[string]any{"name": "quota", "provider_type": "high_availability_group", "models": []string{"seedance-test"}, "groups": []string{"default"}, "status": 1, "config": map[string]any{"sub_channels": []uint64{cfg.Data.ID}}})
	mediaSQL(t, r.db, "UPDATE channels SET status=0 WHERE name='ark'")
	mediaSQL(t, r.db, "UPDATE channels SET max_concurrent_tasks=128 WHERE id=?", id)
	mediaSQL(t, r.db, "UPDATE channel_sub_targets SET rpm_limit=2 WHERE channel_id=?", id)
	r.app, r.other = mediaServer(t, r.db, "all"), mediaServer(t, r.peer, "all")
	red := testredis.Start(t)
	for _, app := range []*gin999{r.app, r.other} {
		app.srv.relay.ConfigureRates(admission.RatePolicy{}, red)
	}
	beginRateMinute(t)
	var codes []int
	for i := range 3 {
		w, _ := mediaReq([]*gin999{r.app, r.other}[i%2], "POST", mediaPath, r.key, mediaBody, nil)
		codes = append(codes, w.Code)
	}
	if codes[0] != 202 || codes[1] != 202 || codes[2] != 429 || sends.Load() != 2 {
		t.Fatalf("shared sub target status=%v actual POSTs=%d", codes, sends.Load())
	}
	t.Logf("dual gateways code=%v actual POSTs=%d", codes, sends.Load())
}

func TestSpecM09RejectMalformedInput(t *testing.T) {
	var calls atomic.Int32
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) { fmt.Fprintf(w, `{"id":"remote-%d"}`, calls.Add(1)) })
	setupMediaProvider(t, r, "sora")
	var channelID uint64
	if err := r.db.Raw("SELECT id FROM channels WHERE name='ark'").Scan(&channelID).Error; err != nil {
		t.Fatal(err)
	}
	r.policy["capabilities"] = []map[string]any{{"provider": "sora", "model": "seedance-test", "channel_id": channelID, "channel_config_id": 0, "adapter_version": "sora-v1", "action": "edit", "input": "json", "output": "json", "reference": "url"}}
	r.configure(t)
	for _, extra := range []string{`"parent_id":99`, `"Model":"conflict"`, `"parent_id":null`, `"parent_id":{}`, `"parent_id":" "`, `"PARENT_ID":"ambiguous"`, `"mOdEl":"duplicate"`, `"parent_id":"x/y"`, `"parent_id":"a\u0000b"`, `"parent_id":"a b"`} {
		body := fmt.Sprintf(`{"model":"seedance-test","prompt":"edit","video_url":"https://cdn.example.invalid/in.mp4",%s}`, extra)
		before := calls.Load()
		w, _ := mediaReq(r.app, "POST", mediaPath+"/edits", r.key, body, nil)
		if w.Code != 400 || calls.Load() != before {
			t.Errorf("bad input %s accepted code=%d upstream delta=%d", extra, w.Code, calls.Load()-before)
		}
	}
	w, _ := mediaReq(r.app, "POST", mediaPath+"/edits", r.key, `{"MoDeL":"seedance-test","prompt":"edit","video_url":"https://cdn.example.invalid/in.mp4"}`, nil)
	if w.Code != http.StatusAccepted || calls.Load() != 1 {
		t.Fatalf("single legacy model spelling rejected or duplicate upstream: %d, calls %d", w.Code, calls.Load())
	}
}

func TestMediaNativeConfirmation(t *testing.T) {
	for _, tc := range nativeCases() {
		t.Run(tc.provider+"-"+tc.action, func(t *testing.T) {
			var sends atomic.Int32
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) { sends.Add(1); w.WriteHeader(503) })
			setupMediaProvider(t, r, tc.provider)
			body := `{"model":"seedance-test",` + tc.native + `}`
			h := map[string]string{"Idempotency-Key": "unknown"}
			w, first := mediaReq(r.app, "POST", tc.create, r.key, body, h)
			id := nativePlatformID.FindString(w.Body.String())
			if w.Code != 200 || id == "" || readRun(t, r.db, id).Phase != "confirming" {
				t.Fatalf("native setup: %d %s", w.Code, w.Body.String())
			}
			get, q := mediaReq(r.other, "GET", fmt.Sprintf(tc.query, id), r.key, "", nil)
			replay, again := mediaReq(r.other, "POST", tc.create, r.key, body, h)
			if get.Code != 200 || replay.Code != 200 || sends.Load() != 1 {
				t.Fatalf("get=%d replay=%d upstream=%d", get.Code, replay.Code, sends.Load())
			}
			for _, payload := range []map[string]any{first, q, again} {
				if payload["phase"] != "confirming" || payload["reason_code"] != "acceptance_unknown" {
					t.Fatalf("missing uncertainty %v", payload)
				}
			}
		})
	}
}

func TestMediaNativeMultiDeliver(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		t.Run(fmt.Sprintf("rollback=%v", rollback), func(t *testing.T) {
			var payload atomic.Value
			hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				raw, _ := io.ReadAll(req.Body)
				payload.Store(string(raw))
				w.WriteHeader(204)
			}))
			t.Cleanup(hook.Close)
			var posts atomic.Int32
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "POST" {
					posts.Add(1)
					io.WriteString(w, `{"task_id":"vidu-native"}`)
					return
				}
				io.WriteString(w, `{"task_id":"vidu-native","state":"success","creations":[{"url":"https://cdn.invalid/1?secret","cover_url":"https://cdn.invalid/3?secret","duration":8},{"url":"https://cdn.invalid/2?secret","last_frame_url":"https://cdn.invalid/4?secret","duration":8.5}]}`)
			})
			setupMediaProvider(t, r, "vidu")
			body := fmt.Sprintf(`{"model":"seedance-test","prompt":"wind","n":2,"callback_url":%q}`, hook.URL)
			h := map[string]string{"Idempotency-Key": "native-multi"}
			path := "/ent/v2/text2video"
			first, obj := mediaReq(r.app, "POST", path, r.key, body, h)
			if first.Code != 200 {
				t.Fatalf("native create=%d", first.Code)
			}
			id := fmt.Sprint(obj["task_id"])
			r.other.srv.taskService.PollOnce(t.Context())
			paths := mediaArtifacts(t, r, id, "video", "video", "cover", "last_frame")
			r.policy["disable_artifact_api"] = rollback
			r.configure(t)
			mediaDeliveryStep(t, r.other.srv.taskService)
			cb, _ := payload.Load().(string)
			get, _ := mediaReq(r.app, "GET", "/ent/v2/tasks/"+id+"/creations", r.key, "", nil)
			replay, _ := mediaReq(r.other, "POST", path, r.key, body, h)
			if get.Code != 200 || replay.Code != 200 || posts.Load() != 1 {
				t.Fatalf("get=%d replay=%d upstream=%d", get.Code, replay.Code, posts.Load())
			}
			for name, raw := range map[string]string{"callback": cb, "get": get.Body.String(), "replay": replay.Body.String()} {
				if strings.Contains(raw, "?secret") {
					t.Fatalf("%s leaked source", name)
				}
				if rollback {
					if strings.Contains(raw, "/artifacts/") || !strings.Contains(raw, "/v1/videos/"+id+"/content") {
						t.Fatalf("%s rollback invalid: %s", name, raw)
					}
					continue
				}
				for _, p := range paths {
					if !strings.Contains(raw, p) {
						t.Errorf("%s missing %q", name, p)
					}
				}
			}
		})
	}
}

func TestMediaNativeTerminalReplay(t *testing.T) {
	for _, tc := range nativeCases() {
		t.Run(tc.provider+"-"+tc.action, func(t *testing.T) {
			var sends atomic.Int32
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				switch {
				case req.Method == http.MethodPost:
					sends.Add(1)
					io.WriteString(w, `{"task_id":"original","id":"original","output":{"task_id":"original"}}`)
				case strings.Contains(req.URL.Path, "retrieve"):
					io.WriteString(w, `{"file":{"download_url":"https://cdn.invalid/file?secret"}}`)
				default:
					fmt.Fprintf(w, `{"task_id":"original",%s}`, strings.ReplaceAll(tc.result, "$cdn", "https://cdn.invalid"))
				}
			})
			setupMediaProvider(t, r, tc.provider)
			body := `{"model":"seedance-test",` + tc.native + `}`
			h := map[string]string{"Idempotency-Key": "terminal"}
			w, _ := mediaReq(r.app, "POST", tc.create, r.key, body, h)
			id := nativePlatformID.FindString(w.Body.String())
			if w.Code != 200 || id == "" {
				t.Fatalf("native submit %d", w.Code)
			}
			r.other.srv.taskService.PollOnce(t.Context())
			assertTerminal(t, r, id, "succeeded")
			paths := mediaArtifacts(t, r, id, tc.kinds...)
			w, obj := mediaReq(r.other, "POST", tc.create, r.key, body, h)
			if w.Code != 200 || obj["phase"] != "terminal" || sends.Load() != 1 || strings.Contains(w.Body.String(), "cdn.invalid") {
				t.Fatalf("replay status=%d phase=%v calls=%d", w.Code, obj["phase"], sends.Load())
			}
			for _, path := range paths {
				if !strings.Contains(w.Body.String(), path) {
					t.Errorf("replay missing %s", path)
				}
			}
		})
	}
}

func TestMediaMJConfirmation(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			var sends atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodPost {
					t.Error("must not poll an unconfirmed MJ job")
					w.WriteHeader(404)
					return
				}
				if sends.Add(1) == 1 {
					w.WriteHeader(503)
					return
				}
				io.WriteString(w, `{"code":1,"result":"accepted-mj-job"}`)
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 100)
			setupMJEnv(t, r.app, r.db, up.URL)
			h := map[string]string{"mj-api-secret": r.key}
			if version == 2 {
				r.policy["models"] = map[string]any{"mj_imagine": map[string]any{"create_rpm": 10}}
				r.configure(t)
				h["Idempotency-Key"] = "unknown"
			}
			submit := func(prompt string) map[string]any {
				t.Helper()
				w, o := mediaReq(r.other, "POST", "/mj/submit/imagine", r.key, fmt.Sprintf(`{"prompt":%q}`, prompt), h)
				if w.Code != 200 || o["code"] != float64(1) || !nativePlatformID.MatchString(fmt.Sprint(o["result"])) {
					t.Fatalf("submit %d %v", w.Code, o)
				}
				return o
			}
			first := submit("unknown")
			id := first["result"].(string)
			if first["description"] != "提交确认中" {
				t.Errorf("unconfirmed description %v", first["description"])
			}
			get, q := mediaReq(r.app, "GET", "/mj/task/"+id+"/fetch", r.key, "", nil)
			list, _ := mediaReq(r.app, "POST", "/mj/task/list-by-condition", r.key, fmt.Sprintf(`{"ids":[%q]}`, id), nil)
			var rows []map[string]any
			if get.Code != 200 || list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &rows) != nil || len(rows) != 1 {
				t.Fatalf("MJ read get=%d list=%d", get.Code, list.Code)
			}
			views := []map[string]any{first, q, rows[0]}
			if version == 2 {
				replay := submit("unknown")
				if replay["result"] != id || replay["description"] != "提交确认中" {
					t.Errorf("unconfirmed replay %v", replay)
				}
				views = append(views, replay)
				h["Idempotency-Key"] = "ack"
			}
			for _, view := range views {
				if view["phase"] != "confirming" || view["reason_code"] != "acceptance_unknown" {
					t.Errorf("missing MJ uncertainty %v", view)
				}
			}
			accepted := submit("ack")
			if accepted["description"] != "提交成功" || accepted["phase"] == "confirming" || sends.Load() != 2 {
				t.Fatalf("confirmed MJ create %v, calls=%d", accepted, sends.Load())
			}
		})
	}
}
