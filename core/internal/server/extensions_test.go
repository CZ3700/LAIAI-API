package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/relay"
	"gorm.io/gorm"
)

type extensionFixture struct {
	srv          *gin999
	db           *gorm.DB
	private      ed25519.PrivateKey
	apiKey       string
	org, channel uint64
}

func installAdapterAndLeaseTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	paths, err := filepath.Glob("../../../migrations/*_adapter_drivers_pg.sql")
	if err != nil || len(paths) != 1 {
		t.Fatal("adapter migration missing")
	}
	schema, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	// SQLite exercises the shared tables. TestPGExtensionLifecycle checks the trigger.
	tables, _, _ := strings.Cut(string(schema), "-- PostgreSQL route outbox")
	if err = db.Exec(tables).Error; err != nil {
		t.Fatal(err)
	}
	// Apply the additive column from migration 0026. PostgreSQL renewals
	// are covered separately with the actual migration and two gateways.
	if err = db.Exec("ALTER TABLE adapter_references ADD COLUMN account_hash varchar(64) NOT NULL DEFAULT ''").Error; err != nil {
		t.Fatal(err)
	}
}

func testAdapterSigningKey(t *testing.T, worker bool) ed25519.PrivateKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := json.Marshal(map[string]ed25519.PublicKey{"release": pub})
	t.Setenv("LAIAI_ADAPTER_PUBLIC_KEYS", string(keys))
	t.Setenv("LAIAI_ADAPTER_WORKER", "")
	t.Setenv("LAIAI_ADAPTER_WORKER_SHA256", "")
	if worker {
		path := filepath.Join(t.TempDir(), "adapter-worker")
		if out, err := exec.Command("go", "build", "-o", path, "../../cmd/adapter-worker").CombinedOutput(); err != nil {
			t.Fatalf("build worker %v %s", err, out)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("LAIAI_ADAPTER_WORKER", path)
		t.Setenv("LAIAI_ADAPTER_WORKER_SHA256", fmt.Sprintf("%x", sha256.Sum256(data)))
	}
	return priv
}

func startExtensionFixture(t *testing.T, base string, worker bool) *extensionFixture {
	t.Helper()
	priv := testAdapterSigningKey(t, worker)
	s, db := setupRelayServer(t)
	installAdapterAndLeaseTables(t, db)
	return configureExtensionFixture(t, base, priv, s, db)
}

func configureExtensionFixture(t *testing.T, base string, priv ed25519.PrivateKey, s *gin999, db *gorm.DB) *extensionFixture {
	t.Helper()
	if err := db.Exec("INSERT INTO ext_settings (name,value) VALUES ('advanced_custom_allow_private','true')").Error; err != nil {
		t.Fatal(err)
	}
	key, org := seedUserWithCredit(t, s, "fixture@example.com", "10")
	w, out := s.doAdmin(t, http.MethodPost, "/api/admin/channels", map[string]any{"name": "fixture", "provider": "fixture", "base_url": base, "api_key": "upstream-key-1", "models": []string{"fx-model"}})
	if w.Code != 201 {
		t.Fatalf("channel %d %s", w.Code, w.Body)
	}
	channel := uint64(out["id"].(float64))
	w, _ = s.doAdmin(t, http.MethodPost, "/api/admin/model-prices", map[string]any{"model": "fx-model", "input_usd_per_1m": "1", "output_usd_per_1m": "1"})
	if w.Code != 200 {
		t.Fatalf("price %d", w.Code)
	}
	return &extensionFixture{srv: s, db: db, private: priv, apiKey: key, org: uint64(org), channel: channel}
}

