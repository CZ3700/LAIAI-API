package relay

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
)

// Gemini streams argument values by JSONPath, not by concatenating JSON
// bytes. A new call on the same candidate can start only after the prior
// one closes. The original native parts are still delivered verbatim.
type googleFragments struct {
	stream, project bool
	active          map[int]*googleStreamCall
	bytes, steps    int
	large           bool
}

type googleStreamCall struct {
	name, id, signature string
	root                map[string]any
	pending             string
	value               strings.Builder
}

func (f *googleFragments) charge(length int) error {
	// A JSON one-shot or probe has no fragment lifecycle or slot to release.
	if !f.stream {
		return errInvalidOutput
	}
	f.bytes += length
	if f.bytes > sseMaxEventBytes {
		return errEventTooLarge
	}
	if f.bytes > ordinaryEventBytes && !f.large {
		var gate frameGate
		if err := gate.takeLarge(); err != nil {
			return err
		}
		f.large = true
	}
	return nil
}

func (f *googleFragments) release() {
	if f.large {
		releaseLarge()
		f.large = false
	}
	f.active = nil
}

// Only concrete paths below an argument object are accepted. Array indices
// must be dense so that reconstruction never invents missing arguments.
func (f *googleFragments) put(node any, path string, value any, depth int) (any, bool) {
	f.steps++
	if depth > 32 || f.steps > 8192 {
		return nil, false
	}
	if path == "" {
		return value, true
	}
	switch path[0] {
	case '.':
		path = path[1:]
		end := strings.IndexAny(path, ".[")
		if end < 0 {
			end = len(path)
		}
		key := path[:end]
		if key == "" || strings.ContainsAny(key, "*?$@]\\'\"") || strings.IndexFunc(key, unicode.IsControl) >= 0 {
			return nil, false
		}
		obj, ok := node.(map[string]any)
		if node == nil {
			obj = map[string]any{}
		} else if !ok {
			return nil, false
		}
		prev, present := obj[key]
		if present && (end == len(path) || prev == nil) {
			return nil, false
		}
		child, ok := f.put(prev, path[end:], value, depth+1)
		if !ok {
			return nil, false
		}
		obj[key] = child
		return obj, true
	case '[':
		token, rest, ok := strings.Cut(path[1:], "]")
		if !ok || len(token) > 4 {
			return nil, false
		}
		idx, err := strconv.Atoi(token)
		if err != nil || idx < 0 || strconv.Itoa(idx) != token {
			return nil, false
		}
		list, ok := node.([]any)
		if (node != nil && !ok) || idx > len(list) {
			return nil, false
		}
		var prev any
		if idx < len(list) {
			prev = list[idx]
			if rest == "" || prev == nil {
				return nil, false
			}
		}
		child, ok := f.put(prev, rest, value, depth+1)
		if !ok {
			return nil, false
		}
		if idx == len(list) {
			list = append(list, child)
		} else {
			list[idx] = child
		}
		return list, true
	}
	return nil, false
}

func (f *googleFragments) argument(c *googleStreamCall, a map[string]any) bool {
	path := stringValue(a["jsonPath"])
	if !strings.HasPrefix(path, "$.") || len(path) > 1024 || c.pending != "" && path != c.pending {
		return false
	}
	more := false
	if v, present := a["willContinue"]; present {
		var ok bool
		more, ok = v.(bool)
		if !ok {
			return false
		}
	}
	var value any
	kind := ""
	for k, v := range a {
		if k == "jsonPath" || k == "willContinue" {
			continue
		}
		if kind != "" {
			return false
		}
		switch k {
		case "stringValue":
			if _, ok := v.(string); !ok {
				return false
			}
		case "numberValue":
			if _, ok := v.(json.Number); !ok {
				return false
			}
		case "boolValue":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "nullValue":
			if v != nil && v != "NULL_VALUE" {
				return false
			}
			v = nil
		default:
			return false
		}
		kind, value = k, v
	}
	if c.pending != "" || more {
		// A path without a value is the empty final string fragment
		// in Google's documented example. It cannot begin a new value.
		if kind != "stringValue" && (kind != "" || more) {
			return false
		}
		if kind == "stringValue" {
			c.value.WriteString(value.(string))
		}
		if more {
			c.pending = path
			return true
		}
		value = c.value.String()
		c.value.Reset()
		c.pending = ""
	} else if kind == "" {
		return false
	}
	_, ok := f.put(c.root, path[1:], value, 0)
	return ok
}

// fold returns a complete tool part, or nil while it is deliberately held.
// Non-streamed calls have already been separated by the caller.
func (f *googleFragments) fold(idx int, p, call map[string]any) (map[string]any, error) {
	if !f.stream || call == nil || googlePartFields(p) != 1 || p["error"] != nil {
		return nil, errInvalidOutput
	}
	for k, v := range p {
		switch k {
		case "functionCall":
		case "thoughtSignature", "thought_signature":
			if !nonblank(v) || p["thoughtSignature"] != nil && p["thought_signature"] != nil {
				return nil, errInvalidOutput
			}
		case "thought":
			if v != false {
				return nil, errInvalidOutput
			}
		default:
			return nil, errInvalidOutput
		}
	}
	for k := range call {
		switch k {
		case "name", "id", "partialArgs", "willContinue":
		default:
			return nil, errInvalidOutput
		}
	}
	more := false
	if v, present := call["willContinue"]; present {
		var ok bool
		more, ok = v.(bool)
		if !ok {
			return nil, errInvalidOutput
		}
	}
	c := f.active[idx]
	if c == nil {
		if !validGoogleCall(call) {
			return nil, errInvalidOutput
		}
		if f.active == nil {
			f.active = map[int]*googleStreamCall{}
		}
		c = &googleStreamCall{name: stringValue(call["name"]), id: stringValue(call["id"]), root: map[string]any{}}
		f.active[idx] = c
	} else {
		if name, present := call["name"]; present && name != c.name {
			return nil, errInvalidOutput
		}
		if id, present := call["id"]; present && (id != c.id || c.id == "") {
			return nil, errInvalidOutput
		}
	}
	sig := stringValue(p["thoughtSignature"])
	if sig == "" {
		sig = stringValue(p["thought_signature"])
	}
	if sig != "" {
		if c.signature != "" && sig != c.signature {
			return nil, errInvalidOutput
		}
		c.signature = sig
	}
	if raw, ok := call["partialArgs"]; ok {
		args, ok := raw.([]any)
		if !ok || len(args) == 0 {
			return nil, errInvalidOutput
		}
		for _, a := range args {
			arg, _ := a.(map[string]any)
			if !f.argument(c, arg) {
				return nil, errInvalidOutput
			}
		}
	}
	if more {
		return nil, nil
	}
	if c.pending != "" {
		return nil, errInvalidOutput
	}
	delete(f.active, idx)
	fn := map[string]any{"name": c.name, "args": c.root}
	if c.id != "" {
		fn["id"] = c.id
	}
	out := map[string]any{"functionCall": fn}
	if c.signature != "" {
		out["thoughtSignature"] = c.signature
	}
	return out, nil
}
