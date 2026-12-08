package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	sseSmallReadBufSize = 4 * 1024
	sseMaxLineBytes     = 1 << 20
)

var (
	sseReader4KPool = sync.Pool{
		New: func() any {
			return bufio.NewReaderSize(nil, sseSmallReadBufSize)
		},
	}
	sseLargeLinePool = sync.Pool{
		New: func() any {
			b := make([]byte, 0, 64*1024)
			return &b
		},
	}
	sseKeepAliveComment = []byte(": keep-alive\n\n")
)

func acquireSSEReader4K(r io.Reader) *bufio.Reader {
	br := sseReader4KPool.Get().(*bufio.Reader)
	br.Reset(r)
	return br
}

func releaseSSEReader4K(br *bufio.Reader) {
	if br == nil {
		return
	}
	br.Reset(nil)
	sseReader4KPool.Put(br)
}

func trimLineCRLF(line []byte) []byte {
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
	}
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	return line
}

// adapter：厂商协议适配器（设计 §4.4）。对外统一 OpenAI 格式，adapter 负责双向转换。
// 新增厂商 = 新增一个实现 + adapterFor 注册 + 真实 raw response fixture 测试（红线 4 泛化）。
type adapter interface {
	// buildRequest 把统一格式请求转换为上游请求（含端点、headers、鉴权）。
	buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error)
	// pipeJSON 读取非流式上游响应，转换为统一格式写给客户端，返回 usage、响应字节数、
	// 以及流终止错误（读体失败=上游异常；nil=正常）。
	pipeJSON(c *gin.Context, body io.Reader) (usage, int, error)
	// pipeSSE 流式透传/转换，返回 usage、输出字节数、以及流终止错误
	// （stall/读错误=上游异常，不可计为 success；nil=正常收尾）。
	pipeSSE(c *gin.Context, body io.Reader) (usage, int, error)
}

// 流终止异常分类（P1-5）：用于把"已发 200 头但中途 stall/读错误"的截断流判为上游错误，
// 而非误记为 success。客户端断连（ctx.Done）不算上游错误（用户主动放弃）。
var (
	errStreamStalled  = errors.New("relay: upstream stream stalled (per-chunk timeout)")
	errStreamReadFail = errors.New("relay: upstream stream read failed")
	// errUpstreamReported：上游在流内显式上报失败（如 Responses 的 response.failed 事件）。
	// 与截断同类——不可计为 success，交由 relay 记 StatusUpstreamError。
	errUpstreamReported  = errors.New("relay: upstream reported failure mid-stream")
	errStreamMaxDuration = errors.New("relay: upstream stream exceeded max duration")
)

type streamRuntimeCfg struct {
	maxDuration    time.Duration
	chunkIdle      time.Duration
	heartbeatEvery time.Duration
	origClientCtx  context.Context
	hbWriter       gin.ResponseWriter
}

type streamRuntimeKey struct{}

func withStreamRuntime(ctx context.Context, cfg streamRuntimeCfg) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, streamRuntimeKey{}, cfg)
}

func streamRuntimeFrom(ctx context.Context) streamRuntimeCfg {
	if ctx != nil {
		if v, ok := ctx.Value(streamRuntimeKey{}).(streamRuntimeCfg); ok {
			if v.chunkIdle <= 0 {
				v.chunkIdle = StreamChunkTimeout
			}
			if v.maxDuration <= 0 {
				v.maxDuration = StreamMaxDuration
			}
			if v.heartbeatEvery <= 0 {
				v.heartbeatEvery = StreamHeartbeatInterval
			}
			return v
		}
	}
	return streamRuntimeCfg{
		maxDuration:    StreamMaxDuration,
		chunkIdle:      StreamChunkTimeout,
		heartbeatEvery: StreamHeartbeatInterval,
	}
}

// emitStreamError 在流中途异常时给客户端补一个 OpenAI 形态的 error 帧 + [DONE]，
// 避免客户端把截断的流误当完整响应（与前端 Playground 的 error 帧探测一致）。
func emitStreamError(w gin.ResponseWriter, msg string) {
	b, _ := json.Marshal(gin.H{"error": gin.H{"message": msg, "type": "upstream_error"}})
	_, _ = w.WriteString("data: " + string(b) + "\n\n")
	_, _ = w.WriteString("data: [DONE]\n\n")
	w.Flush()
}

// converter 枚举（advanced_custom，0036）：出站 openai chat → 上游格式，复用既有 adapter 家族。
const (
	ConverterNone          = "none"
	ConverterToAnthropic   = "openai_chat_to_anthropic_messages"
	ConverterToGemini      = "openai_chat_to_gemini_generate_content"
	ConverterToOpenAIResp  = "openai_chat_to_openai_responses"
	ProviderAdvancedCustom = "advanced_custom"
)