func (f *extensionFixture) pkg(t *testing.T, version, driver, script string, stream bool) relay.SignedAdapter {
	t.Helper()
	transport := "json"
	input := map[string]any{"model": "model_id", "messages": "turns", "temperature": map[string]any{"type": "number", "path": "t", "optional": true}, "max_tokens": map[string]any{"type": "integer", "path": "limit", "optional": true}}
	if stream {
		transport = "sse"
		input["stream"] = "stream"
	}
	m := map[string]any{"schema": 1, "provider": "fixture", "adapterVersion": version, "operation": "chat.text", "protocol": "openai.chat", "transport": transport, "path": "/v" + version[:1] + "/generate", "driver": driver, "input": input,
		"output": map[string]any{"text": "result.text", "finish_reason": "result.stop"}, "features": map[string]bool{"stream": stream, "tools": false}, "fixtures": []string{"basic", "empty", "rejected"}}
	raw, _ := json.Marshal(m)
	p := relay.SignedAdapter{KeyID: "release", ExpiresAt: time.Now().Add(2 * time.Hour).Unix(), Manifest: raw, Script: script}
	return f.sign(t, p)
}
func (f *extensionFixture) sign(t *testing.T, p relay.SignedAdapter) relay.SignedAdapter {
	t.Helper()
	msg, err := p.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	p.Signature = ed25519.Sign(f.private, msg)
	return p
}
func (f *extensionFixture) post(t *testing.T, id, action string, body any, want int) map[string]any {
	t.Helper()
	path := "/api/admin/extensions"
	if id != "" {
		path += "/" + id + "/" + action
	}
	w, out := f.srv.doAdmin(t, http.MethodPost, path, body)
	if w.Code != want {
		t.Fatalf("POST %s = %d %s, want %d", path, w.Code, w.Body, want)
	}
	if strings.Contains(w.Body.String(), "upstream-key-1") || strings.Contains(w.Body.String(), "script\"") {
		t.Fatal("package data or key exposed")
	}
	return out
}
func (f *extensionFixture) publish(t *testing.T, p relay.SignedAdapter, against string) string {
	t.Helper()
	id := f.post(t, "", "", p, 201)["digest"].(string)
	trial := f.post(t, id, "trial", map[string]any{"against": against}, 200)
	if trial["fixtures"] != float64(3) || trial["passed"] != true {
		t.Fatalf("trial %v", trial)
	}
	if against != "" && trial["changed"] != true {
		t.Fatal("missing version diff")
	}
	f.post(t, id, "approve", map[string]any{"until": time.Now().Add(time.Hour).Unix()}, 200)
	return id
}
func (f *extensionFixture) switchVersion(t *testing.T, id, action string, rev int, want int) {
	t.Helper()
	f.post(t, id, action, map[string]any{"org_id": f.org, "channel_id": f.channel, "model": "fx-model", "expected_revision": rev, "rollout_bps": 10000}, want)
}

func (f *extensionFixture) chat(t *testing.T, session string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	data, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.apiKey)
	if session != "" {
		req.Header.Set("X-Session-Id", session)
	}
	w := httptest.NewRecorder()
	f.srv.engine.ServeHTTP(w, req)
	return w
}
func textInput() map[string]any {
	return map[string]any{"model": "fx-model", "messages": []any{map[string]string{"role": "user", "content": "synthetic"}}, "temperature": 0}
}

