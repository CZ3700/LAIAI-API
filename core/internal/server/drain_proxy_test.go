package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Use the real project Caddyfile, replacing only dynamic DNS resolution
// with the loopback addresses owned by this test. The admin socket, config
// storage and all fixture traffic are private to this test process.
func testCaddy(t *testing.T, first, second string) (string, func()) {
	t.Helper()
	return testCaddyPlanes(t, first, second, "")
}

func testCaddyPlanes(t *testing.T, first, second, control string) (string, func()) {
	t.Helper()
	bin, err := exec.LookPath("caddy")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../../infra/Caddyfile")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "lc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	admin := "unix/" + filepath.Join(dir, "admin.sock")
	cfg := filepath.Join(dir, "Caddyfile")
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	url := "http://" + addr
	text := strings.Replace(string(raw), "\n{\n", "\n{\n\tadmin "+admin+"\n\tpersist_config off\n", 1)
	text = strings.Replace(text, "{$LAIAI_DOMAIN} {", url+" {\n\tbind 127.0.0.1", 1)
	resolve := regexp.MustCompile("(?m)^[\\t ]*dynamic a \\{[^\\n]*\\n(?:[^\\n]*\\n)*?[\\t ]*\\}$")
	if n := len(resolve.FindAllString(text, -1)); n != 2 {
		t.Fatalf("expected two dynamic resolver blocks, got %d", n)
	}
	dynamic := func(up string) string {
		if !strings.HasPrefix(up, "http://127.0.0.1:") {
			t.Fatal("loopback required")
		}
		host, port, err := net.SplitHostPort(strings.TrimPrefix(up, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("\t\tdynamic a {\n\t\t\tname %s\n\t\t\tport %s\n\t\t\trefresh 5s\n\t\t}", host, port)
	}
	write := func(up string) {
		body := resolve.ReplaceAllStringFunc(text, func(block string) string {
			if control != "" && strings.Contains(block, "LAIAI_ADMIN_UPSTREAM") {
				return dynamic(control)
			}
			return dynamic(up)
		})
		if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	command := func(ctx context.Context, op string, extra ...string) *exec.Cmd {
		args := append([]string{op, "--config", cfg, "--adapter", "caddyfile"}, extra...)
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = []string{"HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "XDG_DATA_HOME=" + dir, "GOMAXPROCS=2", "CADDY_ADMIN=" + admin}
		cmd.Dir = dir
		return cmd
	}
	write(first)
	log, err := os.Create(filepath.Join(dir, "proxy.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	cmd := command(context.Background(), "run")
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		if t.Failed() {
			data, _ := os.ReadFile(log.Name())
			t.Logf("proxy diagnostics: %.2200s", data)
		}
	})
	probe := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 300 * time.Millisecond}
	for end := time.Now().Add(4 * time.Second); ; {
		if resp, e := probe.Get(url + "/healthz"); e == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("proxy startup timed out")
		}
		select {
		case <-done:
			t.Fatal("proxy stopped")
		case <-time.After(20 * time.Millisecond):
		}
	}
	return url, func() {
		write(second)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if o, e := command(ctx, "reload", "--address", admin).CombinedOutput(); e != nil {
			t.Fatalf("Caddy reload %v %.300s", e, o)
		}
	}
}

func TestE09Proxy(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getenv("LAIAI_TEST_CADDY") != "1" {
		t.Skip("local Caddy acceptance is opt-in")
	}
	t.Run("cutover", func(t *testing.T) { drainInFlight(t, testCaddy) })
	t.Run("accepted post is never replayed", func(t *testing.T) {
		var received atomic.Int32
		endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/healthz" {
				return
			}
			b, _ := io.ReadAll(r.Body)
			if string(b) != "one job" {
				t.Errorf("unexpected request length %d", len(b))
			}
			received.Add(1)
			c, _, e := w.(http.Hijacker).Hijack()
			if e != nil {
				t.Error(e)
				return
			}
			c.Close()
		}))
		t.Cleanup(endpoint.Close)
		proxy, _ := testCaddy(t, endpoint.URL, endpoint.URL)
		req, _ := http.NewRequest("POST", proxy+mediaPath, strings.NewReader("one job"))
		req.Header.Set("Idempotency-Key", "client-supplied")
		res, err := (&http.Client{Timeout: 7 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode < 500 || received.Load() != 1 {
			t.Fatalf("status %d upstream count %d", res.StatusCode, received.Load())
		}
	})
	t.Run("cancel upload download and websocket", func(t *testing.T) {
		canceled := make(chan struct{}, 2)
		stop := make(chan struct{})
		payload := bytes.Repeat([]byte("1234567890"), 220000)
		fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/healthz":
				return
			case "/v1/socket":
				conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				kind, b, err := conn.ReadMessage()
				if err == nil {
					_ = conn.WriteMessage(kind, b)
				}
			case "/v1/transfer":
				b, _ := io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Write(b)
			case "/v1/stream":
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: first\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					canceled <- struct{}{}
				case <-stop:
				}
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(fixture.Close)
		defer close(stop)
		proxy, _ := testCaddy(t, fixture.URL, fixture.URL)
		for _, url := range []string{fixture.URL, proxy} {
			cli := &http.Client{Timeout: 4 * time.Second}
			resp, err := cli.Post(url+"/v1/transfer", "application/octet-stream", bytes.NewReader(payload))
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || !bytes.Equal(b, payload) {
				t.Fatalf("transfer length=%d err=%v", len(b), err)
			}
			conn, _, err := websocket.DefaultDialer.Dial(wsURL(url, "/v1/socket"), nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			if err = conn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
				conn.Close()
				t.Fatal(err)
			}
			_, got, err := conn.ReadMessage()
			conn.Close()
			if err != nil || string(got) != "ping" {
				t.Fatalf("ws echo %v", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			req, _ := http.NewRequestWithContext(ctx, "POST", url+"/v1/stream", nil)
			resp, err = cli.Do(req)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			first := make([]byte, len("data: first\n\n"))
			_, err = io.ReadFull(resp.Body, first)
			cancel()
			resp.Body.Close()
			if err != nil || string(first) != "data: first\n\n" {
				t.Fatalf("stream %q %v", first, err)
			}
			select {
			case <-canceled:
			case <-time.After(1500 * time.Millisecond):
				t.Fatal("client cancellation did not reach the gateway")
			}
		}
	})
}
