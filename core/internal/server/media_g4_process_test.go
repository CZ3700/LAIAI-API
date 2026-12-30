//go:build unix && g4restart

package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gorm.io/gorm"
)

// The normal server tests accept general test DSNs. SIGKILL and clock
// injection are opt-in and only allowed on a private socket under /tmp.
var (
	g4SocketDir = regexp.MustCompile("^/tmp/laiai-relay-test[.][A-Za-z0-9]+$")
	g4Schema    = regexp.MustCompile("^laiai_pg_test_[0-9]+$")
)

func g4LocalDSN(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "postgres" || u.Host != "" || u.Path != "/postgres" ||
		u.Fragment != "" || u.User == nil || u.User.Username() == "" {
		return false
	}
	if _, password := u.User.Password(); password {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 3 || len(q["host"]) != 1 || len(q["port"]) != 1 ||
		len(q["sslmode"]) != 1 || q.Get("sslmode") != "disable" {
		return false
	}
	host := q.Get("host")
	port, err := strconv.ParseUint(q.Get("port"), 10, 16)
	if err != nil || port == 0 || !g4SocketDir.MatchString(host) {
		return false
	}
	dir, err := os.Lstat(host)
	if err != nil || !dir.IsDir() || dir.Mode().Perm() != 0700 || dir.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return false
	}
	sock, err := os.Lstat(filepath.Join(host, ".s.PGSQL."+q.Get("port")))
	return err == nil && sock.Mode()&os.ModeSocket != 0 && sock.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid())
}

func g4CheckPG(t *testing.T, db *gorm.DB, schema string) int {
	t.Helper()
	var pid int
	stmt := `SELECT pg_backend_pid() WHERE current_database()='postgres' AND inet_server_addr() IS NULL
		AND current_setting('server_version_num')::int / 10000=16 AND current_setting('listen_addresses')=''`
	var args []any
	if schema != "" {
		if !g4Schema.MatchString(schema) {
			t.Fatal("G4_ERROR invalid test schema")
		}
		stmt += " AND current_schema()=? AND current_setting('search_path')=? AND to_regclass('task_runs') IS NOT NULL"
		args = []any{schema, schema}
	}
	if err := db.Raw(stmt, args...).Scan(&pid).Error; err != nil || pid <= 0 {
		t.Fatal("G4_ERROR isolated PG16 schema check failed")
	}
	return pid
}

type g4Server struct {
	URL, Session string
	Backend      int
}

// A fresh test binary bootstraps real router, scheduler, recorder and keyring.
// Only the test parent knows the per-process loopback transport nonce. EOF
// on the inherited pipe stops serving even if the parent itself disappears.
func g4Serve(t *testing.T) {
	var cfg struct{ DSN, Schema string }
	if json.NewDecoder(os.Stdin).Decode(&cfg) != nil || !g4LocalDSN(cfg.DSN) ||
		!g4Schema.MatchString(cfg.Schema) {
		t.Fatal("G4_ERROR invalid child scope")
	}
	db := openPGTestPool(t, cfg.DSN+"&search_path="+cfg.Schema)
	backend := g4CheckPG(t, db, cfg.Schema)
	app := mediaServer(t, db, "all")
	svc := app.srv.taskService
	svc.Client.Timeout = 500 * time.Millisecond
	token := rand.Text()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-G4-Session") != token {
			w.WriteHeader(404)
			return
		}
		r.Header.Del("X-G4-Session")
		switch r.URL.Path {
		case "/_g4/poll":
			svc.PollOnce(r.Context())
			w.WriteHeader(204)
		case "/_g4/deliver":
			svc.DeliverOnce(r.Context(), 4)
			w.WriteHeader(204)
		default:
			app.engine.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	if err := json.NewEncoder(os.Stdout).Encode(g4Server{server.URL, token, backend}); err != nil {
		t.Fatal("G4_ERROR parent unavailable")
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	server.CloseClientConnections()
}

type g4Child struct {
	g4Server
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	cancel context.CancelFunc
}

func g4Start(t *testing.T, schema string, parentBackend int) *g4Child {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal("G4_ERROR no test binary")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestG4MediaRestart$", "-test.timeout=45s")
	// A race in a child must abort immediately, even if the scenario
	// would otherwise kill that process before normal race reporting.
	cmd.Env = []string{"G4_CHILD=1", "GOMAXPROCS=2", "GIN_MODE=release", "GORACE=halt_on_error=1 atexit_sleep_ms=0"}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal("G4_ERROR opening child input")
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		cancel()
		t.Fatal("G4_ERROR starting child")
	}
	child := &g4Child{cmd: cmd, stdin: in, cancel: cancel}
	cfg := map[string]string{"DSN": os.Getenv("LAIAI_PG_TEST_DSN"), "Schema": schema}
	if json.NewEncoder(in).Encode(cfg) != nil || json.NewDecoder(out).Decode(&child.g4Server) != nil ||
		child.Session == "" || child.Backend <= 0 || child.Backend == parentBackend {
		child.close()
		t.Fatal("G4_ERROR child handshake")
	}
	u, err := url.Parse(child.URL)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() {
		child.close()
		t.Fatal("G4_ERROR non-loopback child")
	}
	return child
}

func (c *g4Child) close() error {
	if c == nil || c.cmd.ProcessState != nil {
		return nil
	}
	defer c.cancel()
	_ = c.stdin.Close()
	return c.cmd.Wait()
}

func (c *g4Child) crash(t *testing.T) {
	t.Helper()
	// Keep stdin open during the kill. An earlier exit, timeout or EOF
	// shutdown must never be counted as an injected process crash.
	if c.cmd.Process.Kill() != nil {
		t.Fatal("G4_ERROR child already exited")
	}
	_ = c.cmd.Wait()
	c.cancel()
	status, ok := c.cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatal("G4_ERROR wrong child termination")
	}
}

type g4Response struct {
	status int
	body   []byte
}

var g4Client = &http.Client{
	Timeout:       8 * time.Second,
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c *g4Child) request(method, path, key, idem, body string) g4Response {
	req, err := http.NewRequest(method, c.URL+path, strings.NewReader(body))
	if err != nil {
		return g4Response{}
	}
	req.Header.Set("X-G4-Session", c.Session)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	res, err := g4Client.Do(req)
	if err != nil {
		return g4Response{}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return g4Response{status: res.StatusCode}
	}
	return g4Response{res.StatusCode, data}
}

func (r g4Response) check(t *testing.T, status int) []byte {
	t.Helper()
	if r.status != status {
		t.Fatalf("G4_ERROR HTTP %d, expected %d", r.status, status)
	}
	return r.body
}

func (r g4Response) object(t *testing.T, status int) map[string]any {
	t.Helper()
	var out map[string]any
	if json.Unmarshal(r.check(t, status), &out) != nil || out == nil {
		t.Fatal("G4_ERROR invalid client response")
	}
	return out
}

func (c *g4Child) step(t *testing.T, action string) {
	t.Helper()
	c.request("POST", "/_g4/"+action, "", "", "").check(t, 204)
}
