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
				start := bytes.IndexByte(remaining, '[')
				if start < 0 || len(part) > len(remaining)-start {
					return nil
				}
				end := start + len(part)
				if string(remaining[start:end]) != part {
					return nil
				}
				row[field.Key] = remaining[start:end:end]
				remaining = remaining[end:]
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
