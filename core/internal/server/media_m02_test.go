package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/task"
)

func createMedia(r *mediaRig, key, body string) (*httptest.ResponseRecorder, map[string]any) {
	h := map[string]string{}
	if key != "" {
		h["Idempotency-Key"] = key
	}
	return mediaReq(r.app, "POST", mediaPath, r.key, body, h)
}

type dispatchProbe func(id string)

func (f dispatchProbe) AcquireDispatch(_ context.Context, _ *relay.Channel, id string, _ int, _ string) (func(), int) {
	f(id)
	return func() {}, 0
}
func TestM02Submission(t *testing.T) {
	t.Run("exit before dispatch", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 1)
		var id string
		r.app.srv.taskService.Dispatch = dispatchProbe(func(taskID string) {
			id = taskID
			panic("exit before dispatch")
		})
		w, _ := createMedia(r, "abandoned", mediaBody)
		if w.Code != 500 || id == "" || ark.submits.Load() != 0 {
			t.Fatalf("expected a pre-dispatch exit: %d %q %d", w.Code, id, ark.submits.Load())
		}
		mediaSQL(t, r.db, "UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, task.StatusFailed)
		if got := readRun(t, r.db, id); got.ReasonCode != "undispatched" {
			t.Fatalf("unsent task classified as %s", got.ReasonCode)
		}
		w, again := createMedia(r, "abandoned", mediaBody)
		if w.Code != 202 || again["id"] != id || ark.submits.Load() != 0 {
			t.Fatalf("replayed abandoned task %d %v calls=%d", w.Code, again, ark.submits.Load())
		}
	})
	t.Run("deadline before intent", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 1)
		var id string
		r.app.srv.taskService.Dispatch = dispatchProbe(func(taskID string) {
			id = taskID
			mediaSQL(t, r.peer, "UPDATE task_runs SET bind_deadline=clock_timestamp()-interval '2 seconds',deadline=clock_timestamp()-interval '1 second' WHERE task_id=?", id)
		})
		_, _ = createMedia(r, "deadline", mediaBody)
		if id == "" || ark.submits.Load() != 0 {
			t.Fatalf("expired task posted %q %d", id, ark.submits.Load())
		}
		r.other.srv.taskService.PollOnce(t.Context())
		assertTerminal(t, r, id, task.StatusFailed)
	})
	t.Run("same request two processes", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 1)
		// This case asserts one fixed model minute across 32 concurrent requests.
		// Pin only this isolated schema. Application time and all task deadlines
		// remain untouched. A window rollover cannot admit the second key.
		minute := time.Now().Unix() / 60
		mediaSQL(t, r.db, `CREATE FUNCTION test_model_minute() RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN NEW.minute:=TG_ARGV[0]::bigint; RETURN NEW; END $$`)
		mediaSQL(t, r.db, fmt.Sprintf(`CREATE TRIGGER test_model_minute BEFORE INSERT ON task_create_windows
            FOR EACH ROW EXECUTE FUNCTION test_model_minute('%d')`, minute))
		start := make(chan struct{})
		var group sync.WaitGroup
		ids := make(chan string, 32)
		for i := range 32 {
			group.Go(func() {
				<-start
				app := []*gin999{r.app, r.other}[i%2]
				w, out := mediaReq(app, "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "resumable"})
				if w.Code != 202 || out["id"] == nil || w.Header().Get("Idempotency-Retention") == "" {
					t.Errorf("request %d: %d %s", i, w.Code, w.Body.String())
					return
				}
				ids <- out["id"].(string)
			})
		}
		close(start)
		group.Wait()
		close(ids)
		first := <-ids
		for id := range ids {
			if id != first {
				t.Fatalf("duplicate tasks: %q and %q", first, id)
			}
		}
		if first == "" || ark.submits.Load() != 1 {
			t.Fatalf("id=%q, upstream creates=%d", first, ark.submits.Load())
		}
		if w, out := createMedia(r, "resumable", `{"content":[{"text":"a sunset","type":"text"}],"model":"seedance-test"}`); w.Code != 202 || out["id"] != first {
			t.Errorf("canonical request %d %v", w.Code, out)
		}
		if w, _ := createMedia(r, "resumable", strings.Replace(mediaBody, "sunset", "night", 1)); w.Code != 409 {
			t.Errorf("changed payload got %d", w.Code)
		}
		if w, _ := createMedia(r, "different", mediaBody); w.Code != 429 {
			t.Errorf("second winner got %d", w.Code)
		}
		var count int
		if err := r.db.Raw("SELECT count(*) FROM task_steps WHERE task_id=? AND dispatch_id<>'' AND upstream_id='cgt-1'", first).Scan(&count).Error; err != nil || count != 1 {
			t.Errorf("dispatch records=%d err=%v", count, err)
		}
		if err := r.db.Raw("SELECT count(*) FROM tasks WHERE workflow_version=2").Scan(&count).Error; err != nil || count != 1 {
			t.Errorf("v2 tasks=%d err=%v", count, err)
		}
		var used int
		if err := r.peer.Raw("SELECT coalesce(sum(used),0) FROM task_create_windows WHERE bucket=? AND minute=?", "model:seedance-test", minute).Scan(&used).Error; err != nil || used != 1 || ark.submits.Load() != 1 {
			t.Fatalf("expected one create in the fixed minute: used=%d posts=%d err=%v", used, ark.submits.Load(), err)
		}
	})
	for _, block := range []bool{false, true} {
		name := "cancel while receiving remote id"
		if block {
			name += " with bind failure"
		}
		t.Run(name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var n atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method {
				case "POST":
					if n.Add(1) == 1 {
						close(entered)
					}
					<-release
					io.WriteString(w, `{"id":"accepted-while-cancelling"}`)
				case "DELETE":
					w.WriteHeader(202)
				default:
					io.WriteString(w, `{"id":"accepted-while-cancelling","status":"succeeded","content":{"video_url":"https://cdn.invalid/finished"}}`)
				}
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 20)
			finished := make(chan *httptest.ResponseRecorder, 1)
			go func() { w, _ := createMedia(r, "cancel-during-post", mediaBody); finished <- w }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("missing create")
			}
			var id string
			if err := r.peer.Raw("SELECT task_id FROM task_steps WHERE confirmation='intent'").Scan(&id).Error; err != nil || id == "" {
				close(release)
				t.Fatalf("intent %q %v", id, err)
			}
			if block {
				mediaSQL(t, r.db, "ALTER TABLE tasks ADD CONSTRAINT prevent_cancelled_bind CHECK (upstream_task_id <> 'accepted-while-cancelling')")
			}
			w, _ := mediaReq(r.other, "DELETE", mediaPath+"/"+id, r.key, "", nil)
			close(release)
			got := <-finished
			if w.Code != 200 || got.Code != 202 {
				t.Fatalf("cancel=%d post=%d", w.Code, got.Code)
			}
			if block {
				var observed string
				if err := r.peer.Raw("SELECT observed_id FROM task_steps WHERE task_id=?", id).Scan(&observed).Error; err != nil || observed != "accepted-while-cancelling" {
					t.Fatalf("lost verified receipt during cancellation: %q err=%v", observed, err)
				}
				mediaSQL(t, r.db, "ALTER TABLE tasks DROP CONSTRAINT prevent_cancelled_bind")
				r.other.srv.taskService.PollOnce(t.Context())
			}
			var remote string
			if err := r.peer.Raw("SELECT upstream_task_id FROM tasks WHERE task_id=?", id).Scan(&remote).Error; err != nil || remote != "accepted-while-cancelling" || (!block && readRun(t, r.db, id).Phase != "cancel_pending") {
				t.Fatalf("lost verified id after cancel %q %v", remote, err)
			}
			r.other.srv.taskService.PollOnce(t.Context())
			assertTerminal(t, r, id, "succeeded")
			if n.Load() != 1 {
				t.Fatalf("POSTs=%d", n.Load())
			}
		})
	}
	t.Run("native action belongs to request identity", func(t *testing.T) {
		var n atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { fmt.Fprintf(w, `{"task_id":"action-%d"}`, n.Add(1)) }))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 10)
		setupMediaProvider(t, r, "vidu")
		headers := map[string]string{"Idempotency-Key": "different-actions"}
		for i, action := range []string{"start-end2video", "reference2video"} {
			w, _ := mediaReq(r.app, "POST", "/ent/v2/"+action, r.key, `{"model":"seedance-test","prompt":"blank","images":["https://a.invalid/1","https://a.invalid/2"]}`, headers)
			if w.Code != []int{200, 409}[i] {
				t.Errorf("different action %s got %d", action, w.Code)
			}
		}
		if n.Load() != 1 {
			t.Fatalf("POSTs=%d", n.Load())
		}
	})
	t.Run("intentional identical requests", func(t *testing.T) {
		ark := newMockArk(t)
		r := newMediaRig(t, ark.srv.URL, 2)
		first, a := createMedia(r, "", mediaBody)
		second, b := createMedia(r, "", mediaBody)
		if first.Code != 202 || second.Code != 202 || a["id"] == b["id"] || ark.submits.Load() != 2 {
			t.Fatal("two intentional creates must not merge")
		}
	})
	for _, scenario := range []string{"disconnected", "invalid response", "backfill blocked", "submitter exited", "ambiguous 503"} {
		t.Run(scenario, func(t *testing.T) {
			var calls atomic.Int64
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != "POST" {
					io.WriteString(w, `{"id":"known","status":"running"}`)
					return
				}
				calls.Add(1)
				switch scenario {
				case "disconnected":
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
				case "invalid response":
					io.WriteString(w, "{")
				case "ambiguous 503":
					w.WriteHeader(503)
				default:
					io.WriteString(w, `{"id":"known"}`)
				}
			}))
			t.Cleanup(up.Close)
			r := newMediaRig(t, up.URL, 1)
			if scenario == "backfill blocked" {
				mediaSQL(t, r.db, "ALTER TABLE tasks ADD CONSTRAINT inject_bind_failure CHECK (upstream_task_id <> 'known')")
			}
			if scenario == "submitter exited" {
				r.app.srv.taskService.Client.Transport = mediaRoundTrip(func(req *http.Request) (*http.Response, error) {
					resp, err := http.DefaultTransport.RoundTrip(req)
					if err != nil {
						return nil, err
					}
					_ = resp.Body.Close()
					panic("synthetic exit after acceptance")
				})
			}
			w, obj := createMedia(r, "intent", mediaBody)
			if scenario == "submitter exited" {
				if w.Code != 500 {
					t.Fatalf("missing injected crash=%d", w.Code)
				}
				mediaSQL(t, r.db, "UPDATE task_runs SET lease_until=clock_timestamp()-interval '1 second'")
				r.other.srv.taskService.PollOnce(t.Context())
			} else if w.Code != 202 || obj["phase"] != "confirming" || obj["status"] == task.StatusSucceeded {
				t.Fatalf("ambiguous result=%d %v", w.Code, obj)
			}
			retry, out := mediaReq(r.other, "POST", mediaPath, r.key, mediaBody, map[string]string{"Idempotency-Key": "intent"})
			if retry.Code != 202 || out["phase"] != "confirming" || (obj["id"] != nil && out["id"] != obj["id"]) || calls.Load() != 1 {
				t.Fatalf("retry=%d %v calls=%d", retry.Code, out, calls.Load())
			}
			if scenario == "backfill blocked" {
				mediaSQL(t, r.db, "ALTER TABLE tasks DROP CONSTRAINT inject_bind_failure")
				mediaSQL(t, r.db, "UPDATE task_runs SET next_due=clock_timestamp()")
				r.other.srv.taskService.PollOnce(t.Context())
				var id string
				if err := r.peer.Raw("SELECT upstream_task_id FROM tasks WHERE task_id=?", out["id"]).Scan(&id).Error; err != nil || id != "known" || calls.Load() != 1 {
					t.Fatalf("intent recovery id=%q err=%v calls=%d", id, err, calls.Load())
				}
			}
		})
	}
	t.Run("cross organization upstream collision", func(t *testing.T) {
		var calls atomic.Int64
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			calls.Add(1)
			fmt.Fprint(w, `{"id":"same-remote-id"}`)
		}))
		t.Cleanup(up.Close)
		r := newMediaRig(t, up.URL, 5)
		other, org := seedUserWithCredit(t, r.app, "other@example.com", "10")
		r.policy["org_ids"] = []uint64{r.org, uint64(org)}
		r.configure(t)
		first, a := createMedia(r, "common", mediaBody)
		second, b := mediaReq(r.other, "POST", mediaPath, other, mediaBody, map[string]string{"Idempotency-Key": "common"})
		if first.Code != 202 || second.Code != 409 || strings.Contains(second.Body.String(), fmt.Sprint(a["id"])) || calls.Load() != 2 {
			t.Fatalf("first=%d second=%d %v creates=%d", first.Code, second.Code, b, calls.Load())
		}
	})
}

type mediaRoundTrip func(*http.Request) (*http.Response, error)

func (f mediaRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
