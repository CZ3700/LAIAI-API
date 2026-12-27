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
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

const checkedChatJSON = `{"id":"c1","object":"chat.completion","model":"vendor","choices":[{"index":0,"message":{"role":"assistant","content":"中文"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`

// A validated document stays uncommitted until the accounting barrier.
// After that point it can be read without waiting for the handler to return.
func TestE10ChatBodyAfterSettlement(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("HTTP%d", map[bool]int{true: 2, false: 1}[h2]), func(t *testing.T) {
			engine := gin.New()
			done := make(chan struct{})
			delivered := make(chan error, 1)
			engine.POST("/", func(c *gin.Context) {
				wire := trackWire(c)
				var pending pendingChatJSON
				wire.pendingChat = &pending
				c.Set(respModelKey, "logical-中文-model")
				c.Set(respUpstreamModelKey, "vendor")
				if h2 {
					c.Writer = newLogCaptureWriter(c.Writer, 1024, false, true)
				}
				u, _, err := (openaiAdapter{}).pipeJSON(c, strings.NewReader(checkedChatJSON))
				wire.pendingChat = nil
				if err == nil && (pending.out == nil || wire.committed || wire.bytes != 0 || c.Writer.Header().Get("Content-Length") != "") {
					err = errors.New("JSON escaped the accounting barrier")
				}
				if err == nil {
					if result := pending.deliver(c.Request.Context(), wire, u); result.delivery != "delivered" {
						err = fmt.Errorf("final delivery: %s", result.delivery)
					}
				}
				delivered <- err
				if err == nil {
					<-done
				}
			})
			srv := httptest.NewUnstartedServer(engine)
			srv.EnableHTTP2 = h2
			if h2 {
				srv.StartTLS()
			} else {
				srv.Start()
			}
			defer srv.Close()
			release := sync.OnceFunc(func() { close(done) })
			defer release()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.ContentLength <= 0 || res.ContentLength > 1024 {
				t.Fatalf("unexpected declared JSON length %d", res.ContentLength)
			}
			// HTTP/2 can keep END_STREAM pending until the handler returns.
			// The declared payload itself must already be readable.
			body := make([]byte, res.ContentLength)
			n, err := io.ReadFull(res.Body, body)
			if err != nil || res.ContentLength != int64(n) || (res.ProtoMajor == 2) != h2 ||
				!strings.Contains(string(body), `"model":"logical-中文-model"`) || strings.Contains(string(body), "vendor") {
				t.Fatalf("response framing: HTTP/%d bytes=%d declared=%d err=%v", res.ProtoMajor, len(body), res.ContentLength, err)
			}
			if err := <-delivered; err != nil {
				t.Fatal(err)
			}
			release()
			if rest, err := io.ReadAll(res.Body); err != nil || len(rest) != 0 {
				t.Fatalf("extra output after settlement: %d bytes %v", len(rest), err)
			}
		})
	}
}

type rejectedJSONFlush struct{ *httptest.ResponseRecorder }

func (w rejectedJSONFlush) FlushError() error { return io.ErrClosedPipe }

type jsonProjection struct{ gin.ResponseWriter }

func TestE10PendingChatBounds(t *testing.T) {
	for _, tc := range []struct {
		name           string
		size, capacity int
		hold           bool
	}{
		{"limit", maxPendingChatJSON, maxPendingChatJSON * 2, true},
		{"large document", maxPendingChatJSON + 1, maxPendingChatJSON * 2, false},
		{"large backing array", 8, maxPendingChatJSON*2 + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(out)
			c.Request = httptest.NewRequest("POST", "/", nil)
			wire := trackWire(c)
			var pending pendingChatJSON
			wire.pendingChat = &pending
			data := make([]byte, tc.size, tc.capacity)
			n, err := writeCompleteJSON(c, data)
			if err != nil || n != tc.size || (pending.out != nil) != tc.hold || wire.committed == tc.hold ||
				out.Flushed || out.Header().Get("Content-Length") != "" || (out.Body.Len() == 0) != tc.hold {
				t.Fatalf("size=%d cap=%d retained=%d bytes=%d err=%v", tc.size, tc.capacity, len(pending.body), out.Body.Len(), err)
			}
			if tc.hold && &data[0] != &pending.body[0] {
				t.Fatal("queued a copy of a complete document")
			}
		})
	}
}

