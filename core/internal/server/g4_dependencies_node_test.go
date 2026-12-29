//go:build unix && g4restart && g4deps

package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/redis/go-redis/v9"
)

type depConfig struct {
	Dir, Schema string
	Parent      int
}

// Both gateway processes retain their original clients across the outage.
// The parent owns the private sockets and only drives worker ticks via HTTP.
func depServe(t *testing.T) {
	var cfg depConfig
	if json.NewDecoder(os.Stdin).Decode(&cfg) != nil || cfg.Parent != os.Getppid() ||
		!g4LocalDSN(depDSN(cfg.Dir)) || !g4Schema.MatchString(cfg.Schema) {
		t.Fatal("G4_ERROR child scope")
	}
	socket := filepath.Join(cfg.Dir, "redis.sock")
	if st, err := os.Lstat(socket); err != nil || st.Mode()&os.ModeSocket == 0 {
		t.Fatal("G4_ERROR missing Redis proxy")
	}
	db := openPGTestPool(t, depDSN(cfg.Dir)+"&search_path="+cfg.Schema)
	backend := g4CheckPG(t, db, cfg.Schema)
	cli := redis.NewClient(&redis.Options{Network: "unix", Addr: socket, MaxRetries: -1,
		DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second})
	defer cli.Close()
	hotRequire(t, cli.Ping(t.Context()).Err())
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	rec := invocation.NewRecorder(db, log)
	defer rec.Close()
	engine, srv := NewWithServer(db, Options{Role: "all", AuthSecret: testSecret, Keyring: testKeyring(t),
		Recorder: rec, Log: log, RedisRateLimiter: cli, Capacity: admission.Policy{Total: 4, Org: 2, Media: 2, Poll: 2, Shared: true}})
	defer srv.relay.StopInvalidations()
	_, err := srv.relay.PinRoute(t.Context())
	hotRequire(t, err)
	secret := rand.Text()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-G4-Session") != secret {
			w.WriteHeader(404)
			return
		}
		r.Header.Del("X-G4-Session")
		switch r.URL.Path {
		case "/_g4/poll":
			srv.taskService.PollOnce(r.Context())
			w.WriteHeader(204)
		case "/_g4/deliver":
			srv.taskService.DeliverOnce(r.Context(), 4)
			w.WriteHeader(204)
		default:
			engine.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	hotRequire(t, json.NewEncoder(os.Stdout).Encode(g4Server{URL: server.URL, Session: secret, Backend: backend}))
	io.Copy(io.Discard, os.Stdin)
	server.CloseClientConnections()
}

func depStart(t *testing.T, cfg depConfig) *g4Child {
	t.Helper()
	bin, err := os.Executable()
	hotRequire(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestG4Dependencies$", "-test.timeout=45s")
	cmd.Env = []string{"G4_DEPS_CHILD=1", "GOMAXPROCS=2", "GIN_MODE=release", "PGPASSFILE=" + os.DevNull, "GORACE=halt_on_error=1 atexit_sleep_ms=0"}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		cancel()
		t.Fatal("G4_ERROR starting gateway")
	}
	child := &g4Child{cmd: cmd, stdin: in, cancel: cancel}
	t.Cleanup(func() {
		if err := child.close(); err != nil {
			t.Error("G4_ERROR gateway exit", err)
		}
	})
	hotRequire(t, json.NewEncoder(in).Encode(cfg))
	hotRequire(t, json.NewDecoder(out).Decode(&child.g4Server))
	u, err := url.Parse(child.URL)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() ||
		child.Session == "" || child.Backend <= 0 {
		t.Fatal("G4_ERROR gateway handshake")
	}
	return child
}
