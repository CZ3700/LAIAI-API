package adapterhost

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/laiai/laiai-next/core/internal/adapterhost/wire"
)

// Use the real frame decoder with a completed process and a logical clock.
// A failed exchange must not advance even the private event state.
func TestSessionObjectContracts(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	const input = `{"i":2}`
	const good = `{"output": {"text":"ok"}, "state": {"n":1}}`
	const initial = `{"n":0}`
	const repeated = `{"key":1,"K\u0065y":2}`
	const partial = `{"state":{"n":1},"output":null}`
	limits := func(n int) string { return `{"s":"` + strings.Repeat("x", n-8) + `"}` }
	event := func(output, state string) string { return `{"output":` + output + `,"state":` + state + `}` }
	for _, tc := range []struct {
		name, method, input, result, output, state string
		skipWrite                                  bool
	}{
		{"event", "decodeEvent", input, good, `{"text":"ok"}`, `{"n":1}`, false},
		{"state_limit", "decodeEvent", input, event("{}", limits(wire.MaxState)), "{}", limits(wire.MaxState), false},
		{"state_excess", "decodeEvent", input, event("{}", limits(wire.MaxState+1)), "", "", false},
		{"event_duplicate", "decodeEvent", input, `{"output":{},"Output":{},"state":{}}`, "", "", false},
		{"state_duplicate", "decodeEvent", input, event("{}", repeated), "", "", false},
		{"output_duplicate", "decodeEvent", input, event(repeated, "{}"), "", "", false},
		{"event_extra", "decodeEvent", input, `{"output":{},"state":{},"unknown":0}`, "", "", false},
		{"invalid_output", "decodeEvent", input, partial, "", "", false},
		{"missing_state", "decodeEvent", input, `{"output":{}}`, "", "", false},
		{"missing_output", "decodeEvent", input, `{"state":{}}`, "", "", false},
		{"state_array", "decodeEvent", input, event("{}", "[]"), "", "", false},
		{"non_event", "decode", input, " {}", "{}", initial, false},
		{"array", "decode", input, "[]", "", "", false},
		{"null", "encode", input, "null", "", "", false},
		{"task_duplicate", "decodeTask", input, repeated, "", "", false},
		{"invalid_utf8", "decodeEvent", input, event("{\"a\":\"\xff\"}", "{}"), "", "", false},
		{"input_array", "decodeEvent", "[]", good, "", "", true},
		{"input_trailing", "encode", "{}{}", "{}", "", "", true},
		{"input_duplicate", "encode", repeated, "{}", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var seq uint64
				if tc.method == "decodeEvent" {
					seq = 1
				}
				var sent bytes.Buffer
				s := &Session{digest: "a", stream: "b", state: json.RawMessage(initial)}
				s.watch = newFrameWatch(cmd.Process)
				defer s.watch.close()
				s.writer.dst = &sent
				s.encoder = json.NewEncoder(&s.writer)
				s.scanner = replyScanner(replyFrame(seq, tc.result))
				out, err := s.invoke(t.Context(), tc.method, seq, json.RawMessage(tc.input), "")
				if (sent.Len() == 0) != tc.skipWrite {
					t.Fatal("unexpected worker dispatch")
				}
				if tc.output == "" {
					if !errors.Is(err, ErrInvalid) || out != nil || s.seq != 0 || string(s.state) != initial {
						t.Errorf("invalid reply accepted or state advanced: err=%v seq=%d", err, s.seq)
					}
					return
				}
				if err != nil || string(out) != tc.output || string(s.state) != tc.state || s.seq != seq {
					t.Errorf("contract changed: %v seq=%d", err, s.seq)
				}
			})
		})
	}
}

func replyFrame(seq uint64, output string) []byte {
	return []byte(`{"digest":"a","stream":"b","sequence":` + strconv.FormatUint(seq, 10) + `,"output":` + output + "}\n")
}
func replyScanner(raw []byte) *bufio.Scanner {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 8192), wire.MaxFrame)
	return scanner
}
