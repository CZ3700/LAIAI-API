package forward

// Adapter mappings are data, never templates or expressions. The compiled plan
// owns its paths. An application owns its output, including nested JSON values.
import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const MaxAdapterMetadata = 1 << 20

var (
	ErrMapping = errors.New("adapter: invalid field mapping")
	fieldName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
)

// ValidateAdapterObject accepts exactly one bounded object. Rejecting duplicate
// keys is important here: a signature, JS and Go must all refer to the same
// operation, the same model and the same values.
func ValidateAdapterObject(raw []byte) error {
	if len(raw) == 0 || len(raw) > MaxAdapterMetadata || !utf8.Valid(raw) {
		return ErrMapping
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	token, err := d.Token()
	if err != nil || token != json.Delim('{') || !consumeObject(d, 1, true) {
		return ErrMapping
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrMapping
	}
	return nil
}

func DecodeAdapterJSON(raw []byte, dst any) error {
	if err := ValidateAdapterObject(raw); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(dst) != nil {
		return ErrMapping
	}
	return nil
}

func consumeObject(d *json.Decoder, depth int, object bool) bool {
	if depth > 32 {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		if object {
			tok, err := d.Token()
			key, ok := tok.(string)
			if err != nil || !ok || len(key) > 256 {
				return false
			}
			name := strings.ToLower(key)
			if seen[name] {
				return false
			}
			seen[name] = true
		}
		tok, err := d.Token()
		if err != nil {
			return false
		}
		if delim, ok := tok.(json.Delim); ok && !consumeObject(d, depth+1, delim == '{') {
			return false
		}
	}
	_, err := d.Token()
	return err == nil
}

type fieldRule struct {
	Path     string            `json:"path"`
	Type     string            `json:"type"`
	Optional bool              `json:"optional"`
	Nullable bool              `json:"nullable"`
	Enum     map[string]string `json:"enum"`
	Const    json.RawMessage   `json:"const"`
}
type assignment struct {
	fieldRule
	key      string
	from, to []string
}
type Mapping struct{ steps []assignment }

// Protected fields belong to the gateway. Model values may be read for
// encoding, but must never be manufactured, deleted or remapped by an enum.
func allowedPath(path string) ([]string, bool) {
	parts := strings.Split(path, ".")
	if len(parts) > 8 {
		return nil, false
	}
	for _, part := range parts {
		if !fieldName.MatchString(part) {
			return nil, false
		}
		switch strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(part)) {
		case "proto", "constructor", "prototype", "organization", "organizationid", "org", "orgid", "userid", "apikey", "apikeyid", "authorization", "cookie", "accesstoken", "refreshtoken", "secret", "password", "headers", "credential", "credentialid", "baseurl", "endpoint", "method", "path", "channelid", "channelconfigid", "provider", "adapterversion", "sessionid", "previousresponseid", "parentid", "binding", "state", "callbackurl", "modelauthorization", "projectid":
			return nil, false
		}
	}
	return parts, true
}

// CompileMapping treats the left-hand name as the canonical field. In input
// plans it is read from the request. In output plans it is the only write
// target. The short form {"text":"result.text"} is a required, direct copy.
func CompileMapping(raw []byte, output bool) (*Mapping, error) {
	var fields map[string]json.RawMessage
	if DecodeAdapterJSON(raw, &fields) != nil || len(fields) == 0 || len(fields) > 96 {
		return nil, ErrMapping
	}
	plan := &Mapping{}
	for key, encoded := range fields {
		src, ok := allowedPath(key)
		if !ok {
			return nil, ErrMapping
		}
		a := assignment{key: key}
		if json.Unmarshal(encoded, &a.Path) != nil {
			if DecodeAdapterJSON(encoded, &a.fieldRule) != nil {
				return nil, ErrMapping
			}
		}
		dst, ok := allowedPath(a.Path)
		if !ok {
			return nil, ErrMapping
		}
		a.from, a.to = src, dst
		if output {
			a.from, a.to = dst, src
		}
		switch a.Type {
		case "", "string", "integer", "number", "bool", "object", "array":
		default:
			return nil, ErrMapping
		}
		if len(a.Enum) > 128 || (a.Enum != nil && (len(a.Enum) == 0 || (a.Type != "" && a.Type != "string"))) {
			return nil, ErrMapping
		}
		if slices.ContainsFunc(a.to, modelPath) && (output || key != "model") {
			return nil, ErrMapping
		}
		if key == "model" && (output || a.Optional || a.Nullable || a.Enum != nil || a.Const != nil || (a.Type != "" && a.Type != "string")) {
			return nil, ErrMapping
		}
		// A task or media reference can be renamed, never normalized or manufactured.
		if output && (key == "task_id" || key == "result_ref") && (a.Enum != nil || a.Nullable || a.Type != "" && a.Type != "string") {
			return nil, ErrMapping
		}
		if a.Const != nil {
			if output || a.Optional || a.Enum != nil || !a.valid(a.constant()) {
				return nil, ErrMapping
			}
		}
		for _, old := range plan.steps {
			if overlappingPaths(a.to, old.to) || output && overlappingPaths(a.from, old.from) {
				return nil, ErrMapping
			}
		}
		plan.steps = append(plan.steps, a)
	}
	return plan, nil
}

