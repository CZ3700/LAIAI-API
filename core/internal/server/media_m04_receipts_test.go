package server

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A rejected event must not reserve a remote identity or consume an event ID.
// Corrected evidence for the same event must still be able to bind the task.
func TestM04ReceiptIdentityBeforeBinding(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "POST" {
					w.WriteHeader(503)
					return
				}
				t.Errorf("unexpected poll %s", req.URL.Path)
				w.WriteHeader(500)
			})
			if version == 1 {
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			id := submitVideoTask(t, r.app, r.key)
			path, correct := reviewCallback(t, r, version == 1, id, "real")
			payload := func(fields string) string {
				return strings.Replace(correct, `"id":"real"`, `"event_id":"evt-1",`+fields, 1)
			}
			for _, fields := range []string{
				`"id":"wrong","task_id":"real"`,
				`"id":"wrong","task":{"task_id":"real"}`,
				`"data":{"task_id":"real","id":"wrong"}`,
				`"id":"wrong","task_id":42`,
				`"id":"wrong","id":"real"`,
				`"id":"wrong","ID":"real"`,
				`"id":"wrong","content":[]`,
				`"id":"wrong","data":[{"task_id":"real"}]`,
				`"id":"wrong","Task":{"task_id":"real"}`,
				`"data":{"task_id":"wrong","task_id":"real"}`,
				`"id":"real","data":[{"id":"wrong","\u0069d":"real"}]`,
			} {
				w, _ := mediaReq(r.other, "POST", path, "", payload(fields), nil)
				var got struct {
					Version, Owners, Events int
					Status, Remote          string
				}
				if err := r.db.Raw(`SELECT workflow_version AS version,status,upstream_task_id AS remote,
                    (SELECT count(*) FROM task_remote_owners WHERE task_id=t.task_id) owners,
                    (SELECT count(*) FROM task_vendor_events WHERE task_id=t.task_id) events
                    FROM tasks t WHERE task_id=?`, id).Scan(&got).Error; err != nil {
					t.Fatal(err)
				}
				if w.Code != 400 || got.Version != version || got.Remote != "" || got.Owners != 0 || got.Events != 0 || got.Status != "queued" {
					t.Fatalf("rejected callback %s: code=%d task=%+v", fields, w.Code, got)
				}
				if version == 2 && readRun(t, r.db, id).Phase != "confirming" {
					t.Fatal("rejected callback advanced the run")
				}
			}
			w, _ := mediaReq(r.other, "POST", path, "", payload(`"id":"real","task_id":"real"`), nil)
			var n int
			if err := r.peer.Raw(`SELECT count(*) FROM tasks t JOIN task_remote_owners o USING(task_id)
                WHERE task_id=? AND status='running' AND t.upstream_task_id='real' AND o.upstream_id='real'`, id).Scan(&n).Error; err != nil || w.Code != 200 || n != 1 {
				t.Fatalf("corrected receipt: status=%d matches=%d err=%v", w.Code, n, err)
			}
		})
	}
}

func TestM04CancelReceiptIdentity(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			var ack atomic.Value
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.Method {
				case "POST":
					fmt.Fprint(w, `{"id":"first"}`)
				case "DELETE":
					fmt.Fprint(w, ack.Load())
				default:
					fmt.Fprint(w, `{"id":"first","status":"succeeded","content":{"video_url":"https://media.invalid/first.mp4"},"usage":{"completion_tokens":100}}`)
				}
			})
			if version == 1 {
				delete(r.policy, "org_ids")
				r.configure(t)
			}
			id := submitVideoTask(t, r.app, r.key)
			for _, bad := range []string{
				`{"task_id":"other","status":"cancelled"}`,
				`{"id":"first","task_id":"other","status":"cancelled"}`,
				`{"task":{"id":"other"},"status":"canceled"}`,
				`{"id":"first","task_id":123,"status":"cancelled"}`,
				`{"id":"other","id":"first","status":"cancelled"}`,
				`{"task":{"id":"other","id":"first"},"status":"cancelled"}`,
				`{"task_id":"first","status":"canceled"}{}`,
			} {
				ack.Store(bad)
				job, err := r.other.srv.taskService.CancelTask(t.Context(), r.org, id, false)
				if err != nil || job.Status == "cancelled" || job.Phase != "cancel_pending" {
					t.Fatalf("mismatched cancellation %s, job=%v err=%v", bad, job != nil, err)
				}
				var n int
				if err := r.peer.Raw(`SELECT count(*) FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id
                   WHERE t.task_id=? AND h.status=0 AND t.status='queued'`, id).Scan(&n).Error; err != nil || n != 1 {
					t.Fatalf("hold unexpectedly released: %d %v", n, err)
				}
				got, err := r.app.srv.taskService.Get(r.org, id)
				if err != nil || got.Phase != "cancel_pending" {
					t.Fatalf("pending state lost on reload: %v", err)
				}
			}
			r.app.srv.taskService.PollOnce(t.Context())
			var n int
			if err := r.peer.Raw(`SELECT count(*) FROM tasks t JOIN ledger_holds h ON t.hold_id=h.id
                WHERE t.task_id=? AND h.status=1 AND t.status='succeeded' AND t.cost_usd>0`, id).Scan(&n).Error; err != nil || n != 1 {
				t.Fatalf("valid completion after wrong cancellation: %d %v", n, err)
			}
		})
	}
}

