package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/google/jsonschema-go/jsonschema"
)

// ErrInvalid reports input that does not satisfy the schema.
var ErrInvalid = errors.New("mcp: input does not match the schema")

// Validate checks data against the 2020-12 JSON schema. An empty schema
// accepts anything; a malformed schema is an error, never a panic.
func Validate(schema json.RawMessage, data json.RawMessage) error {
	if len(schema) == 0 {
		return nil
	}
	var s *jsonschema.Schema
	if err := decodeExact(schema, &s); err != nil {
		return fmt.Errorf("mcp: invalid schema: %w", err)
	}
	if err := fixNumbers(schema, s); err != nil {
		return fmt.Errorf("mcp: invalid schema: %w", err)
	}
	resolved, err := s.Resolve(nil)
	if err != nil {
		return fmt.Errorf("mcp: invalid schema: %w", err)
	}
	var v any
	if len(data) > 0 {
		v, err = decodeValue(data)
		if err != nil {
			return err
		}
	}
	if err := resolved.Validate(v); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return nil
}

// decodeExact decodes one JSON value and rejects any trailing bytes; a
// second Decode is needed because More ignores a stray ] or }.
func decodeExact(data []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing data after the JSON value")
	}
	return nil
}

// fixNumbers rewrites const and enum leaves from the raw schema. The
// library's UnmarshalJSON re-parses value keywords with plain json.Unmarshal,
// which rounds integers past float64 precision, and each leaf is normalized
// with the same conversion as instances so both sides compare through the
// same big.Rat form. Resolve shares the decoded pointers, so the fix
// survives resolution.
func fixNumbers(raw json.RawMessage, s *jsonschema.Schema) error {
	var node any
	if err := decodeExact(raw, &node); err != nil {
		return err
	}
	return fixNode(node, s)
}

// fixNode pairs one schema object with its decoded schema; boolean schemas
// and malformed pairings hold no value keywords and stop the walk.
func fixNode(node any, s *jsonschema.Schema) error {
	obj, ok := node.(map[string]any)
	if !ok || s == nil {
		return nil
	}
	if c, ok := obj["const"]; ok {
		v, err := convertNumbers(c)
		if err != nil {
			return err
		}
		s.Const = &v
	}
	if e, ok := obj["enum"].([]any); ok {
		vals := make([]any, len(e))
		for i, el := range e {
			v, err := convertNumbers(el)
			if err != nil {
				return err
			}
			vals[i] = v
		}
		s.Enum = vals
	}
	for _, p := range []struct {
		raw    any
		schema *jsonschema.Schema
	}{
		{obj["items"], s.Items},
		{obj["additionalProperties"], s.AdditionalProperties},
		{obj["additionalItems"], s.AdditionalItems},
		{obj["contains"], s.Contains},
		{obj["unevaluatedItems"], s.UnevaluatedItems},
		{obj["unevaluatedProperties"], s.UnevaluatedProperties},
		{obj["propertyNames"], s.PropertyNames},
		{obj["contentSchema"], s.ContentSchema},
		{obj["not"], s.Not},
		{obj["if"], s.If},
		{obj["then"], s.Then},
		{obj["else"], s.Else},
	} {
		if err := fixNode(p.raw, p.schema); err != nil {
			return err
		}
	}
	for _, g := range []struct {
		raw    any
		schema map[string]*jsonschema.Schema
	}{
		{obj["$defs"], s.Defs},
		{obj["definitions"], s.Definitions},
		{obj["properties"], s.Properties},
		{obj["patternProperties"], s.PatternProperties},
		{obj["dependentSchemas"], s.DependentSchemas},
	} {
		if err := fixGroup(g.raw, g.schema); err != nil {
			return err
		}
	}
	for _, l := range []struct {
		raw    any
		schema []*jsonschema.Schema
	}{
		{obj["prefixItems"], s.PrefixItems},
		{obj["items"], s.ItemsArray},
		{obj["allOf"], s.AllOf},
		{obj["anyOf"], s.AnyOf},
		{obj["oneOf"], s.OneOf},
	} {
		if err := fixList(l.raw, l.schema); err != nil {
			return err
		}
	}
	return nil
}

func fixGroup(raw any, schemas map[string]*jsonschema.Schema) error {
	obj, ok := raw.(map[string]any)
	if !ok || schemas == nil {
		return nil
	}
	for name, child := range schemas {
		if err := fixNode(obj[name], child); err != nil {
			return err
		}
	}
	return nil
}

func fixList(raw any, schemas []*jsonschema.Schema) error {
	arr, ok := raw.([]any)
	if !ok || schemas == nil {
		return nil
	}
	for i, child := range schemas {
		if i >= len(arr) {
			return nil
		}
		if err := fixNode(arr[i], child); err != nil {
			return err
		}
	}
	return nil
}

// decodeValue decodes the instance and lowers json.Number to Go numeric
// types, because the validator classifies json.Number as a string in type
// checks while comparing bounds through big.Rat.
func decodeValue(data []byte) (any, error) {
	var v any
	if err := decodeExact(data, &v); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	v, err := convertNumbers(v)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return v, nil
}

// convertNumbers keeps the exact integer type when one exists and falls back
// to float64; numbers outside every Go range are refused the way the plain
// decode refused them, instead of surviving as json.Number and being
// classified as a string.
func convertNumbers(v any) (any, error) {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i, nil
		}
		if u, err := strconv.ParseUint(t.String(), 10, 64); err == nil {
			return u, nil
		}
		if f, err := t.Float64(); err == nil {
			return f, nil
		}
		return nil, fmt.Errorf("number out of range: %s", t)
	case map[string]any:
		for k, e := range t {
			c, err := convertNumbers(e)
			if err != nil {
				return nil, err
			}
			t[k] = c
		}
		return t, nil
	case []any:
		for i, e := range t {
			c, err := convertNumbers(e)
			if err != nil {
				return nil, err
			}
			t[i] = c
		}
		return t, nil
	default:
		return v, nil
	}
}
