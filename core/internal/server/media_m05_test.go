package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

func mediaDeliveryStep(t *testing.T, svc *task.Service) {
	t.Helper()
	svc.DeliverOnce(t.Context(), 32)
}

func TestM05Delivery(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		t.Run(fmt.Sprintf("combined recovery rollback=%t", rollback), func(t *testing.T) { exerciseDeliveryRecovery(t, rollback) })
	}

	t.Run("rollback replay and first-byte integrity", func(t *testing.T) {
		const fixture = "synthetic-blank-video"
		var sends atomic.Int64
		var events sync.Map
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/content" {
				io.WriteString(w, fixture)
				return
			}
			events.Store(r.Header.Get("X-Event-ID"), true)
			if sends.Add(1) == 1 {
				w.WriteHeader(400)
				return
			}
			w.WriteHeader(204)
		}))
		t.Cleanup(hook.Close)
		ark := newMockArk(t)
		ark.queryState.Store(fmt.Sprintf(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"%s/content?ticket=private"}}`, hook.URL))
		r := newMediaRig(t, ark.srv.URL, 10)
		setupMediaProvider(t, r, "volcengine")
		w, out := createMedia(r, "rollback", strings.TrimSuffix(mediaBody, "}")+fmt.Sprintf(`,"callback_url":%q}`, hook.URL+"/hook"))
		if w.Code != 202 {
			t.Fatalf("create %d", w.Code)
		}
		id := out["id"].(string)
		mediaSQL(t, r.db, `ALTER TABLE task_events ADD CONSTRAINT inject_terminal_error CHECK (kind<>'terminal')`)
		r.other.srv.taskService.PollOnce(t.Context())
		mediaDeliveryStep(t, r.other.srv.taskService)
		var active int
		if err := r.db.Raw(`SELECT count(*) FROM tasks WHERE task_id=? AND status='queued' AND upstream_task_id='cgt-1'`, id).Scan(&active).Error; err != nil || active != 1 {
			t.Fatalf("lost binding: %d %v", active, err)
		}
		for _, q := range []string{"SELECT count(*) FROM task_artifacts", "SELECT count(*) FROM task_events", "SELECT count(*) FROM task_deliveries", "SELECT count(*) FROM task_invocation_receipts"} {
			var n int
			if err := r.db.Raw(q).Scan(&n).Error; err != nil || n != 0 || sends.Load() != 0 {
				t.Fatalf("rollback escaped %s n=%d %v", q, n, err)
			}
		}
		mediaSQL(t, r.db, "ALTER TABLE task_events DROP CONSTRAINT inject_terminal_error")
		mediaSQL(t, r.db, "UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second',next_due=clock_timestamp() WHERE task_id=?", id)
		fresh := mediaServer(t, r.peer, "worker").srv.taskService
		fresh.PollOnce(t.Context())
		assertTerminal(t, r, id, task.StatusSucceeded)
		mediaDeliveryStep(t, fresh)
		var eventID string
		if err := r.db.Raw("SELECT event_id FROM task_deliveries WHERE target_type='customer' AND status='review'").Scan(&eventID).Error; err != nil || eventID == "" {
			t.Fatalf("missing review: %v", err)
		}
		r.policy["pause_delivery"] = true
		r.configure(t)
		if fresh.ReplayDelivery(t.Context(), r.org+1, eventID) == nil {
			t.Fatal("replay scope")
		}
		endpoint := "/api/admin/task-deliveries/" + eventID + "/replay"
		if w, _ := mediaReq(r.app, "POST", endpoint, r.key, fmt.Sprintf(`{"org_id":%d}`, r.org), nil); w.Code < 400 {
			t.Error("non-admin replay")
		}
		if w, _ := r.app.doAdmin(t, "POST", endpoint, map[string]any{"org_id": r.org + 1}); w.Code != 404 {
			t.Errorf("foreign delivery %d", w.Code)
		}
		if w, _ := r.app.doAdmin(t, "POST", endpoint, map[string]any{"org_id": r.org}); w.Code != 200 {
			t.Errorf("admin replay %d", w.Code)
		}
		var auditCount int64
		if err := r.db.Model(&AuditLog{}).Where("action=? AND target=?", "task_delivery_replay", eventID).Count(&auditCount).Error; err != nil || auditCount != 1 {
			t.Errorf("replay audit=%d %v", auditCount, err)
		}
		mediaDeliveryStep(t, fresh)
		if sends.Load() != 1 {
			t.Fatal("pause ignored")
		}
		r.policy["pause_delivery"] = false
		r.configure(t)
		mediaDeliveryStep(t, fresh)
		n := 0
		events.Range(func(k, v any) bool { n++; return true })
		path := mediaArtifacts(t, r, id, "video")[0]
		w, _ = mediaReq(r.app, "GET", path, r.key, "", nil)
		if w.Code != 200 || w.Body.String() != fixture || n != 1 || sends.Load() != 2 || ark.submits.Load() != 1 {
			t.Fatalf("recovery bytes=%d events=%d sends=%d creates=%d", w.Body.Len(), n, sends.Load(), ark.submits.Load())
		}
	})
	for _, split := range []bool{false, true} {
		for _, mode := range []string{"callback first", "poll first", "concurrent", "ack lost"} {
			t.Run(fmt.Sprintf("split=%v/%s", split, mode), func(t *testing.T) {
				var attempts atomic.Int64
				var ids sync.Map
				hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					body, _ := io.ReadAll(req.Body)
					id := req.Header.Get("X-Event-ID")
					if id == "" || req.Header.Get("X-Event") != "task.completed" || !strings.Contains(string(body), `"status":"succeeded"`) {
						t.Errorf("invalid customer event (%s) %s", id, body)
					}
					ids.Store(id, true)
					timestamp := req.Header.Get("X-LAIAI-Timestamp")
					mac := hmac.New(sha256.New, []byte("synthetic-hook-key"))
					mac.Write([]byte(timestamp + "."))
					mac.Write(body)
					if got := req.Header.Get("X-LAIAI-Signature"); got != "t="+timestamp+",v1="+hex.EncodeToString(mac.Sum(nil)) {
						t.Error("invalid callback signature")
					}
					switch attempts.Add(1) {
					case 1:
						if mode == "ack lost" {
							conn, _, err := w.(http.Hijacker).Hijack()
							if err != nil {
								t.Error(err)
								return
							}
							_ = conn.Close()
							return
						}
						w.WriteHeader(503)
					case 2:
						w.Header().Set("Retry-After", "80")
						w.WriteHeader(429)
					default:
						w.WriteHeader(204)
					}
				}))
				t.Cleanup(hook.Close)
				ark := newMockArk(t)
				ark.queryState.Store(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://cdn.example.invalid/a.mp4"},"usage":{"completion_tokens":1}}`)
				r := newMediaRig(t, ark.srv.URL, 10)
				secret, err := testKeyring(t).Encrypt("synthetic-hook-key")
				if err != nil {
					t.Fatal(err)
				}
				mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
				mediaSQL(t, r.db, `UPDATE organizations SET notify_email_enabled=true,notify_webhook_url=?,notify_webhook_secret_enc=?,notify_events='["task.completed"]' WHERE id=?`, "https://org.example.invalid/customer", secret, r.org)
				worker := r.app
				if split {
					r.app = mediaServer(t, r.db, "gateway")
					r.other = mediaServer(t, r.peer, "admin")
					worker = mediaServer(t, r.peer, "worker")
					if worker.srv.taskService.Notify == nil || worker.srv.taskService.Rec == nil || worker.srv.taskService.AssetConverter == nil || worker.srv.taskService.Forward == nil || len(worker.srv.taskService.CallbackSecret) == 0 || worker.srv.taskService.Gate != nil {
						t.Fatal("worker dependencies not isolated or incomplete")
					}
				}
				body := strings.TrimSuffix(mediaBody, "}") + fmt.Sprintf(`,"callback_url":%q}`, hook.URL+"/webhook?ticket=private")
				w, out := createMedia(r, "delivery", body)
				if w.Code != 202 {
					t.Fatalf("create %d %s", w.Code, w.Body.String())
				}
				id := out["id"].(string)
				path, sid := signedMediaEvent(t, r, id)
				cb := fmt.Sprintf(`{"id":"cgt-1","safety_identifier":%q,"status":"succeeded","content":{"video_url":"https://cdn.example.invalid/a.mp4"},"usage":{"completion_tokens":1}}`, sid)
				callback := func() {
					w, _ := mediaReq(r.other, "POST", path, "", cb, nil)
					if w.Code != 200 {
						t.Errorf("callback %d %s", w.Code, w.Body.String())
					}
				}
				poll := func() { worker.srv.taskService.PollOnce(t.Context()) }
				switch mode {
				case "callback first":
					callback()
					poll()
				case "poll first":
					poll()
					callback()
				case "concurrent":
					var wg sync.WaitGroup
					wg.Go(callback)
					wg.Go(poll)
					wg.Wait()
				case "ack lost":
					postMediaEvent(t, r, id, "cgt-1", "running")
					callback()
				}
				assertTerminal(t, r, id, task.StatusSucceeded)
				var leaks bool
				if err := r.db.Raw(`SELECT request_meta_json LIKE '%ticket=private%' FROM tasks WHERE task_id=?`, id).Scan(&leaks).Error; err != nil || leaks {
					t.Fatalf("callback address persisted in clear: %v", err)
				}
				if attempts.Load() != 0 {
					t.Fatal("callbacks must not run in the committing process")
				}
				// Replace the process after terminal commit. Two new workers
				// race for the same outbox item, one HTTP send per attempt.
				first, second := mediaServer(t, r.db, "worker"), mediaServer(t, r.peer, "worker")
				for i := 1; i <= 4; i++ {
					mediaSQL(t, r.db, "UPDATE task_deliveries SET next_due=clock_timestamp() WHERE task_id=?", id)
					var wg sync.WaitGroup
					for _, app := range []*gin999{first, second} {
						wg.Go(func() { mediaDeliveryStep(t, app.srv.taskService) })
					}
					wg.Wait()
					if attempts.Load() != int64(min(i, 3)) {
						t.Fatalf("after round %d sends=%d", i, attempts.Load())
					}
					if i == 2 {
						var wait float64
						if err := r.db.Raw(`SELECT extract(epoch FROM next_due-clock_timestamp()) FROM task_deliveries WHERE task_id=? AND target_type='customer' AND status='pending'`, id).Scan(&wait).Error; err != nil || wait < 79 {
							t.Fatalf("Retry-After ignored: %f %v", wait, err)
						}
					}
				}
				n := 0
				ids.Range(func(k, v any) bool { n++; return true })
				if n != 1 {
					t.Fatalf("customer event ids=%d", n)
				}
				for sql, want := range map[string]int{
					"SELECT count(*) FROM logs WHERE request_id=?":                                                             1,
					"SELECT count(*) FROM notify_outbox WHERE payload::jsonb->>'task_id'=?":                                    2,
					"SELECT count(*) FROM task_deliveries WHERE task_id=? AND status='acknowledged'":                           4,
					"SELECT count(*) FROM task_deliveries WHERE task_id=? AND status IN ('pending','review')":                  0,
					"SELECT sum(request_count) FROM usage_daily_stats WHERE org_id=(SELECT org_id FROM tasks WHERE task_id=?)": 1,
				} {
					var got int
					if err := r.db.Raw(sql, id).Scan(&got).Error; err != nil || got != want {
						t.Errorf("%s = %d, want %d, err=%v", sql, got, want, err)
					}
				}
				t.Logf("creates=%d customer sends=%d stable event IDs=1, invocation=1 notification targets=2", ark.submits.Load(), attempts.Load())
			})
		}
	}
}

