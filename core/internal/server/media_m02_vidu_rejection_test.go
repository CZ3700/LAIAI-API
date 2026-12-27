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
)

func TestM02ViduRejectedReceipt(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, withID := range []bool{false, true} {
			t.Run(fmt.Sprintf("v%d/id=%t", version, withID), func(t *testing.T) {
				var calls atomic.Int32
				observed := ""
				if withID {
					observed = "private-failed-id"
				}
				r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
					calls.Add(1)
					if !withID {
						fmt.Fprint(w, `{"state":"failed","err_code":"invalid_input"}`)
						return
					}
					fmt.Fprintf(w, `{"task_id":%q,"state":"failed","err_code":"invalid_input","message":"private vendor message"}`, observed)
				})
				setupMediaProvider(t, r, "vidu")
				key := "reject"
				if version == 1 {
					delete(r.policy, "org_ids")
					r.configure(t)
					key = ""
				}
				w, _ := createMedia(r, key, mediaBody)
				if w.Code != 400 || strings.Contains(w.Body.String(), "private") || !strings.Contains(w.Body.String(), "invalid_input") {
					t.Fatalf("rejection status=%d, sanitized=%t", w.Code, !strings.Contains(w.Body.String(), "private"))
				}
				worker := mediaServer(t, r.peer, "worker")
				worker.srv.taskService.PollOnce(t.Context())
				var row struct {
					TaskID, Status, Observed string
					Balanced                 bool
				}
				err := r.db.Raw(`SELECT t.task_id,t.status,
              COALESCE(s.observed_id,t.request_meta_json::jsonb->>'rejected_submission_id','') AS observed,
              h.status=2 AND a.held_amount=0 AND h.captured_amount=0 AND k.used_amount=0 AND t.cost_usd=0
              AND t.workflow_version=? AND t.upstream_task_id='' AND (s.confirmation IS NULL OR s.confirmation='rejected')
              AND NOT EXISTS(SELECT 1 FROM task_remote_owners WHERE task_id=t.task_id)
              AND NOT EXISTS(SELECT 1 FROM task_artifacts WHERE task_id=t.task_id) AS balanced
              FROM tasks t LEFT JOIN task_steps s USING(task_id) JOIN api_keys k ON k.id=t.api_key_id
              JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id`, version).Scan(&row).Error
				if err != nil || !row.Balanced || row.Status != "failed" || row.Observed != observed {
					t.Fatalf("rejection evidence or refund lost: %+v %v", row, err)
				}
				if version == 2 {
					assertTerminal(t, r, row.TaskID, "failed")
					again, body := createMedia(r, key, mediaBody)
					if again.Code != 202 || body["id"] != row.TaskID || body["status"] != "failed" {
						t.Fatalf("idempotent replay: status=%d body status=%v", again.Code, body["status"])
					}
				}
				if calls.Load() != 1 {
					t.Fatalf("rejection retried or polled %d times", calls.Load())
				}
			})
		}
	}
}

func TestM02ViduAmbiguousReceipt(t *testing.T) {
	for i, body := range []string{
		`{"task_id":"maybe","state":"failed","id":"other","err_code":"invalid_input"}`,
		`{"task_id":"maybe","state":"failed","status":"success","err_code":"invalid_input"}`,
		`{"task_id":"maybe","state":"failed"`,
		`{"task_id":"maybe","state":"created","state":"failed"}`,
		`{"state":"unrecognized"}`,
		`{"task_id":"","state":"failed"}`,
	} {
		// Isolate health state. Repeated malformed receipts can open the
		// channel breaker and prevent the last fixture from being dispatched.
		var calls atomic.Int32
		r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
			calls.Add(1)
			fmt.Fprint(w, body)
		})
		setupMediaProvider(t, r, "vidu")
		w, o := createMedia(r, fmt.Sprintf("maybe-%d", i), mediaBody)
		if w.Code != 202 || o["phase"] != "confirming" {
			t.Fatalf("uncertain response %d: HTTP %d phase=%v", i, w.Code, o["phase"])
		}
		var pending bool
		err := r.peer.Raw(`SELECT h.status=0 AND k.used_amount>0 AND t.upstream_task_id='' AND t.status='queued'
       FROM tasks t JOIN api_keys k ON t.api_key_id=k.id JOIN ledger_holds h ON t.hold_id=h.id WHERE task_id=?`, o["id"]).Scan(&pending).Error
		if err != nil || !pending || calls.Load() != 1 {
			t.Fatalf("uncertain response %d: pending=%v calls=%d error=%v", i, pending, calls.Load(), err)
		}
	}
}

