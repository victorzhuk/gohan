package jev

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"unicode/utf8"
)

// schemaKeywords is the full vocabulary the derived schemas emit. Any
// other keyword is rejected at construction so no constraint is silently
// ignored.
var schemaKeywords = map[string]bool{
	"type":                 true,
	"description":          true,
	"enum":                 true,
	"minimum":              true,
	"maximum":              true,
	"minLength":            true,
	"maxLength":            true,
	"pattern":              true,
	"minItems":             true,
	"maxItems":             true,
	"minProperties":        true,
	"maxProperties":        true,
	"properties":           true,
	"required":             true,
	"additionalProperties": true,
	"items":                true,
}

// validateSchema checks the parsed schema shape and rejects keywords
// outside the enforced vocabulary.
func validateSchema(schema map[string]any, path string) error {
	for key, val := range schema {
		if !schemaKeywords[key] {
			return fmt.Errorf("%s: unsupported schema keyword %q", path, key)
		}
		switch key {
		case "properties":
			props, ok := val.(map[string]any)
			if !ok {
				return fmt.Errorf("%s: properties must be an object", path)
			}
			for name, raw := range props {
				sub, ok := raw.(map[string]any)
				if !ok {
					return fmt.Errorf("%s.%s: schema must be an object", path, name)
				}
				if err := validateSchema(sub, path+"."+name); err != nil {
					return err
				}
			}
		case "items":
			sub, ok := val.(map[string]any)
			if !ok {
				return fmt.Errorf("%s: items must be a schema object", path)
			}
			if err := validateSchema(sub, path+"[]"); err != nil {
				return err
			}
		case "additionalProperties":
			if sub, ok := val.(map[string]any); ok {
				if err := validateSchema(sub, path); err != nil {
					return err
				}
			}
		case "pattern":
			p, ok := val.(string)
			if !ok {
				return fmt.Errorf("%s: pattern must be a string", path)
			}
			if _, err := regexp.Compile(p); err != nil {
				return fmt.Errorf("%s: invalid pattern: %w", path, err)
			}
		case "minimum", "maximum", "minLength", "maxLength",
			"minItems", "maxItems", "minProperties", "maxProperties":
			if _, ok := numberRat(val); !ok {
				return fmt.Errorf("%s: %s must be a number", path, key)
			}
		case "required":
			if _, ok := val.([]any); !ok {
				return fmt.Errorf("%s: required must be an array", path)
			}
		case "enum":
			if _, ok := val.([]any); !ok {
				return fmt.Errorf("%s: enum must be an array", path)
			}
		}
	}
	return nil
}

// schemaMatch checks a decoded answer value against the derived schema's
// vocabulary: type, enum, numeric bounds, string length and pattern,
// container count bounds, required, properties, additionalProperties and
// items. An unknown object member or a missing required member is a
// mismatch.
func schemaMatch(schema map[string]any, v any, path string) error {
	if want, ok := schema["type"].(string); ok && !typeMatches(want, v) {
		return fmt.Errorf("%s: expected %s, got %s", path, want, jsonTypeName(v))
	}
	if enum, ok := schema["enum"].([]any); ok && !enumContains(enum, v) {
		return fmt.Errorf("%s: not one of the enumerated values", path)
	}
	switch val := v.(type) {
	case map[string]any:
		return matchObject(schema, val, path)
	case []any:
		return matchArray(schema, val, path)
	case string:
		return matchString(schema, val, path)
	case json.Number:
		return matchNumber(schema, val, path)
	}
	return nil
}

