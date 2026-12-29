package adapterhost

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/laiai/laiai-next/core/internal/adapterhost/wire"
	"github.com/laiai/laiai-next/core/internal/forward"
)

func eventReply(payload string) []byte {
	return []byte(`{"digest":"0123456789abcdef","stream":"fixture","sequence":3,"output":{"output":` + payload + `,"state":{"i":3}}}`)
}

func TestE02ReplyEquivalence(t *testing.T) {
	compare := func(raw []byte) {
		t.Helper()
		var want, got wire.Reply
		ref := forward.DecodeAdapterJSON(raw, &want)
		observed := decodeReply(raw, &got)
		if (observed != nil) != (ref != nil) || ref == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("reply diverged: length=%d prefix=%.96q reference=%v actual=%v", len(raw), raw, ref, observed)
		}
	}
	for _, raw := range []string{
		`{}`, `null`, `[]`, `{"unknown":1}`, `{"output":1,"Output":2}`, `{"digest":"","D\u0069gest":""}`,
		`{"sequence":-1}`, `{"sequence":18446744073709551616}`, `{"failure":"script"}`,
		`{"stream":"a"} {}`, `{"digest": "a", "output" : {}}`, "{\"stream\":\"\xff\"}",
		`{"output":{"a":0,"A":1}}`, `{"output":{"a":0,"a" :1}}`, `{"output":{"x":[{"a":1},{"a":2}]}}`,
	} {
		compare([]byte(raw))
	}
	for _, n := range []int{0, 1, 7, 8, 9, 15, 16, 17, 30, 31, 32, 33, 255, 256, 257} {
		compare(eventReply(strings.Repeat("[", n) + "{}" + strings.Repeat("]", n)))
		compare(eventReply(`{"` + strings.Repeat("k", n) + `":true}`))
		fields := make([]string, n)
		for i := range fields {
			fields[i] = fmt.Sprintf(`"key%d":%d`, i, i)
		}
		compare(eventReply("{" + strings.Join(fields, ",") + "}"))
	}
	for _, n := range []int{4095, 4096, 4097, forward.MaxAdapterMetadata, forward.MaxAdapterMetadata + 1} {
		compare(eventReply(`"` + strings.Repeat("x", n-len(eventReply(`""`))) + `"`))
	}
	keys := []string{`""`, `"i"`, `"I"`, `"İ"`, `"K"`, `"k"`, `"\u0069"`, `"逐帧"`, `"{[:"`, `"a\"b"`, `"output"`, `"state"`}
	vals := []string{`0`, `1.0e+30`, `-0`, `false`, `null`, `" [ ] { } : "`, `"\"state\":"`, `{"text":"世界"}`, `[{"x":1},{"x":2}]`}
	for _, left := range keys {
		for _, right := range keys {
			for _, v := range vals {
				both := "{" + left + ":" + v + "," + right + ":1}"
				compare(eventReply(both))
				compare(eventReply("[" + both + ",{" + left + ":2}]"))
				compare(eventReply("{" + left + ":" + both + "," + right + ":true}"))
				compare(eventReply("{" + left + ":" + v + "," + right + " : true}"))
			}
		}
	}
}

func BenchmarkE02ReplyDecoding(b *testing.B) {
	for _, size := range []int{64, 2048, 8192} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			raw := eventReply(`{"text":"` + strings.Repeat("x", size) + `"}`)
			b.ReportAllocs()
			for b.Loop() {
				var result wire.Reply
				if err := decodeReply(raw, &result); err != nil || result.Sequence != 3 || len(result.Output) < size {
					b.Fatal("reply missing", err)
				}
			}
		})
	}
}
