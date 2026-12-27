package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/laiai/laiai-next/core/internal/forward"
)

// vendorIngress retains the original structured dialect until the winner
// is known. The canonical projection is for common governance and optional
// lossless conversion. It must never be used to reconstruct a signed block.
type vendorIngress struct {
	model                                string
	interactions                         bool
	managed                              bool
	family, version, beta, requireNative string
	input                                map[string]any
	estimated                            int64
	cache                                bool
	stream                               bool
}

// Validate controls on the vendor envelope, before projecting to Chat.
// Routing preferences must never escape in a retained native request.
// Schema property names and user payloads do not belong to this namespace.
func vendorControlsAllowed(in map[string]any, family string) bool {
	for k := range in {
		if strings.HasPrefix(k, "_") {
			return false
		}
		switch k {
		case "provider", "models", "prompt_cache_key", "prompt_cache_retention":
			return false
		case "cache_control":
			if family != "anthropic" {
				return false
			}
		}
	}
	return true
}

func (v *vendorIngress) prepare(c *gin.Context, raw []byte) ([]byte, func()) {
	var ok bool
	v.input, ok = strictObject(raw)
	if !ok || !vendorControlsAllowed(v.input, v.family) {
		protocolIngressError(c, 400, "invalid request")
		return nil, nil
	}
	v.estimated = EstimateTokens(len(raw))
	if v.family == "gemini" {
		return v.decodeGemini(c, raw)
	}
	return v.decodeMessages(c, raw)
}

func (v *vendorIngress) decision(ch *Channel, env *protocolEnvelope) protocolDecision {
	if channelAdapterFamily(ch) == v.family && ch.Converter == "" && ch.Provider != ProviderAdvancedCustom && !env.policy.DisableNative {
		return protocolDecision{level: levelNative}
	}
	if v.requireNative != "" || usesExtension(ch) {
		field := v.requireNative
		if field == "" {
			field = "operation"
		}
		return protocolDecision{level: levelUnsupported, missing: field}
	}
	// A lossless first translation is not sufficient: the selected
	// destination must also preserve the canonical Chat contract.
	if field := env.conversionMissing(adapterForChannel(ch), levelConverted); field != "" {
		return protocolDecision{level: levelUnsupported, missing: field}
	}
	return protocolDecision{level: levelConverted}
}

func (v *vendorIngress) build(ctx context.Context, ch *Channel, fwd *forward.ResolvedForward, credential string, req map[string]any, e *protocolEnvelope) (*http.Request, adapter, error) {
	mapped := stringValue(req["model"])
	if mapped == "" || fwd != nil && fwd.TargetType != "" && fwd.TargetType != v.family {
		return nil, nil, unavailableFeature("operation")
	}
	if v.family == "gemini" {
		if v.interactions && fwd != nil {
			return nil, nil, unavailableFeature("operation")
		}
		up, err := v.googleRequest(ctx, ch, credential, mapped, false)
		if err == nil {
			err = applyForwardRuleOverlay(ch.BaseURL, fwd, credential, up)
		}
		return up, &googleNativeAdapter{env: e}, err
	}
	ad := claudeMessagesAdapter{}
	up, err := v.messagesRequest(ctx, ch, credential, mapped, false)
	if err == nil {
		err = applyForwardRuleOverlay(ch.BaseURL, fwd, credential, up)
	}
	return up, ad, err
}

// Remove only the temporary bridge. trackWire has installed this same writer
// underneath it so errors, bytes and the commit boundary remain observable.
func (v *vendorIngress) selectNativeWriter(c *gin.Context, wire *wireWriter) {
	switch w := c.Writer.(type) {
	case *anthropicWriter:
		w.finalized = true
	case *geminiInboundWriter:
		w.finalized = true
	}
	c.Writer = wire
}

func (v *vendorIngress) nativeOnly(field string) {
	if v.requireNative == "" {
		v.requireNative = field
	}
}

// The strict decoder has already bounded depth and rejected duplicate keys.
func (v *vendorIngress) scanControls(x any) {
	switch item := x.(type) {
	case []any:
		for _, part := range item {
			v.scanControls(part)
		}
	case map[string]any:
		for k, value := range item {
			switch k {
			case "input_schema", "input":
				// Tool schemas and argument objects are application data.
				// A property called signature or cache_control is not a block control.
				continue
			case "cache_control":
				v.cache = true
				v.nativeOnly(k)
			case "signature", "thoughtSignature", "thought_signature", "is_error", "redacted_thinking":
				v.nativeOnly(k)
			case "type":
				if value == "redacted_thinking" || value == "document" || value == "thinking" {
					v.nativeOnly("content")
				}
			}
			v.scanControls(value)
		}
	}
}

// Only number tokens produced by the strict decoder are accepted here.
func vendorInteger(m map[string]any, name string, lower, upper int64) (int64, bool) {
	n, ok := m[name].(json.Number)
	if !ok {
		return 0, false
	}
	v, err := n.Int64()
	return v, err == nil && v >= lower && v <= upper
}
