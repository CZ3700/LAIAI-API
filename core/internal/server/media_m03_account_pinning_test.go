package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Replace the material in place. Re-encrypting the original plaintext must
// restore access even though the ciphertext is now different.
func replaceMediaAccount(t *testing.T, r *mediaRig, channel, key string) {
	t.Helper()
	enc, err := testKeyring(t).Encrypt(key)
	if err != nil {
		t.Fatal(err)
	}
	mediaSQL(t, r.db, "UPDATE channels SET credential_enc=? WHERE name=?", enc, channel)
	mediaSQL(t, r.db, "UPDATE channel_credentials SET credential_enc=? WHERE channel_id IN (SELECT id FROM channels WHERE name=?)", enc, channel)
}

func TestM03LegacyAccountPin(t *testing.T) {
	for _, mode := range []string{"current", "scope-only", "endpoint", "provider", "pre-scope"} {
		t.Run(mode, func(t *testing.T) {
			var attempts atomic.Int32
			h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method {
				case "POST":
					fmt.Fprint(w, `{"id":"shared"}`)
				case "GET":
					attempts.Add(1)
					fmt.Fprint(w, `{"id":"shared","status":"succeeded","content":{"video_url":"https://media.invalid/shared.mp4"},"usage":{"completion_tokens":100}}`)
				case "DELETE":
					attempts.Add(1)
					fmt.Fprint(w, `{"id":"shared","status":"cancelled"}`)
				}
			})
			origin := httptest.NewServer(h)
			t.Cleanup(origin.Close)
			r := newMediaRig(t, origin.URL, 0)
			delete(r.policy, "org_ids")
			r.configure(t)
			id := submitVideoTask(t, r.app, r.key)
			switch mode {
			case "provider":
				mediaSQL(t, r.db, "UPDATE channels SET provider='veo' WHERE name='ark'")
			case "endpoint":
				replacement := httptest.NewServer(h)
				t.Cleanup(replacement.Close)
				mediaSQL(t, r.db, "UPDATE channels SET base_url=? WHERE name='ark'", replacement.URL)
			case "pre-scope":
				mediaSQL(t, r.db, "UPDATE tasks SET request_meta_json='{}' WHERE task_id=?", id)
			case "scope-only":
				mediaSQL(t, r.db, `UPDATE tasks SET request_meta_json=jsonb_build_object('account_scope',request_meta_json::jsonb->'account_scope')::text WHERE task_id=?`, id)
				fallthrough
			default:
				replaceMediaAccount(t, r, "ark", "rotated-test-account")
			}
			if mode != "pre-scope" {
				fresh := mediaServer(t, r.peer, "all")
				fresh.srv.taskService.PollOnce(t.Context())
				got, err := fresh.srv.taskService.CancelTask(t.Context(), r.org, id, false)
				if attempts.Load() != 0 || err != nil || got.Phase != "cancel_pending" {
					t.Fatalf("account mismatch must keep the hold, attempts=%d error=%v", attempts.Load(), err)
				}
				var open bool
				if err := r.db.Raw(`SELECT t.workflow_version=1 AND t.status='queued' AND h.status=0 FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id WHERE t.task_id=?`, id).Scan(&open).Error; err != nil || !open {
					t.Fatalf("legacy task did not retain its hold: %v", err)
				}
				mediaSQL(t, r.db, "UPDATE channels SET base_url=?,provider='volcengine' WHERE name='ark'", origin.URL)
				replaceMediaAccount(t, r, "ark", "sk-upstream-secret")
				// Advance past the v1 worker's two-second polling cooldown.
				mediaSQL(t, r.db, "UPDATE tasks SET updated_at=clock_timestamp()-interval '3 seconds' WHERE task_id=?", id)
			}
			worker := mediaServer(t, r.peer, "worker")
			worker.srv.taskService.PollOnce(t.Context())
			got, err := worker.srv.taskService.Get(r.org, id)
			if err != nil || got.Status != "succeeded" || attempts.Load() != 1 {
				t.Fatalf("original account cannot resume: attempts=%d error=%v", attempts.Load(), err)
			}
		})
	}
}

