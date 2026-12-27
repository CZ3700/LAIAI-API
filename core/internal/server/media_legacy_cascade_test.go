package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func legacyCascadeRig(t *testing.T) *mediaCascadeRig {
	t.Helper()
	r := setupMediaCascade(t, 0)
	delete(r.policy, "org_ids")
	r.configure(t)
	mediaSQL(t, r.db, "UPDATE forward_rules SET config_json=(config_json::jsonb - 'cascade_version' - 'res_short_edge_px' - 'res_concurrency')::text WHERE eid=?", r.eid)
	r.app = mediaServer(t, r.db, "all")
	r.other = mediaServer(t, r.peer, "all")
	return r
}
func (r *mediaCascadeRig) submitLegacy(t *testing.T) string {
	t.Helper()
	w, obj := mediaReq(r.app, "POST", "/v1/video/generations", r.key, cascadeMediaBody, nil)
	if w.Code != 202 {
		t.Fatalf("legacy create %d %s", w.Code, w.Body.String())
	}
	id := fmt.Sprint(obj["id"])
	r.count(t, "SELECT count(*) FROM tasks WHERE workflow_version=1 AND task_id=? AND request_meta_json::jsonb->'cascade' IS NOT NULL", 1, id)
	return id
}
func (r *mediaCascadeRig) dueLegacy(t *testing.T, id string) {
	t.Helper()
	mediaSQL(t, r.db, "UPDATE tasks SET updated_at=clock_timestamp()-interval '5 seconds' WHERE task_id=?", id)
	r.other.srv.taskService.PollOnce(t.Context())
}
func (r *mediaCascadeRig) legacyView(t *testing.T, id string) map[string]any {
	t.Helper()
	w, obj := mediaReq(r.app, "GET", mediaPath+"/"+id, r.key, "", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "hidden") {
		t.Fatalf("legacy task invalid or leaked a private draft: status=%d", w.Code)
	}
	return obj
}
func (r *mediaCascadeRig) interceptLegacy(t *testing.T, hook func(*http.Request, http.RoundTripper) (*http.Response, error)) {
	t.Helper()
	client := r.app.srv.taskService.Client
	old := client.Transport
	next := old
	if next == nil {
		next = http.DefaultTransport
	}
	client.Transport = mediaRoundTrip(func(req *http.Request) (*http.Response, error) { return hook(req, next) })
	t.Cleanup(func() { client.Transport = old })
}
func TestMediaLegacyCascade(t *testing.T) {
	t.Run("ambiguous request never repeated", func(t *testing.T) {
		r := legacyCascadeRig(t)
		id := r.submitLegacy(t)
		r.lost.Store(true)
		r.app.srv.taskService.PollOnce(t.Context())
		for range 3 {
			r.dueLegacy(t, id)
		}
		view := r.legacyView(t, id)
		if r.stage2.Load() != 1 || view["phase"] != "confirming" || view["reason_code"] != "acceptance_unknown" || view["result_url"] != nil {
			t.Fatalf("ambiguous enhancement creates=%d phase=%v reason=%v", r.stage2.Load(), view["phase"], view["reason_code"])
		}
		mediaSQL(t, r.db, "UPDATE tasks SET submitted_at=clock_timestamp()-interval '2 hours' WHERE task_id=?", id)
		r.dueLegacy(t, id)
		if r.legacyView(t, id)["status"] != "failed" || r.stage2.Load() != 1 {
			t.Fatal("expired unknown enhancement was resent or not closed")
		}
	})
	t.Run("known remote outlives provider hint", func(t *testing.T) {
		r := legacyCascadeRig(t)
		id := r.submitLegacy(t)
		r.app.srv.taskService.PollOnce(t.Context())
		mediaSQL(t, r.db, "UPDATE tasks SET request_meta_json=jsonb_set(request_meta_json::jsonb, '{cascade,s2_submitted_at}', '1')::text WHERE task_id=?", id)
		r.dueLegacy(t, id)
		if got := r.legacyView(t, id)["status"]; r.stage2.Load() != 1 || got != "succeeded" {
			t.Errorf("known receipt discarded sends=%d status=%v", r.stage2.Load(), got)
		}
		r.count(t, "SELECT count(*) FROM task_remote_owners WHERE task_id=?", 2, id)
	})
	t.Run("durable receipt survives failed metadata backfill", func(t *testing.T) {
		r := legacyCascadeRig(t)
		id := r.submitLegacy(t)
		mediaSQL(t, r.db, `ALTER TABLE tasks ADD CONSTRAINT pause_s2_binding CHECK (coalesce(request_meta_json::jsonb #>> '{cascade,s2_task_id}', '')='')`)
		r.app.srv.taskService.PollOnce(t.Context())
		mediaSQL(t, r.db, "ALTER TABLE tasks DROP CONSTRAINT pause_s2_binding")
		r.dueLegacy(t, id)
		if got := r.legacyView(t, id)["status"]; r.stage2.Load() != 1 || got != "succeeded" {
			t.Errorf("receipt not restored sends=%d status=%v", r.stage2.Load(), got)
		}
		r.count(t, "SELECT count(*) FROM task_remote_owners WHERE task_id=? AND stage=2 AND upstream_id='enhance-1'", 1, id)
	})
	t.Run("cancellation during accepted enhancement keeps polling that ID", func(t *testing.T) {
		r := legacyCascadeRig(t)
		id := r.submitLegacy(t)
		r.app.srv.taskService.PollOnce(t.Context())
		w, view := mediaReq(r.other, "DELETE", mediaPath+"/"+id, r.key, "", nil)
		if w.Code != 200 || view["phase"] != "cancel_pending" {
			t.Errorf("cancel=%d phase=%v status=%v", w.Code, view["phase"], view["status"])
		}
		r.dueLegacy(t, id)
		if got := r.legacyView(t, id)["status"]; got != "succeeded" || r.stage2.Load() != 1 {
			t.Fatalf("in-flight result lost status=%v attempts=%d", got, r.stage2.Load())
		}
	})
	t.Run("mismatched enhancement receipt never delivers", func(t *testing.T) {
		r := legacyCascadeRig(t)
		id := r.submitLegacy(t)
		r.app.srv.taskService.PollOnce(t.Context())
		r.interceptLegacy(t, func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
			if strings.HasPrefix(req.URL.Path, "/api/v1/tasks/") {
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"task_id":"another","status":"success","result":{"video_url":"https://invalid.example/other"}}`))}, nil
			}
			return next.RoundTrip(req)
		})
		mediaSQL(t, r.db, "UPDATE tasks SET updated_at=clock_timestamp()-interval '5 seconds' WHERE task_id=?", id)
		r.app.srv.taskService.PollOnce(t.Context())
		if view := r.legacyView(t, id); view["status"] != "running" || view["result_url"] != nil {
			t.Fatal("unrelated receipt delivered")
		}
		r.dueLegacy(t, id)
		if r.legacyView(t, id)["status"] != "succeeded" || r.stage2.Load() != 1 {
			t.Fatal("valid receipt not delivered after mismatch")
		}
	})
	t.Run("private receipt survives terminal write failure", func(t *testing.T) {
		r := legacyCascadeRig(t)
		id := r.submitLegacy(t)
		r.app.srv.taskService.PollOnce(t.Context())
		mediaSQL(t, r.db, "ALTER TABLE tasks ADD CONSTRAINT pause_s2_complete CHECK (status<>'succeeded')")
		r.dueLegacy(t, id)
		r.count(t, `SELECT count(*) FROM tasks WHERE task_id=? AND status='running' AND request_meta_json::jsonb #>> '{cascade,s2_task_id}'='enhance-1'`, 1, id)
		mediaSQL(t, r.db, "ALTER TABLE tasks DROP CONSTRAINT pause_s2_complete")
		r.dueLegacy(t, id)
		r.count(t, `SELECT count(*) FROM tasks WHERE task_id=? AND status='succeeded' AND request_meta_json NOT LIKE '%s2_task_id%' AND request_meta_json NOT LIKE '%hidden%'`, 1, id)
		if r.stage2.Load() != 1 {
			t.Fatal("settlement failure repeated creation")
		}
	})
	t.Run("rotated account cannot receive legacy polls", func(t *testing.T) {
		r := legacyCascadeRig(t)
		id := r.submitLegacy(t)
		r.app.srv.taskService.PollOnce(t.Context())
		var reads atomic.Int32
		mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { reads.Add(1); w.WriteHeader(503) }))
		t.Cleanup(mirror.Close)
		mediaSQL(t, r.db, "UPDATE channels SET base_url=? WHERE name='enhance'", mirror.URL)
		r.dueLegacy(t, id)
		if reads.Load() != 0 || r.legacyView(t, id)["status"] != "running" {
			t.Fatal("dispatched query to a rotated account")
		}
		mediaSQL(t, r.db, "UPDATE channels SET base_url=? WHERE name='enhance'", r.origin.URL)
		r.dueLegacy(t, id)
		if r.stage2.Load() != 1 || r.legacyView(t, id)["status"] != "succeeded" {
			t.Fatal("pinned account did not resume")
		}
	})
	t.Run("explicit refusal may retry", func(t *testing.T) {
		r := legacyCascadeRig(t)
		id := r.submitLegacy(t)
		var refused atomic.Bool
		r.interceptLegacy(t, func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
			if req.Method == "POST" && strings.HasPrefix(req.URL.Path, "/api/v1/tools/") {
				refused.Store(true)
				return &http.Response{StatusCode: 503, Header: http.Header{"X-Task-Accepted": {"false"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			return next.RoundTrip(req)
		})
		r.app.srv.taskService.PollOnce(t.Context())
		r.dueLegacy(t, id)
		r.dueLegacy(t, id)
		if !refused.Load() || r.stage2.Load() != 1 || r.legacyView(t, id)["status"] != "succeeded" {
			t.Fatal("known rejection was not safely retried")
		}
	})
	for _, gate := range []string{"stage1 after cancel", "stage2 in flight", "cancel before stage2 accepted", "cancel before stage2 declined"} {
		t.Run(gate, func(t *testing.T) {
			r := legacyCascadeRig(t)
			id := r.submitLegacy(t)
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			r.interceptLegacy(t, func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
				if gate == "stage1 after cancel" && req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/draft-1") || gate != "stage1 after cancel" && req.Method == "POST" && strings.HasPrefix(req.URL.Path, "/api/v1/tools/") {
					close(entered)
					select {
					case <-release:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
					if gate == "cancel before stage2 declined" {
						return &http.Response{StatusCode: 503, Header: http.Header{"X-Task-Accepted": {"false"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
					}
				}
				return next.RoundTrip(req)
			})
			done := make(chan struct{})
			go func() { defer close(done); r.app.srv.taskService.PollOnce(t.Context()) }()
			select {
			case <-entered:
			case <-done:
				t.Fatal("worker did not reach HTTP gate")
			case <-time.After(5 * time.Second):
				t.Fatal("stuck worker")
			}
			var expected int64
			switch gate {
			case "stage2 in flight":
				expected = 1
				r.dueLegacy(t, id)
			case "stage1 after cancel":
				w, _ := mediaReq(r.other, "DELETE", mediaPath+"/"+id, r.key, "", nil)
				if w.Code != 200 || r.legacyView(t, id)["status"] != "cancelled" {
					t.Fatalf("cancel failed %d", w.Code)
				}
			default:
				w, view := mediaReq(r.other, "DELETE", mediaPath+"/"+id, r.key, "", nil)
				if w.Code != 200 || view["phase"] != "cancel_pending" {
					t.Fatalf("cancel failed %d phase=%v", w.Code, view["phase"])
				}
				if gate == "cancel before stage2 accepted" {
					expected = 1
				}
			}
			unblock()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("stale worker hung")
			}
			if strings.HasPrefix(gate, "cancel before stage2") {
				r.dueLegacy(t, id)
				want := "cancelled"
				if expected != 0 {
					want = "succeeded"
				}
				if view := r.legacyView(t, id); view["status"] != want {
					t.Errorf("late receipt result=%v phase=%v, want %s", view["status"], view["phase"], want)
				}
			}
			if r.stage2.Load() != expected {
				t.Fatalf("creates=%d want=%d", r.stage2.Load(), expected)
			}
		})
	}
}

func TestMediaLegacyEnhancerOwnership(t *testing.T) {
	for _, mode := range []string{"legacy first", "direct first", "historical"} {
		t.Run(mode, func(t *testing.T) {
			r := legacyCascadeRig(t)
			id := r.submitLegacy(t)
			directKey, org := seedUserWithCredit(t, r.app, "direct-enhance@example.com", "100")
			r.policy["org_ids"] = []uint64{uint64(org)}
			r.configure(t)
			var sends atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "POST" {
					sends.Add(1)
					io.WriteString(w, `{"task_id":"enhance-1","status":"pending"}`)
					return
				}
				io.WriteString(w, `{"task_id":"enhance-1","status":"running"}`)
			}))
			t.Cleanup(up.Close)
			w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "direct", "provider": "volcengine_media_enhance", "base_url": up.URL, "api_key": "enhance-key", "models": []string{"seedance-test"}})
			if w.Code != 201 {
				t.Fatal(w.Code)
			}
			r.app = mediaServer(t, r.db, "all")
			r.forceOrder(t, "direct", "ark")
			send := func(want int) {
				t.Helper()
				w, _ := mediaReq(r.app, "POST", "/api/v1/tools/enhance-video", directKey, `{"model":"seedance-test","video_url":"https://cdn.invalid/video","resolution":"1080p","fps":24}`, map[string]string{"Idempotency-Key": "direct"})
				if w.Code != want || strings.Contains(w.Body.String(), id) || sends.Load() != 1 {
					t.Errorf("direct status=%d want=%d sends=%d", w.Code, want, sends.Load())
				}
			}
			if mode == "direct first" {
				send(200)
			}
			r.dueLegacy(t, id)
			if r.stage2.Load() != 1 {
				t.Fatalf("legacy stage2 sends=%d", r.stage2.Load())
			}
			if mode == "historical" {
				mediaSQL(t, r.db, "DELETE FROM task_remote_owners WHERE task_id=? AND stage=2", id)
				mediaSQL(t, r.db, `UPDATE tasks SET request_meta_json=(request_meta_json::jsonb #- '{cascade,s2_dispatch_id}' #- '{cascade,s2_route_enc}' #- '{cascade,s2_provider}')::text WHERE task_id=?`, id)
			}
			if mode != "direct first" {
				send(409)
			}
			r.dueLegacy(t, id)
			view := r.legacyView(t, id)
			if mode == "direct first" {
				r.count(t, `SELECT count(*) FROM tasks WHERE task_id=? AND length(request_meta_json::jsonb->>'conflict_hash')=64`, 1, id)
				if view["status"] != "failed" || view["result_url"] != nil {
					t.Errorf("conflicting legacy job delivered: %v", view["status"])
				}
			} else if view["status"] != "succeeded" {
				t.Errorf("legacy winner not delivered: %v", view["status"])
			}
			r.count(t, "SELECT count(*) FROM task_remote_owners WHERE provider='volcengine_media_enhance' AND upstream_id='enhance-1'", 1)
		})
	}
}
