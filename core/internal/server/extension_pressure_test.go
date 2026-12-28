//go:build relaypressure

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/relay"
)

func TestE02MixedFrameChecks(t *testing.T) {
	frame := func(index int, label, stop string) string {
		return fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"%s-%d\"},\"finish_reason\":%q}]}\n\n", label, index, stop)
	}
	a, b, end := frame(1, "own", ""), frame(2, "own", "stop"), "data: [DONE]\n\n"
	for i, sample := range []struct {
		data, verdict string
		prefix        int
	}{
		{a + b + end, "ok", 2},
		{a + a + end, "mixed", 1},
		{a + frame(2, "other", "stop") + end, "mixed", 1},
		{a + frame(2, "other", "stop"), "mixed", 1},
		{a + b, "incomplete", 2},
		{a + b + end + end, "termination", 2},
		{a + frame(2, "own", "") + end, "termination", 1},
		{frame(1, "own", "stop") + b + end, "termination", 0},
		{a + `data: {"error":{"code":"failed"}}` + "\n\n" + end, "invalid", 1},
		{a + b + strings.TrimSpace(end), "incomplete", 2},
	} {
		verdict, prefix := checkMixedStream([]byte(sample.data), "own", 2)
		if verdict != sample.verdict || prefix != sample.prefix {
			t.Fatalf("sample %d, verdict=%s valid prefix=%d", i, verdict, prefix)
		}
	}
}

func checkMixedStream(raw []byte, label string, n int) (string, int) {
	lines := bytes.Split(raw, []byte("\n\n"))
	// Only events terminated by a blank line are delivered. Check even the
	// available prefix of a failed stream for cross-tenant contamination.
	for i, s := range lines[:len(lines)-1] {
		if i == n {
			if string(s) == "data: [DONE]" && len(lines) == n+2 && len(lines[n+1]) == 0 {
				return "ok", i
			}
			return "termination", i
		}
		var frame struct {
			Choices []struct {
				Index  *int
				Delta  struct{ Content string }
				Finish string `json:"finish_reason"`
			}
			Error json.RawMessage
		}
		data, found := bytes.CutPrefix(s, []byte("data: "))
		if !found || json.Unmarshal(data, &frame) != nil || frame.Error != nil || len(frame.Choices) != 1 {
			return "invalid", i
		}
		ch := frame.Choices[0]
		if ch.Index == nil || *ch.Index != 0 || ch.Delta.Content != fmt.Sprintf("%s-%d", label, i+1) {
			return "mixed", i
		}
		if (i < n-1 && ch.Finish != "") || (i == n-1 && ch.Finish != "stop") {
			return "termination", i
		}
	}
	return "incomplete", len(lines) - 1
}

const mixedFrames = 500

type mixedRound struct {
	labels     [3]string
	requestIDs [3]string
	verified   [2]int
	sends      [3]atomic.Int32
	waiting    atomic.Int32
	overlap    atomic.Bool
	release    sync.Once
	reached    chan struct{}
	start      chan struct{}
}

func (r *mixedRound) unblock() {
	r.release.Do(func() { close(r.start) })
}

