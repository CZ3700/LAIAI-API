package relay

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func compareTextCount(t *testing.T, text string) {
	t.Helper()
	e := encoder()
	if e == nil {
		t.Fatal("offline cl100k not loaded")
	}
	want := int64(len(e.Encode(text, nil, nil)))
	if got := countText(e, text); got != want {
		t.Fatalf("token count mismatch on %d bytes of test data: %d != %d", len(text), got, want)
	}
}

func TestE10LexicalBoundaries(t *testing.T) {
	cases := []string{"a", "bcd", "表", "é", "Ꮿ", "ﬃ", "ᵃ", "123", "１²Ⅲ٤", "৪", "𝟙", "⚙️", "🔆", "&",
		"……", "，", " ", "\n", "\r", "\n\r", "\t", "\x0b", "\f", "\u00a0", "\u200b", "\u0085", "\u3000",
		"\u0301", "\u2028", "\u2029", "'ll", "'T", "’", "<|endoftext|>", "\u0000", string([]byte{0xff})}
	for i, a := range cases {
		for j, b := range cases {
			for k, c := range cases {
				if (i+j+k)%3 == 1 {
					compareTextCount(t, a+b+c)
				}
			}
		}
	}
	for _, s := range []string{"a", "☃", "戊。", "й", "💨", "\r ", "  \n", "0049.", "\x01\x02"} {
		for _, n := range []int{0, 1, 5, 31, 32, 33, 63, 64, 65, 77, 299} {
			compareTextCount(t, strings.Repeat(s, n))
		}
	}
}

func TestE10VocabularyCounts(t *testing.T) {
	if encoder() == nil || len(cl100kRanks) != 100256 {
		t.Fatal("offline dictionary or dependency changed")
	}
	seen := make([]bool, len(cl100kRanks))
	for word, rank := range cl100kRanks {
		if rank < 0 || rank >= len(seen) || seen[rank] {
			t.Fatal("unexpected cl100k merge priority")
		}
		seen[rank] = true
		compareTextCount(t, word)
	}
}

func TestE10ExactTokenParity(t *testing.T) {
	r := rand.New(rand.NewPCG(20261227, 53))
	alphabet := []rune("aA9üµ 中クТ語α₄６②¹✂️?!+\n\t \r\v۟◍#,/\\\u00a0\u200d")
	for range 1200 {
		buf := make([]rune, r.IntN(160)+1)
		for i := range buf {
			buf[i] = alphabet[r.IntN(len(alphabet))]
		}
		compareTextCount(t, string(buf))
	}
	e := encoder()
	for _, text := range []string{
		"assistant", "r14_0123456789abcdef98765432-013",
		"回复时不要丢失工具参数",
		strings.Repeat("消息 5123   线路 code=504，平均 18.25ms。 Upload a sample.\r\n", 18),
		`{"type":"function","function":{"arguments":"{\"raw\":9007199254740993}"}}`,
	} {
		fast, ok := shortTokenCount(text, cl100kRanks)
		if !ok || fast != int64(len(e.Encode(text, nil, nil))) {
			t.Fatalf("fast path missed or changed %d bytes", len(text))
		}
		if allocs := testing.AllocsPerRun(20, func() { countText(e, text) }); allocs != 0 {
			t.Fatalf("%v allocations for %d bytes", allocs, len(text))
		}
	}
}

func FuzzExactTokenCount(f *testing.F) {
	for _, s := range []string{"", "ABC.8765   学习😀", "I'm fine\r\n", "合法\x00\u0301 <|fim_prefix|> end", "\t /rb 12.3 3e22", " \n \t \r   nope!", strings.Repeat("F", 35)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) <= 768 {
			compareTextCount(t, text)
		}
	})
}

var observedCount int64

func BenchmarkExactTextTokens(b *testing.B) {
	e := encoder()
	for i, text := range []string{
		"r14_0123456789abcdef98765432-013",
		strings.Repeat("消息 5123   线路 code=504，平均 18.25ms。 Upload a sample.\n", 16),
		strings.Repeat("Return a short summary of each record in Japanese and Chinese. ", 100),
		`{"properties":{"body":{"type":"string","description":"回复时不要丢失工具参数"}}}`,
	} {
		for _, mode := range []string{"library", "count"} {
			b.Run(fmt.Sprintf("case%d/%s", i, mode), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(text)))
				for b.Loop() {
					if mode == "count" {
						observedCount = countText(e, text)
					} else {
						observedCount = int64(len(e.Encode(text, nil, nil)))
					}
				}
			})
		}
	}
}