func TestE03VersionPin(t *testing.T) {
	t.Run("four inflight paths", exerciseFourPinnedCalls)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer upstream-key-1" || !bytes.Contains(body, []byte(`"t":0`)) || !bytes.Contains(body, []byte(`"model_id":"fx-model"`)) {
			t.Error("host mapping or authentication changed")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"result":{"text":%q,"stop":"stop"}}`, r.URL.Path)
	}))
	defer upstream.Close()
	f := startExtensionFixture(t, upstream.URL, false)
	w, _ := f.srv.do(t, http.MethodPost, "/api/admin/extensions/1/activate", "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("activation must use admin gate: %d", w.Code)
	}
	p := f.pkg(t, "1.0.0", "mapping", "", false)
	bad := p
	bad.ExpiresAt++
	f.post(t, "", "", bad, 400)
	id := f.post(t, "", "", p, 201)["digest"].(string)
	f.switchVersion(t, id, "activate", 0, 409)
	f.post(t, id, "approve", map[string]any{"until": time.Now().Add(time.Hour).Unix()}, 409)
	f.post(t, id, "trial", map[string]any{"url": upstream.URL}, 400)
	f.post(t, id, "trial", map[string]any{}, 200)
	f.post(t, id, "approve", map[string]any{"until": time.Now().Unix() - 1}, 409)
	f.post(t, id, "approve", map[string]any{"until": time.Now().Add(time.Hour).Unix()}, 200)
	f.switchVersion(t, id, "activate", 0, 200)
	f.post(t, "", "", f.pkg(t, "1.0.0", "mapping", "", true), 409)
	id2 := f.publish(t, f.pkg(t, "2.0.0", "mapping", "", false), id)
	if calls.Load() != 0 {
		t.Fatal("import, validation or synthetic trial contacted upstream")
	}
	check := func(session, expected string) {
		t.Helper()
		w := f.chat(t, session, textInput())
		if w.Code != 200 || !strings.Contains(w.Body.String(), expected) {
			t.Fatalf("session %s returned %d %s", session, w.Code, w.Body)
		}
	}
	check("pinned", "/v1/generate")
	f.switchVersion(t, id2, "activate", 0, 409)
	f.switchVersion(t, id2, "activate", 1, 200)
	check("new", "/v2/generate")
	check("pinned", "/v1/generate")
	f.switchVersion(t, id2, "rollback", 2, 200)
	check("later", "/v1/generate")
	check("new", "/v2/generate")
	if calls.Load() != 5 {
		t.Fatalf("wanted one dispatch per request, got %d", calls.Load())
	}
	for _, bad := range []map[string]any{
		{"stream": true}, {"tools": []any{}}, {"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "image_url"}}}}},
	} {
		input := textInput()
		for key, value := range bad {
			input[key] = value
		}
		if w := f.chat(t, "", input); w.Code == 200 {
			t.Error("unsupported feature accepted")
		}
	}
	if calls.Load() != 5 {
		t.Fatal("unsupported request dispatched")
	}
	if err := f.db.Table("adapter_versions").Where("digest = ?", id).Update("approved_until", time.Now().Unix()-1).Error; err != nil {
		t.Fatal(err)
	}
	if w := f.chat(t, "pinned", textInput()); w.Code == 200 || calls.Load() != 5 {
		t.Fatal("expired grant dispatched")
	}
}

func TestE02AdapterBoundary(t *testing.T) {
	t.Run("worker", exerciseIsolatedAdapter)
	t.Run("missing-policy", exerciseMissingPolicy)
	t.Run("grants", exerciseAdapterGrants)
	s, _ := setupRelayServer(t)
	w, _ := s.do(t, http.MethodPost, "/api/admin/extensions/1/trial", "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("trial must use the admin gate: %d", w.Code)
	}
}

const extensionScript = `({
 describe(){return {schema:1,operation:"chat.text"}},
 encode(x){
  if (typeof require!=="undefined" || typeof process!=="undefined" || typeof fetch!=="undefined") throw Error("unsafe");
  if (x.turns[0].content==="runaway") while(true){}
  if (x.turns[0].content==="switch") x.model_id="unauthorized";
  return x
 },
 decode(x){return x},
 decodeEvent(x,s){
  const seq=(s.i||0)+1;
  if(x.text==="invalid")return {output:{text:"hidden",model:"other"},state:{}};
  if(x.text==="runawayEvent")while(true){}
  if(x.text==="fault")throw new Error("do-not-echo");
  if(x.text!==""&&x.text!=="synthetic")x.text+="-"+seq;
  return {output:x,state:{i:seq}}
 },
 decodeTask(x){return x}
})`

func exerciseMissingPolicy(t *testing.T) {
	f := startExtensionFixture(t, "http://127.0.0.1:1", false)
	p := f.pkg(t, "1.0.0", "js", extensionScript, true)
	id := f.post(t, "", "", p, 201)["digest"].(string)
	f.post(t, id, "trial", map[string]any{}, 503)
	f.switchVersion(t, id, "activate", 0, 409)
	// Missing JS policy must not break declarative transformations.
	_ = f.publish(t, f.pkg(t, "2.0.0", "mapping", "", false), "")
}

func exerciseAdapterGrants(t *testing.T) {
	t.Setenv("LAIAI_ADAPTER_GRANTS", `{"root-token":["upload"]}`)
	f := startExtensionFixture(t, "http://127.0.0.1:1", false)
	id := f.post(t, "", "", f.pkg(t, "1.0.0", "mapping", "", false), 201)["digest"].(string)
	for _, action := range []string{"trial", "approve", "activate", "rollback", "deactivate"} {
		f.post(t, id, action, map[string]any{}, 403)
	}
	w, _ := f.srv.do(t, "POST", "/api/admin/extensions/"+id+"/activate", f.apiKey, map[string]any{})
	if w.Code != 401 {
		t.Fatal("gateway key used for admin access")
	}
}

func exerciseIsolatedAdapter(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer upstream-key-1" || bytes.Contains(raw, []byte("upstream-key-1")) || !bytes.Contains(raw, []byte(`"t":0`)) {
			t.Error("host header or payload boundary")
		}
		var data struct{ Turns []struct{ Content string } }
		if json.Unmarshal(raw, &data) != nil || len(data.Turns) != 1 {
			t.Error("invalid transformed request")
			return
		}
		label := data.Turns[0].Content
		w.Header().Set("Content-Type", "text/event-stream")
		if label == "partial" {
			fmt.Fprint(w, `data: {"result":{"text":"one","stop":""}}

event:error
data: {"result":{"text":"should-never-be-released","stop":"stop"}}