func (r *mixedRound) serve(w http.ResponseWriter, q *http.Request) {
	type turn struct{ Content string }
	var input struct{ Turns, Messages []turn }
	if q.Method != "POST" || json.NewDecoder(q.Body).Decode(&input) != nil {
		w.WriteHeader(400)
		return
	}
	if q.URL.Path == "/v1/chat/completions" && len(input.Messages) == 1 && input.Messages[0].Content == r.labels[2] {
		r.sends[2].Add(1)
		r.overlap.Store(r.waiting.Load() == 2)
		r.unblock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"native","object":"chat.completion","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`, r.labels[2])
		return
	}
	if q.URL.Path == "/v1/generate" && len(input.Turns) == 1 {
		for i, label := range r.labels[:2] {
			if input.Turns[0].Content != label {
				continue
			}
			if r.sends[i].Add(1) == 1 {
				r.waiting.Add(1)
				defer r.waiting.Add(-1)
				r.reached <- struct{}{}
			}
			select {
			case <-r.start:
			case <-q.Context().Done():
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for j := 1; j <= mixedFrames; j++ {
				stop := ""
				if j == mixedFrames {
					stop = "stop"
				}
				fmt.Fprintf(w, "data: {\"result\":{\"text\":%q,\"stop\":%q}}\n\n", label, stop)
				if j%25 == 0 {
					w.(http.Flusher).Flush()
				}
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
	}
	w.WriteHeader(422)
}

func (r *mixedRound) request(client *http.Client, base, key string, lane int) string {
	label, stream := r.labels[lane], lane != 2
	body := textInput()
	body["messages"] = []map[string]string{{"role": "user", "content": label}}
	if stream {
		body["stream"] = true
	} else {
		body["model"] = "test-model"
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, base+"/v1/chat/completions", bytes.NewReader(data))
	if err != nil {
		return "request"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := client.Do(req)
	if err != nil {
		return "transport"
	}
	defer res.Body.Close()
	r.requestIDs[lane] = res.Header.Get("X-Request-ID")
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != 200 {
		return fmt.Sprintf("http-%d", res.StatusCode)
	}
	if stream {
		if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			return "type"
		}
		verdict, verified := checkMixedStream(raw, label, mixedFrames)
		r.verified[lane] = verified
		if verdict == "ok" && err != nil {
			return "read"
		}
		return verdict
	}
	if err != nil || len(raw) >= 1<<20 {
		return "read"
	}
	var answer struct {
		Choices []struct {
			Message struct{ Content string }
			Finish  string `json:"finish_reason"`
		}
		Error json.RawMessage
	}
	if json.Unmarshal(raw, &answer) != nil || answer.Error != nil || len(answer.Choices) != 1 ||
		answer.Choices[0].Message.Content != label || answer.Choices[0].Finish != "stop" {
		return "native"
	}
	return "ok"
}

// Place both streaming requests at the mock upstream before letting them
// produce content. The native operation never waits at the upstream.
func (r *mixedRound) run(client *http.Client, base string, keys [2]string) ([3]string, bool) {
	var results [3]string
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() { results[i] = r.request(client, base, keys[i], i) })
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	paired := true
wait:
	for range 2 {
		select {
		case <-r.reached:
		case <-timer.C:
			paired = false
			break wait
		}
	}
	results[2] = r.request(client, base, keys[0], 2)
	r.unblock() // Also release the streams if the native operation failed before dispatch.
	wg.Wait()
	return results, paired && r.overlap.Load()
}

// A deterministic counterpart to the CPU pressure experiment. Both accounts
// share a target. An open breaker must suppress dispatch and release the hold
// even though these are otherwise valid, separately funded requests.
func TestE02TimeoutCircuit(t *testing.T) {
	var sent atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		piece := "complete"
		if sent.Add(1) <= 5 {
			piece = "runawayEvent"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"result\":{\"text\":\"prefix\",\"stop\":\"\"}}\n\n")
		fmt.Fprintf(w, "data: {\"result\":{\"text\":%q,\"stop\":\"stop\"}}\n\ndata: [DONE]\n\n", piece)
	}))
	defer up.Close()
	f := newPGWorkerGateway(t, up.URL)
	id := f.publish(t, f.pkg(t, "1.0.0", "js", extensionScript, true), "")
	f.switchVersion(t, id, "activate", 0, 200)
	other := *f
	key, org := seedUserWithCredit(t, f.srv, "mixed-breaker@example.com", "10")
	other.apiKey, other.org = key, uint64(org)
	other.switchVersion(t, id, "activate", 0, 200)
	input := textInput()
	input["stream"] = true
	rl, ch := f.srv.srv.relay, &relay.Channel{ID: f.channel}
	for i := 1; i <= 5; i++ {
		w := f.chat(t, "", input)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "prefix-1") || strings.Contains(w.Body.String(), "[DONE]") {
			t.Fatalf("expected interrupted stream %d status %d", i, w.Code)
		}
		state, err := rl.ReadCircuit(t.Context(), ch)
		if err != nil || state.Failures != i || state.Melted != (i == 5) {
			t.Fatalf("after %d local timeouts state=%+v err=%v", i, state, err)
		}
	}
	denied := make(map[string]uint64)
	for _, account := range []*extensionFixture{f, &other} {
		w := account.chat(t, "", input)
		if w.Code != 503 || sent.Load() != 5 {
			t.Fatalf("open breaker returned %d after %d dispatches", w.Code, sent.Load())
		}
		denied[w.Header().Get("X-Request-ID")] = account.org
	}
	state, err := rl.ReadCircuit(t.Context(), ch)
	if err != nil || !state.Melted || state.Failures != 5 || state.Remaining <= 0 || len(denied) != 2 {
		t.Fatalf("expected shared cooldown state=%+v err=%v", state, err)
	}
	if _, n, err := rl.ResetCircuit(t.Context(), ch, state.Revision); err != nil || n != 1 {
		t.Fatalf("reset in test database: %d %v", n, err)
	}
	w := other.chat(t, "", input)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "[DONE]") || sent.Load() != 6 {
		t.Fatalf("recovery status=%d sends=%d", w.Code, sent.Load())
	}
	rl.Rec.Close()
	var counts struct{ Logs, Captured, Released, TimedOut, Attempts int }
	if err := f.db.Raw(`SELECT count(*) AS logs,
		(SELECT count(*) FROM ledger_journal WHERE kind='capture') AS captured,
		(SELECT count(*) FROM ledger_holds WHERE status=2 AND captured_amount=0) AS released,
		(SELECT count(*) FROM invocation_attempts) AS attempts,
		count(*) FILTER (WHERE upstream_error_code='adapter_transform_timeout') AS timed_out
		FROM logs`).Scan(&counts).Error; err != nil {
		t.Fatal(err)
	}
	if counts.Logs != 8 || counts.TimedOut != 5 || counts.Attempts != 6 || counts.Captured != 6 || counts.Released != 2 {
		t.Fatalf("unexpected outcomes %+v", counts)
	}
	checkMixedReleases(t, f, denied)
}