// One task, one schema and one sequence across admission, timeout scan,
// signed binding, takeover, terminal commit and restarted delivery workers.
func exerciseDeliveryRecovery(t *testing.T, rollback bool) {
	const fixture = "deterministic-video-data"
	var creates, reads, deliveries atomic.Int32
	var eventIDs sync.Map
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unlock := func() { releaseOnce.Do(func() { close(release) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == "/receipt":
			if req.Header.Get("X-Event") != "task.completed" || req.Header.Get("X-Event-ID") == "" {
				t.Error("stale or unidentified event")
			}
			eventIDs.Store(req.Header.Get("X-Event-ID"), true)
			switch deliveries.Add(1) {
			case 1:
				w.WriteHeader(http.StatusServiceUnavailable)
			case 2:
				w.WriteHeader(http.StatusTooManyRequests)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		case req.URL.Path == "/video":
			io.WriteString(w, fixture)
		case req.Method == "POST":
			creates.Add(1)
			w.WriteHeader(http.StatusAccepted)
			w.(http.Flusher).Flush()
			<-req.Context().Done()
		case reads.Add(1) == 1:
			close(entered)
			<-release
			io.WriteString(w, `{"id":"paired","status":"running"}`)
		default:
			fmt.Fprintf(w, `{"id":"paired","status":"succeeded","content":{"video_url":"http://%s/video"},"usage":{"completion_tokens":1}}`, req.Host)
		}
	}))
	t.Cleanup(upstream.Close)
	r := newMediaRig(t, upstream.URL, 1)
	t.Cleanup(unlock)
	setupMediaProvider(t, r, "volcengine")
	// Receive headers from the local provider, then lose the response body
	// to a deterministic deadline. The actual remote create already ran.
	r.app.srv.taskService.Client.Transport = mediaRoundTrip(func(req *http.Request) (*http.Response, error) {
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil || req.Method != "POST" {
			return resp, err
		}
		_ = resp.Body.Close()
		return nil, context.DeadlineExceeded
	})
	body := strings.TrimSuffix(mediaBody, "}") + fmt.Sprintf(`,"callback_url":%q}`, upstream.URL+"/receipt")
	w, obj := createMedia(r, "paired-flow", body)
	if w.Code != 202 || obj["phase"] != "confirming" {
		t.Fatalf("lost response %d phase=%v", w.Code, obj["phase"])
	}
	id := obj["id"].(string)
	w, obj = mediaReq(r.other, "POST", mediaPath, r.key, body, map[string]string{"Idempotency-Key": "paired-flow"})
	if w.Code != 202 || obj["id"] != id || obj["phase"] != "confirming" || creates.Load() != 1 {
		t.Fatal("replayed POST or changed task identity")
	}
	mediaSQL(t, r.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
	var bound atomic.Bool
	const cb = "media:test:combined_bind"
	if err := r.db.Callback().Row().After("gorm:row").Register(cb, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "media_timeout_candidates") && bound.CompareAndSwap(false, true) {
			postMediaEvent(t, r, id, "paired", "running")
			mediaSQL(t, r.peer, "UPDATE task_runs SET next_due=clock_timestamp()+interval '1 hour' WHERE task_id=?", id)
		}
	}); err != nil {
		t.Fatal(err)
	}
	r.app.srv.taskService.PollOnce(t.Context())
	_ = r.db.Callback().Row().Remove(cb)
	if !bound.Load() || readRun(t, r.peer, id).Phase != "running" || reads.Load() != 0 {
		t.Fatal("stale timeout won or eager poll")
	}
	mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
	done := make(chan int, 1)
	go func() { done <- r.app.srv.taskService.PollOnce(t.Context()) }()
	select {
	case <-entered:
	case <-done:
		t.Fatal("first worker did not poll")
	case <-time.After(5 * time.Second):
		t.Fatal("poll start timeout")
	}
	first := readRun(t, r.peer, id)
	if rollback {
		mediaSQL(t, r.db, `ALTER TABLE task_events ADD CONSTRAINT no_commit CHECK (kind<>'terminal')`)
	}
	expireLease := func() {
		mediaSQL(t, r.db, "UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second',next_due=clock_timestamp() WHERE task_id=?", id)
	}
	expireLease()
	r.other.srv.taskService.PollOnce(t.Context())
	if readRun(t, r.peer, id).LeaseEpoch != first.LeaseEpoch+1 {
		t.Fatal("missing takeover")
	}
	restarted := mediaServer(t, r.peer, "worker").srv.taskService
	if rollback {
		var ok bool
		err := r.db.Raw(`SELECT EXISTS(SELECT 1 FROM tasks WHERE task_id=? AND status='running' AND upstream_task_id='paired')
            AND NOT EXISTS(SELECT 1 FROM task_events WHERE kind='terminal')
            AND NOT EXISTS(SELECT 1 FROM task_artifacts)
            AND NOT EXISTS(SELECT 1 FROM task_invocation_receipts)`, id).Scan(&ok).Error
		if err != nil || !ok || deliveries.Load() != 0 {
			t.Fatalf("rollback escaped=%t err=%v", !ok, err)
		}
		mediaSQL(t, r.db, "ALTER TABLE task_events DROP CONSTRAINT no_commit")
		expireLease()
		restarted.PollOnce(t.Context())
	}
	assertTerminal(t, r, id, task.StatusSucceeded)
	committed := readRun(t, r.peer, id)
	unlock()
	<-done
	for range 2 {
		postMediaEvent(t, r, id, "paired", "succeeded")
	}
	if final := readRun(t, r.db, id); final != committed {
		t.Fatalf("late data changed revision %v -> %v", committed, final)
	}
	for range 3 {
		mediaSQL(t, r.db, "UPDATE task_deliveries SET next_due=clock_timestamp() WHERE status='pending'")
		mediaDeliveryStep(t, restarted)
	}
	var receipts int
	if err := r.db.Raw(`SELECT count(*) FROM task_invocation_receipts`).Scan(&receipts).Error; err != nil || receipts != 1 {
		t.Fatalf("invocation receipts %d %v", receipts, err)
	}
	distinct := 0
	eventIDs.Range(func(k, v any) bool { distinct++; return true })
	if distinct != 1 || creates.Load() != 1 || deliveries.Load() != 3 || reads.Load() != map[bool]int32{false: 2, true: 3}[rollback] {
		t.Fatalf("creates=%d reads=%d deliveries=%d ids=%d", creates.Load(), reads.Load(), deliveries.Load(), distinct)
	}
	path := mediaArtifacts(t, r, id, "video")[0]
	w, _ = mediaReq(r.app, "GET", path, r.key, "", nil)
	hash := sha256.Sum256(w.Body.Bytes())
	if w.Code != 200 || hash != sha256.Sum256([]byte(fixture)) {
		t.Fatalf("download mismatch %d", w.Code)
	}
	t.Logf("sequence=confirming,bind,running,takeover,terminal,restart rollback=%t creates=%d reads=%d stale_writes=0 receipt=%d attempts=503,429,204 artifact=video sha256=%x", rollback, creates.Load(), reads.Load(), receipts, hash)
}