`)
			return
		}
		if label == "missing" {
			fmt.Fprint(w, `data: {"result":{"stop":"stop"}}

`)
			return
		}
		if label == "rejected" {
			fmt.Fprint(w, "data: {\"error\":{\"code\":\"do-not-echo\"}}\n\n")
			return
		}
		n := mixedFrames
		if !strings.HasPrefix(label, "org-") {
			n = 1
		}
		for i := 1; i <= n; i++ {
			reason := ""
			if i == n {
				reason = "stop"
			}
			if label == "unknown" {
				reason = "mystery"
			}
			fmt.Fprintf(w, "data: {\"result\":{\"text\":%q,\"stop\":%q}}\n\n", label, reason)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	f := startExtensionFixture(t, upstream.URL, true)
	id := f.publish(t, f.pkg(t, "1.0.0", "js", extensionScript, true), "")
	f.switchVersion(t, id, "activate", 0, 200)
	key2, org2 := seedUserWithCredit(t, f.srv, "org2@example.com", "10")
	other := *f
	other.apiKey, other.org = key2, uint64(org2)
	send := func(fixture *extensionFixture, label string) *httptest.ResponseRecorder {
		input := textInput()
		input["stream"] = true
		input["messages"] = []any{map[string]string{"role": "user", "content": label}}
		return fixture.chat(t, "", input)
	}
	if w := send(&other, "org-2"); w.Code == 200 || calls.Load() != 0 {
		t.Fatal("outside cohort dispatched")
	}
	other.switchVersion(t, id, "activate", 0, 200)
	type response struct {
		label string
		w     *httptest.ResponseRecorder
	}
	results := make(chan response, 2)
	for i, fixture := range []*extensionFixture{f, &other} {
		label := fmt.Sprintf("org-%d", i+1)
		go func() { results <- response{label, send(fixture, label)} }()
	}
	// Both requests share the fixture. Join them before asserting so failure
	// in one stream never starts cleanup while the other still uses it.
	streams := [2]response{<-results, <-results}
	bad := false
	for _, r := range streams {
		code := r.w.Code
		sse := strings.HasPrefix(r.w.Header().Get("Content-Type"), "text/event-stream")
		verdict, verified := checkMixedStream(r.w.Body.Bytes(), r.label, mixedFrames)
		t.Logf("adapter pair lane=%s status=%d sse=%t verdict=%s prefix=%d", r.label, code, sse, verdict, verified)
		if code != 200 || !sse || verdict != "ok" || verified != mixedFrames {
			t.Errorf("stream %s rejected, status=%d sse=%t verdict=%s prefix=%d", r.label, code, sse, verdict, verified)
			bad = true
			continue
		}
		// Keep the original wire-format assertions alongside the parsed checks.
		lines := strings.Split(strings.TrimSpace(r.w.Body.String()), "\n\n")
		if len(lines) != mixedFrames+1 || lines[mixedFrames] != "data: [DONE]" {
			t.Fatalf("stream %s ended after %d frames", r.label, len(lines))
		}
		for i, line := range lines[:mixedFrames] {
			if !strings.Contains(line, fmt.Sprintf(`"content":"%s-%d"`, r.label, i+1)) {
				t.Fatalf("stream %s content mismatch at %d", r.label, i)
			}
		}
	}
	if calls.Load() != 2 {
		t.Fatal("upstream dispatched more than once per stream")
	}
	if bad {
		return
	}
	for _, label := range []string{"runaway", "switch"} {
		if w := send(f, label); w.Code < 400 || calls.Load() != 2 {
			t.Errorf("invalid encoding escaped: %s (%d)", label, w.Code)
		}
	}
	for _, label := range []string{"rejected", "fault", "runawayEvent", "invalid", "unknown", "missing", "partial"} {
		if label == "missing" {
			// The five invalid streams must trip the regular target breaker.
			// Prove no dispatch while open, then clear this fixture by CAS.
			r := f.srv.srv.relay
			ch := &relay.Channel{ID: f.channel}
			state, err := r.ReadCircuit(t.Context(), ch)
			if err != nil || !state.Melted || state.Failures != 5 {
				t.Fatalf("expected open driver circuit: %+v %v", state, err)
			}
			before := calls.Load()
			if w := send(f, label); w.Code != 503 || calls.Load() != before {
				t.Fatalf("open target dispatched: %d", w.Code)
			}
			if _, count, err := r.ResetCircuit(t.Context(), ch, state.Revision); err != nil || count != 1 {
				t.Fatalf("driver reset %d %v", count, err)
			}
		}
		before := calls.Load()
		w := send(f, label)
		if !strings.Contains(w.Body.String(), `"error"`) || strings.Contains(w.Body.String(), "do-not-echo") || strings.Contains(w.Body.String(), "hidden") || strings.Contains(w.Body.String(), "should-never-be-released") || calls.Load() != before+1 {
			t.Fatalf("%s did not fail closed: %d %s", label, w.Code, w.Body)
		}
	}
	if w := send(f, "recovered"); !strings.Contains(w.Body.String(), `"content":"recovered-1"`) {
		t.Fatal("worker not rebuilt")
	}
	// Existing Go adapters remain usable with the exact same gateway.
	native := mockUpstreamJSON(t, 1, 1)
	defer native.Close()
	setupChannelAndPrice(t, f.srv, native.URL)
	input := textInput()
	input["model"] = "test-model"
	if w := f.chat(t, "", input); w.Code != 200 || !strings.Contains(w.Body.String(), "hello") {
		t.Fatalf("native route failed %d %s", w.Code, w.Body)
	}
}

func (f *extensionFixture) taskPkg(t *testing.T, version string) relay.SignedAdapter {
	t.Helper()
	prefix := "/v" + version[:1] + "/jobs"
	result := map[string]any{
		"task_id":           "id",
		"status":            map[string]any{"path": "phase", "optional": true},
		"result_ref":        map[string]any{"path": "artifact", "optional": true},
		"completion_tokens": map[string]any{"path": "tokens", "type": "integer", "optional": true},
	}
	manifest := map[string]any{"provider": "fixture", "schema": 1, "adapterVersion": version, "operation": "video.task", "protocol": "openai.video", "transport": "json", "driver": "js", "path": prefix, "pollPath": prefix + "/{task_id}", "downloadPath": prefix + "/{task_id}/content", "input": map[string]any{"model": "model_id", "content": "parts"}, "output": result, "features": map[string]bool{}, "fixtures": []string{"basic", "empty", "rejected"}}
	raw, _ := json.Marshal(manifest)
	script := `({describe(){return {schema:1,operation:"video.task"}},encode(x){return x},decodeTask(x){if(x.status==="published-VERSION")x.status="succeeded";return x}})`
	script = strings.Replace(script, "VERSION", version, 1)
	return f.sign(t, relay.SignedAdapter{KeyID: "release", ExpiresAt: time.Now().Add(2 * time.Hour).Unix(), Manifest: raw, Script: script})
}

// Only consult the asynchronous recorder after the four callers have
// returned. Match this exact call and keep the upstream response, request
// ID and unclassified error text out of the test summary.
func (f *extensionFixture) explainPinnedChat(t *testing.T, path, requestID string, status int) {
	if requestID == "" {
		t.Errorf("pinned %s response has no request ID", path)
		return
	}
	inv := waitInvocation(t, f.db, "org_id = ? AND request_id = ?", f.org, requestID)
	if inv.StatusCode != status || inv.IsStream != (path == "sse") {
		t.Errorf("pinned %s invocation does not match the response", path)
		return
	}
	switch inv.UpstreamErrorCode {
	case "adapter_transform_timeout":
		t.Errorf("pinned %s transform timed out", path)
	case "adapter_transform_failed":
		t.Errorf("pinned %s transform failed", path)
	case "adapter_worker_unavailable":
		t.Errorf("pinned %s worker unavailable", path)
	case "adapter_output_invalid":
		t.Errorf("pinned %s adapter output invalid", path)
	default:
		t.Errorf("pinned %s result has no matching adapter diagnostic", path)
	}
}

func exerciseFourPinnedCalls(t *testing.T) {
	var opened atomic.Bool
	ready := make(chan string, 12)
	release := make(chan struct{})
	var submissions atomic.Int32
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer upstream-key-1" {
			t.Error("unexpected task authority")
		}
		w.Header().Set("Content-Type", "application/json")
		block := func(label string) {
			ready <- label
			select {
			case <-release:
			case <-r.Context().Done():
			}
			if !opened.Load() {
				t.Errorf("pinned %s upstream left before release", label)
			}
		}
		switch r.URL.Path {
		case "/v1/jobs":
			if r.Method != "POST" {
				t.Error("wrong submit method")
			}
			fmt.Fprintf(w, `{"id":"job-%d"}`, submissions.Add(1))
		case "/v1/jobs/job-1", "/v1/jobs/job-2":
			if r.Method != "GET" {
				t.Error("wrong query method")
			}
			if strings.HasSuffix(r.URL.Path, "job-2") {
				block("task")
			}
			fmt.Fprintf(w, `{"id":%q,"phase":"published-1.0.0","artifact":"file-1","tokens":1}`, strings.TrimPrefix(r.URL.Path, "/v1/jobs/"))
		case "/v1/jobs/file-1/content":
			if r.Method != "GET" {
				t.Error("wrong content method")
			}
			block("download")
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, "v1-content")
		case "/v1/generate":
			raw, _ := io.ReadAll(r.Body)
			if bytes.Contains(raw, []byte(`"stream":true`)) {
				block("sse")
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"result\":{\"text\":\"original\",\"stop\":\"stop\"}}\n\ndata: [DONE]\n\n")
			} else {
				block("session")
				fmt.Fprint(w, `{"result":{"text":"original","stop":"stop"}}`)
			}
		default:
			t.Errorf("unexpected version reached upstream: %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	open := func() {
		if opened.CompareAndSwap(false, true) {
			close(release)
		}
	}
	defer open()
	f := startExtensionFixture(t, server.URL, true)
	chatPkg := func(v string) relay.SignedAdapter {
		code := strings.Replace(extensionScript, "decode(x){return x}", `decode(x){x.text+="-`+v+`";return x}`, 1)
		code = strings.Replace(code, `x.text+="-"+seq`, `x.text+="-`+v+`"`, 1)
		return f.pkg(t, v, "js", code, true)
	}
	c1 := f.publish(t, chatPkg("1.0.0"), "")
	v1 := f.publish(t, f.taskPkg(t, "1.0.0"), "")
	f.switchVersion(t, c1, "activate", 0, 200)
	f.switchVersion(t, v1, "activate", 0, 200)
	c2 := f.publish(t, chatPkg("2.0.0"), c1)
	v2 := f.publish(t, f.taskPkg(t, "2.0.0"), v1)
	if requests.Load() != 0 {
		t.Fatal("trial made a real dispatch")
	}
	submit := func(label string) string {
		t.Helper()
		w, row := f.srv.do(t, "POST", "/v1/video/generations", f.apiKey, map[string]any{"model": "fx-model", "content": []any{map[string]string{"type": "text", "text": label}}})
		if w.Code != 202 {
			t.Fatalf("submit = %d %s", w.Code, w.Body)
		}
		return row["id"].(string)
	}
	downloadID := submit("first")
	var pinned uint64
	if err := f.db.Table("adapter_references").Select("credential_id").Where("org_id = ? AND ref_kind = 'task' AND ref_hash = ?", f.org, fmt.Sprintf("%x", sha256.Sum256([]byte(downloadID)))).Scan(&pinned).Error; err != nil || pinned == 0 {
		t.Fatal("task adapter reference did not bind the credential")
	}
	svc := f.srv.srv.taskService
	if task, err := svc.SyncTask(t.Context(), f.org, downloadID, false); err != nil || task.Status != "succeeded" {
		t.Fatalf("download prerequisite: %v, %v", task, err)
	}
	pending := submit("second")
	before := requests.Load()
	type result struct {
		path, requestID string
		status          int
		released, valid bool
	}
	got := map[string]bool{}
	outcomes := make(chan result, 4)
	finish := func(r result) {
		r.released = opened.Load()
		outcomes <- r
	}
	// Release and join all callers even if an arrival or switch assertion
	// fails. Closing the upstream alone doesn't wait for local settlement.
	defer func() {
		open()
		var failedChats []result
		for range 4 {
			select {
			case r := <-outcomes:
				t.Logf("pin path=%s ready=%t released=%t valid=%t status=%d", r.path, got[r.path], r.released, r.valid, r.status)
				if !r.released {
					t.Errorf("pinned %s call finished before release", r.path)
				}
				if !r.valid {
					t.Errorf("v1 inflight %s returned unexpected result (status %d)", r.path, r.status)
					if r.path == "sse" || r.path == "session" {
						failedChats = append(failedChats, r)
					}
				}
			case <-time.After(5 * time.Second):
				t.Error("inflight path stuck")
				return
			}
		}
		if requests.Load() != before+4 || submissions.Load() != 2 {
			t.Error("version change triggered an unexpected dispatch count")
		}
		for _, r := range failedChats {
			f.explainPinnedChat(t, r.path, r.requestID, r.status)
		}
	}()
	go func() {
		task, err := svc.SyncTask(t.Context(), f.org, pending, false)
		finish(result{path: "task", valid: err == nil && task != nil && task.Status == "succeeded"})
	}()
	go func() {
		w := f.srv.doRaw(t, "GET", "/v1/video/generations/"+downloadID+"/content", f.apiKey)
		finish(result{path: "download", status: w.Code, valid: w.Code == 200 && w.Body.String() == "v1-content"})
	}()
	for _, stream := range []bool{true, false} {
		go func() {
			input := textInput()
			input["stream"] = stream
			path, session := "session", "session-1"
			if stream {
				path, session = "sse", ""
			}
			w := f.chat(t, session, input)
			finish(result{
				path: path, status: w.Code, requestID: w.Header().Get("X-Request-ID"),
				valid: w.Code == 200 && strings.Contains(w.Body.String(), "original-1.0.0"),
			})
		}()
	}
	for len(got) < 4 {
		select {
		case label := <-ready:
			got[label] = true
		case <-time.After(5 * time.Second):
			// The CI summary keeps assertion sites but omits raw log text.
			if !got["task"] {
				t.Error("task sync did not reach the version barrier")
			}
			if !got["download"] {
				t.Error("download did not reach the version barrier")
			}
			if !got["sse"] {
				t.Error("stream did not reach the version barrier")
			}
			if !got["session"] {
				t.Error("session did not reach the version barrier")
			}
			return
		}
	}
	f.switchVersion(t, c2, "activate", 1, 200)
	f.switchVersion(t, v2, "activate", 1, 200)
	f.switchVersion(t, c2, "rollback", 2, 200)
	f.switchVersion(t, v2, "rollback", 2, 200)
}

func TestExtensionCompatibilityInventory(t *testing.T) {
	f := startExtensionFixture(t, "https://fixture.invalid", false)
	for _, row := range []struct {
		provider, converter string
		owner               int
	}{
		{"openai", "", 0}, {"legacy", "none", 0}, {"legacy_customer", "none", 9},
	} {
		if err := f.db.Exec("INSERT INTO channels(name,provider,converter,base_url,credential_enc,status,owner_org_id,models) VALUES(?,?,?,'https://private.invalid','synthetic-ciphertext',1,?,'test-model')", row.provider, row.provider, row.converter, row.owner).Error; err != nil {
			t.Fatal(err)
		}
	}
	w, _ := f.srv.do(t, "GET", "/api/admin/extensions/compatibility", "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("compatibility needs admin auth, got %d", w.Code)
	}
	w, out := f.srv.doAdmin(t, "GET", "/api/admin/extensions/compatibility", nil)
	if w.Code != 200 {
		t.Fatalf("compatibility returned %d", w.Code)
	}
	rows, ok := out["channels"].([]any)
	if !ok || len(rows) != 3 {
		t.Fatal("migration inventory omitted platform channels or disclosed BYOK")
	}
	for i, want := range []string{"signed_or_explicit_protocol", "builtin", "explicit_compatibility"} {
		if rows[i].(map[string]any)["resolution"] != want {
			t.Fatalf("wrong migration state for row %d", i)
		}
	}
	for _, value := range []string{"legacy_customer", "private.invalid", "synthetic-ciphertext", "upstream-key-1", "base_url"} {
		if strings.Contains(w.Body.String(), value) {
			t.Fatalf("inventory exposed %q", value)
		}
	}
	f.publish(t, f.pkg(t, "1.0.0", "mapping", "", false), "")
	w, out = f.srv.doAdmin(t, "GET", "/api/admin/extensions", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"trial":{"digest":`) || strings.Contains(w.Body.String(), "package_json") {
		t.Fatal("trial evidence missing or disclosed package")
	}
}

