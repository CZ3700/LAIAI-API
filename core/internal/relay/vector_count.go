package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strconv"
	"strings"
)

// decodedVectorDimension only takes complete values from the validated JSON
// response. A Base64 embedding is a sequence of little-endian float32s. The decoded
// byte count alone cannot detect NaN and infinity. JSON null would silently
// decode as float32(0), so reject it explicitly as well.
func decodedVectorDimension(raw json.RawMessage, encoding string) int {
	if len(raw) == 0 {
		return 0
	}
	if encoding == "base64" {
		var s string
		if json.Unmarshal(raw, &s) != nil || len(s) == 0 || strings.ContainsAny(s, "\r\n") {
			return 0
		}
		b, err := base64.StdEncoding.Strict().DecodeString(s)
		if err != nil || len(b)%4 != 0 {
			return 0
		}
		for i := 0; i < len(b); i += 4 {
			bits := binary.LittleEndian.Uint32(b[i:])
			if bits&0x7f800000 == 0x7f800000 {
				return 0
			}
		}
		return len(b) / 4
	}
	if raw[0] != '[' {
		return 0
	}
	const space = " \t\r\n"
	raw = bytes.TrimRight(raw, space)
	if len(raw) < 3 || raw[len(raw)-1] != ']' {
		return 0
	}
	count := 0
	for part := range bytes.SplitSeq(raw[1:len(raw)-1], []byte{','}) {
		// JSON grammar has been checked by encoding/json. Only numbers
		// start with a digit or '-'. Reject strings and containers at
		// their opening delimiter, before any embedded comma matters.
		part = bytes.Trim(part, space)
		if len(part) == 0 || part[0] != '-' && (part[0] < '0' || part[0] > '9') {
			return 0
		}
		// Without an exponent, at most 38 bytes guarantees |v| < 1e38.
		if len(part) > 38 || bytes.IndexByte(part, 'e') >= 0 || bytes.IndexByte(part, 'E') >= 0 {
			if _, err := strconv.ParseFloat(string(part), 32); err != nil {
				return 0
			}
		}
		count++
	}
	return count
}
