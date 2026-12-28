//go:build unix && g4restart

package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay/testdata/routing"
)

// Only the first dial goes through the slow resolver. Its Dial never opens a
// socket. A request may already be canceled while net/http still owns a dial.
func blockReplayDNS(t *testing.T, r *replayRig, client *http.Client) (started, finished <-chan struct{}, unblock func()) {
	t.Helper()
	enter, leave, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	begin := sync.OnceFunc(func() { close(enter) })
	end := sync.OnceFunc(func() { close(leave) })
	unblock = sync.OnceFunc(func() { close(release) })
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		begin()
		select {
		case <-release:
			return nil, errors.New("offline DNS fixture")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	primary := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		defer end()
		bounded, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		_, err := resolver.LookupNetIP(bounded, "ip4", "r14-fixture.invalid.")
		var dns *net.DNSError
		if !errors.As(err, &dns) {
			t.Errorf("expected local DNS failure, got %T", err)
			return nil, errors.New("unrecognized resolver result")
		}
		return nil, err
	}}
	t.Cleanup(primary.CloseIdleConnections)
	t.Cleanup(unblock)
	fallback := client.Transport
	client.Transport = mediaRoundTrip(func(req *http.Request) (*http.Response, error) {
		if r.byHost[req.URL.Host] != "A" {
			return fallback.RoundTrip(req)
		}
		r.trace.event("dispatch", "A")
		return primary.RoundTrip(req)
	})
	return enter, leave, unblock
}

func TestR14DelayedDNS(t *testing.T) {
	requireJourneyPG(t)
	t.Run("recover", testDNSFailover)
	for _, mode := range []string{"cancel-json", "cancel-stream", "stream-deadline"} {
		t.Run(mode, func(t *testing.T) { testDNSStopped(t, mode) })
	}
}

// Reuse D01's retry pool, delivery and dispatch checks, only replacing the
// first dial's immediate refusal with a delayed, pre-write resolution failure.
func testDNSFailover(t *testing.T) {
	ok := true
	rig := &replayRig{Input: routing.Input{
		Case:      routing.Case{Operation: "chat", A: "connect_refused", B: "complete", Calls: []string{"A", "B"}, Completed: &ok},
		Reference: "r14-dns-retry",
	}}
	app, key, _ := rig.configure(t)
	started, _, unblock := blockReplayDNS(t, rig, app.srv.relay.Client)
	defer unblock()
	go func() {
		select {
		case <-started:
			time.Sleep(150 * time.Millisecond)
			unblock()
		case <-t.Context().Done():
		}
	}()
	id, taskID := rig.call(t, app, key, "")
	rig.check(t, app, id, taskID)
	select {
	case <-started:
	default:
		t.Fatal("no DNS lookup")
	}
	var first invocation.Attempt
	if err := app.srv.db.Where("request_id=? AND attempt=1", id).Take(&first).Error; err != nil || first.ReleasedUs-first.DispatchUs < 150000 {
		t.Fatalf("lookup delay missing from first attempt: delta=%d err=%v", first.ReleasedUs-first.DispatchUs, err)
	}
	checkReplaySettlement(t, app, id, "50", "0.00004")
}

func waitReplayValue[T any](t *testing.T, signal <-chan T, stage string) T {
	t.Helper()
	select {
	case v := <-signal:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("timeout waiting for %s", stage)
	}
	var zero T
	return zero
}

