package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/task"
	"gorm.io/gorm"
)

func reviewRig(t *testing.T, h http.HandlerFunc) *mediaRig {
	t.Helper()
	upstream := httptest.NewServer(h)
	t.Cleanup(upstream.Close)
	return newMediaRig(t, upstream.URL, 100)
}

func reviewCallback(t *testing.T, r *mediaRig, legacy bool, id, remote string) (string, string) {
	t.Helper()
	var path, sid string
	if legacy {
		if err := r.db.Raw(`SELECT request_meta_json::jsonb->>'safety_identifier' FROM tasks WHERE task_id=?`, id).Scan(&sid).Error; err != nil || sid == "" {
			t.Fatalf("legacy signature missing: %v", err)
		}
		path = "/api/v1/relay/vendor-callback/" + id + "?sig=" + task.SignVendorCallback(id, sid, testSecret)
	} else {
		path, sid = signedMediaEvent(t, r, id)
	}
	return path, fmt.Sprintf(`{"id":%q,"status":"running","safety_identifier":%q}`, remote, sid)
}

// Pause the first transaction immediately before it makes the remote ID visible.
// Both processes have valid authorizations and the upstream call already returned.
func interleaveMediaBindings(t *testing.T, r *mediaRig, remote string, first, second func() *httptest.ResponseRecorder, ok int) {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	gate := sync.OnceFunc(func() { close(entered); <-release })
	if err := r.db.Callback().Update().Before("gorm:update").Register("review_remote_owner", func(tx *gorm.DB) {
		if values, isMap := tx.Statement.Dest.(map[string]any); isMap && tx.Statement.Table == "tasks" && values["upstream_task_id"] == remote {
			gate()
		}
	}); err != nil {
		t.Fatal(err)
	}
	a, b := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
	go func() { a <- first() }()
	select {
	case <-entered:
	case out := <-a:
		t.Fatalf("first request missed the gate, returned %d", out.Code)
	case <-time.After(5 * time.Second):
		t.Fatal("first callback did not reach the binding write")
	}
	contending := make(chan struct{})
	signal := sync.OnceFunc(func() { close(contending) })
	if err := r.peer.Callback().Create().Before("gorm:create").Register("review_peer_contender", func(tx *gorm.DB) {
		if tx.Statement.Table == "task_remote_owners" {
			signal()
		}
	}); err != nil {
		t.Fatal(err)
	}
	go func() { b <- second() }()
	select {
	case <-contending:
	case out := <-b:
		t.Fatalf("peer bypassed remote identity arbitration: status %d", out.Code)
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not reach the identity write with the first binder paused")
	}
	resume()
	secondResult := <-b
	firstResult := <-a
	var winners []string
	if err := r.peer.Raw("SELECT task_id FROM tasks WHERE upstream_task_id=?", remote).Scan(&winners).Error; err != nil {
		t.Fatal(err)
	}
	if len(winners) != 1 || !(firstResult.Code == ok && secondResult.Code == 409 || firstResult.Code == 409 && secondResult.Code == ok) {
		t.Fatalf("interleaving yielded statuses %d,%d and %d owners", firstResult.Code, secondResult.Code, len(winners))
	}
	for _, out := range []*httptest.ResponseRecorder{firstResult, secondResult} {
		if out.Code == 409 && strings.Contains(out.Body.String(), winners[0]) {
			t.Fatal("conflict disclosed the winner")
		}
	}
}

