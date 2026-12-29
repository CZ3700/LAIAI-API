package server

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/task"
)

func TestE06MediaTraceRace(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 10)
	other, _ := seedUserSession(t, r.app, "other-trace@example.com")
	w, out := createMedia(r, "media-chain", mediaBody)
	origin := w.Header().Get("X-Request-Id")
	id, _ := out["id"].(string)
	again, replay := createMedia(r, "media-chain", mediaBody)
	if w.Code != 202 || origin == "" || id == "" || id == origin || replay["id"] != id || again.Header().Get("X-Request-Id") == origin {
		t.Fatalf("create=%d replay=%d", w.Code, again.Code)
	}
	if got, err := task.TraceOrigin(t.Context(), r.peer, r.org+1, id); err != nil || got != id {
		t.Fatalf("cross-tenant task mapping was disclosed err=%v", err)
	}
	path, sid := signedMediaEvent(t, r, id)
	if w, _ := mediaReq(r.other, "POST", path, "", `{"challenge":"trace-marker"}`, nil); w.Code != 200 {
		t.Fatalf("challenge HTTP %d", w.Code)
	}
	postMediaEvent(t, r, id, "cgt-1", "running")
	var n int64
	if err := r.peer.Table("invocation_attempts").Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("premature terminal n=%d err=%v", n, err)
	}
	raw := fmt.Sprintf(`{"id":"cgt-1","status":"succeeded","safety_identifier":%q,"content":{"video_url":"https://media.invalid/result?sig=trace-marker"},"usage":{"completion_tokens":90,"vendor_data":"trace-marker"}}`, sid)
	ark.queryState.Store(raw)
	mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", id)
	// Fail after the transactional invocation projection. Neither that projection
	// nor its detail may escape a failed M05 commit.
	mediaSQL(t, r.db, "ALTER TABLE task_deliveries ADD CONSTRAINT fail_trace_delivery CHECK(target_type<>'invocation') NOT VALID")
	if w, _ := mediaReq(r.other, "POST", path, "", raw, nil); w.Code != 503 {
		t.Fatalf("expected M05 rollback status=%d", w.Code)
	}
	for _, name := range []string{"invocation_attempts", "logs", "task_invocation_receipts", "task_events"} {
		if err := r.db.Table(name).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("escaped rollback %s n=%d err=%v", name, n, err)
		}
	}
	mediaSQL(t, r.db, "ALTER TABLE task_deliveries DROP CONSTRAINT fail_trace_delivery")
	worker := mediaServer(t, r.peer, "worker")
	peer := mediaServer(t, r.db, "all")
	callback := func() {
		if w, _ := mediaReq(peer, "POST", path, "", raw, nil); w.Code != 200 {
			t.Errorf("callback HTTP %d", w.Code)
		}
	}
	var wg sync.WaitGroup
	wg.Go(callback)
	wg.Go(func() { worker.srv.taskService.PollOnce(t.Context()) })
	wg.Wait()
	callback()
	assertTerminal(t, r, id, task.StatusSucceeded)
	var log invocation.Invocation
	if err := r.db.Where("request_id=? AND org_id=?", id, r.org).Take(&log).Error; err != nil || log.Attempts != 1 || ark.submits.Load() != 1 {
		t.Fatalf("aggregate attempts=%d submits=%d err=%v", log.Attempts, ark.submits.Load(), err)
	}
	if err := r.db.Raw("SELECT sum(request_count) FROM usage_daily_stats WHERE org_id=?", r.org).Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("daily=%d err=%v", n, err)
	}
	rows, err := invocation.LoadAttempts(t.Context(), r.peer, r.org, origin)
	if err != nil || len(rows) != 1 {
		t.Fatalf("committed attempts=%d err=%v", len(rows), err)
	}
	a := rows[0]
	if a.RequestID != origin || a.Attempt != 1 || a.EventSeq != 1 || a.Operation != "task_create" || a.Terminal != "completed" || a.Delivery != "available" || a.Effect != "accepted" || !a.UsagePresent || a.OutputTokens != 90 || strings.Contains(fmt.Sprint(rows), "trace-marker") {
		t.Fatalf("media operation=%s terminal=%s delivery=%s effect=%s", a.Operation, a.Terminal, a.Delivery, a.Effect)
	}
	url := fmt.Sprintf("/api/v1/logs/%d/attempts", log.ID)
	for _, mode := range []string{"hot", "archive"} {
		if mode == "archive" {
			now := time.Now().UTC()
			mediaSQL(t, r.db, "UPDATE logs SET created_at=? WHERE id=?", now.AddDate(0, 0, -40), log.ID)
			if count, err := invocation.ArchiveOldInvocations(t.Context(), r.db, time.UTC, now, 30, 10); err != nil || count != 1 {
				t.Fatalf("archive n=%d err=%v", count, err)
			}
			callback()
		}
		w, _ := r.other.do(t, "GET", url, r.token, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), origin) || !strings.Contains(w.Body.String(), "completed") || strings.Contains(w.Body.String(), "trace-marker") {
			t.Errorf("%s detail status=%d, missing origin or leaked content", mode, w.Code)
		}
		w, _ = r.other.do(t, "GET", url, other, nil)
		if w.Code != 404 || strings.Contains(w.Body.String(), origin) {
			t.Errorf("%s cross-tenant status=%d", mode, w.Code)
		}
	}
	if err := r.peer.Table("invocation_attempts").Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("replayed after archive n=%d err=%v", n, err)
	}
	if err := r.peer.Table("logs").Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("reinserted hot log n=%d err=%v", n, err)
	}
}

