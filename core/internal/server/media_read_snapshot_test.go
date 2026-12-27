package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

// A partial view must never escape a failed read. Keep a single connection
// available so accidental reads from a second pool handle are also visible.
func TestM06SnapshotReadFailure(t *testing.T) {
	ark := newMockArk(t)
	f := newMediaRig(t, ark.srv.URL, 10)
	setupMediaProvider(t, f, "volcengine")
	w, created := createMedia(f, "snapshot-failure", mediaBody)
	id, _ := created["id"].(string)
	if w.Code != 202 || id == "" {
		t.Fatalf("create %d", w.Code)
	}
	postMediaEvent(t, f, id, "cgt-1", "succeeded")
	pool, err := f.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	var target atomic.Value
	target.Store("")
	var rejected atomic.Int32
	if err := f.db.Callback().Query().After("gorm:query").Register("snapshot:interrupt_read", func(tx *gorm.DB) {
		name := target.Load().(string)
		if name == "" || tx.Statement.Table != name || tx.Error != nil || tx.RowsAffected == 0 {
			return
		}
		var ok bool
		err := tx.Session(&gorm.Session{NewDB: true}).Raw(`SELECT current_setting('transaction_isolation')='repeatable read'
            AND current_setting('transaction_read_only')='on'`).Scan(&ok).Error
		if err != nil || !ok {
			t.Errorf("read outside read-only snapshot on %s: %v", name, err)
		}
		rejected.Add(1)
		tx.AddError(errors.New("test-interruption-private"))
	}); err != nil {
		t.Fatal(err)
	}
	get := func() *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, "GET", mediaPath+"/"+id, nil)
		req.Header.Set("Authorization", "Bearer "+f.key)
		rec := httptest.NewRecorder()
		f.app.engine.ServeHTTP(rec, req)
		return rec
	}
	for i, table := range []string{"tasks", "task_runs", "task_artifacts"} {
		target.Store(table)
		bad := get()
		if bad.Code != 503 || rejected.Load() != int32(i+1) || strings.Contains(bad.Body.String(), id) || strings.Contains(bad.Body.String(), "test-interruption-private") {
			t.Errorf("partial response or missed fault on %s: status=%d rejects=%d", table, bad.Code, rejected.Load())
		}
		target.Store("")
		good := get()
		if good.Code != 200 || !strings.Contains(good.Body.String(), "/v1/tasks/"+id+"/artifacts/1/content") || pool.Stats().InUse != 0 {
			t.Errorf("recovery after %s: status=%d busy=%d", table, good.Code, pool.Stats().InUse)
		}
	}
}