func matchObject(schema map[string]any, obj map[string]any, path string) error {
	if err := checkCountBounds(schema, path, "properties", len(obj), "minProperties", "maxProperties"); err != nil {
		return err
	}
	if required, ok := schema["required"].([]any); ok {
		for _, name := range required {
			member, ok := name.(string)
			if !ok {
				continue
			}
			if _, present := obj[member]; !present {
				return fmt.Errorf("%s: missing required member %q", path, member)
			}
		}
	}
	props, _ := schema["properties"].(map[string]any)
	additional := schema["additionalProperties"]
	for name, member := range obj {
		if prop, ok := props[name].(map[string]any); ok {
			if err := schemaMatch(prop, member, path+"."+name); err != nil {
				return err
			}
			continue
		}
		switch extra := additional.(type) {
		case bool:
			if !extra {
				return fmt.Errorf("%s: unknown member %q", path, name)
			}
		case map[string]any:
			if err := schemaMatch(extra, member, path+"."+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func matchArray(schema map[string]any, arr []any, path string) error {
	if err := checkCountBounds(schema, path, "items", len(arr), "minItems", "maxItems"); err != nil {
		return err
	}
	items, ok := schema["items"].(map[string]any)
	if !ok {
		return nil
	}
	for i, elem := range arr {
		if err := schemaMatch(items, elem, fmt.Sprintf("%s[%d]", path, i)); err != nil {
			return err
		}
	}
	return nil
}

func matchString(schema map[string]any, s, path string) error {
	if err := checkCountBounds(schema, path, "length", utf8.RuneCountInString(s), "minLength", "maxLength"); err != nil {
		return err
	}
	if pattern, ok := schema["pattern"].(string); ok {
		matched, err := regexp.MatchString(pattern, s)
		if err != nil {
			return fmt.Errorf("%s: invalid pattern: %v", path, err)
		}
		if !matched {
			return fmt.Errorf("%s: does not match pattern %q", path, pattern)
		}
	}
	return nil
}

func matchNumber(schema map[string]any, num json.Number, path string) error {
	got, ok := new(big.Rat).SetString(num.String())
	if !ok {
		return fmt.Errorf("%s: invalid numeric value %q", path, num)
	}
	if raw, ok := schema["minimum"]; ok {
		bound, ok := numberRat(raw)
		if !ok {
			return fmt.Errorf("%s: minimum is not numeric", path)
		}
		if got.Cmp(bound) < 0 {
			return fmt.Errorf("%s: %s is below the minimum", path, num)
		}
	}
	if raw, ok := schema["maximum"]; ok {
		bound, ok := numberRat(raw)
		if !ok {
			return fmt.Errorf("%s: maximum is not numeric", path)
		}
		if got.Cmp(bound) > 0 {
			return fmt.Errorf("%s: %s is above the maximum", path, num)
		}
	}
	return nil
}

func checkCountBounds(schema map[string]any, path, what string, n int, minKey, maxKey string) error {
	value := big.NewRat(int64(n), 1)
	if raw, ok := schema[minKey]; ok {
		bound, ok := numberRat(raw)
		if !ok {
			return fmt.Errorf("%s: %s is not numeric", path, minKey)
		}
		if value.Cmp(bound) < 0 {
			return fmt.Errorf("%s: %s %d is below %s", path, what, n, minKey)
		}
	}
	if raw, ok := schema[maxKey]; ok {
		bound, ok := numberRat(raw)
		if !ok {
			return fmt.Errorf("%s: %s is not numeric", path, maxKey)
		}
		if value.Cmp(bound) > 0 {
			return fmt.Errorf("%s: %s %d is above %s", path, what, n, maxKey)
		}
	}
	return nil
}

// numberRat reads a JSON numeric token or Go numeric value as an exact
// rational so bounds and enum checks never round through float64.
func numberRat(v any) (*big.Rat, bool) {
	switch n := v.(type) {
	case json.Number:
		r, ok := new(big.Rat).SetString(n.String())
		return r, ok
	case int:
		return new(big.Rat).SetInt64(int64(n)), true
	case int32:
		return new(big.Rat).SetInt64(int64(n)), true
	case int64:
		return new(big.Rat).SetInt64(n), true
	case uint:
		return new(big.Rat).SetInt(new(big.Int).SetUint64(uint64(n))), true
	case uint64:
		return new(big.Rat).SetInt(new(big.Int).SetUint64(n)), true
	case float32:
		return numberRat(float64(n))
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, false
		}
		r := new(big.Rat).SetFloat64(n)
		return r, r != nil
	}
	return nil, false
}

// typeMatches reports whether the decoded value carries the named JSON
// type. An integer is a numeric token whose literal has no fractional or
// exponent part, so the check never round-trips through a float.
func typeMatches(want string, v any) bool {
	switch want {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		_, ok := v.(json.Number)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		if _, err := n.Int64(); err == nil {
			return true
		}
		_, err := strconv.ParseUint(n.String(), 10, 64)
		return err == nil
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	}
	return false
}

func jsonTypeName(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case json.Number:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	}
	return "unknown"
}

func enumContains(enum []any, v any) bool {
	for _, entry := range enum {
		if jsonEqual(entry, v) {
			return true
		}
	}
	return false
}

// jsonEqual compares two JSON-decoded values by kind. Numeric tokens
// compare by exact value, so schema numbers decoded from JSON match
// json.Number answer tokens.
func jsonEqual(a, b any) bool {
	if ar, ok := numberRat(a); ok {
		br, ok := numberRat(b)
		return ok && ar.Cmp(br) == 0
	}
	if _, ok := numberRat(b); ok {
		return false
	}
	switch av := a.(type) {
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case nil:
		return b == nil
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !jsonEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, elem := range av {
			other, ok := bv[k]
			if !ok || !jsonEqual(elem, other) {
				return false
			}
		}
		return true
	}
	return false
}