func TestE06MediaTraceCascade(t *testing.T) {
	r := setupMediaCascade(t, 1)
	revision := traceRouteRevision(t, r.mediaRig)
	id := r.create(t)
	mediaSQL(t, r.db, "UPDATE channels SET priority=priority+1 WHERE name='enhance'")
	r.other.srv.taskService.PollOnce(t.Context())
	worker := mediaServer(t, r.peer, "worker")
	worker.srv.taskService.PollOnce(t.Context())
	worker.srv.taskService.PollOnce(t.Context())
	assertTerminal(t, r.mediaRig, id, task.StatusSucceeded)
	var state struct {
		InitialRequestID string
		Attempts         int
	}
	if err := r.db.Raw("SELECT initial_request_id,attempts FROM logs l JOIN task_runs r ON r.org_id=l.org_id AND r.task_id=l.request_id WHERE l.request_id=?", id).Scan(&state).Error; err != nil {
		t.Fatal(err)
	}
	rows, err := invocation.LoadAttempts(t.Context(), r.db, r.org, state.InitialRequestID)
	if err != nil || len(rows) != 2 || state.Attempts != 2 {
		t.Fatalf("cascade attempts=%d projected=%d err=%v", state.Attempts, len(rows), err)
	}
	checkTraceWire(t, rows[0], revision, "ark-v3", 200)
	checkTraceWire(t, rows[1], revision, "mediakit-v1", 200)
	if rows[0].Attempt != 1 || rows[0].Operation != "task_create" || rows[0].Delivery != "none" || rows[0].Terminal != "draft_ready" || rows[1].Attempt != 2 || rows[1].Operation != "task_enhance" || rows[1].Terminal != "completed" || rows[1].Delivery != "available" || rows[1].ChannelID == rows[0].ChannelID || strings.Contains(fmt.Sprint(rows), "private") {
		t.Error("lost the draft/enhancement boundary or exposed private data")
	}
}

func TestE06MediaTraceFallback(t *testing.T) {
	for _, mode := range []string{"paused", "closed", "unavailable", "step-read", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 10)
			w, out := createMedia(r, mode, mediaBody)
			id := out["id"].(string)
			origin := w.Header().Get("X-Request-Id")
			rec := r.other.srv.taskService.Rec
			switch mode {
			case "paused":
				rec.PauseAttempts(true)
			case "closed":
				rec.Close()
			case "step-read":
				mediaSQL(t, r.db, "ALTER TABLE task_steps RENAME COLUMN intent_at TO unavailable_for_trace")
			case "unavailable":
				mediaSQL(t, r.db, "ALTER TABLE invocation_attempts ADD CONSTRAINT exclude_detail CHECK(false) NOT VALID")
			case "legacy":
				mediaSQL(t, r.db, "UPDATE task_runs SET initial_request_id='' WHERE task_id=?", id)
				origin = id
			}
			for range 2 {
				postMediaEvent(t, r, id, "cgt-1", "failed")
			}
			assertTerminal(t, r, id, task.StatusFailed)
			var n int64
			for _, table := range []string{"task_invocation_receipts", "task_deliveries", "logs"} {
				if err := r.peer.Table(table).Count(&n).Error; err != nil || n != 1 {
					t.Fatalf("missing or duplicate %s n=%d err=%v", table, n, err)
				}
			}
			rows, err := invocation.LoadAttempts(t.Context(), r.db, r.org, origin)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "legacy" {
				if len(rows) != 1 || rows[0].Terminal != "failed" || rows[0].Effect != "accepted" {
					t.Fatalf("old origin rows=%d", len(rows))
				}
				return
			}
			if len(rows) != 0 {
				t.Fatalf("unexpected detail rows=%d", len(rows))
			}
			if mode != "paused" && rec.AttemptDrops() != 1 {
				t.Errorf("attempt drop count=%d", rec.AttemptDrops())
			}
		})
	}
}
