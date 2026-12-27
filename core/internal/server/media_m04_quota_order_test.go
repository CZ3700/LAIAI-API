package server

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

// Stop the second submission immediately after the successful Key UPDATE.
// Release it as soon as the first terminal transition attempts the same key,
// or touches the ledger first. Reversed ordering yields a real PG deadlock.
func TestM04QuotaLedgerOrder(t *testing.T) {
	for _, status := range []string{"failed", "succeeded", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 0)
			id := submitVideoTask(t, r.app, r.key)
			path, sid := signedMediaEvent(t, r, id)
			incoming, proceed := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(proceed) })
			defer release()
			var deadlock, wrongOrder atomic.Bool
			var first atomic.Bool
			observe := func(tx *gorm.DB) {
				if tx.Error != nil && strings.Contains(tx.Error.Error(), "40P01") {
					deadlock.Store(true)
				}
			}
			adjustsQuota := func(tx *gorm.DB) bool {
				sql := tx.Statement.SQL.String()
				return strings.HasPrefix(sql, "UPDATE api_keys") && strings.Contains(sql, "used_amount")
			}
			if err := r.db.Callback().Raw().After("gorm:raw").Register("m04:new_key", func(tx *gorm.DB) {
				observe(tx)
				if tx.Error == nil && adjustsQuota(tx) {
					close(incoming)
					select {
					case <-proceed:
					case <-time.After(8 * time.Second):
						t.Error("terminal did not reach Key or ledger")
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			if err := r.db.Callback().Update().After("gorm:update").Register("m04:new_ledger", observe); err != nil {
				t.Fatal(err)
			}
			if err := r.peer.Callback().Raw().Before("gorm:raw").Register("m04:terminal_key", func(tx *gorm.DB) {
				if adjustsQuota(tx) && first.CompareAndSwap(false, true) {
					release()
				}
			}); err != nil {
				t.Fatal(err)
			}
			if err := r.peer.Callback().Raw().After("gorm:raw").Register("m04:terminal_key_error", observe); err != nil {
				t.Fatal(err)
			}
			if err := r.peer.Callback().Update().After("gorm:update").Register("m04:terminal_ledger", func(tx *gorm.DB) {
				observe(tx)
				if tx.Error == nil && tx.Statement.Table == "ledger_accounts" && first.CompareAndSwap(false, true) {
					wrongOrder.Store(true)
					release()
				}
			}); err != nil {
				t.Fatal(err)
			}
			posted := make(chan int, 1)
			go func() { w, _ := createMedia(r, "next-job", mediaBody); posted <- w.Code }()
			select {
			case code := <-posted:
				t.Fatalf("creation skipped quota update: %d", code)
			case <-incoming:
			case <-time.After(10 * time.Second):
				t.Fatal("no quota reservation")
			}
			cb, _ := mediaReq(r.other, "POST", path, "", fmt.Sprintf(`{"id":"cgt-1","safety_identifier":%q,"status":%q,"content":{"video_url":"https://media.invalid/day.mp4"},"usage":{"completion_tokens":100}}`, sid, status), nil)
			release()
			code := <-posted
			if !first.Load() || wrongOrder.Load() || deadlock.Load() || cb.Code != 200 || code != 202 || ark.submits.Load() != 2 {
				t.Fatalf("ledger first=%t SQLSTATE 40P01=%t callback=%d submission=%d posts=%d", wrongOrder.Load(), deadlock.Load(), cb.Code, code, ark.submits.Load())
			}
			assertTerminal(t, r, id, status)
			var ok bool
			if err := r.peer.Raw(`SELECT k.used_amount=t.cost_usd+n.hold_amount_usd AND h.status=CASE WHEN t.status='succeeded' THEN 1 ELSE 2 END
                AND open_hold.status=0 AND n.status='queued'
                FROM tasks t JOIN api_keys k ON k.id=t.api_key_id JOIN ledger_holds h ON t.hold_id=h.id
                JOIN tasks n ON n.api_key_id=t.api_key_id AND n.id<>t.id JOIN ledger_holds open_hold ON open_hold.id=n.hold_id
                WHERE t.task_id=?`, id).Scan(&ok).Error; err != nil || !ok {
				t.Fatalf("inconsistent task, hold or key usage: %v", err)
			}
		})
	}
}

func TestM02QuotaStorageError(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 0)
			key := "quota-error"
			if version == 1 {
				key = ""
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			mediaSQL(t, r.db, `ALTER TABLE api_keys ADD CONSTRAINT reject_test_usage CHECK(used_amount=0)`)
			code, _ := createMedia(r, key, mediaBody)
			var empty bool
			err := r.peer.Raw(`SELECT NOT EXISTS(SELECT 1 FROM tasks) AND NOT EXISTS(SELECT 1 FROM ledger_holds WHERE ref_type='task')`).Scan(&empty).Error
			if err != nil || code.Code != 503 || !empty || ark.submits.Load() != 0 {
				t.Fatalf("storage error mapped to %d, empty=%v calls=%d err=%v", code.Code, empty, ark.submits.Load(), err)
			}
			mediaSQL(t, r.db, `ALTER TABLE api_keys DROP CONSTRAINT reject_test_usage`)
			retried, _ := createMedia(r, key, mediaBody)
			if retried.Code != 202 || ark.submits.Load() != 1 {
				t.Fatalf("corrected storage: retry=%d creates=%d", retried.Code, ark.submits.Load())
			}

		})
	}
}
