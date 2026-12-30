package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/task"
)

// Keep the model names and paths aligned with the G2 video_wire.py profiles.
// The black-box comparison stops at the first 202. This independent PG test
// follows the same request through a second gateway and an expired bind.
type lostVideoProfile struct{ vendor, provider, model, base, path string }

var lostVideos = []lostVideoProfile{
	{"alibaba", "dashscope", "wan2.6-t2v", "", "/api/v1/services/aigc/video-generation/video-synthesis"},
	{"hailuo", "hailuo", "MiniMax-Hailuo-2.3", "", "/v1/video_generation"},
	{"xai", "xai_video", "grok-imagine-video", "/v1", "/v1/videos/generations"},
	{"kling", "kling", "kling-v2-6", "", "/v1/videos/text2video"},
	{"jimeng", "jimeng_gateway", "jimeng_vgfm_t2v_l20", "", "/jimeng/api/common/v3/submit_task_v2"},
	{"vidu", "vidu", "viduq2", "", "/ent/v2/text2video"},
	{"doubao", "volcengine", "doubao-seedance-1-0-pro-250528", "/api/v3", "/api/v3/contents/generations/tasks"},
	{"sora", "sora", "sora-2", "/v1", "/v1/videos"},
}

func (p lostVideoProfile) gateway(t *testing.T, origin string) *mediaRig {
	t.Helper()
	r := newMediaRig(t, origin, 16)
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
		"name": "receipt-" + p.vendor, "provider": p.provider, "api_key": "synthetic-test",
		"base_url": origin + p.base, "models": []string{p.model},
	})
	if w.Code != 201 {
		t.Fatalf("add synthetic video channel: %d", w.Code)
	}
	w, _ = r.app.doAdmin(t, "POST", "/api/admin/model-prices", map[string]any{
		"model": p.model, "input_usd_per_1m": "1", "output_usd_per_1m": "1", "per_call_usd": "0.03123456",
	})
	if w.Code != 200 {
		t.Fatalf("add synthetic price: %d", w.Code)
	}
	var channel uint64
	if err := r.db.Raw("SELECT id FROM channels WHERE name=?", "receipt-"+p.vendor).Scan(&channel).Error; err != nil || channel == 0 {
		t.Fatalf("no synthetic channel: %v", err)
	}
	var grants []map[string]any
	if p.vendor == "xai" || p.vendor == "sora" {
		encoding := "json"
		if p.vendor == "sora" {
			encoding = "multipart"
		}
		grants = append(grants, map[string]any{
			"provider": p.provider, "model": p.model, "channel_id": channel, "channel_config_id": 0,
			"adapter_version": p.vendor + "-v1", "action": "generate", "input": encoding, "output": encoding, "reference": "none",
		})
	}
	r.policy["models"] = map[string]any{p.model: map[string]any{}}
	if len(grants) > 0 {
		r.policy["capabilities"] = grants
	}
	r.configure(t)
	rules := fmt.Sprintf(`[{"vendor":%q,"model":%q,"operations":["video"]}]`, p.vendor, p.model)
	for _, a := range []*gin999{r.app, r.other} {
		enableHostMedia(t, a, rules)
	}
	return r
}

// This rig contains just one billable request. Require the original hold to
// cover the exact key reservation and reconcile to zero on expiry, with no
// capture, replacement hold, duplicate task or terminal event.
func assertLostMediaHold(t *testing.T, r *mediaRig, id string, expired bool) {
	t.Helper()
	assertUnboundFunds(t, r, id, 2, expired)
	run := readRun(t, r.peer, id)
	if expired {
		assertTerminal(t, r, id, task.StatusFailed)
		if run.ReasonCode != "remote_unknown" {
			t.Fatalf("wrong expiry %s", run.ReasonCode)
		}
		return
	}
	var n int64
	if err := r.peer.Table("task_events").Where("task_id=? AND kind='terminal'", id).Count(&n).Error; err != nil || n != 0 || run.Phase != "confirming" || run.ReasonCode != "acceptance_unknown" {
		t.Fatalf("early terminal %d run=%+v err=%v", n, run, err)
	}
}

