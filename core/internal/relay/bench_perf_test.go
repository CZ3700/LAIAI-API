package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestLongStreamMaxDurationCutoff(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()

	writerErrCh := make(chan error, 1)
	go func() {
		defer close(writerErrCh)
		_, _ = io.WriteString(pw, "data: {\"id\":\"cmpl-long\",\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\n")
		_, _ = io.WriteString(pw, "data: {\"id\":\"cmpl-long\",\"choices\":[{\"delta\":{\"content\":\"lo\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":42,\"completion_tokens\":7}}\n\n")
		// Hold the stream open to simulate a 600s-900s stalled upstream session.
		buf := make([]byte, 1)
		for {
			if _, err := pw.Write([]byte{}); err != nil {
				writerErrCh <- err
				return
			}
			_ = buf
			time.Sleep(10 * time.Millisecond)
		}
	}()

	c, rec := newSSECtx()
	rtCtx := withStreamRuntime(context.Background(), streamRuntimeCfg{
		maxDuration:    80 * time.Millisecond,
		chunkIdle:      5 * time.Second,
		heartbeatEvery: 20 * time.Millisecond,
		origClientCtx:  context.Background(),
		hbWriter:       c.Writer,
	})
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil).WithContext(rtCtx)

	start := time.Now()
	u, outBytes, err := (openaiAdapter{}).pipeSSE(c, pr)
	elapsed := time.Since(start)

	if !errors.Is(err, errStreamMaxDuration) {
		t.Fatalf("pipeSSE err = %v, want %v", err, errStreamMaxDuration)
	}
	if elapsed > 600*time.Millisecond {
		t.Fatalf("pipeSSE took %v to cut off at 80ms max duration", elapsed)
	}
	if u.PromptTokens != 42 || u.CompletionTokens != 7 {
		t.Fatalf("partial usage = %+v, want prompt=42 completion=7", u)
	}
	if outBytes <= 0 {
		t.Fatalf("outBytes = %d, want > 0", outBytes)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "stream exceeded max duration") {
		t.Fatalf("missing SSE max-duration error frame in body: %q", body)
	}
}

type syncGinResponseWriter struct {
	gin.ResponseWriter
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *syncGinResponseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	return w.ResponseWriter.Write(p)
}

func (w *syncGinResponseWriter) WriteString(s string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.WriteString(s)
	return w.ResponseWriter.WriteString(s)
}

func (w *syncGinResponseWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ResponseWriter.Flush()
}

func (w *syncGinResponseWriter) snapshot() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestSSEHeartbeatAndClientDisconnectEarlyAbort(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()

	c, _ := newSSECtx()
	sw := &syncGinResponseWriter{ResponseWriter: c.Writer}
	c.Writer = sw
	clientCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rtCtx := withStreamRuntime(clientCtx, streamRuntimeCfg{
		maxDuration:    5 * time.Second,
		chunkIdle:      5 * time.Second,
		heartbeatEvery: 15 * time.Millisecond,
		origClientCtx:  clientCtx,
		hbWriter:       c.Writer,
	})
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil).WithContext(rtCtx)

	done := make(chan error, 1)
	go func() {
		_, _, err := (openaiAdapter{}).pipeSSE(c, pr)
		done <- err
	}()

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if strings.Contains(sw.snapshot(), ": keep-alive\n\n") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(sw.snapshot(), ": keep-alive\n\n") {
		t.Fatalf("expected SSE keep-alive heartbeat comment, got %q", sw.snapshot())
	}

	cancelStart := time.Now()
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("pipeSSE after client cancel = %v, want nil early exit", err)
		}
		if time.Since(cancelStart) > 250*time.Millisecond {
			t.Fatalf("pipeSSE took too long to abort upstream after cancel: %v", time.Since(cancelStart))
		}
	case <-time.After(time.Second):
		t.Fatal("pipeSSE hung after downstream client disconnect")
	}

	// Closing downstream must close upstream reader immediately so writes unblock with ErrClosedPipe.
	if _, werr := pw.Write([]byte("data: late\n\n")); werr == nil {
		t.Fatal("expected pipe write to fail after downstream abort closed reader")
	}
}

