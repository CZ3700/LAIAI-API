package migrate

import "strings"

// A lexical splitter, not a SQL rewriter. All content inside a quoted
// literal or function body goes to the database verbatim. Malformed quotes
// are left for the database to reject within the migration transaction.
func splitStatements(src string) []string {
	var result []string
	var stmt strings.Builder
	flush := func() {
		if s := strings.TrimSpace(stmt.String()); s != "" {
			result = append(result, s)
		}
		stmt.Reset()
	}
	for i := 0; i < len(src); {
		rest := src[i:]
		switch {
		case strings.HasPrefix(rest, "--"):
			n := strings.IndexByte(rest, '\n')
			if n < 0 {
				i = len(src)
			} else {
				i += n + 1
			}
			stmt.WriteByte('\n')
		case strings.HasPrefix(rest, "/*"):
			start := i
			i += 2
			depth := 1
			for i < len(src) && depth > 0 {
				switch {
				case strings.HasPrefix(src[i:], "/*"):
					depth++
					i += 2
				case strings.HasPrefix(src[i:], "*/"):
					depth--
					i += 2
				default:
					i++
				}
			}
			if depth != 0 {
				stmt.WriteString(src[start:i])
			} else {
				stmt.WriteByte(' ')
			}
		case src[i] == ';':
			flush()
			i++
		case src[i] == '\'' || src[i] == '"':
			quote := src[i]
			start := i
			escaped := quote == '\'' && i > 0 && (src[i-1] == 'E' || src[i-1] == 'e') && (i == 1 || !identifier(src[i-2]))
			i++
			for i < len(src) {
				if escaped && src[i] == '\\' && i+1 < len(src) {
					i += 2
					continue
				}
				if src[i] != quote {
					i++
					continue
				}
				i++
				if i >= len(src) || src[i] != quote {
					break
				}
				i++
			}
			stmt.WriteString(src[start:i])
		case src[i] == '$' && (i == 0 || !identifier(src[i-1])):
			end := i + 1
			for end < len(src) && identifier(src[end]) {
				end++
			}
			if end == len(src) || src[end] != '$' || src[i+1] >= '0' && src[i+1] <= '9' {
				stmt.WriteByte('$')
				i++
				continue
			}
			tag := src[i : end+1]
			end++
			match := strings.Index(src[end:], tag)
			if match < 0 {
				end = len(src)
			} else {
				end += match + len(tag)
			}
			stmt.WriteString(src[i:end])
			i = end
		default:
			stmt.WriteByte(src[i])
			i++
		}
	}
	flush()
	return result
}

func identifier(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 128
}
