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
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// One loopback origin serves the full matrix. Only a single, predeclared
// exchange is allowed at a time. Polls, file/seed reads and submits are
// counted independently. Any unexpected send or retry fails the test.
type creativeExchange struct {
	kind, method, path, body, reply string
	status                          int
}

type creativeOrigin struct {
	t                     *testing.T
	next                  atomic.Pointer[creativeExchange]
	submits, polls, reads atomic.Int32
}

func (o *creativeOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	x := o.next.Swap(nil)
	if x == nil || r.Method != x.method || r.URL.Path != x.path || r.URL.RawQuery != "" {
		o.t.Errorf("unexpected upstream exchange %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
		return
	}
	switch x.kind {
	case "submit":
		o.submits.Add(1)
	case "poll":
		o.polls.Add(1)
	case "read":
		o.reads.Add(1)
	default:
		o.t.Error("unknown fixture operation")
	}
	var mj, bearer string
	switch {
	case strings.Contains(x.path, "/mj/"):
		mj = "synthetic-auth"
	case strings.HasPrefix(x.path, "/suno/"):
		bearer = "Bearer synthetic-auth"
	}
	if r.Header.Get("mj-api-secret") != mj || r.Header.Get("Authorization") != bearer {
		o.t.Errorf("incorrect upstream credentials on %s", x.path)
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil || !x.matchesBody(raw) {
		o.t.Errorf("incorrect request fields on %s", x.path)
	}
	w.Header().Set("Content-Type", "application/json")
	if x.reply == "test-marker" {
		w.Header().Set("Content-Type", "image/png")
	}
	w.WriteHeader(x.status)
	fmt.Fprint(w, x.reply)
}

func (x creativeExchange) matchesBody(raw []byte) bool {
	if x.body == "" {
		return len(raw) == 0
	}
	var got, want map[string]any
	return json.Unmarshal(raw, &got) == nil && json.Unmarshal([]byte(x.body), &want) == nil && reflect.DeepEqual(got, want)
}

type creativeMatrix struct {
	*mediaRig
	origin                                     *creativeOrigin
	gateway                                    *gin999
	client                                     *http.Client
	base, upstream, otherKey, foreign, limited string
}

type creativeEffects struct {
	Submits  int `json:"submits"`
	Polls    int `json:"polls"`
	Reads    int `json:"reads"`
	Captured int `json:"captured"`
	Released int `json:"released"`
}

type creativeObservation struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Case   string `json:"case"`
	HTTP   int    `json:"http"`
	Result string `json:"result"`
	creativeEffects
}

// Every sample starts and ends at a settlement boundary. Verify that no
// unaccounted task, hold or journal capture has appeared in this schema.
func (m *creativeMatrix) effects(t *testing.T) creativeEffects {
	t.Helper()
	var v struct{ Tasks, Holds, Captured, Released, Charges int }
	if err := m.peer.Raw(`SELECT (SELECT count(*) FROM tasks) tasks, count(*) holds,
		count(*) FILTER(WHERE status=1 AND captured_amount=0.03123456) captured,
		count(*) FILTER(WHERE status=2 AND coalesce(captured_amount,0)=0) released,
		(SELECT count(*) FROM ledger_journal WHERE kind='capture') charges
		FROM ledger_holds WHERE ref_type='task'`).Scan(&v).Error; err != nil ||
		v.Tasks != v.Holds || v.Holds != v.Captured+v.Released || v.Captured != v.Charges {
		t.Fatalf("inconsistent settlement %+v err=%v", v, err)
	}
	if v.Tasks > 0 {
		creativeBalance(t, m.mediaRig, v.Captured, 0)
	}
	return creativeEffects{int(m.origin.submits.Load()), int(m.origin.polls.Load()), int(m.origin.reads.Load()), v.Captured, v.Released}
}

func (m *creativeMatrix) record(t *testing.T, before creativeEffects, row creativeObservation) {
	t.Helper()
	after := m.effects(t)
	delta := creativeEffects{after.Submits - before.Submits, after.Polls - before.Polls, after.Reads - before.Reads,
		after.Captured - before.Captured, after.Released - before.Released}
	if delta != row.creativeEffects || m.origin.next.Load() != nil {
		t.Fatalf("%s %s effects %+v want %+v", row.Path, row.Case, delta, row.creativeEffects)
	}
	row.creativeEffects = delta
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("CREATIVE %s", raw)
}

func (m *creativeMatrix) request(t *testing.T, method, path, body, key, idem string, status int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, m.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		if strings.Contains(path, "/mj/") {
			req.Header.Set("mj-api-secret", key)
		} else {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status || m.origin.next.Load() != nil {
		t.Fatalf("%s %s returned %d, want %d, outstanding exchange=%t err=%v", method, path, resp.StatusCode, status, m.origin.next.Load() != nil, err)
	}
	mediaType := "application/json"
	if status == 200 && strings.Contains(path, "/mj/image/") {
		mediaType = "image/png"
	}
	if typ, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";"); typ != mediaType {
		t.Fatalf("%s %s returned %q, want %q", method, path, typ, mediaType)
	}
	for _, private := range []string{"private-", "example.invalid", "synthetic-auth", m.upstream, m.key, m.otherKey, m.foreign, m.limited} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("private field in %s %s response", method, path)
		}
	}
	return raw
}

