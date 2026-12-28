package server

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

// Group creation is an upstream write. Neither a stale task nor a stale
// claim may start it, even if there was no competing owner or row update.
func TestM07AssetDispatchAfterWait(t *testing.T) {
	for _, mode := range []string{"valid", "claim", "task", "bind", "task-during-claim"} {
		t.Run(mode, func(t *testing.T) {
			r := setupAssetRig(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			var owners atomic.Int32
			const hook = "test:before_asset_group_dispatch"
			if err := r.db.Callback().Raw().Before("gorm:raw").Register(hook, func(tx *gorm.DB) {
				statement := tx.Statement.SQL.String()
				if !strings.Contains(statement, "task_runs") || !strings.Contains(statement, "FOR SHARE") || owners.Add(1) != 2 {
					return
				}
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					tx.AddError(ctx.Err())
				}
			}); err != nil {
				t.Fatal(err)
			}
			body := r.assetBody("wait")
			done := make(chan int, 1)
			go func() { w, _ := mediaReq(r.app, "POST", "/v1/video/generations", r.key, body, nil); done <- w.Code }()
			select {
			case <-entered:
			case code := <-done:
				t.Fatalf("no asset reservation, status %d", code)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			var taskID, claimID string
			if err := r.peer.Raw("SELECT task_id FROM task_runs WHERE phase='reserved' AND admitted").Row().Scan(&taskID); err != nil {
				t.Fatal(err)
			}
			if err := r.peer.Raw("SELECT id::text FROM asset_claims WHERE kind='group' AND state='reserved'").Row().Scan(&claimID); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "task", "task-during-claim":
				mediaSQL(t, r.peer, "UPDATE task_runs SET lease_until=clock_timestamp()+interval '1200 milliseconds' WHERE task_id=?", taskID)
			case "bind":
				mediaSQL(t, r.peer, "UPDATE task_runs SET bind_deadline=clock_timestamp()+interval '1200 milliseconds' WHERE task_id=?", taskID)
			case "claim":
				mediaSQL(t, r.peer, "UPDATE asset_claims SET lease_until=clock_timestamp()+interval '1200 milliseconds' WHERE id::text=?", claimID)
			}
			id := claimID
			clock := "lease_until"
			target := "asset_claims WHERE id::text=?"
			switch mode {
			case "task", "bind":
				id, target = taskID, "task_runs WHERE task_id=?"
				if mode == "bind" {
					clock = "bind_deadline"
				}
			case "task-during-claim":
				id = taskID
				clock = "(SELECT lease_until FROM task_runs WHERE task_id=?)"
				target = "asset_claims WHERE kind='group' AND state='reserved'"
			}
			query := "SELECT floor(extract(epoch FROM (" + clock + "-clock_timestamp()))*1000)::bigint FROM " + target
			holdWriterUntil(t, ctx, r.peer, query, id, mode != "valid", unblock, done)
			select {
			case code := <-done:
				if mode == "valid" {
					if code != http.StatusAccepted || r.groups.Load() != 1 || r.assets.Load() != 1 || r.creates.Load() != 1 {
						t.Fatalf("live group status=%d groups=%d assets=%d creates=%d", code, r.groups.Load(), r.assets.Load(), r.creates.Load())
					}
					return
				}
				if code < 400 || r.groups.Load() != 0 || r.assets.Load() != 0 || r.creates.Load() != 0 {
					t.Fatalf("late write status=%d groups=%d assets=%d creates=%d", code, r.groups.Load(), r.assets.Load(), r.creates.Load())
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			r.count(t, "SELECT count(*) FROM asset_claims WHERE state<>'reserved' OR dispatch_id<>''", 0)
			r.count(t, "SELECT count(*) FROM plugin_assets", 0)
			r.count(t, "SELECT count(*) FROM tasks", 0)
			r.count(t, "SELECT count(*) FROM ledger_holds", 0)
		})
	}
}
