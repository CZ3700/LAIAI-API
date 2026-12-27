package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

// Deliberately hold the return from Flush after the transport has flushed.
// The client must read the declared document before closing its own socket.
type waitForJSONClose struct {
	http.ResponseWriter
	ctx context.Context
}

func (w waitForJSONClose) FlushError() error {
	if err := http.NewResponseController(w.ResponseWriter).Flush(); err != nil {
		return err
	}
	select {
	case <-w.ctx.Done():
		return nil
	case <-time.After(3 * time.Second):
		return errors.New("missing client close after successful flush")
	}
}

func TestR05ReadJSONBeforeFlushReturns(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http2=%v", h2), func(t *testing.T) {
			result := make(chan error, 1)
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := r.Context()
				c, _ := gin.CreateTestContext(waitForJSONClose{w, ctx})
				c.Request = r
				wire := trackWire(c)
				pending := pendingChatJSON{out: c.Writer, body: []byte(checkedChatJSON)}
				got := pending.deliver(ctx, wire, usage{completed: true, Present: true})
				if ctx.Err() == nil || wire.writeErr != nil || got.delivery != "delivered" || got.bytes != int64(len(checkedChatJSON)) {
					result <- fmt.Errorf("post-read close: ctx=%v error=%v result=%+v", ctx.Err(), wire.writeErr, got)
					return
				}
				result <- nil
			}))
			srv.EnableHTTP2 = h2
			if h2 {
				srv.StartTLS()
			} else {
				srv.Start()
			}
			defer srv.Close()
			client := srv.Client()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b := make([]byte, len(checkedChatJSON))
			if _, err := io.ReadFull(res.Body, b); err != nil || string(b) != checkedChatJSON || res.ContentLength != int64(len(b)) || (res.ProtoMajor == 2) != h2 {
				t.Fatalf("expected complete client result, err=%v, protocol=%s, length=%d", err, res.Proto, res.ContentLength)
			}
			cancel()
			res.Body.Close()
			client.CloseIdleConnections()
			if err := <-result; err != nil {
				t.Fatal(err)
			}
		})
	}
}

type cancelJSONWriter struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
	at     string
}

func (w cancelJSONWriter) Write(b []byte) (int, error) {
	switch w.at {
	case "write":
		w.cancel()
	case "short":
		return w.ResponseRecorder.Write(b[:len(b)-1])
	case "tail":
		if len(b) == 1 {
			return 0, io.ErrClosedPipe
		}
	}
	return w.ResponseRecorder.Write(b)
}
func (w cancelJSONWriter) FlushError() error {
	w.ResponseRecorder.Flush()
	w.cancel()
	if w.at == "error" {
		return io.ErrClosedPipe
	}
	return nil
}

func TestR05LargeDocumentBoundary(t *testing.T) {
	for _, op := range []string{"chat", "retrieval"} {
		for _, tc := range []struct {
			size        int
			fault, want string
		}{
			{2048, "after", "delivered"},
			{2049, "after", "delivered"},
			{2049, "tail", "failed"},
			{maxPendingChatJSON, "write", "canceled"},
			{maxPendingChatJSON, "short", "failed"},
			{maxPendingChatJSON, "error", "failed"},
			{maxPendingChatJSON, "after", "delivered"},
		} {
			t.Run(fmt.Sprintf("%s/%d/%s", op, tc.size, tc.fault), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(cancelJSONWriter{rec, cancel, tc.fault})
				c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
				w := trackWire(c)
				body := []byte(`{"result":"` + strings.Repeat("a", tc.size-len(`{"result":""}`)) + `"}`)
				var got string
				if op == "chat" {
					pending := pendingChatJSON{out: c.Writer, body: body}
					got = pending.deliver(ctx, w, usage{completed: true, Present: true}).delivery
				} else {
					c.Set(forwardKey, &forwardAttempt{wire: w})
					writeForwardJSON(c, body)
					got = (&Relay{Now: time.Now}).finishForward(c, &invocation.Invocation{}, invocation.StatusSuccess, http.StatusOK)
				}
				complete := tc.want == "delivered"
				if got != tc.want || w.jsonFlushed != complete || rec.Header().Get("Content-Length") != strconv.Itoa(tc.size) ||
					(complete && (!rec.Flushed || rec.Body.String() != string(body))) ||
					(!complete && tc.fault != "error" && (rec.Flushed || rec.Body.Len() >= tc.size)) {
					t.Fatalf("got %s, want %s, sent %d of %d bytes, flushed=%t", got, tc.want, rec.Body.Len(), tc.size, rec.Flushed)
				}
			})
		}
	}
}

func TestM14JSONFlushOrder(t *testing.T) {
	for _, operation := range []string{"chat", "embedding", "rerank"} {
		for _, tc := range []struct{ at, want string }{
			{"write", "canceled"}, {"short", "failed"}, {"error", "failed"}, {"after", "delivered"},
		} {
			t.Run(operation+"/"+tc.at, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(cancelJSONWriter{rec, cancel, tc.at})
				c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
				w := trackWire(c)
				r := &Relay{Now: time.Now}
				trace := r.newAttemptTrace(ctx, 1, &Channel{}, attemptSpec{}, 1, w, operation)
				if operation == "chat" {
					pending := pendingChatJSON{out: c.Writer, body: []byte(checkedChatJSON)}
					got := pending.deliver(ctx, w, usage{completed: true, Present: true})
					trace.complete(got, http.StatusOK, 3, true)
				} else {
					c.Set(forwardKey, &forwardAttempt{wire: w, trace: trace})
					writeForwardJSON(c, []byte(`{"data":[{"index":0,"embedding":[1,2]}]}`))
					inv := &invocation.Invocation{UsageSource: invocation.UsageSourceUpstream}
					r.finishForward(c, inv, invocation.StatusSuccess, http.StatusOK)
				}
				trace.release()
				if trace.row.Delivery != tc.want || trace.row.Terminal != "completed" ||
					(tc.want == "delivered" && (!rec.Flushed || trace.row.CanceledUs != 0)) ||
					(tc.want == "canceled" && trace.row.CanceledUs == 0) {
					t.Fatalf("delivery=%s want=%s terminal=%s cancel_us=%d flushed=%v", trace.row.Delivery, tc.want, trace.row.Terminal, trace.row.CanceledUs, rec.Flushed)
				}
			})
		}
	}
}
