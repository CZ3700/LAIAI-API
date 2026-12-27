package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
	"testing"
)

func TestMediaReadyAcrossTenants(t *testing.T) {
	var creates, queries atomic.Int32
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "POST" {
			n := creates.Add(1)
			if n <= 8 {
				w.WriteHeader(503)
				return
			}
			fmt.Fprintf(w, `{"id":"ready-%d"}`, n)
			return
		}
		queries.Add(1)
		io.WriteString(w, `{"status":"running"}`)
	})
	key, org := seedUserWithCredit(t, r.app, "second-ready@example.com", "500")
	r.policy["org_ids"] = []uint64{r.org, uint64(org)}
	r.configure(t)
	for i := range 8 {
		k := []string{key, r.key}[i%2]
		id := submitVideoTask(t, []*gin999{r.app, r.other}[i%2], k)
		w, _ := mediaReq(r.other, "DELETE", mediaPath+"/"+id, k, "", nil)
		if w.Code != 200 || readRun(t, r.db, id).Phase != "cancel_pending" {
			t.Fatalf("setup cancel %d=%d", i, w.Code)
		}
	}
	ready := []string{submitVideoTask(t, r.app, r.key), submitVideoTask(t, r.other, key)}
	r.other.srv.taskService.PollConcurrency = 2
	r.other.srv.taskService.PollOnce(t.Context())
	for _, id := range ready {
		if got := readRun(t, r.db, id); got.PollCount != 1 || queries.Load() != 2 {
			t.Fatalf("starved executable task: %d polls %d queries", got.PollCount, queries.Load())
		}
	}
}

func TestMediaCancellationStopsNextStage(t *testing.T) {
	for _, when := range []string{"poll", "callback", "before-intent", "after-dispatch"} {
		t.Run(when, func(t *testing.T) {
			r := setupMediaCascade(t, 2)
			id := r.create(t)
			cancel := func() {
				w, _ := mediaReq(r.app, "DELETE", mediaPath+"/"+id, r.key, "", nil)
				if w.Code != 200 {
					t.Errorf("cancel failed status=%d", w.Code)
				}
			}
			switch when {
			case "poll":
				cancel()
			case "callback":
				cancel()
				postMediaEvent(t, r.mediaRig, id, "draft-1", "succeeded")
			case "before-intent":
				postMediaEvent(t, r.mediaRig, id, "draft-1", "succeeded")
				if readRun(t, r.db, id).Phase != "reserved" {
					t.Fatal("stage 2 not pending")
				}
				r.other.srv.taskService.Dispatch = dispatchProbe(func(string) { cancel() })
			case "after-dispatch":
				postMediaEvent(t, r.mediaRig, id, "draft-1", "succeeded")
				r.other.srv.taskService.PollOnce(t.Context())
				if r.stage2.Load() != 1 {
					t.Fatal("stage 2 missing")
				}
				cancel()
			}
			for range 2 {
				mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
				r.other.srv.taskService.PollOnce(t.Context())
			}
			if when == "after-dispatch" {
				if r.stage2.Load() != 1 {
					t.Fatalf("stage 2 dispatched %d times", r.stage2.Load())
				}
				assertTerminal(t, r.mediaRig, id, "succeeded")
				return
			}
			if r.stage2.Load() != 0 {
				t.Fatalf("started %d enhancements after cancellation", r.stage2.Load())
			}
			assertTerminal(t, r.mediaRig, id, "cancelled")
			r.count(t, `SELECT count(*) FROM task_artifacts WHERE task_id=? AND visibility='internal'`, 1, id)
			r.count(t, `SELECT count(*) FROM task_artifacts WHERE task_id=? AND visibility='customer'`, 0, id)
			r.count(t, `SELECT count(*) FROM task_steps WHERE task_id=? AND stage=2`, 0, id)
			r.count(t, `SELECT count(*) FROM task_steps WHERE task_id=? AND stage=1 AND confirmation='accepted' AND upstream_id='draft-1'`, 1, id)
		})
	}
}

func TestMediaRefreshProtectsReference(t *testing.T) {
	r := setupMediaCascade(t, 2)
	expired := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(403) }))
	t.Cleanup(expired.Close)
	id := r.create(t)
	for range 2 {
		r.other.srv.taskService.PollOnce(t.Context())
	}
	path, sid := signedMediaEvent(t, r.mediaRig, id)
	cb := fmt.Sprintf(`{"task_id":"enhance-1","safety_identifier":%q,"status":"success","result":{"video_url":%q,"resolution":"1080x1080","fps":24}}`, sid, expired.URL)
	w, _ := mediaReq(r.other, "POST", path, "", cb, nil)
	if w.Code != 200 {
		t.Fatalf("callback=%d", w.Code)
	}
	assertTerminal(t, r.mediaRig, id, "succeeded")
	dl := mediaArtifacts(t, r.mediaRig, id, "video")[0]
	reference := func() string {
		var enc string
		if err := r.db.Raw("SELECT reference_enc FROM task_artifacts WHERE task_id=? AND stage=2 AND ordinal=1", id).Scan(&enc).Error; err != nil || enc == "" {
			t.Fatalf("no verified reference %v", err)
		}
		return enc
	}
	original := reference()
	for _, toggle := range []*atomic.Bool{&r.wrongFPS, &r.wrongRatio, &r.wrongPixels} {
		toggle.Store(true)
		w, _ = mediaReq(r.app, "GET", dl, r.key, "", nil)
		toggle.Store(false)
		if w.Code == 200 || strings.Contains(w.Body.String(), "final enhanced fixture") || reference() != original {
			t.Fatalf("unverified replacement delivered or persisted: status=%d", w.Code)
		}
	}
	w, _ = mediaReq(r.app, "GET", dl, r.key, "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "final enhanced fixture") || reference() == original || r.stage2.Load() != 1 {
		t.Fatalf("valid refresh failed %d, generation requests=%d", w.Code, r.stage2.Load())
	}
}

func TestMediaCancelWhileDraftCommits(t *testing.T) {
	r := setupMediaCascade(t, 2)
	id := r.create(t)
	entered, release := make(chan struct{}), make(chan struct{})
	closeGate := sync.OnceFunc(func() { close(release) })
	defer closeGate()
	gate := sync.OnceFunc(func() { close(entered); <-release })
	if err := r.db.Callback().Query().Before("gorm:query").Register("review_cancel_draft", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Clauses["FOR"]; ok && tx.Statement.Table == "tasks" {
			gate()
		}
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() { w, _ := mediaReq(r.app, "DELETE", mediaPath+"/"+id, r.key, "", nil); done <- w.Code }()
	select {
	case <-entered:
	case status := <-done:
		t.Fatalf("cancel missed lock %d", status)
	case <-time.After(5 * time.Second):
		t.Fatal("cancel failed to enter the transaction")
	}
	postMediaEvent(t, r.mediaRig, id, "draft-1", "succeeded")
	if got := readRun(t, r.db, id); got.Phase != "reserved" || got.Stage != 2 {
		t.Fatalf("draft not committed: %+v", got)
	}
	closeGate()
	if status := <-done; status != 200 {
		t.Fatalf("cancel=%d", status)
	}
	r.other.srv.taskService.PollOnce(t.Context())
	if r.stage2.Load() != 0 {
		t.Fatalf("cancel lost to newly committed draft: %d enhancements", r.stage2.Load())
	}
	assertTerminal(t, r.mediaRig, id, "cancelled")
}
