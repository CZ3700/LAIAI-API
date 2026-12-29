package relay

import (
	"fmt"
	"strings"
	"testing"
)

func fragmentFrame(fn string, stop bool) string {
	tail := ""
	if stop {
		tail = `,"finishReason":"STOP"`
	}
	return fmt.Sprintf(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":%s}]}%s}]}`, fn, tail)
}

func TestP09GoogleStreamedArguments(t *testing.T) {
	start := fragmentFrame(`{"name":"paint","id":"first","willContinue":true}`, false)
	start = strings.Replace(start, `"functionCall"`, `"thoughtSignature":"Zm9v","functionCall"`, 1)
	more := fragmentFrame(`{"partialArgs":[{"jsonPath":"$.p[0].label","stringValue":"红","willContinue":true}],"willContinue":true}`, false)
	end := fragmentFrame(`{"partialArgs":[{"jsonPath":"$.p[0].label","stringValue":"色"},{"jsonPath":"$.p[0].on","boolValue":false},{"jsonPath":"$.p[1].n","numberValue":9007199254740993},{"jsonPath":"$.nil","nullValue":null}],"willContinue":true}`, false)
	close := fragmentFrame(`{}`, false)
	second := fragmentFrame(`{"name":"paint","id":"second","partialArgs":[{"jsonPath":"$.label","stringValue":"ok","willContinue":true}],"willContinue":true}`, false)
	secondEnd := fragmentFrame(`{"partialArgs":[{"jsonPath":"$.label"}],"willContinue":false}`, true)
	for _, native := range []bool{true, false} {
		u, body, err := runGoogleOutput(t, native, true, start, more, end, close, second, secondEnd)
		if err != nil || !u.completed || u.FinishReason != "tool_calls" || strings.Count(body, "Zm9v") != 1 {
			t.Fatalf("native=%t valid fragments failed %v %.440s", native, err, body)
		}
		if native {
			if strings.Count(body, `"partialArgs"`) != 4 || !strings.Contains(body, `"functionCall":{}`) || strings.Contains(body, `"arguments"`) {
				t.Fatal("native fragments altered")
			}
		} else {
			for _, needle := range []string{"红色", `\"on\":false`, `\"nil\":null`, "9007199254740993", `\"label\":\"ok\"`, `"thought_signature":"Zm9v"`, `"id":"second"`, "[DONE]"} {
				if !strings.Contains(body, needle) {
					t.Fatalf("missing %q in %.680s", needle, body)
				}
			}
			if strings.Contains(body, "partialArgs") || strings.Count(body, `"type":"function"`) != 2 {
				t.Fatal("invalid projection")
			}
		}
		for _, bad := range [][]string{
			{start}, {start, more}, {start, more, fragmentFrame("{}", true)},
			{more, close}, {start, more, strings.Replace(end, "[0].label", "[1].label", 1), fragmentFrame("{}", true)},
			{start, more, end, close, second, secondEnd, `{"error":{"code":500}}`},
			{start, fragmentFrame(`{"partialArgs":[{"jsonPath":"$.width","numberValue":0,"willContinue":true}]}`, true)},
			{start, fragmentFrame(`{"name":"other","partialArgs":[{"jsonPath":"$.width","numberValue":1}]}`, true)},
			{start, fragmentFrame(`{"id":"other"}`, true)},
			{start, fragmentFrame(`{"name":"paint","args":{"a":1}}`, true)},
			{start, fragmentFrame(`{"partialArgs":[{"jsonPath":"$.w","numberValue":1},{"jsonPath":"$.w","numberValue":2}]}`, true)},
			{start, fragmentFrame(`{"partialArgs":[{"jsonPath":"$.w","nullValue":null,"boolValue":true}]}`, true)},
			{start, fragmentFrame(`{"partialArgs":[{"jsonPath":"$.w[1]","numberValue":1}]}`, true)},
			{start, fragmentFrame(`{"partialArgs":[{"jsonPath":"$.w[*]","numberValue":1}]}`, true)},
			{start, fragmentFrame(`{"partialArgs":[{"jsonPath":"$.w","numberValue":1},{"jsonPath":"$.w.x","numberValue":2}]}`, true)},
			{start, strings.Replace(more, `"willContinue":true`, `"willContinue":"yes"`, 1), fragmentFrame("{}", true)},
			{fragmentFrame(`{"name":"paint","willContinue":"false"}`, true)},
			{fragmentFrame(`{"name":"paint","partial_args":[{"json_path":"$.w","number_value":1}]}`, true)},
		} {
			_, body, err := runGoogleOutput(t, native, true, bad...)
			if err == nil || strings.Contains(body, "paint") || strings.Contains(body, "[DONE]") || strings.Contains(body, "partialArgs") {
				t.Fatalf("native=%t corrupt call published %.240v %.230s %v", native, bad, body, err)
			}
		}
	}
}

func TestP09GoogleStreamedBudget(t *testing.T) {
	before := largeEventsInUse.Load()
	start := fragmentFrame(`{"name":"paint","willContinue":true}`, false)
	text := strings.Repeat("a", ordinaryEventBytes+4)
	arg := fragmentFrame(fmt.Sprintf(`{"partialArgs":[{"jsonPath":"$.blob","stringValue":%q,"willContinue":true}],"willContinue":true}`, text), false)
	done := fragmentFrame(`{"partialArgs":[{"jsonPath":"$.blob"}]}`, true)
	invalid := fragmentFrame(fmt.Sprintf(`{"name":"paint","partialArgs":[{"jsonPath":"$.blob","stringValue":%q}]}`, text), true)
	for _, native := range []bool{true, false} {
		for _, tt := range []struct {
			stream, ok bool
			frames     []string
		}{
			{true, true, []string{start, arg, done}},
			{true, false, []string{start, arg}},
			{true, false, []string{start, arg, arg, arg, arg, arg, arg, arg, arg, done}},
			{false, false, []string{invalid}},
		} {
			_, body, err := runGoogleOutput(t, native, tt.stream, tt.frames...)
			if (err == nil) != tt.ok || !tt.ok && strings.Contains(body, "paint") {
				t.Fatalf("native=%t stream=%t wanted success=%t err=%v bytes=%d", native, tt.stream, tt.ok, err, len(body))
			}
			if largeEventsInUse.Load() != before {
				t.Fatalf("native=%t stream=%t leaked a permit (%d -> %d)", native, tt.stream, before, largeEventsInUse.Load())
			}
		}
	}
}

func TestP09GoogleStreamedIsolation(t *testing.T) {
	s := googleOutputForChoices(2)
	s.fragments.stream = true
	defer s.fragments.release()
	first := `{"functionCall":{"name":"f","id":"same","partialArgs":[{"jsonPath":"$.a","stringValue":"x","willContinue":true}],"willContinue":true}}`
	last := `{"functionCall":{"partialArgs":[{"jsonPath":"$.a","stringValue":"z"}]}}`
	send := func(idx int, part string, finish bool) {
		tail := ""
		if finish {
			tail = `,"finishReason":"STOP"`
		}
		data := fmt.Sprintf(`{"candidates":[{"index":%d,"content":{"parts":[%s]}%s}]}`, idx, part, tail)
		val, ok := strictObject([]byte(data))
		if !ok || s.generate(val, &protocolEvent{data: []byte(data)}) != nil {
			t.Fatalf("bad frame %s", data)
		}
	}
	send(1, first, false)
	send(0, strings.Replace(first, `"x"`, `"y"`, 1), false)
	send(1, last, true)
	if s.final || s.fragments.active[0] == nil || s.fragments.active[1] != nil {
		t.Fatal("wrong candidate ended")
	}
	send(0, last, true)
	if !s.final || len(s.fragments.active) != 0 || s.finished[0] != "tool_calls" || s.finished[1] != "tool_calls" {
		t.Fatal("missing candidate")
	}
}
