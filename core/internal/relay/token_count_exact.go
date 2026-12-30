package relay

import (
	"path"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/pkoukk/tiktoken-go"
	tiktoken_loader "github.com/pkoukk/tiktoken-go-loader"
)

const hybridTokenFastThreshold = 8 << 10

// tiktoken 精确化输入估算（知识库 §4.2，§7 P1-5）：
//   - cl100k_base 单 codec（NewAPI 同款默认），离线词表内嵌——服务进程禁止运行时下载依赖
//   - 输入预冻结与配置为相同分词器的上下文检查使用。capture 以真实 usage 为准
//   - 非 OpenAI 系模型 cl100k 不精确，但远好于 chars/4；剩余偏差由 overage 机制兜底
var (
	encOnce     sync.Once
	enc         *tiktoken.Tiktoken
	cl100kRanks map[string]int
)

// WarmTokenizer moves the one-time offline vocabulary load off the first
// request. Counts still use encoder's existing fallback if loading fails.
func WarmTokenizer() {
	encoder()
}

func encoder() *tiktoken.Tiktoken {
	encOnce.Do(func() {
		loader := &vocabularyLoader{BpeLoader: tiktoken_loader.NewOfflineLoader()}
		tiktoken.SetBpeLoader(loader)
		e, err := tiktoken.GetEncoding("cl100k_base")
		if err == nil {
			enc = e
			cl100kRanks = loader.ranks
		}
	})
	return enc
}

func countText(e *tiktoken.Tiktoken, s string) int64 {
	if e == enc && len(cl100kRanks) == 100256 {
		if n, ok := shortTokenCount(s, cl100kRanks); ok {
			return n
		}
	}
	return int64(len(e.Encode(s, nil, nil)))
}

// Share the already embedded, immutable vocabulary. Only the offline loader
// can populate it; no request text, token sequences or offsets are cached.
type vocabularyLoader struct {
	tiktoken.BpeLoader
	ranks map[string]int
}

func (l *vocabularyLoader) LoadTiktokenBpe(file string) (map[string]int, error) {
	ranks, err := l.BpeLoader.LoadTiktokenBpe(file)
	if err == nil && path.Base(file) == "cl100k_base.tiktoken" {
		l.ranks = ranks
	}
	return ranks, err
}

// Count only; the original tokenizer remains authoritative for unusual
// inputs. Keep this subset in lockstep with the cl100k pattern in the pinned
// dependency. A change of vocabulary or splitting rules requires a new
// differential test run.
func shortTokenCount(text string, ranks map[string]int) (int64, bool) {
	if len(text) > hybridTokenFastThreshold || strings.Contains(text, "'") || !utf8.ValidString(text) {
		return 0, false
	}
	var total int64
	for len(text) > 0 {
		size := ordinaryPieceBytes(text)
		piece := text[:size]
		text = text[size:]
		if _, known := ranks[piece]; known {
			total++
		} else if size <= maxCountedPiece {
			total += mergedTokens(piece, ranks)
		} else {
			return 0, false
		}
	}
	return total, true
}

// Apostrophes are excluded before entry. Match one ordinary piece in
// priority order: letters with an optional prefix, numbers, punctuation,
// then whitespace. Widths are byte offsets into immutable UTF-8.
func ordinaryPieceBytes(s string) int {
	first, n := utf8.DecodeRuneInString(s)
	if unicode.IsNumber(first) {
		for digits := 1; digits < 3 && n < len(s); digits++ {
			next, width := utf8.DecodeRuneInString(s[n:])
			if !unicode.IsNumber(next) {
				break
			}
			n += width
		}
		return n
	}
	next, _ := utf8.DecodeRuneInString(s[n:])
	if unicode.IsLetter(first) || first != '\r' && first != '\n' && unicode.IsLetter(next) {
		for n < len(s) {
			r, width := utf8.DecodeRuneInString(s[n:])
			if !unicode.IsLetter(r) {
				break
			}
			n += width
		}
		return n
	}
	if !unicode.IsSpace(first) || first == ' ' && n < len(s) && isMarkOrSymbol(next) {
		for n < len(s) {
			r, width := utf8.DecodeRuneInString(s[n:])
			if !isMarkOrSymbol(r) {
				break
			}
			n += width
		}
		for n < len(s) && (s[n] == '\r' || s[n] == '\n') {
			n++
		}
		return n
	}
	// A whitespace run ends at its last line break if present. Otherwise
	// leave its last rune for the following piece, except at end of input.
	line, last := 0, 0
	n = 0
	for n < len(s) {
		r, width := utf8.DecodeRuneInString(s[n:])
		if !unicode.IsSpace(r) {
			break
		}
		last = n
		n += width
		if r == '\r' || r == '\n' {
			line = n
		}
	}
	if line > 0 {
		return line
	}
	if n == len(s) || last == 0 {
		return n
	}
	return last
}

func isMarkOrSymbol(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsSpace(r)
}

// The fixed upper bound keeps the minimum scan off large unbroken text.
// Only the two pairs adjacent to a merge need a new dictionary lookup.
const maxCountedPiece = 64

func mergedTokens(piece string, ranks map[string]int) int64 {
	var edges [maxCountedPiece + 1]uint8
	var priority [maxCountedPiece]int
	n := len(piece)
	for i := 0; i <= n; i++ {
		edges[i] = uint8(i)
	}
	update := func(i int) {
		rank, ok := ranks[piece[edges[i-1]:edges[i+1]]]
		if !ok {
			rank = len(ranks)
		}
		priority[i] = rank
	}
	for i := 1; i < n; i++ {
		update(i)
	}
	for n > 1 {
		split, minimum := 0, len(ranks)
		for i := 1; i < n; i++ {
			if priority[i] < minimum {
				split, minimum = i, priority[i]
			}
		}
		if split == 0 {
			break
		}
		copy(edges[split:n], edges[split+1:n+1])
		copy(priority[split:n-1], priority[split+1:n])
		n--
		if split > 1 {
			update(split - 1)
		}
		if split < n {
			update(split)
		}
	}
	return int64(n)
}
