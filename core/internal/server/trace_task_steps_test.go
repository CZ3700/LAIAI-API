package server

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/task"
)

func checkTraceWire(t *testing.T, a invocation.Attempt, rev uint64, version string, status int) {
	t.Helper()
	if rev == 0 || a.RouteRevision != rev || a.AdapterVersion != version || a.StatusCode != status || a.DispatchUs <= 0 || a.FirstByteUs < a.DispatchUs || a.ReleasedUs < a.FirstByteUs {
		t.Errorf("step=%d route=%d want=%d driver=%q want=%q HTTP=%d want=%d dispatch/byte/release=%d/%d/%d", a.Attempt, a.RouteRevision, rev, a.AdapterVersion, version, a.StatusCode, status, a.DispatchUs, a.FirstByteUs, a.ReleasedUs)
	}
}

func traceRouteRevision(t *testing.T, r *mediaRig) uint64 {
	t.Helper()
	var revision uint64
	if err := r.db.Raw("SELECT revision FROM route_generation WHERE singleton=1").Scan(&revision).Error; err != nil || revision == 0 {
		t.Fatalf("route generation missing: %v", err)
	}
	return revision
}

func TestE06MediaStepNative(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 10)
	var refusals atomic.Int32
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		refusals.Add(1)
		w.Header().Set("X-Task-Accepted", "false")
		w.WriteHeader(503)
		fmt.Fprint(w, `{"error":"raw-denial-must-not-be-recorded"}`)
	}))
	t.Cleanup(down.Close)
	w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "trace-declined", "provider": "volcengine", "base_url": down.URL, "api_key": "fake-key", "models": []string{"seedance-test"}})
	if w.Code != 201 {
		t.Fatalf("route HTTP %d", w.Code)
	}
	r.app = mediaServer(t, r.db, "all")
	r.forceOrder(t, "trace-declined", "ark")
	revision := traceRouteRevision(t, r)
	w, out := createMedia(r, "ordered", mediaBody)
	id, _ := out["id"].(string)
	origin := w.Header().Get("X-Request-Id")
	if w.Code != 202 || refusals.Load() != 1 || ark.submits.Load() != 1 {
		t.Fatalf("submit=%d decline=%d accepted=%d", w.Code, refusals.Load(), ark.submits.Load())
	}
	mediaSQL(t, r.db, "UPDATE channels SET priority=priority+1 WHERE name='ark'")
	if traceRouteRevision(t, r) == revision {
		t.Fatal("route was not rotated")
	}
	postMediaEvent(t, r, id, "cgt-1", "failed")
	assertTerminal(t, r, id, task.StatusFailed)
	rows, err := invocation.LoadAttempts(t.Context(), r.peer, r.org, origin)
	if err != nil || len(rows) != 2 {
		t.Fatalf("ordered rows=%d err=%v", len(rows), err)
	}
	if rows[0].Effect != "rejected" || rows[0].RetryReason != "rejected" || rows[1].Effect != "accepted" || rows[1].RetryReason != "" || rows[1].Terminal != "failed" {
		t.Error("acceptance lost or retry invented")
	}
	checkTraceWire(t, rows[0], revision, "ark-v3", 503)
	checkTraceWire(t, rows[1], revision, "ark-v3", 200)
}

