package server

import (
	"fmt"
	"testing"
)

// The second gateway must block on the API key before touching the ledger.
// withMediaReservation uses PostgreSQL lock observations for this barrier.
func TestM04QuotaLedgerOrder(t *testing.T) {
	for _, status := range []string{"failed", "succeeded", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 0)
			id := submitVideoTask(t, r.app, r.key)
			path, sid := signedMediaEvent(t, r, id)
			withMediaReservation(t, r, func() error {
				cb, _ := mediaReq(r.other, "POST", path, "", fmt.Sprintf(`{"id":"cgt-1","safety_identifier":%q,"status":%q,"content":{"video_url":"https://media.invalid/day.mp4"},"usage":{"completion_tokens":100}}`, sid, status), nil)
				if cb.Code != 200 {
					return fmt.Errorf("callback status %d", cb.Code)
				}
				return nil
			})
			if ark.submits.Load() != 2 {
				t.Fatalf("vendor submissions: %d", ark.submits.Load())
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

// An old job can outlive the existence of its API key. A missing key has
// no counters. A key now owned by a different org is a conflict instead.
func TestM04TerminalKeyOwnership(t *testing.T) {
	for _, removed := range []bool{false, true} {
		t.Run(fmt.Sprintf("deleted-%t", removed), func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 0)
			id := submitVideoTask(t, r.app, r.key)
			var keyID uint64
			if err := r.peer.Table("tasks").Where("task_id=?", id).Select("api_key_id").Scan(&keyID).Error; err != nil || keyID == 0 {
				t.Fatal(err)
			}
			if removed {
				mediaSQL(t, r.db, "DELETE FROM api_keys WHERE id=?", keyID)
			} else {
				_, otherOrg := seedUserSession(t, r.app, "new-owner@example.com")
				if uint64(otherOrg) == r.org {
					t.Fatal("same tenant fixture")
				}
				mediaSQL(t, r.db, "UPDATE api_keys SET org_id=? WHERE id=?", otherOrg, keyID)
				path, sid := signedMediaEvent(t, r, id)
				w, _ := mediaReq(r.other, "POST", path, "", fmt.Sprintf(`{"id":"cgt-1","safety_identifier":%q,"status":"failed"}`, sid), nil)
				var unchanged bool
				if err := r.peer.Raw(`SELECT k.used_amount=t.hold_amount_usd AND h.status=0 AND t.status='queued'
 AND NOT EXISTS (SELECT 1 FROM task_events e WHERE e.task_id=t.task_id AND e.kind='terminal')
 FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN api_keys k ON k.id=t.api_key_id
 WHERE t.task_id=?`, id).Scan(&unchanged).Error; err != nil || !unchanged || w.Code < 400 {
					t.Fatalf("ownership conflict status=%d unchanged=%t err=%v", w.Code, unchanged, err)
				}
				mediaSQL(t, r.db, "UPDATE api_keys SET org_id=? WHERE id=?", r.org, keyID)
			}
			postMediaEvent(t, r, id, "cgt-1", "failed")
			postMediaEvent(t, r, id, "cgt-1", "failed")
			assertTerminal(t, r, id, "failed")
			var released bool
			if err := r.peer.Raw(`SELECT h.status=2 AND NOT EXISTS(SELECT 1 FROM api_keys k WHERE k.id=t.api_key_id AND k.used_amount<>0) FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id WHERE t.task_id=?`, id).Scan(&released).Error; err != nil || !released {
				t.Fatalf("released=%t err=%v", released, err)
			}
		})
	}
}
