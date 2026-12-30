package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/relay"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const hotScripts = "../../../scripts/relay-conformance/hotspot"
const hotPrefix = "laiai:{dispatch}:v1:"

func hotRequire(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func hotSave(t *testing.T, dir, name string, data any) {
	t.Helper()
	body, err := json.Marshal(data)
	hotRequire(t, err)
	hotRequire(t, os.WriteFile(filepath.Join(dir, name+".json"), body, 0600))
}

func hotDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("LAIAI_PG_TEST_DSN")
	cfg, err := pgx.ParseConfig(dsn)
	if !strings.HasPrefix(dsn, "postgres") || err != nil || cfg.RuntimeParams["search_path"] != "" {
		t.Fatal("require an unscoped disposable LAIAI_PG_TEST_DSN URL")
	}
	local := func(s string) bool { return filepath.IsAbs(s) || net.ParseIP(s).IsLoopback() }
	if !local(cfg.Host) {
		t.Fatal("nonlocal test PG")
	}
	for _, fallback := range cfg.Fallbacks {
		if !local(fallback.Host) {
			t.Fatal("nonlocal test PG fallback")
		}
	}
	db := openIsolatedPGTestDB(t)
	pool, err := db.DB()
	hotRequire(t, err)
	pool.SetMaxOpenConns(16)
	pool.SetMaxIdleConns(8)
	_, err = migrate.Up(db, os.DirFS("../../../migrations"))
	hotRequire(t, err)
	hotRequire(t, db.Exec("INSERT INTO ext_settings(name,value) VALUES('email_verification_enabled','false') ON CONFLICT(name) DO UPDATE SET value=excluded.value").Error)
	return db
}

// The origin sees only a synthetic sequence number. It cannot tell which
// requests are slow or what latency the client is expected to observe.
type hotOrigin struct {
	cache   *redis.Client
	mu      sync.Mutex
	hits    []int
	peak    int64
	hotKey  string
	hotPeak int64
}

func (o *hotOrigin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Model    string
		Stream   bool
		Messages []struct{ Role, Content string }
	}
	if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" ||
		r.Header.Get("Authorization") != "Bearer sk-upstream-secret" ||
		json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&q) != nil ||
		q.Model != "test-model" || !q.Stream || len(q.Messages) != 1 || q.Messages[0].Role != "user" {
		w.WriteHeader(400)
		return
	}
	n, err := strconv.Atoi(q.Messages[0].Content)
	pipe := o.cache.Pipeline()
	total := pipe.ZCard(r.Context(), hotPrefix+"total")
	hot := pipe.ZCard(r.Context(), o.hotKey)
	_, readErr := pipe.Exec(r.Context())
	o.mu.Lock()
	o.hits = append(o.hits, n)
	o.peak = max(o.peak, total.Val())
	o.hotPeak = max(o.hotPeak, hot.Val())
	o.mu.Unlock()
	if err != nil || n <= 0 || readErr != nil || total.Val() == 0 {
		w.WriteHeader(500)
		return
	}
	select {
	case <-r.Context().Done():
		return
	case <-time.After(200 * time.Millisecond):
	}
	w.Header().Set("Content-Type", "text/event-stream")
	block := strings.Repeat("x", 8192)
	for i := 0; i < 16; i++ {
		if _, err := fmt.Fprintf(w, `data: {"id":"chatcmpl-%d","model":"test-model","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"%d/%d:%s"},"finish_reason":null}]}`+"\n\n", n, n, i, block); err != nil {
			return
		}
		w.(http.Flusher).Flush()
	}
	fmt.Fprintf(w, `data: {"id":"chatcmpl-%d","model":"test-model","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":16,"total_tokens":24}}`+"\n\ndata: [DONE]\n\n", n)
}

func hotSeed(t *testing.T, db *gorm.DB, options Options, url string) (map[string]string, map[string]uint64) {
	t.Helper()
	engine, srv := NewWithServer(db, options)
	defer srv.relay.StopInvalidations()
	app := &gin999{engine: engine, srv: srv}
	setupChannelAndPrice(t, app, url+"/v1")
	keys := map[string]string{}
	orgs := map[string]uint64{}
	for _, name := range []string{"A", "B", "C"} {
		key, id := seedUserWithCredit(t, app, "g4"+strings.ToLower(name)+"@example.test", "10000")
		keys[name], orgs[name] = key, uint64(id)
	}
	return keys, orgs
}

func hotProbe(t *testing.T, gateway *httptest.Server) map[string]int {
	t.Helper()
	result := map[string]int{}
	for _, path := range []string{"/readyz", "/healthz"} {
		res, err := gateway.Client().Get(gateway.URL + path)
		hotRequire(t, err)
		res.Body.Close()
		result[path] = res.StatusCode
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s returned %d", path, res.StatusCode)
		}
	}
	return result
}