func TestE06MediaStepDriverPin(t *testing.T) {
	var sends atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sends.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method + " " + req.URL.Path {
		case "POST /v1/jobs":
			fmt.Fprint(w, `{"id":"job-1"}`)
		case "GET /v1/jobs/job-1":
			fmt.Fprint(w, `{"id":"job-1","phase":"succeeded","artifact":"opaque-1","tokens":4}`)
		default:
			t.Error("unexpected dispatch")
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(up.Close)
	r, f := newPGAdapterRig(t, up.URL)
	digest := f.activateSigned(t, f.mappedTaskPackage(t, nil), nil)
	revision := traceRouteRevision(t, r)
	w, out := mediaReq(r.app, "POST", "/v1/video/generations", r.key, signedVideoRequest, nil)
	id, _ := out["id"].(string)
	if w.Code != 202 || id == "" {
		t.Fatalf("submit status=%d", w.Code)
	}
	f.switchVersion(t, digest, "deactivate", 1, 200)
	worker := mediaServer(t, r.peer, "worker")
	worker.srv.taskService.PollOnce(t.Context())
	assertTerminal(t, r, id, task.StatusSucceeded)
	rows, err := invocation.LoadAttempts(t.Context(), r.peer, r.org, w.Header().Get("X-Request-Id"))
	if err != nil || len(rows) != 1 || sends.Load() != 2 {
		t.Fatalf("steps=%d calls=%d err=%v", len(rows), sends.Load(), err)
	}
	checkTraceWire(t, rows[0], revision, "mapping-1.0.0", 200)
}

func TestE06MediaStepSuperseded(t *testing.T) {
	for _, mode := range []string{"cancel-accept", "cancel-reject", "callback-first"} {
		t.Run(mode, func(t *testing.T) {
			ready, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			defer resume()
			var posts atomic.Int32
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				if posts.Add(1) == 1 {
					close(ready)
				}
				<-release
				if mode == "cancel-reject" {
					fmt.Fprint(w, `{"task_id":"declined-late","state":"failed","err_code":"invalid_input"}`)
					return
				}
				fmt.Fprint(w, `{"id":"late"}`)
			})
			version := "ark-v3"
			if mode == "cancel-reject" {
				setupMediaProvider(t, r, "vidu")
				version = "vidu-v2"
			}
			revision := traceRouteRevision(t, r)
			done := make(chan int, 1)
			go func() { w, _ := createMedia(r, mode, mediaBody); done <- w.Code }()
			select {
			case <-ready:
			case code := <-done:
				t.Fatalf("no submit, HTTP %d", code)
			case <-time.After(5 * time.Second):
				t.Fatal("missing POST")
			}
			var ids struct{ TaskID, InitialRequestID string }
			if err := r.peer.Raw("SELECT task_id,initial_request_id FROM task_runs WHERE phase='dispatching'").Scan(&ids).Error; err != nil || ids.TaskID == "" {
				t.Fatalf("missing intent %v", err)
			}
			if mode == "callback-first" {
				postMediaEvent(t, r, ids.TaskID, "late", "failed")
			} else {
				cancel, err := r.other.srv.taskService.CancelTask(t.Context(), r.org, ids.TaskID, false)
				if err != nil || cancel.Phase != "cancel_pending" {
					t.Fatalf("cancel err=%v", err)
				}
			}
			resume()
			code := <-done
			if mode == "cancel-accept" {
				postMediaEvent(t, r, ids.TaskID, "late", "failed")
			}
			assertTerminal(t, r, ids.TaskID, task.StatusFailed)
			rows, err := invocation.LoadAttempts(t.Context(), r.peer, r.org, ids.InitialRequestID)
			if err != nil || len(rows) != 1 || posts.Load() != 1 || rows[0].Terminal != "failed" {
				t.Fatalf("late receipt status=%d posts=%d rows=%d err=%v", code, posts.Load(), len(rows), err)
			}
			if mode == "callback-first" {
				a := rows[0]
				if a.RouteRevision != revision || a.AdapterVersion != version || a.FirstByteUs != 0 || a.ReleasedUs != 0 || a.StatusCode != 0 {
					t.Fatal("callback winner lacks intent or invented receipt")
				}
				return
			}
			checkTraceWire(t, rows[0], revision, version, 200)
		})
	}
}

