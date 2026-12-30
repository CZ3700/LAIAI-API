package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/laiai/laiai-next/core/internal/task"
)

// The remote ID is checked before any binding write. Both receipt tables
// and the legacy customer-facing task row must accept the same upper bound.
func TestMediaReceiptLength(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			var sends atomic.Int32
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				n := sends.Add(1)
				fmt.Fprintf(w, `{"id":%q}`, strings.Repeat("x", 511+int(n)))
			})
			if version == 1 {
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			for _, size := range []int{512, 513} {
				w, obj := createMedia(r, "", mediaBody)
				if w.Code != 202 {
					t.Fatalf("submit %d: %d", size, w.Code)
				}
				var id string
				if err := r.peer.Raw("SELECT upstream_task_id FROM tasks WHERE task_id=?", obj["id"]).Scan(&id).Error; err != nil {
					t.Fatal(err)
				}
				if size == 512 && len(id) != 512 {
					t.Errorf("valid receipt lost: phase=%v length=%d", obj["phase"], len(id))
				}
				if size == 513 && (id != "" || obj["phase"] != "confirming") {
					t.Errorf("oversize receipt not quarantined: phase=%v length=%d", obj["phase"], len(id))
				}
			}
			var owners int
			if err := r.db.Raw("SELECT count(*) FROM task_remote_owners").Scan(&owners).Error; err != nil || owners != 1 || sends.Load() != 2 {
				t.Fatalf("owners=%d sends=%d err=%v", owners, sends.Load(), err)
			}
		})
	}
}

// Kling v1 puts the operation in its query path. The POST parser records
// a composite ID for that path, but the signed callback reports a bare ID.
func TestMediaKlingReceiptScope(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, mode := range []string{"POST first", "callback first", "prefixed POST", "prefixed callback", "recover callback"} {
			t.Run(fmt.Sprintf("callback_v%d/%s", version, mode), func(t *testing.T) {
				callbackFirst := mode != "POST first" && mode != "prefixed POST"
				var sends, polls atomic.Int32
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.Method != http.MethodPost {
						polls.Add(1)
						if req.URL.Path != "/v1/videos/text2video/job" {
							t.Errorf("poll path %q", req.URL.Path)
						}
						io.WriteString(w, `{"code":0,"data":{"task_id":"job","task_status":"processing"}}`)
						return
					}
					if (sends.Add(1) == 1) == callbackFirst {
						w.WriteHeader(503)
					} else {
						id := "job"
						if mode == "prefixed POST" {
							id = "text2video:job"
						}
						fmt.Fprintf(w, `{"code":0,"data":{"task_id":%q,"task_status":"submitted"}}`, id)
					}
				}))
				t.Cleanup(up.Close)
				r := newMediaRig(t, up.URL, 10)
				peerKey, _ := seedUserWithCredit(t, r.app, "other-kling@example.com", "100")
				w, _ := r.app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{"name": "kling-legacy", "provider": "kling", "base_url": up.URL, "api_key": "test-access|test-secret", "models": []string{"seedance-test"}, "priority": 100})
				if w.Code != 201 {
					t.Fatalf("create channel %d", w.Code)
				}
				mediaSQL(t, r.db, "UPDATE channels SET status=0 WHERE name='ark'")
				r.app = mediaServer(t, r.db, "all")
				r.other = mediaServer(t, r.peer, "all")
				callbackKey, postKey := r.key, peerKey
				if version == 1 {
					callbackKey, postKey = peerKey, r.key
				}
				var original string
				callback := func(want int) {
					t.Helper()
					w, out := mediaReq(r.app, "POST", mediaPath, callbackKey, mediaBody, nil)
					id := fmt.Sprint(out["id"])
					if w.Code != 202 || out["phase"] != "confirming" {
						t.Fatalf("no callback setup %d %v", w.Code, out)
					}
					var path string
					if version == 2 {
						path, _ = signedMediaEvent(t, r, id)
					} else {
						path = "/api/v1/relay/vendor-callback/" + id + "?sig=" + task.SignVendorCallback(id, "", testSecret)
					}
					reported := "job"
					if mode == "prefixed callback" {
						reported = "text2video:job"
					}
					w, _ = mediaReq(r.other, "POST", path, "", fmt.Sprintf(`{"code":0,"data":{"task_id":%q,"task_status":"processing"}}`, reported), nil)
					if w.Code != want || original != "" && strings.Contains(w.Body.String(), original) {
						t.Errorf("callback=%d want %d", w.Code, want)
					}
					if original == "" {
						original = id
					}
				}
				ack := func(want int) {
					t.Helper()
					w, out := mediaReq(r.other, "POST", mediaPath, postKey, mediaBody, nil)
					if w.Code != want || original != "" && strings.Contains(w.Body.String(), original) {
						t.Errorf("POST=%d want %d", w.Code, want)
					}
					if original == "" {
						original = fmt.Sprint(out["id"])
					}
				}
				switch {
				case mode == "recover callback":
					mediaSQL(t, r.db, "ALTER TABLE tasks ADD CONSTRAINT pause_kling_binding CHECK (upstream_task_id='')")
					callback(map[int]int{1: 500, 2: 503}[version])
					ack(409)
					mediaSQL(t, r.db, "ALTER TABLE tasks DROP CONSTRAINT pause_kling_binding")
				case callbackFirst:
					callback(200)
					ack(409)
				default:
					ack(202)
					callback(409)
				}
				var owners int
				if err := r.db.Raw("SELECT count(*) FROM task_remote_owners").Scan(&owners).Error; err != nil || owners != 1 || sends.Load() != 2 {
					t.Errorf("owners=%d sends=%d err=%v", owners, sends.Load(), err)
				}
				mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp() WHERE task_id=?", original)
				mediaSQL(t, r.db, "UPDATE tasks SET updated_at=clock_timestamp()-interval '60 seconds' WHERE task_id=?", original)
				r.other.srv.taskService.PollOnce(t.Context())
				if polls.Load() != 1 || sends.Load() != 2 {
					t.Errorf("polls=%d sends=%d", polls.Load(), sends.Load())
				}
				var remote string
				if err := r.peer.Raw("SELECT upstream_task_id FROM tasks WHERE task_id=?", original).Scan(&remote).Error; err != nil || remote != "text2video:job" {
					t.Errorf("winner lost query action: remote=%q err=%v", remote, err)
				}

			})
		}
	}
}
