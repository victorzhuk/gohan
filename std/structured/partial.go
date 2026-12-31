// Package structured turns model text output into typed values and
// partial views over streamed deltas.
package structured

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
)

// PartialValue is the deep-partial view: containers closed, values unvalidated.
type PartialValue map[string]any

// Partial parses the accumulated text into the declared type and validates
// it. A document that does not parse as Out, or a value outside the rules
// the type declares, fails with ErrStructuredOutput; the value never
// reaches the caller.
func Partial[Out any](acc string) (Out, error) {
	var out Out
	if err := strictObject[Out](acc); err != nil {
		return out, err
	}
	if err := json.Unmarshal([]byte(acc), &out); err != nil {
		return out, fmt.Errorf("parse structured output: %w: %s", types.ErrStructuredOutput, err)
	}
	if err := Validate(out); err != nil {
		var zero Out
		return zero, err
	}
	return out, nil
}

// strictObject rejects a document missing a required key, carrying an
// undeclared key or replacing a non-nullable node with null. The derived
// shape is applied recursively to structs and to supported slice, array
// and map destinations; nullable pointer nodes accept null. Scalar roots
// and untyped collections skip the structural check, while a declared
// shape that cannot be compiled fails closed.
func strictObject[Out any](acc string) error {
	root := reflect.TypeFor[Out]()
	t := root
	for depth := 0; t.Kind() == reflect.Pointer; depth++ {
		if depth >= maxStrictDepth {
			return fmt.Errorf("parse structured output: %w: schema: exceeds maximum nesting depth %d", types.ErrStructuredOutput, maxStrictDepth)
		}
		t = t.Elem()
	}
	if t == reflect.TypeFor[json.RawMessage]() {
		return nil
	}
	switch t.Kind() {
	case reflect.Struct:
	case reflect.Slice, reflect.Array, reflect.Map:
		if untypedCollection(t) {
			return nil
		}
	default:
		return nil
	}
	rule, err := compileStrictType(root, 0)
	if err != nil {
		return fmt.Errorf("parse structured output: %w: %s", types.ErrStructuredOutput, err)
	}
	var doc any
	if err := json.Unmarshal([]byte(acc), &doc); err != nil {
		return fmt.Errorf("parse structured output: %w: %s", types.ErrStructuredOutput, err)
	}
	if err := rule.check(doc, "$"); err != nil {
		return fmt.Errorf("parse structured output: %w: %s", types.ErrStructuredOutput, err)
	}
	return nil
}

// untypedCollection reports whether a collection carries no declared shape
// because its values reach an empty interface without passing a struct.
func untypedCollection(t reflect.Type) bool {
	for depth := 0; t != nil; depth++ {
		if depth > maxStrictDepth {
			return false
		}
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			t = t.Elem()
		case reflect.Interface:
			return t.NumMethod() == 0
		default:
			return false
		}
	}
	return false
}

// maxStrictDepth bounds the strict shape walker across pointers, containers
// and struct fields. It mirrors the schema builder's nesting bound so a
// recursive destination stops instead of walking forever.
const maxStrictDepth = 4

