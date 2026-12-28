package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/identity"
)

type proofVideoMatrix struct {
	*mediaRig
	gateway                               *gin999
	origin                                *proofVideoOrigin
	base, cdn, otherKey, foreign, limited string
	client                                *http.Client
}

type proofVideoEffects struct {
	Submits  int `json:"submits"`
	Polls    int `json:"polls"`
	Reads    int `json:"reads"`
	Captured int `json:"captured"`
	Released int `json:"released"`
}

type proofVideoRow struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Case   string `json:"case"`
	HTTP   int    `json:"http"`
	Result string `json:"result"`
	proofVideoEffects
}

// Each case starts and ends with no open hold. Compare actual transfers,
// key usage, ledger and task counts across both gateway instances.
func (m *proofVideoMatrix) effects(t *testing.T) proofVideoEffects {
	t.Helper()
	var v struct {
		Captured, Released, Holds, Tasks, Runs, Async, Charges, Invalid int
		Balanced                                                        bool
	}
	res := m.peer.Raw(`WITH h AS (
        SELECT count(*) holds, count(*) FILTER (WHERE ref_type='task') AS async,
            count(*) FILTER (WHERE status=1 AND captured_amount=amount) AS captured,
            count(*) FILTER (WHERE status=2 AND coalesce(captured_amount,0)=0) AS released,
            count(*) FILTER (WHERE ref_type<>'task' AND (ref_type<>'usage' OR amount<>0.04 OR ref_id<>'img-test')) AS invalid,
            coalesce(sum(captured_amount),0) AS paid FROM ledger_holds
        )
        SELECT h.*, (SELECT count(*) FROM tasks) AS tasks, (SELECT count(*) FROM task_runs) AS runs,
            (SELECT count(*) FROM ledger_journal j JOIN ledger_holds l ON l.id=j.hold_id
             WHERE j.kind='capture' AND l.status=1 AND j.delta=-l.captured_amount) AS charges,
            (a.posted_balance=5000-h.paid AND a.held_amount=0 AND k.used_amount=h.paid) AS balanced
        FROM h JOIN ledger_accounts a ON a.org_id=? AND a.type='user_credit'
        JOIN api_keys k ON a.org_id=k.org_id AND k.key_hash=?`, m.org, identity.KeyHash(m.key)).Scan(&v)
	if res.Error != nil || res.RowsAffected != 1 || !v.Balanced || v.Holds != v.Captured+v.Released || v.Captured != v.Charges || v.Tasks != v.Async || v.Runs != v.Tasks || v.Invalid != 0 {
		t.Fatalf("inconsistent settlement %+v rows=%d err=%v", v, res.RowsAffected, res.Error)
	}
	o := m.origin
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.queue) > 0 {
		t.Fatalf("missing %s for %s", o.queue[0].kind, o.queue[0].target)
	}
	return proofVideoEffects{o.submits, o.polls, o.reads, v.Captured, v.Released}
}

func (m *proofVideoMatrix) record(t *testing.T, before proofVideoEffects, row proofVideoRow) {
	t.Helper()
	after := m.effects(t)
	delta := proofVideoEffects{after.Submits - before.Submits, after.Polls - before.Polls, after.Reads - before.Reads, after.Captured - before.Captured, after.Released - before.Released}
	if delta != row.proofVideoEffects {
		t.Fatalf("%s %s effects=%+v want=%+v", row.Path, row.Case, delta, row.proofVideoEffects)
	}
	row.proofVideoEffects = delta
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("VIDEO %s", b)
}

func (m *proofVideoMatrix) request(t *testing.T, method, path, key, body, idem string, status int, mediaType string) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, m.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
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
	typ, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if err != nil || resp.StatusCode != status || typ != mediaType {
		t.Fatalf("%s %s got HTTP %d %q, want %d %q err=%v", method, path, resp.StatusCode, typ, status, mediaType, err)
	}
	if mediaType == "application/json" {
		if !json.Valid(raw) {
			t.Fatalf("invalid JSON on %s", path)
		}
		for _, hidden := range []string{"private-", "synthetic-auth", "sk-fake-xai", "sk-upstream-secret", m.cdn, m.key, m.otherKey, m.foreign, m.limited} {
			if strings.Contains(string(raw), hidden) {
				t.Fatalf("private data in response on %s", path)
			}
		}
	}
	return raw
}

func (m *proofVideoMatrix) json(t *testing.T, method, path, key, body, idem string, status int) []byte {
	t.Helper()
	return m.request(t, method, path, key, body, idem, status, "application/json")
}

