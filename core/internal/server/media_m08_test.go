package server

import (
	"context"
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

	"github.com/laiai/laiai-next/core/internal/forward"
	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

const cascadeMediaBody = `{"model":"seedance-test","prompt":"blank frame","resolution":"1080p","ratio":"1:1","fps":24}`

type mediaCascadeRig struct {
	pause              atomic.Bool
	declineEnhancement atomic.Bool
	entered, release   chan struct{}
	*mediaRig
	origin                                  *httptest.Server
	stage1, stage2, deliveries              atomic.Int64
	lost, wrongPixels, wrongFPS, wrongRatio atomic.Bool
	s1body, s2body, delivery                atomic.Value
	eid                                     string
}

func setupMediaCascade(t *testing.T, slots int) *mediaCascadeRig {
	t.Helper()
	r := &mediaCascadeRig{entered: make(chan struct{}), release: make(chan struct{})}
	r.origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		switch {
		case req.URL.Path == "/webhook":
			if strings.Contains(string(raw), `"status":"succeeded"`) {
				r.deliveries.Add(1)
				r.delivery.Store(string(raw))
			}
			w.WriteHeader(204)
		case req.URL.Path == "/enhanced":
			io.WriteString(w, "final enhanced fixture")
		case req.Method == "POST" && strings.HasPrefix(req.URL.Path, "/api/v1/tools/"):
			if req.Header.Get("Authorization") != "Bearer enhance-key" {
				t.Error("wrong stage2 account")
			}
			r.s2body.Store(string(raw))
			n := r.stage2.Add(1)
			if r.declineEnhancement.Swap(false) {
				w.Header().Set("X-Task-Accepted", "false")
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if r.lost.Swap(false) {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
				return
			}
			fmt.Fprintf(w, `{"task_id":"enhance-%d","status":"pending"}`, n)
		case req.Method == "POST":
			if req.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
				t.Error("wrong stage1 account")
			}
			r.s1body.Store(string(raw))
			fmt.Fprintf(w, `{"id":"draft-%d"}`, r.stage1.Add(1))
		case strings.HasPrefix(req.URL.Path, "/api/v1/tasks/"):
			size := "1080x1080"
			if r.wrongPixels.Load() {
				size = "720x720"
			} else if r.wrongRatio.Load() {
				size = "1920x1080"
			}
			fps := 24
			if r.wrongFPS.Load() {
				fps = 15
			}
			fmt.Fprintf(w, `{"task_id":"enhance-1","status":"success","result":{"video_url":"http://%s/enhanced?sig=private","resolution":%q,"fps":%d}}`, req.Host, size, fps)
		default:
			if r.pause.Swap(false) {
				close(r.entered)
				<-r.release
				io.WriteString(w, `{"id":"draft-1","status":"failed"}`)
				return
			}
			io.WriteString(w, `{"id":"draft-1","status":"succeeded","content":{"video_url":"https://example.invalid/hidden?sig=private"},"usage":{"completion_tokens":100}}`)
		}
	}))
	t.Cleanup(r.origin.Close)
	r.mediaRig = newMediaRig(t, r.origin.URL, 500)
	w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "enhance", "provider": "volcengine_media_enhance", "base_url": r.origin.URL, "api_key": "enhance-key", "models": []string{"vve-ft"},
	})
	if w.Code != 201 {
		t.Fatalf("enhance channel %d", w.Code)
	}
	cfg := map[string]any{
		"target_type": "volcengine", "auth_type": "bearer", "is_cascade": true, "cascade_engine": "volc", "cascade_version": 2,
		"path_rewrite":      map[string]any{"old": "/v1/video/generations", "new": "/api/v3/contents/generations/tasks"},
		"path_passthrough":  []string{"/api/v3/contents/generations/tasks"},
		"poll_path":         "/api/v3/contents/generations/tasks/" + string('$') + "{task_id}",
		"res_short_edge_px": map[string]int{"720p@1:1": 960},
		"res_enhance":       map[string]string{"1080p": "fast", "720p": "pro"},
		"res_base":          map[string]string{"1080p": "720p", "720p": "720p"},
		"res_scene":         "aigc", "crop_coords_480p": []int{0, 1, 2, 3},
		"res_enhance_enabled": map[string]bool{"1080p": true, "720p": false},
	}
	if slots > 0 {
		cfg["res_concurrency"] = map[string]int{"1080p@1:1": slots}
	}
	rule, eid := createTestForwardRule(t, r.app, "cascade PG", "volcengine", "视频", cfg)
	r.eid = eid
	mediaSQL(t, r.db, "UPDATE channels SET max_concurrent_tasks=2048,default_forward_rule_id=? WHERE name='ark'", rule)
	mediaSQL(t, r.db, "UPDATE channel_models SET forward_rule_id=? WHERE model='seedance-test'", rule)
	setupMediaProvider(t, r.mediaRig, "volcengine")
	r.other = mediaServer(t, r.peer, "all")
	var raw string
	if err := r.db.Raw("SELECT config_json FROM forward_rules WHERE eid=?", eid).Scan(&raw).Error; err != nil {
		t.Fatal(err)
	}
	resolved, err := forward.ParseForwardConfig(raw, "视频", "/v1/video/generations", eid, rule, "cascade PG", "seedance-test")
	if err != nil || resolved.CropCoords480p == nil || *resolved.CropCoords480p != [4]uint32{0, 1, 2, 3} || resolved.ResScene != "aigc" {
		t.Fatalf("admin round trip: %+v %v", resolved, err)
	}
	return r
}
func (r *mediaCascadeRig) create(t *testing.T) string {
	t.Helper()
	body := strings.TrimSuffix(cascadeMediaBody, "}") + fmt.Sprintf(`,"callback_url":%q}`, r.origin.URL+"/webhook")
	w, obj := mediaReq(r.app, "POST", "/v1/video/generations", r.key, body, map[string]string{"Idempotency-Key": "cascade"})
	if w.Code != 202 {
		t.Fatalf("submit %d %s", w.Code, w.Body.String())
	}
	var raw map[string]any
	if r.s1body.Load() == nil || json.Unmarshal([]byte(r.s1body.Load().(string)), &raw) != nil || raw["resolution"] != "720p" {
		t.Fatalf("stage1 target=%v", raw["resolution"])
	}
	return obj["id"].(string)
}
func (r *mediaCascadeRig) count(t *testing.T, q string, want int, args ...any) {
	t.Helper()
	var n int
	if err := r.db.Raw(q, args...).Scan(&n).Error; err != nil || n != want {
		t.Fatalf("%s=%d want=%d %v", q, n, want, err)
	}
}