// A release can explain why an offer lacks a capture, never why it should
// be counted as a successful stream. Join each rejection to its own account.
func checkMixedReleases(t *testing.T, f *extensionFixture, denied map[string]uint64) {
	t.Helper()
	var rows []struct {
		RequestID string
		OrgID     uint64
	}
	if err := f.db.Raw(`SELECT l.request_id,l.org_id FROM logs l
		JOIN ledger_holds h ON h.idempotency_key='relay:'||l.request_id
		JOIN ledger_accounts a ON a.id=h.account_id AND a.org_id=l.org_id
		WHERE l.status='no_channel' AND l.status_code=503 AND l.attempts=0
			AND l.channel_id=0 AND l.channel_config_id=0 AND l.provider=''
			AND coalesce(l.upstream_error_code,'')='' AND l.cost_usd=0
			AND h.ref_type='usage' AND h.ref_id=l.model AND h.status=2 AND h.captured_amount=0
			AND NOT EXISTS (SELECT 1 FROM invocation_attempts i WHERE i.request_id=l.request_id)
			AND NOT EXISTS (SELECT 1 FROM ledger_journal j WHERE j.hold_id=h.id AND j.kind='capture')
			AND NOT EXISTS (SELECT 1 FROM ledger_journal j WHERE j.idempotency_key='overage:'||h.id)`).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.RequestID == "" || row.OrgID == 0 || denied[row.RequestID] != row.OrgID {
			t.Fatal("unmatched release or incorrect account")
		}
		delete(denied, row.RequestID)
	}
	if len(denied) != 0 {
		t.Fatalf("rejections missing matching release: %d", len(denied))
	}
	t.Logf("verified undelivered releases=%d", len(rows))
}

