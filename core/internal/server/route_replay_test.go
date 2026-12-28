package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/relay/testdata/routing"
	"github.com/laiai/laiai-next/core/internal/task"
	"github.com/laiai/laiai-next/core/internal/testredis"
)

// Sequence numbers, not scheduling delays or global request counts, control
// injection. A dial attempt, a received request and a delivered frame are
// three different observations.
type replayTrace struct {
	mu                     sync.Mutex
	step, active, peak     int
	first, final, contents int
	canceledUs             int64
	attempts, received     []string
}

func (tr *replayTrace) event(kind, target string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.step++
	switch kind {
	case "dispatch":
		tr.attempts = append(tr.attempts, target)
	case "receive":
		tr.received = append(tr.received, target)
		tr.active++
		tr.peak = max(tr.peak, tr.active)
	case "release":
		tr.active--
	case "content":
		tr.contents++
		if tr.first == 0 {
			tr.first = tr.step
		}
	case "terminal":
		tr.final = tr.step
	}
}

type replayRig struct {
	routing.Input
	trace    replayTrace
	up       map[string]*httptest.Server
	byHost   map[string]string
	channels map[uint64]string
}

func (r *replayRig) upstream(t *testing.T, target string) http.HandlerFunc {
	return func(w http.ResponseWriter, q *http.Request) {
		body, err := io.ReadAll(q.Body)
		if err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Bind != "" && bytes.Contains(body, []byte(`"store":true`)) && !bytes.Contains(body, []byte(r.Reference)) {
			if target != r.Bind {
				t.Errorf("bound to %s, want %s", target, r.Bind)
			}
			fmt.Fprint(w, protocolResponseOK)
			return
		}
		r.trace.event("receive", target)
		defer r.trace.event("release", target)
		if q.Method != "POST" || !bytes.Contains(body, []byte(r.Reference)) {
			t.Errorf("%s received a different logical request", target)
		}
		if q.Header.Get("Authorization") != "Bearer sk-upstream-secret" {
			t.Error("unexpected upstream identity")
		}
		switch r.Fault(target) {
		case "504":
			w.WriteHeader(504)
			fmt.Fprint(w, `{"error":{"message":"timeout","code":"504"}}`)
		case "delta_then_eof":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": keep-alive\n\n")
			fmt.Fprintf(w, "data: {\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q}}]}\n\n", r.Reference)
			w.(http.Flusher).Flush()
		case "accepted_then_disconnect":
			c, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = c.Close()
		case "complete", "complete_usage_zero":
			n := 1
			if r.Fault(target) == "complete_usage_zero" {
				n = 0
			}
			fmt.Fprintf(w, `{"id":"out","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`, r.Reference, n, n, 2*n)
		default:
			t.Errorf("request reached unavailable target %s", target)
			w.WriteHeader(500)
		}
	}
}