func TestChannelBulkheadSlotAndSelectionFactor(t *testing.T) {
	r := &Relay{}
	chSlow := &Channel{ID: 101, Weight: 100, Priority: 10, ConfigJSON: `{"max_concurrent": 1}`}
	chFast := &Channel{ID: 102, Weight: 10, Priority: 0, ConfigJSON: `{"max_concurrent": 4}`}

	if got := r.channelSelectionFactor(chSlow); got != 1.0 {
		t.Fatalf("initial factor = %v, want 1.0", got)
	}

	rel1, ok1 := r.tryAcquireChannelSlot(chSlow)
	if !ok1 {
		t.Fatal("first slot acquire on chSlow failed")
	}
	if got := r.channelInflightCount(chSlow.ID); got != 1 {
		t.Fatalf("inflight = %d, want 1", got)
	}
	if factor := r.channelSelectionFactor(chSlow); factor >= 0.5 {
		t.Fatalf("saturated selection factor = %v, want <= 0.25", factor)
	}

	if _, ok2 := r.tryAcquireChannelSlot(chSlow); ok2 {
		t.Fatal("expected second concurrent acquire on chSlow (max_concurrent=1) to be rejected")
	}

	relFast, okFast := r.tryAcquireChannelSlot(chFast)
	if !okFast {
		t.Fatal("fast channel acquire should succeed while slow channel is saturated")
	}
	relFast()
	rel1()

	if got := r.channelInflightCount(chSlow.ID); got != 0 {
		t.Fatalf("inflight after release = %d, want 0", got)
	}
	rel2, ok3 := r.tryAcquireChannelSlot(chSlow)
	if !ok3 {
		t.Fatal("slot acquire after release should succeed")
	}
	rel2()
}

func TestStreamPayloadHeapUnpinning(t *testing.T) {
	largeContent := strings.Repeat("x", 64*1024)
	src := fmt.Sprintf(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"%s"}]}`, largeContent)

	raw, buf, err := readBodyPooled(strings.NewReader(src), 1<<20)
	if err != nil {
		t.Fatalf("readBodyPooled err = %v", err)
	}
	var parsed map[string]any
	if err := unmarshalJSON(raw, &parsed); err != nil {
		t.Fatalf("jsonUnmarshalFast err = %v", err)
	}

	env := &protocolEnvelope{operation: ModeChat}
	if issue := env.inspect(parsed, raw); issue != nil {
		t.Fatal(issue)
	}
	env.demand.body = parsed
	p := &chatPayload{raw: raw, buf: buf, req: parsed, protocol: env}
	p.release()
	if p.raw != nil || p.buf != nil || p.req != nil || env.blocks != nil || env.demand.body != nil || env.chatInput != nil {
		t.Fatal("request data retained after stream handoff")
	}
	p.release() // idempotent safety check
}

func BenchmarkSnapCacheReadParallel(b *testing.B) {
	c := newSnapCache[[]Channel](time.Minute, time.Now)
	seed := []Channel{{ID: 1, Name: "c1"}, {ID: 2, Name: "c2"}}
	_, _ = c.getOrLoad(func() ([]Channel, error) { return seed, nil })

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			got, err := c.getOrLoad(func() ([]Channel, error) { return seed, nil })
			if err != nil || len(got) != 2 {
				b.Fatalf("unexpected snap result: len=%d err=%v", len(got), err)
			}
		}
	})
}

func BenchmarkTTLCacheReadParallel(b *testing.B) {
	c := newTTLCacheWithHash[[32]byte, uint64](time.Minute, time.Now, hashDigest32, sfDigest32)
	var keys [64][32]byte
	for i := range keys {
		keys[i][0] = byte(i)
		keys[i][31] = byte(i * 3)
		val := uint64(i + 1)
		_, _ = c.getOrLoad(keys[i], func() (uint64, error) { return val, nil })
	}

	var idx atomic.Uint64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		local := idx.Add(1)
		for pb.Next() {
			local++
			k := keys[local&63]
			v, err := c.getOrLoad(k, func() (uint64, error) { return 0, nil })
			if err != nil || v == 0 {
				b.Fatalf("unexpected ttlCache result: v=%d err=%v", v, err)
			}
		}
	})
}

func BenchmarkOpenAISSEPipe(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 199; i++ {
		sb.WriteString(`data: {"id":"chatcmpl-bench","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"token "}}]}`)
		sb.WriteString("\n\n")
	}
	sb.WriteString(`data: {"id":"chatcmpl-bench","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"end"},"finish_reason":"stop"}],"usage":{"prompt_tokens":128,"completion_tokens":200}}`)
	sb.WriteString("\n\ndata: [DONE]\n\n")
	payload := []byte(sb.String())

	c, rec := newSSECtx()
	adapter := openaiAdapter{}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec.Body.Reset()
		u, _, err := adapter.pipeSSE(c, bytes.NewReader(payload))
		if err != nil || u.CompletionTokens != 200 {
			b.Fatalf("pipeSSE failed: u=%+v err=%v", u, err)
		}
	}
}

