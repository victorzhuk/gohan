// Package structured turns model text output into typed values and
// partial views over streamed deltas.
package structured

import (
	"encoding/json"
	"fmt"
	"reflect"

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

// strictObject rejects a document missing a required key or carrying an
// undeclared key against the strict schema derived for Out. A type without
// a top-level object schema skips the structural check.
func strictObject[Out any](acc string) error {
	t := reflect.TypeFor[Out]()
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	schema, err := NewToolSchema(true).Schema(t)
	if err != nil {
		return fmt.Errorf("parse structured output: %w: %s", types.ErrStructuredOutput, err)
	}
	rule, err := compileStrictSchema(schema)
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

// strictRule is the structural subset of a derived strict schema: required
// keys, declared properties, closed or map-typed objects and array items.
type strictRule struct {
	required []string
	props    map[string]*strictRule
	closed   bool
	extra    *strictRule
	items    *strictRule
}

func compileStrictSchema(schema json.RawMessage) (*strictRule, error) {
	var node map[string]any
	if err := json.Unmarshal(schema, &node); err != nil {
		return nil, err
	}
	return compileStrictNode(node)
}

func compileStrictNode(node map[string]any) (*strictRule, error) {
	r := &strictRule{}
	if req, ok := node["required"].([]any); ok {
		for _, v := range req {
			if s, ok := v.(string); ok {
				r.required = append(r.required, s)
			}
		}
	}
	if props, ok := node["properties"].(map[string]any); ok {
		r.props = make(map[string]*strictRule, len(props))
		for name, p := range props {
			pm, ok := p.(map[string]any)
			if !ok {
				continue
			}
			child, err := compileStrictNode(pm)
			if err != nil {
				return nil, err
			}
			r.props[name] = child
		}
	}
	switch ap := node["additionalProperties"].(type) {
	case bool:
		r.closed = !ap
	case map[string]any:
		child, err := compileStrictNode(ap)
		if err != nil {
			return nil, err
		}
		r.extra = child
	}
	if items, ok := node["items"].(map[string]any); ok {
		child, err := compileStrictNode(items)
		if err != nil {
			return nil, err
		}
		r.items = child
	}
	return r, nil
}

func (r *strictRule) check(v any, path string) error {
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
