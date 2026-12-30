package relay

import (
	"context"
	"encoding/json"
	"io"
	"maps"

	"github.com/gin-gonic/gin"
)

// Chat does not echo these controls. Keep the exact, validated values from
// the request, including strict=false, parallel=false and json.Number bounds.
type responseControls map[string]any

// Keep only values needed in response events. Streaming conversions must
// release large request histories as soon as upstream returns its headers.
func bridgeControls(req map[string]any) responseControls {
	c := responseControls{"parallel_tool_calls": true, "tool_choice": "auto", "tools": []any{}, "metadata": map[string]any{}}
	for key := range c {
		if v, ok := req[key]; ok {
			c[key] = v
		}
	}
	return c
}

func (c responseControls) apply(response map[string]any) map[string]any {
	if c == nil {
		c = bridgeControls(nil)
	}
	maps.Copy(response, c)
	return response
}

// Adapter output may arrive one line at a time. Accumulate one SSE event,
// retain the first downstream write error, and never write after cancellation.
type responseBridgeSink struct {
	ctx     context.Context
	origCtx context.Context
	client  gin.ResponseWriter
	err     error
}

func (s *responseBridgeSink) check() error {
	if s.err == nil {
		s.err = s.ctx.Err()
	}
	if s.err == nil && s.origCtx != nil {
		s.err = s.origCtx.Err()
	}
	return s.err
}
func (s *responseBridgeSink) Write(p []byte) (int, error) {
	if err := s.check(); err != nil {
		return 0, err
	}
	n, err := s.client.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	s.err = err
	return n, err
}
func (s *responseBridgeSink) Flush() {
	if s.check() == nil {
		s.client.Flush()
	}
}

type bridgeToolCall struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
type bridgeMessage struct {
	Role               string           `json:"role"`
	Content            string           `json:"content"`
	Refusal            string           `json:"refusal"`
	ReasoningContent   string           `json:"reasoning_content"`
	ToolCalls          []bridgeToolCall `json:"tool_calls"`
	LegacyFunctionCall json.RawMessage  `json:"function_call"`
	Audio              json.RawMessage  `json:"audio"`
}

func populated(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }
func (m *bridgeMessage) valid() bool {
	return (m.Role == "" || m.Role == "assistant") && !populated(m.LegacyFunctionCall) && !populated(m.Audio)
}

type bridgeChat struct {
	ID      string          `json:"id"`
	Created int64           `json:"created"`
	Model   string          `json:"model"`
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Index        int            `json:"index"`
		Message      *bridgeMessage `json:"message"`
		Delta        *bridgeMessage `json:"delta"`
		FinishReason string         `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		Input        *int64 `json:"prompt_tokens"`
		Output       *int64 `json:"completion_tokens"`
		Total        *int64 `json:"total_tokens"`
		InputDetails struct {
			Cached int64 `json:"cached_tokens"`
			Audio  int64 `json:"audio_tokens"`
		} `json:"prompt_tokens_details"`
		OutputDetails struct {
			Reasoning int64 `json:"reasoning_tokens"`
			Audio     int64 `json:"audio_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
}

func (c *bridgeChat) decode(raw []byte, stream bool) (usage, bool) {
	if json.Unmarshal(raw, c) != nil || populated(c.Error) || len(c.Choices) > 1 || len(c.Choices) == 0 && (!stream || c.Usage == nil) {
		return usage{}, false
	}
	if len(c.Choices) > 0 {
		ch := c.Choices[0]
		if ch.Index != 0 || stream && (ch.Message != nil || ch.Delta == nil && ch.FinishReason == "") ||
			!stream && (ch.Message == nil || ch.Delta != nil) || ch.Message != nil && !ch.Message.valid() || ch.Delta != nil && !ch.Delta.valid() {
			return usage{}, false
		}
		switch ch.FinishReason {
		case "", "stop", "tool_calls", "content_filter", "length":
		default:
			return usage{}, false
		}
	}
	x := c.Usage
	if x == nil {
		return usage{}, true
	}
	if x.Input == nil || x.Output == nil || *x.Input < 0 || *x.Output < 0 || *x.Input > 1<<40 || *x.Output > 1<<40 || x.Total != nil && *x.Total != *x.Input+*x.Output ||
		x.InputDetails.Cached < 0 || x.InputDetails.Cached > *x.Input || x.InputDetails.Audio < 0 || x.InputDetails.Audio > *x.Input ||
		x.OutputDetails.Reasoning < 0 || x.OutputDetails.Reasoning > *x.Output || x.OutputDetails.Audio < 0 || x.OutputDetails.Audio > *x.Output {
		return usage{}, false
	}
	u := usage{Present: true, PromptTokens: *x.Input, CompletionTokens: *x.Output}
	u.PromptTokensDetails.CachedTokens = x.InputDetails.Cached
	u.PromptTokensDetails.AudioTokens = x.InputDetails.Audio
	u.CompletionTokensDetails.ReasoningTokens = x.OutputDetails.Reasoning
	u.CompletionTokensDetails.AudioTokens = x.OutputDetails.Audio
	return u, true
}

func bridgeUsage(u usage) any {
	if !u.Present {
		return nil
	}
	result := responsesUsage(u.PromptTokens, u.CompletionTokens, u.PromptTokensDetails.CachedTokens, u.CompletionTokensDetails.ReasoningTokens)
	if u.PromptTokensDetails.AudioTokens > 0 {
		result["input_tokens_details"].(map[string]any)["audio_tokens"] = u.PromptTokensDetails.AudioTokens
	}
	if u.CompletionTokensDetails.AudioTokens > 0 {
		result["output_tokens_details"].(map[string]any)["audio_tokens"] = u.CompletionTokensDetails.AudioTokens
	}
	return result
}

func finishMatchesTools(reason string, count int) bool {
	switch reason {
	case "tool_calls":
		return count > 0
	case "stop":
		return count == 0
	default:
		return true // Legacy JSON without finish_reason or incomplete output.
	}
}
