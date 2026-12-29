//go:build unix && g4restart

package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/testredis"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sys/unix"
	"gorm.io/gorm"
)

const soakScripts = "../../../scripts/relay-conformance/soak"

func soakDuration(mode, minutes string) time.Duration {
	if mode == "drill" {
		n, err := strconv.Atoi(minutes)
		if err == nil && n >= 15 && n <= 60 {
			return time.Duration(n) * time.Minute
		}
	} else if minutes == "" {
		switch mode {
		case "smoke":
			return 90 * time.Second
		case "24h":
			return 24 * time.Hour
		case "72h":
			return 72 * time.Hour
		}
	}
	return 0
}

type soakConfig struct {
	URL, Out string
	Keys     [2]string
	Duration time.Duration
}

func soakLoopback(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && u.User == nil && net.ParseIP(u.Hostname()).IsLoopback() && u.Port() != "" && u.RequestURI() == "/"
}

func soakFile(t *testing.T, out, name string) *json.Encoder {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(out, name+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	hotRequire(t, err)
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	return json.NewEncoder(f)
}

func soakSeed(t *testing.T, db *gorm.DB, opts Options, origin string) ([2]string, [2]uint64) {
	engine, srv := NewWithServer(db, opts)
	defer srv.StopInvalidations()
	app := &gin999{engine: engine, srv: srv}
	setupTaskEnv(t, app, db, origin)
	setupChannelAndPrice(t, app, origin+"/v1")
	setupRealtimeChannel(t, app, origin, "gpt-realtime")
	var keys [2]string
	var orgs [2]uint64
	for i, email := range []string{"soak-a@example.test", "soak-b@example.test"} {
		key, org := seedUserWithCredit(t, app, email, "5000")
		keys[i], orgs[i] = key, uint64(org)
	}
	r := mediaRig{db: db, policy: map[string]any{"org_ids": orgs, "models": map[string]any{"seedance-test": map[string]int{"create_rpm": 30}}}}
	r.configure(t)
	mediaSQL(t, db, `INSERT INTO ext_settings(name,value) VALUES ('advanced_custom_allow_private','true') ON CONFLICT(name) DO UPDATE SET value=excluded.value`)
	return keys, orgs
}

// Enumerating /dev/fd on Darwin can also return unused slots. Check each
// candidate after the directory has closed, excluding our own enumerator.
func soakFD(t *testing.T) int {
	path := "/dev/fd"
	if runtime.GOOS == "linux" {
		path = "/proc/self/fd"
	}
	entries, err := os.ReadDir(path)
	hotRequire(t, err)
	n := 0
	for _, e := range entries {
		fd, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			n++
		} else if err != unix.EBADF {
			t.Fatal(err)
		}
	}
	return n
}

func soakSample(t *testing.T, w *json.Encoder, started time.Time, cache *redis.Client) {
	runtime.GC()
	sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(sample)
	leases, err := cache.ZCard(t.Context(), hotPrefix+"total").Result()
	hotRequire(t, err)
	hotRequire(t, w.Encode(map[string]any{"at_ms": time.Since(started).Milliseconds(),
		"heap_live": sample[0].Value.Uint64(), "goroutines": runtime.NumGoroutine(), "fd": soakFD(t), "leases": leases}))
}

// Only the test driver (including the mock vendor) runs in the child.
// The ephemeral keys are passed through stdin. No DB environment is inherited.
func soakStart(t *testing.T, d time.Duration) (string, io.WriteCloser, <-chan error) {
	bin, err := os.Executable()
	hotRequire(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), d+90*time.Second)
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestG4Soak$", "-test.timeout="+(d+80*time.Second).String())
	cmd.Env = []string{"GIN_MODE=release", "GOMAXPROCS=2", "G4_SOAK_CHILD=1", "GORACE=halt_on_error=1 atexit_sleep_ms=0"}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	hotRequire(t, err)
	out, err := cmd.StdoutPipe()
	hotRequire(t, err)
	hotRequire(t, cmd.Start())
	done := make(chan error, 1)
	t.Cleanup(func() { cancel(); _ = in.Close(); <-done })
	input := bufio.NewReader(out)
	line, err := input.ReadBytes('\n')
	go func() {
		defer close(done)
		// Bound child diagnostics and consume stdout before Wait closes the pipe.
		report, _ := io.ReadAll(io.LimitReader(input, 8192))
		_, _ = io.Copy(io.Discard, input)
		err := cmd.Wait()
		if err != nil {
			_, _ = os.Stderr.Write(report)
		}
		done <- err
	}()
	hotRequire(t, err)
	var raw string
	hotRequire(t, json.Unmarshal(line, &raw))
	if !soakLoopback(raw) {
		t.Fatal("require loopback mock origin")
	}

	return raw, in, done
}

func soakRevision(t *testing.T) string {
	t.Helper()
	rev, err := exec.Command("git", "rev-parse", "HEAD").Output()
	hotRequire(t, err)
	dirty, err := exec.Command("git", "status", "--porcelain", "--untracked-files=normal").Output()
	hotRequire(t, err)
	if len(dirty) != 0 {
		t.Fatal("soak requires a clean worktree")
	}
	return strings.TrimSpace(string(rev))
}