func hotEvidence(t *testing.T, srv *Server, out string, origin *hotOrigin, probes []map[string]int) {
	t.Helper()
	var logs, attempts []map[string]any
	// Only export predicates computed with exact PG decimals. Keep the historic
	// log label distinct from the authenticated organization and ledger result.
	hotRequire(t, srv.db.Raw(`SELECT l.request_id, l.org_id, l.channel_id, l.attempts, l.status, l.status_code,
            l.upstream_error_code, l.cost_usd=0 AS zero_cost,
            h.status=2 AND h.captured_amount=0 AS released,
            NOT EXISTS (SELECT 1 FROM ledger_journal j WHERE j.hold_id=h.id AND j.delta<0) AS no_debit
        FROM logs l
        JOIN ledger_holds h ON h.idempotency_key='relay:'||l.request_id
        JOIN ledger_accounts a ON a.id=h.account_id AND a.org_id=l.org_id
        ORDER BY l.request_id`).Scan(&logs).Error)
	hotRequire(t, srv.db.Raw(`SELECT request_id, org_id, channel_id, attempt, status_code,
            terminal, delivery, error_family, released_us, first_content_us, last_write_us
        FROM invocation_attempts ORDER BY request_id, attempt`).Scan(&attempts).Error)
	var holds int64
	hotRequire(t, srv.db.Raw("SELECT count(*) FROM ledger_holds WHERE status=0").Scan(&holds).Error)
	var channel relay.Channel
	hotRequire(t, srv.db.First(&channel).Error)
	circuit, err := srv.relay.ReadCircuit(t.Context(), &channel)
	hotRequire(t, err)
	keys, err := origin.cache.Keys(t.Context(), hotPrefix+"*").Result()
	hotRequire(t, err)
	var leases int64
	for _, key := range keys {
		n, err := origin.cache.ZCard(t.Context(), key).Result()
		hotRequire(t, err)
		leases += n
	}
	hotSave(t, out, "logs", logs)
	hotSave(t, out, "attempts", attempts)
	hotSave(t, out, "upstream", origin.hits)
	hotSave(t, out, "health", map[string]any{
		"metrics": srv.relay.Metrics(), "probes": probes, "circuit": circuit,
		"leases": leases, "holds": holds, "channel": channel.ID,
		"peak": origin.peak, "hot_peak": origin.hotPeak,
	})
}

// TestG4Hotspot is deliberately opt-in. The external client and offline
// verifier use only the Python standard library. Never persist test keys.
func TestG4Hotspot(t *testing.T) {
	mode, out := os.Getenv("G4_HOT_MODE"), os.Getenv("G4_HOT_OUT")
	if mode == "" {
		t.Skip("set G4_HOT_MODE=smoke or full and G4_HOT_OUT to opt in")
	}
	if (mode != "smoke" && mode != "full") || !filepath.IsAbs(out) {
		t.Fatal("require smoke or full and an absolute unused output directory")
	}
	hotRequire(t, os.Mkdir(out, 0700))
	db := hotDatabase(t)
	origin := &hotOrigin{cache: testredis.Start(t)}
	if origin.cache.Options().Network != "unix" {
		t.Fatal("require private redis-server")
	}
	upstream := httptest.NewServer(origin)
	defer upstream.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	options := Options{AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Keyring: testKeyring(t), AuthRateBurst: 100, Log: log}
	keys, orgs := hotSeed(t, db, options, upstream.URL)
	origin.hotKey = fmt.Sprintf("%sorg:%d", hotPrefix, orgs["A"])
	options.Role = "gateway"
	options.RedisRateLimiter = origin.cache
	options.Recorder = invocation.NewRecorder(db, log)
	defer options.Recorder.Close()
	options.Capacity = admission.Policy{Total: 20, Org: 7, Long: 20, Target: 20, Shared: true, QueueMS: 100}
	options.MaxInflightRequests, options.ChannelMaxConcurrent = 20, 20
	engine, srv := NewWithServer(db, options)
	defer srv.relay.StopInvalidations()
	_, err := srv.relay.PinRoute(t.Context())
	hotRequire(t, err)
	gateway := httptest.NewUnstartedServer(engine)
	// Keep the TCP send buffer smaller than a stream, including on loopback.
	gateway.Config.ConnState = func(c net.Conn, s http.ConnState) {
		if s == http.StateNew {
			if err := c.(*net.TCPConn).SetWriteBuffer(16384); err != nil {
				t.Error(err)
			}
		}
	}
	gateway.Start()
	defer gateway.Close()
	before := hotProbe(t, gateway)
	if t.Failed() {
		t.FailNow()
	}
	rev, err := exec.Command("git", "rev-parse", "HEAD").Output()
	hotRequire(t, err)
	hotSave(t, out, "manifest", map[string]any{
		"mode": mode, "orgs": orgs, "policy": options.Capacity, "go": runtime.Version(),
		"commit": strings.TrimSpace(string(rev)), "procs": runtime.GOMAXPROCS(0),
		"platform": runtime.GOOS + "/" + runtime.GOARCH,
	})
	cfg, err := json.Marshal(map[string]any{"mode": mode, "out": out, "keys": keys, "port": gateway.Listener.Addr().(*net.TCPAddr).Port})
	hotRequire(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	driver := exec.CommandContext(ctx, "python3", "-I", "-B", hotScripts+"/client.py")
	driver.Stdin = bytes.NewReader(cfg)
	driver.Stderr = os.Stderr
	hotRequire(t, driver.Run())
	after := hotProbe(t, gateway)
	gateway.Close()
	upstream.Close()
	options.Recorder.Close()
	hotEvidence(t, srv, out, origin, []map[string]int{before, after})
	verify := exec.CommandContext(ctx, "python3", "-I", "-B", hotScripts+"/verify.py", out, "--record")
	verify.Stdout, verify.Stderr = os.Stdout, os.Stderr
	hotRequire(t, verify.Run())
}