func overlappingPaths(a, b []string) bool {
	for i := 0; i < min(len(a), len(b)); i++ {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

func modelPath(s string) bool {
	switch strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(s)) {
	case "model", "modelid", "modelname", "deployment", "deploymentid":
		return true
	}
	return false
}

// WithSchema narrows the source of every copy to a known canonical field.
// Vendor-specific constants are data from the signed declaration only. They
// cannot claim a canonical field or smuggle a nested model or auth object.
func (m *Mapping) WithSchema(types map[string]string) (*Mapping, error) {
	if m == nil {
		return nil, ErrMapping
	}
	out := &Mapping{steps: slices.Clone(m.steps)}
	for i := range out.steps {
		a := &out.steps[i]
		typ, known := types[a.key]
		if a.Const != nil {
			if known {
				return nil, ErrMapping
			}
			switch a.constant().(type) {
			case map[string]any, []any:
				return nil, ErrMapping
			}
			continue
		}
		if !known || (a.Type != "" && a.Type != typ) || (a.Enum != nil && typ != "string") {
			return nil, ErrMapping
		}
		a.Type = typ
	}
	return out, nil
}

func (a assignment) constant() any {
	var v any
	d := json.NewDecoder(bytes.NewReader(a.Const))
	d.UseNumber()
	_ = d.Decode(&v) // parsed and bounded at compile time
	return v
}

func (a assignment) valid(v any) bool {
	if v == nil {
		return a.Nullable
	}
	switch a.Type {
	case "string":
		_, ok := v.(string)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		_, e := n.Int64()
		return e == nil
	case "number":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		_, err := n.Float64()
		return err == nil
	case "stop":
		if _, ok := v.(string); ok {
			return true
		}
		items, ok := v.([]any)
		if !ok || len(items) > 4 {
			return false
		}
		for _, item := range items {
			if _, ok := item.(string); !ok {
				return false
			}
		}
		return true
	case "bool":
		_, ok := v.(bool)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	default:
		return true
	}
}

func readPath(obj map[string]any, path []string) (any, bool, error) {
	var v any = obj
	for _, key := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false, ErrMapping
		}
		v, ok = m[key]
		if !ok {
			return nil, false, nil
		}
	}
	return v, true, nil
}

func (m *Mapping) required(key string, direct bool) bool {
	if m != nil {
		for _, a := range m.steps {
			if a.key == key {
				return !a.Optional && !a.Nullable && a.Const == nil && (!direct || a.Enum == nil)
			}
		}
	}
	return false
}

func (m *Mapping) RequiredDirect(key string) bool { return m.required(key, true) }
func (m *Mapping) Required(key string) bool       { return m.required(key, false) }

// SourceValue reads an unmodified value from its declared vendor path.
// Identity checks must compare against the wire input, before any transforms.
func (m *Mapping) SourceValue(obj map[string]any, key string) (any, bool) {
	for _, step := range m.steps {
		if step.key == key && step.Const == nil && step.Enum == nil {
			v, ok, err := readPath(obj, step.from)
			return v, ok && err == nil
		}
	}
	return nil, false
}

