package relay

import (
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

// Only a single final JSON document passing through known byte-preserving
// writers can declare its length. Dialect and reasoning writers own their
// own framing, as do compressors, trailers and previously started responses.
func completeJSONWire(out gin.ResponseWriter) *wireWriter {
	if capture, ok := out.(*logCaptureWriter); ok {
		out = capture.ResponseWriter
	}
	w, ok := out.(*wireWriter)
	if !ok || w.committed || w.Written() {
		return nil
	}
	header := w.Header()
	if header.Get("Content-Encoding") != "" || header.Get("Transfer-Encoding") != "" || header.Get("Trailer") != "" {
		return nil
	}
	inner, ok := w.ResponseWriter.(interface{ Unwrap() http.ResponseWriter })
	if !ok {
		return nil
	}
	switch inner.Unwrap().(type) {
	case http.Flusher, interface{ FlushError() error }:
		return w
	}
	return nil
}

func writeCompleteJSON(c *gin.Context, raw []byte) (int, error) {
	wire := completeJSONWire(c.Writer)
	c.Header("Content-Type", "application/json")
	if wire != nil {
		c.Header("Content-Length", strconv.Itoa(len(raw)))
	}
	c.Status(http.StatusOK)
	n, err := c.Writer.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	if err == nil && wire != nil {
		wire.Flush()
		err = wire.writeErr
	}
	return n, err
}

// The ledger and key quota have already been reconciled. A client closing
// after the full body should not retroactively cancel a completed write.
func writeRetrievalJSON(c *gin.Context, raw []byte) {
	a := c.MustGet(forwardKey).(*forwardAttempt)
	ctx := c.Request.Context()
	if ctx.Err() != nil {
		return
	}
	n, err := writeCompleteJSON(c, raw)
	if err != nil {
		a.wire.writeErr = err
		return
	}
	a.bodyWritten = ctx.Err() == nil && n == len(raw) && n > 0 && a.wire.bytes == int64(n)
}
