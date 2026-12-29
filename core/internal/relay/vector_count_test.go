package relay

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
)

// Original M14 wire check, retained as the differential oracle.
func vectorByDecoding(raw json.RawMessage) int {
	var v []float32
	if len(raw) == 0 || raw[0] != '[' || bytes.Contains(raw, []byte("null")) || json.Unmarshal(raw, &v) != nil {
		return 0
	}
	return len(v)
}

func sampleVectors() []json.RawMessage {
	r := rand.New(rand.NewPCG(53, 20261227))
	all := make([]json.RawMessage, 32)
	for row := range all {
		var v [256]float64
		for i := range v {
			v[i] = float64(r.IntN(65536)-32768) / 32768
		}
		all[row], _ = json.Marshal(v)
	}
	return all
}

func checkDimension(t *testing.T, raw []byte) {
	t.Helper()
	want := vectorByDecoding(raw)
	if got := vectorDimension(raw, "float"); got != want {
		t.Fatalf("dimension for %d bytes = %d; decoded %d", len(raw), got, want)
	}
}

// Model the JSON syntax guarantee supplied by parseRetrievalObject.
func vectorDimension(raw json.RawMessage, encoding string) int {
	if !json.Valid(raw) {
		return 0
	}
	return decodedVectorDimension(raw, encoding)
}

func TestM14VectorCount(t *testing.T) {
	for _, s := range []string{
		"", "[", " ]", "[]", " \n[1]", "[1] \t", "[0,]", "[0]x", "[1,2][3]", "[1,2,3] \n ", "[1,,3]",
		"[-0.0,1E-42,3.4028234663852886e38]", "[3.40282357e38]", "[-3.5e38]", "[1e-99999]", "[001]",
		"[1,+2]", "[.1]", "[1.]", "[1.e20]", "[1e]", "[0x1p-2]", "[1_2]", "[Infinity]", "[NaN]",
		"[null]", "[0,null,2]", "[\"2\"]", "[\"0,1\"]", "[true]", "[{}]", "[[1]]", "[1,\u00a02]",
		"[\t1.5,   -2.6E+17,\r\n0 ]", "[1.32\u0000]", "[0." + strings.Repeat("0", 2000) + "01]",
		"[" + strings.Repeat("9", 38) + "]", "[" + strings.Repeat("9", 39) + "]",
		"[1,[2,3]]", `[1,{"a":-3,"b":2}]`, `["1,2",3]`, "[-1e+39]", "[0E9999]",
	} {
		checkDimension(t, []byte(s))
	}
	all := sampleVectors()
	for _, v := range all {
		checkDimension(t, v)
	}
	for i := -1; i <= 1; i++ {
		raw, _ := json.Marshal([]float64{math.MaxFloat32 + float64(i)*math.Ldexp(1, 104)})
		checkDimension(t, raw)
	}
	if n := testing.AllocsPerRun(50, func() {
		if vectorDimension(all[0], "float") != 256 {
			t.Fatal("lost a component")
		}
	}); n > 1 {
		t.Fatalf("materialized the vector (%v allocations)", n)
	}
}

