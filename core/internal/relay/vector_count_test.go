package relay

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand/v2"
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

func TestM14VectorCount(t *testing.T) {
	for _, s := range []string{
		"", "[", " ]", "[]", " \n[1]", "[1] \t", "[0,]", "[0]x", "[1,2][3]", "[1,2,3] \n ", "[1,,3]",
		"[-0.0,1E-42,3.4028234663852886e38]", "[3.40282357e38]", "[-3.5e38]", "[1e-99999]", "[001]",
		"[1,+2]", "[.1]", "[1.]", "[1.e20]", "[1e]", "[0x1p-2]", "[1_2]", "[Infinity]", "[NaN]",
		"[null]", "[0,null,2]", "[\"2\"]", "[\"0,1\"]", "[true]", "[{}]", "[[1]]", "[1,\u00a02]",
		"[\t1.5,   -2.6E+17,\r\n0 ]", "[1.32\u0000]", "[0." + strings.Repeat("0", 2000) + "01]",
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