func proofVideoError(t *testing.T, raw []byte, kind, message string) {
	t.Helper()
	var v struct {
		Error struct{ Message, Type string }
	}
	if json.Unmarshal(raw, &v) != nil || v.Error.Type != "laiai_"+kind+"_error" || !strings.HasPrefix(v.Error.Message, message) {
		t.Fatalf("expected %s error %q, got type %q", kind, message, v.Error.Type)
	}
}

func TestE05VideoTransportMatrix(t *testing.T) {
	if os.Getenv("LAIAI_TEST_VIDEO_PROOF") != "1" {
		t.Skip("opt in with scripts/relay-conformance/video/run.py")
	}
	dsn, err := url.Parse(os.Getenv("LAIAI_PG_TEST_DSN"))
	if err != nil || os.Getenv("LAIAI_TEST_CADDY") != "1" {
		t.Fatal("local PostgreSQL and Caddy required")
	}
	host := dsn.Query().Get("host")
	if host == "" {
		host = dsn.Hostname()
	}
	if (dsn.Scheme != "postgres" && dsn.Scheme != "postgresql") || len(dsn.Query()["host"]) > 1 ||
		strings.Contains(host, ",") || dsn.Query().Has("search_path") || dsn.Query().Has("hostaddr") ||
		dsn.Query().Has("options") || dsn.Query().Has("service") ||
		(!strings.HasPrefix(host, "/") && host != "localhost" && host != "127.0.0.1" && host != "::1") {
		t.Fatal("use a disposable local test PostgreSQL without a preset search_path")
	}

	origin := &proofVideoOrigin{t: t}
	up := httptest.NewServer(origin)
	defer up.Close()
	r := newMediaRig(t, up.URL, 300)
	ops := proofVideoOps()
	seen := map[string]bool{}
	for _, op := range ops {
		if !seen[op.provider] && op.provider != "xai_video" {
			enableCreative(t, r, up.URL, op.provider, op.model)
			seen[op.provider] = true
		}
	}
	addXAIVideo(t, r, up.URL)
	allowXAIVideo(t, r)
	setupImagesChannel(t, r.app, up.URL+"/api/v3")
	mediaSQL(t, r.db, `UPDATE channels SET provider='volcengine' WHERE name='img-mock'`)
	mediaSQL(t, r.db, `INSERT INTO ext_settings(name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	gateway := creativeApp(t, r, "doubao,hailuo,jimeng,kling,vidu,xai")
	m := &proofVideoMatrix{mediaRig: r, gateway: gateway, origin: origin, cdn: up.URL,
		otherKey: issueControlledKey(t, r.app, r.token, nil),
		limited:  issueControlledKey(t, r.app, r.token, map[string]any{"model_limits": []string{"seedance-test"}}),
		client:   &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	m.foreign, _ = seedUserWithCredit(t, r.app, "video-proof@example.invalid", "1")
	exerciseVendorIngress(t, gateway, func(t *testing.T, base string) {
		m.base = base
		before := m.effects(t)
		jobs := map[string]proofVideoJobs{}
		for _, op := range ops {
			pair := jobs[op.query]
			for _, prefix := range []string{"", "/" + op.family} {
				id := m.submit(t, op, prefix, "success")
				if pair.success == "" {
					pair = proofVideoJobs{op, id, m.submit(t, op, prefix, "setup")}
					jobs[op.query] = pair
				}
				m.rejects(t, op, prefix)
			}
		}
		m.images(t)
		for _, path := range []string{
			mediaArkPath + "/:task_id", "/ent/v2/tasks/:task_id/creations",
			"/v1/query/video_generation", "/v2/query/video_generation/:task_id",
			"/tasks", "/v1/videos/text2video/:task_id", "/v1/videos/image2video/:task_id",
			jimengQuery, "/v1/videos/:request_id",
		} {
			pair, ok := jobs[path]
			if !ok {
				t.Fatalf("missing fixture %s", path)
			}
			other := jobs[mediaArkPath+"/:task_id"].success
			if path == mediaArkPath+"/:task_id" {
				other = jobs["/tasks"].success
			}
			for _, prefix := range []string{"", "/" + pair.op.family} {
				m.queries(t, pair, prefix+path, other)
				if path == "/v1/query/video_generation" {
					m.queries(t, pair, prefix+"/v1/files/retrieve", other)
					if prefix != "" {
						m.queries(t, pair, prefix+path+"/:task_id", other)
					}
				}
			}
		}
		after := m.effects(t)
		if len(ops) != 16 || len(jobs) != 9 || after.Captured-before.Captured != 34 || after.Released-before.Released != 43 ||
			after.Submits-before.Submits != 77 || after.Polls-before.Polls != 41 {
			t.Fatalf("incomplete matrix before=%+v after=%+v", before, after)
		}
	})
}
