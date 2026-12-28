package relay

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestE02SingleResultEnvelope(t *testing.T) {
	m := adapterManifest{Driver: "mapping", Transport: "json", Protocol: "openai.chat", Output: json.RawMessage(`{"format":"chat.completion"}`)}
	m.Operation = "chat.text"
	mapping, on, err := compileAdapterOutput(m)
	if err != nil || !on {
		t.Fatalf("format: %t %v", on, err)
	}
	call := ExtensionCall{adapter: &compiledAdapter{manifest: m, output: mapping, singleChoice: on}}
	const frame = `{"object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"A"},"finish_reason":"stop"}]}`
	const choice = `{"index":0,"message":{"role":"assistant","content":"A"},"finish_reason":"stop"}`
	const prefix = `{"object":"chat.completion","choices":[` + choice + `],`
	steps := map[string]string{
		"missing":       frame,
		"zero":          prefix + `"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}`,
		"partial":       prefix + `"usage":{"prompt_tokens":1}}`,
		"optional_null": strings.Replace(frame, `"content":"A"`, `"content":"A","refusal":null`, 1),
	}
	for name, src := range steps {
		t.Run(name, func(t *testing.T) {
			out, err := call.decode(context.Background(), "decode", []byte(src))
			if err != nil || out["text"] != "A" || out["finish_reason"] != "stop" {
				t.Fatal(err)
			}
			value, ok := out["completion_tokens"]
			if ok != (name == "zero") || ok && value != json.Number("0") {
				t.Fatal("missing and zero conflated")
			}
			if name == "partial" && out["prompt_tokens"] != json.Number("1") {
				t.Fatal("partial count lost")
			}
		})
	}
	reject := func(t *testing.T, src string) {
		t.Helper()
		out, err := call.decode(context.Background(), "decode", []byte(src))
		if err == nil || out != nil {
			t.Error("invalid envelope accepted")
		}
	}
	for name, bad := range map[string][2]string{
		"object":         {`"chat.completion"`, `"chat.completion.chunk"`},
		"no_choices":     {choice, ""},
		"many":           {choice, choice + "," + choice},
		"bad_choice":     {choice, "null"},
		"wrong_index":    {`"index":0`, `"index":1`},
		"float_index":    {`"index":0`, `"index":0.0`},
		"null_index":     {`"index":0`, `"index":null`},
		"duplicate":      {`"index":0`, `"index":0,"index":0`},
		"bad_role":       {`"assistant"`, `"user"`},
		"response_error": {`"object":`, `"type":"error","object":`},
		"mixed_top":      {`"object":`, `"tool_calls":[{}],"object":`},
		"failed_status":  {`"object":`, `"status":"failed","object":`},
		"array":          {`"content":"A"`, `"content":[]`},
		"refusal":        {`"content":"A"`, `"content":"A","refusal":"refused"`},
		"tool":           {`"content":"A"`, `"content":"A","tool_calls":[{}]`},
		"hidden_delta":   {`"index":0`, `"index":0,"delta":{}`},
		"choice_error":   {`"index":0`, `"index":0,"error":{"code":"error"}`},
		"mixed_choice":   {`"index":0`, `"index":0,"tool_calls":[{}]`},
		"finish_missing": {`,"finish_reason":"stop"`, ""},
		"finish_invalid": {`"stop"`, `"tool_calls"`},
	} {
		t.Run(name, func(t *testing.T) {
			raw := strings.Replace(frame, bad[0], bad[1], 1)
			if raw == frame {
				t.Fatal("invalid test")
			}
			reject(t, raw)
		})
	}
	for _, usage := range []string{`[]`, `{"prompt_tokens":null}`, `{"prompt_tokens":1.5}`, `{"prompt_tokens":-1}`, `{"completion_tokens":2147483649}`, `{"total_tokens":1}`, `{"prompt_tokens":1,"completion_tokens":1,"total_tokens":3}`, `{"completion_tokens":"0"}`, `{"unmapped":1}`} {
		reject(t, prefix+`"usage":`+usage+"}")
	}
	if _, err := call.decode(context.Background(), "decode", []byte(prefix+`"error":{"type":"failed"}}`)); !errors.Is(err, errUpstreamReported) {
		t.Fatal("explicit rejection lost")
	}
	for _, method := range []string{"decodeEvent", "decodeTask"} {
		if _, err := call.decode(context.Background(), method, []byte(frame)); !errors.Is(err, ErrAdapterOutput) {
			t.Fatalf("%s %v", method, err)
		}
	}
	m.Driver = "js"
	if _, _, err := compileAdapterOutput(m); err == nil {
		t.Fatal("unexpected worker use")
	}
}