func TestM02ViduRejectedRestart(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			var calls atomic.Int32
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				fmt.Fprint(w, `{"task_id":"retained","state":"failed","err_code":"invalid_input"}`)
			})
			setupMediaProvider(t, r, "vidu")
			key := "outage"
			if version == 1 {
				key = ""
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			mediaSQL(t, r.db, "ALTER TABLE ledger_holds ADD CONSTRAINT block_refund CHECK (status<>2)")
			w, _ := createMedia(r, key, mediaBody)
			if w.Code != 503 {
				t.Fatalf("cannot confirm the rejected task's refund: %d", w.Code)
			}
			var id string
			if err := r.peer.Raw(`SELECT t.task_id FROM tasks t LEFT JOIN task_steps s USING(task_id) JOIN ledger_holds h ON t.hold_id=h.id JOIN api_keys k ON t.api_key_id=k.id
    WHERE h.status=0 AND k.used_amount=t.hold_amount_usd AND (s.confirmation IS NULL OR s.confirmation='rejected')
      AND COALESCE(s.observed_id,t.request_meta_json::jsonb->>'rejected_submission_id')='retained'`).Scan(&id).Error; err != nil || id == "" {
				t.Fatalf("rejection not durable: %v", err)
			}
			mediaSQL(t, r.db, "ALTER TABLE ledger_holds DROP CONSTRAINT block_refund")
			worker := mediaServer(t, r.peer, "worker")
			worker.srv.taskService.PollOnce(t.Context())
			if version == 2 {
				assertTerminal(t, r, id, "failed")
			}
			var refunded bool
			if err := r.db.Raw(`SELECT h.status=2 AND k.used_amount=0 AND t.status='failed' FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id JOIN api_keys k ON t.api_key_id=k.id WHERE t.task_id=?`, id).Scan(&refunded).Error; err != nil || !refunded || calls.Load() != 1 {
				t.Fatalf("recovery refunded=%v calls=%d err=%v", refunded, calls.Load(), err)
			}

		})
	}
}

func TestM02ViduCancelWhileSubmitting(t *testing.T) {
	sending, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	var calls atomic.Int32
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
		if calls.Add(1) == 1 {
			close(sending)
			<-release
		}
		fmt.Fprint(w, `{"task_id":"declined-late","state":"failed","err_code":"invalid_input"}`)
	})
	defer resume()
	setupMediaProvider(t, r, "vidu")
	finished := make(chan int, 1)
	go func() { w, _ := createMedia(r, "decline-in-flight", mediaBody); finished <- w.Code }()
	select {
	case <-sending:
	case <-time.After(10 * time.Second):
		t.Fatal("submit never arrived")
	}
	var id string
	if err := r.peer.Raw(`SELECT task_id FROM task_runs WHERE phase='dispatching'`).Scan(&id).Error; err != nil || id == "" {
		t.Fatalf("missing dispatch: %v", err)
	}
	cancel, err := r.other.srv.taskService.CancelTask(t.Context(), r.org, id, false)
	if err != nil || cancel.Phase != "cancel_pending" {
		t.Fatalf("missing cancellation: %v", err)
	}
	resume()
	if code := <-finished; code != 400 || calls.Load() != 1 {
		t.Fatalf("late refusal: HTTP %d sends=%d", code, calls.Load())
	}
	assertTerminal(t, r, id, "failed")
}

func TestM08RejectedEnhancementRestart(t *testing.T) {
	r := setupMediaCascade(t, 1)
	var calls atomic.Int32
	rejected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"declined"}`)
	}))
	t.Cleanup(rejected.Close)
	mediaSQL(t, r.db, "UPDATE channels SET base_url=? WHERE name='enhance'", rejected.URL)
	r.app = mediaServer(t, r.db, "all")
	id := r.create(t)
	r.other.srv.taskService.PollOnce(t.Context())
	mediaSQL(t, r.db, "ALTER TABLE ledger_holds ADD CONSTRAINT block_second_refund CHECK (status<>2)")
	r.other.srv.taskService.PollOnce(t.Context())
	r.count(t, `SELECT count(*) FROM task_steps WHERE task_id=? AND stage=2 AND confirmation='rejected'`, 1, id)
	mediaSQL(t, r.db, "ALTER TABLE ledger_holds DROP CONSTRAINT block_second_refund")
	mediaSQL(t, r.db, "UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
	mediaServer(t, r.peer, "worker").srv.taskService.PollOnce(t.Context())
	assertTerminal(t, r.mediaRig, id, "failed")
	if calls.Load() != 1 || r.stage1.Load() != 1 {
		t.Fatalf("replayed generation: drafts=%d enhancements=%d", r.stage1.Load(), calls.Load())
	}
}

func TestM02LegacyRefusalBlocksLateBinding(t *testing.T) {
	r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"message":"invalid input"}}`)
	})
	delete(r.policy, "org_ids")
	r.configure(t)
	mediaSQL(t, r.db, "ALTER TABLE ledger_holds ADD CONSTRAINT block_legacy_refund CHECK(status<>2)")
	w, _ := createMedia(r, "", mediaBody)
	if w.Code != 503 {
		t.Fatalf("refund rollback: %d", w.Code)
	}
	var id string
	if err := r.peer.Raw("SELECT task_id FROM tasks WHERE workflow_version=1").Scan(&id).Error; err != nil || id == "" {
		t.Fatalf("missing legacy task: %v", err)
	}
	path, body := reviewCallback(t, r, true, id, "contradiction")
	w, _ = mediaReq(r.other, "POST", path, "", body, nil)
	if w.Code != 409 {
		t.Fatalf("rejected intent accepted a later binding: %d", w.Code)
	}
	mediaSQL(t, r.db, "ALTER TABLE ledger_holds DROP CONSTRAINT block_legacy_refund")
	r.other.srv.taskService.PollOnce(t.Context())
	var settled bool
	if err := r.db.Raw(`SELECT t.status='failed' AND t.upstream_task_id='' AND h.status=2 AND k.used_amount=0
    AND NOT EXISTS(SELECT 1 FROM task_remote_owners WHERE task_id=t.task_id)
    FROM tasks t JOIN api_keys k ON t.api_key_id=k.id JOIN ledger_holds h ON t.hold_id=h.id WHERE t.task_id=?`, id).Scan(&settled).Error; err != nil || !settled {
		t.Fatalf("unbound refusal was not recovered: %v", err)
	}
}