func TestAdapterWorkerActivationCheck(t *testing.T) {
	f := startExtensionFixture(t, "https://fixture.invalid", true)
	id := f.publish(t, f.pkg(t, "1.0.0", "js", extensionScript, true), "")
	// Operator-controlled binary changed between trial and activation.
	if err := os.WriteFile(os.Getenv("LAIAI_ADAPTER_WORKER"), []byte("unsigned replacement"), 0700); err != nil {
		t.Fatal(err)
	}
	f.switchVersion(t, id, "activate", 0, 503)
	// Comparing with an approved historical version must never execute it.
	f.publish(t, f.pkg(t, "2.0.0", "mapping", "", false), id)
}

func TestAdapterAmbiguousTaskSubmission(t *testing.T) {
	var count atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"status":"accepted","unexpected":"synthetic-private"}`)
	}))
	defer upstream.Close()
	f := startExtensionFixture(t, upstream.URL, true)
	id := f.publish(t, f.taskPkg(t, "1.0.0"), "")
	f.switchVersion(t, id, "activate", 0, 200)
	body := map[string]any{"model": "fx-model", "content": []any{map[string]string{"type": "text", "text": "synthetic"}}}
	w, out := f.srv.do(t, "POST", "/v1/video/generations", f.apiKey, body)
	if w.Code != 202 || count.Load() != 1 || strings.Contains(w.Body.String(), "synthetic-private") {
		t.Fatalf("unknown acceptance was replayed or leaked (status %d, count %d)", w.Code, count.Load())
	}
	var task struct {
		RequestMetaJSON string
		UpstreamTaskID  string
	}
	if err := f.db.Table("tasks").Select("request_meta_json,upstream_task_id").Where("org_id=? AND task_id=?", f.org, out["id"]).Take(&task).Error; err != nil || task.UpstreamTaskID != "" || !strings.Contains(task.RequestMetaJSON, `"awaiting_callback_bind":true`) {
		t.Fatal("ambiguous acceptance did not enter confirmation")
	}
}

func TestExtensionSessionDoesNotSwitchDrivers(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/chat/completions" {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"result":{"text":"ok","stop":"stop"}}`)
	}))
	defer upstream.Close()
	f := startExtensionFixture(t, upstream.URL, false)
	digest := f.publish(t, f.pkg(t, "1.0.0", "mapping", "", false), "")
	f.switchVersion(t, digest, "activate", 0, 200)
	if w := f.chat(t, "session", textInput()); w.Code != 200 {
		t.Fatal("initial extension call rejected")
	}
	switchProvider := func(provider string) {
		if err := f.db.Exec("UPDATE channels SET provider=? WHERE id=?", provider, f.channel).Error; err != nil {
			t.Fatal(err)
		}
		f.srv.srv.invalidateCache(relay.KindChannel, "")
	}
	switchProvider("openai")
	if w := f.chat(t, "session", textInput()); w.Code == 200 || calls.Load() != 1 {
		t.Fatal("live adapter session escaped to a different driver")
	}
	// Losing the publisher key must not erase an existing session binding.
	prior := f.srv.srv.relay.Extensions
	t.Setenv("LAIAI_ADAPTER_PUBLIC_KEYS", "")
	f.srv.srv.relay.Extensions = relay.NewExtensionStore(f.db)
	if w := f.chat(t, "session", textInput()); w.Code == 200 || calls.Load() != 1 {
		t.Fatal("removed trust let a pinned session use a native driver")
	}
	if w := f.chat(t, "fresh", textInput()); w.Code != 200 || calls.Load() != 2 {
		t.Fatal("unrelated native session blocked by removed trust")
	}
	f.srv.srv.relay.Extensions = prior
	switchProvider("fixture")
	if err := f.db.Exec("UPDATE adapter_references SET expires_at=0 WHERE org_id=?", f.org).Error; err != nil {
		t.Fatal(err)
	}
	if w := f.chat(t, "session", textInput()); w.Code != 200 || calls.Load() != 3 {
		t.Fatal("expired session could not start over")
	}
}

