package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
)

// Keep the E05 report opt-in. The two existing native fixtures use separate
// schemas, service accounts and loopback origins. Each serves both transports.
func TestE05GoogleTransportMatrix(t *testing.T) {
	if os.Getenv("LAIAI_TEST_GOOGLE_PROOF") != "1" {
		t.Skip("opt in with scripts/relay-conformance/google/run.py")
	}
	dsn, err := url.Parse(os.Getenv("LAIAI_PG_TEST_DSN"))
	if err != nil || os.Getenv("LAIAI_TEST_CADDY") != "1" {
		t.Fatal("local test PostgreSQL and Caddy required")
	}
	query := dsn.Query()
	host := query.Get("host")
	if host == "" {
		host = dsn.Hostname()
	}
	if (dsn.Scheme != "postgres" && dsn.Scheme != "postgresql") || len(query["host"]) > 1 ||
		query.Has("service") || query.Has("hostaddr") ||
		strings.Contains(host, ",") || (!strings.HasPrefix(host, "/") && host != "localhost" && host != "127.0.0.1" && host != "::1") {
		t.Fatal("only local test PostgreSQL is supported")
	}
	for _, family := range []string{"google", "vertex-ai"} {
		t.Run(family, func(t *testing.T) {
			f := newGoogleFixture(t, family)
			m := googleProof{googleFixture: f, family: family}
			m.client = &http.Client{
				Timeout:       15 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
			m.otherKey = issueControlledKey(t, f.mediaRig.app, f.token, nil)
			m.limitedKey = issueControlledKey(t, f.mediaRig.app, f.token, map[string]any{"model_limits": []string{"other"}})
			m.foreignKey, _ = seedUserWithCredit(t, f.mediaRig.app, "proof@example.invalid", "1")
			exerciseVendorIngress(t, f.app, func(t *testing.T, base string) {
				m.base = base
				for _, rt := range googleRoutes(family) {
					m.submitDenials(t, rt)
					id := m.accept(t, rt, false)
					m.read(t, rt, id, false)
					m.readDenials(t, rt, id)
					m.reject(t, rt)
					failed := m.accept(t, rt, true)
					m.read(t, rt, failed, true)
				}
			})
		})
	}
}

type googleProof struct {
	*googleFixture
	client                           *http.Client
	base, family                     string
	otherKey, limitedKey, foreignKey string
}

func (m *googleProof) request(t *testing.T, method, path, body, key, idem string, want int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, m.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("X-Goog-Api-Key", key)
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
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s returned %d, want %d, err=%v", method, path, resp.StatusCode, want, err)
	}
	wantType := "application/json"
	content := strings.HasSuffix(path, "/content")
	if content && want == 200 {
		wantType = "video/mp4"
	}
	if !content && (resp.Header.Get("Cache-Control") != "private, no-store" || resp.Header.Get("X-Request-Id") == "") {
		t.Fatalf("%s %s missing private cache or trace header", method, path)
	}
	if typ, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";"); typ != wantType {
		t.Fatalf("%s %s returned %q, want %q", method, path, typ, wantType)
	}
	checkGooglePublic(t, raw)
	for _, private := range []string{m.key, m.otherKey, m.foreignKey, m.limitedKey, "127.0.0.1:"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("private field in %s %s response", method, path)
		}
	}
	return raw
}

func googleProofError(t *testing.T, raw []byte, code int, message string) {
	t.Helper()
	var reply struct {
		Error struct {
			Code            int
			Message, Status string
		}
	}
	status := map[int]string{400: "INVALID_ARGUMENT", 401: "UNAUTHENTICATED", 403: "PERMISSION_DENIED", 404: "NOT_FOUND"}
	if json.Unmarshal(raw, &reply) != nil || reply.Error.Code != code || reply.Error.Status != status[code] ||
		reply.Error.Message != message || strings.Contains(string(raw), "tsk_") {
		t.Fatalf("expected Google %d %s %q", code, status[code], message)
	}
}

func (m *googleProof) submitDenials(t *testing.T, rt googleRoute) {
	t.Helper()
	before := m.effects(t)
	post := func(key string, code int) []byte {
		return m.request(t, "POST", rt.submit(), googleText, key, "", code)
	}
	googleProofError(t, post("", 401), 401, "missing api key")
	googleProofError(t, post(m.limitedKey, 403), 403, "this api key is not allowed to use model "+rt.model)
	m.record(t, before, googleProofRow{"POST", rt.submit(), "unauthorized", 401, "missing_key", googleProofEffects{}})

	// Retain the priced model, valid credential and route, removing only
	// video support on its physical target. Restore before the next submit.
	before = m.effects(t)
	mediaSQL(t, m.db, `UPDATE channels SET config_json='{"cloud_capabilities":{"veo-3.1-generate-001":["text"]}}' WHERE name='ark'`)
	m.app.srv.relay.InvalidateCache(relay.KindChannel, "")
	googleProofError(t, post(m.key, 400), 400, "model not available")
	mediaSQL(t, m.db, `UPDATE channels SET config_json='{}' WHERE name='ark'`)
	m.app.srv.relay.InvalidateCache(relay.KindChannel, "")
	m.record(t, before, googleProofRow{"POST", rt.submit(), "unsupported", 400, "model_unavailable", googleProofEffects{}})
}

func (m *googleProof) reject(t *testing.T, rt googleRoute) {
	t.Helper()
	before := m.effects(t)
	m.step.Store("reject")
	idem := fmt.Sprintf("reject-%d", before.Submits)
	for _, reason := range []string{"invalid_input", "task parameters were rejected"} {
		raw := m.request(t, "POST", rt.submit(), googleText, m.key, idem, 400)
		googleProofError(t, raw, 400, "upstream rejected task parameters: "+reason)
	}
	m.terminal(t, rt, "", "rejected")
	m.record(t, before, googleProofRow{"POST", rt.submit(), "upstream_failure", 400, "submit_rejected", googleProofEffects{Submits: 1, Released: 1}})
}

