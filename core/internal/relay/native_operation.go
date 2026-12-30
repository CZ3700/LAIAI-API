package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// Native operations are scoped to one tenant and one materialized upstream.
// A grant cannot change the URL, authorize another protocol, or choose a key.
type operationGrant struct {
	Enabled   bool    `json:"enabled"`
	OrgID     uint64  `json:"org_id"`
	ConfigID  *uint64 `json:"config_id"`
	Provider  string  `json:"provider"`
	Model     string  `json:"model"`
	Operation string  `json:"operation"`
	Version   string  `json:"version"`
	Stream    bool    `json:"stream"`
}

type nativeOperation struct {
	name, path, model, protocol string
	body                        []byte
	stream, perCall             bool
	inputs, choices             int
	estimated, output           int64
}

func strictObject(b []byte) (map[string]any, bool) {
	if !utf8.Valid(b) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	val, ok := strictJSONValue(dec, 0)
	obj, isObject := val.(map[string]any)
	return obj, ok && isObject && dec.Decode(new(any)) == io.EOF
}

func nonblank(v any) bool { s, ok := v.(string); return ok && strings.TrimSpace(s) != "" }

func validTokenIDs(v []any) bool {
	if len(v) == 0 {
		return false
	}
	for _, el := range v {
		n, ok := el.(json.Number)
		if !ok {
			return false
		}
		id, err := n.Int64()
		if err != nil || id < 0 || id > 1<<31-1 {
			return false
		}
	}
	return true
}

// One vector of token IDs is one input. Moderation's typed image/text
// parts together form a single example, unlike a batch of strings.
func operationInputs(v any, moderation bool) int {
	if _, ok := v.(string); ok {
		return 1
	}
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return 0
	}
	if !moderation && validTokenIDs(arr) {
		return 1
	}
	switch arr[0].(type) {
	case string:
		for _, el := range arr {
			if _, ok := el.(string); !ok {
				return 0
			}
		}
	case []any:
		if moderation {
			return 0
		}
		for _, el := range arr {
			ids, _ := el.([]any)
			if !validTokenIDs(ids) {
				return 0
			}
		}
	case map[string]any:
		if !moderation {
			return 0
		}
		for _, el := range arr {
			part, _ := el.(map[string]any)
			switch part["type"] {
			case "text":
				if !nonblank(part["text"]) {
					return 0
				}
			case "image_url":
				image, _ := part["image_url"].(map[string]any)
				ref, _ := image["url"].(string)
				if !validMediaURL(ref) && !strings.HasPrefix(ref, "data:image/") {
					return 0
				}
			default:
				return 0
			}
		}
		return 1
	default:
		return 0
	}
	return len(arr)
}

func optionalBound(obj map[string]any, name string, def, lo, hi int64) (int64, bool) {
	if _, ok := obj[name]; !ok {
		return def, true
	}
	return intBound(obj, name, lo, hi)
}

func parseNativeOperation(path string, b []byte) (*nativeOperation, bool) {
	raw, ok := strictObject(b)
	if !ok {
		return nil, false
	}
	op := &nativeOperation{body: b, protocol: "openai", path: strings.TrimPrefix(path, "/v1"), inputs: 1, choices: 1, estimated: max(1, int64(len(b)+3)/4)}
	op.model, _ = raw["model"].(string)
	if val, given := raw["stream"]; given {
		op.stream, ok = val.(bool)
		if !ok || op.stream && path != "/v1/completions" {
			return nil, false
		}
	}
	switch path {
	case "/v1/completions":
		op.name = "completion"
		op.inputs = operationInputs(raw["prompt"], false)
		n, ok := optionalBound(raw, "n", 1, 1, maxCompletionChoices)
		if !ok || op.inputs < 1 || int64(op.inputs)*n > maxChoiceCount {
			return nil, false
		}
		best, ok := optionalBound(raw, "best_of", n, n, maxCompletionChoices)
		if !ok || op.stream && best != n || int64(op.inputs)*best > maxChoiceCount {
			return nil, false
		}
		out, ok := optionalBound(raw, "max_tokens", 16, 0, maxOutputTokensCeiling)
		if !ok {
			return nil, false
		}
		op.choices = op.inputs * int(n)
		op.output = out * best * int64(op.inputs)
	case "/v1/edits":
		op.name = "edit"
		n, valid := optionalBound(raw, "n", 1, 1, maxCompletionChoices)
		if !valid || !nonblank(raw["instruction"]) {
			return nil, false
		}
		op.choices = int(n)
		op.output = max(16, op.estimated) * n
	case "/v1/moderations":
		op.name = "moderation"
		if _, given := raw["model"]; !given {
			op.model = "omni-moderation-latest"
			raw["model"] = op.model
			op.body, _ = json.Marshal(raw)
		}
		op.inputs = operationInputs(raw["input"], true)
		if op.inputs == 0 {
			return nil, false
		}
	case "/v1/alpha/search":
		op.name, op.perCall = "alpha_search", true
		if raw["commands"] == nil && raw["input"] == nil {
			return nil, false
		}
	case "/v1/tools/search", "/v1/tools/fetch":
		op.name = strings.TrimPrefix(path, "/v1/tools/")
		op.perCall, op.protocol, op.model = true, "deepseek", "deepseek-"+op.name
		delete(raw, "model")
		op.body, _ = json.Marshal(raw)
		if op.name == "fetch" {
			ref, _ := raw["url"].(string)
			if !validMediaURL(ref) || len(ref) > 8192 {
				return nil, false
			}
		} else if !validSearchInput(raw) {
			return nil, false
		}
	default:
		return nil, false
	}
	if !nonblank(op.model) || strings.TrimSpace(op.model) != op.model || len(op.model) > 255 {
		return nil, false
	}
	return op, true
}

