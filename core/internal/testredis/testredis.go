// Package testredis creates a disposable, test-owned Redis instance. Production
// addresses and credentials are neither consulted nor inherited by the process.
package testredis

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// Start prefers an installed Redis on a private Unix socket. Only a missing
// executable falls back to miniredis. Real startup failures fail the test.
func Start(t testing.TB) *redis.Client {
	t.Helper()
	opts := &redis.Options{MaxRetries: -1, DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second}
	binary, err := exec.LookPath("redis-server")
	if err != nil {
		m := miniredis.RunT(t)
		opts.Addr = m.Addr()
		// miniredis deliberately freezes TTLs unless advanced by its caller.
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			tick := time.NewTicker(25 * time.Millisecond)
			defer tick.Stop()
			last := time.Now()
			for {
				select {
				case <-stop:
					return
				case now := <-tick.C:
					m.FastForward(now.Sub(last))
					last = now
				}
			}
		}()
		t.Cleanup(func() { close(stop); <-done })
	} else {
		// Test names and macOS TMPDIR routinely exceed sockaddr_un.sun_path.
		dir, e := os.MkdirTemp("/tmp", "laiai-redis-")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(dir); err != nil {
				t.Error(err)
			}
		})
		opts.Network, opts.Addr = "unix", filepath.Join(dir, "socket")
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, binary, "--port", "0", "--unixsocket", opts.Addr, "--unixsocketperm", "700", "--daemonize", "no", "--save", "", "--appendonly", "no", "--dir", dir)
		cmd.Env = []string{"HOME=" + dir}
		cmd.Dir = dir
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	}
	cli := redis.NewClient(opts)
	t.Cleanup(func() { _ = cli.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	for {
		if err := cli.Ping(ctx).Err(); err == nil {
			return cli
		} else if ctx.Err() != nil {
			t.Fatalf("isolated Redis failed to start: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