func compileStrictType(t reflect.Type, depth int) (*strictRule, error) {
	if depth > maxStrictDepth {
		return nil, fmt.Errorf("schema: exceeds maximum nesting depth %d", maxStrictDepth)
	}
	if t == reflect.TypeFor[json.RawMessage]() {
		return nil, fmt.Errorf("schema: untyped %s", t)
	}
	if t.Kind() == reflect.Pointer {
		rule, err := compileStrictType(t.Elem(), depth+1)
		if err != nil {
			return nil, err
		}
		rule.nullable = true
		return rule, nil
	}
	switch t.Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return &strictRule{}, nil
	case reflect.Struct:
		r := &strictRule{closed: true, props: map[string]*strictRule{}}
		for i := range t.NumField() {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name := jsonTagName(f)
			if name == "-" {
				continue
			}
			if name == "" {
				name = f.Name
			}
			child, err := compileStrictType(f.Type, depth+1)
			if err != nil {
				return nil, err
			}
			r.props[name] = child
			if !strings.Contains(f.Tag.Get("json"), ",omitempty") {
				r.required = append(r.required, name)
			}
		}
		return r, nil
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return &strictRule{}, nil
		}
		elem, err := compileStrictType(t.Elem(), depth+1)
		if err != nil {
			return nil, err
		}
		return &strictRule{items: elem}, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("schema: map keys must be string, got %s", t.Key())
		}
		elem, err := compileStrictType(t.Elem(), depth+1)
		if err != nil {
			return nil, err
		}
		return &strictRule{extra: elem}, nil
	default:
		return nil, fmt.Errorf("schema: unsupported type %s", t)
	}
}

// strictRule is the structural subset of a derived strict schema: required
// keys, declared properties, closed or map-typed objects and array items.
type strictRule struct {
	required []string
	props    map[string]*strictRule
	closed   bool
	extra    *strictRule
	items    *strictRule
	nullable bool
}

func (r *strictRule) check(v any, path string) error {
	if v == nil {
		if r.nullable {
			return nil
		}
		return fmt.Errorf("%s: unexpected null", path)
	}
	switch v := v.(type) {
	case map[string]any:
		for _, key := range r.required {
			if _, ok := v[key]; !ok {
				return fmt.Errorf("%s.%s: missing required key", path, key)
			}
		}
		for key, val := range v {
			if child := r.props[key]; child != nil {
				if err := child.check(val, path+"."+key); err != nil {
					return err
				}
				continue
			}
			switch {
			case r.closed:
				return fmt.Errorf("%s.%s: undeclared key", path, key)
			case r.extra != nil:
				if err := r.extra.check(val, path+"."+key); err != nil {
					return err
				}
			}
		}
	case []any:
		if r.items != nil {
			for i, el := range v {
				if err := r.items.check(el, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// PartialView parses the accumulated text into an unvalidated deep-partial
// view. Text cut off mid-document is closed (unterminated strings and
// containers are terminated) so clients can render the object as it fills.
// A view is never validated, returned or stored as a complete value.
func PartialView(acc string) (PartialValue, error) {
	closed, ok := closePartial(acc)
	if !ok {
		return nil, fmt.Errorf("parse partial view: %w", types.ErrStructuredOutput)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(closed), &v); err != nil {
		return nil, fmt.Errorf("parse partial view: %w: %s", types.ErrStructuredOutput, err)
	}
	return PartialValue(v), nil
}

// closePartial terminates an unterminated string and closes open containers,
// dropping a dangling separator left by the cut.
func closePartial(s string) (string, bool) {
	var stack []byte
	inString, escaped := false, false
	for i := range len(s) {
		c := s[i]
		switch {
		case escaped:
			escaped = false
		case inString && c == '\\':
			escaped = true
		case inString && c == '"':
			inString = false
		case c == '"':
			inString = true
		case !inString && (c == '{' || c == '['):
			stack = append(stack, c)
		case !inString && (c == '}' || c == ']'):
			if len(stack) == 0 || (c == '}' && stack[len(stack)-1] != '{') || (c == ']' && stack[len(stack)-1] != '[') {
				return "", false
			}
			stack = stack[:len(stack)-1]
		}
	}

	out := s
	if !inString {
		end := len(s)
		for end > 0 {
			c := s[end-1]
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' || c == ':' {
				end--
				continue
			}
			break
		}
		out = s[:end]
	}
	if inString {
		out += `"`
	}
	if escaped {
		// A trailing backslash escapes the quote just appended.
		out = out[:len(out)-2] + `\\` + `"`
	}
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == '{' {
			out += "}"
		} else {
			out += "]"
		}
	}
	return out, true
}