func testDNSStopped(t *testing.T, mode string) {
	rig := &replayRig{Input: routing.Input{
		Case:      routing.Case{Operation: "chat", A: "complete", B: "complete"},
		Reference: "r14-dns-stop",
	}}
	app, key, _ := rig.configure(t)
	rl := app.srv.relay
	deadline := mode == "stream-deadline"
	const headerTimeout = 250 * time.Millisecond
	expected := 499
	if deadline {
		expected = http.StatusGatewayTimeout
		rl.ConfigureTimeouts(0, headerTimeout, 0)
	}
	started, finished, unblock := blockReplayDNS(t, rig, rl.Client)
	defer unblock()
	returned := make(chan string, 1)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		app.engine.ServeHTTP(w, req)
		returned <- w.Header().Get("X-Request-ID")
	}))
	t.Cleanup(gw.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req := replayChatRequest(t, ctx, gw.URL, key, rig.Reference, mode != "cancel-json")
	type outcome struct {
		code int
		err  error
	}
	result := make(chan outcome, 1)
	start := time.Now()
	go func() {
		resp, err := gw.Client().Do(req)
		got := outcome{err: err}
		if resp != nil {
			got.code = resp.StatusCode
			_ = resp.Body.Close()
		}
		result <- got
	}()
	select {
	case <-started:
	case got := <-result:
		t.Fatalf("early client response: %+v", got)
	case <-ctx.Done():
		t.Fatal("DNS did not start")
	}
	if !deadline {
		cancel()
	}
	got := waitReplayValue(t, result, "client")
	if deadline {
		if got.err != nil || got.code != expected || time.Since(start) < headerTimeout {
			t.Fatalf("expected %d on header timeout, got %+v", expected, got)
		}
	} else if !errors.Is(got.err, context.Canceled) {
		t.Fatalf("client result: %+v", got)
	}
	id := waitReplayValue(t, returned, "handler exit while DNS still blocked")
	if !strings.HasPrefix(id, "log_") {
		t.Fatal("missing gateway request id")
	}
	unblock()
	waitReplayValue(t, finished, "dial shutdown")
	rl.Rec.Close()
	inv := waitInvocation(t, app.srv.db, "request_id=?", id)
	var events []invocation.Attempt
	if err := app.srv.db.Where("request_id=?", id).Find(&events).Error; err != nil || len(events) != 1 || inv.StatusCode != expected || inv.Attempts != 1 {
		t.Fatalf("status=%d attempts=%d records=%d err=%v", inv.StatusCode, inv.Attempts, len(events), err)
	}
	v := events[0]
	if v.Effect != "not_sent" || v.RetryReason != "" || v.Committed || v.ReleasedUs < v.DispatchUs {
		t.Fatalf("unwritten dial effect=%s retry=%q committed=%v", v.Effect, v.RetryReason, v.Committed)
	}
	if deadline {
		if v.Terminal != "timeout" || v.ErrorFamily != "timeout" || v.CanceledUs != 0 {
			t.Fatalf("deadline terminal=%s error=%s cancel=%d elapsed=%d", v.Terminal, v.ErrorFamily, v.CanceledUs, v.ReleasedUs-v.DispatchUs)
		}
	} else if v.Delivery != "canceled" || v.ErrorFamily != "client" || v.CanceledUs <= 0 {
		t.Fatalf("client cancellation delivery=%s error=%s cancel=%d", v.Delivery, v.ErrorFamily, v.CanceledUs)
	}
	checkReplaySettlement(t, app, id, "50", "0")
	rig.trace.mu.Lock()
	defer rig.trace.mu.Unlock()
	if len(rig.trace.attempts) != 1 || rig.trace.attempts[0] != "A" || len(rig.trace.received) != 0 {
		t.Fatalf("expected one stopped dial and no upstream receipts, got %v / %v", rig.trace.attempts, rig.trace.received)
	}
	t.Logf("R14_DNS mode=%s status=%d family=%s dials=1 receipts=0", mode, inv.StatusCode, v.ErrorFamily)
}

func checkReplaySettlement(t *testing.T, app *gin999, id, funded, debit string) {
	t.Helper()
	rl := app.srv.relay
	m := rl.Metrics()
	if m["active"] != 0 || m["queued"] != 0 || m["dispatches_in_flight"] != int64(0) || m["attempt_drops"] != int64(0) || m["log_drops"] != int64(0) {
		t.Fatal("request did not drain cleanly")
	}
	terminal, entries := ledger.HoldCaptured, 1
	if debit == "0" {
		terminal, entries = ledger.HoldReleased, 0
	}
	var ok bool
	if err := app.srv.db.Raw(`SELECT
        h.status=? AND COALESCE(h.captured_amount,0)=?
        AND l.cost_usd=? AND a.posted_balance=?::numeric - ?::numeric
        AND (SELECT sum(used_amount) FROM api_keys WHERE org_id=a.org_id)=?
        AND (SELECT count(*) FROM ledger_journal WHERE hold_id=h.id)=?
        AND (SELECT COALESCE(sum(delta),0) FROM ledger_journal WHERE hold_id=h.id)=-?::numeric
        AND NOT EXISTS (SELECT 1 FROM ledger_holds WHERE status=?)
        AND NOT EXISTS (SELECT 1 FROM ledger_accounts WHERE held_amount<>0)
        FROM ledger_holds h
        JOIN ledger_accounts a ON a.id=h.account_id
        JOIN logs l ON h.idempotency_key='relay:'||l.request_id
        WHERE l.request_id=?`, terminal, debit, debit, funded, debit, debit, entries, debit, ledger.HoldActive, id).Scan(&ok).Error; err != nil || !ok {
		t.Fatalf("expected debit=%s status=%d across account, journal, key, hold and log: %v", debit, terminal, err)
	}
	t.Logf("R14_SETTLED status=%d debit=%s journal=%d held=0", terminal, debit, entries)
}
