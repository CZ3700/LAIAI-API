package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/ledger"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/shopspring/decimal"
)

// Two logical channels at one upstream origin must share one retry budget,
// including requests entering through the other gateway. Count physical POSTs
// at the provider independently of the gateway's attempt and payment records.
func TestR14SharedOriginRecovery(t *testing.T) {
	const endpoint = "/v1/chat/completions"
	var mu sync.Mutex
	calls := map[string]int{}
	sent, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		var body struct{ Messages []struct{ Content string } }
		if q.Method != "POST" || q.URL.Path != endpoint || json.NewDecoder(q.Body).Decode(&body) != nil || len(body.Messages) != 1 {
			t.Errorf("unexpected request method=%s path=%s messages=%d", q.Method, q.URL.Path, len(body.Messages))
			w.WriteHeader(400)
			return
		}
		ref := body.Messages[0].Content
		mu.Lock()
		calls[ref]++
		n := calls[ref]
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if ref == "occupied" && n == 1 {
			close(sent)
			<-release
		}
		if strings.HasPrefix(ref, "fault-") && n == 1 {
			w.WriteHeader(503)
			fmt.Fprint(w, `{"error":{"code":"overloaded","message":"fixture capacity"}}`)
			return
		}
		fmt.Fprintf(w, `{"id":"cmpl-%s","model":"test-model","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`, ref)
	}))
	defer up.Close()
	defer unblock()
	f := newMediaRig(t, up.URL, 500)
	setupTwoChannels(t, f.app, up.URL+"/v1", up.URL+"/v1")
	client := testredis.Start(t)
	nodes := []*gin999{f.app, f.other}
	for _, node := range nodes {
		r := node.srv.relay
		r.UseRedisRateLimiter(client)
		r.SubscribeInvalidations(client)
		t.Cleanup(r.StopInvalidations)
		r.ConfigureCapacity(admission.Policy{Total: 1, Shared: true}, client)
	}
	post := func(node int, ref string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"model":"test-model","max_tokens":100,"messages":[{"role":"user","content":%q}]}`, ref)
		w, _ := mediaReq(nodes[node], "POST", endpoint, f.key, body, nil)
		return w
	}
	delivered, dispatches := 0, 0
	seen := make(map[string]bool)
	check := func(ref string, w *httptest.ResponseRecorder, code, writes int) {
		t.Helper()
		id := w.Header().Get("X-Request-ID")
		if id == "" || seen[id] {
			t.Fatalf("missing or repeated request identity for %s", ref)
		}
		seen[id] = true
		mu.Lock()
		count := calls[ref]
		mu.Unlock()
		if count != writes || w.Code != code {
			t.Fatalf("ref=%s received=%d status=%d want %d/%d", ref, count, w.Code, writes, code)
		}
		dispatches += count
		var body struct {
			ID      string
			Error   *struct{ Message string }
			Choices []struct {
				Message struct{ Role, Content string }
				Finish  string `json:"finish_reason"`
			}
		}
		if json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("non-JSON response for %s", ref)
		}
		terminal := ledger.HoldReleased
		if code == 200 {
			if body.ID != "cmpl-"+ref || body.Error != nil || len(body.Choices) != 1 ||
				body.Choices[0].Message.Role != "assistant" || body.Choices[0].Message.Content != "done" || body.Choices[0].Finish != "stop" {
				t.Fatalf("wrong delivery for %s", ref)
			}
			terminal = ledger.HoldCaptured
			delivered++
		} else if body.Error == nil || body.Error.Message == "" || body.ID != "" || len(body.Choices) > 0 {
			t.Fatalf("unexplained rejection for %s", ref)
		}
		if writes > 0 {
			// The only other request in flight is the deliberately blocked one
			// during overflow. For each completed dispatch this is a serial prefix.
			var matches bool
			if err := f.peer.Raw(`SELECT
				(SELECT SUM(used_amount) FROM api_keys WHERE org_id=?)=? AND
				(SELECT count(*) FROM ledger_holds WHERE idempotency_key='relay:'||? AND status=?)=1`,
				f.org, decimal.New(int64(delivered)*5, -3), id, terminal).Scan(&matches).Error; err != nil || !matches {
				t.Fatalf("after %s delivered=%d quota or terminal reservation mismatch: %v", ref, delivered, err)
			}
		}
	}
	for i := range 10 {
		ref := fmt.Sprintf("healthy-%d", i)
		check(ref, post(i%2, ref), 200, 1)
	}
	// Integer tenths. A full bucket cannot accumulate credit beyond ten
	// retries. An alternating success prevents circuit state hiding exhaustion.
	units, retries := 100, 0
	for i := range 80 {
		ref := fmt.Sprintf("ok-%d", i)
		code, writes := 200, 1
		units = min(100, units+1)
		if i%2 == 0 {
			ref = fmt.Sprintf("fault-%d", i)
			if units >= 10 {
				units -= 10
				writes++
				retries++
			} else {
				code = 503
			}
		}
		check(ref, post(i/2%2, ref), code, writes)
	}
	keys, err := client.Keys(t.Context(), "laiai:retry:v1:*").Result()
	if err != nil || len(keys) != 1 {
		t.Fatalf("pool count=%d err=%v", len(keys), err)
	}
	left, err := client.HGet(t.Context(), keys[0], "u").Int()
	if err != nil || left != units || retries > 10+80/10 {
		t.Fatalf("remaining=%d want=%d retries=%d err=%v", left, units, retries, err)
	}
	// Occupy the last shared slot. The other node must reject before any
	// dispatch. Its next request must work after the first request completes.
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- post(0, "occupied") }()
	select {
	case <-sent:
	case w := <-done:
		t.Fatalf("blocked request returned early: %d", w.Code)
	case <-time.After(5 * time.Second):
		t.Fatal("no occupied slot")
	}
	check("overflow", post(1, "overflow"), 429, 0)
	unblock()
	select {
	case w := <-done:
		check("occupied", w, 200, 1)
	case <-time.After(5 * time.Second):
		t.Fatal("stuck after release")
	}
	check("recovered", post(1, "recovered"), 200, 1)
	for _, node := range nodes {
		node.srv.relay.Rec.Close()
	}
	mu.Lock()
	physical := 0
	for _, n := range calls {
		physical += n
	}
	mu.Unlock()
	if physical != dispatches {
		t.Fatalf("unattributed transmissions: upstream=%d accounted=%d", physical, dispatches)
	}
	var totals struct {
		Captures, Active, Attempts, Overage, Mismatch, Successes int
		Cost, KeyCost                                            decimal.Decimal
	}
	// The fixture's reported usage exceeds its reservation. The excess debit
	// has a distinct journal row, but belongs to the same delivered request.
	if err := f.db.Raw(`SELECT
   (SELECT count(*) FROM ledger_holds WHERE status=0) AS active,
   (SELECT count(*) FROM invocation_attempts) AS attempts,
   (SELECT count(*) FROM logs WHERE status='success') AS successes,
   (SELECT sum(used_amount) FROM api_keys WHERE org_id=?) AS key_cost,
   count(*) AS captures, count(o.id) AS overage,
   count(*) FILTER (WHERE c.delta + COALESCE(o.delta,0) <> -0.005 OR
     NOT EXISTS(SELECT 1 FROM logs l JOIN ledger_holds h ON h.idempotency_key='relay:'||l.request_id
                WHERE h.id=c.hold_id AND l.status='success' AND l.cost_usd=0.005 AND l.status_code=200)) AS mismatch,
   -SUM(c.delta + COALESCE(o.delta,0)) AS cost
   FROM ledger_journal c LEFT JOIN ledger_journal o ON
     o.idempotency_key='overage:'||c.hold_id AND o.account_id=c.account_id
     AND o.kind='debit' AND o.ref_type='usage_overage'
   WHERE c.kind='capture'`, f.org).Scan(&totals).Error; err != nil {
		t.Fatal(err)
	}
	if totals.Active != 0 || totals.Captures != delivered || totals.Successes != delivered || totals.Attempts != dispatches ||
		totals.Mismatch != 0 || totals.Overage != delivered || !totals.KeyCost.Equal(totals.Cost) || !totals.Cost.Equal(decimal.New(int64(delivered)*5, -3)) {
		t.Fatalf("records=%+v delivered=%d dispatched=%d", totals, delivered, dispatches)
	}
	if d, err := ledger.CheckDrift(f.peer); err != nil || len(d) != 0 {
		t.Fatalf("drifts=%d err=%v", len(d), err)
	}
	t.Logf("healthy=10 fault_window=80 retries=%d budget_remaining_tenths=%d overflow=429 recovered=200 delivered=%d dispatches=%d captures=%d active=%d cost=%s", retries, units, delivered, dispatches, totals.Captures, totals.Active, totals.Cost)
}
