package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

// A channel read is never authorization, even when concurrent tasks share
// it. Revoke it after the primary SELECT and before credential selection.
func TestM03ChannelRevokedDuringBatchRead(t *testing.T) {
	const jobs = 8
	var creates, polls, reads atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			fmt.Fprintf(w, `{"id":"batch-%d"}`, creates.Add(1))
			return
		}
		polls.Add(1)
		io.WriteString(w, `{"status":"running"}`)
	}))
	t.Cleanup(up.Close)
	rig := newMediaRig(t, up.URL, 60)
	ids := make([]string, jobs)
	for i := range ids {
		ids[i] = submitVideoTask(t, rig.app, rig.key)
	}
	var channel uint64
	if err := rig.db.Raw("SELECT channel_id FROM tasks WHERE task_id=?", ids[0]).Scan(&channel).Error; err != nil || channel == 0 {
		t.Fatalf("missing channel: %v", err)
	}
	worker := rig.other.srv.taskService
	worker.PollConcurrency = jobs
	entered, release := make(chan struct{}), make(chan struct{})
	allow := sync.OnceFunc(func() { close(release) })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	defer allow()
	if err := rig.peer.Callback().Query().After("gorm:query").Register("test:revoke_after_channel", func(tx *gorm.DB) {
		if tx.Statement.Table != "channels" || tx.Error != nil || tx.RowsAffected == 0 {
			return
		}
		if reads.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}); err != nil {
		t.Fatal(err)
	}
	due := func() { mediaSQL(t, rig.db, "UPDATE task_runs SET next_due=clock_timestamp()") }
	due()
	done := make(chan int, 1)
	go func() { done <- worker.PollOnce(ctx) }()
	select {
	case <-entered:
	case n := <-done:
		t.Fatalf("did not observe a channel load, claims=%d", n)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mediaSQL(t, rig.db, "UPDATE channels SET status=0 WHERE id=?", channel)
	allow()
	if n := <-done; n != jobs || ctx.Err() != nil || polls.Load() != 0 {
		t.Fatalf("revoked batch claims=%d calls=%d error=%v", n, polls.Load(), ctx.Err())
	}
	first := reads.Load()
	mediaSQL(t, rig.db, "UPDATE channels SET status=1 WHERE id=?", channel)
	due()
	if n := worker.PollOnce(ctx); n != jobs || ctx.Err() != nil || polls.Load() != jobs || creates.Load() != jobs || reads.Load() <= first {
		t.Fatalf("fresh batch claims=%d reads=%d/%d creates=%d calls=%d error=%v", n, first, reads.Load(), creates.Load(), polls.Load(), ctx.Err())
	}
	for _, id := range ids {
		run := readRun(t, rig.db, id)
		if run.PollCount != 2 || run.Phase != "running" || run.LeaseOwner != "" {
			t.Fatalf("recovery: %+v", run)
		}
	}
	t.Logf("channel loads first=%d second=%d, queries after reactivation=%d", first, reads.Load()-first, polls.Load())
}