func TestG4Soak(t *testing.T) {
	if os.Getenv("G4_SOAK_CHILD") == "1" {
		soakDrive(t)
		return
	}
	mode, out := os.Getenv("G4_SOAK_MODE"), os.Getenv("G4_SOAK_OUT")
	if mode == "" {
		t.Skip("G4 soak requires explicit mode and fresh output directory")
	}
	d := soakDuration(mode, os.Getenv("G4_SOAK_MINUTES"))
	if d == 0 || !filepath.IsAbs(out) || !g4LocalDSN(os.Getenv("LAIAI_PG_TEST_DSN")) {
		t.Fatal("require explicit soak profile, absolute output path and disposable PG16 socket")
	}
	if ddl, ok := t.Deadline(); ok && time.Until(ddl) < d+2*time.Minute {
		t.Fatal("test timeout must allow setup and drain")
	}
	if runtime.Version() != "go1.26.10" || runtime.GOMAXPROCS(0) != 2 {
		t.Fatal("soak requires go1.26.10 and GOMAXPROCS=2")
	}
	rev := soakRevision(t)
	hotRequire(t, os.Mkdir(out, 0700))
	db := hotDatabase(t)
	schema := g4One[string](t, db, "SELECT current_schema()")
	g4CheckPG(t, db, schema)
	// Fail before injecting load if schema drift makes a later audit impossible.
	for _, query := range []string{soakDrainSQL, soakAttemptsSQL, soakFailureSQL} {
		hotRequire(t, db.Exec("EXPLAIN "+query).Error)
	}
	cache := testredis.Start(t)
	if cache.Options().Network != "unix" {
		t.Fatal("require private redis-server")
	}
	origin, in, done := soakStart(t, d)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	opts := Options{Role: "all", AuthSecret: testSecret, AdminToken: []byte(testAdminToken), Keyring: testKeyring(t), AuthRateBurst: 100, Log: log}
	keys, orgs := soakSeed(t, db, opts, origin)
	opts.RedisRateLimiter = cache
	opts.Capacity = admission.Policy{Total: 12, Org: 8, Target: 8, Shared: true, WSConnections: 2, WSResponses: 2, Media: 4, Poll: 2}
	opts.MaxInflightRequests, opts.ChannelMaxConcurrent = 12, 8
	opts.Recorder = invocation.NewRecorder(db, log)
	defer opts.Recorder.Close()
	engine, srv := NewWithServer(db, opts)
	defer srv.StopInvalidations()
	defer srv.taskService.Client.CloseIdleConnections()
	_, err := srv.relay.PinRoute(t.Context())
	hotRequire(t, err)
	var active atomic.Int64
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active.Add(1)
		defer active.Add(-1)
		engine.ServeHTTP(w, r)
	}))
	defer gateway.Close()
	hotProbe(t, gateway)
	if t.Failed() {
		t.FailNow()
	}
	stop, pollDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(pollDone)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				srv.taskService.PollOnce(t.Context())
			}
		}
	}()
	stopPoll := func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
		<-pollDone
	}
	defer stopPoll()
	hotSave(t, out, "manifest", map[string]any{"mode": mode, "seconds": int(d.Seconds()), "orgs": orgs,
		"pid": os.Getpid(), "go": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH, "procs": runtime.GOMAXPROCS(0),
		"commit": rev, "dirty": false, "capacity": opts.Capacity,
		"scope": "test server + gateway + worker + recorder + sampler", "start": time.Now().UTC()})
	samples := soakFile(t, out, "samples")
	interval := 5 * time.Second
	if d >= 24*time.Hour {
		interval = 30 * time.Second
	}
	started := time.Now()
	hotRequire(t, json.NewEncoder(in).Encode(soakConfig{gateway.URL, out, keys, d}))
	hotRequire(t, in.Close())
	var stopped error
sampling:
	for offset := 2500 * time.Millisecond; offset < d; offset += interval {
		select {
		case err := <-done:
			stopped = fmt.Errorf("driver exited before scheduled sample at %v: %v", offset, err)
			break sampling
		case <-time.After(time.Until(started.Add(offset))):
			soakSample(t, samples, started, cache)
		}
	}
	if stopped == nil {
		stopped = <-done
	}
	elapsed := time.Since(started)
	if stopped == nil {
		hotProbe(t, gateway)
	} else {
		// Never promote an interrupted run, even if drain later succeeds.
		hotSave(t, out, "failed", map[string]any{"stage": "driver", "elapsed_ms": elapsed.Milliseconds()})
	}
	srv.BeginDrain()
	stopPoll()
	gateway.Close()
	// Hijacked WebSockets are not joined by net/http shutdown.
	for end := time.Now().Add(5 * time.Second); active.Load() > 0 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	srv.CloseUsageCoalescer()
	opts.Recorder.Close()
	if stopped != nil {
		soakFailure(t, out, db)
	}
	soakEvidence(t, out, db, cache, srv.relay.Metrics(), active.Load(), elapsed)
	hotRequire(t, stopped)
	if soakRevision(t) != rev {
		t.Fatal("checkout changed during soak")
	}
	verify := exec.CommandContext(t.Context(), "python3", "-I", "-B", soakScripts+"/verify.py", out, "--record", "--expected-commit", rev)
	verify.Stdout, verify.Stderr = os.Stdout, os.Stderr
	hotRequire(t, verify.Run())
}