// Fail the actual DialContext before any write. A closed ephemeral port
// could be reused by a different process between setup and the request.
func (r *replayRig) traceTransport(t *testing.T, client *http.Client) {
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		target, ok := r.byHost[addr]
		if !ok {
			return nil, errors.New("non-fixture upstream")
		}
		if r.Fault(target) == "connect_refused" {
			return nil, syscall.ECONNREFUSED
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	client.Transport = mediaRoundTrip(func(q *http.Request) (*http.Response, error) {
		target, ok := r.byHost[q.URL.Host]
		if !ok || q.URL.Scheme != "http" {
			t.Error("unexpected dispatch destination")
			return nil, errors.New("non-fixture upstream")
		}
		r.trace.event("dispatch", target)
		return transport.RoundTrip(q)
	})
}

func (r *replayRig) configure(t *testing.T) (*gin999, string, string) {
	t.Helper()
	r.up = map[string]*httptest.Server{}
	r.byHost = map[string]string{}
	r.channels = map[uint64]string{}
	for _, target := range []string{"A", "B", "C", "D"} {
		s := httptest.NewServer(r.upstream(t, target))
		t.Cleanup(s.Close)
		r.up[target] = s
		r.byHost[s.Listener.Addr().String()] = target
	}
	var app *gin999
	var key, parent string
	var org float64
	provider, model := "openai", "test-model"
	if r.Operation == "video_create" {
		provider, model = "volcengine", "seedance-test"
		rig := newMediaRig(t, r.up["A"].URL, 20)
		app, key = rig.app, rig.key
		mediaSQL(t, rig.db, "UPDATE channels SET priority=40 WHERE base_url=?", r.up["A"].URL)
	} else {
		db := openIsolatedPGTestDB(t)
		if _, err := migrate.Up(db, os.DirFS("../../../migrations")); err != nil {
			t.Fatal(err)
		}
		mediaSQL(t, db, `INSERT INTO ext_settings(name,value) VALUES('email_verification_enabled','false') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
		app = mediaServer(t, db, "all")
		key, org = seedUserWithCredit(t, app, "replay@example.com", "50")
		addPrice(t, app, model)
		if r.Operation == "responses" {
			provider = "openai-responses"
		}
	}
	for n, target := range []string{"A", "B", "C", "D"} {
		ep := r.up[target].URL
		if n != 0 || r.Operation != "video_create" {
			w, _ := app.doAdmin(t, "POST", "/api/admin/channels", map[string]any{
				"name": "replay-" + target, "provider": provider, "base_url": ep, "api_key": "sk-upstream-secret", "models": []string{model}, "priority": 40 - 10*n,
			})
			if w.Code != 201 {
				t.Fatalf("channel %s status=%d", target, w.Code)
			}
		}
		if r.Operation == "responses" {
			testProfile(t, app, ep, storedProfile(org))
		}
		var ch relay.Channel
		if err := app.srv.db.Where("base_url=?", ep).First(&ch).Error; err != nil {
			t.Fatal(err)
		}
		r.channels[ch.ID] = target
	}
	rl := app.srv.relay
	cli := testredis.Start(t)
	rl.UseRedisRateLimiter(cli)
	rl.SubscribeInvalidations(cli)
	t.Cleanup(rl.StopInvalidations)
	rl.ConfigureCapacity(admission.Policy{Total: 1, Target: 1, Shared: true}, cli)
	if r.Bind != "" {
		parent = makeStoredResponse(t, app, key)
		var ch relay.Channel
		if err := app.srv.db.Where("base_url=?", r.up[r.Bind].URL).First(&ch).Error; err != nil {
			t.Fatal(err)
		}
		for range 5 {
			p, _, err := rl.AdmitTarget(t.Context(), &ch)
			if err != nil || p == nil {
				t.Fatalf("cannot prepare circuit: %v", err)
			}
			p.Finish(relay.CircuitFailure)
		}
		if state, err := rl.ReadCircuit(t.Context(), &ch); err != nil || !state.Melted || state.Remaining < 1 {
			t.Fatal("binding target not in cooldown")
		}
	}
	if r.A == "connect_refused" {
		// Only B has a retry token. The original attempt credits A by 1/10.
		// Catch charging the failed source or refilling on a retry.
		for name, s := range r.up {
			u, err := url.Parse(s.URL)
			if err != nil {
				t.Fatal(err)
			}
			hash := sha256.Sum256([]byte(u.Hostname() + "|" + u.Port()))
			k := fmt.Sprintf("laiai:retry:v1:%x", hash[:12])
			initial, want := 0, 0
			if name == "B" {
				initial = 10
			}
			if name == "A" {
				want = 1
			}
			if err := cli.HSet(t.Context(), k, "u", initial).Err(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				n, err := cli.HGet(context.Background(), k, "u").Int()
				if err != nil || n != want {
					t.Errorf("pool %s balance=%d tenths, want %d, err=%v", name, n, want, err)
				}
			})
		}
	}
	t.Cleanup(func() {
		leases, err := cli.Keys(context.Background(), "laiai:{dispatch}:v1:*").Result()
		if err != nil || len(leases) != 0 {
			t.Errorf("dispatch lease leak count=%d err=%v", len(leases), err)
		}
	})
	r.traceTransport(t, rl.Client)
	r.traceTransport(t, app.srv.taskService.Client)
	return app, key, parent
}

func (r *replayRig) call(t *testing.T, app *gin999, key, parent string) (string, string) {
	t.Helper()
	path, code := "/v1/chat/completions", 200
	payload := map[string]any{"model": "test-model", "messages": []map[string]string{{"role": "user", "content": r.Reference}}, "stream": r.A == "delta_then_eof"}
	switch r.Operation {
	case "chat":
		if r.A == "504" {
			code = 504
		}
	case "video_create":
		path, code = mediaPath, 202
		payload = map[string]any{"model": "seedance-test", "content": []map[string]string{{"type": "text", "text": r.Reference}}}
	case "responses":
		path, code = "/v1/responses", 503
		payload = map[string]any{"model": "test-model", "input": r.Reference, "previous_response_id": parent}
	default:
		t.Fatal("unsupported replay operation")
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(app.engine)
	defer gw.Close()
	req, err := http.NewRequestWithContext(t.Context(), "POST", gw.URL+path, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	if r.Operation == "video_create" {
		req.Header.Set("Idempotency-Key", r.Reference)
	}
	req.GetBody = nil
	client := gw.Client()
	client.Timeout = 10 * time.Second
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	id := res.Header.Get("X-Request-ID")
	if res.StatusCode != code || id == "" {
		t.Fatalf("HTTP %d want %d, request ID present=%t", res.StatusCode, code, id != "")
	}
	if r.A == "delta_then_eof" {
		if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatal("missing stream")
		}
		scanner := bufio.NewScanner(res.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				r.trace.event("terminal", "")
				continue
			}
			var d struct {
				Choices []struct {
					Delta  struct{ Content string }
					Finish string `json:"finish_reason"`
				}
			}
			if err := json.Unmarshal([]byte(data), &d); err != nil {
				t.Fatal(err)
			}
			for _, c := range d.Choices {
				if c.Delta.Content != "" && c.Delta.Content != r.Reference {
					t.Error("foreign content in stream")
				}
				if c.Delta.Content == r.Reference {
					r.trace.event("content", "")
				}
				if c.Finish == "stop" {
					r.trace.event("terminal", "")
				}
			}
		}
		if err := scanner.Err(); err != nil {
			t.Fatal(err)
		}
		return id, ""
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		ID, Status, Phase string
		Error             json.RawMessage
		Choices           []struct {
			Message struct{ Content string }
			Finish  string `json:"finish_reason"`
		}
		Usage map[string]*int
	}
	if err = json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	switch code {
	case 200:
		if len(result.Choices) != 1 || result.Choices[0].Message.Content != r.Reference || result.Choices[0].Finish != "stop" || result.Error != nil {
			t.Fatal("wrong JSON terminal")
		}
		if r.UsagePresent {
			for _, k := range []string{"prompt_tokens", "completion_tokens", "total_tokens"} {
				if v, ok := result.Usage[k]; !ok || v == nil || *v != 0 {
					t.Errorf("missing explicit zero for %s", k)
				}
			}
		}
		r.trace.event("content", "")
		r.trace.event("terminal", "")
	case 202:
		if result.ID == "" || result.Phase != "confirming" || result.Status == task.StatusFailed || result.Status == task.StatusSucceeded {
			t.Fatalf("ambiguous create status=%s phase=%s", result.Status, result.Phase)
		}
	default:
		if len(result.Error) == 0 || len(result.Choices) != 0 || result.Status == "completed" {
			t.Fatal("invalid rejection envelope")
		}
	}
	return id, result.ID
}

func (r *replayRig) check(t *testing.T, app *gin999, id, taskID string) {
	t.Helper()
	for _, s := range r.up {
		s.Close()
	}
	rl, db := app.srv.relay, app.srv.db
	rl.Rec.Close()
	metrics := rl.Metrics()
	if metrics["active"] != 0 || metrics["queued"] != 0 || metrics["dispatches_in_flight"] != int64(0) || metrics["attempt_drops"] != int64(0) || metrics["log_drops"] != int64(0) {
		t.Error("gateway did not drain cleanly")
	}
	var events []invocation.Attempt
	if err := db.Where("request_id=?", id).Order("attempt,event_seq").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if r.Operation == "video_create" {
		var row struct {
			Phase, Confirmation, Status string
			ChannelID                   uint64
			N                           int
		}
		result := db.Raw(`SELECT r.phase, s.confirmation, s.channel_id, t.status,
			(SELECT count(*) FROM task_events WHERE task_id=t.task_id AND kind='terminal') AS n
			FROM tasks t JOIN task_runs r USING(task_id) JOIN task_steps s USING(task_id)
			WHERE t.task_id=? AND s.dispatch_id<>''`, taskID).Scan(&row)
		if result.Error != nil || result.RowsAffected != 1 || r.channels[row.ChannelID] != "A" ||
			row.Phase != "confirming" || row.Confirmation != "unknown" || row.N != 0 ||
			row.Status == task.StatusSucceeded || row.Status == task.StatusFailed {
			t.Fatalf("lost uncertain submission: %+v rows=%d err=%v", row, result.RowsAffected, result.Error)
		}
	} else {
		if len(events) != len(r.Calls) {
			t.Fatalf("attempt records=%d, want %d", len(events), len(r.Calls))
		}
		for i, a := range events {
			if a.Attempt != i+1 || r.channels[a.ChannelID] != r.Calls[i] || a.DispatchUs <= 0 || a.ReleasedUs < a.DispatchUs || (a.Committed && i < len(events)-1) {
				t.Errorf("invalid dispatch attempt %d/%s", i+1, r.channels[a.ChannelID])
			}
			if a.CanceledUs != 0 {
				r.trace.canceledUs = a.CanceledUs
			}
		}
		if len(events) == 0 {
			var count int64
			if err := db.Model(&invocation.Invocation{}).Where("request_id=? AND status='success'", id).Count(&count).Error; err != nil || count != 0 {
				t.Errorf("false success at open circuit count=%d err=%v", count, err)
			}
		} else {
			inv := waitInvocation(t, db, "request_id=?", id)
			last := events[len(events)-1]
			if inv.Attempts != len(events) || (inv.Status == "success") != *r.Completed || (last.Terminal == "completed") != *r.Completed {
				t.Errorf("invocation status=%s attempts=%d terminal=%s", inv.Status, inv.Attempts, last.Terminal)
			}
			if *r.Completed && (last.Delivery != "delivered" || !last.Committed || last.FirstContentUs <= 0) {
				t.Errorf("unconfirmed delivery: %s", last.Delivery)
			}
			if r.UsagePresent && (!last.UsagePresent || last.OutputTokens != 0) {
				t.Error("usage zero lost in attempt record")
			}
			switch r.A {
			case "connect_refused":
				if events[0].Effect != "not_sent" || events[0].RetryReason != "connect" {
					t.Error("dial failure classified as accepted")
				}
			case "delta_then_eof":
				if last.Terminal != "truncated" || last.Delivery != "partial" || last.FirstContentUs <= 0 || !last.Committed {
					t.Errorf("truncation terminal=%s delivery=%s", last.Terminal, last.Delivery)
				}
			case "504":
				if last.Effect != "unknown" || last.Terminal != "timeout" {
					t.Error("ambiguous 504 not recorded")
				}
			}
		}
	}
	tr := &r.trace
	tr.mu.Lock()
	defer tr.mu.Unlock()
	t.Logf("attempts=%v received=%v first_tick=%d final_tick=%d cancel_us=%d peak=%d remaining=%d", tr.attempts, tr.received, tr.first, tr.final, tr.canceledUs, tr.peak, tr.active)
	received := r.Calls
	if r.A == "connect_refused" {
		received = received[1:]
	}
	if !slices.Equal(tr.attempts, r.Calls) || !slices.Equal(tr.received, received) || tr.active != 0 || tr.peak != min(len(received), 1) {
		t.Errorf("expected dispatches=%v receipts=%v, no remaining leases", r.Calls, received)
	}
	if (tr.first != 0) != (*r.Completed || r.A == "delta_then_eof") || (tr.final != 0) != *r.Completed || tr.canceledUs != 0 || tr.contents > 1 {
		t.Error("delivery disagrees with replay contract")
	}
}

func TestR14ReplayMatrix(t *testing.T) {
	matrix, err := routing.Matrix()
	if err != nil || len(matrix) != 30 {
		t.Fatalf("matrix size=%d error=%v", len(matrix), err)
	}
	for _, input := range matrix {
		t.Run(fmt.Sprintf("seed-%d/%s", input.Seed, input.ID), func(t *testing.T) {
			run := &replayRig{Input: input}
			app, key, parent := run.configure(t)
			requestID, taskID := run.call(t, app, key, parent)
			run.check(t, app, requestID, taskID)
		})
	}
}
