package relay

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

// Hold only a small, already validated body while accounting runs. A
// subslice of a large upstream buffer must not pin it for the whole wait.
const maxPendingChatJSON = 64 << 10

type pendingChatJSON struct {
	out  gin.ResponseWriter
	body []byte
}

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
	if wire != nil && wire.pendingChat != nil {
		if len(raw) <= maxPendingChatJSON && cap(raw) <= 2*maxPendingChatJSON {
			*wire.pendingChat = pendingChatJSON{out: c.Writer, body: raw}
			return len(raw), nil
		}
		// Keep ordinary HTTP framing on the large-response path.
		wire = nil
	}
	var ctx context.Context
	if c.Request != nil {
		ctx = c.Request.Context()
	}
	return emitJSON(ctx, c.Writer, raw, wire)
}

func emitJSON(ctx context.Context, out gin.ResponseWriter, raw []byte, wire *wireWriter) (int, error) {
	out.Header().Set("Content-Type", "application/json")
	if wire != nil {
		out.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	}
	out.WriteHeader(http.StatusOK)
	n, err := out.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	if err == nil && wire != nil {
		// The client can read the entire Content-Length and close the
		// connection before a successful Flush returns to the handler.
		// Preserve cancellation already observed before that last flush.
		live := ctx != nil && ctx.Err() == nil
		wire.Flush()
		err = wire.writeErr
		wire.jsonFlushed = live && err == nil && n > 0 && wire.bytes == int64(n)
	}
	return n, err
}

func (p *pendingChatJSON) deliver(ctx context.Context, wire *wireWriter, u usage) attemptResult {
	if ctx.Err() == nil {
		if _, err := emitJSON(ctx, p.out, p.body, wire); err != nil {
			wire.writeErr = err
		} else if wire.jsonFlushed {
			return resolveAttempt(u, nil, wire, nil)
		}
	}
	return resolveAttempt(u, nil, wire, ctx.Err())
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
	a.bodyWritten = (a.wire.jsonFlushed || ctx.Err() == nil) && n == len(raw) && n > 0 && a.wire.bytes == int64(n)
}
