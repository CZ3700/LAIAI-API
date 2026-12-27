package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mediaBillingRule(t *testing.T, r *mediaRig) uint64 {
	t.Helper()
	rule := createTestBillingRule(t, r.app, "locked rate", 2, 6)
	mediaSQL(t, r.db, `INSERT INTO model_rule_bindings(model,billing_rule_id,site_discount_enabled,site_discount,global_discount_enabled,global_discount)
        VALUES ('seedance-test',?,1,0.50,1,0.80) ON CONFLICT(model) DO UPDATE SET billing_rule_id=excluded.billing_rule_id,
        site_discount_enabled=1, site_discount=0.50, global_discount_enabled=1, global_discount=0.80`, rule)
	r.app = mediaServer(t, r.db, "all")
	return rule
}

func assertMediaCharge(t *testing.T, r *mediaRig, id, amount string, version int) {
	t.Helper()
	var row struct {
		Status         string
		Cost, Captured string
		Version        int
	}
	if err := r.peer.Raw(`SELECT t.status,t.workflow_version version,t.cost_usd::text cost,h.captured_amount::text captured
         FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id WHERE t.task_id=?`, id).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Status != "succeeded" || row.Version != version || row.Cost != amount || row.Captured != amount {
		t.Fatalf("task or ledger used a different price: %+v expected=%s", row, amount)
	}
	if version == 2 {
		var exact int
		if err := r.db.Raw(`SELECT count(*) FROM logs WHERE request_id=? AND cost_usd=?`, id, amount).Scan(&exact).Error; err != nil || exact != 1 {
			t.Fatalf("wrong invocation cost or count: %d %v", exact, err)
		}
		assertTerminal(t, r, id, "succeeded")
	}
}

func TestM05BillingSnapshot(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 0)
			if version == 1 {
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			rule := mediaBillingRule(t, r)
			first := submitVideoTask(t, r.app, r.key)
			second := submitVideoTask(t, r.app, r.key)
			mediaSQL(t, r.db, "UPDATE billing_rules SET completion_rate=60 WHERE id=?", rule)
			mediaSQL(t, r.db, "UPDATE model_rule_bindings SET site_discount_enabled=0,global_discount_enabled=0 WHERE model='seedance-test'")
			for i, id := range []string{first, second} {
				if i == 1 {
					mediaSQL(t, r.db, "UPDATE billing_rules SET pid='obsolete',is_active=0 WHERE id=?", rule)
				}
				path, raw := reviewCallback(t, r, version == 1, id, fmt.Sprintf("cgt-%d", i+1))
				body := strings.Replace(raw, `"status":"running"`, `"status":"succeeded","content":{"video_url":"https://media.invalid/clip.mp4"},"usage":{"completion_tokens":1000}`, 1)
				fresh := mediaServer(t, r.peer, "all")
				w, _ := mediaReq(fresh, "POST", path, "", body, nil)
				if w.Code != 200 {
					t.Fatalf("callback after pricing change: %d", w.Code)
				}
				// 1000 tokens * 6 per million * 0.5 * 0.8
				assertMediaCharge(t, r, id, "0.00240000", version)
			}
		})
	}
}

func TestM05BillingSnapshotWrongTask(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 0)
	mediaBillingRule(t, r)
	first := submitVideoTask(t, r.app, r.key)
	second := submitVideoTask(t, r.app, r.key)
	var original string
	if err := r.db.Raw("SELECT features_json FROM tasks WHERE task_id=?", first).Scan(&original).Error; err != nil {
		t.Fatal(err)
	}
	path, sid := signedMediaEvent(t, r, first)
	body := fmt.Sprintf(`{"id":"cgt-1","event_id":"e1","safety_identifier":%q,"status":"succeeded","content":{"video_url":"https://media.invalid/clip.mp4"},"usage":{"completion_tokens":1000}}`, sid)
	mediaSQL(t, r.db, `UPDATE tasks SET features_json=(SELECT features_json FROM tasks WHERE task_id=?) WHERE task_id=?`, second, first)
	for _, damage := range []string{"swapped", "missing", "mutated"} {
		switch damage {
		case "missing":
			mediaSQL(t, r.db, `UPDATE tasks SET features_json='{}' WHERE task_id=?`, first)
		case "mutated":
			mediaSQL(t, r.db, `UPDATE tasks SET features_json=jsonb_set(?::jsonb,'{has_video}','true')::text WHERE task_id=?`, original, first)
		}
		w, _ := mediaReq(r.other, "POST", path, "", body, nil)
		var pending bool
		if err := r.peer.Raw(`SELECT h.status=0 AND t.cost_usd=0 AND r.reason_code='billing_snapshot_invalid'
            AND NOT EXISTS(SELECT 1 FROM task_events WHERE task_id=t.task_id AND kind='terminal')
            AND NOT EXISTS(SELECT 1 FROM task_artifacts WHERE task_id=t.task_id)
            FROM tasks t JOIN task_runs r USING(task_id) JOIN ledger_holds h ON h.id=t.hold_id WHERE t.task_id=?`, first).Scan(&pending).Error; err != nil || !pending || w.Code != 503 {
			t.Fatalf("%s snapshot: callback=%d pending=%t err=%v", damage, w.Code, pending, err)
		}
	}
	mediaSQL(t, r.db, "UPDATE tasks SET features_json=? WHERE task_id=?", original, first)
	retry, _ := mediaReq(r.other, "POST", path, "", body, nil)
	if retry.Code != 200 || ark.submits.Load() != 2 {
		t.Fatalf("recovery returned %d, sends=%d", retry.Code, ark.submits.Load())
	}
	assertMediaCharge(t, r, first, "0.00240000", 2)
}

