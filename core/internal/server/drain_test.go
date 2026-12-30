package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/laiai/laiai-next/core/internal/task"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

func probeStatus(t *testing.T, app *gin999, path string, want int) {
	t.Helper()
	w, _ := doReqHTTP(app.engine, http.MethodGet, path, "", "", nil)
	if w.Code != want {
		t.Errorf("%s status %d want %d body=%s", path, w.Code, want, w.Body.String())
	}
}

func TestE09Drain(t *testing.T) {
	t.Run("liveness independent from database", func(t *testing.T) {
		app, db := setupRelayServer(t)
		sql, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		if err = sql.Close(); err != nil {
			t.Fatal(err)
		}
		probeStatus(t, app, "/healthz", 200)
		probeStatus(t, app, "/readyz", 503)
	})
	t.Run("required coordinator", func(t *testing.T) {
		app, _ := setupRelayServer(t)
		app.srv.coordinationRequired = true
		probeStatus(t, app, "/readyz", 503)
		app.srv.redisClient = testredis.Start(t)
		probeStatus(t, app, "/readyz", 200)
		app.srv.redisClient.Close()
		probeStatus(t, app, "/readyz", 503)
		probeStatus(t, app, "/healthz", 200)
	})
	t.Run("gateway worker and snapshot", func(t *testing.T) {
		rig := newMediaRig(t, "http://127.0.0.1:1", 10)
		probeStatus(t, rig.other, "/readyz", 503)
		if _, err := rig.other.srv.relay.PinRoute(t.Context()); err != nil {
			t.Fatal(err)
		}
		probeStatus(t, rig.other, "/readyz", 200)
		rig.other.srv.taskService.Notify = nil
		probeStatus(t, rig.other, "/readyz", 503)
		probeStatus(t, rig.other, "/healthz", 200)
	})
	t.Run("active streams sockets and durable submissions", func(t *testing.T) { drainInFlight(t, nil) })
}

// cutover returns an address that can be pointed at a live peer without
// closing previously upgraded connections.
type cutover func(*testing.T, string, string) (url string, remove func())