func TestAdapterBindingReadback(t *testing.T) {
	f := startExtensionFixture(t, "https://fixture.invalid", false)
	path := fmt.Sprintf("/api/admin/extensions/binding?org_id=%d&channel_id=%d&model=fx-model&operation=chat.text", f.org, f.channel)
	if w, _ := f.srv.do(t, "GET", path, f.apiKey, nil); w.Code != http.StatusUnauthorized {
		t.Fatal("consumer key read operator binding")
	}
	if w, _ := f.srv.doAdmin(t, "GET", path+"&config_id=bad", nil); w.Code != http.StatusBadRequest {
		t.Fatal("malformed config fell back to the channel")
	}
	read := func(revision int, digest, previous string) {
		t.Helper()
		w, out := f.srv.doAdmin(t, "GET", path, nil)
		if w.Code != http.StatusOK || out["revision"] != float64(revision) || out["digest"] != digest ||
			out["previous_digest"] != previous || strings.Contains(w.Body.String(), "fixture.invalid") || strings.Contains(w.Body.String(), "upstream-key") {
			t.Fatalf("incorrect binding readback at revision %d (%d)", revision, w.Code)
		}
	}
	read(0, "", "")
	id := f.publish(t, f.pkg(t, "1.0.0", "mapping", "", false), "")
	f.switchVersion(t, id, "activate", 0, 200)
	read(1, id, "")
	f.switchVersion(t, id, "rollback", 1, 200)
	read(2, "", id)
}
