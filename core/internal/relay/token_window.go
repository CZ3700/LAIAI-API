package relay

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/laiai/laiai-next/core/internal/admission"
	"github.com/laiai/laiai-next/core/internal/identity"
)

// The estimate-only mode preserves existing limits. Strict TPM needs a bound
// that survived the adapter, request remapping and parameter overrides. It
// fails closed for unbounded tools, opaque media and unsupported dialects.
type tokenWindow struct {
	key       *identity.APIKey
	model     string
	estimate  int64
	receipt   *admission.Receipt
	uncertain bool
}

func (r *Relay) prepareTokens(ctx context.Context, t *tokenWindow, ch *Channel, req *http.Request) int {
	if t == nil {
		return 0
	}
	enabled, _, limit := r.modelRatePolicy()
	if limit < 0 {
		return http.StatusServiceUnavailable
	}
	if t.key.TPMLimit <= 0 && (!enabled || limit == 0) {
		return 0
	}
	units := t.estimate
	if r.windows.Policy.StrictTPM {
		n, ok := boundedTokens(ch, req)
		if !ok {
			return http.StatusBadRequest
		}
		units = n
	}
	rec, code := r.reserveTokens(ctx, newRequestID(), t.key, t.model, units)
	if code == 0 {
		t.receipt = rec
	}
	return code
}
func (r *Relay) settleTokens(ctx context.Context, t *tokenWindow, actual int64, known bool) {
	if t == nil || t.receipt == nil {
		return
	}
	if err := t.receipt.Settle(ctx, actual, known); err != nil {
		r.Log.Warn("token reconciliation uncertain", "window", t.receipt.Window)
	}
	t.uncertain = false
	t.receipt = nil
}

func boundedTokens(ch *Channel, req *http.Request) (int64, bool) {
	if req.GetBody == nil || req.ContentLength <= 0 || req.ContentLength > maxRequestBodySize {
		return 0, false
	}
	body, err := req.GetBody()
	if err != nil {
		return 0, false
	}
	defer body.Close()
	dec := json.NewDecoder(io.LimitReader(body, req.ContentLength+1))
	dec.UseNumber()
	value, valid := strictJSONValue(dec, 0)
	obj, object := value.(map[string]any)
	if !valid || !object || dec.Decode(new(any)) != io.EOF {
		return 0, false
	}
	if ch != nil && LegacyTextConverter(ch.Converter) {
		// No enforceable completion cap on these protocols.
		return 0, false
	}
	if ch != nil && ch.Provider == ProviderSparkWS {
		return boundedSparkTokens(ch, req, obj)
	}
	// Explicitly support only dialects whose external upper bound we know.
	path := strings.ToLower(req.URL.Path)
	// For legacy completions, each batched prompt fans out separately.
	// Exclude prompt references on all other endpoints as before.
	inputs := int64(1)
	legacy := strings.HasSuffix(path, "/completions") && !strings.HasSuffix(path, "/chat/completions")
	if legacy {
		inputs = int64(operationInputs(obj["prompt"], false))
		if inputs < 1 || inputs > maxChoiceCount {
			return 0, false
		}
		delete(obj, "prompt")
	}
	if !tokenTextOnly(obj, 0) {
		return 0, false
	}
	cfg := obj
	field := "max_tokens"
	var extra int64
	switch {
	case strings.HasSuffix(path, "/embeddings"), strings.HasSuffix(path, "/rerank"), strings.HasSuffix(path, "/reranks"):
		if ch == nil || ch.Provider == "advanced_custom" {
			return 0, false
		}
		return req.ContentLength + 32, true
	case legacy:
		if _, ok := obj["max_tokens"]; !ok {
			return 0, false
		}
	case strings.HasSuffix(path, "/chat/completions"):
		if _, ok := obj["max_completion_tokens"]; ok {
			if _, ambiguous := obj["max_tokens"]; ambiguous {
				return 0, false
			}
			field = "max_completion_tokens"
		}
	case strings.HasSuffix(path, "/responses"):
		field = "max_output_tokens"
	case strings.HasSuffix(path, "/messages"):
		// Anthropic thinking is included in max_tokens.
	case strings.HasSuffix(path, ":generatecontent") || strings.HasSuffix(path, ":streamgeneratecontent"):
		cfg, _ = obj["generationConfig"].(map[string]any)
		field = "maxOutputTokens"
		thinking, _ := cfg["thinkingConfig"].(map[string]any)
		var valid bool
		extra, valid = intBound(thinking, "thinkingBudget", 0, maxOutputTokensCeiling)
		if !valid {
			return 0, false
		}
	default:
		return 0, false
	}
	if ch == nil || ch.Provider == "advanced_custom" {
		return 0, false
	}
	maxOut, ok := intBound(cfg, field, 1, maxOutputTokensCeiling)
	if !ok {
		return 0, false
	}
	n := int64(1)
	for _, k := range []string{"n", "best_of", "candidateCount"} {
		if _, present := cfg[k]; !present {
			continue
		}
		m, valid := intBound(cfg, k, 1, maxCompletionChoices)
		if !valid {
			return 0, false
		}
		n = max(n, m)
	}
	// Conservative byte bound for text plus message framing. Never treat a
	// provider reference, media attachment or hosted tool as a short string.
	return req.ContentLength + (32+(maxOut+extra)*n)*inputs, true
}