func BenchmarkEstimateRequestTokens_32K(b *testing.B) {
	text := strings.Repeat("The quick brown fox jumps over the lazy dog. 你好世界。", 600)
	raw := []byte(fmt.Sprintf(`{"model":"gpt-4o","messages":[{"role":"user","content":%q}]}`, text))
	var req map[string]any
	if err := unmarshalJSON(raw, &req); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		toks := CountChatTokensFast(req, raw)
		if toks <= 0 {
			b.Fatalf("invalid token estimate: %d", toks)
		}
	}
}

func TestOpenAIRawPassthroughFastPath(t *testing.T) {
	ch := &Channel{ID: 1, Provider: "openai", BaseURL: "https://api.openai.com/v1"}
	ad := openaiAdapter{}

	// 1. Non-stream: raw bytes forwarded verbatim (whitespace and custom key order preserved).
	rawNonStream := []byte(`{  "z_custom": 1, "model": "gpt-4o", "messages": [{"role":"user","content":"hi"}] }`)
	var req1 map[string]any
	if err := unmarshalJSON(rawNonStream, &req1); err != nil {
		t.Fatal(err)
	}
	up1, err := ad.buildRequestRaw(context.Background(), ch, "sk-test", rawNonStream, req1, false)
	if err != nil {
		t.Fatal(err)
	}
	got1, _ := io.ReadAll(up1.Body)
	if !bytes.Equal(got1, rawNonStream) {
		t.Fatalf("non-stream raw passthrough altered body:\ngot:  %s\nwant: %s", got1, rawNonStream)
	}

	// 2. Stream without stream_options: O(1) suffix splice without re-marshaling messages.
	rawStream := []byte(`{ "z_custom": 2, "model": "gpt-4o", "stream": true, "messages": [{"role":"user","content":"hi"}] }`)
	var req2 map[string]any
	if err := unmarshalJSON(rawStream, &req2); err != nil {
		t.Fatal(err)
	}
	up2, err := ad.buildRequestRaw(context.Background(), ch, "sk-test", rawStream, req2, true)
	if err != nil {
		t.Fatal(err)
	}
	got2, _ := io.ReadAll(up2.Body)
	if !bytes.HasPrefix(got2, []byte(`{ "z_custom": 2,`)) || !bytes.Contains(got2, []byte(`"stream_options":{"include_usage":true}`)) {
		t.Fatalf("stream raw splice unexpected body: %s", got2)
	}
	var verify2 map[string]any
	if err := unmarshalJSON(got2, &verify2); err != nil {
		t.Fatalf("stream raw splice produced invalid JSON: %v (%s)", err, got2)
	}
	if !hasIncludeUsageTrue(verify2) {
		t.Fatalf("spliced stream body missing include_usage=true: %v", verify2)
	}

	// 3. Stream already including include_usage=true: raw bytes preserved untouched.
	rawStreamWithOpt := []byte(`{"model":"gpt-4o","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hi"}]}`)
	var req3 map[string]any
	if err := unmarshalJSON(rawStreamWithOpt, &req3); err != nil {
		t.Fatal(err)
	}
	up3, err := ad.buildRequestRaw(context.Background(), ch, "sk-test", rawStreamWithOpt, req3, true)
	if err != nil {
		t.Fatal(err)
	}
	got3, _ := io.ReadAll(up3.Body)
	if !bytes.Equal(got3, rawStreamWithOpt) {
		t.Fatalf("stream with include_usage altered body: %s", got3)
	}
}

