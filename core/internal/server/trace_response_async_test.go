package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

// Exercise the real front door, a separate DB pool and a fresh worker. Every
// request gets a host ID, while only the creation owns the invocation.
func traceBackground(t *testing.T, lookup http.HandlerFunc) (*mediaRig, string, *atomic.Int32) {
	t.Helper()
	var posts atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "POST" && req.URL.Path == "/responses" {
			posts.Add(1)
			fmt.Fprint(w, backgroundQueued)
			return
		}
		lookup(w, req)
	}))
	t.Cleanup(up.Close)
	r := newMediaRig(t, "http://127.0.0.1:1", 20)
	cli := testredis.Start(t)
	for _, app := range []*gin999{r.app, r.other} {
		app.srv.relay.UseRedisRateLimiter(cli)
	}
	setupResponsesChannel(t, r.app, up.URL)
	p := storedProfile(float64(r.org))
	p["features"].(map[string]any)["background"] = map[string]any{"level": "native"}
	testProfile(t, r.app, up.URL, p)
	w, out := mediaReq(r.app, "POST", "/v1/responses", r.key, `{"model":"test-model","input":"trace-fixture-marker","store":true,"background":true}`, nil)
	id := w.Header().Get("X-Request-Id")
	if w.Code != 200 || id == "" || out["status"] != "queued" || posts.Load() != 1 {
		t.Fatalf("submit status=%d calls=%d", w.Code, posts.Load())
	}
	return r, id, &posts
}

func TestE06ResponseTraceFence(t *testing.T) {
	var gets atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	r, id, posts := traceBackground(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" || req.URL.Path != "/responses/resp_a" {
			t.Error("unexpected control call")
		}
		if gets.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-req.Context().Done():
				return
			}
		}
		fmt.Fprint(w, protocolResponseOK)
	})
	defer unblock()
	mediaSQL(t, r.db, "UPDATE relay_response_jobs SET next_poll=0")
	done := make(chan error, 1)
	go func() {
		_, err := r.other.srv.relay.PollResponsesOnce(t.Context(), 1)
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("worker did not poll %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("missing lookup")
	}
	const path = "/v1/responses/resp_a"
	w, _ := mediaReq(r.app, "POST", path+"/cancel", r.key, "", nil)
	if w.Code != 409 || gets.Load() != 1 {
		t.Fatalf("lease loser status=%d dispatched=%d", w.Code, gets.Load())
	}
	mediaSQL(t, r.db, "UPDATE relay_response_jobs SET lease_until=0")
	w, _ = mediaReq(r.app, "GET", path, r.key, "", nil)
	if w.Code != 200 || w.Header().Get("X-Request-Id") == id {
		t.Errorf("takeover status=%d or physical request reused", w.Code)
	}
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	r.app.srv.relay.Rec.Close()
	r.other.srv.relay.Rec.Close()
	var rows []invocation.Attempt
	if err := r.peer.Where("org_id=?", r.org).Order("event_seq").Find(&rows).Error; err != nil || len(rows) != 3 || gets.Load() != 2 || posts.Load() != 1 {
		t.Fatalf("attempts=%d posts=%d gets=%d err=%v", len(rows), posts.Load(), gets.Load(), err)
	}
	for i, want := range []string{"pending", "unknown", "completed"} {
		a := rows[i]
		if a.RequestID != id || a.Attempt != 1 || a.EventSeq != i+1 || a.Terminal != want || a.Protocol != "responses" || (i > 0 && a.Operation != "task_poll") {
			t.Errorf("event %d linked=%v seq=%d op=%s terminal=%s", i, a.RequestID == id, a.EventSeq, a.Operation, a.Terminal)
		}
	}
}

