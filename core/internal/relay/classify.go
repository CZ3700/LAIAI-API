package relay

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/gin-gonic/gin"
)

// 上游错误分类（知识库 §2.1，提炼自 NewAPI service/channel.go:47-102 的生产规则）。
// 决定：① 是否禁用渠道（鉴权失效/配额耗尽 = 渠道坏了，禁用）；
//
//	② 是否换渠道重试（M2 接重试循环时用）。
type upstreamDisposition struct {
	AccountRejected bool   // explicit pre-execution account or funding rejection
	DisableChannel  bool   // 该渠道应自动禁用（凭证/配额类硬故障）
	Retryable       bool   // 可换渠道重试（M2）
	Reason          string // 禁用/分类原因，入 audit
	replayCode      string // only the original code/type token relevant to R06
}

// classifyUpstreamError 按 HTTP 状态码 + 上游错误体判定处置。
func classifyUpstreamError(provider string, statusCode int, body []byte) upstreamDisposition {
	d := upstreamDisposition{}

	// 解析上游错误体的 type/code（OpenAI/Claude 形态）+ RFC-7807 顶层 title/detail 回退
	// （Replicate 等方言 {"title":"Insufficient credit","detail":"...","status":402}——否则
	// 关键词匹配对象恒为空串：402 欠费不建议禁用、不换渠道，对抗 review CONFIRMED）。
	var parsed struct {
		Error struct {
			Type    string `json:"type"`
			Status  string `json:"status"`
			Code    any    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if json.Valid(body) {
		_ = dec.Decode(&parsed)
	}
	errType := strings.ToLower(strings.TrimSpace(parsed.Error.Type))
	errCode := strings.ToLower(toStr(parsed.Error.Code))
	msg := strings.ToLower(parsed.Error.Message)
	if msg == "" {
		msg = strings.ToLower(strings.TrimSpace(parsed.Title + " " + parsed.Detail))
	}

	// —— 鉴权/配额硬故障（知识库 §2.1）——DisableChannel 语义 = "渠道整体坏了"，
	// 现由 relay 记录为**禁用建议**（B-2：不自动禁用，运营手动决定）。关键词可宽：
	// 误判只是给运营一个待核实的建议（手动把关），不误摘好渠道。审计发现原关键词太窄——
	// Anthropic 余额(400)/AWS token 失效(403)/组织禁用等硬故障漏检，此处补齐。
	disableTypes := map[string]bool{
		"insufficient_quota": true, "insufficient_user_quota": true,
		"authentication_error": true, "permission_error": true, "forbidden": true,
		"billing_error": true,
	}
	disableCodes := map[string]bool{
		"invalid_api_key": true, "account_deactivated": true, "billing_not_active": true,
		"insufficient_quota": true, "billing_hard_limit_reached": true,
	}
	// 跨 provider 硬故障消息关键词（不论 HTTP 码；含 Anthropic/AWS/OpenAI/国产方言）
	disableMsgKeywords := []string{
		"credit balance", "insufficient balance", "insufficient credit", "余额不足", "欠费", "arrears",
		"exceeded your current quota", "quota exceed", "insufficient_quota", "billing",
		"organization has been disabled", "organization disabled", "account is not authorized",
		"not authorized", "security token", "invalid api key", "invalid_api_key",
		"account deactivated", "deactivated", "suspended", "operation not allowed",
	}
	switch {
	case disableTypes[errType]:
		d.DisableChannel, d.Reason = true, "upstream error type: "+errType
	case disableCodes[errCode]:
		d.DisableChannel, d.Reason = true, "upstream error code: "+errCode
	case statusCode == 401:
		d.DisableChannel, d.Reason = true, "upstream 401 unauthorized"
	case statusCode == 403 && provider == "gemini":
		d.DisableChannel, d.Reason = true, "gemini 403 forbidden"
	case strings.Contains(msg, "quota") && strings.Contains(msg, "exceed"):
		d.DisableChannel, d.Reason = true, "quota exceeded (message match)" // quota/exceed 分离匹配
	default:
		for _, kw := range disableMsgKeywords {
			if strings.Contains(msg, kw) {
				d.DisableChannel, d.Reason = true, "upstream hard failure (message: "+kw+")"
				break
			}
		}
	}

	// Some providers return invalid_request_error for exhausted accounts.
	// A broad keyword match alone is not sufficient to replay a POST.
	d.AccountRejected = d.DisableChannel && (disableCodes[errCode] ||
		errType == "insufficient_quota" || errType == "insufficient_user_quota" ||
		errType == "billing_error" || errType == "authentication_error" ||
		strings.Contains(msg, "credit balance is too low") || strings.Contains(msg, "insufficient balance") ||
		strings.Contains(msg, "insufficient credit") || strings.Contains(msg, "余额不足"))
	// Explicit content and validation failures supersede generic HTTP and
	// account hints. Anthropic also uses the generic invalid_request_error
	// type for a definitive 400 balance rejection.
	account400 := statusCode == 400 && d.AccountRejected && errType == "invalid_request_error"
	if terminalClientCode(errCode) || terminalClientCode(parsed.Error.Status) ||
		(terminalClientCode(errType) && !account400) || strings.Contains(msg, "maximum context length") {
		return upstreamDisposition{}
	}
	// Keep R06's original code-before-type precedence. A vendor token may be
	// opaque to diagnostics, but replacing it with the more descriptive type
	// must not authorize a replay. Never retain an opaque token here.
	policyCode := sanitizeErrCode(toStr(parsed.Error.Code))
	if policyCode == "" {
		policyCode = sanitizeErrCode(parsed.Error.Type)
	}
	if policyCode == "insufficient_quota" || policyCode == "invalid_api_key" || terminalClientCode(policyCode) {
		d.replayCode = policyCode
	}

	// —— 可重试性（知识库 §2.1 ShouldRetry）——
	// 504/524 网关超时、400/408 永不重试；其余 5xx 与 429 可换渠道重试。
	switch {
	case statusCode == 504 || statusCode == 524:
		d.Retryable = false // 真网关超时：换渠道大概率也超时，重试无意义
	case (statusCode == 400 || statusCode == 408) && !d.DisableChannel:
		d.Retryable = false // 纯客户端 400/408：请求本身的问题，换渠道无意义
	case d.DisableChannel || statusCode == 429 || (statusCode >= 500 && statusCode < 600):
		d.Retryable = true // 渠道坏了（含 400+认证类禁用）/限流/5xx：换一个健康渠道重试
	case statusCode == 403 || statusCode == 404 || statusCode == 409 || statusCode == 422:
		// 渠道特有 4xx（B-1）：该渠道无此模型权限(403)/模型在该渠道不存在(404)/冲突(409)/
		// 该渠道不受理(422)——换服务该模型的同层兄弟渠道可能成功。**不禁用渠道**（单请求特有，
		// 非渠道整体坏了）；换渠道耗尽仍失败则透传最后错误（不掩盖真错误，只多试）。
		d.Retryable = true
	}
	return d
}

// Diagnostic-only projection. Character checks alone would admit prompts,
// IDs and URLs encoded as provider-specific tokens. Keep known protocol
// labels and exact integer codes, then fall back to a stable classification.
func diagnosticErrorToken(token string) string {
	if token == "" || len(token) > 64 {
		return ""
	}
	if digits := strings.TrimPrefix(token, "-"); digits != "" && strings.Trim(digits, "0123456789") == "" {
		return token
	}
	switch strings.ToLower(token) {
	case "bad_request", "invalid_request_error", "invalid_request", "invalid_argument", "invalid_parameter",
		"missing_required_parameter", "unsupported_parameter", "unsupported_value", "invalid_value",
		"context_length_exceeded", "max_tokens_exceeded", "prompt_too_long", "request_too_large",
		"content_filter", "content_policy_violation", "safety", "refusal",
		"authentication_error", "invalid_api_key", "permission_error", "permission_denied",
		"unauthenticated", "unauthorized", "forbidden", "account_deactivated",
		"insufficient_quota", "insufficient_user_quota", "billing_error", "billing_not_active",
		"billing_hard_limit_reached", "rate_limit", "rate_limit_error", "rate_limit_exceeded",
		"resource_exhausted", "model_not_found", "not_found", "not_found_error",
		"conflict", "overloaded_error", "server_error", "internal_error", "internal_server_error",
		"api_error", "upstream_error", "service_unavailable", "unavailable", "timeout", "deadline_exceeded":
		return token
	}
	return ""
}

func upstreamErrorCode(dispReason string, body []byte) string {
	var parsed struct {
		Error struct {
			Type string `json:"type"`
			Code any    `json:"code"`
		} `json:"error"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if json.Valid(body) {
		_ = dec.Decode(&parsed)
	}
	if code := diagnosticErrorToken(toStr(parsed.Error.Code)); code != "" {
		return code
	}
	if code := diagnosticErrorToken(parsed.Error.Type); code != "" {
		return code
	}
	if class := genericErrClass(dispReason); class != "" {
		return class
	}
	if parsed.Error.Code != nil || parsed.Error.Type != "" {
		return "upstream_error"
	}
	return ""
}

// genericErrClass：把分类器 reason 折叠为不含 provider 名的通用状态类（HTTP 语义粒度）。
func genericErrClass(reason string) string {
	r := strings.ToLower(reason)
	switch {
	case strings.Contains(r, "401") || strings.Contains(r, "unauthorized") || strings.Contains(r, "invalid_api_key") || strings.Contains(r, "authentication"):
		return "upstream_auth_error"
	case strings.Contains(r, "403") || strings.Contains(r, "forbidden") || strings.Contains(r, "permission"):
		return "upstream_forbidden"
	case strings.Contains(r, "quota") || strings.Contains(r, "429") || strings.Contains(r, "rate"):
		return "upstream_quota_or_rate"
	case strings.Contains(r, "timeout") || strings.Contains(r, "504") || strings.Contains(r, "524"):
		return "upstream_timeout"
	case reason == "":
		return ""
	default:
		return "upstream_error"
	}
}

// Only a syntax check for wire tokens. Not sufficient for diagnostic storage.
func sanitizeErrCode(s string) string {
	if s == "" || len(s) > 64 {
		return ""
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return ""
		}
	}
	return s
}

// ingressProtocolKey / ingressProtocol：入站方言标记（排障闭环 0045）。anthropic/responses
// 入站包装层在调 HandleChatCompletions 前 c.Set；未标记 = 原生 OpenAI 端点。
const ingressProtocolKey = "laiai_ingress_protocol"

func ingressProtocol(c *gin.Context) string {
	if p := c.GetString(ingressProtocolKey); p != "" {
		return p
	}
	return "openai"
}

// healthPenalty：本次上游 HTTP 错误是否应扣渠道健康分（喂 observe(false)）。
// 只惩罚**渠道整体可靠性失败**：硬故障（DisableChannel）/ 429 限流 / 5xx。
// 渠道特有 4xx（403/404/409/422，B-1 换渠道那批）**不扣**——它们是单请求/单模型问题
// （模型映射漂移 404、客户端坏输入 422、单请求无权 403），扣了会让渠道对**其它完好模型**
// 的全局健康分被误压到 floor，跨模型误降权（对抗 review CONFIRMED，与"客户端类不计"本意一致）。
func healthPenalty(d upstreamDisposition, statusCode int) bool {
	return d.DisableChannel || statusCode == 429 || (statusCode >= 500 && statusCode < 600)
}

func toStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return jsonNumber(x)
	case json.Number:
		return x.String()
	default:
		return ""
	}
}

func jsonNumber(f float64) string {
	b, _ := json.Marshal(f)
	return string(b)
}