// ValidConverter：converter 是否合法（空 = 不用 converter，按 provider）。
func ValidConverter(c string) bool {
	switch c {
	case "", ConverterNone, ConverterToAnthropic, ConverterToGemini, ConverterToOpenAIResp:
		return true
	}
	return false
}

// adapterForChannel：渠道级适配器选择。converter 非空（advanced_custom）→ 按 converter 分发；
// 否则回退按 provider（adapterFor）。
func adapterForChannel(ch *Channel) adapter {
	switch ch.Converter {
	case "", ConverterNone:
		if ch.Converter == ConverterNone { // 显式 none：openai 透传（advanced_custom 常用）
			return openaiAdapter{}
		}
		return adapterFor(ch.Provider)
	case ConverterToAnthropic:
		return anthropicAdapter{}
	case ConverterToGemini:
		return geminiAdapter{}
	case ConverterToOpenAIResp:
		return openaiResponsesAdapter{}
	default:
		return adapterFor(ch.Provider) // 未知 converter：保守回退 provider（admin 写入已校验）
	}
}

// adapterFor 按渠道 provider 选择适配器：先查档案注册表（providers.go）的 Adapter 字段，
// 未登记的 provider 按 OpenAI 兼容处理（自建/聚合上游大多说 OpenAI 方言）。
func adapterFor(provider string) adapter {
	name := provider
	if p, ok := ProfileFor(provider); ok {
		name = p.Adapter
	}
	switch name {
	case "anthropic":
		return anthropicAdapter{}
	case "gemini":
		return geminiAdapter{}
	case "azure":
		return azureAdapter{}
	case "volcengine":
		return volcengineChatAdapter{}
	case "bedrock":
		return bedrockAdapter{}
	case "vertex":
		return vertexAdapter{}
	case "openai-responses":
		return openaiResponsesAdapter{}
	default:
		return openaiAdapter{}
	}
}

func sseHeaders(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Status(http.StatusOK)
}

// StreamChunkTimeout：流式 per-chunk 空闲超时（每收到一行重置）。测试可缩短。
var StreamChunkTimeout = 120 * time.Second

// StreamMaxDuration：聊天 SSE 会话默认总时长上限（默认 600s，可配置或按渠道覆盖）。
var StreamMaxDuration = 600 * time.Second

// StreamHeartbeatInterval：上游长思考静默期向下游发送 SSE 保活注释帧的间隔（默认 15s）。
var StreamHeartbeatInterval = 15 * time.Second

// UpstreamFirstByteTimeout：上游首个响应头到达超时（默认 120s，超时前可切换备用渠道）。
var UpstreamFirstByteTimeout = 120 * time.Second

const (
	abortNone int32 = iota
	abortStall
	abortMaxDuration
	abortCanceled
)

const sseWatchdogShards = 8

type sseWatchEntry struct {
	startedNano    int64
	lastActiveNano atomic.Int64
	lastHBNano     atomic.Int64
	maxDur         time.Duration
	chunkIdle      time.Duration
	heartbeat      time.Duration
	origClientCtx  context.Context
	hbWriter       gin.ResponseWriter
	writeMu        *sync.Mutex
	closer         io.Closer
	abortReason    *atomic.Int32
	closed         atomic.Bool
}

type sseWatchShard struct {
	mu      sync.Mutex
	entries map[*sseWatchEntry]struct{}
	wakeCh  chan struct{}
	once    sync.Once
}

var (
	globalSSEWatchShards [sseWatchdogShards]sseWatchShard
	globalSSEWatchSeq    atomic.Uint64
)

func registerSSEWatch(e *sseWatchEntry) *sseWatchShard {
	sh := &globalSSEWatchShards[globalSSEWatchSeq.Add(1)%sseWatchdogShards]
	sh.once.Do(func() {
		sh.entries = make(map[*sseWatchEntry]struct{}, 64)
		sh.wakeCh = make(chan struct{}, 1)
		go sh.run()
	})
	sh.mu.Lock()
	sh.entries[e] = struct{}{}
	sh.mu.Unlock()
	select {
	case sh.wakeCh <- struct{}{}:
	default:
	}
	return sh
}

func (sh *sseWatchShard) unregister(e *sseWatchEntry) {
	e.writeMu.Lock()
	e.closed.Store(true)
	e.writeMu.Unlock()
	sh.mu.Lock()
	delete(sh.entries, e)
	sh.mu.Unlock()
}

