package server

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// Decode a single UTF-8 object. A normal map unmarshal silently overwrites
// duplicate keys, and float64 rounds the search fixture's future_field.
func hostObject(raw []byte) (wireMap, bool) {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	v, ok := hostValue(decoder)
	obj, isObject := v.(wireMap)
	return obj, ok && isObject
}

// json.Valid has checked delimiters and key types. Keep duplicate detection
// recursive, including objects nested inside arrays.
func hostValue(d *json.Decoder) (any, bool) {
	token, err := d.Token()
	switch token {
	case json.Delim('{'):
		obj := wireMap{}
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if _, exists := obj[name]; err != nil || !ok || exists {
				return nil, false
			}
			value, ok := hostValue(d)
			if !ok {
				return nil, false
			}
			obj[name] = value
		}
		_, err = d.Token()
		return obj, err == nil
	case json.Delim('['):
		items := []any{}
		for d.More() {
			item, ok := hostValue(d)
			if !ok {
				return nil, false
			}
			items = append(items, item)
		}
		_, err = d.Token()
		return items, err == nil
	default:
		return token, err == nil
	}
}

func hostError(raw []byte) bool {
	doc, ok := hostObject(raw)
	if !ok {
		return false
	}
	for key := range doc {
		switch key {
		case "error", "status", "request_id":
		case "type":
			if doc[key] != "error" {
				return false
			}
		default:
			return false
		}
	}
	detail, _ := doc["error"].(wireMap)
	message, _ := detail["message"].(string)
	return strings.TrimSpace(message) != ""
}

func hostJSONEqual(raw []byte, expected string) bool {
	got, ok := hostObject(raw)
	want, valid := hostObject([]byte(expected))
	return ok && valid && reflect.DeepEqual(got, want)
}

func (tc hostJSONCase) matches(raw []byte) bool {
	return hostJSONEqual(raw, tc.response)
}

func (tc hostNativeCase) matches(raw []byte) bool {
	switch tc.action {
	case "streamGenerateContent":
		return hostFramesMatch(string(raw), tc.response)
	case "responses", "retrieve":
		// The provider's deployment name is private, including on retrieval.
		return hostJSONEqual(raw, strings.Replace(tc.response, "private-model", "test-model", 1))
	case "countTokens":
		return hostJSONEqual(raw, `{"totalTokens":197}`)
	default:
		return hostJSONEqual(raw, tc.response)
	}
}

// These fixtures send a single data line per event. Require a complete
// frame separator, every expected event in order, and EOF after the last.
func hostFramesMatch(wire string, expected ...string) bool {
	wire = strings.ReplaceAll(wire, "\r\n", "\n")
	for _, want := range expected {
		frame, rest, ended := strings.Cut(wire, "\n\n")
		data, found := strings.CutPrefix(frame, "data:")
		if !ended || !found || strings.ContainsAny(data, "\r\n") {
			return false
		}
		data = strings.TrimPrefix(data, " ")
		if want == "[DONE]" {
			if data != want {
				return false
			}
		} else if !hostJSONEqual([]byte(data), want) {
			return false
		}
		wire = rest
	}
	return wire == ""
}

func hostCompletionStreamOK(wire string, truncated bool) bool {
	terminal := "[DONE]"
	if truncated {
		terminal = `{"error":{"type":"upstream_error","message":"upstream stream ended abnormally"}}`
	}
	return hostFramesMatch(wire, legacyResult, terminal)
}

// Exercise the same downstream predicates as the live assertions. A marker
// can survive losing its parent, sibling results, ordering, or precision.
func TestE05JSONContracts(t *testing.T) {
	for _, tc := range standardJSONCases() {
		t.Run(tc.ref, func(t *testing.T) {
			if !tc.matches([]byte(tc.response)) {
				t.Fatal("valid fixture rejected")
			}
			var wrong string
			switch tc.ref {
			case "/v1/completions":
				wrong = `{"text":"hello"}`
			case "/v1/edits":
				wrong = `{"choices":[{"index":1,"text":"edited"}]}`
			case "/v1/moderations":
				wrong = `{"results":[{"flagged":true}]}`
			case "/v1/alpha/search":
				wrong = `{"results":[],"future_field":9007199254740993}`
			case "/v1/tools/search", "/v1/tools/fetch":
				wrong = `{"source":"https://source.invalid/z"}`
			case "/v1/embeddings", "/v1/engines/:model/embeddings":
				wrong = strings.Replace(tc.response, `"index":0`, `"index":1`, 1)
			case "/v1/rerank":
				wrong = `{"metadata":{"relevance_score":0.7}}`
			case "/v1/chat/completions":
				wrong = strings.Replace(tc.response, "assistant", "user", 1)
			default:
				t.Fatal("missing adversarial fixture")
			}
			if tc.matches([]byte(wrong)) {
				t.Fatal("accepted a misplaced or incomplete result")
			}
		})
	}
}