func TestMediaRemoteOwnership(t *testing.T) {
	const remote = "single-remote"
	for _, pair := range [][2]int{{2, 1}, {2, 2}, {1, 2}, {1, 1}} {
		for _, callback := range []bool{false, true} {
			t.Run(fmt.Sprintf("v%d-v%d/callback=%v", pair[0], pair[1], callback), func(t *testing.T) {
				r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
					if callback {
						io.WriteString(w, `{}`)
						return
					}
					io.WriteString(w, `{"id":"single-remote"}`)
				})
				otherKey, org := seedUserWithCredit(t, r.app, "peer@example.com", "100")
				var enabled []uint64
				if pair[0] == 2 {
					enabled = append(enabled, r.org)
				}
				if pair[1] == 2 {
					enabled = append(enabled, uint64(org))
				}
				r.policy["org_ids"] = enabled
				r.configure(t)
				type send func() *httptest.ResponseRecorder
				var req [2]send
				for i, key := range []string{r.key, otherKey} {
					app := []*gin999{r.app, r.other}[i]
					if callback {
						w, o := mediaReq(app, "POST", mediaPath, key, mediaBody, nil)
						if w.Code != 202 {
							t.Fatalf("unconfirmed create %d = %d", i, w.Code)
						}
						path, body := reviewCallback(t, r, pair[i] == 1, o["id"].(string), remote)
						req[i] = func() *httptest.ResponseRecorder { w, _ := mediaReq(app, "POST", path, "", body, nil); return w }
					} else {
						req[i] = func() *httptest.ResponseRecorder {
							w, _ := mediaReq(app, "POST", mediaPath, key, mediaBody, nil)
							return w
						}
					}
				}
				ok := 202
				if callback {
					ok = 200
				}
				interleaveMediaBindings(t, r, remote, req[0], req[1], ok)
				var versions []int
				if err := r.db.Raw("SELECT workflow_version FROM tasks ORDER BY id").Scan(&versions).Error; err != nil || len(versions) != 2 || versions[0] != pair[0] || versions[1] != pair[1] {
					t.Fatalf("not the requested versions %v: %v", versions, err)
				}
			})
		}
	}
	t.Run("historical row without workflow metadata", func(t *testing.T) {
		var posts atomic.Int32
		r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
			if posts.Add(1) == 1 {
				io.WriteString(w, `{"id":"first-remote"}`)
				return
			}
			io.WriteString(w, `{"id":"historical"}`)
		})
		key, _ := seedUserWithCredit(t, r.app, "historical@example.com", "100")
		first, orig := mediaReq(r.app, "POST", mediaPath, key, mediaBody, nil)
		if first.Code != 202 {
			t.Fatal(first.Code)
		}
		mediaSQL(t, r.db, `UPDATE tasks SET request_meta_json='{}',upstream_task_id='historical' WHERE task_id=?`, orig["id"])
		second, _ := createMedia(r, "historical", mediaBody)
		if second.Code != 409 || strings.Contains(second.Body.String(), orig["id"].(string)) {
			t.Fatalf("historical collision=%d", second.Code)
		}
	})
	t.Run("different accounts tolerate equal IDs", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { io.WriteString(w, `{"id":"same-on-other-account"}`) }))
		t.Cleanup(upstream.Close)
		r := newMediaRig(t, upstream.URL, 10)
		first, _ := createMedia(r, "first", mediaBody)
		if first.Code != 202 {
			t.Fatal(first.Code)
		}
		w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "second", "provider": "volcengine", "base_url": upstream.URL, "api_key": "test-other-account", "models": []string{"seedance-test"}, "priority": 100})
		if w.Code != 201 {
			t.Fatal(w.Code)
		}
		mediaSQL(t, r.db, `UPDATE channels SET status=0 WHERE name='ark'`)
		second, _ := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, nil)
		if second.Code != 202 {
			t.Fatalf("different account collision %d", second.Code)
		}
		var owners int
		if err := r.db.Raw("SELECT count(distinct account_scope) FROM task_steps WHERE upstream_id='same-on-other-account'").Scan(&owners).Error; err != nil || owners != 2 {
			t.Fatalf("account ownership=%d: %v", owners, err)
		}
	})
	t.Run("no unmarked replay even for matching body", func(t *testing.T) {
		r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("X-Internal-MJ-Duplicate", "1")
			io.WriteString(w, `{"id":"unexpected-duplicate"}`)
		})
		delete(r.policy, "org_ids")
		r.configure(t)
		first, o := createMedia(r, "", mediaBody)
		second, _ := createMedia(r, "", mediaBody)
		if first.Code != 202 || second.Code != 409 || strings.Contains(second.Body.String(), fmt.Sprint(o["id"])) {
			t.Fatalf("implicit duplicate reuse %d %d", first.Code, second.Code)
		}
	})
}

func TestLegacyUnknownAcceptance(t *testing.T) {
	for _, mode := range []string{"malformed", "status", "lost-response", "declined"} {
		t.Run(mode, func(t *testing.T) {
			var sends atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if sends.Add(1) > 1 {
					io.WriteString(w, `{"id":"second-send"}`)
					return
				}
				switch mode {
				case "declined":
					w.Header().Set("X-Task-Accepted", "false")
					w.WriteHeader(503)
				case "status":
					w.WriteHeader(503)
				case "lost-response":
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
				default:
					io.WriteString(w, `{}`)
				}
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 10)
			delete(r.policy, "org_ids")
			r.configure(t)
			w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "backup", "provider": "volcengine", "base_url": up.URL, "api_key": "test-backup", "models": []string{"seedance-test"}, "priority": 100})
			if w.Code != 201 {
				t.Fatal(w.Code)
			}
			out, obj := createMedia(r, "", mediaBody)
			if mode == "declined" {
				if out.Code != 202 || sends.Load() != 2 {
					t.Fatalf("confirmed non-acceptance %d sends=%d", out.Code, sends.Load())
				}
				return
			}
			if out.Code != 202 || sends.Load() != 1 {
				t.Fatalf("unknown acceptance %d sends=%d", out.Code, sends.Load())
			}
			var pending bool
			if err := r.db.Raw(`SELECT (request_meta_json::jsonb->>'awaiting_callback_bind')::bool AND upstream_task_id='' FROM tasks WHERE task_id=?`, obj["id"]).Scan(&pending).Error; err != nil || !pending {
				t.Fatalf("unconfirmed tracking=%t %v", pending, err)
			}
		})
	}
}