func checkCreativeError(t *testing.T, raw []byte, message string) {
	t.Helper()
	var envelope struct {
		Error struct{ Message, Type string }
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Error.Type != "laiai_task_error" ||
		envelope.Error.Message == "" || message != "" && envelope.Error.Message != message {
		t.Fatalf("expected task error %q", message)
	}
}

// The runner rejects missing or duplicated route/transport/case tuples.
// One PG schema, two pools, one Gin server and one Caddy process are reused.
func TestE05CreativeTransportMatrix(t *testing.T) {
	if os.Getenv("LAIAI_TEST_CREATIVE_MATRIX") != "1" {
		t.Skip("opt in with scripts/relay-conformance/creative/run.py")
	}
	dsn, err := url.Parse(os.Getenv("LAIAI_PG_TEST_DSN"))
	if err != nil || os.Getenv("LAIAI_TEST_CADDY") != "1" {
		t.Fatal("local test PostgreSQL and Caddy required")
	}
	host := dsn.Query().Get("host")
	if host == "" {
		host = dsn.Hostname()
	}
	if (dsn.Scheme != "postgres" && dsn.Scheme != "postgresql") || len(dsn.Query()["host"]) > 1 ||
		(!strings.HasPrefix(host, "/") && host != "localhost" && host != "127.0.0.1" && host != "::1") {
		t.Fatal("only local test PostgreSQL is supported")
	}
	origin := &creativeOrigin{t: t}
	up := httptest.NewServer(origin)
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	enableCreative(t, r, up.URL, "midjourney", mjModels()...)
	enableCreative(t, r, up.URL, "suno", "suno_music", "suno_lyrics")
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	m := &creativeMatrix{mediaRig: r, origin: origin, upstream: up.URL,
		gateway:  creativeApp(t, r, strings.Join(vendorIngressNames, ",")),
		client:   &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		otherKey: issueControlledKey(t, r.app, r.token, nil),
		limited:  issueControlledKey(t, r.app, r.token, map[string]any{"model_limits": []string{"seedance-test"}})}
	m.foreign, _ = seedUserWithCredit(t, r.app, "matrix@example.invalid", "1")
	ops := append(slices.Clone(mjOperations), mjOperation{"submit/upload-discord-images", "mj_upload", mjUpload})
	exerciseVendorIngress(t, m.gateway, func(t *testing.T, base string) {
		m.base = base
		before := m.effects(t)
		mj := make(map[string]creativeJobs)
		for _, mode := range mjModePaths {
			root := mode + "/mj/"
			mj[root] = m.creates(t, root, ops)
		}
		suno := m.creates(t, "/suno/", []mjOperation{
			{"submit/MUSIC", "suno_music", `{"gpt_description_prompt":"test-marker"}`},
			{"submit/LYRICS", "suno_lyrics", mjInput},
		})
		for _, mode := range mjModePaths {
			root := mode + "/mj/"
			m.queries(t, root, mj[root], suno.primary)
		}
		m.queries(t, "/suno/", suno, mj["/mj/"].primary)
		after := m.effects(t)
		// Each family/mode also prepares one failed poll for read-only cases.
		if after.Captured-before.Captured != 50 || after.Released-before.Released != 55 ||
			after.Submits-before.Submits != 105 || after.Polls-before.Polls != 51 || after.Reads-before.Reads != 16 {
			t.Fatalf("incomplete matrix before=%+v after=%+v", before, after)
		}
	})
}