func TestM05BillingSnapshotOnFailover(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 0)
	mediaBillingRule(t, r)
	declined := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Task-Accepted", "false")
		w.WriteHeader(503)
	}))
	t.Cleanup(declined.Close)
	w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "declined", "provider": "volcengine", "base_url": declined.URL, "api_key": "first-secret", "models": []string{"seedance-test"}})
	if w.Code != 201 {
		t.Fatalf("declined route: %d", w.Code)
	}
	override := createTestBillingRule(t, r.app, "receiving channel", 2, 9)
	mediaSQL(t, r.db, `INSERT INTO channel_models(channel_id,model,billing_rule_id)
             SELECT id,'seedance-test',? FROM channels WHERE name='ark'
             ON CONFLICT(channel_id,model) DO UPDATE SET billing_rule_id=excluded.billing_rule_id`, override)
	r.app = mediaServer(t, r.db, "all")
	r.forceOrder(t, "declined", "ark")
	id := submitVideoTask(t, r.app, r.key)
	var selected bool
	if err := r.peer.Raw(`SELECT t.billing_rule_pid=b.pid FROM tasks t CROSS JOIN billing_rules b WHERE t.task_id=? AND b.id=?`, id, override).Scan(&selected).Error; err != nil || !selected {
		t.Fatalf("receiving channel override not selected: %v", err)
	}
	mediaSQL(t, r.db, "UPDATE billing_rules SET completion_rate=99 WHERE id=?", override)
	ark.queryState.Store(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://media.invalid/poll.mp4"},"usage":{"completion_tokens":1000}}`)
	worker := mediaServer(t, r.peer, "worker")
	worker.srv.taskService.PollOnce(t.Context())
	if ark.submits.Load() != 1 {
		t.Fatalf("accepted submissions=%d", ark.submits.Load())
	}
	assertMediaCharge(t, r, id, "0.00360000", 2)
}