func TestE02MixedGateway(t *testing.T) {
	if runtime.GOMAXPROCS(0) != 2 {
		t.Fatal("use GOMAXPROCS=2 for this experiment")
	}
	rounds := 3
	switch os.Getenv("LAIAI_E02_GATEWAY") {
	case "full":
		if strings.TrimSpace(os.Getenv("LAIAI_PG_TEST_DSN")) == "" {
			t.Fatal("full gateway trial requires a disposable PostgreSQL test database")
		}
		rounds = 1000
	case "", "smoke":
	default:
		t.Fatal("invalid trial mode")
	}
	var round atomic.Pointer[mixedRound]
	var total atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		total.Add(1)
		if r := round.Load(); r != nil {
			r.serve(w, req)
			return
		}
		w.WriteHeader(400)
	}))
	defer upstream.Close()
	f := newPGWorkerGateway(t, upstream.URL)
	srv, db := f.srv, f.db
	setupTwoChannels(t, srv, upstream.URL+"/v1", upstream.URL+"/v1")
	id := f.publish(t, f.pkg(t, "1.0.0", "js", extensionScript, true), "")
	f.switchVersion(t, id, "activate", 0, 200)
	other := *f
	key, org := seedUserWithCredit(t, srv, "mixed@example.com", "10")
	other.apiKey, other.org = key, uint64(org)
	other.switchVersion(t, id, "activate", 0, 200)
	if other.org == f.org || total.Load() != 0 {
		t.Fatal("invalid fixture")
	}
	gateway := httptest.NewServer(srv.engine)
	defer gateway.Close()
	client := gateway.Client()
	client.Timeout = 8 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer client.CloseIdleConnections()
	owners := make(map[string]uint64, 3*rounds)
	denied := make(map[string]uint64)
	var streams, native, paired, exact, verified int
	for i := 1; i <= rounds; i++ {
		r := &mixedRound{reached: make(chan struct{}, 2), start: make(chan struct{})}
		for k := range r.labels {
			r.labels[k] = fmt.Sprintf("r%dl%d", i, k)
		}
		round.Store(r)
		results, overlap := r.run(client, gateway.URL, [2]string{f.apiKey, other.apiKey})
		verified += r.verified[0] + r.verified[1]
		if overlap {
			paired++
		}
		for k, result := range results {
			org := f.org
			if k == 1 {
				org = other.org
			}
			owners[r.requestIDs[k]] = org
			if result == "ok" {
				if k == 2 {
					native++
				} else {
					streams++
				}
			}
			if r.sends[k].Load() == 1 {
				exact++
			} else if k < 2 && result == "http-503" && r.sends[k].Load() == 0 {
				denied[r.requestIDs[k]] = org
			}
			if result != "ok" || r.sends[k].Load() != 1 {
				t.Logf("round=%d lane=%d verdict=%s sends=%d", i, k, result, r.sends[k].Load())
			}
		}
		if i%100 == 0 {
			t.Logf("completed %d rounds", i)
		}
	}
	rl := srv.srv.relay
	rl.Rec.Close()
	m := rl.Metrics()
	var recorded []struct {
		RequestID string
		OrgID     uint64
	}
	if err := db.Table("logs").Select("request_id,org_id").Find(&recorded).Error; err != nil {
		t.Fatal(err)
	}
	for _, log := range recorded {
		if log.RequestID == "" || log.OrgID == 0 || owners[log.RequestID] != log.OrgID {
			t.Error("request ownership mismatch")
			break
		}
		delete(owners, log.RequestID)
	}
	if len(owners) != 0 {
		t.Errorf("unmatched client requests=%d", len(owners))
	}
	var n struct{ Holds, Active, Captures, Attempts, Logs, Successes, Mismatches int }
	if err := db.Raw(`SELECT
        (SELECT count(*) FROM ledger_holds) AS holds,
        (SELECT count(*) FROM ledger_holds WHERE status=0) AS active,
        (SELECT count(*) FROM ledger_journal WHERE kind='capture') AS captures,
        (SELECT count(*) FROM invocation_attempts) AS attempts,
        count(*) AS logs,
        count(*) FILTER (WHERE l.status='success' AND l.status_code=200) AS successes,
        count(*) FILTER (WHERE NOT EXISTS (
            SELECT 1 FROM ledger_holds h JOIN ledger_accounts a ON h.account_id=a.id
            JOIN ledger_journal c ON c.hold_id=h.id AND c.kind='capture' AND c.account_id=h.account_id
            LEFT JOIN ledger_journal o ON o.idempotency_key='overage:'||h.id AND o.account_id=h.account_id
                                      AND o.kind='debit' AND o.ref_type='usage_overage'
            JOIN invocation_attempts i ON i.request_id=l.request_id AND i.org_id=l.org_id
            WHERE h.idempotency_key='relay:'||l.request_id AND h.ref_type='usage'
              AND h.ref_id=l.model AND h.status=1 AND a.org_id=l.org_id
              AND -c.delta-coalesce(o.delta,0)=l.cost_usd AND i.status_code=200
        )) AS mismatches FROM logs l`).Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	drift, err := ledger.CheckDrift(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("rounds=%d paired=%d streams=%d complete_stream_frames=%d native=%d dispatches=%d exact=%d drift=%d counters=%+v", rounds, paired, streams, streams*mixedFrames, native, total.Load(), exact, len(drift), n)
	t.Logf("validated frames on partial streams=%d", verified-streams*mixedFrames)
	var problems struct{ Interrupted, Timeout, Partial, Failed, Invalid, Unavailable int }
	if err := db.Raw(`SELECT count(*) AS interrupted,
		count(*) FILTER (WHERE l.upstream_error_code='adapter_transform_timeout'
			AND a.terminal='timeout' AND a.error_family='timeout') AS timeout,
		count(*) FILTER (WHERE a.delivery='partial' AND a.committed) AS partial,
		count(*) FILTER (WHERE l.upstream_error_code='adapter_transform_failed') AS failed,
		count(*) FILTER (WHERE l.upstream_error_code='adapter_output_invalid') AS invalid,
		count(*) FILTER (WHERE l.upstream_error_code='adapter_worker_unavailable') AS unavailable
		FROM logs l LEFT JOIN invocation_attempts a ON l.request_id=a.request_id AND l.org_id=a.org_id
		WHERE l.status<>'success'`).Scan(&problems).Error; err != nil {
		t.Fatal(err)
	}
	t.Logf("interruption diagnostics=%+v", problems)
	checkMixedReleases(t, f, denied)
	want := 3 * rounds
	if paired != rounds || streams != 2*rounds || native != rounds || int(total.Load()) != want || exact != want || len(drift) != 0 ||
		n.Active != 0 || n.Holds != want || n.Captures != want || n.Attempts != want || n.Logs != want || n.Successes != want || n.Mismatches != 0 ||
		m["active"] != 0 || m["queued"] != 0 || m["dispatches_in_flight"] != int64(0) || m["attempt_drops"] != int64(0) || m["log_drops"] != int64(0) {
		t.Fatal("mixed delivery or settlement incomplete")
	}
}