func TestM04ConfirmedCancellation(t *testing.T) {
	for _, ack := range []string{`{"id":"first","task_id":"first","status":"cancelled"}`, `{"status":"canceled"}`} {
		t.Run(ack, func(t *testing.T) {
			r := reviewRig(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "POST" {
					fmt.Fprint(w, `{"id":"first"}`)
					return
				}
				fmt.Fprint(w, ack)
			})
			id := submitVideoTask(t, r.app, r.key)
			job, err := r.other.srv.taskService.CancelTask(t.Context(), r.org, id, false)
			if err != nil || job.Status != "cancelled" {
				t.Fatalf("confirmed cancellation rejected: %v", err)
			}
			assertTerminal(t, r, id, "cancelled")
		})
	}
}

func TestM08LateDraftReceipt(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		t.Run(fmt.Sprintf("different_draft_id=%t", wrong), func(t *testing.T) {
			r := setupMediaCascade(t, 2)
			ready, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			defer resume()
			r.interceptLegacy(t, func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
				resp, err := next.RoundTrip(req)
				if req.Method == "POST" && strings.Contains(req.URL.Path, "/api/v3/") {
					close(ready)
					select {
					case <-release:
					case <-req.Context().Done():
					}
				}
				return resp, err
			})
			send := func() (int, string) {
				w, out := mediaReq(r.app, "POST", "/v1/video/generations", r.key, cascadeMediaBody, map[string]string{"Idempotency-Key": "late-draft"})
				id, _ := out["id"].(string)
				return w.Code, id
			}
			type response struct {
				code int
				id   string
			}
			done := make(chan response, 1)
			go func() { code, id := send(); done <- response{code, id} }()
			select {
			case <-ready:
			case reply := <-done:
				t.Fatalf("missed POST: %d", reply.code)
			case <-time.After(10 * time.Second):
				t.Fatal("draft not sent")
			}
			var id string
			if err := r.peer.Raw("SELECT task_id FROM task_steps WHERE stage=1 AND confirmation='intent'").Scan(&id).Error; err != nil || id == "" {
				t.Fatalf("missing draft intent: %v", err)
			}
			remote := "draft-1"
			if wrong {
				remote = "different"
			}
			postMediaEvent(t, r.mediaRig, id, remote, "succeeded")
			r.other.srv.taskService.PollOnce(t.Context())
			r.other.srv.taskService.PollOnce(t.Context())
			assertTerminal(t, r.mediaRig, id, "succeeded")
			resume()
			got := <-done
			if wrong {
				if got.code != 409 {
					t.Fatalf("contradictory POST returned %d", got.code)
				}
			} else if got.code != 202 || got.id != id {
				t.Fatalf("matching draft POST returned code=%d same task=%v", got.code, got.id == id)
			}
			if code, replay := send(); code != 202 || replay != id || r.stage1.Load() != 1 || r.stage2.Load() != 1 {
				t.Fatalf("replay=%d same task=%t sends=%d/%d", code, replay == id, r.stage1.Load(), r.stage2.Load())
			}
			r.count(t, `SELECT count(*) FROM task_steps WHERE task_id=? AND confirmation='accepted' AND
                ((stage=1 AND upstream_id=?) OR (stage=2 AND upstream_id='enhance-1'))`, 2, id, remote)
			assertTerminal(t, r.mediaRig, id, "succeeded")
		})
	}
}