func (m *Mapping) Accepts(key string) bool {
	if m != nil {
		for _, a := range m.steps {
			if a.key == key && a.Const == nil {
				return true
			}
		}
	}
	return false
}

// EncodedValue reads a model or other canonical input back from encoded
// data. A script may transform the payload, never switch the approved model.
func (m *Mapping) EncodedValue(obj map[string]any, key string) (any, bool) {
	if m != nil {
		for _, a := range m.steps {
			if a.key == key {
				v, ok, err := readPath(obj, a.to)
				return v, ok && err == nil
			}
		}
	}
	return nil, false
}

func (m *Mapping) Apply(src map[string]any) (map[string]any, error) {
	if m == nil {
		return nil, ErrMapping
	}
	raw, e := json.Marshal(src)
	var input map[string]any
	if e != nil || DecodeAdapterJSON(raw, &input) != nil {
		return nil, ErrMapping
	}
	out := map[string]any{}
	for _, a := range m.steps {
		var v any
		if a.Const != nil {
			v = a.constant()
		} else {
			value, found, err := readPath(input, a.from)
			if err != nil {
				return nil, ErrMapping
			}
			if !found {
				if a.Optional {
					continue
				}
				return nil, ErrMapping
			}
			v = value
		}
		if !a.valid(v) {
			return nil, ErrMapping
		}
		if a.Enum != nil && v != nil {
			name, ok := v.(string)
			mapped, known := a.Enum[name]
			if !ok || !known {
				return nil, ErrMapping
			}
			v = mapped
		}
		dst := out
		for _, part := range a.to[:len(a.to)-1] {
			if dst[part] == nil {
				dst[part] = map[string]any{}
			}
			dst = dst[part].(map[string]any)
		}
		dst[a.to[len(a.to)-1]] = v
	}
	if b, err := json.Marshal(out); err != nil || len(b) > MaxAdapterMetadata {
		return nil, ErrMapping
	}
	return out, nil
}

// Fixture builds only synthetic vendor output from canonical examples. It
// reverses the compiled field paths and enum names without consulting a URL.
func (m *Mapping) Fixture(canonical map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, step := range m.steps {
		v, ok := canonical[step.key]
		if !ok {
			if !step.Optional {
				return nil, ErrMapping
			}
			continue
		}
		if step.Enum != nil {
			found := false
			value := v
			for src, dst := range step.Enum {
				if dst == value {
					if found {
						return nil, ErrMapping
					}
					found = true
					v = src
				}
			}
			if !found {
				return nil, ErrMapping
			}
		}
		dst := out
		for _, name := range step.from[:len(step.from)-1] {
			if dst[name] == nil {
				dst[name] = map[string]any{}
			}
			child, ok := dst[name].(map[string]any)
			if !ok {
				return nil, ErrMapping
			}
			dst = child
		}
		key := step.from[len(step.from)-1]
		if _, exists := dst[key]; exists {
			return nil, ErrMapping
		}
		dst[key] = v
	}
	return out, nil
}

// CheckEncoded requires the returned payload to satisfy the signed field
// contract. Power to transform content does not confer power to select a
// different model, quantity, limit, media reference, or stream mode.
func (m *Mapping) CheckEncoded(before, after map[string]any) error {
	if !sameObjectKeys(before, after) {
		return ErrMapping
	}
	for _, step := range m.steps {
		value, present, e := readPath(after, step.to)
		if e != nil {
			return ErrMapping
		}
		if !present {
			if step.Optional {
				continue
			}
			return ErrMapping
		}
		if !step.valid(value) {
			return ErrMapping
		}
		if step.key == "messages" || step.key == "prompt" {
			continue
		}
		prior, _, _ := readPath(before, step.to)
		left, _ := json.Marshal(prior)
		right, _ := json.Marshal(value)
		if !bytes.Equal(left, right) {
			return ErrMapping
		}
	}
	return nil
}

func sameObjectKeys(before, after map[string]any) bool {
	if len(before) != len(after) {
		return false
	}
	for name, raw := range before {
		value, ok := after[name]
		if !ok {
			return false
		}
		if original, isMap := raw.(map[string]any); isMap {
			changed, ok := value.(map[string]any)
			if !ok || !sameObjectKeys(original, changed) {
				return false
			}
		}
	}
	return true
}
