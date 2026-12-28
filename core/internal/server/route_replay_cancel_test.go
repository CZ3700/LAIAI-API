//go:build unix && g4restart

package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/laiai/laiai-next/core/internal/invocation"
)

func replayChatRequest(t *testing.T, ctx context.Context, base, key, text string, stream bool) *http.Request {
	t.Helper()
	body := fmt.Sprintf(`{"model":"test-model","stream":%t,"max_tokens":64,"messages":[{"role":"user","content":%q}]}`, stream, text)
	req, err := http.NewRequestWithContext(ctx, "POST", base+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	return req
}

// The caller cancels only after consuming a complete, billable event. The
// upstream does not send a terminal frame or close its end of the stream.
func TestR14CancelAfterChunk(t *testing.T) {
	requireJourneyPG(t)
	var hits, retries atomic.Int32
	upstreamGone := make(chan struct{}, 1)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) != 1 {
			t.Error("duplicate primary")
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"cmpl-first","model":"test-model","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"first-frame"}}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`+"\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			upstreamGone <- struct{}{}
		case <-time.After(8 * time.Second):
			t.Error("gateway did not stop the upstream")
		}
	}))
	t.Cleanup(primary.Close)
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		retries.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(backup.Close)
	r := newMediaRig(t, backup.URL, 10)
	setupTwoChannels(t, r.app, primary.URL, backup.URL)
	returned := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer close(returned)
		r.app.engine.ServeHTTP(w, req)
	}))
	t.Cleanup(gateway.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req := replayChatRequest(t, ctx, gateway.URL, r.key, "disconnect-after-one", true)
	resp, err := gateway.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	id := resp.Header.Get("X-Request-ID")
	if resp.StatusCode != 200 || !strings.HasPrefix(id, "log_") {
		t.Fatalf("stream headers: HTTP %d", resp.StatusCode)
	}
	scan := bufio.NewScanner(io.LimitReader(resp.Body, 1<<16))
	seen, complete := false, false
	for scan.Scan() {
		line := scan.Text()
		if strings.Contains(line, "[DONE]") {
			t.Fatal("synthetic terminal before cancellation")
		}
		if line == "" && seen {
			complete = true
			break
		}
		if strings.HasPrefix(line, "data:") && strings.Contains(line, "first-frame") {
			seen = true
		}
	}
	if !complete || ctx.Err() != nil || scan.Err() != nil {
		t.Fatalf("did not consume first event: %v", scan.Err())
	}
	cancel()
	waitReplayValue(t, upstreamGone, "upstream cancellation")
	waitReplayValue(t, returned, "gateway release")
	r.app.srv.relay.Rec.Close()
	row := waitInvocation(t, r.peer, "request_id=?", id)
	var records []invocation.Attempt
	if err := r.peer.Where("request_id=?", id).Find(&records).Error; err != nil || len(records) != 1 || row.StatusCode != 499 || row.Attempts != 1 || hits.Load() != 1 || retries.Load() != 0 {
		t.Fatalf("cancel status=%d attempts=%d records=%d primary=%d retries=%d err=%v", row.StatusCode, row.Attempts, len(records), hits.Load(), retries.Load(), err)
	}
	a := records[0]
	if !a.Committed || a.Delivery != "canceled" || a.Terminal == "completed" || a.RetryReason != "" || a.FirstContentUs <= 0 || a.CanceledUs < a.FirstContentUs || a.ReleasedUs < a.FirstContentUs {
		t.Fatalf("post-event cancellation: committed=%v terminal=%s delivery=%s retry=%q first=%d canceled=%d released=%d", a.Committed, a.Terminal, a.Delivery, a.RetryReason, a.FirstContentUs, a.CanceledUs, a.ReleasedUs)
	}
	// Per million tokens, setupTwoChannels charges 2 for input and 6 for output.
	checkReplaySettlement(t, r.app, id, "5000", "0.00001")
	t.Logf("R14_CANCEL status=%d delivery=%s terminal=%s first=1 retries=0", row.StatusCode, a.Delivery, a.Terminal)
}
