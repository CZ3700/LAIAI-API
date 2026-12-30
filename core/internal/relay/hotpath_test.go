package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
)

// The forwarded body may be consumed in very small writes. Verify actual
// bytes, replay for diagnostics, original numeric spelling and caller ownership.
func TestE10ByteParity(t *testing.T) {
	ch := &Channel{ID: 42, Provider: "openai", BaseURL: "https://example.invalid/v1"}
	for _, size := range []int{1024, 32 << 10, 1 << 20} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			raw := []byte(`{"model":"m","stream":true,"seed":9007199254740993,"messages":[{"role":"assistant","tool_calls":[{"function":{"name":"中文","arguments":"{\"a\":1e+09}"}}]},{"role":"user","content":"` + strings.Repeat("中文a", size/7) + `"}]}`)
			original := bytes.Clone(raw)
			var req map[string]any
			if err := unmarshalJSON(raw, &req); err != nil {
				t.Fatal(err)
			}
			for _, stream := range []bool{false, true} {
				r, err := (openaiAdapter{}).buildRequestRaw(t.Context(), ch, "test", raw, req, stream)
				if err != nil {
					t.Fatal(err)
				}
				want := original
				if stream {
					want = append(bytes.Clone(original[:len(original)-1]), sseIncludeUsageSuffix...)
				}
				if r.ContentLength != int64(len(want)) || !bytes.Equal(raw, original) || r.GetBody == nil {
					t.Fatal("wrong size, lost rewind or buffer mutated")
				}
				copyBody, err := r.GetBody()
				if err != nil {
					t.Fatal(err)
				}
				for _, body := range []io.ReadCloser{r.Body, copyBody} {
					buf := bytes.NewBuffer(make([]byte, 0, len(want)))
					var small [11]byte
					for {
						n, err := body.Read(small[:])
						buf.Write(small[:n])
						if err == io.EOF {
							break
						}
						if err != nil || n == 0 {
							t.Fatalf("read %d: %v", n, err)
						}
					}
					if err := body.Close(); err != nil {
						t.Fatal(err)
					}
					if !json.Valid(buf.Bytes()) || !bytes.Equal(buf.Bytes(), want) {
						t.Fatal("raw payload or numeric precision changed")
					}
				}
			}
		})
	}
	// Synthetic baseline allocated >32 KiB per construction. Do not count
	// buffers owned by the transport or timing-sensitive operations here.
	payload := []byte(`{"model":"m","stream":true,"padding":"` + strings.Repeat("a", 32<<10) + `"}`)
	r, err := (openaiAdapter{}).buildRequestRaw(t.Context(), ch, "test", payload, map[string]any{"model": "m", "stream": true}, true)
	if err != nil {
		t.Fatal(err)
	}
	b, ok := r.Body.(*rawUpload)
	if !ok || len(b.head) == 0 || &b.head[0] != &payload[0] || !bytes.Equal(b.tail, sseIncludeUsageSuffix) {
		t.Fatal("raw insertion copied or changed the payload")
	}
	r.Body.Close()
}

func TestE10EarlyResponseDoesNotRecycleLiveUpload(t *testing.T) {
	raw, buf, err := readBodyPooled(strings.NewReader(`{"model":"m","stream":true}`), 4096)
	if err != nil {
		t.Fatal(err)
	}
	p := &chatPayload{raw: raw, buf: buf}
	ch := &Channel{Provider: "openai", BaseURL: "https://example.invalid"}
	var uploads []io.ReadCloser
	for range 2 {
		req, err := (openaiAdapter{}).buildRequestRaw(t.Context(), ch, "", raw, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		p.retainUpload(req)
		if req.GetBody != nil {
			t.Fatal("borrowed request may be replayed implicitly")
		}
		uploads = append(uploads, req.Body)
	}
	storage := p.storage
	p.release()
	p.release()
	if storage.refs.Load() != 2 || storage.buf == nil {
		t.Fatal("buffer released before transport close")
	}
	for _, body := range uploads {
		data, err := io.ReadAll(body)
		if err != nil || !json.Valid(data) {
			t.Fatal("bad upload after response")
		}
		body.Close()
		body.Close()
	}
	if storage.refs.Load() != 0 || storage.buf != nil {
		t.Fatal("storage leaked")
	}
}