func validSearchInput(v map[string]any) bool {
	if _, ok := optionalBound(v, "count", 10, 1, 50); !ok {
		return false
	}
	query, _ := v["query"].(string)
	if utf8.RuneCountInString(query) > 10000 {
		return false
	}
	switch v["type"] {
	case nil, "text", "text_to_image":
		return nonblank(query) && v["image"] == nil
	case "image_to_image":
		image, _ := v["image"].(map[string]any)
		ref, _ := image["url"].(string)
		return validMediaURL(ref) && image["base64"] == nil || image["url"] == nil && nonblank(image["base64"])
	}
	return false
}

func (op *nativeOperation) allowed(ch *Channel, org uint64, mapped string) bool {
	if org == 0 || ch == nil || mapped == "" || ch.Provider == ProviderAdvancedCustom {
		return false
	}
	if op.protocol == "deepseek" {
		if mapped != op.model || ch.Provider != "deepseek" && ch.Provider != "oneapi" {
			return false
		}
	} else if ch.Provider != "openai" && ch.Provider != "oneapi" && ch.Provider != "vllm" && ch.Provider != "openrouter" {
		return false
	}
	var meta struct {
		Operations []operationGrant `json:"relay_operations"`
	}
	if json.Unmarshal([]byte(ch.ConfigJSON), &meta) != nil {
		return false
	}
	found := false
	for _, g := range meta.Operations {
		if g.Operation != op.name || g.OrgID != org || g.Model != mapped || g.Provider != ch.Provider || g.ConfigID == nil || *g.ConfigID != ch.SelectedConfigID {
			continue
		}
		if found || !g.Enabled || g.Version != "v1" || op.stream && !g.Stream {
			return false
		}
		found = true
	}
	return found
}

func (op *nativeOperation) build(ctx context.Context, ch *Channel, credential, mapped string) (*http.Request, error) {
	data := op.body
	if op.protocol != "deepseek" {
		data, _ = mappedBodyWithName(data, op.model, mapped)
	}
	upstream := strings.TrimRight(ch.BaseURL, "/") + op.path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstream, bytes.NewReader(data))
	if err != nil || req.URL.Host == "" || req.URL.RawQuery != "" || req.URL.Fragment != "" || req.URL.User != nil {
		return nil, errors.New("invalid operation endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Content-Type", "application/json")
	if op.stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	applyHeaderOverride(req, ch.HeaderOverride, credential)
	return req, nil
}

// Only platform credentials are accepted. In particular a fetch URL is
// data in a provider request and is never resolved or fetched locally.
func (r *Relay) HandleNativeOperation(c *gin.Context) {
	ctx := c.Request.Context()
	key, err := r.VerifyAPIKey(ctx, ExtractAPIKey(c))
	if err != nil || key == nil {
		relayErr(c, 401, "invalid api key")
		return
	}
	entry := r.authenticatedLog(c, key, "native", "openai", false, r.Now())
	defer entry.rejected()
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBodySize+1))
	if len(body) > maxRequestBodySize {
		relayErr(c, 413, "body too large")
		return
	}
	op, ok := parseNativeOperation(c.FullPath(), body)
	if err != nil || !ok {
		relayErr(c, 400, "invalid operation request")
		return
	}
	entry.inv.Modality, entry.inv.Protocol, entry.inv.Model, entry.inv.IsStream = op.name, op.protocol, op.model, op.stream
	if code, msg, ok := r.gateRelayKey(ctx, key, c.ClientIP(), op.model); !ok {
		relayErr(c, code, msg)
		return
	}
	if !r.modelAdmission(c, key, op.model) {
		return
	}
	if !classifyGeneration(c, generationClass(op.stream, op.output)) {
		return
	}
	view := r.pinMode(c, key, nil, modeDemand{model: op.model, operation: op})
	if view == nil {
		return
	}
	r.serveNativeOperation(c, key, op, entry, view)
}
