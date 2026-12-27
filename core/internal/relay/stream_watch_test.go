package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
)

func TestR07HeaderThenStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, rec := newSSECtx()
		pr, pw := io.Pipe()
		defer pw.Close()
		begin := time.Now()
		time.Sleep(10 * time.Millisecond)
		cfg := streamRuntimeCfg{firstProgress: 140 * time.Millisecond, chunkIdle: time.Second, maxDuration: 2 * time.Second, heartbeatEvery: time.Second}
		c.Request = c.Request.WithContext(withStreamRuntime(t.Context(), cfg))
		exited := make(chan struct{})
		go func() {
			defer close(exited)
			for i := 0; i < 30; i++ {
				if _, err := io.WriteString(pw, ": ping\n\n"); err != nil {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			pw.Close()
		}()
		_, _, err := (openaiAdapter{}).pipeSSE(c, pr)
		if !errors.Is(err, errFirstProgress) || time.Since(begin) != 150*time.Millisecond || rec.Body.Len() != 0 {
			t.Fatalf("first progress=%v err=%v bytes=%d", time.Since(begin), err, rec.Body.Len())
		}
		<-exited
	})
	synctest.Test(t, func(t *testing.T) {
		c, _ := newSSECtx()
		pr, pw := io.Pipe()
		c.Request = c.Request.WithContext(withStreamRuntime(t.Context(), streamRuntimeCfg{firstProgress: 50 * time.Millisecond, chunkIdle: 60 * time.Millisecond, maxDuration: time.Second}))
		go func() {
			defer pw.Close()
			for i := 0; i < 10; i++ {
				if _, err := io.WriteString(pw, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"r\"}}]}\n\n"); err != nil {
					return
				}
				time.Sleep(40 * time.Millisecond)
			}
			_, _ = io.WriteString(pw, matrixDelta+matrixFinish+matrixDone)
		}()
		if _, _, err := (openaiAdapter{}).pipeSSE(c, pr); err != nil {
			t.Fatalf("reasoning progress interrupted: %v", err)
		}
	})
}

type blockedWriter struct {
	gin.ResponseWriter
	deadline time.Time
}

func (w *blockedWriter) SetWriteDeadline(d time.Time) error { w.deadline = d; return nil }
func (w *blockedWriter) Write(_ []byte) (int, error) {
	if w.deadline.IsZero() {
		return 0, errors.New("missing write timeout")
	}
	time.Sleep(max(time.Until(w.deadline), 0))
	return 0, context.DeadlineExceeded
}
func (w *blockedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestR07SlowConsumerIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	synctest.Test(t, func(t *testing.T) {
		for round := range 100 {
			c, _ := newSSECtx()
			wire := newWireWriter(&blockedWriter{ResponseWriter: c.Writer}, 2*time.Second)
			c.Writer = wire
			start := time.Now()
			finished := make(chan error, 1)
			go func() {
				_, _, err := (openaiAdapter{}).pipeSSE(c, io.NopCloser(strings.NewReader(matrixDelta+matrixDone)))
				finished <- err
			}()
			synctest.Wait()
			good := 0
			for range 99 {
				fast, out := newSSECtx()
				_, _, err := (openaiAdapter{}).pipeSSE(fast, io.NopCloser(strings.NewReader(matrixDelta+matrixFinish+matrixDone)))
				if err == nil && strings.Count(out.Body.String(), "[DONE]") == 1 {
					good++
				}
			}
			if time.Since(start) > 250*time.Millisecond || good != 99 {
				t.Fatalf("round %d: normal requests held up: %d", round, good)
			}
			if err := <-finished; !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2250*time.Millisecond || time.Since(start) < 2*time.Second {
				t.Fatalf("write deadline: %v after %v", err, time.Since(start))
			}
			if largeEventsInUse.Load() != 0 {
				t.Fatalf("retained large events after round %d", round)
			}
		}
	})
}

func TestR07WireTimeoutOnRealTCP(t *testing.T) {
	t.Run("plain", func(t *testing.T) { checkStalledTransport(t, false) })
	t.Run("TLS", func(t *testing.T) { checkStalledTransport(t, true) })
}

func checkStalledTransport(t *testing.T, secure bool) {
	gin.SetMode(gin.TestMode)
	server := gin.New()
	done := make(chan error, 1)
	server.GET("/stream", func(c *gin.Context) {
		wire := trackWire(c)
		wire.timeout = 150 * time.Millisecond
		defer wire.idle()
		payload := make([]byte, 64<<10)
		for range 512 {
			_, err := wire.Write(payload)
			if err != nil {
				done <- err
				return
			}
			wire.Flush()
			if wire.writeErr != nil {
				done <- wire.writeErr
				return
			}
		}
		done <- errors.New("client unexpectedly consumed the whole 32 MiB")
	})
	server.GET("/fast", func(c *gin.Context) { c.String(200, "ok") })
	srv := httptest.NewUnstartedServer(server)
	srv.Config.ConnState = func(conn net.Conn, state http.ConnState) {
		if state == http.StateNew {
			if tc, ok := conn.(*tls.Conn); ok {
				conn = tc.NetConn()
			}
			if tcp, ok := conn.(*net.TCPConn); ok {
				_ = tcp.SetWriteBuffer(4096)
			}
		}
	}
	if secure {
		srv.StartTLS()
	} else {
		srv.Start()
	}
	defer srv.Close()
	slow, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	_ = slow.(*net.TCPConn).SetReadBuffer(1024)
	if secure {
		cfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		cfg.ServerName = "example.com"
		slow = tls.Client(slow, cfg)
	}
	if _, err := io.WriteString(slow, "GET /stream HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for range 8 {
		resp, err := srv.Client().Get(srv.URL + "/fast")
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(data) != "ok" {
			t.Fatal(string(data))
		}
	}
	select {
	case err := <-done:
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatalf("deadline not enforced: %v", err)
		}
		t.Logf("stalled TCP writer released after %s", time.Since(start))
	case <-time.After(2250 * time.Millisecond):
		t.Fatal("stalled write was not interrupted")
	}
}

func TestR07HeadersDoNotEndFirstProgressBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-tick.C:
				fmt.Fprint(w, ":keepalive\n\n")
				w.(http.Flusher).Flush()
			}
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	c, rec := newSSECtx()
	c.Request = c.Request.WithContext(withStreamRuntime(ctx, streamRuntimeCfg{firstProgress: 100 * time.Millisecond, chunkIdle: time.Second, heartbeatEvery: time.Second}))
	_, _, err = (openaiAdapter{}).pipeSSE(c, resp.Body)
	if !errors.Is(err, errFirstProgress) || rec.Body.Len() != 0 {
		t.Fatalf("actual HTTP progress: %v body=%d", err, rec.Body.Len())
	}
}

func TestR07LazyCompressedHeaders(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Encoding", "gzip")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer up.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", up.URL, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := up.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	body := wrapCompressedBody(resp)
	defer body.Close()
	c, out := newSSECtx()
	c.Request = c.Request.WithContext(withStreamRuntime(ctx, streamRuntimeCfg{firstProgress: 100 * time.Millisecond, chunkIdle: time.Second, heartbeatEvery: time.Second, cancelUpstream: cancel}))
	_, _, err = (openaiAdapter{}).pipeSSE(c, body)
	if time.Since(start) > time.Second || !errors.Is(err, errFirstProgress) || out.Body.Len() != 0 {
		t.Fatalf("stalled compressed headers: duration=%v err=%v bytes=%d", time.Since(start), err, out.Body.Len())
	}
}