func TestM05BillingSnapshotLegacyPID(t *testing.T) {
	ark := newMockArk(t)
	r := newMediaRig(t, ark.srv.URL, 0)
	delete(r.policy, "org_ids")
	r.configure(t)
	mediaBillingRule(t, r)
	id := submitVideoTask(t, r.app, r.key)
	mediaSQL(t, r.db, `UPDATE tasks SET features_json=(features_json::jsonb-'billing_snapshot_enc')::text, request_meta_json=(request_meta_json::jsonb-'billing_snapshot_version')::text WHERE task_id=?`, id)
	ark.queryState.Store(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://media.invalid/old.mp4"},"usage":{"completion_tokens":1000}}`)
	worker := mediaServer(t, r.peer, "worker")
	worker.srv.taskService.PollOnce(t.Context())
	assertMediaCharge(t, r, id, "0.00240000", 1)
}

func TestM05BillingSnapshotCascade(t *testing.T) {
	r := setupMediaCascade(t, 1)
	rule := mediaBillingRule(t, r.mediaRig)
	id := r.create(t)
	r.other.srv.taskService.PollOnce(t.Context())
	if run := readRun(t, r.db, id); run.Stage != 2 || run.Phase != "reserved" {
		t.Fatalf("stage 2 not reserved: %+v", run)
	}
	mediaSQL(t, r.db, "UPDATE billing_rules SET completion_rate=60 WHERE id=?", rule)
	worker := mediaServer(t, r.peer, "worker")
	worker.srv.taskService.PollOnce(t.Context())
	worker.srv.taskService.PollOnce(t.Context())
	// The requested 1080p output multiplies 100 draft tokens by 2.25.
	assertMediaCharge(t, r.mediaRig, id, "0.00054000", 2)
}

// PostgreSQL rounds a NUMERIC(20,8) assignment after addition. A positive
// half-unit reservation followed by its unrounded negative leaves one unit
// behind. The amount applied to each account must be the same decimal.
func TestM05TaskAmountScale(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, reject := range []bool{true, false} {
			t.Run(fmt.Sprintf("v%d/reject=%t", version, reject), func(t *testing.T) {
				r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
					if reject {
						w.WriteHeader(400)
						fmt.Fprint(w, `{"error":{"message":"not accepted"}}`)
						return
					}
					if req.Method == "POST" {
						fmt.Fprint(w, `{"id":"penny"}`)
						return
					}
					fmt.Fprint(w, `{"id":"penny","status":"succeeded","content":{"video_url":"https://media.invalid/one.mp4"},"usage":{"completion_tokens":1}}`)
				})
				if version == 1 {
					delete(r.policy, "org_ids")
					r.configure(t)
				}
				mediaSQL(t, r.db, `INSERT INTO group_ratios(name,ratio) VALUES ('default',0.5) ON CONFLICT(name) DO UPDATE SET ratio=0.5`)
				mediaSQL(t, r.db, `UPDATE organizations SET group_name='default' WHERE id=?`, r.org)
				if reject {
					mediaSQL(t, r.db, `UPDATE model_prices SET per_call_usd=1.00000001 WHERE model='seedance-test'`)
				} else {
					mediaSQL(t, r.db, `UPDATE model_prices SET output_usd_per_1m=0.01000000 WHERE model='seedance-test'`)
				}
				w, _ := mediaReq(mediaServer(t, r.db, "all"), "POST", mediaPath, r.key, mediaBody, nil)
				if reject && w.Code != 400 || !reject && w.Code != 202 {
					t.Fatalf("submit: %d", w.Code)
				}
				r.other.srv.taskService.PollOnce(t.Context())
				var state struct {
					Status, Cost, Held, Used, Paid string
					Balanced                       bool
				}
				err := r.peer.Raw(`SELECT t.status,t.cost_usd::text cost,h.amount::text held,k.used_amount::text used,(5000-a.posted_balance)::text paid,
               k.used_amount=t.cost_usd AND k.daily_quota_used=t.cost_usd AND k.weekly_quota_used=t.cost_usd AND k.monthly_quota_used=t.cost_usd
               AND h.captured_amount=t.cost_usd AND t.hold_amount_usd=h.amount AND a.held_amount=0 AND a.posted_balance=5000-t.cost_usd
               AND t.group_ratio=0.5 AND t.workflow_version=? AS balanced
               FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN ledger_accounts a ON a.id=h.account_id JOIN api_keys k ON k.id=t.api_key_id`, version).Scan(&state).Error
				if err != nil || !state.Balanced || reject && (state.Status != "failed" || state.Held != "0.50000001" || state.Cost != "0.00000000") || !reject && (state.Status != "succeeded" || state.Cost != "0.00000001") {
					t.Fatalf("rounding drift: %+v %v", state, err)
				}
			})
		}
	}
}