func TestE06ResponseTraceRecovery(t *testing.T) {
	var gets atomic.Int32
	r, id, posts := traceBackground(t, func(w http.ResponseWriter, req *http.Request) {
		if gets.Add(1) == 1 {
			fmt.Fprint(w, strings.Replace(backgroundQueued, "queued", "in_progress", 1))
			return
		}
		fmt.Fprint(w, protocolResponseOK)
	})
	r.app.srv.relay.Rec.Close()
	path := "/v1/responses/resp_a"
	if w, _ := mediaReq(r.other, "GET", path, r.key, "", nil); w.Code != 200 {
		t.Fatalf("status poll returned %d", w.Code)
	}
	// Simulate loss of buffered telemetry after the durable observation and
	// force the first settlement to roll back. Only a new worker can recover.
	r.other.srv.relay.Rec.Close()
	mediaSQL(t, r.db, "ALTER TABLE logs ADD CONSTRAINT reject_completion CHECK(status<>'success') NOT VALID")
	if w, _ := mediaReq(r.other, "GET", path, r.key, "", nil); w.Code != 503 {
		t.Fatalf("expected settlement rollback, got %d", w.Code)
	}
	mediaSQL(t, r.db, "ALTER TABLE logs DROP CONSTRAINT reject_completion")
	worker := mediaServer(t, r.peer, "worker")
	for _, want := range []int{1, 0} {
		n, err := worker.srv.relay.PollResponsesOnce(t.Context(), 1)
		if err != nil || n != want {
			t.Fatalf("recover n=%d want=%d err=%v", n, want, err)
		}
	}
	worker.srv.relay.Rec.Close()
	rows, err := invocation.LoadAttempts(t.Context(), r.db, r.org, id)
	if err != nil || len(rows) != 3 || gets.Load() != 2 || posts.Load() != 1 {
		t.Fatalf("attempts=%d posts=%d gets=%d err=%v", len(rows), posts.Load(), gets.Load(), err)
	}
	for i, want := range []string{"pending", "pending", "completed"} {
		if rows[i].Attempt != 1 || rows[i].EventSeq != i+1 || rows[i].Terminal != want {
			t.Fatalf("event %d seq=%d terminal=%s", i, rows[i].EventSeq, rows[i].Terminal)
		}
	}
	if !rows[2].UsagePresent || rows[2].OutputTokens != 5 || strings.Contains(fmt.Sprint(rows), "trace-fixture-marker") {
		t.Error("missing usage or unsafe recovery event")
	}
}

func TestE06ResponsePendingArchive(t *testing.T) {
	var cancels atomic.Int32
	r, id, posts := traceBackground(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "POST" || req.URL.Path != "/responses/resp_a/cancel" {
			t.Error("unexpected control call")
		}
		cancels.Add(1)
		fmt.Fprint(w, `{"id":"resp_a","object":"response","model":"private-model","status":"cancelled","output":[],"usage":{"input_tokens":5,"output_tokens":0}}`)
	})
	r.app.srv.relay.Rec.Close()
	// Age only the invocation, not the unexpired job or its tenant binding.
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -45)
	mediaSQL(t, r.db, "UPDATE logs SET created_at=? WHERE request_id=?", old, id)
	if _, err := invocation.SyncDailyStatsRange(t.Context(), r.db, time.UTC, old, old.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := r.db.Raw("SELECT coalesce(sum(request_count),0) FROM usage_daily_stats WHERE org_id=?", r.org).Scan(&n).Error; err != nil || n != 0 {
		t.Errorf("pending counted as terminal n=%d err=%v", n, err)
	}
	if count, err := invocation.ArchiveOldInvocations(t.Context(), r.db, time.UTC, now, 30, 10); err != nil || count != 1 {
		t.Fatalf("archive count=%d err=%v", count, err)
	}
	for range 2 {
		w, out := mediaReq(r.other, "POST", "/v1/responses/resp_a/cancel", r.key, "", nil)
		if w.Code != 200 || out["status"] != "cancelled" {
			t.Fatalf("cancel status=%d", w.Code)
		}
	}
	r.other.srv.relay.Rec.Close()
	var log invocation.InvocationArchive
	if err := r.db.Where("org_id=? AND request_id=?", r.org, id).Take(&log).Error; err != nil || log.FinishReason != "cancelled" || log.Attempts != 1 || cancels.Load() != 1 || posts.Load() != 1 {
		t.Fatalf("archived finish=%s calls=%d/%d err=%v", log.FinishReason, posts.Load(), cancels.Load(), err)
	}
	if err := r.db.Raw("SELECT coalesce(sum(request_count),0) FROM usage_daily_stats WHERE org_id=?", r.org).Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("final rollup n=%d err=%v", n, err)
	}
	rows, err := invocation.LoadAttempts(t.Context(), r.db, r.org, id)
	if err != nil || len(rows) != 2 || rows[1].EventSeq != 2 || rows[1].Terminal != "canceled" || rows[1].Operation != "task_cancel" {
		t.Fatalf("cancel events=%d err=%v", len(rows), err)
	}
	w, _ := r.app.do(t, "GET", fmt.Sprintf("/api/v1/logs/%d/attempts", log.ID), r.token, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), id) || strings.Contains(w.Body.String(), "trace-fixture-marker") {
		t.Fatalf("archived detail status=%d", w.Code)
	}
}

