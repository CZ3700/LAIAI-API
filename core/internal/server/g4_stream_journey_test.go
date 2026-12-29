//go:build unix && g4restart

package server

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func requireJourneyPG(t *testing.T) {
	t.Helper()
	dsn := os.Getenv("LAIAI_PG_TEST_DSN")
	if !g4LocalDSN(dsn) {
		t.Fatal("G4_ERROR expected disposable local PG16 socket")
	}
	g4CheckPG(t, openPGTestPool(t, dsn), "")
}

// A real HTTP reader acknowledges receipt of the first event before the
// primary sends EOF. A closed listener controls for a pre-send failure.
func TestG4StreamJourney(t *testing.T) {
	requireJourneyPG(t)
	for _, mode := range []string{"missing-terminal", "connect"} {
		t.Run(mode, func(t *testing.T) {
			partial := mode == "missing-terminal"
			var first, second atomic.Int32
			seen := make(chan struct{})
			release := sync.OnceFunc(func() { close(seen) })
			a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				first.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `data: {"id":"cmpl-one","choices":[{"index":0,"delta":{"content":"draft-one"}}]}`+"\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-seen:
				case <-r.Context().Done():
					t.Error("client did not receive first event")
				}
			}))
			t.Cleanup(a.Close)
			if !partial {
				a.Close()
			}
			b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				second.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `data: {"id":"cmpl-two","choices":[{"index":0,"delta":{"content":"backup-two"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`+"\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(b.Close)
			r := newMediaRig(t, b.URL, 10)
			setupTwoChannels(t, r.app, a.URL, b.URL)
			gateway := httptest.NewServer(r.app.engine)
			t.Cleanup(gateway.Close)
			defer release()
			body := `{"model":"test-model","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"journey-private-sample"}]}`
			req, err := http.NewRequestWithContext(t.Context(), "POST", gateway.URL+"/v1/chat/completions", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+r.key)
			req.Header.Set("Content-Type", "application/json")
			resp, err := g4Client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			id := resp.Header.Get("X-Request-ID")
			if resp.StatusCode != 200 || !strings.HasPrefix(id, "log_") || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
				t.Fatalf("bad stream headers status=%d", resp.StatusCode)
			}
			scanner := bufio.NewScanner(io.LimitReader(resp.Body, 1<<16))
			var result strings.Builder
			for scanner.Scan() {
				line := scanner.Text()
				result.WriteString(line)
				if partial && line == "" && strings.Contains(result.String(), "draft-one") {
					release()
				}
			}
			if scanner.Err() != nil {
				t.Fatal(scanner.Err())
			}
			r.app.srv.relay.Rec.Close()
			log := waitInvocation(t, r.db, "request_id=?", id)
			var rows []struct {
				Attempt                                              int
				Terminal, Delivery, Effect, RetryReason, ErrorFamily string
				Committed                                            bool
			}
			if err := r.peer.Raw("SELECT * FROM invocation_attempts WHERE request_id=? ORDER BY attempt", id).Scan(&rows).Error; err != nil {
				t.Fatal(err)
			}
			text := result.String()
			if partial {
				if first.Load() != 1 || second.Load() != 0 || strings.Count(text, "draft-one") != 1 || strings.Contains(text, "backup-two") || strings.Contains(text, "[DONE]") {
					t.Fatalf("post-commit retry or synthetic success, calls=%d/%d", first.Load(), second.Load())
				}
				if log.Status != "upstream_error" || log.Attempts != 1 || len(rows) != 1 || !rows[0].Committed || rows[0].Terminal != "truncated" || rows[0].Delivery != "partial" || rows[0].RetryReason != "" || rows[0].ErrorFamily != "truncated" {
					t.Fatalf("missing truncation evidence: status=%s attempts=%+v", log.Status, rows)
				}
			} else {
				if first.Load() != 0 || second.Load() != 1 || strings.Contains(text, "draft-one") || strings.Count(text, "backup-two") != 1 || strings.Count(text, "[DONE]") != 1 {
					t.Fatalf("pre-send recovery calls=%d/%d", first.Load(), second.Load())
				}
				if log.Status != "success" || log.Attempts != 2 || len(rows) != 2 || rows[0].Committed || rows[0].Effect != "not_sent" || rows[0].RetryReason != "connect" || rows[1].Terminal != "completed" || !rows[1].Committed || rows[1].Delivery != "delivered" {
					t.Fatalf("unexpected recovery evidence: status=%s attempts=%+v", log.Status, rows)
				}
			}
			path := fmt.Sprintf("/api/v1/logs/%d/attempts", log.ID)
			w, _ := r.app.do(t, "GET", path, r.token, nil)
			if w.Code != 200 || !strings.Contains(w.Body.String(), rows[len(rows)-1].Terminal) || strings.Contains(w.Body.String(), "journey-private-sample") {
				t.Fatal("attempt view incomplete or contains request content")
			}
			t.Logf("G4_STREAM mode=%s first=%d backup=%d attempts=%d terminal=%s", mode, first.Load(), second.Load(), len(rows), rows[len(rows)-1].Terminal)
		})
	}
}
