package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

// A second copy of a member (including an escaped spelling) must never
// override an earlier identity, status or product ID in a nested envelope.
// Keep arrays distinct from null and bound nesting as in the relay decoder.
func decodeTaskObject(raw []byte) (map[string]any, error) {
	return decodeTaskMap(raw, false)
}

// Keep numeric tokens intact when the native body is reused for both the
// submission fingerprint and upstream JSON. Typed receipts still expect float64.
func decodeTaskMap(raw []byte, exact bool) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, errMissingModelContent
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if exact {
		dec.UseNumber()
	}
	value, ok := decodeTaskValue(dec, 0, nil)
	body, object := value.(map[string]any)
	if !ok || !object {
		return nil, errMissingModelContent
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errMissingModelContent
	}
	return body, nil
}

// jsonFloat accepts JSON numbers only. Numeric strings are a separate
// protocol feature and must not silently become valid billing parameters.
func jsonFloat(v any) (float64, bool) {
	if n, ok := v.(json.Number); ok {
		f, err := n.Float64()
		return f, err == nil
	}
	f, ok := v.(float64)
	return f, ok
}

func jsonNumberIn(v any, allowed ...float64) bool {
	f, ok := jsonFloat(v)
	return ok && slices.Contains(allowed, f)
}

func decodeTaskValue(dec *json.Decoder, depth int, remaining *int) (any, bool) {
	if depth > 64 {
		return nil, false
	}
	if remaining != nil {
		if *remaining == 0 {
			return nil, false
		}
		*remaining -= 1
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	if n, ok := tok.(json.Number); ok {
		// Retain the existing rejection of numeric overflow on untyped input.
		f, err := n.Float64()
		if err != nil {
			return nil, false
		}
		// Legacy adapters see float64 for ordinary integer controls.
		// Only use it if JSON will encode exactly the same digits.
		if f > -(1<<53) && f < 1<<53 && n != "-0" && !strings.ContainsAny(n.String(), ".eE") {
			return f, true
		}
		return n, true
	}
	switch tok {
	case json.Delim('{'):
		fields := make(map[string]any)
		for dec.More() {
			name, err := dec.Token()
			key, ok := name.(string)
			if err != nil || !ok {
				return nil, false
			}
			if _, exists := fields[key]; exists {
				return nil, false
			}
			value, ok := decodeTaskValue(dec, depth+1, remaining)
			if !ok {
				return nil, false
			}
			fields[key] = value
		}
		end, err := dec.Token()
		return fields, err == nil && end == json.Delim('}')
	case json.Delim('['):
		items := make([]any, 0)
		for dec.More() {
			value, ok := decodeTaskValue(dec, depth+1, remaining)
			if !ok {
				return nil, false
			}
			items = append(items, value)
		}
		end, err := dec.Token()
		return items, err == nil && end == json.Delim(']')
	default:
		return tok, true
	}
}

// Native task adapters parse the original bytes so integer identities and
// usage remain exact. Reject ambiguous 2xx JSON before typed unmarshalling.
// Error responses retain their provider-specific status and body handling.
func readTaskReceipt(resp *http.Response, limit int64) ([]byte, map[string]any, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, limit))
		return raw, nil, err
	}
	return readBoundedTaskObject(resp.Body, limit)
}

func readBoundedTaskObject(body io.Reader, limit int64) ([]byte, map[string]any, error) {
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(raw)) > limit {
		return nil, nil, errRemoteConflict
	}
	obj, err := decodeTaskObject(raw)
	if err != nil {
		return nil, nil, errRemoteConflict
	}
	return raw, obj, nil
}

// For dialects with id/task_id aliases, check every reported identity before
// the adapter selects one. A missing submit ID remains an unknown acceptance.
func readCreateReceipt(resp *http.Response) ([]byte, error) {
	raw, obj, err := readTaskReceipt(resp, 1<<20)
	if err == errRemoteConflict {
		return nil, ErrMissingUpstreamTaskID
	}
	if err != nil {
		return nil, err
	}
	if _, ok := receiptTaskID(obj, ""); !ok {
		return nil, ErrMissingUpstreamTaskID
	}
	return raw, nil
}

func readQueryReceipt(resp *http.Response, remote string) ([]byte, error) {
	raw, obj, err := readTaskReceipt(resp, 1<<20)
	if err != nil {
		return nil, err
	}
	// Polls use the previously bound task ID. Some providers explicitly
	// return an empty string for an omitted query identity.
	if id, ok := checkReceiptID(obj, "", true); !ok || remote != "" && id != "" && !upstreamTaskIDMatches(remote, id) {
		return nil, errRemoteConflict
	}
	return raw, nil
}

// An ambiguous creation must never be refunded or sent again because of
// a contradictory header. Treat duplicate and unrecognized values as
// unresolved, even if one of them would otherwise be a definitive answer.
var errReceiptConflict = errors.New("task: inconsistent creation receipt")

func consistentCreateHeader(resp *http.Response, err error) bool {
	values := resp.Header.Values("X-Task-Accepted")
	if len(values) == 0 {
		return true
	}
	if len(values) != 1 {
		return false
	}
	switch values[0] {
	case "true":
		return err == nil
	case "false":
		return err != nil
	default:
		return false
	}
}

// A successful HTTP response with a negative header is never a failover
// instruction. A provider may return a typed refusal within such an envelope,
// but ambiguous IDs and statuses must then remain pending.
func retryDeclined(resp *http.Response, err error) bool {
	if _, rejected := errors.AsType[*UpstreamRejectedError](err); rejected || err == nil {
		return false
	}
	return resp.StatusCode >= 400 && explicitlyDeclined(resp) && !errors.Is(err, errReceiptConflict) &&
		!errors.Is(err, ErrMissingUpstreamTaskID) && !errors.Is(err, errRemoteConflict)
}

// Some adapters intentionally ignore 4xx bodies. Before allowing rejection
// or replay check a bounded, duplicate-free copy for actual task evidence.
// Do not confuse a provider's request tracing ID with a task identifier.
func checkDeclineBody(resp *http.Response, ad Adaptor) (*http.Response, error) {
	if resp.StatusCode < 400 || resp.StatusCode != 400 && resp.StatusCode != 422 && !explicitlyDeclined(resp) {
		return resp, nil
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return nil, errReceiptConflict
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		obj, err := decodeTaskObject(raw)
		if err != nil || declineHasTask(obj, ad) {
			return nil, errReceiptConflict
		}
	}
	out := *resp
	out.Body = io.NopCloser(bytes.NewReader(raw))
	return &out, nil
}

func declineHasTask(obj map[string]any, ad Adaptor) bool {
	if id, ok := checkReceiptID(obj, "", true); !ok || id != "" {
		return true
	}
	if _, xai := ad.(xaiVideoTask); xai && obj["request_id"] != nil {
		return true
	}
	if name, _ := obj["name"].(string); strings.HasPrefix(name, "operations/") || strings.Contains(name, "/operations/") {
		return true
	}
	if obj["accepted"] == true {
		return true
	}
	for _, path := range []string{"", "task", "output", "data", "properties"} {
		fields := obj
		if path != "" {
			fields, _ = obj[path].(map[string]any)
		}
		for _, key := range []string{"status", "task_status", "state"} {
			s, _ := fields[key].(string)
			switch strings.ToUpper(strings.TrimSpace(s)) {
			case "SUCCESS", "SUCCEEDED", "COMPLETE", "COMPLETED", "ACCEPTED", "SUBMITTED", "RUNNING", "PENDING", "QUEUED", "IN_PROGRESS", "PROCESSING", "NOT_START":
				return true
			}
		}
	}
	return false
}