func TestE06ResponseLateUsage(t *testing.T) {
	var gets atomic.Int32
	r, id, posts := traceBackground(t, func(w http.ResponseWriter, req *http.Request) {
		body := protocolResponseOK
		if gets.Add(1) == 1 {
			body, _, _ = strings.Cut(body, `,"usage":`)
			body += "}"
		}
		fmt.Fprint(w, body)
	})
	for range 2 {
		w, out := mediaReq(r.other, "GET", "/v1/responses/resp_a", r.key, "", nil)
		if w.Code != 200 || out["status"] != "completed" {
			t.Fatalf("control status=%d", w.Code)
		}
	}
	r.app.srv.relay.Rec.Close()
	r.other.srv.relay.Rec.Close()
	rows, err := invocation.LoadAttempts(t.Context(), r.db, r.org, id)
	if err != nil || len(rows) != 3 || gets.Load() != 2 || posts.Load() != 1 {
		t.Fatalf("attempts=%d posts=%d gets=%d err=%v", len(rows), posts.Load(), gets.Load(), err)
	}
	if rows[1].Terminal != "pending_usage" || rows[1].UsagePresent || rows[2].Terminal != "completed" || !rows[2].UsagePresent {
		t.Fatalf("duplicate final or invented usage %s/%s", rows[1].Terminal, rows[2].Terminal)
	}
}

func TestE06ResponseConcurrentRecovery(t *testing.T) {
	var cancels, gets atomic.Int32
	r, id, posts := traceBackground(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.Method + " " + req.URL.Path {
		case "POST /responses/resp_a/cancel":
			cancels.Add(1)
			w.WriteHeader(503)
			fmt.Fprint(w, `{"error":"trace-private"}`)
		case "GET /responses/resp_a":
			gets.Add(1)
			fmt.Fprint(w, protocolResponseOK)
		default:
			t.Error("unexpected provider call")
			w.WriteHeader(404)
		}
	})
	r.app.srv.relay.Rec.Close()
	const path = "/v1/responses/resp_a/cancel"
	if w, _ := mediaReq(r.other, "POST", path, r.key, "", nil); w.Code != 502 {
		t.Fatalf("cancel status=%d", w.Code)
	}
	mediaSQL(t, r.db, "ALTER TABLE logs ADD CONSTRAINT block_trace_commit CHECK(status<>'success') NOT VALID")
	// An ambiguous cancel is never repeated. The follow-up GET can deliver
	// a final observation while the aggregate still rolls back.
	if w, _ := mediaReq(r.other, "POST", path, r.key, "", nil); w.Code != 503 {
		t.Fatalf("rollback status=%d", w.Code)
	}
	r.other.srv.relay.Rec.Close()
	mediaSQL(t, r.db, "ALTER TABLE logs DROP CONSTRAINT block_trace_commit")
	workers := []*gin999{mediaServer(t, r.db, "worker"), mediaServer(t, r.peer, "worker")}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, worker := range workers {
		wg.Go(func() {
			<-start
			if _, err := worker.srv.relay.PollResponsesOnce(t.Context(), 1); err != nil {
				t.Errorf("concurrent reconciliation: %v", err)
			}
		})
	}
	close(start)
	wg.Wait()
	for _, worker := range workers {
		if n, err := worker.srv.relay.PollResponsesOnce(t.Context(), 1); err != nil || n != 0 {
			t.Fatalf("replayed reconciliation n=%d err=%v", n, err)
		}
		worker.srv.relay.Rec.Close()
	}
	rows, err := invocation.LoadAttempts(t.Context(), r.db, r.org, id)
	if err != nil || len(rows) != 3 || posts.Load() != 1 || gets.Load() != 1 || cancels.Load() != 1 {
		t.Fatalf("events=%d submit=%d cancel=%d poll=%d err=%v", len(rows), posts.Load(), cancels.Load(), gets.Load(), err)
	}
	if a := rows[1]; a.Terminal != "unknown" || a.Operation != "task_cancel" || a.StatusCode != 502 || a.ErrorFamily == "" {
		t.Errorf("lost cancel response was treated as a final result, terminal=%s operation=%s code=%d family=%s", a.Terminal, a.Operation, a.StatusCode, a.ErrorFamily)
	}
	if a := rows[2]; a.Terminal != "completed" || a.Operation != "task_poll" || a.EventSeq != 3 || a.DispatchUs <= 0 || a.FirstByteUs < a.DispatchUs || a.ReleasedUs < a.FirstByteUs {
		t.Error("recovery replaced the winning observation")
	}
	var aggregates int
	if err := r.db.Raw("SELECT sum(request_count) FROM usage_daily_stats WHERE org_id=?", r.org).Scan(&aggregates).Error; err != nil || aggregates != 1 || strings.Contains(fmt.Sprint(rows), "trace-private") {
		t.Fatalf("aggregate=%d err=%v or unsafe details", aggregates, err)
	}
}
