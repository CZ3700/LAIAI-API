package relay

import (
	"bytes"
	"context"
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

// A sufficiently large Write can deliver every declared byte directly,
// before net/http returns control to the handler. Hold that return until
// the client has read the entire document and closed the connection.
type directImageWrite struct{ waitForJSONClose }

func (w directImageWrite) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err == nil && len(p) > 4096 && w.Header().Get("Content-Length") == strconv.Itoa(n) {
		err = w.FlushError()
	}
	return n, err
}

func TestM11ReadBeforeImageWriteReturns(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		for _, tc := range []struct {
			want     int
			delivery string
		}{{1, "delivered"}, {2, "partial"}} {
			t.Run(fmt.Sprintf("%s/h2=%v", tc.delivery, h2), func(t *testing.T) {
				body := []byte(`{"data":[{"url":"https://assets.invalid/x.png"}],"metadata":"` + strings.Repeat("x", 16384) + `"}`)
				result := make(chan invocation.Attempt, 1)
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					c, _ := gin.CreateTestContext(directImageWrite{waitForJSONClose{w, req.Context()}})
					c.Request = req
					result <- traceImageDelivery(c, body, tc.want, func() {
						if req.Context().Err() == nil {
							t.Error("client did not close before settlement")
						}
					})
				}))
				server.EnableHTTP2 = h2
				if h2 {
					server.StartTLS()
				} else {
					server.Start()
				}
				defer server.Close()
				client := server.Client()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/images/generations", nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				got := make([]byte, len(body))
				_, err = io.ReadFull(resp.Body, got)
				cancel()
				resp.Body.Close()
				client.CloseIdleConnections()
				if err != nil || resp.StatusCode != 200 || resp.ContentLength != int64(len(body)) || !bytes.Equal(got, body) || (resp.ProtoMajor == 2) != h2 {
					t.Fatalf("body received incorrectly HTTP/%d %d length=%d err=%v", resp.ProtoMajor, resp.StatusCode, resp.ContentLength, err)
				}
				row := <-result
				if row.Delivery != tc.delivery || row.Terminal != "completed" || row.CanceledUs != 0 || row.ErrorFamily != "" {
					t.Fatalf("client received %d bytes, delivery=%s terminal=%s problem=%s canceled_us=%d", len(body), row.Delivery, row.Terminal, row.ErrorFamily, row.CanceledUs)
				}
			})
		}
	}
}

func TestM11ImageFlushOrder(t *testing.T) {
	for _, tc := range []struct{ at, want string }{
		{"write", "canceled"}, {"short", "failed"}, {"error", "failed"}, {"after", "delivered"},
	} {
		t.Run(tc.at, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(cancelJSONWriter{rec, cancel, tc.at})
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
			raw := []byte(`{"data":[{"url":"https://assets.invalid/x.png"}],"metadata":"` + strings.Repeat("x", 16384) + `"}`)
			row := traceImageDelivery(c, raw, 1, func() {})
			if (tc.at == "write" || tc.at == "short") && (rec.Flushed || rec.Body.Len() >= len(raw)) {
				t.Error("sent remaining bytes after interrupted prefix")
			}
			if row.Delivery != tc.want || row.Terminal != "completed" ||
				tc.want == "delivered" && (!rec.Flushed || !bytes.Equal(raw, rec.Body.Bytes()) || row.CanceledUs != 0) ||
				tc.want == "canceled" && row.CanceledUs == 0 {
				t.Fatalf("delivery=%s want=%s terminal=%s flushed=%v", row.Delivery, tc.want, row.Terminal, rec.Flushed)
			}
		})
	}
}