func TestChannelFRTEWMASelectionFactor(t *testing.T) {
	r := &Relay{}
	chFast := &Channel{ID: 201, Weight: 10}
	chSlow := &Channel{ID: 202, Weight: 10}

	for range 5 {
		r.observeFRT(chFast.ID, 200)
		r.observeFRT(chSlow.ID, 15000)
	}
	fastFactor := r.channelSelectionFactor(chFast)
	slowFactor := r.channelSelectionFactor(chSlow)
	if fastFactor != 1.0 {
		t.Fatalf("fast FRT factor = %v, want 1.0", fastFactor)
	}
	if slowFactor > 0.30 || slowFactor < frtFactorFloor {
		t.Fatalf("slow FRT factor = %v, want in [%.2f, 0.30]", slowFactor, frtFactorFloor)
	}

	const picks = 2000
	fastCount := 0
	tier := []*Channel{chFast, chSlow}
	for range picks {
		picked := weightedPick(tier, func(id uint64) float64 {
			if id == chFast.ID {
				return r.channelSelectionFactor(chFast)
			}
			return r.channelSelectionFactor(chSlow)
		})
		if picked.ID == chFast.ID {
			fastCount++
		}
	}
	if fastShare := float64(fastCount) / float64(picks); fastShare < 0.72 {
		t.Fatalf("fast channel pick share = %.3f, want >= 0.72", fastShare)
	}
}

type blockingStreamReader struct {
	mu     sync.Mutex
	closed bool
	ch     chan struct{}
}

func newBlockingStreamReader() *blockingStreamReader {
	return &blockingStreamReader{ch: make(chan struct{})}
}

func (b *blockingStreamReader) Read(_ []byte) (int, error) {
	<-b.ch
	return 0, io.ErrClosedPipe
}

func (b *blockingStreamReader) Close() error {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		close(b.ch)
	}
	b.mu.Unlock()
	return nil
}