func TestE06MediaStepMigration(t *testing.T) {
	db := openIsolatedPGTestDB(t)
	dir := os.DirFS(filepath.Join("..", "..", "..", "migrations"))
	versions := checkedMigrationVersions(t, dir)
	history := fstest.MapFS{}
	for _, version := range versions {
		if version >= "0025_" {
			break
		}
		file := version + ".sql"
		src, err := fs.ReadFile(dir, file)
		if err != nil {
			t.Fatal(err)
		}
		history[file] = &fstest.MapFile{Data: src}
	}
	if _, err := migrate.Up(db, history); err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, db, `INSERT INTO task_runs(task_id,org_id,api_key_id,model,action,request_hash,phase,bind_deadline,deadline)
		VALUES ('old-workflow',1,2,'model','create','hash','bound',now(),now())`)
	// Both a pre-migration row and a still-running old writer omit every
	// diagnostic field. The existing route digest has no numeric meaning.
	const legacy = `INSERT INTO task_steps(task_id,stage,attempt,dispatch_id,provider,account_scope,operation,channel_id,channel_config_id,credential_id,route_version,confirmation)
		VALUES ('old-workflow',1,?,?,'local','account','tasks',3,4,5,'123456','accepted')`
	mediaSQL(t, db, legacy, 1, "first")
	if ran, err := migrate.Up(db, dir); err != nil || len(ran) < 1 || ran[0] != "0025_task_step_trace_pg" {
		t.Fatalf("upgrade=%v err=%v", ran, err)
	}
	mediaSQL(t, db, legacy, 2, "second")
	if ran, err := migrate.Up(db, dir); err != nil || len(ran) != 0 {
		t.Fatalf("replay=%v err=%v", ran, err)
	}
	var n int
	err := db.Raw(`SELECT count(*) FROM task_steps WHERE task_id='old-workflow' AND route_version='123456' AND confirmation='accepted'
		AND trace_route_revision IS NULL AND trace_adapter_version IS NULL AND trace_dispatch_us IS NULL
		AND trace_first_byte_us IS NULL AND trace_released_us IS NULL AND trace_status_code IS NULL`).Scan(&n).Error
	if err != nil || n != 2 {
		t.Fatalf("legacy step rows=%d err=%v", n, err)
	}
}

func TestE06MediaStepUpgrade(t *testing.T) {
	for _, mode := range []string{"old-row", "disabled", "storage-error"} {
		t.Run(mode, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 10)
			switch mode {
			case "disabled":
				r.app.srv.taskService.Rec.PauseAttempts(true)
			case "storage-error":
				mediaSQL(t, r.db, "ALTER TABLE task_steps ADD CONSTRAINT refuse_metadata CHECK(trace_adapter_version IS NULL)")
			}
			w, out := createMedia(r, mode, mediaBody)
			id, _ := out["id"].(string)
			if w.Code != 202 || id == "" || ark.submits.Load() != 1 {
				t.Fatalf("metadata interfered with create status=%d calls=%d", w.Code, ark.submits.Load())
			}
			if mode == "old-row" {
				mediaSQL(t, r.db, "UPDATE task_steps SET trace_route_revision=NULL, trace_adapter_version=NULL, trace_dispatch_us=NULL, trace_first_byte_us=NULL, trace_released_us=NULL, trace_status_code=NULL")
			}
			postMediaEvent(t, r, id, "cgt-1", "failed")
			assertTerminal(t, r, id, task.StatusFailed)
			rows, err := invocation.LoadAttempts(t.Context(), r.peer, r.org, w.Header().Get("X-Request-Id"))
			if err != nil || len(rows) != 1 || rows[0].Terminal != "failed" {
				t.Fatalf("legacy observations=%d err=%v", len(rows), err)
			}
			a := rows[0]
			if a.RouteRevision != 0 || a.AdapterVersion != "" || a.FirstByteUs != 0 || a.DispatchUs != 0 || a.ReleasedUs != 0 || a.StatusCode != 0 {
				t.Error("unobserved step picked up the current version or synthetic timings")
			}
		})
	}
}