func (m *googleProof) accept(t *testing.T, rt googleRoute, failed bool) string {
	t.Helper()
	before := m.effects(t)
	m.step.Store("pending")
	idem := fmt.Sprintf("accept-%d", before.Submits)
	post := func() string {
		raw := m.request(t, "POST", rt.submit(), googleText, m.key, idem, 200)
		return googleStatus(t, rt, raw, "pending")
	}
	id := post()
	if id != post() || int(m.submits.Load()) != before.Submits+1 || int(m.polls.Load()) != before.Polls {
		t.Fatalf("%s replay changed operation or dispatched again", rt.submit())
	}
	m.held(t, id)
	if failed {
		m.next(t, id, "failed")
		m.terminal(t, rt, id, "failed")
		m.request(t, "GET", "/v1/video/generations/"+id+"/content", "", m.key, "", 404)
		// Preparation for a stored failure is a separate sample. The query
		// that follows must contribute zero network and settlement effects.
		m.record(t, before, googleProofRow{"POST", rt.submit(), "setup", 200, "poll_failed", googleProofEffects{Submits: 1, Polls: 1, Released: 1}})
		return id
	}
	m.next(t, id, "success")
	m.terminal(t, rt, id, "success")
	if int(m.polls.Load()) != before.Polls+1 || int(m.downloads.Load()) != before.Reads {
		t.Fatal("worker must perform exactly one native poll")
	}
	uri := m.operation(t, rt, id, "success")
	for _, key := range []string{m.otherKey, m.foreignKey} {
		m.request(t, "GET", uri, "", key, "", 404)
	}
	if int(m.polls.Load()) != before.Polls+1 || int(m.downloads.Load()) != before.Reads {
		t.Fatal("operation or out-of-scope download reached the provider")
	}
	if string(m.request(t, "GET", uri, "", m.key, "", 200)) != googleVideo {
		t.Fatal("wrong synthetic media")
	}
	want := googleProofEffects{Submits: 1, Polls: 1, Reads: 1, Captured: 1}
	if rt.family == "vertex-ai" {
		// Vertex fetchPredictOperation delivers the inline bytes via a
		// second POST. Google instead uses a separate files GET.
		want.Polls, want.Reads = 2, 0
	}
	m.record(t, before, googleProofRow{"POST", rt.submit(), "success", 200, "accepted", want})
	return id
}

func (m *googleProof) operation(t *testing.T, rt googleRoute, id, state string) string {
	t.Helper()
	method, path, body := rt.read(id)
	raw := m.request(t, method, path, body, m.key, "", 200)
	if googleStatus(t, rt, raw, state) != id {
		t.Fatal("wrong public task ID")
	}
	var op struct {
		Error struct {
			Code    int
			Message string
		}
		Response struct {
			Videos   []struct{ URI string }
			Generate struct {
				Samples []struct{ Video struct{ URI string } } `json:"generatedSamples"`
			} `json:"generateVideoResponse"`
		}
	}
	if err := json.Unmarshal(raw, &op); err != nil {
		t.Fatal(err)
	}
	if state == "failed" {
		if op.Error.Code != 13 || op.Error.Message != "video generation failed" {
			t.Fatal("wrong stored failure")
		}
		return ""
	}
	var uri string
	if rt.family == "google" {
		uri = op.Response.Generate.Samples[0].Video.URI
	} else {
		uri = op.Response.Videos[0].URI
	}
	if uri != "/v1/video/generations/"+id+"/content" {
		t.Fatal("native operation does not reference the authenticated content path")
	}
	return uri
}

func (m *googleProof) read(t *testing.T, rt googleRoute, id string, failed bool) {
	t.Helper()
	before := m.effects(t)
	method, path, _ := rt.read(":task_id")
	outcome, state, result := "success", "success", "stored_success"
	if failed {
		outcome, state, result = "upstream_failure", "failed", "stored_failure"
	}
	m.operation(t, rt, id, state)
	m.record(t, before, googleProofRow{method, path, outcome, 200, result, googleProofEffects{}})
}

func (m *googleProof) readDenials(t *testing.T, rt googleRoute, id string) {
	t.Helper()
	before := m.effects(t)
	method, path, _ := rt.read(":task_id")
	check := func(route googleRoute, taskID, key string, code int, msg string) {
		t.Helper()
		verb, target, body := route.read(taskID)
		googleProofError(t, m.request(t, verb, target, body, key, "", code), code, msg)
	}
	check(rt, id, "", 401, "missing api key")
	for _, key := range []string{m.otherKey, m.foreignKey} {
		check(rt, id, key, 404, "task not found")
	}
	m.record(t, before, googleProofRow{method, path, "unauthorized", 401, "missing_key", googleProofEffects{}})

	// Lookups do not select a model candidate. Check both an absent ID and
	// a real operation outside the requested model/project namespace.
	before = m.effects(t)
	check(rt, "tsk_missing", m.key, 404, "task not found")
	wrong := rt
	wrong.model = "other-model"
	check(wrong, id, m.key, 404, "task not found")
	if rt.family == "vertex-ai" {
		wrong = rt
		wrong.project = "another"
		check(wrong, id, m.key, 404, "task not found")
		wrong = rt
		wrong.location = "us-east1"
		check(wrong, id, m.key, 404, "task not found")
	}
	m.record(t, before, googleProofRow{method, path, "unsupported", 404, "wrong_resource", googleProofEffects{}})
}