func assertUnboundFunds(t *testing.T, r *mediaRig, id string, version int, expired bool) {
	t.Helper()
	var row struct{ UniqueTask, Unbound, Reserved, Released, NoCharge, NoArtifact bool }
	status := task.StatusQueued
	if expired {
		status = task.StatusFailed
	}
	res := r.peer.Raw(`SELECT
 (SELECT count(*)=1 FROM tasks) AND (SELECT count(*)=1 FROM ledger_holds) AS unique_task,
 t.upstream_task_id='' AND t.workflow_version=? AND t.status=? AS unbound,
 h.status=0 AND h.amount>0 AND a.held_amount=h.amount AND k.used_amount=h.amount AS reserved,
 h.status=2 AND a.held_amount=0 AND k.used_amount=0 AS released,
 h.captured_amount=0 AND NOT EXISTS(SELECT 1 FROM ledger_journal WHERE kind='capture') AND a.posted_balance=5000 AS no_charge,
 NOT EXISTS(SELECT 1 FROM task_artifacts WHERE task_id=t.task_id) AS no_artifact
 FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id JOIN ledger_accounts a ON a.id=h.account_id
 JOIN api_keys k ON k.id=t.api_key_id AND k.org_id=t.org_id
 WHERE t.task_id=? AND t.org_id=?`, version, status, id, r.org).Scan(&row)
	if res.Error != nil || res.RowsAffected != 1 || !row.UniqueTask || !row.Unbound || !row.NoCharge || !row.NoArtifact || row.Reserved == expired || row.Released != expired {
		t.Fatalf("expired=%v hold check %+v rows=%d err=%v", expired, row, res.RowsAffected, res.Error)
	}
}

func TestM02LostVideoHoldAcrossGateways(t *testing.T) {
	for _, p := range lostVideos {
		t.Run(p.vendor, func(t *testing.T) {
			var sends atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				sends.Add(1)
				n, err := io.Copy(io.Discard, q.Body)
				if q.Method != "POST" || q.URL.Path != p.path || err != nil || n == 0 {
					t.Errorf("unexpected origin method=%s path=%s bytes=%d err=%v", q.Method, q.URL.Path, n, err)
				}
				panic(http.ErrAbortHandler)
			}))
			defer up.Close()
			r := p.gateway(t, up.URL)
			body := fmt.Sprintf(`{"model":%q,"prompt":"a sunset"}`, p.model)
			hdr := map[string]string{"Idempotency-Key": "lost-video"}
			check := func(a *gin999, method, prev string, expired bool) string {
				t.Helper()
				path, payload, headers := mediaPath, body, hdr
				if method == "GET" {
					path, payload, headers = path+"/"+prev, "", nil
				}
				w, obj := mediaReq(a, method, path, r.key, payload, headers)
				id, _ := obj["id"].(string)
				if id == "" || prev != "" && id != prev || sends.Load() != 1 || obj["result_url"] != nil {
					t.Fatalf("%s http=%d phase=%v status=%v id match=%v calls=%d", method, w.Code, obj["phase"], obj["status"], id == prev, sends.Load())
				}
				if expired {
					if w.Code != 200 || obj["status"] != "failed" || obj["error"] == nil || obj["phase"] != nil || w.Header().Get("Retry-After") != "" {
						t.Fatalf("expected existing failed task on %s, http=%d status=%v", method, w.Code, obj["status"])
					}
				} else {
					want := 202
					if method == "GET" {
						want = 200
					}
					if w.Code != want || obj["phase"] != "confirming" || obj["status"] != "queued" || obj["reason_code"] != "acceptance_unknown" || w.Header().Get("Retry-After") != "5" {
						t.Fatalf("expected pending task on %s, http=%d status=%v", method, w.Code, obj["status"])
					}
				}
				return id
			}
			id := check(r.app, "POST", "", false)
			assertLostMediaHold(t, r, id, false)
			check(r.other, "POST", id, false)
			r.other.srv.taskService.PollOnce(t.Context())
			check(r.other, "GET", id, false)
			assertLostMediaHold(t, r, id, false)
			mediaSQL(t, r.db, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
			r.other.srv.taskService.PollOnce(t.Context())
			assertLostMediaHold(t, r, id, true)
			check(r.app, "POST", id, true)
			r.app.srv.taskService.PollOnce(t.Context())
			check(r.other, "GET", id, true)
			assertLostMediaHold(t, r, id, true)
			if sends.Load() != 1 {
				t.Fatalf("post-expiry calls=%d", sends.Load())
			}
		})
	}
}
