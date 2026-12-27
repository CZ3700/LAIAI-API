package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

func signedMediaEvent(t *testing.T, r *mediaRig, id string) (string, string) {
	t.Helper()
	var row struct {
		DispatchID string
		SID        string `gorm:"column:sid"`
	}
	if err := r.db.Raw(`SELECT s.dispatch_id,t.request_meta_json::jsonb->>'safety_identifier' AS sid
        FROM tasks t JOIN task_steps s USING(task_id) WHERE t.task_id=? ORDER BY stage DESC,attempt DESC LIMIT 1`, id).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.DispatchID == "" {
		t.Fatal("submission lacks a durable dispatch id")
	}
	sig := task.SignVendorCallback(id+"."+row.DispatchID, row.SID, testSecret)
	return "/api/v1/relay/vendor-callback/" + id + "?dispatch=" + row.DispatchID + "&sig=" + sig, row.SID
}
func postMediaEvent(t *testing.T, r *mediaRig, id, upstreamID, status string) {
	t.Helper()
	path, sid := signedMediaEvent(t, r, id)
	payload := map[string]any{"id": upstreamID, "status": status, "safety_identifier": sid, "usage": map[string]any{"completion_tokens": 1}}
	if status == "succeeded" {
		payload["content"] = map[string]any{"video_url": "https://cdn.example.invalid/a.mp4"}
	}
	data, _ := json.Marshal(payload)
	w, _ := mediaReq(r.other, "POST", path, "", string(data), nil)
	if w.Code != 200 {
		t.Fatalf("signed callback %s returned %d %s", status, w.Code, w.Body.String())
	}
}
func assertTerminal(t *testing.T, r *mediaRig, id, want string) {
	t.Helper()
	var row struct {
		Phase, Status string
		N             int
	}
	if err := r.db.Raw(`SELECT t.status, r.phase, (SELECT count(*) FROM task_events WHERE task_id=t.task_id AND kind='terminal') AS n
        FROM tasks t JOIN task_runs r USING(task_id) WHERE t.task_id=?`, id).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Phase != "terminal" || row.Status != want || row.N != 1 {
		t.Fatalf("%s terminal=%+v want %s once", id, row, want)
	}
}