func TestE05InventoryIntegrity(t *testing.T) {
	for _, tc := range standardJSONCases() {
		switch tc.ref {
		case "/v1/moderations":
			doc, ok := hostObject([]byte(modResult))
			results, _ := doc["results"].([]any)
			if !ok || len(results) != 2 {
				t.Fatal("invalid moderation fixture")
			}
			results[0], results[1] = results[1], results[0]
			reversed, err := json.Marshal(doc)
			if err != nil || tc.matches(reversed) {
				t.Error("moderation result order is not enforced")
			}
		case "/v1/tools/search":
			for _, wrong := range []string{
				strings.Replace(toolSearch, "9007199254740993", "9007199254740992", 1),
				strings.Replace(toolSearch, `"title":`, `"title":"decoy","title":`, 1),
				strings.Replace(toolSearch, `"rerank_score":1.25`, `"rerank_score":"1.25"`, 1),
				toolSearch + "{}",
			} {
				if tc.matches([]byte(wrong)) {
					t.Error("accepted rounded, duplicated, mistyped or trailing data")
				}
			}
		case "/v1/completions":
			reordered := `{"usage":{"completion_tokens":1,"prompt_tokens":2},"choices":[{"logprobs":null,"finish_reason":"stop","index":0,"text": "hello"}],"model":"test-model","object":"text_completion","id":"cmpl-one"}`
			if !tc.matches([]byte(reordered)) {
				t.Error("JSON formatting changed the result")
			}
		}
	}
}

func TestE05NativeContracts(t *testing.T) {
	for _, tc := range hostNativeCases("gateway") {
		t.Run(tc.path, func(t *testing.T) {
			valid := strings.Replace(tc.response, "private-model", "test-model", 1)
			var wrong string
			switch tc.action {
			case "messages":
				wrong = `{"content":[{"text":"answer"}]}`
			case "responses", "retrieve":
				wrong = strings.Replace(valid, "completed", "failed", 1)
			case "compact":
				wrong = strings.Replace(valid, "before", "after", 1)
			case "generateContent":
				wrong = strings.Replace(valid, "STOP", "MAX_TOKENS", 1)
			case "countTokens":
				valid = `{"totalTokens":197}`
				wrong = `{"metadata":{"totalTokens":197}}`
			case "streamGenerateContent":
				wrong = "data: " + valid + "\n"
				valid = "data: " + valid + "\n\n"
				if tc.matches([]byte(tc.response)) || tc.matches([]byte(valid+valid)) || tc.matches([]byte(valid+"data: [DONE]\n\n")) {
					t.Error("accepted raw JSON, repeated Gemini terminal, or foreign sentinel")
				}
			default:
				t.Fatal("missing adversarial fixture")
			}
			if !tc.matches([]byte(valid)) || tc.matches([]byte(wrong)) {
				t.Error("missing downstream shape or terminal state check")
			}
		})
	}
}

func TestE05CompletionStreamContract(t *testing.T) {
	const result = "data: " + legacyResult + "\n\n"
	const done = "data: [DONE]\n\n"
	const failed = "data: " + `{"error":{"type":"upstream_error","message":"upstream stream ended abnormally"}}` + "\n\n"
	if !hostCompletionStreamOK(result+done, false) || !hostCompletionStreamOK(strings.ReplaceAll(result+done, "\n", "\r\n"), false) ||
		!hostCompletionStreamOK(result+failed, true) {
		t.Fatal("valid completion or truncated fixture rejected")
	}
	for _, wire := range []string{
		result + strings.TrimSuffix(done, "\n"), done + result, result + done + result,
		strings.TrimSuffix(result, "\n") + done, result + "data: \"[DONE]\"\n\n",
		"data: " + `{"text":"hello"}` + "\n\n" + done, result + failed + done,
	} {
		if hostCompletionStreamOK(wire, false) {
			t.Error("accepted an incomplete, unordered or unexpected completion frame")
		}
	}
	if hostCompletionStreamOK(result+"data: {\"message\":\"error\"}\n\n", true) ||
		hostCompletionStreamOK(failed+result, true) {
		t.Error("accepted an invalid or non-terminal stream error")
	}
}

func TestE05SocketContracts(t *testing.T) {
	for _, tc := range []hostSocket{
		{action: "responses.ws", event: "response.completed"},
		{action: "realtime", event: "response.done"},
	} {
		empty := wireMap{"type": tc.event, "response": wireMap{"id": "resp_a", "status": "completed", "usage": wireMap{}}}
		if tc.matches(empty) {
			t.Errorf("%s accepted an empty completion and usage", tc.action)
		}
	}
}

func TestE05MediaContracts(t *testing.T) {
	image := hostMediaRequest{path: "/v1/images/edits"}
	if image.matches([]byte(`{"data":[{"b64_json":"` + fixtureImageBase64 + `"}],"error":{"message":"failed"}}`)) {
		t.Error("image accepted a simultaneous error")
	}
	audio := hostMediaRequest{path: "/v1/audio/transcriptions"}
	if audio.matches([]byte(`{"text":"wrong","text":"verified"}`)) {
		t.Error("transcript accepted duplicate fields")
	}
}

func TestE05VideoContracts(t *testing.T) {
	const id = "tsk_local"
	for _, status := range []string{"succeeded", "failed"} {
		const foreign = "/v1/tasks/tsk_other/artifacts/1/content"
		doc := wireMap{
			"id": id, "task_id": id, "model": "seedance-test", "status": status, "object": "video.generation",
			"result_url": foreign, "data": []any{wireMap{"url": foreign}},
			"artifacts": []any{wireMap{"kind": "video", "url": foreign, "ordinal": json.Number("1"), "state": "reference_ready"}},
		}
		if hostVideoMatches(doc, id, status) {
			t.Errorf("%s task accepted another task's media", status)
		}
	}
}

func TestE05ErrorContracts(t *testing.T) {
	for _, wrong := range []string{
		`{"error":true}`,
		`{"error":{"message":" "}}`,
		`{"error":{"message":"failed"},"results":[{"flagged":false}]}`,
		`{"error":{"message":"failed"},"response":{"status":"completed"}}`,
		`{"error":{"message":"failed"},"error":{"message":"replacement"}}`,
	} {
		if hostError([]byte(wrong)) {
			t.Error("accepted an ambiguous or malformed failure")
		}
	}
}
