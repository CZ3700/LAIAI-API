package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Freeze only a3e0578^'s contiguous body splice. Both sides use the current
// mode rules, fallbacks and credential application in the same process.
func (a openaiAdapter) e10Copy(ctx context.Context, ch *Channel, credential string, rawBody []byte, req map[string]any, stream bool) (*http.Request, error) {
	if len(rawBody) == 0 {
		return a.buildRequest(ctx, ch, credential, req, stream)
	}
	body := rawBody
	if stream && !hasIncludeUsageTrue(req) {
		if req != nil && req["stream_options"] != nil {
			return a.buildRequest(ctx, ch, credential, req, stream)
		}
		trimmed := bytes.TrimSpace(rawBody)
		if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
			return a.buildRequest(ctx, ch, credential, req, stream)
		}
		inner := bytes.TrimSpace(trimmed[1 : len(trimmed)-1])
		if len(inner) == 0 {
			return a.buildRequest(ctx, ch, credential, req, stream)
		}
		spliced := make([]byte, 0, len(trimmed)-1+len(sseIncludeUsageSuffix))
		spliced = append(spliced, trimmed[:len(trimmed)-1]...)
		spliced = append(spliced, sseIncludeUsageSuffix...)
		body = spliced
	}
	spec, err := formatModeSpec("openai", ch, ModeChat, "")
	if err != nil {
		return nil, err
	}
	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	upReq.Header.Set("Content-Type", "application/json")
	spec.applyAuth(upReq, credential)
	return upReq, nil
}

func e10Input(size int) []byte {
	const head = `{"model":"fixture","stream":true,"messages":[{"role":"user","content":"测试`
	const tail = `"}]}`
	return []byte(head + strings.Repeat("x", size-len(head)-len(tail)) + tail)
}

func e10Decode(tb testing.TB, raw []byte) map[string]any {
	tb.Helper()
	var req map[string]any
	if err := unmarshalJSON(raw, &req); err != nil {
		tb.Fatal(err)
	}
	return req
}

func TestE10RawControl(t *testing.T) {
	ch := &Channel{ID: 1, Provider: "openai", BaseURL: "https://example.invalid/v1"}
	for _, size := range []int{1024, 32 << 10, 1 << 20} {
		raw := e10Input(size)
		if len(raw) != size {
			t.Fatal("wrong input size")
		}
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/stream=%v", size, stream), func(t *testing.T) {
				e10CheckControl(t, ch, raw, stream, false)
			})
		}
	}
	for _, input := range []string{
		` {"model":"fixture","stream":true,"seed":9007199254740993,"messages":[{"role":"assistant","tool_calls":[{"function":{"name":"工具","arguments":"{\"a\":1e+09}"}}]}]} `,
		`{"model":"fixture","stream_options":{"include_usage":true}}`,
		`{"model":"fixture","stream_options":{"include_usage":false,"other":true}}`,
		`{}`,
	} {
		e10CheckControl(t, ch, []byte(input), true, false)
	}
	badURL := *ch
	badURL.BaseURL = "https://example.invalid/%XX"
	e10CheckControl(t, &badURL, e10Input(1024), true, true)
}

func e10CheckControl(t *testing.T, ch *Channel, raw []byte, stream, wantError bool) {
	t.Helper()
	orig := bytes.Clone(raw)
	old, before := (openaiAdapter{}).e10Copy(t.Context(), ch, "fixture", raw, e10Decode(t, raw), stream)
	got, after := (openaiAdapter{}).buildRequestRaw(t.Context(), ch, "fixture", raw, e10Decode(t, raw), stream)
	if (before != nil) != wantError || (after != nil) != wantError || reflect.TypeOf(before) != reflect.TypeOf(after) {
		t.Fatalf("error class differs: copy=%T, current=%T", before, after)
	}
	if wantError {
		return
	}
	if old.Method != got.Method || old.URL.String() != got.URL.String() || !reflect.DeepEqual(old.Header, got.Header) || old.ContentLength != got.ContentLength || old.GetBody == nil || got.GetBody == nil {
		t.Fatal("request envelope mismatch")
	}
	read := func(body io.ReadCloser) []byte {
		defer body.Close()
		var buf bytes.Buffer
		var part [13]byte
		for {
			n, err := body.Read(part[:])
			buf.Write(part[:n])
			if err == io.EOF {
				return buf.Bytes()
			}
			if n == 0 || err != nil {
				t.Fatal("incomplete body")
			}
		}
	}
	want := read(old.Body)
	if !bytes.Equal(want, read(got.Body)) || got.ContentLength != int64(len(want)) || !bytes.Equal(raw, orig) {
		t.Fatal("upload bytes changed")
	}
	for _, r := range []*http.Request{old, got} {
		replay, err := r.GetBody()
		if err != nil || !bytes.Equal(want, read(replay)) {
			t.Fatal("invalid diagnostic replay")
		}
	}
}