// Only the order of initial routes is deterministic. Credentials, capacity,
// declarations and response decisions still use the real task service.
type mediaRouteOrder struct {
	task.Gate
	db                      *gorm.DB
	first, second, enhancer uint64
}

func (g mediaRouteOrder) PickRoutedChannel(ctx context.Context, key *identity.APIKey, model string, attempt int, excluded, failed map[uint64]bool) (*relay.Channel, error) {
	id := g.first
	if model == "vve-ft" {
		id = g.enhancer
	} else if attempt > 0 {
		id = g.second
	}
	if id == 0 || excluded[id] {
		return nil, relay.ErrNoChannel
	}
	return relay.LoadChannelForID(g.db.WithContext(ctx), id)
}
func (r *mediaRig) forceOrder(t *testing.T, first, second string) {
	t.Helper()
	s := r.app.srv.taskService
	g := mediaRouteOrder{Gate: s.Gate, db: r.db}
	for name, dest := range map[string]*uint64{first: &g.first, second: &g.second, "enhance": &g.enhancer} {
		if err := r.db.Raw("SELECT id FROM channels WHERE name=?", name).Scan(dest).Error; err != nil {
			t.Fatal(err)
		}
	}
	if g.first == 0 || g.second == 0 {
		t.Fatal("missing routes")
	}
	s.Gate = g
}

