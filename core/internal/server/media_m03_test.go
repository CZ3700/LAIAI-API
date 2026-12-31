package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

type runState struct {
	Phase      string
	ReasonCode string
	Stage      int
	Revision   uint64
	LeaseEpoch uint64
	LeaseOwner string
	PollCount  int
}

func readRun(t *testing.T, db *gorm.DB, id string) runState {
	t.Helper()
	var r runState
	if err := db.Table("task_runs").Where("task_id=?", id).Take(&r).Error; err != nil {
		t.Fatal(err)
	}
	return r
}

func TestM03Leases(t *testing.T) {
	for _, takeover := range []bool{false, true} {
		t.Run(fmt.Sprintf("takeover=%v", takeover), func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unlock := func() { once.Do(func() { close(release) }) }
			var reads atomic.Int64
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "POST" {
					io.WriteString(w, `{"id":"slow"}`)
					return
				}
				n := reads.Add(1)
				if n == 1 {
					close(entered)
					<-release
					if takeover {
						io.WriteString(w, `{"id":"slow","status":"failed"}`)
						return
					}
				}
				io.WriteString(w, `{"id":"slow","status":"running"}`)
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 10)
			t.Cleanup(unlock)
			id := submitVideoTask(t, r.app, r.key)
			done := make(chan int, 1)
			go func() { done <- r.app.srv.taskService.PollOnce(t.Context()) }()
			select {
			case <-entered:
			case <-done:
				t.Fatal("worker did not query a due task")
			case <-time.After(5 * time.Second):
				t.Fatal("polling did not start")
			}
			first := readRun(t, r.db, id)
			if first.LeaseOwner == "" {
				t.Fatal("active request lacks lease owner")
			}
			if takeover {
				mediaSQL(t, r.db, "UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
			} else {
				timer := time.AfterFunc(8*time.Second, unlock)
				defer timer.Stop()
				<-time.After(3 * time.Second)
			}
			r.other.srv.taskService.PollOnce(t.Context())
			second := readRun(t, r.db, id)
			if takeover {
				if second.LeaseEpoch != first.LeaseEpoch+1 || second.Phase != "running" || reads.Load() != 2 {
					t.Fatalf("takeover not fenced first=%+v second=%+v reads=%d", first, second, reads.Load())
				}
				unlock()
			} else if first != second || reads.Load() != 1 {
				t.Fatalf("concurrent reads first=%+v second=%+v reads=%d", first, second, reads.Load())
			}
			select {
			case <-done:
			case <-time.After(9 * time.Second):
				t.Fatal("worker didn't finish")
			}
			final := readRun(t, r.db, id)
			if final.Phase != "running" || final.LeaseOwner != "" || final.PollCount != 1 || takeover && final != second {
				t.Fatalf("stale response mutated run=%+v", final)
			}
			var row task.Task
			if err := r.db.Where("task_id=?", id).Take(&row).Error; err != nil || row.Status != task.StatusRunning {
				t.Fatalf("late write won: %s %v", row.Status, err)
			}
			t.Logf("epoch %d -> %d, reads=%d, committed updates=%d, stale updates=0", first.LeaseEpoch, final.LeaseEpoch, reads.Load(), final.PollCount)
		})
	}
	t.Run("1000 without wakeups", func(t *testing.T) {
		var mu sync.Mutex
		var start time.Time
		times := map[string]time.Duration{}
		var attempts int
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == "POST" {
				io.WriteString(w, `{"id":"seed"}`)
				return
			}
			mu.Lock()
			attempts++
			if _, ok := times[req.URL.Path]; !ok {
				times[req.URL.Path] = time.Since(start)
			}
			mu.Unlock()
			io.WriteString(w, `{"status":"running"}`)
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 10)
		seedBoundPolls(t, r, 1000)
		worker := r.other.srv.taskService
		worker.PollConcurrency = 16
		mu.Lock()
		start = time.Now()
		mu.Unlock()
		mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()")
		worker.PollOnce(t.Context())
		var n int64
		if err := r.db.Table("task_runs").Where("phase='running' AND poll_count=1").Count(&n).Error; err != nil || n != 1000 {
			t.Fatalf("due scans progressed %d/1000 err=%v", n, err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(times) != 1000 || attempts != 1000 {
			t.Fatalf("observed %d first polls in %d requests", len(times), attempts)
		}
		latencies := make([]time.Duration, 0, len(times))
		for _, v := range times {
			latencies = append(latencies, v)
		}
		slices.Sort(latencies)
		t.Logf("no wakeups, slots=16, due=1000, first HTTP p95=%s max=%s", latencies[949], latencies[999])
		t.Logf("POLL_SAMPLE p95_ns=%d max_ns=%d", latencies[949].Nanoseconds(), latencies[999].Nanoseconds())
		if latencies[949] > 2*time.Second {
			t.Errorf("first-poll p95=%s exceeds 2s", latencies[949])
		}
	})
	t.Run("retry after", func(t *testing.T) {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == "POST" {
				io.WriteString(w, `{"id":"overloaded"}`)
				return
			}
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(429)
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 2)
		id := submitVideoTask(t, r.app, r.key)
		r.other.srv.taskService.PollOnce(t.Context())
		var wait float64
		if err := r.db.Raw("SELECT extract(epoch FROM next_due-clock_timestamp()) FROM task_runs WHERE task_id=?", id).Scan(&wait).Error; err != nil || wait < 59 {
			t.Fatalf("retry after wait=%f error=%v", wait, err)
		}
		var due time.Time
		if err := r.db.Raw("SELECT next_due FROM task_runs WHERE task_id=?", id).Row().Scan(&due); err != nil {
			t.Fatal(err)
		}
		for _, status := range []string{"future-provider-state", "queued", "running"} {
			if status == "queued" {
				mediaSQL(t, r.db, "UPDATE task_runs SET unknown_status_count=1 WHERE task_id=?", id)
			}
			postMediaEvent(t, r, id, "overloaded", status)
			if n := r.app.srv.taskService.PollBoundDue(t.Context()); n != 0 {
				t.Fatalf("%s callback bypassed Retry-After: %d early polls", status, n)
			}
		}
		var kept bool
		err := r.db.Raw("SELECT phase='running' AND poll_count=1 AND unknown_status_count=0 AND next_due=? FROM task_runs WHERE task_id=?", due, id).Row().Scan(&kept)
		if err != nil || !kept {
			t.Fatalf("running callback lost retry schedule: %v", err)
		}
		// Reaching the unknown-status cap suspends polls until a known status
		// arrives. That is distinct from waiting for a provider's retry timer.
		mediaSQL(t, r.db, "UPDATE task_runs SET unknown_status_count=3,next_due=deadline WHERE task_id=?", id)
		path, sid := signedMediaEvent(t, r, id)
		w, _ := mediaReq(r.other, "POST", path, "", fmt.Sprintf(`{"id":"overloaded","safety_identifier":%q,"status":"running"}`, sid), nil)
		if w.Code != 200 || r.app.srv.taskService.PollBoundDue(t.Context()) != 1 {
			t.Fatalf("known status did not resume suspended polling: callback=%d", w.Code)
		}
	})
}

