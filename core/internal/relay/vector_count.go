package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strconv"
	"strings"
)

// A Base64 embedding is a sequence of little-endian float32s. The decoded
// byte count alone cannot detect NaN and infinity. JSON null would silently
// decode as float32(0), so reject it explicitly as well.
func vectorDimension(raw json.RawMessage, encoding string) int {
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
	// Keep JSON's numeric grammar (ParseFloat alone accepts Inf, hex,
	// underscores and leading '+'). No valid float contains a comma.
	// Non-scalar values fail conversion, including null and nested arrays.
	if raw[0] != '[' || !json.Valid(raw) {
		return 0
	}
	const space = " \t\r\n"
	raw = bytes.TrimRight(raw, space)
	count := 0
	for part := range bytes.SplitSeq(raw[1:len(raw)-1], []byte{','}) {
		if _, err := strconv.ParseFloat(string(bytes.Trim(part, space)), 32); err != nil {
			return 0
		}
		count++
	}
	return count
}
