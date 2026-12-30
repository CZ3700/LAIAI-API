package relay

import (
	"strings"
	"unicode"
)

// Context metadata is scoped to the physical model. Only configured encodings
// can contribute to a hard lower bound. Message framing, attachments, history
// and tools are left to the upstream. Never reject on a rough size estimate.
type contextWindow struct {
	Limit     int64  `json:"limit"`
	Tokenizer string `json:"tokenizer"`
}

type contextDemand struct {
	body      map[string]any
	output    int64
	suffix    int64
	cl100k    int64
	counted   bool
	oversized bool
	limited   bool
}

// Count at most one independent text field. Tokenizing concatenated fields
// would assume separators and a vendor's private message framing. Bound the
// CPU work too: adversarially long unbroken strings can be expensive to BPE.
func (d *contextDemand) textFloor() int64 {
	if d.counted {
		return d.cl100k
	}
	d.counted = true
	var longest string
	pick := func(v any) {
		if s, ok := v.(string); ok && len(s) > len(longest) && len(s) <= hybridTokenFastThreshold {
			longest = s
		}
	}
	parts := func(v any) {
		pick(v)
		items, _ := v.([]any)
		for _, item := range items {
			p, _ := item.(map[string]any)
			switch p["type"] {
			case "text", "input_text", "output_text":
				pick(p["text"])
			}
		}
	}
	for _, name := range []string{"messages", "input"} {
		pick(d.body[name])
		msgs, _ := d.body[name].([]any)
		for _, msg := range msgs {
			m, _ := msg.(map[string]any)
			parts(m["content"])
		}
	}
	if longest != "" {
		if enc := encoder(); enc != nil {
			d.cl100k = countText(enc, longest)
		}
	}
	return d.cl100k
}

// A client ceiling and what a particular adapter will actually send can
// diverge. Compute the latter from the same mapped model and defaults as
// the adapter. Never use a conservative billing estimate as a token limit.
func (d *contextDemand) effectiveOutput(ch *Channel, physical string) (int64, string) {
	if isAnthropicLikeChannel(ch, physical) {
		budget := d.suffix
		param := "reasoning_effort"
		if th, ok := d.body["thinking"].(map[string]any); ok {
			param = "thinking.budget_tokens"
			budget = 0
			if raw, exists := th["budget_tokens"]; exists {
				n, ok := raw.(float64)
				if !ok || n < 0 || n >= maxOutputTokensCeiling || n != float64(int64(n)) {
					return 0, param
				}
				budget = int64(n)
			}
		}
		if d.output > 0 {
			if budget >= d.output {
				return 0, param
			}
			return d.output, ""
		}
		if budget >= defaultMaxTokens {
			return min(int64(maxOutputTokensCeiling), budget+defaultMaxTokens), ""
		}
		return defaultMaxTokens, ""
	}
	if _, ok := adapterForChannel(ch).(bedrockAdapter); ok && d.output == 0 {
		return defaultMaxTokens, ""
	}
	return d.output, ""
}

func (d *contextDemand) fits(s *routeSnapshot, ch *Channel, physical string, output int64) bool {
	var w contextWindow
	if ch.compiled != nil {
		w = ch.compiled.contextWindows[physical]
	}
	if limit := s.catalog.windows[physical]; limit > 0 && (w.Limit <= 0 || limit < w.Limit) {
		w.Limit = limit
	}
	if w.Limit <= 0 {
		return true
	}
	d.limited = true
	if output > w.Limit || w.Tokenizer == "cl100k_base" && d.textFloor() > w.Limit-output {
		d.oversized = true
		return false
	}
	return true
}

func windowExceeded() *protocolProblem {
	return &protocolProblem{400, "context_length_exceeded", "", "requested tokens exceed the available context window"}
}

type cacheRequirements struct {
	control string
	prompt  string
}

func (e *protocolEnvelope) inspectCache(req map[string]any) *protocolProblem {
	if e.vendor != nil {
		req = e.vendor.input
	}
	for _, k := range []string{"cachedContent", "cached_content"} {
		if _, ok := req[k]; ok && (e.vendor == nil || e.vendor.family != "gemini" || k == "cached_content") {
			return invalidField(k)
		}
	}
	for _, k := range []string{"prompt_cache_key", "prompt_cache_retention"} {
		v, has := req[k]
		if !has {
			continue
		}
		s := stringValue(v)
		if e.vendor != nil || len(s) > 1024 || strings.TrimSpace(s) == "" || strings.IndexFunc(s, unicode.IsControl) >= 0 {
			return invalidField(k)
		}
		if e.operation == ModeChat {
			e.require(k, k)
		}
		if k == "prompt_cache_key" {
			e.sensitive = true
		}
		if e.cache.prompt == "" {
			e.cache.prompt = k
		}
	}
	if e.vendor != nil {
		if e.vendor.family == "gemini" {
			if issue := e.googleReferences(e.vendor); issue != nil {
				return issue
			}
		}
		if e.vendor.cache && e.vendor.family != "anthropic" {
			return invalidField("cache_control")
		}
		return nil
	}
	if _, present := req["cache_control"]; present {
		if e.operation != ModeChat {
			return invalidField("cache_control")
		}
		e.cache.control = "cache_control"
	}
	return nil
}

func (e *protocolEnvelope) attachmentMissing(ad adapter, model string) string {
	switch ad.(type) {
	case vertexAdapter:
		if vertexPublisher(model) != "google" {
			return ""
		}
	case geminiAdapter, bedrockAdapter:
	default:
		return ""
	}
	return e.limits.externalImage
}

func (e *protocolEnvelope) cacheMissing(ad adapter, level string) string {
	if e.cache.control != "" {
		if e.policy.DisableCacheMapping {
			return e.cache.control
		}
		if e.cache.prompt != "" {
			return e.cache.prompt
		}
		switch ad.(type) {
		case anthropicAdapter:
			if e.operation == ModeChat {
				return ""
			}
		}
		return e.cache.control
	}
	if e.cache.prompt != "" {
		if level == levelNative && e.operation != ModeChat {
			return ""
		}
		if _, ok := ad.(openaiAdapter); !ok || level != levelNative {
			return e.cache.prompt
		}
	}
	return ""
}