func TestM08Cascade(t *testing.T) {
	t.Run("declined enhancement retries on poll schedule", func(t *testing.T) {
		r := setupMediaCascade(t, 1)
		id := r.create(t)
		worker := r.other.srv.taskService
		worker.PollOnce(t.Context())
		r.declineEnhancement.Store(true)
		worker.PollOnce(t.Context())
		var delay float64
		err := r.db.Raw(`SELECT extract(epoch FROM next_due-clock_timestamp()) FROM task_runs
			WHERE task_id=? AND phase='reserved' AND stage=2 AND reason_code='enhancement_waiting'
			  AND lease_until IS NULL AND lease_owner=''`, id).Row().Scan(&delay)
		if err != nil || delay > 5 || r.stage2.Load() != 1 {
			t.Fatalf("enhancement attempts=%d delay=%.3fs err=%v", r.stage2.Load(), delay, err)
		}
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=now() WHERE task_id=?", id)
		worker.PollOnce(t.Context())
		if run := readRun(t, r.db, id); run.Phase != "bound" || r.stage1.Load() != 1 || r.stage2.Load() != 2 {
			t.Fatalf("stage=%s draft=%d enhancement=%d", run.Phase, r.stage1.Load(), r.stage2.Load())
		}
	})
	t.Run("rule migration preview", func(t *testing.T) {
		r := setupMediaCascade(t, 2)
		legacy, _ := createTestForwardRule(t, r.app, "legacy mixed units", "volcengine", "视频", map[string]any{
			"is_cascade": true, "res_limit": map[string]int{"720p@1:1": 960}, "res_limit_fallback": "fast",
		})
		var typed uint64
		if err := r.db.Raw("SELECT id FROM forward_rules WHERE eid=?", r.eid).Scan(&typed).Error; err != nil || typed == 0 {
			t.Fatal("missing typed rule")
		}
		for _, id := range []uint64{legacy, typed} {
			url := fmt.Sprintf("/api/admin/forward-rules/%d/cascade-preview", id)
			if w, _ := mediaReq(r.app, "GET", url, r.key, "", nil); w.Code < 400 {
				t.Fatal("data plane key read migration details")
			}
			var before, after string
			read := func(dest *string) {
				if err := r.db.Raw("SELECT config_json FROM forward_rules WHERE id=?", id).Scan(dest).Error; err != nil {
					t.Fatal(err)
				}
			}
			read(&before)
			w, view := r.app.doAdmin(t, "GET", url, nil)
			if w.Code != 200 {
				t.Fatalf("preview %d", w.Code)
			}
			read(&after)
			if before != after {
				t.Fatal("preview migrated an ambiguous rule")
			}
			if id == legacy {
				if view["version"] != float64(1) || view["legacy_fallback"] != "fast" || fmt.Sprint(view["ambiguous_limits"]) != "map[720p@1:1:960]" || view["res_short_edge_px"] != nil {
					t.Fatalf("legacy preview %v", view)
				}
			} else if view["version"] != float64(2) || view["ambiguous_limits"] != nil || view["res_scene"] != "aigc" || fmt.Sprint(view["crop_coords_480p"]) != "[0 1 2 3]" || fmt.Sprint(view["res_short_edge_px"]) != "map[720p@1:1:960]" || fmt.Sprint(view["res_concurrency"]) != "map[1080p@1:1:2]" {
				t.Fatalf("typed preview %v", view)
			}
		}
	})

	for _, mode := range []string{"declined", "ambiguous", "full"} {
		t.Run("replan "+mode, func(t *testing.T) {
			r := setupMediaCascade(t, 1)
			if mode == "full" {
				w, _ := mediaReq(r.app, "POST", "/v1/video/generations", r.key, cascadeMediaBody, nil)
				if w.Code != 202 {
					t.Fatalf("occupy %d", w.Code)
				}
			}
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				if mode != "ambiguous" {
					w.Header().Set("X-Task-Accepted", "false")
				}
				w.WriteHeader(503)
			}))
			t.Cleanup(up.Close)
			w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
				"name": "first", "provider": "volcengine", "base_url": up.URL, "api_key": "first-secret", "models": []string{"seedance-test"},
			})
			if w.Code != 201 {
				t.Fatalf("route %d", w.Code)
			}
			r.forceOrder(t, "first", "ark")
			w, obj := mediaReq(r.app, "POST", "/v1/video/generations", r.key, cascadeMediaBody, nil)
			if calls.Load() != 1 {
				t.Fatalf("initial calls=%d", calls.Load())
			}
			if mode == "full" {
				if w.Code != 429 || r.stage1.Load() != 1 {
					t.Fatalf("bypassed fallback slot %d calls=%d", w.Code, r.stage1.Load())
				}
				return
			}
			if w.Code != 202 {
				t.Fatalf("submit %d %s", w.Code, w.Body.String())
			}
			id := obj["id"].(string)
			if mode == "ambiguous" {
				if r.stage1.Load() != 0 || readRun(t, r.db, id).Phase != "confirming" {
					t.Fatal("ambiguous dispatch retried")
				}
				return
			}
			r.other.srv.taskService.PollOnce(t.Context())
			run := readRun(t, r.db, id)
			if run.Phase != "reserved" || run.Stage != 2 {
				t.Fatalf("fallback draft delivered or stalled %+v", run)
			}
			r.count(t, "SELECT count(*) FROM task_runs WHERE task_id=? AND cascade_bucket<>''", 1, id)
			r.count(t, "SELECT count(*) FROM task_artifacts WHERE task_id=? AND visibility='customer'", 0, id)
			r.other.srv.taskService.PollOnce(t.Context())
			r.other.srv.taskService.PollOnce(t.Context())
			assertTerminal(t, r.mediaRig, id, task.StatusSucceeded)
			r.count(t, "SELECT count(*) FROM task_steps WHERE task_id=? AND confirmation='rejected'", 1, id)
			r.count(t, "SELECT count(*) FROM task_steps WHERE task_id=? AND confirmation='accepted'", 2, id)
			if r.stage1.Load() != 1 || r.stage2.Load() != 1 {
				t.Fatalf("fallback created %d+%d", r.stage1.Load(), r.stage2.Load())
			}
		})
	}
	t.Run("pause new enhancement only", func(t *testing.T) {
		r := setupMediaCascade(t, 2)
		id := r.create(t)
		r.policy["pause_enhancement"] = true
		r.configure(t)
		w, _ := mediaReq(r.app, "POST", "/v1/video/generations", r.key, cascadeMediaBody, nil)
		if w.Code != 503 || r.stage1.Load() != 1 {
			t.Fatalf("pause %d submits=%d", w.Code, r.stage1.Load())
		}
		for range 3 {
			r.other.srv.taskService.PollOnce(t.Context())
		}
		assertTerminal(t, r.mediaRig, id, task.StatusSucceeded)
	})
	t.Run("fractional fps", func(t *testing.T) {
		r := setupMediaCascade(t, 1)
		body := strings.Replace(cascadeMediaBody, `"fps":24`, `"fps":23.976`, 1)
		w, _ := mediaReq(r.app, "POST", "/v1/video/generations", r.key, body, nil)
		if w.Code != 422 || r.stage1.Load() != 0 {
			t.Fatalf("would truncate frame rate %d sends=%d", w.Code, r.stage1.Load())
		}
	})
	t.Run("equivalent ratio uses same slot", func(t *testing.T) {
		r := setupMediaCascade(t, 1)
		r.create(t)
		for _, ratio := range []string{"2:2", "001:001"} {
			body := strings.Replace(cascadeMediaBody, "1:1", ratio, 1)
			w, _ := mediaReq(r.app, "POST", "/v1/video/generations", r.key, body, nil)
			if w.Code != 429 || r.stage1.Load() != 1 {
				t.Errorf("ratio %q bypasses capacity status=%d sends=%d", ratio, w.Code, r.stage1.Load())
			}
		}
	})
	for _, mode := range []string{"signed draft", "lost response", "failed binding", "terminal rollback", "stale worker", "pixels", "fps", "aspect ratio"} {
		t.Run(mode, func(t *testing.T) {
			r := setupMediaCascade(t, 2)
			id := r.create(t)
			if mode == "signed draft" {
				path, sid := signedMediaEvent(t, r.mediaRig, id)
				for range 2 {
					w, _ := mediaReq(r.other, "POST", path, "", fmt.Sprintf(`{"id":"draft-1","status":"succeeded","safety_identifier":%q,"content":{"video_url":"https://example.invalid/hidden?sig=private"},"usage":{"completion_tokens":100}}`, sid), nil)
					if w.Code != 200 {
						t.Fatalf("draft callback=%d %s", w.Code, w.Body.String())
					}
				}
			} else if mode == "stale worker" {
				r.pause.Store(true)
				done := make(chan struct{})
				go func() { r.app.srv.taskService.PollOnce(t.Context()); close(done) }()
				select {
				case <-r.entered:
				case <-time.After(5 * time.Second):
					close(r.release)
					t.Fatal("draft HTTP not reached")
				}
				mediaSQL(t, r.db, "UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
				r.other.srv.taskService.PollOnce(t.Context())
				before := readRun(t, r.db, id)
				close(r.release)
				<-done
				if after := readRun(t, r.db, id); after != before {
					t.Fatalf("stale poll mutated replacement: %+v %+v", before, after)
				}
			} else {
				r.app.srv.taskService.PollOnce(t.Context())
			}
			step := readRun(t, r.db, id)
			if step.Stage != 2 || step.Phase != "reserved" || r.stage2.Load() != 0 {
				t.Fatalf("draft acquired wrong state %+v or enhanced early %d", step, r.stage2.Load())
			}
			w, _ := mediaReq(r.app, "GET", mediaPath+"/"+id, r.key, "", nil)
			if w.Code != 200 || strings.Contains(w.Body.String(), "hidden") || strings.Contains(w.Body.String(), "result_url") {
				t.Fatalf("draft leaked %s", w.Body.String())
			}
			r.count(t, "SELECT count(*) FROM task_artifacts WHERE task_id=? AND visibility='internal'", 1, id)
			r.count(t, "SELECT count(*) FROM task_artifacts WHERE task_id=? AND visibility='customer'", 0, id)
			r.count(t, "SELECT count(*) FROM task_events WHERE kind='terminal'", 0)
			if mode == "lost response" {
				r.lost.Store(true)
			}
			if mode == "failed binding" {
				mediaSQL(t, r.db, `ALTER TABLE tasks ADD CONSTRAINT no_s2_bind CHECK (upstream_task_id NOT LIKE 'enhance-%')`)
			}
			if mode == "stale worker" {
				mediaSQL(t, r.db, "UPDATE task_runs SET lease_owner='lost-process',lease_epoch=lease_epoch+1,lease_until=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
			}
			if mode == "terminal rollback" {
				mediaSQL(t, r.db, `ALTER TABLE task_events ADD CONSTRAINT no_s2_terminal CHECK (kind<>'terminal')`)
			}
			if mode == "pixels" {
				r.wrongPixels.Store(true)
			}
			if mode == "fps" {
				r.wrongFPS.Store(true)
			}
			if mode == "aspect ratio" {
				r.wrongRatio.Store(true)
			}

			var wg sync.WaitGroup
			for _, app := range []*gin999{r.app, r.other} {
				wg.Go(func() { app.srv.taskService.PollOnce(t.Context()) })
			}
			wg.Wait()
			if r.stage2.Load() != 1 {
				t.Fatalf("enhancer requests=%d", r.stage2.Load())
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(r.s2body.Load().(string)), &body); err != nil || body["mode"] != "fast" || body["scene"] != "aigc" || body["resolution"] != "1080p" || body["fps"] != float64(24) || !strings.Contains(fmt.Sprint(body["video_url"]), "hidden") {
				t.Fatal("incorrect enhancement request")
			}
			if mode == "lost response" {
				for range 3 {
					r.app.srv.taskService.PollOnce(t.Context())
				}
				if got := readRun(t, r.db, id); got.Phase != "confirming" || r.stage2.Load() != 1 {
					t.Fatalf("unknown accepted=%+v sends=%d", got, r.stage2.Load())
				}
				// An authenticated provider event can bind an existing intent.
				path, sid := signedMediaEvent(t, r.mediaRig, id)
				w, _ := mediaReq(r.other, "POST", path, "", fmt.Sprintf(`{"task_id":"enhance-1","safety_identifier":%q,"status":"running"}`, sid), nil)
				if w.Code != 200 {
					t.Fatalf("bind confirmation=%d", w.Code)
				}
			}
			if mode == "failed binding" {
				mediaSQL(t, r.db, "ALTER TABLE tasks DROP CONSTRAINT no_s2_bind")
			}
			r.other.srv.taskService.PollOnce(t.Context())
			if mode == "terminal rollback" {
				r.count(t, "SELECT count(*) FROM task_events WHERE kind='terminal'", 0)
				r.count(t, "SELECT count(*) FROM task_artifacts WHERE visibility='customer'", 0)
				mediaSQL(t, r.db, "ALTER TABLE task_events DROP CONSTRAINT no_s2_terminal")
				mediaSQL(t, r.db, "UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second',next_due=clock_timestamp() WHERE task_id=?", id)
			}
			fresh := mediaServer(t, r.peer, "worker").srv.taskService
			fresh.PollOnce(t.Context())
			if r.stage1.Load() != 1 || r.stage2.Load() != 1 {
				t.Fatalf("duplicate remote post %d/%d", r.stage1.Load(), r.stage2.Load())
			}
			r.count(t, "SELECT count(*) FROM task_steps WHERE task_id=? AND confirmation='accepted' AND upstream_id IN ('draft-1','enhance-1')", 2, id)
			if mode == "pixels" || mode == "fps" || mode == "aspect ratio" {
				assertTerminal(t, r.mediaRig, id, task.StatusFailed)
				r.count(t, "SELECT count(*) FROM task_artifacts WHERE visibility='customer'", 0)
				return
			}
			assertTerminal(t, r.mediaRig, id, task.StatusSucceeded)
			path := mediaArtifacts(t, r.mediaRig, id, "video")[0]
			w, _ = mediaReq(r.app, "GET", path, r.key, "", nil)
			if w.Code != 200 || w.Body.String() != "final enhanced fixture" {
				t.Fatalf("delivery bytes=%d %q", w.Code, w.Body.String())
			}
			mediaDeliveryStep(t, fresh)
			if r.deliveries.Load() != 1 || strings.Contains(r.delivery.Load().(string), "hidden") || strings.Contains(r.delivery.Load().(string), "private") {
				t.Fatal("customer received a draft or duplicate terminal")
			}
			t.Log("stages=2 creates=1+1 terminal=1 customer artifacts=1 internal drafts=1")
		})
	}
	t.Run("typed resolution limits", func(t *testing.T) {
		for _, cfg := range []string{
			`{"is_cascade":true,"cascade_version":2,"res_base":{"1080p":"fast"}}`,
			`{"is_cascade":true,"cascade_version":2,"res_limit":{"720p@1:1":960}}`,
			`{"is_cascade":true,"cascade_version":2,"res_concurrency":{"1080p":-1}}`,
			`{"is_cascade":true,"cascade_version":2,"res_concurrency":{"1080p@1:1":2,"1080p@2:2":3}}`,
			`{"is_cascade":true,"cascade_version":2,"res_limit_fallback":"pro"}`,
		} {
			if err := forward.ValidateConfigJSON(cfg); err == nil {
				t.Errorf("invalid typed config accepted %s", cfg)
			}
		}
		r := setupMediaCascade(t, 0)
		mediaSQL(t, r.db, `INSERT INTO tasks(task_id,org_id,api_key_id,channel_id,model,provider,status,forward_rule_eid)
            SELECT 'old-'||n,?,1,id,'seedance-test','volcengine','queued',? FROM channels CROSS JOIN generate_series(1,959)n WHERE name='ark'`, r.org, r.eid)
		for _, path := range []string{"/v1/video/generations", "/api/v3/contents/generations/tasks"} {
			w, _ := mediaReq(r.app, "POST", path, r.key, strings.Replace(cascadeMediaBody, "1080p", "720p", 1), nil)
			if w.Code >= 300 || !strings.Contains(r.s1body.Load().(string), `"resolution":"720p"`) {
				t.Fatalf("pixel hint interpreted as queue limit %d", w.Code)
			}
		}
	})
	t.Run("atomic slots", func(t *testing.T) {
		r := setupMediaCascade(t, 2)
		var accepted atomic.Int64
		var wg sync.WaitGroup
		for i := range 20 {
			wg.Go(func() {
				w, _ := mediaReq([]*gin999{r.app, r.other}[i%2], "POST", "/v1/video/generations", r.key, cascadeMediaBody, nil)
				if w.Code == 202 {
					accepted.Add(1)
				} else if w.Code != 429 {
					t.Errorf("slot response=%d", w.Code)
				}
			})
		}
		wg.Wait()
		if accepted.Load() != 2 || r.stage1.Load() != 2 {
			t.Fatalf("slot capacity=2 accepted=%d sent=%d", accepted.Load(), r.stage1.Load())
		}
	})
	t.Run("draft ownership status and credential", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 500)
		active := submitVideoTask(t, r.app, r.key)
		try := func(id string, want int) {
			w, _ := mediaReq(r.app, "POST", mediaPath, r.key, fmt.Sprintf(`{"model":"seedance-test","draft_task_id":%q,"prompt":"finish"}`, id), nil)
			if w.Code != want {
				t.Errorf("draft response=%d want=%d", w.Code, want)
			}
		}
		try(active, 409)
		postMediaEvent(t, r, active, "cgt-1", "succeeded")
		try(active, 400)
		other, _ := seedUserWithCredit(t, r.app, "draft-other@example.com", "20")
		original := r.key
		r.key = other
		try(active, 404)
		r.key = original
		mediaSQL(t, r.db, `UPDATE tasks SET request_meta_json=(request_meta_json::jsonb||'{"draft":true}'::jsonb)::text WHERE task_id=?`, active)
		mediaSQL(t, r.db, "UPDATE api_keys SET model_limits='seedance-test' WHERE key_hash=?", identity.KeyHash(r.key))
		mediaSQL(t, r.db, "UPDATE tasks SET model='restricted-draft' WHERE task_id=?", active)
		try(active, 404)
		mediaSQL(t, r.db, "UPDATE tasks SET model='seedance-test' WHERE task_id=?", active)
		mediaSQL(t, r.db, "UPDATE channel_credentials SET status=0")
		mediaSQL(t, r.db, "UPDATE channels SET credential_enc=''")
		try(active, 503)
		if ark.submits.Load() != 1 {
			t.Fatalf("invalid drafts generated %d requests", ark.submits.Load()-1)
		}
	})
}