type e10Builder func(context.Context, *Channel, string, []byte, map[string]any, bool) (*http.Request, error)

func BenchmarkE10Allocation(b *testing.B) {
	ch := &Channel{ID: 1, Provider: "openai", BaseURL: "https://example.invalid/v1"}
	raw := e10Input(32 << 10)
	req := e10Decode(b, raw)
	ctx := b.Context()
	for _, v := range []struct {
		name  string
		build e10Builder
	}{
		{"copy", openaiAdapter{}.e10Copy},
		{"current", openaiAdapter{}.buildRequestRaw},
	} {
		b.Run(v.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				r, err := v.build(ctx, ch, "fixture", raw, req, true)
				if err != nil || r.ContentLength != int64(len(raw)-1+len(sseIncludeUsageSuffix)) || r.Body.Close() != nil {
					b.Fatalf("construction failed: %v", err)
				}
			}
		})
	}
}

// Each pair uses the same input and read size. Alternate order to distribute
// cache warmth and GC pauses. Include the actual pooled upload lifetime in
// latency, leaving only fixture setup and the byte comparison outside.
func BenchmarkE10Paired(b *testing.B) {
	ctx := b.Context()
	ch := &Channel{ID: 1, Provider: "openai", BaseURL: "https://example.invalid/v1"}
	raw := e10Input(32 << 10)
	req := e10Decode(b, raw)
	want := append(bytes.Clone(raw[:len(raw)-1]), sseIncludeUsageSuffix...)
	dst := make([]byte, len(want))
	measure := func(build e10Builder) int64 {
		buf := acquireBodyBuffer()
		buf.Write(raw)
		p := chatPayload{buf: buf, raw: buf.Bytes(), req: req}
		start := time.Now()
		r, err := build(ctx, ch, "fixture", p.raw, req, true)
		if err != nil {
			b.Fatal(err)
		}
		p.retainUpload(r)
		n, err := io.ReadFull(r.Body, dst)
		closed := r.Body.Close()
		p.release()
		ns := time.Since(start).Nanoseconds()
		if err != nil || closed != nil || n != len(want) || r.ContentLength != int64(n) || !bytes.Equal(dst, want) {
			b.Fatal("invalid upload")
		}
		return ns
	}
	builders := [2]e10Builder{openaiAdapter{}.e10Copy, openaiAdapter{}.buildRequestRaw}
	samples := [2][]int64{make([]int64, b.N), make([]int64, b.N)}
	b.ResetTimer()
	for i := range b.N {
		first := i % 2
		samples[first][i] = measure(builders[first])
		samples[1-first][i] = measure(builders[1-first])
	}
	b.StopTimer()
	if out := os.Getenv("E10_PAIRS_DIR"); out != "" && b.N > 1 {
		f, err := os.CreateTemp(out, "pairs-*.json")
		if err != nil {
			b.Fatal(err)
		}
		writeErr := json.NewEncoder(f).Encode(samples)
		if err := f.Close(); err != nil || writeErr != nil {
			b.Fatal("cannot save latency samples")
		}
	}
	for j, name := range []string{"copy", "current"} {
		slices.Sort(samples[j])
		b.ReportMetric(float64(samples[j][b.N-1-b.N/20]), name+"-p95-ns")
	}
}
