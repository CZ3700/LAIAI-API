package relay

import (
	"encoding/json"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/bytedance/sonic/ast"
)

// parseProtocolRequest has already decoded the complete body and checked
// its shape. Here we need byte-exact message boundaries for later conversion.
// The standard decoder remains the authority on ambiguous field names.
func chatMessageFragments(raw []byte, count int) []json.RawMessage {
	if len(raw) > hybridTokenFastThreshold && count > 0 && len(raw)/count >= 512 {
		if messages := largeChatFragments(raw, count); messages != nil {
			return messages
		}
	}
	var source struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(raw, &source) != nil {
		return nil
	}
	return source.Messages
}

// Borrow the buffer for the duration of iteration only. Copy just the
// selected fragments, never the surrounding tools, schema or data URLs.
func largeChatFragments(raw []byte, count int) []json.RawMessage {
	doc, err := sonic.GetWithOptions(raw, ast.SearchOptions{ValidateJSON: true})
	if err != nil {
		return nil
	}
	fields, err := doc.Properties()
	if err != nil {
		return nil
	}
	var field ast.Pair
	var result []json.RawMessage
	for fields.Next(&field) {
		if !strings.EqualFold(field.Key, "messages") {
			continue
		}
		if result != nil || field.Key != "messages" {
			return nil
		}
		values, err := field.Value.Values()
		if err != nil {
			return nil
		}
		result = make([]json.RawMessage, 0, count)
		var value ast.Node
		for values.Next(&value) {
			if !value.IsRaw() || len(result) == count {
				return nil
			}
			part, err := value.Raw()
			if err != nil {
				return nil
			}
			result = append(result, json.RawMessage(part))
		}
		if !field.Value.Valid() || len(result) != count {
			return nil
		}
	}
	if !doc.Valid() {
		return nil
	}
	return result
}
