package relay

import (
	"bytes"
	"io"
	"net/http"
	"sync"

	"github.com/bytedance/sonic"
)

var fastJSON = sonic.ConfigStd

func marshalJSON(v any) ([]byte, error) {
	return fastJSON.Marshal(v)
}

func unmarshalJSON(data []byte, v any) error {
	return fastJSON.Unmarshal(data, v)
}

const (
	pooledBodyInitCap = 8 << 10
	pooledBodyMaxCap  = 256 << 10
)

var requestBodyBufPool = sync.Pool{
	New: func() any {
		b := new(bytes.Buffer)
		b.Grow(pooledBodyInitCap)
		return b
	},
}

func acquireBodyBuffer() *bytes.Buffer {
	b := requestBodyBufPool.Get().(*bytes.Buffer)
	b.Reset()
	return b
}

func releaseBodyBuffer(b *bytes.Buffer) {
	if b == nil {
		return
	}
	b.Reset()
	if b.Cap() <= pooledBodyMaxCap {
		requestBodyBufPool.Put(b)
	}
}

// readBodyPooled reads r into a pooled bytes.Buffer, returning the live byte slice
// and the backing buffer for explicit release once request parsing finishes.
func readBodyPooled(r io.Reader, limit int64) ([]byte, *bytes.Buffer, error) {
	if r == nil {
		return nil, nil, io.EOF
	}
	buf := acquireBodyBuffer()
	lr := io.LimitReader(r, limit+1)
	if _, err := buf.ReadFrom(lr); err != nil {
		releaseBodyBuffer(buf)
		return nil, nil, err
	}
	if int64(buf.Len()) > limit {
		releaseBodyBuffer(buf)
		return nil, nil, &http.MaxBytesError{Limit: limit}
	}
	return buf.Bytes(), buf, nil
}