func TestM06MJAccountInheritance(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			var switched, children atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("mj-api-secret") != "gw-secret" {
					switched.Add(1)
				}
				switch {
				case strings.HasSuffix(req.URL.Path, "/imagine"):
					fmt.Fprint(w, `{"code":1,"result":"parent"}`)
				case strings.HasSuffix(req.URL.Path, "/change"):
					children.Add(1)
					fmt.Fprint(w, `{"code":1,"result":"child"}`)
				default:
					fmt.Fprint(w, `{"id":"parent","status":"SUCCESS","imageUrl":"https://media.invalid/parent.png"}`)
				}
			}))
			t.Cleanup(origin.Close)
			r := newMediaRig(t, origin.URL, 0)
			setupMJEnv(t, r.app, r.db, origin.URL)
			r.policy["models"] = map[string]any{"mj_imagine": map[string]any{}, "mj_change": map[string]any{}}
			if version == 1 {
				delete(r.policy, "org_ids")
			}
			r.configure(t)
			req, obj := mediaReq(r.other, "POST", "/mj/submit/imagine", r.key, `{"prompt":"synthetic"}`, nil)
			if req.Code != 200 || obj["code"] != float64(1) {
				t.Fatalf("parent: HTTP %d", req.Code)
			}
			id := obj["result"].(string)
			r.other.srv.taskService.PollOnce(t.Context())
			parent, err := r.other.srv.taskService.Get(r.org, id)
			if err != nil || parent.WorkflowVersion != version || parent.Status != "succeeded" {
				t.Fatalf("parent not ready: %v", err)
			}
			replaceMediaAccount(t, r, "mj", "rotated-test-account")
			app := mediaServer(t, r.db, "all")
			_, _ = mediaReq(app, "GET", "/mj/task/"+id+"/fetch", r.key, "", nil)
			body := fmt.Sprintf(`{"taskId":%q,"action":"UPSCALE","index":1}`, id)
			_, response := mediaReq(app, "POST", "/mj/submit/change", r.key, body, nil)
			var n int
			if err := r.peer.Raw(`SELECT count(*) FROM ledger_holds WHERE ref_type='task'`).Scan(&n).Error; err != nil || n != 1 || switched.Load() != 0 || children.Load() != 0 || response["code"] == float64(1) {
				t.Fatalf("replaced parent account received traffic: switched=%d children=%d holds=%d err=%v", switched.Load(), children.Load(), n, err)
			}
			replaceMediaAccount(t, r, "mj", "gw-secret")
			app = mediaServer(t, r.db, "all")
			_, response = mediaReq(app, "POST", "/mj/submit/change", r.key, body, nil)
			if switched.Load() != 0 || children.Load() != 1 || response["code"] != float64(1) {
				t.Fatalf("valid child refused after restoration: code=%v sends=%d", response["code"], children.Load())
			}
		})
	}
}

func TestM03LegacyContentAccount(t *testing.T) {
	var downloads atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == "POST":
			fmt.Fprint(w, `{"id":"clip","status":"queued","seconds":"4","size":"720x1280"}`)
		case strings.HasSuffix(req.URL.Path, "/content"):
			downloads.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, "sample video")
		default:
			fmt.Fprint(w, `{"id":"clip","status":"completed","seconds":"4","size":"720x1280"}`)
		}
	}))
	t.Cleanup(origin.Close)
	r := newMediaRig(t, origin.URL, 0)
	setupBatch2Env(t, r.app, r.db, "sora", origin.URL, "sora-test-account", "sora-2")
	mediaSQL(t, r.db, `INSERT INTO ext_settings (name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value='true'`)
	w, out := mediaReq(r.other, "POST", mediaPath, r.key, `{"model":"sora-2","content":[{"type":"text","text":"sample"}],"seconds":"4","size":"720x1280"}`, nil)
	if w.Code != 202 {
		t.Fatalf("submit: %d", w.Code)
	}
	id := out["id"].(string)
	r.other.srv.taskService.PollOnce(t.Context())
	path := mediaPath + "/" + id + "/content"
	replaceMediaAccount(t, r, "sora", "rotated-test-account")
	blocked := mediaServer(t, r.db, "all").doRaw(t, "GET", path, r.key)
	if blocked.Code != 502 || downloads.Load() != 0 {
		t.Fatalf("unverified account downloaded %d times: HTTP %d", downloads.Load(), blocked.Code)
	}
	replaceMediaAccount(t, r, "sora", "sora-test-account")
	valid := mediaServer(t, r.db, "all").doRaw(t, "GET", path, r.key)
	if valid.Code != 200 || valid.Body.String() != "sample video" || downloads.Load() != 1 {
		t.Fatalf("restored download: %d calls=%d", valid.Code, downloads.Load())
	}
}

func TestM08DraftAccount(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			ark := newMockArk(t)
			r := newMediaRig(t, ark.srv.URL, 0)
			if version == 1 {
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			w, out := mediaReq(r.app, "POST", mediaPath, r.key, `{"model":"seedance-test","draft":true,"prompt":"draft"}`, nil)
			if w.Code != 202 {
				t.Fatalf("draft: HTTP %d", w.Code)
			}
			id := out["id"].(string)
			ark.queryState.Store(`{"id":"cgt-1","status":"succeeded","content":{"video_url":"https://media.invalid/draft.mp4"},"usage":{"completion_tokens":100}}`)
			r.other.srv.taskService.PollOnce(t.Context())
			body := fmt.Sprintf(`{"model":"seedance-test","draft_task_id":%q,"prompt":"finish"}`, id)
			replaceMediaAccount(t, r, "ark", "rotated-test-account")
			w, _ = mediaReq(mediaServer(t, r.db, "all"), "POST", mediaPath, r.key, body, nil)
			if w.Code != 503 || ark.submits.Load() != 1 {
				t.Fatalf("unsafe draft promotion: HTTP %d attempts=%d", w.Code, ark.submits.Load())
			}
			replaceMediaAccount(t, r, "ark", "sk-upstream-secret")
			w, _ = mediaReq(mediaServer(t, r.db, "all"), "POST", mediaPath, r.key, body, nil)
			if w.Code != 202 || ark.submits.Load() != 2 {
				t.Fatalf("draft restoration: HTTP %d attempts=%d", w.Code, ark.submits.Load())
			}
		})
	}
}