func intBound(obj map[string]any, key string, lo, hi int64) (int64, bool) {
	number, ok := obj[key].(json.Number)
	if !ok {
		return 0, false
	}
	n, err := number.Int64()
	return n, err == nil && n >= lo && n <= hi
}
func tokenTextOnly(v any, depth int) bool {
	if depth > 64 {
		return false
	}
	switch x := v.(type) {
	case []any:
		for _, el := range x {
			if !tokenTextOnly(el, depth+1) {
				return false
			}
		}
	case map[string]any:
		for name, el := range x {
			switch name {
			case "image_url", "file_id", "file_url", "input_audio", "inlineData", "fileData", "previous_response_id", "conversation", "prompt", "cachedContent", "container", "audio", "modalities", "computer_use_preview":
				return false
			case "type":
				if s, _ := el.(string); strings.Contains(s, "image") || strings.Contains(s, "file") || strings.Contains(s, "search") || strings.Contains(s, "computer") || strings.Contains(s, "audio") || s == "mcp" || s == "code_interpreter" {
					return false
				}
			}
			if !tokenTextOnly(el, depth+1) {
				return false
			}
		}
	}
	return true
}

// Duplicate parameters can be read differently by the gateway and provider.
// Use the token stream to reject them before interpreting an outbound cap.
func strictJSONValue(d *json.Decoder, depth int) (any, bool) {
	if depth > 64 {
		return nil, false
	}
	tok, err := d.Token()
	if err != nil {
		return nil, false
	}
	delim, container := tok.(json.Delim)
	if !container {
		return tok, true
	}
	switch delim {
	case '{':
		m := make(map[string]any)
		for d.More() {
			name, e := d.Token()
			k, ok := name.(string)
			if e != nil || !ok {
				return nil, false
			}
			if _, dup := m[k]; dup {
				return nil, false
			}
			value, ok := strictJSONValue(d, depth+1)
			if !ok {
				return nil, false
			}
			m[k] = value
		}
		end, err := d.Token()
		return m, err == nil && end == json.Delim('}')
	case '[':
		// Preserve [] separately from null during protocol round trips.
		a := make([]any, 0)
		for d.More() {
			value, ok := strictJSONValue(d, depth+1)
			if !ok {
				return nil, false
			}
			a = append(a, value)
		}
		end, err := d.Token()
		return a, err == nil && end == json.Delim(']')
	}
	return nil, false
}