func TestConcurrent2000SlowStreamsHeapAndGoroutineBudget(t *testing.T) {
	const numStreams = 2000

	// Warm reader and cancellation pools before measuring idle streams.
	for range 16 {
		br := newBlockingStreamReader()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = pumpLineBytes(ctx, br, nil, func([]byte) error { return nil })
	}
	runtime.GC()
	runtime.GC()

	var baseMem runtime.MemStats
	runtime.ReadMemStats(&baseMem)
	baseGoroutines := runtime.NumGoroutine()

	largeTemplate := []byte(fmt.Sprintf(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"%s"}]}`, strings.Repeat("A", 64*1024)))

	ctx, cancelAll := context.WithCancel(context.Background())
	defer cancelAll()

	var readyWG sync.WaitGroup
	var doneWG sync.WaitGroup
	readyWG.Add(numStreams)
	doneWG.Add(numStreams)

	rtCtx := withStreamRuntime(ctx, streamRuntimeCfg{
		maxDuration:    10 * time.Minute,
		chunkIdle:      2 * time.Minute,
		heartbeatEvery: 15 * time.Second,
		origClientCtx:  ctx,
	})

	for range numStreams {
		go func() {
			defer doneWG.Done()
			// Simulate full request ingest (64KB body + JSON AST) followed by immediate pre-SSE unpinning.
			raw, buf, err := readBodyPooled(bytes.NewReader(largeTemplate), 1<<20)
			if err != nil {
				readyWG.Done()
				return
			}
			var parsed map[string]any
			_ = unmarshalJSON(raw, &parsed)
			payload := &chatPayload{raw: raw, buf: buf, req: parsed}
			raw = nil
			parsed = nil
			payload.release()
			payload = nil

			body := newBlockingStreamReader()
			readyWG.Done()
			_ = pumpLineBytes(rtCtx, body, nil, func([]byte) error { return nil })
		}()
	}

	readyWG.Wait()
	// Give newly spawned goroutines a short beat to enter br.ReadSlice('\n').
	time.Sleep(80 * time.Millisecond)
	runtime.GC()
	runtime.GC()

	var liveMem runtime.MemStats
	runtime.ReadMemStats(&liveMem)
	liveGoroutines := runtime.NumGoroutine()

	goroutineDelta := liveGoroutines - baseGoroutines
	var netHeap uint64
	if liveMem.HeapAlloc > baseMem.HeapAlloc {
		netHeap = liveMem.HeapAlloc - baseMem.HeapAlloc
	}
	perStreamBytes := netHeap / numStreams
	t.Logf("2000 slow streams: liveGoroutines delta=%d, netHeap=%.2f MB, perStream=%d B (%.2f KB)",
		goroutineDelta, float64(netHeap)/(1024*1024), perStreamBytes, float64(perStreamBytes)/1024.0)

	// True 1-goroutine-per-stream assertion (must be ~numStreams, not 2x-3x).
	if goroutineDelta > numStreams+128 {
		t.Fatalf("goroutine delta = %d for %d streams, want <= %d (1 goroutine per stream)", goroutineDelta, numStreams, numStreams+128)
	}
	// Live heap budget assertion: < 10 KB per active 600s slow stream after unpinning 64KB request body.
	if perStreamBytes >= 10*1024 {
		t.Fatalf("per-stream live heap = %d B (%.2f KB), want < 10 KB", perStreamBytes, float64(perStreamBytes)/1024.0)
	}

	cancelAll()
	doneWG.Wait()

	// Wait briefly for AfterFunc callbacks and verify zero goroutine leak.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseGoroutines+16 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+16 {
		t.Fatalf("goroutine leak after closing %d streams: before=%d after=%d", numStreams, baseGoroutines, afterGoroutines)
	}
}

func BenchmarkOpenAIBuildRequestRaw_32K(b *testing.B) {
	ch := &Channel{ID: 1, Provider: "openai", BaseURL: "https://api.openai.com/v1"}
	ad := openaiAdapter{}
	text := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 700)
	raw := []byte(fmt.Sprintf(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":%q}]}`, text))
	var req map[string]any
	if err := unmarshalJSON(raw, &req); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		upReq, err := ad.buildRequestRaw(context.Background(), ch, "sk-test", raw, req, true)
		if err != nil || upReq == nil {
			b.Fatalf("buildRequestRaw failed: %v", err)
		}
	}
}

func BenchmarkOpenAIBuildRequestMarshal_32K(b *testing.B) {
	ch := &Channel{ID: 1, Provider: "openai", BaseURL: "https://api.openai.com/v1"}
	ad := openaiAdapter{}
	text := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 700)
	raw := []byte(fmt.Sprintf(`{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":%q}]}`, text))
	var req map[string]any
	if err := unmarshalJSON(raw, &req); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		upReq, err := ad.buildRequest(context.Background(), ch, "sk-test", req, true)
		if err != nil || upReq == nil {
			b.Fatalf("buildRequest failed: %v", err)
		}
	}
}
