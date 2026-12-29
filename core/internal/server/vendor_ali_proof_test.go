package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Exactly one declared exchange may be in flight. Missing sends, wrong
// destinations, stray worker polls and repeated submissions all fail the run.
type aliExchange struct {
	target, body, reply string
	status              int
	mediaType           string
}

type aliOrigin struct {
	t                     *testing.T
	next                  atomic.Pointer[aliExchange]
	submits, polls, reads atomic.Int32
}

func (o *aliOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	x := o.next.Swap(nil)
	if x == nil || r.URL.RequestURI() != x.target {
		o.t.Error("unexpected upstream request")
		w.WriteHeader(500)
		return
	}
	method, token, async, typ := "GET", "Bearer sk-upstream-secret", "", "application/json"
	switch {
	case x.body != "":
		method, async = "POST", "enable"
		o.submits.Add(1)
	case x.mediaType != "":
		token, typ = "", x.mediaType
		o.reads.Add(1)
	default:
		o.polls.Add(1)
	}
	if r.Method != method || r.Header.Get("Authorization") != token || r.Header.Get("X-DashScope-Async") != async ||
		r.Header.Get("X-DashScope-DataInspection") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Api-Key") != "" {
		o.t.Error("unexpected upstream method, authority or async headers")
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil || !aliWireMatch(string(raw), x.body) {
		o.t.Error("unexpected upstream fields or number precision loss")
	}
	w.Header().Set("Content-Type", typ)
	w.WriteHeader(x.status)
	fmt.Fprint(w, x.reply)
}

func aliWireMatch(raw, expected string) bool {
	if expected == "" {
		return raw == ""
	}
	decode := func(body string) map[string]any {
		dec := json.NewDecoder(strings.NewReader(body))
		dec.UseNumber()
		var obj map[string]any
		if !json.Valid([]byte(body)) || dec.Decode(&obj) != nil {
			return nil
		}
		return obj
	}
	got := decode(raw)
	return got != nil && reflect.DeepEqual(got, decode(expected))
}

type aliProof struct {
	*mediaRig
	origin                                      *aliOrigin
	client                                      *http.Client
	base, upstream, alternate, foreign, limited string
}

type aliEffects struct {
	Submits  int `json:"submits"`
	Polls    int `json:"polls"`
	Reads    int `json:"reads"`
	Captured int `json:"captured"`
	Released int `json:"released"`
}

type aliSample struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Case   string `json:"case"`
	HTTP   int    `json:"http"`
	Result string `json:"result"`
	aliEffects
}

// At sample boundaries all created tasks must have settled. Count even
// short-lived holds so that create-then-refund cannot pass a no-send case.
func (m *aliProof) effects(t *testing.T) aliEffects {
	t.Helper()
	var v struct{ Tasks, Holds, Captured, Released, Charges int }
	if err := m.peer.Raw(`SELECT (SELECT count(*) FROM tasks) tasks, count(*) holds,
        count(*) FILTER(WHERE status=1 AND captured_amount>0) captured,
        count(*) FILTER(WHERE status=2 AND coalesce(captured_amount,0)=0) released,
        (SELECT count(*) FROM ledger_journal WHERE kind='capture') charges
        FROM ledger_holds`).Scan(&v).Error; err != nil || v.Tasks != v.Holds ||
		v.Holds != v.Captured+v.Released || v.Captured != v.Charges {
		t.Fatalf("unsettled or duplicate effects %+v err=%v", v, err)
	}
	assertAliAccount(t, m.mediaRig)
	return aliEffects{int(m.origin.submits.Load()), int(m.origin.polls.Load()), int(m.origin.reads.Load()), v.Captured, v.Released}
}

func (a aliEffects) since(b aliEffects) aliEffects {
	return aliEffects{a.Submits - b.Submits, a.Polls - b.Polls, a.Reads - b.Reads, a.Captured - b.Captured, a.Released - b.Released}
}

func (m *aliProof) sample(t *testing.T, row aliSample, run func()) {
	t.Helper()
	before := m.effects(t)
	run()
	delta := m.effects(t).since(before)
	if row.aliEffects != delta || m.origin.next.Load() != nil {
		t.Fatalf("%s %s effects %+v want %+v", row.Path, row.Case, delta, row.aliEffects)
	}
	row.aliEffects = delta
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ALIBABA %s", raw)
}