func TestM04Transitions(t *testing.T) {
	t.Run("expired before completion evidence", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 1)
		id := submitVideoTask(t, r.app, r.key)
		mediaSQL(t, r.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '2 seconds',deadline=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
		postMediaEvent(t, r, id, "cgt-1", "succeeded")
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, task.StatusFailed)
		if got := readRun(t, r.db, id); got.ReasonCode != "remote_unknown" {
			t.Fatalf("late success overrode deadline: %v", got)
		}
		var disposition string
		if err := r.db.Raw("SELECT disposition FROM task_vendor_events WHERE task_id=?", id).Scan(&disposition).Error; err != nil || disposition != "late" {
			t.Fatalf("missing late receipt %s err=%v", disposition, err)
		}
	})
	for _, code := range []int{404, 503, 202} {
		t.Run(fmt.Sprintf("cancel%d", code), func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "DELETE" {
					w.WriteHeader(code)
					return
				}
				io.WriteString(w, `{"id":"remote","status":"running"}`)
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 0)
			id := submitVideoTask(t, r.app, r.key)
			cancelled, err := r.other.srv.taskService.CancelTask(t.Context(), r.org, id, true)
			if err != nil || cancelled.Status == task.StatusCancelled || readRun(t, r.db, id).Phase != "cancel_pending" {
				t.Fatalf("cancel %d produced fake terminal %+v err=%v", code, cancelled, err)
			}
			postMediaEvent(t, r, id, "remote", "succeeded")
			for range 20 {
				postMediaEvent(t, r, id, "remote", "succeeded")
			}
			postMediaEvent(t, r, id, "remote", "running")
			assertTerminal(t, r, id, task.StatusSucceeded)
			var n int64
			if err := r.db.Table("task_vendor_events").Where("task_id=?", id).Count(&n).Error; err != nil || n != 2 {
				t.Fatalf("unique receipts=%d err=%v", n, err)
			}
		})
	}
	t.Run("replay until retention expires", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 10)
		_, out := createMedia(r, "retained", mediaBody)
		id := out["id"].(string)
		mediaSQL(t, r.db, "UPDATE task_runs SET retain_until=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
		r.other.srv.taskService.PollOnce(t.Context())
		if _, retry := createMedia(r, "retained", mediaBody); retry["id"] != id {
			t.Fatal("active key was reaped")
		}
		postMediaEvent(t, r, id, "cgt-1", "succeeded")
		var retained bool
		if err := r.db.Raw("SELECT retain_until>=finished_at+interval '24 hours' FROM task_runs JOIN tasks USING(task_id) WHERE task_id=?", id).Scan(&retained).Error; err != nil || !retained {
			t.Fatalf("retention shorter than 24 hours: %v", err)
		}
		if _, retry := createMedia(r, "retained", mediaBody); retry["id"] != id {
			t.Fatal("terminal replay broke before expiry")
		}
		mediaSQL(t, r.db, "UPDATE task_runs SET retain_until=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
		r.policy["pause_workflow_cleanup"] = true
		r.configure(t)
		r.other.srv.taskService.PollOnce(t.Context())
		if _, retry := createMedia(r, "retained", mediaBody); retry["id"] != id || ark.submits.Load() != 1 {
			t.Fatal("cleanup pause ignored")
		}
		delete(r.policy, "pause_workflow_cleanup")
		r.configure(t)
		r.other.srv.taskService.PollOnce(t.Context())
		if w, retry := createMedia(r, "retained", mediaBody); w.Code != 202 || retry["id"] == id || ark.submits.Load() != 2 {
			t.Fatalf("expiry failed %d %#v", w.Code, retry)
		}
		assertTerminal(t, r, id, task.StatusSucceeded)
	})
	t.Run("ambiguous callback and overdue unbound scan", func(t *testing.T) {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == "POST" {
				w.WriteHeader(503)
				return
			}
			io.WriteString(w, `{"id":"remote","status":"running"}`)
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 0)
		id := submitVideoTask(t, r.app, r.key)
		before := readRun(t, r.db, id)
		mediaSQL(t, r.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '1 minute' WHERE task_id=?", id)
		// Pause a real sweep after its unlocked candidate read. The peer pool
		// commits a signed bind before the sweeper can re-check the revision.
		var injected atomic.Bool
		cb := "media:test:bind_before_sweep_lock"
		if err := r.db.Callback().Row().After("gorm:row").Register(cb, func(tx *gorm.DB) {
			if strings.Contains(tx.Statement.SQL.String(), "media_timeout_candidates") && injected.CompareAndSwap(false, true) {
				postMediaEvent(t, r, id, "remote", "running")
			}
		}); err != nil {
			t.Fatal(err)
		}
		r.app.srv.taskService.PollOnce(t.Context())
		_ = r.db.Callback().Row().Remove(cb)
		if !injected.Load() {
			t.Fatal("sweep never read the due candidate")
		}
		now := readRun(t, r.peer, id)
		if now.Phase != "running" || now.Revision <= before.Revision {
			t.Fatalf("bound task expired, before=%+v after=%+v", before, now)
		}
		mediaSQL(t, r.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '2 minutes',deadline=clock_timestamp()-interval '1 minute' WHERE task_id=?", id)
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, task.StatusFailed)
		if got := readRun(t, r.peer, id); got.ReasonCode != "remote_unknown" {
			t.Fatalf("false remote certainty: %+v", got)
		}
		postMediaEvent(t, r, id, "remote", "succeeded")
		assertTerminal(t, r, id, task.StatusFailed)
	})
	t.Run("all orders", func(t *testing.T) {
		var remote atomic.Int64
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.Method {
			case "POST":
				fmt.Fprintf(w, `{"id":"up-%d"}`, remote.Add(1))
			case "DELETE":
				w.WriteHeader(204)
			default:
				fmt.Fprintf(w, `{"id":"up-%d","status":"succeeded","content":{"video_url":"https://cdn.example.invalid/a.mp4"},"usage":{"completion_tokens":1}}`, remote.Load())
			}
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 0)
		var exercise func(string, string)
		exercise = func(prefix, remaining string) {
			if remaining != "" {
				for i, op := range remaining {
					exercise(prefix+string(op), remaining[:i]+remaining[i+1:])
				}
				return
			}
			for range 100 {
				id := submitVideoTask(t, r.app, r.key)
				upstreamID := fmt.Sprintf("up-%d", remote.Load())
				for _, op := range prefix {
					switch op {
					case 'C':
						postMediaEvent(t, r, id, upstreamID, "succeeded")
					case 'P':
						r.other.srv.taskService.PollOnce(t.Context())
					case 'T':
						mediaSQL(t, r.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '2 minutes',deadline=clock_timestamp()-interval '1 minute' WHERE task_id=?", id)
						r.app.srv.taskService.PollOnce(t.Context())
					case 'A':
						_, _ = r.app.srv.taskService.CancelTask(t.Context(), r.org, id, true)
					}
				}
				want := map[byte]string{'C': task.StatusSucceeded, 'P': task.StatusSucceeded, 'T': task.StatusFailed, 'A': task.StatusCancelled}[prefix[0]]
				assertTerminal(t, r, id, want)
			}
		}
		exercise("", "CPTA")
		if remote.Load() != 2400 {
			t.Fatalf("expected 24 orders x 100, got %d", remote.Load())
		}
		t.Logf("24 orders x 100 interactions, 2400 unique terminal events")
	})
}
