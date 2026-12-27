package task

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"unicode/utf8"
)

// A second copy of a member (including an escaped spelling) must never
// override an earlier identity, status or product ID in a nested envelope.
// Keep arrays distinct from null and bound nesting as in the relay decoder.
func decodeTaskObject(raw []byte) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, errMissingModelContent
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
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
