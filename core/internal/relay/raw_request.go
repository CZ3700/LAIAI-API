package relay

import (
	"bytes"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
)

// A Transport may close a request asynchronously after returning response
// headers. The original bytes must stay immutable across retries and cannot be
// returned to the input pool until both the parser and all uploads release them.
type requestStorage struct {
	buf  *bytes.Buffer
	refs atomic.Int32
}

func (s *requestStorage) release() {
	if s != nil && s.refs.Add(-1) == 0 {
		releaseBodyBuffer(s.buf)
		s.buf = nil
	}
}

type rawUpload struct {
	mu         sync.Mutex
	head, tail []byte
	storage    *requestStorage
}

func (b *rawUpload) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.head)+len(b.tail) == 0 {
		return 0, io.EOF
	}
	n := copy(p, b.head)
	b.head = b.head[n:]
	m := copy(p[n:], b.tail)
	b.tail = b.tail[m:]
	return n + m, nil
}

func (b *rawUpload) Close() error {
	b.mu.Lock()
	b.head, b.tail = nil, nil
	owner := b.storage
	b.storage = nil
	b.mu.Unlock()
	owner.release()
	return nil
}

func (p *chatPayload) retainUpload(r *http.Request) {
	b, raw := r.Body.(*rawUpload)
	if !raw || p.buf == nil {
		return
	}
	if p.storage == nil {
		p.storage = &requestStorage{buf: p.buf}
		p.storage.refs.Store(1)
	}
	p.storage.refs.Add(1)
	b.storage = p.storage
	// GetBody is for pre-dispatch diagnostics only. Retry policy rebuilds a
	// fresh request instead of allowing a Transport to rewind borrowed bytes.
	r.GetBody = nil
}
