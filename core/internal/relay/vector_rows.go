package relay

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/bytedance/sonic"
	"github.com/bytedance/sonic/ast"
)

// largeVectorRows reads raw fields from the already validated "data"
// array without decoding every component a second time. Return nil for
// anything outside the ordinary row shape so encoding/json keeps its
// original handling of extra fields, escapes and duplicate keys.
func largeVectorRows(data json.RawMessage, count int) []retrievalObject {
	if len(data) < 8192 || count < 1 || count > 2048 || data[0] != '[' ||
		bytes.IndexByte(data, '\\') >= 0 || !utf8.Valid(data) {
		return nil
	}
	doc, err := sonic.GetWithOptions(data, ast.SearchOptions{})
	if err != nil {
		return nil
	}
	values, err := doc.Values()
	if err != nil {
		return nil
	}
	remaining := data[1:]
	rows := make([]retrievalObject, 0, count)
	var value ast.Node
	for values.Next(&value) {
		if len(rows) == count {
			return nil
		}
		fields, err := value.Properties()
		if err != nil {
			return nil
		}
		row := make(retrievalObject, 3)
		var field ast.Pair
		for fields.Next(&field) {
			if row[field.Key] != nil || !field.Value.IsRaw() {
				return nil
			}
			part, err := field.Value.Raw()
			if err != nil {
				return nil
			}
			switch field.Key {
			case "index", "object":
				row[field.Key] = json.RawMessage(part)
			case "embedding":
				// Reuse only an exact match for the next array. Keep the
				// vector read-only and bound its capacity to the field.
				row[field.Key], remaining = consumeVectorArray(remaining, part)
				if row[field.Key] == nil {
					return nil
				}
			default:
				return nil
			}
		}
		if !value.Valid() || row["index"] == nil || row["embedding"] == nil {
			return nil
		}
		rows = append(rows, row)
	}
	if !doc.Valid() || len(rows) != count {
		return nil
	}
	return rows
}

// A large, unbatched float response is never retained outside parse and
// delivery. Keep its data slice read-only. The standard library validates
// the complete document first, exactly as it does for the normal decoder.
func largeVectorObject(raw []byte) retrievalObject {
	if len(raw) < 8192 || raw[0] != '{' || bytes.IndexByte(raw, '\\') >= 0 || !utf8.Valid(raw) || !json.Valid(raw) {
		return nil
	}
	doc, err := sonic.GetWithOptions(raw, ast.SearchOptions{})
	if err != nil {
		return nil
	}
	fields, err := doc.Properties()
	if err != nil {
		return nil
	}
	obj := make(retrievalObject, 5)
	var field ast.Pair
	for fields.Next(&field) {
		if obj[field.Key] != nil || !field.Value.IsRaw() {
			return nil
		}
		part, err := field.Value.Raw()
		if err != nil {
			return nil
		}
		switch field.Key {
		case "data":
			if len(part) < 8192 || part[0] != '[' {
				return nil
			}
			data, _ := consumeVectorArray(raw, part)
			if data == nil {
				return nil
			}
			obj["data"] = data
		case "object", "model", "usage", "model_version", "dimensions", "encoding_format":
			if len(part) > 4096 {
				return nil
			}
			obj[field.Key] = json.RawMessage(part)
		default:
			return nil
		}
	}
	if !doc.Valid() || obj["data"] == nil {
		return nil
	}
	return obj
}

// A matching substring proves both the start and extent. Avoid converting
// the multi-kilobyte array to another owned byte slice.
func consumeVectorArray(b []byte, raw string) (json.RawMessage, []byte) {
	if len(raw) < 2 || raw[0] != '[' {
		return nil, nil
	}
	start := bytes.IndexByte(b, '[')
	if start < 0 || len(raw) > len(b)-start {
		return nil, nil
	}
	end := start + len(raw)
	if string(b[start:end]) != raw {
		return nil, nil
	}
	return b[start:end:end], b[end:]
}
