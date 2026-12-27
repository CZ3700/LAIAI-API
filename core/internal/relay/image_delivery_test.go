package relay

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/invocation"
)

func traceImageDelivery(c *gin.Context, raw []byte, want int, afterWrite func()) invocation.Attempt {
	r := &Relay{Now: time.Now}
	wire := trackWire(c)
	trace := r.newAttemptTrace(c.Request.Context(), 1, &Channel{}, attemptSpec{}, 1, wire, "image")
	c.Set(forwardKey, &forwardAttempt{trace: trace, wire: wire})
	inv := &invocation.Invocation{}
	d := r.prepareImages(c, inv, 0, nil, raw, want, "")
	d.writeJSON(c)
	afterWrite()
	r.finishForward(c, inv, invocation.StatusSuccess, http.StatusOK)
	trace.release()
	return trace.row
}

// A client can read the entire Content-Length response and close the
// connection while the handler is still settling the image charge.
func TestM11ImageDeliveryCloseAfterWrite(t *testing.T) {
	const img = `{"url":"https://assets.invalid/ok.png"}`
	for _, tc := range []struct{ state, images, delivery string }{
		{"complete", img + "," + img, "delivered"},
		{"partial", img, "partial"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			// Exceed net/http's buffers so the entire response reaches the
			// client without a handler return or an extra Flush.
			raw := []byte(`{"data":[` + tc.images + `],"metadata":"` + strings.Repeat("a", 8192) + `"}`)
			written := make(chan struct{})
			done := make(chan invocation.Attempt, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				c, _ := gin.CreateTestContext(w)
				c.Request = req
				done <- traceImageDelivery(c, raw, 2, func() {
					close(written)
					select {
					case <-req.Context().Done():
					case <-time.After(3 * time.Second):
						t.Error("client did not close after reading the response")
					}
				})
			}))
			defer server.Close()
			client := server.Client()
			resp, err := client.Post(server.URL+"/v1/images/edits", "application/json", nil)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			<-written
			client.CloseIdleConnections()
			if err != nil || !bytes.Equal(body, raw) || resp.StatusCode != 200 || resp.Header.Get("X-LAIAI-Delivery") != tc.state {
				t.Fatalf("delivery status=%d bytes=%d err=%v", resp.StatusCode, len(body), err)
			}
			row := <-done
			if row.Terminal != "completed" || row.Delivery != tc.delivery || row.ErrorFamily != "" || !row.Committed || row.LastWriteUs == 0 {
				t.Fatalf("client received %d bytes, terminal=%s delivery=%s error=%s", len(body), row.Terminal, row.Delivery, row.ErrorFamily)
			}
		})
	}
}

func TestM11ImageDeliveryInterrupted(t *testing.T) {
	for _, tc := range []struct{ name, delivery string }{
		{"canceled", "canceled"},
		{"short-write", "failed"},
		{"write-timeout", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/images/edits", nil)
			switch tc.name {
			case "canceled":
				cancel()
			case "short-write":
				c.Writer = partialWriter{c.Writer}
			case "write-timeout":
				c.Writer = &blockedWriter{ResponseWriter: c.Writer}
			}
			trackWire(c).timeout = time.Millisecond
			row := traceImageDelivery(c, []byte(`{"data":[{"url":"https://assets.invalid/ok.png"}]}`), 1, cancel)
			if row.Terminal != "completed" || row.Delivery != tc.delivery || row.ErrorFamily != "client" {
				t.Fatalf("terminal=%s delivery=%s error=%s", row.Terminal, row.Delivery, row.ErrorFamily)
			}
		})
	}
}