func (sh *sseWatchShard) run() {
	timer := time.NewTimer(time.Second)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()

	var snapshot []*sseWatchEntry
	for {
		sh.mu.Lock()
		n := len(sh.entries)
		if n == 0 {
			sh.mu.Unlock()
			<-sh.wakeCh
			continue
		}
		snapshot = snapshot[:0]
		if cap(snapshot) < n {
			snapshot = make([]*sseWatchEntry, 0, n)
		}
		for e := range sh.entries {
			snapshot = append(snapshot, e)
		}
		sh.mu.Unlock()

		now := time.Now().UnixNano()
		nextDelay := time.Second
		for _, e := range snapshot {
			if e.closed.Load() {
				continue
			}
			if e.maxDur > 0 {
				if elapsed := now - e.startedNano; elapsed >= e.maxDur.Nanoseconds() {
					if e.abortReason.CompareAndSwap(abortNone, abortMaxDuration) {
						e.writeMu.Lock()
						if !e.closed.Load() {
							_ = e.closer.Close()
						}
						e.writeMu.Unlock()
					}
					continue
				} else if rem := e.maxDur - time.Duration(elapsed); rem < nextDelay {
					nextDelay = rem
				}
			}
			lastAct := e.lastActiveNano.Load()
			if e.chunkIdle > 0 {
				if idle := now - lastAct; idle >= e.chunkIdle.Nanoseconds() {
					if e.abortReason.CompareAndSwap(abortNone, abortStall) {
						e.writeMu.Lock()
						if !e.closed.Load() {
							_ = e.closer.Close()
						}
						e.writeMu.Unlock()
					}
					continue
				} else if rem := e.chunkIdle - time.Duration(idle); rem < nextDelay {
					nextDelay = rem
				}
			}
			if e.heartbeat > 0 && e.hbWriter != nil {
				lastHB := e.lastHBNano.Load()
				idleAnchor := max(lastAct, lastHB)
				if since := now - idleAnchor; since >= e.heartbeat.Nanoseconds() {
					if e.origClientCtx == nil || e.origClientCtx.Err() == nil {
						if e.writeMu.TryLock() {
							var werr error
							if !e.closed.Load() {
								_, werr = e.hbWriter.Write(sseKeepAliveComment)
								if werr == nil {
									e.hbWriter.Flush()
								}
							}
							e.writeMu.Unlock()
							e.lastHBNano.Store(time.Now().UnixNano())
							if werr != nil && e.abortReason.CompareAndSwap(abortNone, abortCanceled) {
								e.writeMu.Lock()
								if !e.closed.Load() {
									_ = e.closer.Close()
								}
								e.writeMu.Unlock()
								continue
							}
						} else {
							e.lastHBNano.Store(now)
						}
					} else {
						e.lastHBNano.Store(now)
					}
					if e.heartbeat < nextDelay {
						nextDelay = e.heartbeat
					}
				} else if rem := e.heartbeat - time.Duration(since); rem < nextDelay {
					nextDelay = rem
				}
			}
		}
		for i := range snapshot {
			snapshot[i] = nil
		}

		if nextDelay < 2*time.Millisecond {
			nextDelay = 2 * time.Millisecond
		}
		timer.Reset(nextDelay)
		select {
		case <-timer.C:
		case <-sh.wakeCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
}

func pumpLines(ctx context.Context, body io.Reader, handle func(line string)) error {
	return pumpLineBytes(ctx, body, nil, func(raw []byte) error {
		handle(string(raw))
		return nil
	})
}

// pumpLineBytes streams newline-delimited lines from body with a pooled 4KB bufio.Reader,
// single-goroutine hot-path reading, optional 15s SSE keep-alive heartbeat, per-chunk idle timeout,
// and configurable session max duration cutoff.
func pumpLineBytes(ctx context.Context, body io.Reader, hbWriter gin.ResponseWriter, onLine func(rawLine []byte) error) error {
	cfg := streamRuntimeFrom(ctx)
	if hbWriter != nil && cfg.hbWriter == nil {
		cfg.hbWriter = hbWriter
	}
	chunkIdle := cfg.chunkIdle
	if chunkIdle <= 0 {
		chunkIdle = StreamChunkTimeout
	}
	maxDur := cfg.maxDuration
	heartbeat := cfg.heartbeatEvery

	closer, hasCloser := body.(io.Closer)
	if !hasCloser {
		return pumpLineBytesNoCloser(ctx, body, chunkIdle, maxDur, onLine)
	}

	startedNano := time.Now().UnixNano()
	var abortReason atomic.Int32
	var writeMu sync.Mutex

	watchEntry := &sseWatchEntry{
		startedNano:   startedNano,
		maxDur:        maxDur,
		chunkIdle:     chunkIdle,
		heartbeat:     heartbeat,
		origClientCtx: cfg.origClientCtx,
		hbWriter:      cfg.hbWriter,
		writeMu:       &writeMu,
		closer:        closer,
		abortReason:   &abortReason,
	}
	watchEntry.lastActiveNano.Store(startedNano)
	watchEntry.lastHBNano.Store(startedNano)

	stopCtxCancel := context.AfterFunc(ctx, func() {
		if abortReason.CompareAndSwap(abortNone, abortCanceled) {
			writeMu.Lock()
			if !watchEntry.closed.Load() {
				_ = closer.Close()
			}
			writeMu.Unlock()
		}
	})
	watchShard := registerSSEWatch(watchEntry)

	defer func() {
		stopCtxCancel()
		watchShard.unregister(watchEntry)
	}()

	br := acquireSSEReader4K(body)
	defer releaseSSEReader4K(br)

	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			bufPtr := sseLargeLinePool.Get().(*[]byte)
			full := (*bufPtr)[:0]
			full = append(full, line...)
			for errors.Is(err, bufio.ErrBufferFull) && len(full) < sseMaxLineBytes {
				line, err = br.ReadSlice('\n')
				full = append(full, line...)
			}
			if len(full) > sseMaxLineBytes {
				full = full[:sseMaxLineBytes]
			}
			watchEntry.lastActiveNano.Store(time.Now().UnixNano())
			trimmed := trimLineCRLF(full)
			writeMu.Lock()
			cbErr := onLine(trimmed)
			writeMu.Unlock()
			if cap(full) <= sseMaxLineBytes {
				*bufPtr = full[:0]
				sseLargeLinePool.Put(bufPtr)
			}
			if cbErr != nil {
				if abortReason.CompareAndSwap(abortNone, abortCanceled) {
					_ = closer.Close()
				}
				return nil
			}
			if err == io.EOF {
				return nil
			}
			if err != nil {
				break
			}
			continue
		}

		if len(line) > 0 {
			watchEntry.lastActiveNano.Store(time.Now().UnixNano())
			trimmed := trimLineCRLF(line)
			writeMu.Lock()
			cbErr := onLine(trimmed)
			writeMu.Unlock()
			if cbErr != nil {
				if abortReason.CompareAndSwap(abortNone, abortCanceled) {
					_ = closer.Close()
				}
				return nil
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			switch abortReason.Load() {
			case abortMaxDuration:
				return errStreamMaxDuration
			case abortStall:
				return errStreamStalled
			case abortCanceled:
				return nil
			}
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("%w: %v", errStreamReadFail, err)
		}
	}

	switch abortReason.Load() {
	case abortMaxDuration:
		return errStreamMaxDuration
	case abortStall:
		return errStreamStalled
	case abortCanceled:
		return nil
	}
	if ctx.Err() != nil {
		return nil
	}
	return nil
}

func pumpLineBytesNoCloser(ctx context.Context, body io.Reader, chunkIdle, maxDur time.Duration, onLine func(rawLine []byte) error) error {
	type lineRes struct {
		data []byte
		err  error
	}
	lines := make(chan lineRes, 16)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		defer close(lines)
		br := acquireSSEReader4K(body)
		defer releaseSSEReader4K(br)
		for {
			raw, err := br.ReadBytes('\n')
			if len(raw) > 0 {
				select {
				case lines <- lineRes{data: trimLineCRLF(raw)}:
				case <-stop:
					return
				}
			}
			if err != nil {
				select {
				case lines <- lineRes{err: err}:
				case <-stop:
				}
				return
			}
		}
	}()

	idleTimer := time.NewTimer(chunkIdle)
	defer idleTimer.Stop()
	var maxTimerCh <-chan time.Time
	if maxDur > 0 {
		mt := time.NewTimer(maxDur)
		defer mt.Stop()
		maxTimerCh = mt.C
	}
	for {
		select {
		case item, ok := <-lines:
			if !ok {
				return nil
			}
			if item.data != nil {
				if cbErr := onLine(item.data); cbErr != nil {
					return nil
				}
				if !idleTimer.Stop() {
					select {
					case <-idleTimer.C:
					default:
					}
				}
				idleTimer.Reset(chunkIdle)
			}
			if item.err != nil {
				if item.err == io.EOF {
					return nil
				}
				return fmt.Errorf("%w: %v", errStreamReadFail, item.err)
			}
		case <-idleTimer.C:
			return errStreamStalled
		case <-maxTimerCh:
			return errStreamMaxDuration
		case <-ctx.Done():
			return nil
		}
	}
}