func (m *aliProof) request(t *testing.T, path, key, body, idem string, want int) []byte {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(t.Context(), method, m.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-DashScope-DataInspection", "client")
		if strings.HasSuffix(path, aliMulti) {
			req.Header.Set("X-DashScope-Async", "enable")
		}
		req.URL.RawQuery = "ignored=1"
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	wantType := "application/json"
	if next := m.origin.next.Load(); next != nil && next.mediaType != "" {
		wantType = next.mediaType
	}
	resp, err := m.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want || m.origin.next.Load() != nil {
		t.Fatalf("%s %s status=%d want=%d pending exchange=%t err=%v", method, path, resp.StatusCode, want, m.origin.next.Load() != nil, err)
	}
	if typ, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";"); typ != wantType {
		t.Fatalf("%s %s wrong content type", method, path)
	}
	response := string(raw)
	for _, secret := range []string{"private-", "sig=", "sk-upstream-secret", "example.invalid", "input.invalid", m.upstream, m.key, m.alternate, m.foreign, m.limited} {
		if strings.Contains(response, secret) {
			t.Fatalf("%s %s leaked non-public data", method, path)
		}
	}
	return raw
}

func aliProofError(t *testing.T, raw []byte, message string) {
	t.Helper()
	var v struct {
		Error struct{ Message, Type string }
	}
	if json.Unmarshal(raw, &v) != nil || v.Error.Type != "laiai_task_error" || v.Error.Message != message ||
		strings.Contains(string(raw), "tsk_") || strings.Contains(string(raw), `"output"`) {
		t.Fatalf("expected task refusal %q", message)
	}
}

func checkAliProofEnvironment(t *testing.T) {
	t.Helper()
	dsn, err := url.Parse(os.Getenv("LAIAI_PG_TEST_DSN"))
	if err != nil || os.Getenv("LAIAI_TEST_CADDY") != "1" || (dsn.Scheme != "postgres" && dsn.Scheme != "postgresql") {
		t.Fatal("local test PostgreSQL and Caddy required")
	}
	options, err := url.ParseQuery(dsn.RawQuery)
	if err != nil || dsn.Fragment != "" || len(options["host"]) > 1 || (dsn.Hostname() != "" && options.Has("host")) ||
		options.Has("service") || options.Has("search_path") || options.Has("options") {
		t.Fatal("local PostgreSQL must allow schema isolation")
	}
	host := dsn.Hostname()
	if host == "" {
		host = options.Get("host")
	}
	socket := strings.HasPrefix(host, "/") && !strings.Contains(host, ",")
	if !socket && host != "127.0.0.1" && host != "localhost" && host != "::1" {
		t.Fatal("only local test PostgreSQL is supported")
	}
}

func TestE05AlibabaTransportMatrix(t *testing.T) {
	if os.Getenv("LAIAI_TEST_ALIBABA_MATRIX") != "1" {
		t.Skip("opt in with scripts/relay-conformance/alibaba/run.py")
	}
	checkAliProofEnvironment(t)
	origin := &aliOrigin{t: t}
	up := httptest.NewServer(origin)
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	setupMediaProvider(t, r, "dashscope")
	mediaSQL(t, r.db, "UPDATE model_prices SET image_usd=0.035 WHERE model='seedance-test'")
	m := &aliProof{mediaRig: r, origin: origin, upstream: up.URL,
		client: &http.Client{
			Timeout:       15 * time.Second,
			Transport:     &http.Transport{},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		alternate: issueControlledKey(t, r.app, r.token, nil),
		limited:   issueControlledKey(t, r.app, r.token, map[string]any{"model_limits": []string{"other-test"}})}
	defer m.client.CloseIdleConnections()
	m.foreign, _ = seedUserWithCredit(t, r.app, "alibaba-proof@example.invalid", "1")
	exerciseVendorIngress(t, alibabaApp(t, r), func(t *testing.T, base string) {
		m.base = base
		before := m.effects(t)
		for _, prefix := range aliPrefixes {
			var jobs []aliJob
			for _, op := range aliProofOperations() {
				jobs = append(jobs, m.create(t, prefix, op))
			}
			m.queries(t, prefix, jobs)
		}
		// 18 routes each create one success, one rejection, one failed poll.
		if delta := m.effects(t).since(before); delta != (aliEffects{Submits: 54, Polls: 36, Reads: 30, Captured: 18, Released: 36}) {
			t.Fatalf("incomplete transport effects %+v", delta)
		}
	})
}
