//go:build unix && g4restart && g4deps

package server

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const depPGSocket = ".s.PGSQL.55432"

func depDSN(dir string) string {
	return "postgres://g4test@/postgres?host=" + dir + "&port=55432&sslmode=disable"
}

func depTemp(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "laiai-relay-test.")
	hotRequire(t, err)
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	return root
}

// Never connect to an inherited server. Run postgres in the foreground,
// keep its process handle and verify its PID before the first connection.
func depPG(t *testing.T) string {
	t.Helper()
	if os.Getenv("LAIAI_PG_TEST_DSN") != "" {
		t.Fatal("G4_ERROR caller-supplied PG addresses are not supported")
	}
	root := depTemp(t)
	data := filepath.Join(root, "data")
	env := []string{"HOME=" + root, "LC_ALL=C", "PATH=" + os.Getenv("PATH")}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	init := exec.CommandContext(ctx, "initdb", "-D", data, "-U", "g4test", "--auth-local=trust", "--auth-host=reject", "--no-locale", "--encoding=UTF8", "--no-sync")
	init.Dir, init.Env = root, env
	if out, err := init.CombinedOutput(); err != nil {
		t.Fatalf("G4_ERROR initdb: %v %s", err, out)
	}
	pg := exec.Command("postgres", "-D", data, "-k", root, "-p", "55432", "-c", "listen_addresses=", "-c", "log_min_error_statement=panic")
	pg.Dir, pg.Env = root, env
	hotRequire(t, pg.Start())
	done := make(chan error, 1)
	go func() { done <- pg.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = pg.Process.Signal(os.Interrupt)
		select {
		case err := <-done:
			if err != nil {
				t.Error("G4_ERROR PG shutdown", err)
			}
		case <-time.After(10 * time.Second):
			_ = pg.Process.Kill()
			<-done
			t.Error("G4_ERROR PG failed to stop cleanly")
		}
	})
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("G4_ERROR PG startup timed out")
		case err := <-done:
			t.Fatal("G4_ERROR PG exited early", err)
		case <-tick.C:
			pidFile, err := os.ReadFile(filepath.Join(data, "postmaster.pid"))
			if err != nil || !strings.HasSuffix(strings.TrimSpace(string(pidFile)), "ready") {
				continue
			}
			if strings.SplitN(string(pidFile), "\n", 2)[0] != strconv.Itoa(pg.Process.Pid) || !g4LocalDSN(depDSN(root)) {
				t.Fatal("G4_ERROR unexpected PG socket owner")
			}
			t.Setenv("LAIAI_PG_TEST_DSN", depDSN(root))
			g4CheckPG(t, openPGTestPool(t, depDSN(root)), "")
			return filepath.Join(root, depPGSocket)
		}
	}
}

// Disconnect both established pool connections and subsequent dials while
// keeping the real stores, observation connections and counters untouched.
type depLink struct {
	mu      sync.Mutex
	peers   map[net.Conn]net.Conn
	down    bool
	refused int
	wg      sync.WaitGroup
}

func depProxy(t *testing.T, local, remote string) *depLink {
	t.Helper()
	listener, err := net.Listen("unix", local)
	hotRequire(t, err)
	link := &depLink{peers: make(map[net.Conn]net.Conn)}
	link.wg.Go(func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			link.mu.Lock()
			if link.down {
				link.refused++
				link.mu.Unlock()
				client.Close()
				continue
			}
			upstream, err := net.DialTimeout("unix", remote, time.Second)
			if err != nil {
				link.mu.Unlock()
				client.Close()
				t.Errorf("G4_ERROR test proxy dial: %v", err)
				continue
			}
			link.peers[client] = upstream
			link.mu.Unlock()
			link.wg.Go(func() { link.forward(client, upstream) })
		}
	})
	t.Cleanup(func() {
		listener.Close()
		link.cut()
		link.wg.Wait()
	})
	return link
}

func (p *depLink) forward(client, upstream net.Conn) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		io.Copy(client, upstream)
		client.Close()
	}()
	io.Copy(upstream, client)
	client.Close()
	upstream.Close()
	<-done
	p.mu.Lock()
	delete(p.peers, client)
	p.mu.Unlock()
}

func (p *depLink) cut() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = true
	p.refused = 0
	for client, upstream := range p.peers {
		client.Close()
		upstream.Close()
	}
	return len(p.peers)
}

func (p *depLink) restore() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = false
	return p.refused
}
