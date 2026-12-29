package adapterhost

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/laiai/laiai-next/core/internal/adapterhost/wire"
	"github.com/laiai/laiai-next/core/internal/forward"
)

func decodeReply(raw []byte, out *wire.Reply) error {
	if !compactReply(raw) {
		return forward.DecodeAdapterJSON(raw, out)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(out) != nil {
		return forward.ErrMapping
	}
	return nil
}

// compactReply recognizes a subset of the objects accepted by
// forward.ValidateAdapterObject. JSON syntax is always checked by the
// standard library. Anything outside this subset uses the full decoder.
func compactReply(raw []byte) bool {
	if len(raw) < 2 || len(raw) > min(4096, forward.MaxAdapterMetadata) || raw[0] != '{' ||
		bytes.IndexByte(raw, '\\') >= 0 || !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}

	// Without escapes, each quote starts or ends a literal. With no
	// whitespace between tokens, only a field name can end just before ':'.
	// Track a separate range of names for each open object or array.
	var starts [8]int
	var names [16]string
	depth, used := 0, 0
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case ' ', '\t', '\n', '\r':
			return false
		case '{', '[':
			if depth == len(starts) {
				return false
			}
			starts[depth] = used
			depth++
		case '}', ']':
			depth--
			used = starts[depth]
		case '"':
			first := i + 1
			i = first + bytes.IndexByte(raw[first:], '"')
			if raw[i+1] != ':' {
				continue
			}
			if i-first > 256 || used == len(names) {
				return false
			}
			name := strings.ToLower(string(raw[first:i]))
			if slices.Contains(names[starts[depth-1]:used], name) {
				return false
			}
			names[used] = name
			used++
		}
	}
	return true
}