func vectorBatch(t testing.TB) []byte {
	t.Helper()
	rows := make([]map[string]any, 32)
	for i, v := range sampleVectors() {
		rows[i] = map[string]any{"embedding": v, "index": i, "object": "embedding"}
	}
	raw, err := json.Marshal(map[string]any{"object": "list", "data": rows, "model": "text-embedding-3-small",
		"usage": map[string]int{"prompt_tokens": 256, "total_tokens": 256}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestM14LargeVectorRows(t *testing.T) {
	raw := vectorBatch(t)
	obj, _, ok := parseRetrievalObject(raw)
	if !ok {
		t.Fatal("invalid batch")
	}
	data := obj["data"]
	var want []retrievalObject
	rows := largeVectorRows(data, 32)
	if json.Unmarshal(data, &want) != nil || !reflect.DeepEqual(rows, want) {
		t.Fatal("lost raw field bytes")
	}
	for _, row := range rows {
		part := row["embedding"]
		start := bytes.Index(data, part)
		if start < 0 || len(part) != cap(part) || &data[start] != &part[0] {
			t.Fatal("vector must be a bounded view into its checked JSON")
		}
	}
	if largeVectorRows(data, 31) != nil || largeVectorRows(data, 33) != nil {
		t.Fatal("wrong batch length")
	}
	const key = `"index":0`
	for _, sub := range []string{`"index":11,"index":0`, `"i\u006edex":0`, `"extra":true,"index":0`, `"Index":0`, `"error":{"message":"failed"},"index":0`} {
		changed := bytes.Replace(data, []byte(key), []byte(sub), 1)
		if bytes.Equal(changed, data) || largeVectorRows(changed, 32) != nil {
			t.Fatalf("expected standard decoder for %s", sub)
		}
		var ref []retrievalObject
		p := embeddingPlan{size: 32, count: 32, encoding: "float"}
		got, ok := p.rows(retrievalObject{"data": changed})
		if !ok || json.Unmarshal(changed, &ref) != nil || !reflect.DeepEqual(ref, got) {
			t.Fatalf("fallback changed %s", sub)
		}
	}
	for _, replace := range []string{`"embedding":[01],`, `"embedding":[1e999],`, `"embedding":[null],`,
		`"embedding":[[1,2]],`, `"error":true,"embedding":[0],`, `"embedding":[],`} {
		v := append(append([]byte(`"embedding":`), want[0]["embedding"]...), ',')
		p := embeddingPlan{size: 32, count: 32, encoding: "float"}
		if result := p.parse(bytes.Replace(raw, v, []byte(replace), 1), 0, 32); result != nil || p.dimensions != 0 {
			t.Fatalf("invalid first row accepted %s", replace)
		}
	}
}

func FuzzLargeVectorRows(f *testing.F) {
	for _, row := range []string{`{"index":0,"embedding":[-1.5e+3,2]}`, `{"embedding": [ 1 ], "index": 0, "object": "向量"}`,
		`{"embedding":[],"index":0,"index":2}`, `{"embedding":[null],"in\u0064ex":1}`, `{"object":{},"embedding":[[1]],"index":0}`,
		"{}", "null", "[]", "false", `{"index":0,"embedding":true}`, `{"object":"[","index":0,"embedding":[1.1]}`,
		`{"index":0,"embedding":[1` + strings.Repeat(",2", 500) + "]}"} {
		f.Add(row)
	}
	padding := bytes.Repeat([]byte(" "), 8192)
	f.Fuzz(func(t *testing.T, row string) {
		if len(row) > 2048 {
			return
		}
		raw := append(append([]byte("["+row), padding...), ']')
		if !json.Valid(raw) {
			return
		}
		var want []retrievalObject
		err := json.Unmarshal(raw, &want)
		p := embeddingPlan{count: 1, size: 1, encoding: "float"}
		actual, ok := p.rows(retrievalObject{"data": raw})
		if ok != (err == nil) || ok && !reflect.DeepEqual(want, actual) {
			t.Fatalf("standard decoder differs on %q", row)
		}
	})
}

func BenchmarkM14BatchResponse(b *testing.B) {
	raw := vectorBatch(b)
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	for b.Loop() {
		p := embeddingPlan{model: "text-embedding-3-small", size: 32, count: 32, encoding: "float", dimensions: 256}
		if result := p.parse(raw, 0, 32); result == nil || result.changed || len(result.rows) != 32 {
			b.Fatal("invalid batch")
		}
	}
}

func FuzzVectorCount(f *testing.F) {
	for _, s := range []string{"0.31,2", "1,0.2e03,-2", "3.40282357e38", "", "null", "1,", "[0,2]", "\t1,\n3 ", "[]]", "1e3, 0"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) < 2048 {
			checkDimension(t, []byte("["+text+"]"))
		}
	})
}

func BenchmarkM14BatchDimension(b *testing.B) {
	all := sampleVectors()
	for _, mode := range []string{"decode", "count"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, raw := range all {
					var got int
					if mode == "decode" {
						got = vectorByDecoding(raw)
					} else {
						got = vectorDimension(raw, "float")
					}
					if got != 256 {
						b.Fatal("invalid dimension")
					}
				}
			}
		})
	}
}