func TestM05ProgressSnapshot(t *testing.T) {
	for _, completeDuringDelivery := range []bool{false, true} {
		t.Run(fmt.Sprintf("terminal=%t", completeDuringDelivery), func(t *testing.T) {
			var progress, terminal atomic.Int32
			hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Header.Get("X-Event") {
				case "task.running":
					progress.Add(1)
				case "task.completed":
					terminal.Add(1)
				default:
					t.Error("unexpected notification")
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer hook.Close()
			ark := newMockArk(t)
			f := newMediaRig(t, ark.srv.URL, 10)
			setupMediaProvider(t, f, "volcengine")
			body := strings.TrimSuffix(mediaBody, "}") + fmt.Sprintf(`,"callback_url":%q}`, hook.URL+"/hook")
			w, task := createMedia(f, "progress", body)
			id, _ := task["id"].(string)
			if w.Code != 202 || id == "" {
				t.Fatalf("create returned %d", w.Code)
			}
			postMediaEvent(t, f, id, "cgt-1", "running")
			var triggered atomic.Bool
			if completeDuringDelivery {
				// After loading the task, but before sending the notification.
				err := f.db.Callback().Query().After("gorm:query").Register("snapshot:finish_during_signing", func(tx *gorm.DB) {
					if tx.Statement.Table == "organizations" && tx.Error == nil && tx.RowsAffected == 1 && triggered.CompareAndSwap(false, true) {
						postMediaEvent(t, f, id, "cgt-1", "succeeded")
					}
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			svc := f.app.srv.taskService
			if n := svc.DeliverOnce(t.Context(), 1); n != 1 || triggered.Load() != completeDuringDelivery {
				t.Fatalf("progress delivery count=%d triggered=%t", n, triggered.Load())
			}
			if !completeDuringDelivery {
				postMediaEvent(t, f, id, "cgt-1", "succeeded")
			}
			if n := svc.DeliverOnce(t.Context(), 4); n != 1 {
				t.Errorf("terminal deliveries %d", n)
			}
			wantStatus, wantProgress := "acknowledged", int32(1)
			if completeDuringDelivery {
				wantStatus, wantProgress = "skipped", 0
			}
			var status string
			err := f.peer.Raw(`SELECT d.status FROM task_deliveries d JOIN task_events e USING (event_id,task_id)
                WHERE d.task_id=? AND e.kind='progress' AND d.target_type='customer'`, id).Scan(&status).Error
			if err != nil || status != wantStatus || progress.Load() != wantProgress || terminal.Load() != 1 {
				t.Errorf("progress=%d terminal=%d outbox=%q err=%v", progress.Load(), terminal.Load(), status, err)
			}
		})
	}
}

// Pause just after the task SELECT, then commit a real terminal transition
// through the other pool. A response can be old or new, never half of each.
func TestM04TaskReadSnapshot(t *testing.T) {
	var creates, polls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprintf(w, `{"id":"snapshot-%d"}`, creates.Add(1))
			return
		}
		polls.Add(1)
		fmt.Fprintf(w, `{"id":%q,"status":"succeeded","content":{"video_url":"https://cdn.example.invalid/result.mp4"},"usage":{"completion_tokens":1}}`, path.Base(r.URL.Path))
	}))
	defer upstream.Close()
	f := newMediaRig(t, upstream.URL, 60)
	var armed atomic.Bool
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if err := f.db.Callback().Query().After("gorm:query").Register("snapshot:complete_on_read", func(tx *gorm.DB) {
		if tx.Statement.Table != "tasks" || tx.Error != nil || tx.RowsAffected == 0 || !armed.CompareAndSwap(true, false) {
			return
		}
		if n := f.other.srv.taskService.PollOnce(ctx); n != 1 || ctx.Err() != nil {
			t.Errorf("interleaving worker claimed %d tasks: %v", n, ctx.Err())
		}
	}); err != nil {
		t.Fatal(err)
	}
	for i, mode := range []string{"detail", "service", "replay", "cancel", "list"} {
		t.Run(mode, func(t *testing.T) {
			intent := "snapshot-" + mode
			w, created := createMedia(f, intent, mediaBody)
			id, _ := created["id"].(string)
			if w.Code != 202 || id == "" {
				t.Fatalf("create failed %d", w.Code)
			}
			mediaSQL(t, f.peer, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
			armed.Store(true)
			var phase, status, url string
			switch mode {
			case "cancel":
				row, err := f.app.srv.taskService.CancelTask(ctx, f.org, id, false)
				if err != nil {
					t.Fatal(err)
				}
				phase, status = row.Phase, row.Status
			case "list":
				page, body := mediaReq(f.app, "GET", mediaArkPath+"?filter.status=queued", f.key, "", nil)
				items, _ := body["items"].([]any)
				if page.Code != 200 || body["total"] != float64(1) || len(items) != 1 {
					t.Errorf("inconsistent page total=%v rows=%d http=%d", body["total"], len(items), page.Code)
				} else if item, _ := items[0].(map[string]any); item["id"] != id || item["status"] != "queued" {
					t.Errorf("unexpected queued page: id_match=%v status=%v", item["id"] == id, item["status"])
				}
			case "service":
				row, err := f.app.srv.taskService.Get(f.org, id)
				if err != nil {
					t.Fatal(err)
				}
				phase, status = row.Phase, row.Status
			default:
				var obj map[string]any
				if mode == "replay" {
					w, obj = createMedia(f, intent, mediaBody)
				} else {
					w, obj = mediaReq(f.app, "GET", mediaPath+"/"+id, f.key, "", nil)
				}
				if (w.Code != 200 && w.Code != 202) || obj["id"] != id {
					t.Fatalf("lookup status=%d", w.Code)
				}
				phase, _ = obj["phase"].(string)
				status, _ = obj["status"].(string)
				url, _ = obj["result_url"].(string)
			}
			if armed.Swap(false) || creates.Load() != int32(i+1) || polls.Load() != int32(i+1) {
				t.Fatalf("transition not exercised: creates=%d polls=%d", creates.Load(), polls.Load())
			}
			want := "/v1/tasks/" + id + "/artifacts/1/content"
			active := (status == "queued" || status == "running") && phase != "" && phase != "terminal" && url == ""
			done := status == "succeeded" && phase == "terminal" && (mode == "service" || mode == "cancel" || url == want)
			if mode != "list" && !active && !done {
				t.Errorf("mixed response: status=%q phase=%q url_present=%v", status, phase, url != "")
			}
			if mode == "cancel" && !done {
				t.Errorf("cancel after a committed terminal event returned status=%q phase=%q", status, phase)
			}
			next, final := mediaReq(f.app, "GET", mediaPath+"/"+id, f.key, "", nil)
			if next.Code != 200 || final["status"] != "succeeded" || final["phase"] != "terminal" || final["result_url"] != want {
				t.Errorf("new snapshot status=%v phase=%v correct_link=%v code=%d", final["status"], final["phase"], final["result_url"] == want, next.Code)
			}
		})
	}
}