func drainInFlight(t *testing.T, proxy cutover) {
	const streams, sockets, submits = 40, 10, 10
	const clients = streams + sockets + submits
	const chat = `{"model":"test-model","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":8}`
	var dispatched, created atomic.Int32
	reached, release := make(chan struct{}, clients+2), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	hold := func() {
		dispatched.Add(1)
		select {
		case reached <- struct{}{}:
		case <-release:
		}
		<-release
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if strings.Contains(r.URL.Path, "chat/completions") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"a\"}}]}\n\n")
			w.(http.Flusher).Flush()
			hold()
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		hold()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"drain-%d"}`, created.Add(1))
	}))
	t.Cleanup(up.Close)
	rt := newMockRealtimeUpstream(t, func([]byte) (string, bool) { hold(); return rtDoneFixture, true })
	rig := newMediaRig(t, up.URL, 100)
	setupTwoChannels(t, rig.app, up.URL, up.URL)
	setupRealtimeChannel(t, rig.app, rt.URL, "gpt-realtime")
	first := newRealtimeTestServer(t, rig.app.engine)
	second := newRealtimeTestServer(t, rig.other.engine)
	url, remove := first.URL, func() {}
	if proxy != nil {
		url, remove = proxy(t, first.URL, second.URL)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	var wg sync.WaitGroup
	defer func() { unblock(); cancel(); wg.Wait() }()
	done := make(chan error, clients)
	var streamMu sync.Mutex
	streamIDs := make([]string, 0, streams+1)
	send := func(base, path, body, idem string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+rig.key)
		req.Header.Set("Content-Type", "application/json")
		if idem != "" {
			req.Header.Set("Idempotency-Key", idem)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		if path == mediaPath {
			var task struct {
				ID string `json:"id"`
			}
			if resp.StatusCode != 202 || json.Unmarshal(b, &task) != nil || task.ID == "" {
				return fmt.Errorf("submit %d %.140s", resp.StatusCode, b)
			}
		} else if resp.StatusCode != 200 || !strings.Contains(string(b), "[DONE]") {
			return fmt.Errorf("stream %d %.140s", resp.StatusCode, b)
		} else {
			streamMu.Lock()
			streamIDs = append(streamIDs, resp.Header.Get("X-Request-Id"))
			streamMu.Unlock()
		}
		return nil
	}
	for range streams {
		wg.Go(func() { done <- send(url, "/v1/chat/completions", chat, "") })
	}
	for i := range submits {
		wg.Go(func() { done <- send(url, mediaPath, mediaBody, fmt.Sprintf("drain-%d", i)) })
	}
	requests := make([]string, sockets)
	for i := range sockets {
		wg.Go(func() {
			c, response, err := websocket.DefaultDialer.DialContext(ctx, wsURL(url, "/v1/realtime?model=gpt-realtime"), http.Header{"Authorization": {"Bearer " + rig.key}})
			if err == nil {
				defer c.Close()
				requests[i] = response.Header.Get("X-Request-Id")
				deadline, _ := ctx.Deadline()
				_ = c.SetReadDeadline(deadline)
				err = c.WriteJSON(map[string]any{"type": "response.create"})
				if err == nil {
					var b []byte
					_, b, err = c.ReadMessage()
					if err == nil && string(b) != rtDoneFixture {
						err = fmt.Errorf("wrong terminal length=%d", len(b))
					}
				}
			}
			done <- err
		})
	}
	for i := range clients {
		select {
		case <-reached:
		case err := <-done:
			t.Fatalf("early completion with %d pending: %v", i, err)
		case <-ctx.Done():
			t.Fatalf("only %d calls reached provider", i)
		}
	}
	probeStatus(t, rig.app, "/readyz", 200)
	remove()
	rig.app.srv.BeginDrain()
	rig.app.srv.BeginDrain()
	probeStatus(t, rig.app, "/readyz", 503)
	probeStatus(t, rig.app, "/healthz", 200)
	for _, p := range []string{mediaPath, "/v1/chat/completions", "/v1/realtime"} {
		w, _ := mediaReq(rig.app, "POST", p, rig.key, chat, nil)
		if w.Code != 503 || w.Header().Get("Retry-After") == "" {
			t.Fatalf("late %s status=%d", p, w.Code)
		}
	}
	unblock()
	for range clients {
		select {
		case err := <-done:
			var closed *websocket.CloseError
			if errors.As(err, &closed) && closed.Code == websocket.CloseInternalServerErr && closed.Text == "billing_unknown" {
				t.Fatal("in-flight realtime settlement was not confirmed")
			}
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("old calls did not drain")
		}
	}
	if dispatched.Load() != clients || created.Load() != submits {
		t.Fatalf("dispatched=%d created=%d", dispatched.Load(), created.Load())
	}
	mediaSQL(t, rig.peer, "UPDATE task_runs SET next_due=clock_timestamp()-interval '1 second'")
	if n := rig.app.srv.taskService.PollOnce(ctx); n != 0 {
		t.Fatalf("draining worker claimed %d tasks", n)
	}
	var rows []struct{ TaskID, UpstreamTaskID string }
	if err := rig.peer.Raw("SELECT task_id,upstream_task_id FROM tasks WHERE status='queued'").Scan(&rows).Error; err != nil || len(rows) != submits {
		t.Fatalf("missing accepted submissions %d %v", len(rows), err)
	}
	for _, r := range rows {
		if r.UpstreamTaskID == "" {
			t.Fatal("missing binding")
		}
		for range 2 {
			postMediaEvent(t, rig, r.TaskID, r.UpstreamTaskID, "failed")
		}
		assertTerminal(t, rig, r.TaskID, task.StatusFailed)
	}
	target := second.URL
	if proxy != nil {
		target = url
	}
	if err := send(target, "/v1/chat/completions", chat, ""); err != nil || dispatched.Load() != clients+1 {
		t.Fatalf("peer status %v, upstream count %d", err, dispatched.Load())
	}
	wg.Wait()
	checkDrainedRealtime(t, ctx, rig, requests)
	checkDrainedStreams(t, ctx, rig, streamIDs, streams+1)
}

// The 40 original streams and the request to the surviving peer may
// finish sending before their logging goroutines run. Reconcile each ID
// independently, including a separate debit when cost exceeds the hold.
func checkDrainedStreams(t *testing.T, ctx context.Context, rig *mediaRig, ids []string, want int) {
	t.Helper()
	seen := make(map[string]bool, want)
	for _, id := range ids {
		if id == "" || seen[id] {
			t.Fatal("missing or duplicate stream request ID")
		}
		seen[id] = true
	}
	if len(seen) != want {
		t.Fatalf("received %d stream IDs, want %d", len(seen), want)
	}

	const receipts = `WITH streams AS (
		SELECT request_id, org_id, status, status_code, cost_usd
		FROM logs WHERE org_id=? AND request_id IN ?
	)
	SELECT (SELECT count(*) FROM streams), count(*), count(DISTINCT s.request_id),
	       count(o.id)
	FROM streams s
	JOIN ledger_holds h ON h.idempotency_key='relay:'||s.request_id
	JOIN ledger_accounts a ON a.id=h.account_id AND a.org_id=s.org_id AND a.type='user_credit'
	JOIN ledger_journal j ON j.hold_id=h.id AND j.account_id=a.id AND j.kind='capture'
	LEFT JOIN ledger_journal o ON o.idempotency_key='overage:'||h.id
	WHERE s.status='success' AND s.status_code=200 AND s.cost_usd>0
	  AND h.status=1 AND h.ref_type='usage' AND h.ref_id='test-model'
	  AND h.captured_amount=least(h.amount,s.cost_usd)
	  AND j.idempotency_key='capture:'||h.id AND j.ref_type=h.ref_type AND j.ref_id=h.ref_id
	  AND j.delta=-h.captured_amount AND j.delta+coalesce(o.delta,0)=-s.cost_usd
	  AND (o.id IS NOT NULL)=(s.cost_usd>h.amount)
	  AND (o.id IS NULL OR (o.account_id=a.id AND o.kind='debit' AND o.delta<0
	       AND o.ref_type='usage_overage' AND o.ref_id=h.ref_id
	       AND o.balance_after=j.balance_after+o.delta))`
	for {
		var logs, rows, matched, extra int
		err := rig.peer.WithContext(ctx).Raw(receipts, rig.org, ids).
			Row().Scan(&logs, &rows, &matched, &extra)
		if err != nil {
			t.Fatal(err)
		}
		if logs >= want {
			if logs != want || rows != want || matched != want {
				t.Fatalf("stream receipts: logs=%d rows=%d matched=%d want=%d", logs, rows, matched, want)
			}
			t.Logf("stream drain: %d unique matched receipts including %d excess debits", matched, extra)
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("stream drain: pending logs=%d", want-logs)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// The final frame is sent after settlement. Logs and per-turn attempts
// flush independently. Check the peer's view for each actual upgrade ID,
// not just the sum, which would miss one duplicate and one absent charge.
func checkDrainedRealtime(t *testing.T, ctx context.Context, rig *mediaRig, ids []string) {
	t.Helper()
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			t.Fatal("missing or reused realtime upgrade request ID")
		}
		seen[id] = true
	}

	// One rtDoneFixture turn at the prices in setupRealtimeChannel.
	const receipts = `WITH sessions AS (
		SELECT request_id, org_id, status_code, finish_reason, cost_usd
		FROM logs WHERE modality='realtime' AND request_id IN ?
	), turns AS (
		SELECT * FROM invocation_attempts WHERE request_id IN ?
	), holds AS (
		SELECT h.*, a.org_id FROM ledger_holds h
		JOIN ledger_accounts a ON a.id=h.account_id
		WHERE h.ref_type='realtime' AND h.ref_id IN ? AND a.type='user_credit'
	), captures AS (
		SELECT * FROM ledger_journal WHERE kind='capture' AND ref_type='realtime' AND ref_id IN ?
	)
	SELECT (SELECT count(*) FROM sessions), (SELECT count(*) FROM turns),
	       (SELECT count(*) FROM holds), (SELECT count(*) FROM captures),
	       count(DISTINCT s.request_id)
	FROM sessions s
	JOIN turns t ON t.org_id=s.org_id AND t.request_id=s.request_id
	JOIN holds h ON h.org_id=s.org_id AND h.ref_id=s.request_id
	JOIN captures j ON j.account_id=h.account_id AND j.hold_id=h.id AND j.ref_id=s.request_id
	WHERE s.org_id=? AND s.status_code=200 AND s.finish_reason='completed' AND s.cost_usd=3.04
	  AND t.attempt=1 AND t.operation='turn' AND t.terminal='completed' AND t.delivery='delivered'
	  AND t.status_code=200 AND t.usage_present AND t.output_tokens=11000 AND t.released_us>0
	  AND h.idempotency_key='rt:'||s.request_id||':1' AND h.status=1
	  AND h.amount=s.cost_usd AND h.captured_amount=s.cost_usd
	  AND j.idempotency_key='capture:'||h.id::text AND j.delta=-s.cost_usd`
	n := len(ids)
	for {
		var sessions, turns, holds, captures, matched int
		err := rig.peer.WithContext(ctx).Raw(receipts, ids, ids, ids, ids, rig.org).
			Row().Scan(&sessions, &turns, &holds, &captures, &matched)
		if err != nil {
			t.Fatal(err)
		}
		if sessions == n && turns == n && holds == n && captures == n && matched == n {
			t.Logf("realtime drain: %d unique delivered turns with matching receipts", matched)
			return
		}
		if (sessions >= n && turns >= n) || holds != n || captures != n || ctx.Err() != nil {
			t.Fatalf("realtime drain: sessions=%d turns=%d holds=%d captures=%d matched=%d want=%d",
				sessions, turns, holds, captures, matched, n)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("realtime drain: pending session logs=%d turns=%d", n-sessions, n-turns)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestE09RoleWithoutKeyring(t *testing.T) {
	db := setupRelayDBForTB(t)
	for _, role := range []string{"gateway", "worker", "all", "admin"} {
		t.Run(role, func(t *testing.T) {
			engine, s := NewWithServer(db, Options{Role: role, AuthSecret: testSecret, AdminToken: []byte(testAdminToken)})
			app := &gin999{engine: engine, srv: s}
			probeStatus(t, app, "/healthz", 200)
			want := 503
			if role == "admin" {
				want = 200
			}
			probeStatus(t, app, "/readyz", want)
		})
	}
}

func TestE09NoResponsePollingAfterDrain(t *testing.T) {
	var posts, gets atomic.Int32
	f := setupBackground(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /responses":
			posts.Add(1)
			fmt.Fprint(w, backgroundQueued)
		case "GET /responses/resp_a":
			gets.Add(1)
			fmt.Fprint(w, protocolResponseOK)
		default:
			t.Errorf("unexpected operation %s %s", r.Method, r.URL.Path)
		}
	})
	f.submit(t, 200)
	f.execute(t, "UPDATE relay_response_jobs SET next_poll=0")
	f.a.srv.BeginDrain()
	if n, err := f.a.srv.relay.PollResponsesOnce(t.Context(), 10); n != 0 || err != nil || gets.Load() != 0 {
		t.Errorf("draining poll %d %v calls %d", n, err, gets.Load())
	}
	if n, err := f.b.srv.relay.PollResponsesOnce(t.Context(), 10); n != 1 || err != nil || posts.Load() != 1 || gets.Load() != 1 {
		t.Fatalf("peer recovery %d %v posts %d gets %d", n, err, posts.Load(), gets.Load())
	}
	f.check(t, "completed", true, false)
}