func TestM05TerminalRecovery(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, scenario := range []string{"succeeded", "failed", "cancelled", "damaged-quote"} {
			t.Run(fmt.Sprintf("v%d/%s", version, scenario), func(t *testing.T) {
				ark := newMockArk(t)
				r := newMediaRig(t, ark.srv.URL, 0)
				if version == 1 {
					delete(r.policy, "org_ids")
					r.configure(t)
				}
				mediaBillingRule(t, r)
				id := submitVideoTask(t, r.app, r.key)
				status := scenario
				var original string
				if scenario == "damaged-quote" {
					status = "succeeded"
					if err := r.db.Raw("SELECT features_json FROM tasks WHERE task_id=?", id).Scan(&original).Error; err != nil {
						t.Fatal(err)
					}
					mediaSQL(t, r.db, "UPDATE tasks SET features_json='{}' WHERE task_id=?", id)
				} else {
					mediaSQL(t, r.db, `ALTER TABLE api_keys ADD CONSTRAINT reject_settlement CHECK(used_amount>0.1) NOT VALID`)
				}
				path, raw := reviewCallback(t, r, version == 1, id, "cgt-1")
				body := strings.Replace(raw, `"status":"running"`, fmt.Sprintf(`"event_id":"final","status":%q,"content":{"video_url":"https://media.invalid/clip.mp4"},"usage":{"completion_tokens":1000}`, status), 1)
				w, _ := mediaReq(r.other, "POST", path, "", body, nil)
				var pending bool
				if err := r.db.Raw(`SELECT t.status='queued' AND t.cost_usd=0 AND h.status=0 AND h.amount=t.hold_amount_usd
                   AND a.held_amount=h.amount AND k.used_amount=h.amount
                   AND NOT EXISTS(SELECT 1 FROM task_events WHERE task_id=t.task_id AND kind='terminal')
                   FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id JOIN ledger_accounts a ON h.account_id=a.id JOIN api_keys k ON t.api_key_id=k.id WHERE t.task_id=?`, id).Scan(&pending).Error; err != nil || !pending || w.Code != 503 {
					t.Fatalf("uncommitted receipt: HTTP %d intact=%t error=%v", w.Code, pending, err)
				}
				if scenario == "damaged-quote" {
					mediaSQL(t, r.db, "UPDATE tasks SET features_json=? WHERE task_id=?", original, id)
				} else {
					mediaSQL(t, r.db, `ALTER TABLE api_keys DROP CONSTRAINT reject_settlement`)
				}
				w, _ = mediaReq(mediaServer(t, r.peer, "all"), "POST", path, "", body, nil)
				var settled bool
				if err := r.db.Raw(`SELECT t.status=? AND k.used_amount=t.cost_usd AND h.captured_amount=t.cost_usd AND a.held_amount=0
                   AND h.status=CASE WHEN t.status='succeeded' THEN 1 ELSE 2 END
                   AND t.cost_usd=CASE WHEN t.status='succeeded' THEN 0.0024 ELSE 0 END
                   FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id JOIN ledger_accounts a ON h.account_id=a.id JOIN api_keys k ON t.api_key_id=k.id WHERE t.task_id=?`, status, id).Scan(&settled).Error; err != nil || !settled || w.Code != 200 || ark.submits.Load() != 1 {
					t.Fatalf("corrected receipt: HTTP %d settled=%t sends=%d err=%v", w.Code, settled, ark.submits.Load(), err)
				}
				if version == 2 {
					assertTerminal(t, r, id, status)
				}
			})
		}
	}
}

func TestM05CancellationRecovery(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.Method {
				case "POST":
					fmt.Fprint(w, `{"id":"accepted"}`)
				case "DELETE":
					w.WriteHeader(204)
				case "GET":
					fmt.Fprint(w, `{"id":"accepted","status":"cancelled"}`)
				}
			})
			if version == 1 {
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			id := submitVideoTask(t, r.app, r.key)
			mediaSQL(t, r.db, `ALTER TABLE api_keys ADD CONSTRAINT reject_cancellation CHECK(used_amount>0) NOT VALID`)
			w, _ := mediaReq(r.other, "DELETE", mediaPath+"/"+id, r.key, "", nil)
			var intact bool
			if err := r.db.Raw(`SELECT t.status='queued' AND h.status=0 AND k.used_amount=t.hold_amount_usd AND a.held_amount=h.amount
			  FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN api_keys k ON k.id=t.api_key_id JOIN ledger_accounts a ON a.id=h.account_id WHERE t.task_id=?`, id).Scan(&intact).Error; err != nil || !intact || w.Code != 503 {
				t.Fatalf("refund rolled back: DELETE HTTP %d intact=%v err=%v", w.Code, intact, err)
			}
			mediaSQL(t, r.db, `ALTER TABLE api_keys DROP CONSTRAINT reject_cancellation`)
			mediaServer(t, r.peer, "worker").srv.taskService.PollOnce(t.Context())
			var refunded bool
			if err := r.db.Raw(`SELECT t.status='cancelled' AND k.used_amount=0 AND h.status=2 AND t.cost_usd=0
        FROM tasks t JOIN ledger_holds h ON h.id=t.hold_id JOIN api_keys k ON k.id=t.api_key_id WHERE t.task_id=?`, id).Scan(&refunded).Error; err != nil || !refunded {
				t.Fatalf("cancellation was not recovered: %v", err)
			}
		})
	}
}