func TestR05FinalJSONCancelBoundary(t *testing.T) {
	for _, before := range []bool{false, true} {
		t.Run(fmt.Sprintf("before=%t", before), func(t *testing.T) {
			out := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(out)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c.Request = httptest.NewRequestWithContext(ctx, "POST", "/", nil)
			wire := trackWire(c)
			state := &Relay{Now: time.Now}
			trace := state.newAttemptTrace(ctx, 1, &Channel{}, attemptSpec{}, 1, wire, "chat")
			var pending pendingChatJSON
			wire.pendingChat = &pending
			u, n, err := (openaiAdapter{}).pipeJSON(c, strings.NewReader(checkedChatJSON))
			wire.pendingChat = nil
			if err != nil || n == 0 || pending.out == nil || wire.committed {
				t.Fatalf("staging failed: bytes=%d err=%v", n, err)
			}
			want := "delivered"
			if before {
				cancel()
				want = "canceled"
			}
			result := pending.deliver(ctx, wire, u)
			trace.complete(result, http.StatusOK, u.CompletionTokens, true)
			cancel()
			trace.release()
			if trace.row.Delivery != want || (trace.row.CanceledUs != 0) != before ||
				trace.row.Terminal != "completed" || trace.row.OutputTokens != 3 ||
				trace.row.Committed == before || (out.Body.Len() == 0) != before || out.Flushed == before {
				t.Fatalf("delivery=%s terminal=%s canceled=%d bytes=%d", trace.row.Delivery, trace.row.Terminal, trace.row.CanceledUs, out.Body.Len())
			}
		})
	}
}

func TestR05ChatJSONDeliveryBoundary(t *testing.T) {
	t.Run("flush error", func(t *testing.T) {
		out := rejectedJSONFlush{httptest.NewRecorder()}
		c, _ := gin.CreateTestContext(out)
		c.Request = httptest.NewRequest("POST", "/", nil)
		wire := trackWire(c)
		u, n, err := (openaiAdapter{}).pipeJSON(c, strings.NewReader(checkedChatJSON))
		if !u.completed || !errors.Is(err, errClientDelivery) || !errors.Is(err, io.ErrClosedPipe) ||
			!wire.committed || n != len(checkedChatJSON) || out.Header().Get("Content-Length") != strconv.Itoa(n) {
			t.Fatalf("lost dispatch or delivery outcome: %v bytes=%d committed=%t", err, n, wire.committed)
		}
	})
	for _, name := range []string{"projection", "Content-Encoding", "Transfer-Encoding", "Trailer"} {
		t.Run(name, func(t *testing.T) {
			out := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(out)
			c.Request = httptest.NewRequest("POST", "/", nil)
			wire := trackWire(c)
			if name == "projection" {
				c.Writer = jsonProjection{c.Writer}
			} else {
				c.Header(name, "external")
			}
			_, _, err := (openaiAdapter{}).pipeJSON(c, strings.NewReader(checkedChatJSON))
			if err != nil || out.Flushed || wire.jsonFlushed || out.Header().Get("Content-Length") != "" || out.Body.String() != checkedChatJSON {
				t.Fatalf("changed body framing for %s: %v", name, err)
			}
		})
	}
}

func TestM14RetrievalDeliveryTiming(t *testing.T) {
	for _, tc := range []struct {
		name, want       string
		before, rejected bool
	}{
		{"cancel before write", "canceled", true, false},
		{"failed flush", "failed", false, true},
		{"close after write", "delivered", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &Relay{Now: time.Now}
			rec := httptest.NewRecorder()
			var out http.ResponseWriter = rec
			if tc.rejected {
				out = rejectedJSONFlush{rec}
			}
			c, _ := gin.CreateTestContext(out)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c.Request = httptest.NewRequestWithContext(ctx, "POST", "/v1/embeddings", nil)
			wire := trackWire(c)
			trace := state.newAttemptTrace(ctx, 1, &Channel{}, attemptSpec{}, 1, wire, "embedding")
			defer trace.release()
			c.Set(forwardKey, &forwardAttempt{trace: trace, wire: wire})
			if tc.before {
				cancel()
			}
			writeRetrievalJSON(c, []byte(`{"data":[{"index":0,"embedding":[1,2]}]}`))
			if !tc.rejected {
				cancel()
			}
			inv := &invocation.Invocation{UsageSource: invocation.UsageSourceUpstream}
			state.finishForward(c, inv, invocation.StatusSuccess, http.StatusOK)
			trace.release()
			if (trace.row.CanceledUs != 0) != tc.before {
				t.Fatalf("on release: delivery=%s cancel_us=%d", trace.row.Delivery, trace.row.CanceledUs)
			}
			if trace.row.Delivery != tc.want || trace.row.Terminal != "completed" || trace.row.StatusCode != http.StatusOK ||
				trace.row.Committed == tc.before || (rec.Body.Len() == 0) != tc.before {
				t.Fatalf("terminal=%s delivery=%s committed=%t bytes=%d", trace.row.Terminal, trace.row.Delivery, trace.row.Committed, rec.Body.Len())
			}
		})
	}
}