func TestRemoteReceiptRecoveryIsExclusive(t *testing.T) {
	for _, owner := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", owner), func(t *testing.T) {
			var creates atomic.Int32
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "POST" {
					creates.Add(1)
					io.WriteString(w, `{"id":"verified-remote"}`)
					return
				}
				io.WriteString(w, `{"id":"verified-remote","status":"running"}`)
			})
			legacy, _ := seedUserWithCredit(t, r.app, "legacy-recovery@example.com", "100")
			keys := []string{legacy, r.key}
			mediaSQL(t, r.db, fmt.Sprintf("ALTER TABLE tasks ADD CONSTRAINT reject_first_bind CHECK (workflow_version<>%d OR upstream_task_id<>'verified-remote')", owner))
			first, o := mediaReq(r.app, "POST", mediaPath, keys[owner-1], mediaBody, nil)
			if first.Code != 202 {
				t.Fatal(first.Code)
			}
			var bound string
			id := fmt.Sprint(o["id"])
			if err := r.peer.Raw("SELECT upstream_task_id FROM tasks WHERE task_id=?", id).Scan(&bound).Error; err != nil || bound != "" {
				t.Fatalf("failed to delay binding: %v %q", err, bound)
			}
			blocked, _ := mediaReq(r.other, "POST", mediaPath, keys[2-owner], mediaBody, nil)
			if blocked.Code != 409 || strings.Contains(blocked.Body.String(), id) {
				t.Fatalf("verified receipt stolen %d", blocked.Code)
			}
			mediaSQL(t, r.db, "ALTER TABLE tasks DROP CONSTRAINT reject_first_bind")
			r.other.srv.taskService.PollOnce(t.Context())
			var winners []string
			if err := r.db.Raw("SELECT task_id FROM tasks WHERE upstream_task_id='verified-remote'").Scan(&winners).Error; err != nil || len(winners) != 1 || winners[0] != id || creates.Load() != 2 {
				t.Fatalf("receipt recovery %v creates=%d %v", winners, creates.Load(), err)
			}
		})
	}
}

func TestMJExplicitDuplicateScope(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			var code atomic.Int32
			code.Store(1)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("X-Internal-MJ-Duplicate", "1") // must be ignored even on the MJ path
				fmt.Fprintf(w, `{"code":%d,"result":"mj-only-one"}`, code.Load())
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 100)
			setupMJEnv(t, r.app, r.db, up.URL)
			mediaSQL(t, r.db, "UPDATE channels SET max_concurrent_tasks=30 WHERE name='mj'")
			if version == 2 {
				r.policy["models"] = map[string]any{"mj_imagine": map[string]any{"create_rpm": 50}}
				r.configure(t)
			}
			submit := func(key, prompt string) (*httptest.ResponseRecorder, map[string]any) {
				return mediaReq(r.other, "POST", "/mj/submit/imagine", key, fmt.Sprintf(`{"prompt":%q}`, prompt), map[string]string{"mj-api-secret": key})
			}
			first, o := submit(r.key, "same")
			id, ok := o["result"].(string)
			if first.Code != 200 || !ok || id == "" {
				t.Fatalf("missing original %d %v", first.Code, o)
			}
			unmarked, _ := submit(r.key, "same")
			if unmarked.Code != 409 || strings.Contains(unmarked.Body.String(), id) {
				t.Fatalf("forged marker reused %d", unmarked.Code)
			}
			code.Store(21)
			replay, dup := submit(r.key, "same")
			if replay.Code != 200 || dup["result"] != id {
				t.Fatalf("explicit replay=%d %v", replay.Code, dup)
			}
			changed, _ := submit(r.key, "changed")
			if changed.Code != 409 || strings.Contains(changed.Body.String(), id) {
				t.Fatalf("mismatched digest=%d", changed.Code)
			}
			peer := issueControlledKey(t, r.app, r.token, nil)
			other, _ := submit(peer, "same")
			if other.Code != 409 || strings.Contains(other.Body.String(), id) {
				t.Fatalf("different API key=%d", other.Code)
			}
		})
	}
}

