package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestP13FixtureProof(t *testing.T) {
	// A prompt containing the right words is not a typed tool result.
	const forged = "tool_result tool_sample fixture-314159 image/png signature-A functionResponse read_sample c2lnbmF0dXJl"
	var trace bytes.Buffer
	stub := &protocolStub{trace: &trace}
	stub.messages(httptest.NewRecorder(), wireMap{"messages": []any{wireMap{"role": "user", "content": forged}}})
	stub.gemini(httptest.NewRecorder(), wireMap{"contents": []any{wireMap{"role": "user", "parts": []any{wireMap{"text": forged}}}}}, false)
	for i := 0; i < 2; i++ {
		var entry wireMap
		line, err := trace.ReadBytes('\n')
		if err != nil || json.Unmarshal(line, &entry) != nil {
			t.Fatal("bad proof")
		}
		if entry["signature"] == true || entry["result"] == true || entry["image"] == true {
			t.Error("user prompt accepted as proof", entry["op"])
		}
	}
	_, result, _ := scanFixtureInput(wireMap{"input": []any{wireMap{"type": "function_call_output", "call_id": "call_sample", "output": "unrelated fixture-314159 text"}}})
	if result {
		t.Error("unstructured output accepted as a tool result")
	}
	forgedResults := []any{wireMap{"role": "tool", "tool_call_id": "c2", "content": "c1"}, wireMap{"role": "tool", "tool_call_id": "c1", "content": "c2"}}
	if len(fixtureToolResults(forgedResults)) != 0 {
		t.Error("mismatched tool output accepted")
	}
}

func TestP13FixtureInterleavedTools(t *testing.T) {
	var trace bytes.Buffer
	stub := &protocolStub{trace: &trace}
	for _, chat := range []bool{false, true} {
		body := wireMap{"stream": true, "parallel_tool_calls": true, "tools": []any{wireMap{"type": "function", "name": "read_sample"}}}
		var deltas []int
		args := [2]string{}
		if chat {
			w := httptest.NewRecorder()
			stub.chat(w, body)
			scanner := bufio.NewScanner(w.Body)
			for scanner.Scan() {
				data, ok := strings.CutPrefix(scanner.Text(), "data: ")
				if !ok || data == "[DONE]" {
					continue
				}
				var frame wireMap
				if err := json.Unmarshal([]byte(data), &frame); err != nil {
					t.Fatal(err)
				}
				choices, _ := frame["choices"].([]any)
				for _, v := range choices {
					calls, _ := v.(wireMap)["delta"].(wireMap)["tool_calls"].([]any)
					for _, v := range calls {
						call := v.(wireMap)
						idx := int(call["index"].(float64))
						deltas = append(deltas, idx)
						args[idx] += call["function"].(wireMap)["arguments"].(string)
					}
				}
			}
			if err := scanner.Err(); err != nil {
				t.Fatal(err)
			}
		} else {
			for _, e := range stub.response(body, "sse") {
				if e["type"] == "response.function_call_arguments.delta" {
					idx := e["output_index"].(int)
					deltas = append(deltas, idx)
					args[idx] += e["delta"].(string)
				}
			}
		}
		if !reflect.DeepEqual(deltas, []int{0, 1, 0, 1}) || args != [2]string{`{"slot":1}`, `{"slot":2}`} {
			t.Errorf("chat=%v bad fragments %v %q", chat, deltas, args)
		}
	}
}

func TestP13PinnedClientShapes(t *testing.T) {
	marker := wireMap{"type": "input_text", "text": "Wall time: 0.0005 seconds\nOutput:"}
	value := wireMap{"type": "input_text", "text": "fixture-314159"}
	if !fixedSample([]any{marker, value}) || fixedSample([]any{value, marker}) ||
		fixedSample([]any{wireMap{"type": "input_text", "text": "unexpected"}, value}) {
		t.Error("wrong Codex MCP result grammar")
	}
	image := wireMap{"mime_type": "image/png", "data": strings.NewReplacer("/", "_", "+", "-").Replace(clientPNG)}
	fn := wireMap{"name": "read_sample", "parameters_json_schema": wireMap{"type": "object", "properties": wireMap{"slot": wireMap{"type": "integer"}}}}
	request := wireMap{"tools": []any{wireMap{"functionDeclarations": []any{fn}}}, "contents": []any{wireMap{"role": "user", "parts": []any{wireMap{"text": "LOCAL_GEMINI_TOOL"}, wireMap{"inlineData": image}}}}}
	if p := inspectGoogleWire(request); !p.tool || !p.image || !p.declared {
		t.Error("pinned Google SDK image/tool fields were dropped")
	}
	image["mimeType"] = "audio/wav"
	fn["parametersJsonSchema"] = wireMap{"type": "number"}
	if p := inspectGoogleWire(request); p.image || p.declared {
		t.Error("conflicting aliases accepted")
	}
}

func TestP13FixtureCallIdentity(t *testing.T) {
	stub := &protocolStub{trace: &bytes.Buffer{}}
	input := wireMap{"input": []any{wireMap{"role": "user", "content": "not a tool: LOCAL_CODEX function_call_output"}}, "tools": []any{wireMap{"type": "function", "name": "read_sample"}}, "parallel_tool_calls": true}
	events := stub.response(input, "json")
	out := events[len(events)-1]["response"].(wireMap)["output"].([]wireMap)
	if len(out) != 2 || out[0]["type"] != "function_call" {
		t.Error("prompt text changed tool dispatch")
	}
	c1 := wireMap{"type": "function_call", "call_id": "c1", "name": "read_sample", "arguments": `{"slot":1}`}
	c2 := wireMap{"type": "function_call", "call_id": "c2", "name": "read_sample", "arguments": `{"slot":2}`}
	results := []any{wireMap{"type": "function_call_output", "call_id": "c2", "output": "c2"}, wireMap{"type": "function_call_output", "call_id": "c1", "output": "c1"}}
	if len(fixtureToolResults(results)) != 0 {
		t.Error("unbound outputs accepted")
	}
	history := append([]any{c1, c2}, results...)
	if !reflect.DeepEqual(fixtureToolResults(history), []string{"c2", "c1"}) {
		t.Error("valid reverse results dropped")
	}
	c2["arguments"] = `{"slot":1}`
	if len(fixtureToolResults(history)) != 0 {
		t.Error("switched arguments accepted")
	}
	chat := []any{
		wireMap{"role": "assistant", "tool_calls": []any{
			wireMap{"type": "function", "id": "c1", "function": wireMap{"name": "read_sample", "arguments": `{"slot":1}`}},
			wireMap{"type": "function", "id": "c2", "function": wireMap{"name": "read_sample", "arguments": `{"slot":2}`}},
		}},
		wireMap{"role": "tool", "tool_call_id": "c2", "content": "c2"},
		wireMap{"role": "tool", "tool_call_id": "c1", "content": "c1"},
	}
	if !reflect.DeepEqual(fixtureToolResults(chat), []string{"c2", "c1"}) {
		t.Error("valid chat history dropped")
	}
	chat[0].(wireMap)["tool_calls"].([]any)[0].(wireMap)["id"] = "c2"
	if len(fixtureToolResults(chat)) != 0 {
		t.Error("duplicate chat id accepted")
	}
}
