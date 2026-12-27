package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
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
	tailUsage      func(*protocolEvent)
	grace          time.Duration
	firstProgress  time.Duration
	wire           *wireWriter
	cancelUpstream context.CancelFunc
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

// emitStreamError 在流中途异常时给客户端补一个 OpenAI 形态的 error 帧，
// 避免客户端把截断的流误当完整响应（与前端 Playground 的 error 帧探测一致）。
func emitStreamError(w gin.ResponseWriter, msg string) {
	b, _ := json.Marshal(gin.H{"error": gin.H{"message": msg, "type": "upstream_error"}})
	_, _ = w.WriteString("data: " + string(b) + "\n\n")
	w.Flush()
}

// converter 枚举（advanced_custom，0036）：出站 openai chat → 上游格式，复用既有 adapter 家族。
const (
	ConverterNone          = "none"
	ConverterToAnthropic   = "openai_chat_to_anthropic_messages"
	ConverterToGemini      = "openai_chat_to_gemini_generate_content"
	ConverterToOpenAIResp  = "openai_chat_to_openai_responses"
	ConverterToOllama      = "openai_chat_to_ollama_chat"
	ProviderAdvancedCustom = "advanced_custom"
)

// ValidConverter：converter 是否合法（空 = 不用 converter，按 provider）。
func ValidConverter(c string) bool {
	switch c {
	case "", ConverterNone, ConverterToAnthropic, ConverterToGemini, ConverterToOpenAIResp, ConverterToOllama,
		ConverterToWenxin, ConverterToZhipuV3, ConverterToPalm:
		return true
	}
	return false
}

// adapterForChannel：渠道级适配器选择。converter 非空（advanced_custom）→ 按 converter 分发；
// 否则回退按 provider（adapterFor）。
func adapterForChannel(ch *Channel) adapter {
	// Registration identifies the family before the target is hydrated.
	// Fixed-key adapters reject invalid targets at preflight and build time.
	if CloudKeyProvider(ch.Provider) {
		return adapterFor(ch.Provider)
	}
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
	case ConverterToOllama:
		return &ollamaAdapter{}
	case ConverterToWenxin, ConverterToZhipuV3, ConverterToPalm:
		return &legacyTextAdapter{converter: ch.Converter}
	default:
		return unavailableAdapter{}
	}
}

// adapterFor 按渠道 provider 选择适配器：先查档案注册表（providers.go）的 Adapter 字段，
// 未登记的 provider 必须有显式协议或经过验签的扩展。
func adapterFor(provider string) adapter {
	p, ok := ProfileFor(provider)
	if !ok {
		return unavailableAdapter{}
	}
	switch p.Adapter {
	case "spark_ws":
		return &sparkAdapter{}
	case "coze":
		return &cozeChatAdapter{}
	case "dify":
		return &difyChatAdapter{}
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
	if c.Request != nil && c.Request.TLS != nil && c.Request.ProtoMajor == 1 {
		streamRuntimeFrom(c.Request.Context()).wire.bindTransport(c.Request)
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Status(http.StatusOK)
}

// StreamChunkTimeout：流式 per-chunk 空闲超时（仅合法进度重置）。测试可缩短。
var StreamChunkTimeout = 120 * time.Second

// StreamMaxDuration：聊天 SSE 会话默认总时长上限（默认 600s，可配置或按渠道覆盖）。
var StreamMaxDuration = 600 * time.Second

// StreamHeartbeatInterval：上游长思考静默期向下游发送 SSE 保活注释帧的间隔（默认 15s）。
var StreamHeartbeatInterval = 15 * time.Second

// UpstreamFirstByteTimeout：上游首个响应头到达超时（默认 120s，超时前可切换备用渠道）。
var UpstreamFirstByteTimeout = 120 * time.Second
