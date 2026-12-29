package relay

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func verifyLargeVectorObject(t testing.TB, raw []byte, expect bool) {
	t.Helper()
	before := bytes.Clone(raw)
	got := largeVectorObject(raw)
	if expect && got == nil {
		t.Fatal("expected a validated read-only data slice")
	}
	if got == nil {
		return
	}
	var standard retrievalObject
	if err := json.Unmarshal(raw, &standard); err != nil || !reflect.DeepEqual(got, standard) {
		t.Fatalf("object differs from encoding/json, bytes=%d error=%v", len(raw), err)
	}
	ref := got["data"]
	if len(ref) == 0 || cap(ref) != len(ref) {
		t.Fatal("unbounded result")
	}
	start := bytes.Index(raw, ref)
	if start < 0 || &raw[start] != &ref[0] || !bytes.Equal(raw, before) {
		t.Fatal("raw data not shared intact")
	}
}

func TestM14VectorObject(t *testing.T) {
	raw := vectorBatch(t)
	verifyLargeVectorObject(t, raw, true)
	var root retrievalObject
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	data := string(root["data"])
	for _, str := range []string{`{"data": ` + data + ` }`, `{"model":"模型", "data" : ` + data + ` , "usage":null}`, `{"encoding_format":"float","dimensions":256,"model_version":"v","data":` + data + `}`} {
		verifyLargeVectorObject(t, []byte(str), true)
	}
	for _, extra := range []string{
		`"data":null`, `"d\u0061ta":[]`, `"object":"x","object":"y"`, `"error":{"message":"bad"}`, `"meta":{}`,
		`"reported_tokens":-2`, `"x":01`, `"usage":{"prompt_tokens":null}[]`, `"model":"unterminated`,
	} {
		full := []byte(`{"data":` + data + "," + extra + "}")
		if largeVectorObject(full) != nil {
			t.Errorf("fallback required for %s", extra)
		}
	}
	for _, invalid := range [][]byte{nil, raw[:len(raw)-1], append(bytes.Clone(raw), '0'), bytes.Replace(raw, []byte("embedding"), []byte{0xff}, 1)} {
		if largeVectorObject(invalid) != nil {
			t.Error("invalid input bypassed normal decoder")
		}
	}
}

func FuzzLargeVectorObject(f *testing.F) {
	for _, s := range []string{`"model":"fixture"`, `"model":"fixture","dimensions":256`, `"data":[]`, `"usage":{}`, `"model":01`, `"meta":{}`, `"error":1`, `"d\u0061ta":[]`} {
		f.Add([]byte(s))
	}
	// Mutate a small envelope against a fixed payload large enough for the
	// fast path. Test both property orders and mixed JSON sentinels.
	data := bytes.Repeat([]byte("0,"), 4112)
	prefix := append([]byte(`{"data":[`), data...)
	prefix = append(prefix, '1', ']', ',')
	suffix := append([]byte(`,"data":[`), data...)
	suffix = append(suffix, '1', ']', '}')
	f.Fuzz(func(t *testing.T, field []byte) {
		if len(field) > 16384 {
			return
		}
		verifyLargeVectorObject(t, append(append(bytes.Clone(prefix), field...), '}'), false)
		verifyLargeVectorObject(t, append(append([]byte{'{'}, field...), suffix...), false)
	})
}