func seedBoundPolls(t *testing.T, r *mediaRig, jobs int) {
	t.Helper()
	id := submitVideoTask(t, r.app, r.key)
	mediaSQL(t, r.db, `INSERT INTO tasks(task_id,org_id,api_key_id,model,provider,channel_id,credential_id,status,upstream_task_id,workflow_version)
            SELECT 'simulation-'||n,org_id,api_key_id,model,provider,channel_id,credential_id,'queued','job-'||n,2
            FROM tasks CROSS JOIN generate_series(1,?::int)n WHERE task_id=?`, jobs-1, id)
	mediaSQL(t, r.db, `INSERT INTO task_runs(task_id,org_id,api_key_id,model,action,request_hash,phase,attempt,bind_deadline,deadline,route_enc)
            SELECT 'simulation-'||n,org_id,api_key_id,model,action,request_hash,'bound',1,bind_deadline,deadline,route_enc
            FROM task_runs CROSS JOIN generate_series(1,?::int)n WHERE task_id=?`, jobs-1, id)
	mediaSQL(t, r.db, `INSERT INTO task_steps(task_id,stage,attempt,dispatch_id,provider,account_scope,operation,channel_id,channel_config_id,credential_id,route_version,confirmation,upstream_id)
            SELECT 'simulation-'||n,1,1,'dispatch-'||n,provider,account_scope,operation,channel_id,channel_config_id,credential_id,route_version,'accepted','job-'||n
            FROM task_steps CROSS JOIN generate_series(1,?::int)n WHERE task_id=?`, jobs-1, id)
}