// Adjacent numeric IDs above the IEEE-754 exact range must remain distinct
// through create, poll, the legacy fetch proxy and signed callbacks.
func TestMediaMJNumericIdentity(t *testing.T) {
	const first = "9007199254740992"
	const second = "9007199254740993"
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			var sends atomic.Int32
			var spoof atomic.Bool
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "POST" {
					fmt.Fprintf(w, `{"code":1,"result":%d}`, int64(9007199254740991)+int64(sends.Add(1)))
					return
				}
				remote := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/mj/task/"), "/fetch")
				if remote != first && remote != second {
					http.Error(w, "unexpected task", 404)
					return
				}
				if spoof.Load() {
					remote = first
				}
				fmt.Fprintf(w, `{"id":%s,"task_id":%s,"status":"IN_PROGRESS","buttons":[{"label":"action"}]}`, remote, remote)
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 100)
			setupMJEnv(t, r.app, r.db, up.URL)
			mediaSQL(t, r.db, "UPDATE channels SET max_concurrent_tasks=10 WHERE name='mj'")
			if version == 2 {
				r.policy["models"] = map[string]any{"mj_imagine": map[string]any{"create_rpm": 10}}
				r.configure(t)
			}
			submit := func(remote string) string {
				t.Helper()
				w, o := mediaReq(r.other, "POST", "/mj/submit/imagine", r.key, fmt.Sprintf(`{"prompt":%q}`, "synthetic-"+remote), nil)
				id, ok := o["result"].(string)
				if w.Code != 200 || !ok || id == "" {
					t.Fatalf("submit failed: %d %v", w.Code, o)
				}
				var actual string
				if err := r.db.Raw("SELECT upstream_task_id FROM tasks WHERE task_id=?", id).Scan(&actual).Error; err != nil || actual != remote {
					t.Fatalf("stored %q, want exact remote %q, err=%v", actual, remote, err)
				}
				return id
			}
			a, b := submit(first), submit(second)
			if a == b || sends.Load() != 2 {
				t.Fatalf("unexpected duplicate %s %s creates=%d", a, b, sends.Load())
			}
			assertStatus := func(id, status string) {
				t.Helper()
				var actual string
				if err := r.db.Raw("SELECT status FROM tasks WHERE task_id=?", id).Scan(&actual).Error; err != nil || actual != status {
					t.Fatalf("status %s = %s want %s, err=%v", id, actual, status, err)
				}
			}
			r.other.srv.taskService.PollOnce(t.Context())
			assertStatus(a, task.StatusRunning)
			assertStatus(b, task.StatusRunning)
			if version == 1 {
				w, o := mediaReq(r.other, "GET", "/mj/task/"+b+"/fetch", r.key, "", nil)
				if w.Code != 200 || o["id"] != b || o["task_id"] != b || o["buttons"] == nil || strings.Contains(w.Body.String(), second) {
					t.Fatalf("proxy ID rewrite %d %v", w.Code, o)
				}
				spoof.Store(true)
				w, o = mediaReq(r.other, "GET", "/mj/task/"+b+"/fetch", r.key, "", nil)
				if w.Code != 200 || o["id"] != b || o["buttons"] != nil || strings.Contains(w.Body.String(), first) {
					t.Fatalf("proxied mismatched task %d %v", w.Code, o)
				}
			}
			var path, sid string
			wantMismatch := 409
			if version == 1 {
				if err := r.db.Raw(`SELECT COALESCE(request_meta_json::jsonb->>'safety_identifier','') FROM tasks WHERE task_id=?`, b).Scan(&sid).Error; err != nil {
					t.Fatal(err)
				}
				path = "/api/v1/relay/vendor-callback/" + b + "?sig=" + task.SignVendorCallback(b, sid, testSecret)
				wantMismatch = 403
			} else {
				path, sid = signedMediaEvent(t, r, b)
			}
			event := func(remote string, expect int) {
				t.Helper()
				w, o := mediaReq(r.app, "POST", path, "", fmt.Sprintf(`{"id":%s,"status":"SUCCESS","imageUrl":"https://cdn.example.invalid/ok.png","safety_identifier":%q}`, remote, sid), nil)
				if w.Code != expect {
					t.Fatalf("callback %s code=%d want=%d %v", remote, w.Code, expect, o)
				}
			}
			event(first, wantMismatch)
			assertStatus(b, task.StatusRunning)
			event(second, 200)
			assertStatus(b, task.StatusSucceeded)
			assertStatus(a, task.StatusRunning)
		})
	}
}
