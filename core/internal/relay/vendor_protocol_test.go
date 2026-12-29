package relay

import (
	"encoding/json"
	"testing"
)

// SDK stream reducers append blocks to message_start.message.content.
// Re-encoding an empty array as null breaks that operation, as well as
// turning empty tool schemas and nested call arguments into nulls.
func TestP08WireJSONContainers(t *testing.T) {
	const wire = `{"a":[],"b":null,"c":{},"d":[[],{},null,9007199254740993]}`
	x, ok := strictObject([]byte(wire))
	b, err := json.Marshal(x)
	if !ok || err != nil || string(b) != wire {
		t.Fatalf("strict decoder changed JSON shape: %s", b)
	}
	for _, bad := range []string{`{"x":1,"x":2}`, `{"x":[{"a":1,"a":3}]}`, `{"x":[]}{"x":2}`} {
		if _, ok := strictObject([]byte(bad)); ok {
			t.Error("multiple interpretations of JSON accepted")
		}
	}
}
