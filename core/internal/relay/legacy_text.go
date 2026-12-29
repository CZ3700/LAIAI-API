package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const (
	ConverterToWenxin  = "openai_chat_to_wenxin_rpc"
	ConverterToZhipuV3 = "openai_chat_to_zhipu_v3"
	ConverterToPalm    = "openai_chat_to_palm_message"
)

// Only new advanced_custom bindings select these protocols. A provider
// name (in particular "baidu" or "zhipu") never implies an old dialect.
func LegacyTextConverter(c string) bool {
	return c == ConverterToWenxin || c == ConverterToZhipuV3 || c == ConverterToPalm
}

// The address guard still runs at creation and on dial. A plain HTTP
// listener is only useful for a separately authorized loopback fixture.
func ValidLegacyTextTarget(ch *Channel) bool {
	if ch == nil || !LegacyTextConverter(ch.Converter) || ch.Provider != ProviderAdvancedCustom ||
		ch.OwnerOrgID != 0 || ch.SelectedConfigID != 0 || ch.DefaultForwardRuleID != 0 || ch.Proxy != "" || ch.UpstreamPath != "" || ch.ModelSyncEnabled != 0 ||
		!ValidAppChatParameters(ch.ParamOverride) || !ValidAppChatParameters(ch.HeaderOverride) || usesExtension(ch) {
		return false
	}
	u, err := url.Parse(ch.BaseURL)
	if err != nil || u.User != nil || u.Hostname() == "" || strings.ContainsAny(ch.BaseURL, "?#%\\") ||
		(u.Path != "" && u.Path != "/") || u.Opaque != "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()
}

type legacyTextAdapter struct {
	converter string
	suppress  bool
}

// The destination path comes from the converter and an exact model name,
// never from a URL or path embedded in an alias.
func historicalChatPath(converter, model string, stream bool) string {
	switch converter {
	case ConverterToWenxin:
		var op string
		switch model {
		case "ERNIE-4.0", "ERNIE-Bot-4", "ERNIE-4.0-8K":
			op = "completions_pro"
		case "ERNIE-Bot", "ERNIE-3.5-8K":
			op = "completions"
		case "ERNIE-Bot-turbo", "ERNIE-Lite-8K-0922":
			op = "eb-instant"
		case "ERNIE-Speed", "ERNIE-Speed-8K":
			op = "ernie_speed"
		case "ERNIE-Bot-8K":
			op = "ernie_bot_8k"
		case "ERNIE-Lite-8K-0308":
			op = "ernie-lite-8k"
		case "ERNIE-3.5-8K-0205", "ERNIE-3.5-8K-1222", "ERNIE-3.5-4K-0205", "ERNIE-Speed-128K", "ERNIE-Tiny-8K":
			op = strings.ToLower(model)
		case "BLOOMZ-7B":
			op = "bloomz_7b1"
		default:
			return ""
		}
		return "/rpc/2.0/ai_custom/v1/wenxinworkshop/chat/" + op
	case ConverterToZhipuV3:
		switch model {
		case "chatglm_std", "chatglm_turbo", "chatglm_lite", "chatglm_pro":
			method := "invoke"
			if stream {
				method = "sse-invoke"
			}
			return "/api/paas/v3/model-api/" + model + "/" + method
		}
	case ConverterToPalm:
		if model == "PaLM-2" || model == "chat-bison-001" {
			return "/v1beta2/models/chat-bison-001:generateMessage"
		}
	}
	return ""
}

type legacyTextRequest struct {
	path     string
	body     map[string]any
	suppress bool
}

func projectLegacyText(converter, model string, req map[string]any) (legacyTextRequest, string) {
	stream, _ := req["stream"].(bool)
	p := legacyTextRequest{path: historicalChatPath(converter, model, stream), body: map[string]any{}}
	if p.path == "" {
		return p, "model"
	}
	for key, v := range req {
		switch key {
		case "model", "messages":
		case "n":
			if _, ok := chatIntegerInRange(v, 1, 1); !ok {
				return p, key
			}
		case "stream":
			if _, ok := v.(bool); !ok {
				return p, key
			}
		case "stream_options":
			cfg, _ := v.(map[string]any)
			include, ok := cfg["include_usage"].(bool)
			if !stream || !ok || len(cfg) != 1 || include && converter == ConverterToPalm {
				return p, key
			}
			p.suppress = !include
		case "temperature", "top_p":
			if !chatSampleInRange(v, 1) || chatSampleInRange(v, 0) && (key == "top_p" || converter != ConverterToPalm) {
				return p, key
			}
			if key == "top_p" && converter == ConverterToPalm {
				key = "topP"
			}
			p.body[key] = v
		default:
			return p, key
		}
	}
	turns, _ := req["messages"].([]any)
	if len(turns)%2 != 1 {
		return p, "messages"
	}
	history := make([]map[string]string, 0, len(turns))
	for i, turn := range turns {
		msg, _ := turn.(map[string]any)
		role, author := "user", "0"
		if i%2 == 1 {
			role, author = "assistant", "1"
		}
		text, ok := msg["content"].(string)
		if !ok || strings.TrimSpace(text) == "" || len(msg) != 2 || msg["role"] != role {
			return p, "messages"
		}
		if converter == ConverterToPalm {
			history = append(history, map[string]string{"author": author, "content": text})
		} else {
			history = append(history, map[string]string{"role": role, "content": text})
		}
	}
	switch converter {
	case ConverterToWenxin:
		p.body["messages"], p.body["stream"] = history, stream
	case ConverterToZhipuV3:
		p.body["prompt"], p.body["incremental"] = history, stream
	case ConverterToPalm:
		p.body["prompt"] = map[string]any{"messages": history}
	}
	return p, ""
}

func (a *legacyTextAdapter) buildRequest(ctx context.Context, ch *Channel, credential string, req map[string]any, stream bool) (*http.Request, error) {
	model := stringValue(req["model"])
	if !ValidLegacyTextTarget(ch) || ch.Converter != a.converter || ch.ModelForwardRuleID(model) != 0 || !ValidLegacyTextCredential(a.converter, credential) {
		return nil, unavailableFeature("operation")
	}
	p, missing := projectLegacyText(a.converter, model, req)
	if missing != "" {
		return nil, unavailableFeature(missing)
	}
	if requested, _ := req["stream"].(bool); requested != stream {
		return nil, unavailableFeature("stream")
	}
	raw, err := json.Marshal(p.body)
	if err != nil {
		return nil, unavailableFeature("messages")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(ch.BaseURL, "/")+p.path, bytes.NewReader(raw))
	if err != nil {
		return nil, unavailableFeature("operation")
	}
	r.Header.Set("Content-Type", "application/json")
	if stream && a.converter != ConverterToPalm {
		r.Header.Set("Accept", "text/event-stream")
	}
	a.suppress = p.suppress
	return r, nil
}
